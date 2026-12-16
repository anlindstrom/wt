package commands

import (
	"errors"
	"slices"
	"time"

	"github.com/anlindstrom/wt/internal/commands/kit"
	"github.com/anlindstrom/wt/internal/git"
	"github.com/anlindstrom/wt/internal/repo"
	"github.com/anlindstrom/wt/internal/reposel"
)

// checkout is what a git status says of a checkout's uncommitted work, in the
// words of wt status and the JSON outputs.
type checkout string

const (
	checkoutClean checkout = "clean"
	// checkoutDirty is a changed file, or an untracked one git does not
	// ignore.
	checkoutDirty checkout = "dirty"
	// checkoutUnknown is a status that had not answered by its deadline.
	checkoutUnknown    checkout = "unknown"
	checkoutUnreadable checkout = "unreadable"
)

// checkoutOf is the checkout a repo.Dirty or DirtyWithin answer describes.
func checkoutOf(dirty bool, err error) checkout {
	var gerr *git.Error
	switch {
	case errors.As(err, &gerr) && gerr.TimedOut:
		return checkoutUnknown
	case err != nil:
		return checkoutUnreadable
	case dirty:
		return checkoutDirty
	}
	return checkoutClean
}

// mark is the checkout as the CHANGED column puts it after the age.
func (c checkout) mark() string {
	switch c {
	case checkoutDirty:
		return "*"
	case checkoutUnknown:
		return "?"
	case checkoutUnreadable:
		return "unreadable"
	}
	return ""
}

// statusDeadline is how long a listing waits for the git statuses of all its
// checkouts together: a slow one is unknown, as a slow claude costs the
// SESSION column and not the listing.
const statusDeadline = 2 * time.Second

// readCheckouts is the checkout at each of paths, reposel.GitWorkers statuses
// at a time, all within one statusDeadline.
func readCheckouts(paths []string) []checkout {
	deadline := time.Now().Add(statusDeadline)
	return reposel.Each(paths, reposel.GitWorkers, func(path string) checkout {
		left := time.Until(deadline)
		if left <= 0 {
			return checkoutUnknown
		}
		return checkoutOf(repo.DirtyWithin(path, false, left))
	})
}

// changedCell is a row's CHANGED column: how long ago its HEAD commit was
// written, or a dash without a date, then the checkout's mark.
func changedCell(written, now time.Time, c checkout) string {
	age := "-"
	if !written.IsZero() {
		age = kit.ShortAge(written, now)
	}
	if c.mark() == "" {
		return age
	}
	return age + " " + c.mark()
}

// unknownCheckoutLine is the legend line for a listing where a status did not
// answer in time, and "" where every one did.
func unknownCheckoutLine(checkouts []checkout) string {
	if !slices.Contains(checkouts, checkoutUnknown) {
		return ""
	}
	return checkoutUnknown.mark() + "  git status did not answer within " + statusDeadline.String() +
		", so whether the checkout holds uncommitted work is not known"
}
