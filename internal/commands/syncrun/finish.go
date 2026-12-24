package syncrun

import (
	"cmp"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/anlindstrom/wt/internal/agents"
	"github.com/anlindstrom/wt/internal/commands/kit"
	"github.com/anlindstrom/wt/internal/git"
	"github.com/anlindstrom/wt/internal/jsonout"
	"github.com/anlindstrom/wt/internal/wtsync"
)

// FinishInput is what Finish needs from the caller, a run or a resume. Every
// field is the caller's to set; nothing has a shared default, because what a
// run and a resume put in them differs on purpose (the tip each found, the
// paths each knows were stopped on, whether wt drove the replay).
type FinishInput struct {
	// Work, Path and Branch name the worktree whose rebase finished; Epoch
	// is the run's.
	Work, Path, Branch string
	Epoch              int64
	// Onto is the full SHA the rebase put the branch on, recorded with what
	// is owed.
	Onto string
	// Owing is ReadOwing's, read before this finish.
	Owing Owing
	// Res is the rebase's result as the caller has it.
	Res wtsync.Result
	// Headline is the "rebased N commits" line, Layered says the rebase
	// was of a stack line (the each-commit note is worded by it), and Extra
	// are the lines the caller adds under the note, each printed as given.
	Headline string
	Layered  bool
	Extra    []string
	// Adopt runs after the Extra lines are printed and returns the per-layer
	// steps a rebase finished by hand left unrun, which are owed like the
	// rebase's own. It prints what it has to say itself. Nil when the caller
	// has none.
	Adopt func() []wtsync.LayerStep
	// StepsCommand runs what the run leaves owed of its deferred steps, for a
	// caller whose run line does not name it; nil for the others.
	StepsCommand []string
	// Complete builds CompleteRun's input. It is asked only once the
	// tracker says rebased.
	Complete func() CompleteInput
	// Settled, when not nil, is a finish already past its rebase: no step is run,
	// and what is owed is taken from it.
	Settled *wtsync.Settling
	// Layers finishes the stack when the rebase was of one, after the
	// deferred steps ran, with head the tip they left; it is not called when they
	// ended with an error. restored says an edit run's line was put back;
	// failure is the failure the stack ended with, empty for none.
	Layers func(head string) (restored bool, failure string)
	// Settle is what the caller does once the layers are settled and
	// before the report: loose layers, the tips an adopted finish left
	// unchecked. It returns the checks it owes. cerr is CompleteRun's error.
	Settle func(head string, cerr error, restored bool) (owed []string)
}

// FinishOutcome is what Finish came to.
type FinishOutcome struct {
	// Head and Moved are Completed's.
	Head  string
	Moved string
	// Ran is what each deferred step came to.
	Ran []wtsync.DeferredResult
	// Err is CompleteRun's error: the rebase stands.
	Err error
	// Restored says an edit run's line was put back at the tip the run found.
	Restored bool
	// StackFailure is the failure the stack ended with, empty for none.
	StackFailure string
	// Owed is every step and check still owed, in the words the closing
	// error uses; OwedFailures names each one with the worktree.
	Owed         []string
	OwedFailures []string
	// Checks is those of Owed that no owed record holds.
	Checks []string
}

