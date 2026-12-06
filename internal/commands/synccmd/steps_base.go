package synccmd

import (
	"encoding/json"
	"errors"
	"fmt"

	"github.com/anlindstrom/wt/internal/git"
	"github.com/anlindstrom/wt/internal/repo"
	"github.com/anlindstrom/wt/internal/wtsync"
)

// stepsBase is where wt sync steps replays a plain branch from, as read at
// one moment: the branch's tip, the record of what is owed, the stack parent
// the fallback found and the base chosen from them. A run reads it again
// under the lock and goes on only when nothing differs from what preflight
// used.
type stepsBase struct {
	tip, owed, parent string
	sha               string
	// label says which base it is, for the run's "replaying after" line.
	label string
	// fellBack says why the recorded base was not trusted; empty when it was
	// trusted or none was recorded.
	fellBack string
}

// readStepsBase picks the base for b, checked out at path, from owed (nil
// when nothing is recorded). In order: the base the owing run recorded, while
// the branch has only grown since that run; the merge-base with the stack
// parent wt finds now for b; the merge-base with trunk. A range from the
// base that holds a merge commit is refused: the replay would flatten it.
func (r *RunPlan) readStepsBase(b, path string, owed *wtsync.Owed) (stepsBase, error) {
	var sb stepsBase
	if head, on := repo.OnBranch(path, b); !on {
		return sb, fmt.Errorf("%s is checked out on %q, not on %s; nothing is rebased: run wt sync steps again", path, head, b)
	}
	if owed != nil && !r.opts.Steps.All && (owed.Unfinished || (owed.Base != "" && owed.Tip == "")) {
		return sb, errors.New("the run that owed these steps did not finish reading the branch, so the commits it replayed are not known: " +
			"check the branch and run wt sync steps --all, or rebase it again")
	}
	if owed != nil {
		rec, err := json.Marshal(owed)
		if err != nil {
			return sb, err
		}
		sb.owed = string(rec)
	}
	tip, ok, err := r.ctx.Repo.ResolveRef("refs/heads/" + b)
	if err != nil {
		return sb, fmt.Errorf("the tip of %s could not be read: %w", b, err)
	}
	if !ok {
		return sb, fmt.Errorf("%s has no tip", b)
	}
	sb.tip = tip
	if owed != nil && owed.Base != "" {
		why, err := recordedBaseDoubt(r.ctx.Repo, owed, tip)
		if err != nil {
			return sb, err
		}
		if why == "" {
			sb.sha, sb.label = owed.Base, "the base the last run rebased onto"
			return sb, r.noMergeAbove(sb)
		}
		sb.fellBack = why
	}
	if err := r.fallbackBase(b, &sb); err != nil {
		return sb, err
	}
	return sb, r.noMergeAbove(sb)
}

// fallbackBase sets sb's base to the merge-base with the stack parent found
// now, else with trunk.
func (r *RunPlan) fallbackBase(b string, sb *stepsBase) error {
	root := r.ctx.Repo.MainRoot
	worktrees, err := r.ctx.Repo.Worktrees()
	if err != nil {
		return err
	}
	parents, _, err := wtsync.Parents(root, r.trunkSHA, worktrees)
	if err != nil {
		return err
	}
	if parent, ok := parents[b]; ok {
		base, err := git.Run(root, "merge-base", "refs/heads/"+parent, sb.tip)
		if err != nil {
			return fmt.Errorf("its merge-base with %s could not be read: %w", parent, err)
		}
		sb.parent, sb.sha, sb.label = parent, base, "its merge-base with "+parent
		return nil
	}
	base, err := git.Run(root, "merge-base", r.trunkSHA, sb.tip)
	if err != nil {
		return fmt.Errorf("its base on trunk could not be read: %w", err)
	}
	sb.sha, sb.label = base, "its own base on trunk"
	return nil
}

// noMergeAbove refuses a range from the base to the tip that holds a merge:
// a replay of it would flatten the merge, and take in what it merged.
func (r *RunPlan) noMergeAbove(sb stepsBase) error {
	n, err := git.Run(r.ctx.Repo.MainRoot, "rev-list", "--merges", "--count", sb.sha+".."+sb.tip)
	if err != nil {
		return fmt.Errorf("the merges above %s could not be counted: %w", git.ShortID(sb.sha, 7), err)
	}
	if n != "0" {
		return fmt.Errorf("%s merge commit(s) sit between %s and the branch's tip, and a replay would flatten them: rebase the branch first, then run wt sync steps again",
			n, git.ShortID(sb.sha, 7))
	}
	return nil
}

// recordedBaseDoubt is why the recorded base is not to be trusted, empty
// when the branch has only grown since the run that recorded owed: the tip
// that run left and its base are both under tip.
func recordedBaseDoubt(rp *repo.Repo, owed *wtsync.Owed, tip string) (string, error) {
	if owed.Tip == "" {
		return "the record names no tip the last run left (an older wt wrote it)", nil
	}
	for _, c := range []struct{ sha, gone, apart string }{
		{owed.Tip, "the branch no longer extends what the last run left (%s, which this repository no longer has)",
			"the branch no longer extends what the last run left (%s)"},
		{owed.Base, "the base the last run rebased onto (%s) is gone from this repository",
			"the base the last run rebased onto (%s) is not under the branch"},
	} {
		_, found, err := rp.ResolveRef(c.sha)
		if err != nil {
			return "", err
		}
		if !found {
			return fmt.Sprintf(c.gone, git.ShortID(c.sha, 7)), nil
		}
		_, err = git.Run(rp.MainRoot, "merge-base", "--is-ancestor", c.sha, tip)
		code, err := git.Answer(err, 1)
		if err != nil {
			return "", err
		}
		if code == 1 {
			return fmt.Sprintf(c.apart, git.ShortID(c.sha, 7)), nil
		}
	}
	return "", nil
}

// differs is why now is not the read preflight acted on; empty when it is.
func (sb stepsBase) differs(now stepsBase) string {
	switch {
	case sb.tip != now.tip:
		return fmt.Sprintf("the branch moved from %s to %s", git.ShortID(sb.tip, 7), git.ShortID(now.tip, 7))
	case sb.owed != now.owed:
		return "what is owed was changed by another run"
	case sb.parent != now.parent:
		return fmt.Sprintf("its stack parent changed from %q to %q", sb.parent, now.parent)
	case sb.sha != now.sha:
		return fmt.Sprintf("its base changed from %s to %s", git.ShortID(sb.sha, 7), git.ShortID(now.sha, 7))
	}
	return ""
}

// lockedStepsBase reads the base again under the lock, and says why not when
// anything it was chosen from differs from what preflight used.
func (r *RunPlan) lockedStepsBase(b string, p *participant) (stepsBase, string) {
	owed, err := wtsync.ReadOwed(r.ctx.Repo.MainRoot, b)
	if err != nil {
		return stepsBase{}, "what the last run left owed could not be read: " + err.Error()
	}
	now, err := r.readStepsBase(b, p.wt.Path, owed)
	if err != nil {
		return stepsBase{}, err.Error()
	}
	if why := r.steps.differs(now); why != "" {
		return stepsBase{}, "changed since triage: " + why + "; nothing is rebased: run wt sync steps again"
	}
	return now, ""
}
