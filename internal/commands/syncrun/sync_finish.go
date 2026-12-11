package syncrun

import (
	"fmt"
	"io"
	"strings"

	"github.com/anlindstrom/wt/internal/agents"
	"github.com/anlindstrom/wt/internal/commands/kit"
	"github.com/anlindstrom/wt/internal/git"
	"github.com/anlindstrom/wt/internal/jsonout"
	"github.com/anlindstrom/wt/internal/wtsync"
)

// The tracker an interrupt reads is set and cleared here, and nowhere else,
// so run and resume change its answer at the same moments:
//
//   - rebasing (resuming for a resume) from just before the rebase starts.
//     A finished or failed rebase clears it as it returns. A stop being
//     handed over is still a rebase stopped in the worktree, so it stays
//     set until the handover is written or has failed: an interrupt meanwhile
//     still names the worktree and what puts it back.
//   - rebased from just before CompleteRun starts, its input included,
//     until it returns. The rebase is done; from there an interrupt cannot
//     abort it, only leave the deferred steps and the result ref undone.
//   - nothing in between: there is no worktree to say anything about.

// TrackedRebase runs rebase with the tracker set to at for as long as the
// rebase is stopped in the worktree, as described above.
func TrackedRebase(t *RebaseTracker, at *RebaseInFlight, rebase func() (wtsync.Result, error)) (wtsync.Result, error) {
	t.Set(at)
	res, err := rebase()
	if err != nil || res.Left == nil {
		t.Set(nil)
	}
	return res, err
}

// HandoverInput is what writing a handover needs beyond the rebase's own
// result: the names a person reads, and the trunk the run was planned
// against.
type HandoverInput struct {
	Work     string
	Branch   string
	Path     string
	TrunkRef string
	// OntoRef is the ref --onto named, "" for a rebase onto trunk.
	OntoRef string
	// FollowUps is the commands that move the worktrees stacked on this one
	// once its rebase onto OntoRef finishes, for resume to print.
	FollowUps []string
	TrunkSHA  string
	Onto      string
	Upstream  string
	Epoch     int64
	Cfg       *wtsync.Config
	Res       wtsync.Result
	Lock      *wtsync.Lock
	// Found is the tip the run found the branch at, when it fast-forwarded
	// the branch before the rebase: what the safety ref pins. Empty
	// otherwise.
	Found string
	// ByHand says an earlier leg of the run was advanced by hand past its stop.
	ByHand bool
	// Earlier is the paths the run's earlier handovers stopped on.
	Earlier []string
	// EarlierResolved is what a person resolved at the run's earlier stops.
	EarlierResolved []wtsync.StopResolution
	// EarlierFixed is what a person changed at the run's earlier check stops.
	EarlierFixed []wtsync.CheckFix
	// Tracker is the verb's, still set to the rebase being handed over; it
	// is cleared once the handover is written or has failed.
	Tracker *RebaseTracker
	// NoPush is the run's --no-push, kept for every resume of it.
	NoPush bool
	// Stack says the run is a --stack run, whose resume needs its record.
	Stack bool
	// Again is the command that starts the run over, for its recovery advice.
	Again string
	// Resumed says a resume stopped again: its lines and reasons say so.
	Resumed bool
}

// HandedOver is what HandOver came to.
type HandedOver struct {
	// Why is why the run's fixups are left unverified.
	Why string
	// Recovery is the way out a person is told: resume from the plan, or,
	// with no handover, abort the rebase.
	Recovery string
	Err      error
}

// PrintFollowUps prints the commands that move the worktrees stacked on
// work after a rebase onto an --onto target, bottom first; nothing for none.
func PrintFollowUps(w io.Writer, work string, lines []string) {
	if len(lines) == 0 {
		return
	}
	fmt.Fprintf(w, "\n%s has %s stacked on it, which --onto did not move; to move them onto it, run in this order:\n",
		work, kit.Count(len(lines), "worktree"))
	for _, l := range lines {
		fmt.Fprintf(w, "  %s\n", l)
	}
}