// Finish is what a run and a resume both do once a rebase has finished, in
// this order: the headline and its notes; what is owed, the result ref and the
// deferred steps (CompleteRun); the stack's layers; what the caller settles; the
// report of what the rebase did to its commits; and the journal's record of the
// finish. The push is the caller's to offer once every worktree is done.
func Finish(ctx *kit.Context, w io.Writer, cfg *wtsync.Config, t *RebaseTracker, j *RunJournal, in FinishInput) FinishOutcome {
	res := in.Res
	fmt.Fprintln(w, in.Headline)
	if note := wtsync.EachCommitNote(res.EachCommit, in.Layered); note != "" {
		fmt.Fprintf(w, "    %s\n", note)
	}
	for _, l := range in.Extra {
		fmt.Fprintln(w, l)
	}
	if in.Adopt != nil {
		res.LayerSteps = append(res.LayerSteps, in.Adopt()...)
	}
	var c Completed
	var checks []string
	if s := in.Settled; s != nil {
		c = Completed{Head: s.Head, Ran: stepsNotRun(s)}
		for _, d := range c.Ran {
			printDeferred(w, d)
		}
		checks = s.Owed
	} else {
		c = CompleteRun(ctx, w, cfg, t, in.Work, in.Path, func() CompleteInput {
			ci := in.Complete()
			ci.Onto, ci.Owing, ci.Layered, ci.LayerSteps = in.Onto, in.Owing, in.Layered, res.LayerSteps
			return ci
		})
	}
	checks = append(slices.Clone(checks), OwedChecks(res.Unchecked)...)
	owed := append(slices.Clone(checks), owedLayerSteps(res.LayerSteps)...)
	owed = append(owed, owedSteps(c.Ran)...)
	cerr := c.Err
	var restored bool
	var stackFailure string
	if cerr == nil {
		restored, stackFailure = in.Layers(c.Head)
	}
	tipOwed := in.Settle(c.Head, cerr, restored)
	// What the rebase did to its commits is told once the layers are
	// settled, and not at all when the line was put back: the result it
	// describes is gone.
	if !restored {
		printReplayReport(w, res)
	}
	PrintUnchecked(w, res.Unchecked)
	stepsCommand := owedStepsCommand(w, ctx.Repo.MainRoot, in)
	owed, checks = append(owed, tipOwed...), append(checks, tipOwed...)
	j.SetSync(in.Branch, func(p *SyncParticipant) {
		p.SafetyRef, p.UndoCommand, p.Deferred = jsonout.Strp(res.Safety.Ref), UndoCommand(in.Work), DeferredSteps(c.Ran)
		p.LayerSteps = LayerStepsOf(res.LayerSteps)
		p.OwedStepsCommand = stepsCommand
		if !restored {
			setReplayReport(p, res)
		}
	})
	return FinishOutcome{Head: c.Head, Moved: c.Moved, Ran: c.Ran, Err: cerr, Restored: restored, StackFailure: stackFailure, Owed: owed, OwedFailures: owedBy(in.Work, owed), Checks: checks}
}

// stepsNotRun is the steps after the rebase that the run of s was stopped before.
func stepsNotRun(s *wtsync.Settling) []wtsync.DeferredResult {
	if s.Record == nil {
		return nil
	}
	var steps []wtsync.DeferredResult
	for _, o := range s.Record.Steps {
		if o.Layer == "" {
			steps = append(steps, wtsync.DeferredResult{Step: wtsync.Deferred{Run: o.Step}, Why: o.Why, Err: errors.New(o.Why)})
		}
	}
	return steps
}

// StepsCommand is the argv that runs what work was left owed.
func StepsCommand(work string) []string { return []string{"wt", "sync", "steps", work} }

// owedStepsCommand is in.StepsCommand when the record of owed steps has any
// for the branch, with --all for an unfinished record, and says so.
func owedStepsCommand(w io.Writer, mainRoot string, in FinishInput) []string {
	if in.StepsCommand == nil {
		return nil
	}
	o, err := wtsync.ReadOwed(mainRoot, in.Branch)
	if err != nil || o == nil {
		return nil
	}
	command := in.StepsCommand
	if o.Unfinished {
		command = append(slices.Clone(command), "--all")
	}
	fmt.Fprintf(w, "  ↻ owed steps: %s runs them\n", strings.Join(command, " "))
	return command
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
	// Handover is, for a --stack run, what wt sync resume takes the run up from
	// until EndStack: asked for once, before anything else is written. nil for a
	// run nothing but wt sync steps takes up.
	Handover func() (*wtsync.State, error)
	// Below is the branches in no worktree that MoveBelow moves with a branch
	// alone, once they are written down and before the steps run. MoveBelow says
	// what became of every such branch, those that stay included.
	Below     []string
	MoveBelow func()
	// Wrote is wtsync.StepsRecord's.
	Wrote func(stage string)
	// Onto, Owing and Layered are FinishInput's, and LayerSteps is what the
	// rebase's per-layer steps came to: Finish fills them in.
	Onto       string
	Owing      Owing
	Layered    bool
	LayerSteps []wtsync.LayerStep
}

