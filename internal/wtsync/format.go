package wtsync

import (
	"errors"
	"fmt"

	"github.com/anlindstrom/wt/internal/repo"
)

// Format is a durable record's version. 0 is a record written before formats
// were kept, which no reader takes (OlderError).
type Format int

// The formats of the records a resume rewrites: State.Format and
// StackRecord.Format say who sets them.
const (
	StateFormat Format = 1 // wt-sync-state.json, of a rebase that stopped
	// settleFormat is wt-sync-state.json with a Settle. It is on disk while its
	// run works, and a wt that reads format 1 would take that run's lock.
	settleFormat Format = 2
	StackFormat  Format = 1 // wt-sync-stack/<epoch>.json
)

// The formats of the other records, set by their writers.
const (
	pushFormat Format = 1 // wt-sync-push/<branch>.json
	owedFormat Format = 1 // wt-sync-owed/<branch>.json
	// checksFormat is wt-sync-owed/<branch>.json with Checks, which block a push.
	checksFormat Format = 2
	// wt-sync-owed-before/<branch>.json
	owedBeforeFormat Format = 1
	// wt-sync-layer-end, in the rebase's own directory
	layerEndFormat Format = 1
)

// NewerError is a record a newer wt wrote: this build reads up to Reads.
type NewerError struct {
	File          string
	Format, Reads Format
}

func (e *NewerError) Error() string {
	return fmt.Sprintf("%s was written by a newer wt (format %d; this one reads up to %d): finish with that wt", e.File, e.Format, e.Reads)
}

// lastToReadOlder is the last release that reads a record from before formats
// were kept.
const lastToReadOlder = "v0.26.0"

// OlderError is a record a wt from before v0.21.0 wrote, of the line whose own
// branch is Branch. Way is what the last wt that reads it does with it, and
// Unreached, in its place, why no command does anything with it.
type OlderError struct{ File, Branch, Way, Unreached string }

func (e *OlderError) Error() string {
	if e.Unreached != "" {
		return fmt.Sprintf("%s is from a wt before v0.21.0, and %s: rm %s drops it", e.File, e.Unreached, ShellArg(e.File))
	}
	return fmt.Sprintf("%s is from a wt before v0.21.0, which this one does not read: with wt %s, the last one that does, %s", e.File, lastToReadOlder, e.Way)
}

// reachedFrom is e, or where no worktree of worktrees has its line's branch checked
// out for Way to find, what drops the record.
func (e *OlderError) reachedFrom(worktrees repo.Worktrees) *OlderError {
	if wt, ok := worktrees.ByBranch(e.Branch); e.Branch == "" || ok && !wt.IsMain {
		return e
	}
	return &OlderError{File: e.File, Unreached: "no worktree has " + e.Branch + " checked out for a command to reach it"}
}

// refuseNewer is a NewerError when format is above reads.
func refuseNewer(file string, format, reads Format) error {
	if format > reads {
		return &NewerError{File: file, Format: format, Reads: reads}
	}
	return nil
}

// undoWay is OlderError.Way for a run that undo of work takes back.
func undoWay(work string) string { return UndoCommand(work) + " puts everything back" }

// RefuseOlderPending refuses to move branch beside an owed record or a kept push
// of an older wt: the run could not add its own to either, and they no longer fit
// a branch that moved.
func RefuseOlderPending(mainRoot, branch string) error {
	var older *OlderError
	if _, err := ReadOwed(mainRoot, branch); errors.As(err, &older) {
		return err
	}
	if _, _, err := ReadPushRecord(mainRoot, branch); errors.As(err, &older) {
		return err
	}
	return nil
}

// RefuseOlderBeside is RefuseOlderPending for the branches a --stack run of line
// moves beside its own: its layers, and those of sides it does not leave.
func RefuseOlderBeside(mainRoot string, line Line, sides []SideBranch) error {
	var branches []string
	for _, l := range line.Layers {
		branches = append(branches, l.Branch)
	}
	for _, s := range sides {
		if s.Left == "" {
			branches = append(branches, s.Branch)
		}
	}
	for _, b := range branches {
		err := RefuseOlderPending(mainRoot, b)
		var older *OlderError
		if errors.As(err, &older) {
			worktrees, lerr := (&repo.Repo{MainRoot: mainRoot}).Worktrees()
			if lerr != nil {
				return errors.Join(err, lerr)
			}
			err = older.reachedFrom(worktrees)
		}
		if err != nil {
			return fmt.Errorf("the run would move %s: %w", b, err)
		}
	}
	return nil
}