// HandOver leaves the worktree mid-rebase for a person, as a run and a
// resume both do at a stop a person owns, and puts it in the journal. A
// handover that cannot be written leaves the rebase in the worktree with no
// plan, and says how to abort it: not wt sync undo, which refuses a
// mid-rebase worktree, and the branch ref never moved, so the abort is the
// whole of putting it back.
func HandOver(ctx *kit.Context, w io.Writer, j *RunJournal, in HandoverInput) HandedOver {
	left := in.Res.Left
	if in.Resumed {
		fmt.Fprintf(w, "  ⚠ stopped again at %d/%d\n", left.Index, left.Total)
	}
	if err := writeHandover(ctx, w, in); err != nil {
		fmt.Fprintf(w, "  ✗ failed: %v\n", err)
		// The sidecar is the marker and it was never written, so a
		// half-written brief describes nothing anything acts on; it goes.
		ClearHandover(w, in.Path)
		way := wtsync.WayOut(wtsync.Way{Work: in.Work, Path: in.Path, Rebasing: true})
		fmt.Fprintf(w, "  ⚠ %s is left mid-rebase with no plan: %s\n", in.Work, way)
		j.SetSync(in.Branch, func(p *SyncParticipant) {
			p.Result, p.Reason, p.Recovery = ResultNeedsRecovery, jsonout.Strp(err.Error()), jsonout.Strp(way)
			p.SafetyRef, p.PlanFile = jsonout.Strp(in.Res.Safety.Ref), nil
		})
		return HandedOver{Why: "the rebase stopped and could not be handed over", Recovery: way, Err: err}
	}
	way := wtsync.WayOut(wtsync.Way{Work: in.Work, Plan: true, Rebasing: true, OwesAdd: true})
	stopped := "stopped"
	if in.Resumed {
		stopped = "stopped again"
	}
	j.SetSync(in.Branch, func(p *SyncParticipant) {
		p.Result, p.Reason = ResultHandedOver, jsonout.Strp(stopped+" at a conflict that is yours")
		if c := left.Check; c != nil {
			p.Reason = jsonout.Strp(stopped + " at a commit whose check failed: " + c.Line())
		}
		if left.Edit {
			p.Reason = jsonout.Strp(EditReason(left))
		}
		p.Recovery = jsonout.Strp(way)
		p.SafetyRef, p.UndoCommand, p.PlanFile = jsonout.Strp(in.Res.Safety.Ref), UndoCommand(in.Work), PlanFileOf(in.Path)
	})
	return HandedOver{Why: StoppedWhy(in.Work, left), Recovery: way}
}

