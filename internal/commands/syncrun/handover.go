package syncrun

import (
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/anlindstrom/wt/internal/commands/kit"
	"github.com/anlindstrom/wt/internal/git"
	"github.com/anlindstrom/wt/internal/jsonout"
	"github.com/anlindstrom/wt/internal/wtsync"
)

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
	// Format is the handover's: the current one from a run, the one it read
	// from a resume.
	Format   wtsync.Format
	TrunkSHA string
	Onto     string
	Upstream string
	Epoch    int64
	Cfg      *wtsync.Config
	Res      wtsync.Result
	Lock     *wtsync.Lock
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
	// Failed is why the run could not go on, for a rebase it could not put
	// back either; nil for a stop it leaves to a person.
	Failed error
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

// HandOver leaves the worktree mid-rebase for a person, as a run and a
// resume both do at a stop a person owns, and puts it in the journal. A
// handover that cannot be written leaves the rebase in the worktree with no
// plan, and says how git puts it back: not wt sync undo, which refuses a
// mid-rebase worktree.
func HandOver(ctx *kit.Context, w io.Writer, j *RunJournal, in HandoverInput) HandedOver {
	left := in.Res.Left
	if in.Resumed {
		fmt.Fprintf(w, "  ⚠ stopped again at %d/%d\n", left.Index, left.Total)
	}
	if in.Failed != nil {
		fmt.Fprintf(w, "  ✗ failed: %v\n", in.Failed)
	}
	if err := writeHandover(ctx, w, in); err != nil {
		fmt.Fprintf(w, "  ✗ failed: %v\n", err)
		// The sidecar is the marker and it was never written, so a
		// half-written brief describes nothing anything acts on; it goes.
		ClearHandover(w, in.Path)
		at, lost := gitsWayBack(in)
		way := wtsync.WayOut(at)
		why := err.Error()
		if in.Failed != nil {
			why = fmt.Sprintf("%v; and it could not be handed over: %v", in.Failed, err)
		}
		if !strings.Contains(why, lost) {
			fmt.Fprintf(w, "  ✗ %s\n", lost)
			why += "; " + lost
		}
		fmt.Fprintf(w, "  ⚠ %s is left mid-rebase with no plan: %s\n", in.Work, way)
		j.SetSync(in.Branch, func(p *SyncParticipant) {
			p.Result, p.Reason, p.Recovery = ResultNeedsRecovery, jsonout.Strp(why), jsonout.Strp(way)
			p.SafetyRef, p.PlanFile = jsonout.Strp(in.Res.Safety.Ref), nil
		})
		return HandedOver{Why: "the rebase stopped and could not be handed over", Recovery: way, Err: err}
	}
	if in.Failed != nil {
		way := wtsync.WayOut(wtsync.Way{Work: in.Work})
		j.SetSync(in.Branch, func(p *SyncParticipant) {
			p.Result, p.Reason, p.Recovery = ResultNeedsRecovery, jsonout.Strp(in.Failed.Error()), jsonout.Strp(way)
			p.SafetyRef, p.UndoCommand = jsonout.Strp(in.Res.Safety.Ref), UndoCommand(in.Work)
		})
		return HandedOver{Why: "the rebase failed", Recovery: way}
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

// gitsWayBack is how git alone puts back a rebase left with no handover, and
// what is said of the files that would lose: all of them, as nothing looks
// again before git does, or why they could not be told. "" when it loses none.
func gitsWayBack(in HandoverInput) (way wtsync.Way, lost string) {
	way = wtsync.Way{Work: in.Work, Path: in.Path, Rebasing: true, Safety: in.Res.Safety.Ref}
	to := in.Res.OldTip
	if wtsync.VerifyLeft(in.Path, in.rebase()) != nil {
		way.Broken, to = in.Branch, in.Res.Safety.Ref
	}
	err := wtsync.AskInTheWay(in.Path, to)
	var files *wtsync.InTheWayError
	switch {
	case err == nil:
		return way, ""
	case errors.As(err, &files):
		way.InTheWay = true
		return way, files.All()
	}
	way.Unlooked = true
	return way, err.Error()
}

// rebase is what of the handover says which rebase it is of.
func (in HandoverInput) rebase() wtsync.State {
	return wtsync.State{Branch: in.Branch, Onto: in.Onto, OldTip: in.Res.OldTip}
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
	// Undo and resume take no other rebase.
	if err := wtsync.VerifyLeft(in.Path, in.rebase()); err != nil {
		return err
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
	failed := ""
	if in.Failed != nil {
		failed = in.Failed.Error()
	}
	plan, err := wtsync.RenderPlan(wtsync.PlanInput{
		MainRoot: ctx.Repo.MainRoot, Work: in.Work, Branch: in.Branch, TrunkRef: title, OntoRef: in.OntoRef,
		Trunk: landOn, Base: base, Landing: landing, Handover: *in.Res.Left, Config: in.Cfg,
		EachCommit: in.Res.EachCommit, Stacked: in.Res.Layered, Failed: failed,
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
		Format: in.Format,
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
	if in.Failed != nil {
		fmt.Fprintf(w, "  ⚠ %s is left mid-rebase: %s\n", in.Work, wtsync.WayOut(wtsync.Way{Work: in.Work}))
	} else if c := in.Res.Left.Check; c != nil {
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

// PlanFileOf is the plan file a handover in the worktree at path is
// explained by; nil when its git dir cannot be read.
func PlanFileOf(path string) *string {
	gitDir, err := wtsync.GitDir(path)
	if err != nil {
		return nil
	}
	return jsonout.Strp(wtsync.PlanPath(gitDir))
}

// conflictPaths is the paths of the conflicts a stop found unmerged.
func conflictPaths(cs []wtsync.Conflict) []string {
	var paths []string
	for _, c := range cs {
		paths = append(paths, c.Path)
	}
	return paths
}
