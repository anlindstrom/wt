package repo

import (
	"errors"
	"fmt"
	"strings"

	"github.com/anlindstrom/wt/internal/git"
)

// Why FastForwardBranch left a branch where it was. All but SkipInUse are
// printed by --json, as trunkSync.skippedReason.
const (
	// SkipInUse is a worktree using the branch, with no CheckoutBusy.
	SkipInUse = "inUse"
	// SkipDirty is its checkout with changes, untracked files included.
	SkipDirty = "dirty"
	// SkipOperation is a rebase, merge, cherry-pick, revert or bisect in
	// progress on it.
	SkipOperation = "operation"
	// SkipSession is a checkout CheckoutBusy gave a reason not to change.
	SkipSession = "session"
	// SkipNotFastForward is a branch that moved, or was checked out or
	// switched away from, between the check and the update.
	SkipNotFastForward = "notFastForward"
	// SkipFailed is the update failing, git refusing it, or one not safe to
	// try: the branch checked out in more than one worktree.
	SkipFailed = "failed"
)

// FastForward is what FastForwardBranch did. Neither Moved nor a Skip is a
// branch that Apply would have moved.
type FastForward struct {
	Moved bool
	Skip  string
	// Detail is the rest of the sentence "left where it is: ...", empty for
	// SkipInUse, whose worktree is Use.
	Detail string
	Use    BranchUse
}

// FastForwardOptions tunes FastForwardBranch.
type FastForwardOptions struct {
	// Apply moves the branch; false only says what would happen.
	Apply bool
	// CheckoutBusy is why the one clean checkout the branch is on must not
	// change now, "" when it may. Nil leaves a branch in use where it is.
	CheckoutBusy func(path string) string
	// Message is the reflog's, for a branch checked out nowhere.
	Message string
	// BeforeUpdate is a test's way in between the checks and the update.
	BeforeUpdate func()
}

// FastForwardBranch moves a local branch from the commit the caller read it at
// to one that contains it. Checked out nowhere, the ref is moved by
// compare-and-swap; checked out once, git merge --ff-only moves it there.
func (r *Repo) FastForwardBranch(branch, from, to string, o FastForwardOptions) FastForward {
	worktrees, err := r.Worktrees()
	if err != nil {
		return FastForward{Skip: SkipFailed, Detail: "cannot list the worktrees: " + git.Reason(err)}
	}
	if use, used := worktrees.Users()[branch]; used && o.CheckoutBusy == nil {
		return FastForward{Skip: SkipInUse, Use: use}
	}
	checkout, skipped := worktrees.freeCheckout(branch, o.CheckoutBusy)
	if skipped.Skip != "" || !o.Apply {
		return skipped
	}
	if o.BeforeUpdate != nil {
		o.BeforeUpdate()
	}
	if checkout != "" {
		err = FastForwardCheckout(checkout, branch, to)
	} else {
		// The swap guards the commit, not a checkout made since the listing,
		// whose files would not follow the ref.
		if users, err := r.BranchUsers(); err != nil || users[branch].Path != "" {
			return FastForward{Skip: SkipNotFastForward, Detail: "it was checked out while wt was updating it"}
		}
		_, err = git.Run(r.MainRoot, "update-ref", "-m", o.Message, "refs/heads/"+branch, to, from)
	}
	if err == nil {
		return FastForward{Moved: true}
	}
	if errors.As(err, new(*offBranchError)) {
		return FastForward{Skip: SkipNotFastForward, Detail: err.Error()}
	}
	if now, _, rerr := r.ResolveRef("refs/heads/" + branch); rerr == nil && now != from {
		return FastForward{Skip: SkipNotFastForward, Detail: "it moved while wt was updating it"}
	}
	detail := git.Reason(err)
	if checkout != "" {
		// git names the files in the way of a merge on the lines after its first.
		detail = strings.Join(strings.Fields(err.Error()), " ")
	}
	return FastForward{Skip: SkipFailed, Detail: detail}
}

// FastForwardCheckout moves the branch checked out at path to a commit that
// contains it, files and all, or touches nothing. HEAD is checked first, since
// merge moves whatever HEAD is on.
func FastForwardCheckout(path, branch, to string) error {
	if _, on := OnBranch(path, branch); !on {
		return &offBranchError{path, branch}
	}
	_, err := git.Run(path, "merge", "--ff-only", "--no-overwrite-ignore", "--quiet", to)
	return err
}

// offBranchError is a checkout switched away from the branch to move.
type offBranchError struct{ path, branch string }

func (e *offBranchError) Error() string {
	return fmt.Sprintf("%s is no longer on %s", e.path, e.branch)
}

// freeCheckout is the one checkout branch is on, "" for none, or why the
// branch cannot be fast-forwarded where it is.
func (w Worktrees) freeCheckout(branch string, busy func(path string) string) (path string, skipped FastForward) {
	var checkouts []string
	for _, wt := range w {
		for _, h := range wt.Holds {
			if h.Branch == branch {
				return "", FastForward{Skip: SkipOperation, Detail: "a " + h.By + " holds it at " + wt.Path}
			}
		}
		if wt.Branch == branch {
			checkouts = append(checkouts, wt.Path)
		}
	}
	switch len(checkouts) {
	case 0:
		return "", FastForward{}
	case 1:
		return checkouts[0], checkoutSkip(checkouts[0], busy)
	}
	// A merge in one would leave the others' files behind.
	return "", FastForward{Skip: SkipFailed, Detail: "it is checked out in more than one worktree"}
}

// checkoutSkip is why the checkout at path cannot take a fast-forward: an
// operation in progress, changes of any kind, or what busy says.
func checkoutSkip(path string, busy func(path string) string) FastForward {
	if op, err := OperationInProgress(path); err != nil {
		return FastForward{Skip: SkipFailed, Detail: "cannot read " + path + ": " + git.Reason(err)}
	} else if op != "" {
		return FastForward{Skip: SkipOperation, Detail: "a " + op + " is in progress at " + path}
	}
	// Untracked files named explicitly: status.showUntrackedFiles=no would
	// hide them.
	changes, err := git.Run(path, "--no-optional-locks", "status", "--porcelain", "--untracked-files=normal")
	if err != nil {
		return FastForward{Skip: SkipFailed, Detail: "cannot read " + path + ": " + git.Reason(err)}
	}
	if changes != "" {
		return FastForward{Skip: SkipDirty, Detail: path + " has changes or untracked files"}
	}
	if why := busy(path); why != "" {
		return FastForward{Skip: SkipSession, Detail: why}
	}
	return FastForward{}
}
