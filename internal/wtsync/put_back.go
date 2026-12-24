package wtsync

import (
	"cmp"
	"fmt"
	"strings"

	"github.com/anlindstrom/wt/internal/git"
	"github.com/anlindstrom/wt/internal/repo"
)

// PutBackLine puts the line of an edit run back at the tip the run found,
// once its rebase finished and its layers were refused. What the line came
// to is kept first, under a ref created for it (KeepEditSnapshot), with its
// layer map, and the refusal says where each layer ends on it. The line
// is put back only when its worktree has no tracked change, staged or not:
// a reset would lose a staged version the pin does not hold, so with one
// the line stays rebased and undo is named. restored says the line is back
// at the old tip; why is the refusal with what was done. finished is the tip
// the run and its steps left, "" for the worktree's HEAD: what is kept, so
// that a second go, once the line is back, keeps the same. unkept says what the
// line came to is not all kept yet: the caller keeps the run's record and its
// marks, to keep it again.
func PutBackLine(main string, rec *StackRecord, finished, why string) (_ string, restored, unkept bool) {
	old, path, branch := rec.Line.Head, rec.Path, rec.Branch
	undo := fmt.Sprintf("wt sync undo %s puts it back", rec.Work)
	if _, on := repo.OnBranch(path, branch); !on {
		return fmt.Sprintf("%s; the line is not put back: its worktree is not on %s; %s", why, branch, undo), false, true
	}
	head, err := git.Run(path, "rev-parse", "HEAD")
	if err != nil {
		return fmt.Sprintf("%s; the line is not put back (%v); %s", why, err, undo), false, true
	}
	finished = cmp.Or(finished, head)
	if finished == old && head == old {
		return why, true, false
	}
	kept, err := KeepEditSnapshot(main, branch, rec.Epoch, finished)
	if err != nil {
		return fmt.Sprintf("%s; the line is not put back, since what it came to could not be kept (%v); %s", why, err, undo), false, true
	}
	keptLine := fmt.Sprintf("what it came to, %s kept under %s, holds the amend and every resolution", git.ShortID(finished, 7), kept)
	layers, err := keepLayerMap(main, kept, finished, rec, rec.Plans, rec.Edit, func(p LayerPlan) (string, error) {
		tip, _, err := resolveRev(main, p.Ref)
		return tip, err
	})
	if err != nil {
		return fmt.Sprintf("%s; the line is not put back, since the layer map of what it came to could not be kept (%v); %s; %s", why, err, keptLine, undo), false, true
	}
	if head != old && head != finished {
		return fmt.Sprintf("%s; the line is not put back: it moved since the rebase finished, to %s; %s; %s%s", why, git.ShortID(head, 7), keptLine, undo, layers.instructions(main)), false, false
	}
	// A status that cannot be read is not a clean one.
	dirty, err := repo.Dirty(path, true)
	if head != old && (err != nil || dirty) {
		what := "it has tracked changes, which a reset would not keep"
		if err != nil {
			what = "its status could not be read (" + err.Error() + ")"
		}
		return fmt.Sprintf("%s; the line is not put back: %s; %s; %s%s", why, what, keptLine, undo, layers.instructions(main)), false, false
	}
	if err := resetKeeping(path, old); err != nil {
		return fmt.Sprintf("%s; the line is not put back (%v); %s; %s%s", why, err, keptLine, undo, layers.instructions(main)), false, false
	}
	if now, err := git.Tip(main, "refs/heads/"+branch); err != nil || now != old {
		return fmt.Sprintf("%s; after the reset %s is at %s, not %s; %s%s", why, branch, git.ShortID(now, 7), git.ShortID(old, 7), keptLine, layers.instructions(main)), false, false
	}
	why = strings.TrimSuffix(why, "; no layer moved, the line itself is rebased")
	return fmt.Sprintf("%s; the line is put back, %s at %s as before; %s%s", why, branch, git.ShortID(old, 7), keptLine, layers.instructions(main)), true, false
}

// AbortRebase aborts the rebase stopped in the worktree at path, which
// started from old, and says where that left it: the abort's own error,
// whether a rebase is still in progress, and HEAD ("" when it cannot be read).
// The caller compares HEAD with the tip the run found before it calls the
// worktree put back. It aborts nothing that would lose a file git does not
// track.
func AbortRebase(path, old string) (head string, busy bool, abortErr error) {
	if abortErr = AskInTheWay(path, old); abortErr == nil {
		_, abortErr = git.Run(path, "rebase", "--abort")
	}
	releaseFoldEnd(path)
	busy, _ = RebaseInProgress(path)
	head, _ = git.Run(path, "rev-parse", "HEAD")
	return head, busy, abortErr
}