// writeHandover writes the brief and the sidecar resume and undo verify
// against, keeps the lock, and prints the needs-you line. The sidecar is the
// marker, so it goes last: a crash before it leaves a brief nothing acts on.
func writeHandover(ctx *kit.Context, w io.Writer, in HandoverInput) error {
	// The rebase is stopped in the worktree until this returns, however it
	// returns, and the tracker says so for exactly that long.
	defer in.Tracker.Set(nil)
	if in.Res.Left == nil {
		return fmt.Errorf("%s: nothing to hand over", in.Work)
	}
	gitDir, err := wtsync.GitDir(in.Path)
	if err != nil {
		return err
	}
	// What landed, and what the per-file log reads, is the target's: trunk,
	// or the ref --onto named, from where the replayed commits start.
	landOn, title := in.TrunkSHA, in.TrunkRef
	if in.OntoRef != "" {
		landOn, title = in.Onto, in.OntoRef
	}
	base := in.Upstream
	if in.OntoRef == "" || base == "" {
		b, err := git.Run(ctx.Repo.MainRoot, "merge-base", landOn, in.Res.OldTip)
		if err != nil {
			return fmt.Errorf("merge-base: %w", err)
		}
		base = b
	}
	landing, err := wtsync.LandingList(ctx.Repo.MainRoot, base, landOn)
	if err != nil {
		return err
	}
	plan, err := wtsync.RenderPlan(wtsync.PlanInput{
		MainRoot: ctx.Repo.MainRoot, Work: in.Work, Branch: in.Branch, TrunkRef: title, OntoRef: in.OntoRef,
		Trunk: landOn, Base: base, Landing: landing, Handover: *in.Res.Left, Config: in.Cfg,
		EachCommit: in.Res.EachCommit, Stacked: in.Res.Layered,
	})
	if err != nil {
		return err
	}
	if err := wtsync.WritePlanFile(gitDir, plan); err != nil {
		return err
	}
	// Where the rebase is: detached, at the last pick before the stop. A
	// resume that stops again hands over through here too, so it is fresh
	// at every stop.
	head, err := git.Run(in.Path, "rev-parse", "HEAD")
	if err != nil {
		return err
	}
	st := wtsync.State{
		Branch: in.Branch, Work: in.Work, Trunk: in.TrunkSHA, TrunkRef: in.TrunkRef,
		Onto: in.Onto, OntoRef: in.OntoRef, FollowUps: in.FollowUps, Upstream: in.Upstream, Epoch: in.Epoch,
		Safety: in.Res.Safety.Ref, OldTip: in.Res.OldTip, Head: head,
		Stop: in.Res.Left.Index, Total: in.Res.Left.Total, StoppedCommit: in.Res.Left.Commit, ByHand: in.ByHand, TodoHash: wtsync.TodoHash(in.Path),
		Resolved: in.Res.Left.Staged, Strategy: map[string]string{}, Lifted: map[string]string{},
		Deleted: in.Res.Left.Deleted, Left: in.Res.Left.Left,
		Stopped:     PathsOnce(in.Earlier, wtsync.StopPaths(in.Res.Stops), in.Res.ByHand),
		Resolutions: in.EarlierResolved,
		Fixes:       in.EarlierFixed,
		Unmerged:    conflictPaths(in.Res.Left.Conflicts),
		Check:       wtsync.CheckStopOf(in.Res.Left.Check),
		Layers:      in.Res.LayerState,
		Unchecked:   in.Res.Unchecked,
		Edit:        in.Res.Edit,
		AtEdit:      in.Res.Left.Edit,
		EachCommit:  in.Res.EachCommit,
		Context:     in.Res.Left.Context,
		TrunkCopy:   in.Res.Left.TrunkCopy,
		NoPush:      in.NoPush,
		Stack:       in.Stack,
		Again:       in.Again,
	}
	if in.Found != "" && in.Found != in.Res.OldTip {
		st.Found = in.Found
	}
	for _, f := range in.Res.Left.Files {
		if f.Resolved {
			st.Strategy[f.Path] = f.Strategy
		}
		if f.Lifted && f.Resolved {
			st.Lifted[f.Path] = f.Note
		}
	}
	if in.Lock != nil {
		st.Lock = wtsync.LeftLock{PID: in.Lock.PID, Started: in.Lock.Started.Unix()}
	}
	if err := wtsync.WriteState(gitDir, st); err != nil {
		return err
	}
	// Only now: until the sidecar exists nothing can take this lock over.
	if in.Lock != nil {
		in.Lock.Keep()
	}
	if c := in.Res.Left.Check; c != nil {
		fmt.Fprintf(w, "  ⚠ %s\n", wtsync.CheckFailedLine(in.Work, *c))
	} else if in.Res.Left.Edit {
		fmt.Fprintf(w, "  ⚠ %s\n", wtsync.EditStopLine(in.Work, in.Res.Left.Commit, in.Res.Left.Subject))
	} else {
		fmt.Fprintf(w, "  ⚠ %s\n", wtsync.NeedsYouLine(in.Work, in.Res.Left.Left))
		for _, g := range in.Res.Left.Context {
			fmt.Fprintf(w, "    %s\n      %s\n", g.Line(), g.Retarget(in.Work))
		}
		if c := in.Res.Left.TrunkCopy; c != nil {
			fmt.Fprintf(w, "    %s\n", c.Offer(in.Work, in.Res.Left.Commit))
		}
	}
	fmt.Fprintf(w, "    plan %s\n", wtsync.PlanPath(gitDir))
	return nil
}

