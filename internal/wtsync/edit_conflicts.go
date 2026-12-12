package wtsync

import (
	"errors"
	"fmt"
	"slices"

	"github.com/anlindstrom/wt/internal/git"
)

// conflictedAt is the paths the pick the sequencer stopped at in p
// conflicted on, rebuilt with plumbing: the pick's own commit, a commit of
// the old line above the edit, merged onto HEAD, which at a conflict is
// what the pick is applied on and must be on top of where the handover left
// the rebase. Anything it cannot establish is an error, never a guess.
func (d *driver) conflictedAt(p Progress) ([]string, error) {
	if p.Commit == "" {
		return nil, errors.New("the sequencer names no commit it stopped at")
	}
	pick, err := commitOf(d.req.Path, p.Commit)
	if err != nil {
		return nil, fmt.Errorf("the commit it stopped at, %s, is not one here", p.Commit)
	}
	if ofLine, err := isAncestor(d.req.Path, pick, d.old); err != nil {
		return nil, err
	} else if !ofLine {
		return nil, fmt.Errorf("%s is not a commit of the line", git.ShortID(pick, 7))
	}
	head, err := d.git("rev-parse", "HEAD")
	if err != nil {
		return nil, err
	}
	if err := d.onHandover(head); err != nil {
		return nil, err
	}
	_, clean, conflicts, _, err := mergeTree(d.mainRoot, pick+"^", head, pick)
	if err != nil {
		return nil, err
	}
	if clean {
		return nil, fmt.Errorf("%s merges onto HEAD without a conflict, so this is not a stop at it", git.ShortID(pick, 7))
	}
	var paths []string
	for _, c := range conflicts {
		if !slices.Contains(paths, c.Path) {
			paths = append(paths, c.Path)
		}
	}
	return paths, nil
}

// onHandover refuses a head that is neither on top of where the handover left
// the rebase nor, past an amend there, of the amend. An anchor git cannot
// answer about does not refuse a head the other one holds.
func (d *driver) onHandover(head string) error {
	anchors := slices.DeleteFunc([]string{d.req.Handed.Head, d.req.Edit.Amended}, func(c string) bool { return c == "" })
	if len(anchors) == 0 {
		return errors.New("the handover recorded no HEAD to hold this stop to")
	}
	var failed error
	for _, anchor := range anchors {
		onTop, err := isAncestor(d.req.Path, anchor, head)
		if onTop {
			return nil
		}
		failed = errors.Join(failed, err)
	}
	if failed != nil {
		return failed
	}
	return fmt.Errorf("HEAD %s is on top of neither where the handover left the rebase nor the amend", git.ShortID(head, 7))
}
