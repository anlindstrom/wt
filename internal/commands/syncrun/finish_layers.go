package syncrun

import (
	"fmt"
	"io"

	"github.com/anlindstrom/wt/internal/commands/kit"
	"github.com/anlindstrom/wt/internal/wtsync"
)

// LayersInput is what FinishLayers needs from a run or a resume.
type LayersInput struct {
	Work, Branch string
	Epoch        int64
	Res          wtsync.Result
	Cfg          *wtsync.Config
	Verb         VerbOptions
	// Required makes a missing record a failure; a resume that may be of a
	// plain run leaves it false.
	Required bool
	// CallerInput amends the record with what the rebase made of it and
	// returns the caller's part of the finish; an error moves no layer.
	CallerInput func(rec *wtsync.StackRecord) (CallerInput, error)
}

// LayersOutcome is what FinishLayers came to.
type LayersOutcome struct {
	Run *StackRun
	// Failure is what the run's failure line names, "" when every layer
	// moved: "no layer moved", "layer moves stopped", or the finish's own.
	Failure string
	// Err is the moves stopped part way; the record says what moved.
	Err error
	// Unverified is why the fixups are left unverified, "" for no reason.
	Unverified string
}

// FinishLayers is the stack's part of a finished rebase, for a run and for
// the resume of one: it reads the stack's record, has the caller amend it,
// lists the sessions again, checks and moves the layers (checkAndMoveLayers), and
// puts the stack in the journal.
func FinishLayers(ctx *kit.Context, w io.Writer, j *RunJournal, in LayersInput) LayersOutcome {
	noLayer := LayersOutcome{Failure: "no layer moved", Unverified: "no layer moved"}
	rec, ok, err := wtsync.ReadStackRecord(ctx.Repo.MainRoot, in.Epoch)
	switch {
	case err != nil:
		fmt.Fprintf(w, "  ✗ no layer moved: the stack's record: %v; wt sync undo %s puts the line back\n", err, in.Work)
		return noLayer
	case !ok && in.Required:
		fmt.Fprintf(w, "  ✗ no layer moved: the stack's record is gone; wt sync undo %s puts the line back\n", in.Work)
		return noLayer
	case !ok:
		return LayersOutcome{}
	}
	caller, err := in.CallerInput(rec)
	if err != nil {
		fmt.Fprintf(w, "  ✗ no layer moved: %v\n", err)
		return noLayer
	}
	// Listed again: a session may have started, or turned busy, in a
	// layer's worktree while the line was rebased. One that cannot be
	// listed holds every layer in a worktree.
	listed, lerr := in.Verb.SessionsAgain(ctx, RebasedNothing)
	run, failure, ferr := checkAndMoveLayers(ctx, w, checkAndMoveInputFor(rec, in.Res, in.Cfg, in.Verb.Clock(), listed, lerr, caller))
	j.SetSync(in.Branch, func(p *SyncParticipant) {
		p.Stack, p.stackRun = run.Report, run
		if run.fold != nil {
			p.Fold = run.fold
		}
	})
	if ferr != nil {
		fmt.Fprintf(w, "  ✗ the layer moves stopped: %v; wt sync undo %s puts back the line and every layer moved\n", ferr, in.Work)
		return LayersOutcome{Run: run, Failure: "layer moves stopped", Err: ferr, Unverified: "the layer moves stopped"}
	}
	return LayersOutcome{Run: run, Failure: failure}
}