// Completed is what CompleteRun came to.
type Completed struct {
	// Head is where the run left the branch: the rebased tip, or the last commit
	// wt made of a step's output. Moved is why the branch is not there any more,
	// "" when it is: a commit that is not wt's, which stays and is not pushed.
	Head  string
	Moved string
	// Ran is what each deferred step came to.
	Ran []wtsync.DeferredResult
	// Err is why the steps did not run or did not all run: what they are could
	// not be told, or a record of them, the result ref or the handover's removal
	// failed.
	Err error
}

// CompleteRun is what run and resume both do once a rebase has finished: what
// the run still has to do and where it left the branch, written down, for a stack
// in a handover first; the deferred steps; and the undo line. The handover of a
// branch alone goes before its steps, and a stack's stays for EndStack.
// Nothing runs that is not written down first, so a run stopped here is finished
// by wt sync steps, or for a stack by wt sync resume, or taken back by undo. The deferred steps that failed are
// owed: the rebase stands regardless, and whose they are is the caller's to say.
// The push is the caller's too, once every worktree is done.
//
// The worktree is work at path; t is the verb's tracker, and build is asked
// for the rest of the input only once t says rebased, so nothing the finish
// needs is prepared outside the span an interrupt reports as rebased.
func CompleteRun(ctx *kit.Context, w io.Writer, cfg *wtsync.Config, t *RebaseTracker, work, path string, build func() CompleteInput) Completed {
	t.Set(&RebaseInFlight{Work: work, Path: path, Rebased: true})
	settling := false
	defer func() {
		if !settling {
			t.Set(nil)
		}
	}()
	in := build()
	// Only ever called once a rebase has finished, so the files moved under
	// the idle sessions however this returns.
	defer TellIdle(w, in.Tell, wtsync.RebasedLine(work, in.TrunkName, in.Landed, in.Check))
	var steps []wtsync.Deferred
	for _, s := range cfg.AfterSteps() {
		if in.Steps == nil || in.Steps[s.Run] {
			steps = append(steps, s)
		}
	}
	// A stack's layers are still where they were, which wt sync steps does not
	// settle.
	runs := len(steps) > 0 && !in.Layered
	t.Set(&RebaseInFlight{Work: work, Path: path, Rebased: true, Steps: runs})
	after, err := wtsync.StepsAfter(path, steps, in.Res.OldTip, in.Res.NewTip, in.Unavailable, in.ForceSteps)
	if err != nil {
		return Completed{Head: in.Res.NewTip, Err: notWrittenDown(work, false, err)}
	}
	rec, err := stepsRecord(ctx.Repo.MainRoot, path, in)
	if err == nil {
		err = rec.Begin(wtsync.OwedAfter(after))
		settling = rec.Handover.Written()
	}
	if err == nil && in.Handover == nil {
		// From here wt sync steps takes a stopped run up, which a handover would
		// keep off the worktree.
		err = removeHandover(path)
	}
	if err != nil {
		return Completed{Head: in.Res.NewTip, Err: notWrittenDown(work, settling, err)}
	}
	if in.MoveBelow != nil {
		t.Set(&RebaseInFlight{Work: work, Path: path, Rebased: true, Recorded: true})
		in.MoveBelow()
		if len(in.Below) > 0 {
			if err := rec.MovedBelow(); err != nil {
				return Completed{Head: in.Res.NewTip, Err: fmt.Errorf("that the branches below were moved could not be written down, so no step ran: %w; %s",
					err, wtsync.WayOut(wtsync.Way{Work: work, Result: true}))}
			}
		}
	}
	runs = runs && len(rec.Owed.Steps) > 0
	t.Set(&RebaseInFlight{Work: work, Path: path, Rebased: true, Recorded: true, Steps: runs, Settling: settling})
	end, err := wtsync.RunAfterSteps(path, in.Branch, in.Res.NewTip, after, w, rec)
	for _, d := range end.Ran {
		printDeferred(w, d)
	}
	c := Completed{Head: end.Tip, Moved: end.Moved, Ran: end.Ran}
	if err != nil {
		c.Err = fmt.Errorf("what a step did could not be written down, so the run stopped there: %w; %s",
			err, wtsync.WayOut(wtsync.Way{Work: work, Result: true, Steps: runs, Plan: settling, Settling: settling}))
		return c
	}
	switch {
	case end.Elsewhere:
		way := wtsync.Way{Work: work, Result: true, Steps: !in.Layered && len(owedSteps(end.Ran)) > 0}
		fmt.Fprintf(w, "  ✗ %s; %s is not pushed; check it out there again with nothing uncommitted, and %s\n", c.Moved, in.Branch, wtsync.WayOut(way))
		return c
	case c.Moved != "":
		fmt.Fprintf(w, "  ✗ %s; it stays, and %s is not pushed; %s\n", c.Moved, in.Branch, wtsync.WayOut(wtsync.Way{Work: work, Moved: true, Result: true}))
		return c
	}
	fmt.Fprintf(w, "  ↩ %s\n", wtsync.WayOut(wtsync.Way{Work: work, Result: true, Safety: git.ShortID(in.Res.OldTip, 7)}))
	return c
}

