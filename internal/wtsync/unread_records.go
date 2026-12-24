package wtsync

import (
	"cmp"
	"errors"
	"fmt"

	"github.com/anlindstrom/wt/internal/repo"
)

// UnreadRecords is a line for every record of wt sync that no command takes, in
// the common git dir and in each worktree's: one a wt from before v0.21.0 wrote,
// with what gets rid of it, and one that is damaged. One a newer wt wrote is that
// wt's, and not named. It changes nothing.
func UnreadRecords(mainRoot string, dirs []WorktreeDir) ([]string, error) {
	var lines []string
	var worktrees repo.Worktrees
	note := func(err error) {
		var newer *NewerError
		var older *OlderError
		switch {
		case err == nil || errors.As(err, &newer):
		case !errors.As(err, &older):
			lines = append(lines, err.Error()+"; which wt wrote it is not known")
		default:
			lines = append(lines, older.reachedFrom(worktrees).Error())
		}
	}
	for _, d := range dirs {
		worktrees = append(worktrees, d.Worktree)
	}
	for _, d := range dirs {
		if d.IsMain {
			continue
		}
		if d.Err != nil {
			lines = append(lines, fmt.Sprintf("%s: %v; its records are not read", cmp.Or(d.Branch, d.Path), d.Err))
			continue
		}
		_, _, err := ReadState(d.GitDir)
		if err == nil {
			_, err = readLayerEnd(d.Path)
		}
		note(err)
	}
	epochs, err := stackRecordEpochs(mainRoot)
	if err != nil {
		return nil, err
	}
	for _, epoch := range epochs {
		_, _, err := ReadStackRecord(mainRoot, epoch)
		note(err)
	}
	pushes, err := recordNames(mainRoot, pushRecordDir)
	if err != nil {
		return nil, err
	}
	for _, branch := range pushes {
		_, _, err := ReadPushRecord(mainRoot, branch)
		note(err)
	}
	owed, err := recordNames(mainRoot, owedDir)
	if err != nil {
		return nil, err
	}
	for _, branch := range owed {
		_, err := ReadOwed(mainRoot, branch)
		note(err)
	}
	return lines, nil
}
