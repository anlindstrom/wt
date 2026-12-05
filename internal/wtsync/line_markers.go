package wtsync

import "slices"

// Markers is which kinds of fold commits a line has, by subject alone,
// whether or not what they name resolves.
type Markers struct {
	// Fold is a fixup!, squash! or amend! commit.
	Fold, Move, Order bool
}

// LineMarkers reads the Markers of commits.
func LineMarkers(dir string, commits []string) (Markers, error) {
	all, err := readMoveCommits(dir, commits)
	has := func(is func(string) bool) bool {
		return slices.ContainsFunc(all, func(c moveCommit) bool { return is(c.subject) })
	}
	return Markers{
		Fold:  has(func(s string) bool { _, ok := foldName(s); return ok }),
		Move:  has(isMove),
		Order: has(isOrder),
	}, err
}