// stepsRecord is what the run of in writes down before its steps run.
func stepsRecord(mainRoot, path string, in CompleteInput) (*wtsync.StepsRecord, error) {
	rec := &wtsync.StepsRecord{MainRoot: mainRoot, Found: in.Owing.found, Keep: in.Owing.moved != "", Wrote: in.Wrote,
		Owed: wtsync.Owed{Branch: in.Branch, Epoch: cmp.Or(in.Owing.epoch, in.Epoch), By: in.Epoch,
			EachCommit: cmp.Or(in.Res.EachCommit, wtsync.EachAll), Base: in.Onto, Tip: in.Res.NewTip, Unmoved: in.Below}}
	for _, s := range in.LayerSteps {
		if s.Owed() {
			rec.Owed.Steps = append(rec.Owed.Steps, wtsync.OwedStep{Step: s.Step.Run, Layer: s.Branch, Why: kit.OneLine(s.Why)})
		}
	}
	if in.Handover != nil {
		st, err := in.Handover()
		if err != nil {
			return nil, err
		}
		gitDir, err := wtsync.GitDir(path)
		if err != nil {
			return nil, err
		}
		rec.Handover = &wtsync.SettleHandover{GitDir: gitDir, State: *st}
	}
	if in.ForceSteps && !in.Layered {
		// wt sync steps keeps what it leaves under the run that owes it.
		was, err := wtsync.ReadOwed(mainRoot, in.Branch)
		if err != nil {
			return nil, err
		}
		if was != nil {
			rec.Owed.Epoch = was.Epoch
		}
	}
	return rec, nil
}

func removeHandover(path string) error {
	gitDir, err := wtsync.GitDir(path)
	if err != nil {
		return err
	}
	return wtsync.RemovePlan(gitDir)
}

func hasHandover(path string) (bool, error) {
	gitDir, err := wtsync.GitDir(path)
	if err != nil {
		return false, err
	}
	return wtsync.HasPlan(gitDir)
}

// notWrittenDown is the failure of a run that could not say on disk what it
// still has to do; settling is whether its handover does.
func notWrittenDown(work string, settling bool, err error) error {
	return fmt.Errorf("what is left to do could not be written down, so no step ran, no layer moved and nothing is pushed: %w; %s",
		err, wtsync.WayOut(wtsync.Way{Work: work, Moved: !settling, Plan: settling, Settling: settling}))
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
	var steps []DeferredStep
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

// owedBy names a finish's owed steps the way the closing error names them.
func owedBy(work string, steps []string) []string {
	named := make([]string, 0, len(steps))
	for _, s := range steps {
		named = append(named, work+" (owed: "+s+")")
	}
	return named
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
		fmt.Fprintf(w, "  ✓ %s  %s  committed %s (+%d −%d) as %s: %s\n", d.Step.Run, wtsync.FormatDuration(d.Elapsed), kit.Count(len(d.Files), "file"), d.Insertions, d.Deletions, d.Commit, filesNamed(d))
	default:
		fmt.Fprintf(w, "  ✓ %s  %s\n", d.Step.Run, wtsync.FormatDuration(d.Elapsed))
	}
}

// filesNamed is the files d's commit holds, the first of many.
func filesNamed(d wtsync.DeferredResult) string {
	const most = 10
	if len(d.Files) <= most {
		return kit.OneLine(strings.Join(d.Files, ", "))
	}
	return fmt.Sprintf("%s and %d more (git show --stat %s)", kit.OneLine(strings.Join(d.Files[:most], ", ")), len(d.Files)-most, d.Commit)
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
