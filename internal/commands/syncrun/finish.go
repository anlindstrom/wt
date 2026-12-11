package syncrun

import (
	"cmp"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/anlindstrom/wt/internal/commands/kit"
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
