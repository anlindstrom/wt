package wtsync

import (
	"slices"
	"strings"
	"testing"
)

// A stop's conflicts are read where its commit is of the line and HEAD is on
// top of the handed HEAD or the amend. A commit git cannot read is neither: the
// refusal gives what git said.
func TestConflictedAtReadsAStopOnTopOfTheHandover(t *testing.T) {
	t.Parallel()
	d, _ := resumingDriver(t)
	tip := gitIn(t, d.req.Path, "rev-parse", "HEAD")
	below := gitIn(t, d.req.Path, "rev-parse", "HEAD~3")
	gitIn(t, d.req.Path, "checkout", "-q", "--detach", below)
	missing := strings.Repeat("1", 40)
	for _, tc := range []struct {
		name, handed, amended, line string
		paths                       []string
		refusal                     string
	}{
		{"on top of the amend, the handed HEAD unreadable", missing, below, tip, []string{"a.txt"}, ""},
		{"the handed HEAD unreadable", missing, "", tip, nil, missing},
		{"below the handed HEAD", tip, "", tip, nil, "on top of neither"},
		{"the line unreadable", tip, "", missing, nil, missing},
	} {
		d.req.Handed.Head, d.req.Edit, d.old = tc.handed, &EditStop{Amended: tc.amended}, tc.line
		paths, err := d.conflictedAt(Progress{Commit: tip})
		if !slices.Equal(paths, tc.paths) || (err != nil) != (tc.refusal != "") || err != nil && !strings.Contains(err.Error(), tc.refusal) {
			t.Errorf("%s: %v, %v; want %v, refusal %q", tc.name, paths, err, tc.paths, tc.refusal)
		}
	}
}