// CompleteInput is what the tail after a finished rebase needs beyond the
// worktree itself.
type CompleteInput struct {
	Branch string
	Epoch  int64
	Res    wtsync.Result
	// Tell are the idle sessions in the worktree. With any, the finish ends
	// with the line to relay to them: Landed trunk commits on TrunkName, and
	// the Check files the rebase stopped on.
	Tell agents.Sessions
	// TrunkName is trunk as a person says it, "main" rather than a commit.
	// Every other Trunk a sync verb passes around is a SHA.
	TrunkName string
	Landed    int
	Check     []string
	// Unavailable is the needs that did not answer in a run told to go on:
	// the deferred steps that need one are owed, not run.
	Unavailable map[string]string
	// Steps names the deferred steps to run, nil every one; ForceSteps
	// runs them whatever the rebase changed: wt sync steps.
	Steps      map[string]bool
	ForceSteps bool
	// KeepHandover leaves the handover for the caller to remove, once what
	// it does after this is done.
	KeepHandover bool
}

// Completed is what CompleteRun came to.
type Completed struct {
	// Head is the tip the deferred steps left; "" when they could not run
	// or HEAD could not be read.
	Head string
	// Ran is what each deferred step came to.
	Ran []wtsync.DeferredResult
	// Err is why the steps did not run, the result ref was not written or
	// the handover was not removed.
	Err error
}

// CompleteRun is what run and resume both do once a rebase has finished: the
// deferred steps, the result ref that says where the run left the branch,
// the handover removed, and the undo line. The deferred steps that failed
// are owed — the rebase stands regardless, and whose they are is the
// caller's to say. The push is the caller's too, once every worktree is done.
//
// The worktree is work at path; t is the verb's tracker, and build is asked
// for the rest of the input only once t says rebased, so nothing the finish
// needs is prepared outside the span an interrupt reports as rebased.
func CompleteRun(ctx *kit.Context, w io.Writer, cfg *wtsync.Config, t *RebaseTracker, work, path string, build func() CompleteInput) Completed {
	// The rebase is done; from here an interrupt cannot abort it, only
	// leave the deferred steps and the result ref undone. Cleared last, so
	// the relay line below is still printed under it.
	t.Set(&RebaseInFlight{Work: work, Path: path, Rebased: true})
	defer t.Set(nil)
	in := build()
	// Only ever called once a rebase has finished, so the files moved under
	// the idle sessions however this returns.
	defer TellIdle(w, in.Tell, wtsync.RebasedLine(work, in.TrunkName, in.Landed, in.Check))
	// w, not nil: RunDeferred announces each step as it starts, so a long
	// one is not silence until printDeferred reports the result.
	var steps []wtsync.Deferred
	for _, s := range cfg.AfterSteps() {
		if in.Steps == nil || in.Steps[s.Run] {
			steps = append(steps, s)
		}
	}
	ran, err := wtsync.RunAfterSteps(path, steps, in.Res.OldTip, in.Res.NewTip, w, in.Unavailable, in.ForceSteps)
	if err != nil {
		return Completed{Err: err}
	}
	for _, d := range ran {
		printDeferred(w, d)
	}
	c := Completed{Ran: ran}
	if c.Head, c.Err = git.Run(path, "rev-parse", "HEAD"); c.Err != nil {
		c.Head = ""
		return c
	}
	if c.Err = wtsync.WriteResult(ctx.Repo.MainRoot, in.Branch, c.Head, in.Epoch); c.Err != nil {
		return c
	}
	gitDir, err := wtsync.GitDir(path)
	if err != nil {
		c.Err = err
		return c
	}
	if !in.KeepHandover {
		if c.Err = wtsync.RemovePlan(gitDir); c.Err != nil {
			return c
		}
	}
	fmt.Fprintf(w, "  ↩ %s\n", wtsync.WayOut(wtsync.Way{Work: work, Result: true, Safety: git.ShortID(in.Res.OldTip, 7)}))
	return c
}

