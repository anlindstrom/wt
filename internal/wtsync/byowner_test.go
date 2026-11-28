package wtsync

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/anlindstrom/wt/internal/gittest"
)

// A fixup is not said to fold when one above it is not certain to: the fold
// takes them all or stops.
func TestDriftFixupsPromisesAFoldOnlyForAllOfThem(t *testing.T) {
	t.Parallel()
	dir, base, commits := fixupRepo(t)
	gitIn(t, dir, "checkout", "-q", "feature")
	for _, file := range []string{"one.txt", "two.txt"} {
		gittest.WriteFile(t, filepath.Join(dir, file), "changed\n")
	}
	line := Line{Branch: "feature", Base: base, Head: commits[1], Commits: commits}
	drift, why, err := ReadDrift(dir, dir, line, nil)
	if err != nil || why != "" {
		t.Fatal(why, err)
	}
	asked := 0
	fixups, err := drift.Fixups(dir, func(Prospect) (Probe, error) {
		if asked++; asked == 1 {
			return Probe{Verdict: ProbeFolds, Needs: -1}, nil
		}
		return Probe{Verdict: ProbeCannotTell, Needs: -1, Why: "the top conflicts"}, nil
	})
	if err != nil || len(fixups) != 2 {
		t.Fatal(fixups, err)
	}
	if first := fixups[0].Fold; first.Verdict != ProbeCannotTell || !strings.Contains(first.Why, "the top conflicts") {
		t.Errorf("%+v", first)
	}
}
