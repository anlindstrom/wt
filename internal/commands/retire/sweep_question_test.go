package retire

import (
	"bytes"
	"strings"
	"testing"

	"github.com/anlindstrom/wt/internal/agents"
	"github.com/anlindstrom/wt/internal/commands/testkit"
)

// A branch in no worktree is read again once the question is answered: one
// that is no longer done is kept, and the line says what became of it.
func TestSweepKeepsABranchThatStoppedBeingDoneWhileThePromptWasOpen(t *testing.T) {
	t.Parallel()
	merged := func(t *testing.T, main string) {
		testkit.BranchWithWork(t, main, "done-work", 1)
		testkit.LandOnMain(t, main, "done-work")
	}
	for name, c := range map[string]struct {
		prepare, change func(t *testing.T, main string)
		want            string
	}{
		"origin's HEAD names it": {merged,
			func(t *testing.T, main string) {
				testkit.GitIn(t, main, "push", "-q", "origin", "done-work")
				testkit.GitIn(t, main, "remote", "set-head", "origin", "done-work")
			},
			"origin's HEAD names it now"},
		"trunk lost the commits it had under new ids": {
			func(t *testing.T, main string) {
				testkit.GitIn(t, main, "checkout", "-q", "-b", "done-work")
				CommitFile(t, main, "one")
				testkit.GitIn(t, main, "checkout", "-q", "main")
				GoneUpstream(t, main, "done-work")
				RebasedOntoOrigin(t, main, "done-work")
			},
			func(t *testing.T, main string) { undoLastOnTrunk(t, main) },
			"its commits are no longer all on origin/main"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx, main, _ := testkit.SweepRepo(t)
			c.prepare(t, main)
			var before string
			var buf bytes.Buffer
			err := Sweep(ctx, SweepOptions{Agents: []agents.Agent{}, Confirm: func(p SweepPlan) bool {
				if len(p.Delete) != 1 || p.Delete[0].Name != "done-work" {
					t.Errorf("the plan deletes %v, want done-work", branchNames(p.Delete))
				}
				c.change(t, main)
				before = testkit.RepoState(t, main)
				return true
			}}, &buf)
			if before == "" {
				t.Fatalf("nothing was asked: %v\n%s", err, buf.String())
			}
			if err == nil {
				t.Error("a kept branch must make the sweep fail")
			}
			if diff := testkit.StateDiff(before, testkit.RepoState(t, main)); diff != "" {
				t.Errorf("the sweep changed the repository:\n%s", diff)
			}
			if want := "- kept done-work: " + c.want; !strings.Contains(buf.String(), want+"\n") {
				t.Errorf("want %q:\n%s", want, buf.String())
			}
		})
	}
}

// undoLastOnTrunk takes the newest commit off trunk, here and on origin.
func undoLastOnTrunk(t *testing.T, main string) {
	t.Helper()
	testkit.GitIn(t, main, "reset", "-q", "--hard", "main~1")
	testkit.GitIn(t, main, "push", "-q", "--force", "origin", "main")
}