// owedSteps is the deferred steps that failed, by name: owed, to be run by
// hand.
func owedSteps(ran []wtsync.DeferredResult) []string {
	var owed []string
	for _, d := range ran {
		if d.Err != nil {
			owed = append(owed, d.Step.Run)
		}
	}
	return owed
}

// DeferredSteps is what each deferred step came to, for --json.
func DeferredSteps(ran []wtsync.DeferredResult) []DeferredStep {
	steps := []DeferredStep{}
	for _, d := range ran {
		s := DeferredStep{Step: d.Step.Run, Result: DeferredDone}
		switch {
		case !d.Ran && d.Err != nil:
			s.Result, s.Reason = DeferredOwed, jsonout.Strp(d.Why)
		case !d.Ran:
			s.Result, s.Reason = DeferredSkipped, jsonout.Strp(d.Why)
		case d.Err != nil:
			s.Result, s.Reason = DeferredFailed, jsonout.Strp(kit.OneLine(d.Err.Error()))
		case d.Commit != "":
			s.Result, s.Commit = DeferredCommitted, jsonout.Strp(d.Commit)
		}
		steps = append(steps, s)
	}
	return steps
}

// UndoCommand is the command that puts work back where a run found it, as
// an argv.
func UndoCommand(work string) []string {
	return []string{"wt", "sync", "undo", work}
}

// PlanFileOf is the plan file a handover in the worktree at path is
// explained by; nil when its git dir cannot be read.
func PlanFileOf(path string) *string {
	gitDir, err := wtsync.GitDir(path)
	if err != nil {
		return nil
	}
	return jsonout.Strp(wtsync.PlanPath(gitDir))
}

// owedBy names a finish's owed steps the way the closing error names them.
func owedBy(work string, steps []string) []string {
	named := make([]string, 0, len(steps))
	for _, s := range steps {
		named = append(named, work+" (owed: "+s+")")
	}
	return named
}

// ClearHandover removes a handover after a rebase was put back rather than
// finished. A marker left behind would report the worktree as waiting on
// somebody who has nothing to do.
func ClearHandover(w io.Writer, path string) {
	gitDir, err := wtsync.GitDir(path)
	if err == nil {
		err = wtsync.RemovePlan(gitDir)
	}
	if err != nil {
		fmt.Fprintf(w, "  note: could not remove the plan file: %v\n", err)
	}
}

func printDeferred(w io.Writer, d wtsync.DeferredResult) {
	switch {
	case !d.Ran && d.Err != nil:
		fmt.Fprintf(w, "  ✗ %s  owed: %s\n", d.Step.Run, d.Why)
	case !d.Ran:
		fmt.Fprintf(w, "  ⏭ %s  %s\n", d.Step.Run, d.Why)
	case d.Err != nil:
		fmt.Fprintf(w, "  ✗ %s  %s  owed: %v\n", d.Step.Run, wtsync.FormatDuration(d.Elapsed), d.Err)
		for _, l := range lastLines(d.Output, 20) {
			fmt.Fprintf(w, "    %s\n", l)
		}
	case d.Commit != "":
		fmt.Fprintf(w, "  ✓ %s  %s  committed %s (+%d −%d) as %s\n", d.Step.Run, wtsync.FormatDuration(d.Elapsed), kit.Count(d.Files, "file"), d.Insertions, d.Deletions, d.Commit)
	default:
		fmt.Fprintf(w, "  ✓ %s  %s\n", d.Step.Run, wtsync.FormatDuration(d.Elapsed))
	}
}

func lastLines(s string, n int) []string {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil
	}
	lines := strings.Split(s, "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return lines
}

// conflictPaths is the paths of the conflicts a stop found unmerged.
func conflictPaths(cs []wtsync.Conflict) []string {
	var paths []string
	for _, c := range cs {
		paths = append(paths, c.Path)
	}
	return paths
}
