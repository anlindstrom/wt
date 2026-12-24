package wtsync

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/anlindstrom/wt/internal/git"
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

// undoWay is OlderError.Way for a run that undo of work takes back, after bringBack
// (beforeOlderUndo).
func undoWay(work, bringBack string) string {
	return bringBack + UndoCommand(work) + " puts everything back"
}

// olderStateWay is OlderError.Way for the plan st in gitDir.
func olderStateWay(gitDir string, st State) string {
	work := cmp.Or(st.Work, st.Branch)
	resume := workCommand("resume", work) + " goes on with a rebase that is still stopped, or "
	bringBack, possible, err := beforeOlderUndo(gitDir, st.Epoch)
	if err == nil && !possible {
		return resume + "when no rebase is in progress, rm " + ShellArg(StatePath(gitDir)) + " " + ShellArg(PlanPath(gitDir)) + " drops it"
	}
	way := resume + undoWay(work, bringBack)
	if st.Head == "" {
		way += " (" + workCommand("undo --force", work) + " if it cannot tell the run's commits from yours)"
	}
	if err != nil {
		way += fmt.Sprintf(" (whether a branch of its run is deleted could not be read: %v)", err)
	}
	return way
}

// beforeOlderUndo is what a person has to do before the last wt that reads older
// records can undo the run of epoch, as the start of a sentence: that wt refuses a
// run with a deleted branch. It is "" when there is nothing to do. possible is false
// where a branch has a later run, which that wt refuses in any case. dir is any git
// dir of the repository.
func beforeOlderUndo(dir string, epoch int64) (bringBack string, possible bool, err error) {
	all, err := ListSafety(dir)
	if err != nil {
		return "", false, err
	}
	var commands []string
	for _, s := range runOf(all, epoch) {
		if slices.ContainsFunc(all, func(o Safety) bool { return o.Branch == s.Branch && o.Epoch > epoch }) {
			return "", false, nil
		}
		if _, there, err := git.Resolve(dir, "refs/heads/"+s.Branch); err != nil {
			return "", false, err
		} else if !there {
			commands = append(commands, Restored{Branch: s.Branch, Ref: s.Ref}.BringBack())
		}
	}
	if len(commands) == 0 {
		return "", true, nil
	}
	return "first bring back the run's deleted branches (" + strings.Join(commands, " && ") + "), then ", true, nil
}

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
