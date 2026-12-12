package syncrun

import (
	"cmp"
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
	// Settled, when not nil, is a finish already past its steps: they are
	// not run again, and what they left owed is taken from it.
	Settled *wtsync.Settling
	// KeepSettling, set by a resume that keeps its handover until the layers
	// are settled (an --edit or a reorder), keeps where the steps left the
	// line and what is owed, once CompleteRun succeeded.
	KeepSettling func(head string, owed []string) error
	// Layers finishes the stack when the rebase was of one, after the
	// deferred steps ran, with head the tip they left. restored says an edit run's line was put back;
	// failure is the failure the stack ended with, empty for none.
	Layers func(head string) (restored bool, failure string)
	// Settle is what the caller does once the layers are settled and
	// before the report: loose layers, the tips an adopted finish left
	// unchecked. It returns the checks it owes. cerr is
	// CompleteRun's error or KeepSettling's.
	Settle func(head string, cerr error, restored bool) (owed []string)
}

// FinishOutcome is what Finish came to.
type FinishOutcome struct {
	Head string
	// Ran is what each deferred step came to.
	Ran []wtsync.DeferredResult
	// Err is CompleteRun's error or KeepSettling's: the rebase stands.
	Err error
	// Restored says an edit run's line was put back at the tip the run found.
	Restored bool
	// StackFailure is the failure the stack ended with, empty for none.
	StackFailure string
	// Owed is every step and check still owed, in the words the closing
	// error uses; OwedFailures names each one with the worktree.
	Owed         []string
	OwedFailures []string
}

// Finish is what a run and a resume both do once a rebase has finished, in
// this order: the headline and its notes; the deferred steps and the result
// ref (CompleteRun); what is owed, recorded for wt sync steps; the stack's
// layers; what the caller settles; the report of what the rebase did to its
// commits; and the journal's record of the finish. The push is the caller's
// to offer once every worktree is done.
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
	var before []string
	if s := in.Settled; s != nil {
		c = Completed{Head: s.Head}
		before = s.Owed
	} else {
		c = CompleteRun(ctx, w, cfg, t, in.Work, in.Path, in.Complete)
		// A steps run over a moved line leaves what is owed as it was; one
		// that still owes keeps it under the owing run.
		if in.Owing.moved == "" {
			if err := noteOwedCleared(ctx.Repo.MainRoot, in, c.Head); err != nil {
				fmt.Fprintf(w, "  note: the line's push record could not be marked first, so what is owed was not recorded for wt sync steps: %v\n", err)
			} else if err := RecordOwed(ctx.Repo.MainRoot, in.Branch, cmp.Or(in.Owing.epoch, in.Epoch), in.Onto, c.Head, res, c.Ran); err != nil {
				fmt.Fprintf(w, "  note: what is owed could not be recorded for wt sync steps: %v\n", err)
			}
		}
	}
	owed := append(slices.Clone(before), OwedChecks(res.Unchecked)...)
	owed = append(owed, owedLayerSteps(res.LayerSteps)...)
	owed = append(owed, owedSteps(c.Ran)...)
	cerr := c.Err
	if cerr == nil && in.KeepSettling != nil {
		cerr = in.KeepSettling(c.Head, owed)
	}
	var restored bool
	var stackFailure string
	movesLayers := in.KeepSettling == nil || cerr == nil
	if movesLayers {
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
	owed = append(owed, tipOwed...)
	j.SetSync(in.Branch, func(p *SyncParticipant) {
		p.SafetyRef, p.UndoCommand, p.Deferred = jsonout.Strp(res.Safety.Ref), UndoCommand(in.Work), DeferredSteps(c.Ran)
		p.LayerSteps = LayerStepsOf(res.LayerSteps)
		p.OwedStepsCommand = stepsCommand
		if !restored {
			setReplayReport(p, res)
		}
	})
	return FinishOutcome{Head: c.Head, Ran: c.Ran, Err: cerr, Restored: restored, StackFailure: stackFailure, Owed: owed, OwedFailures: owedBy(in.Work, owed)}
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
