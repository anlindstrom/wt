package retire_test

import (
	"slices"
	"testing"
	"time"

	"github.com/anlindstrom/wt/internal/agents"
	"github.com/anlindstrom/wt/internal/commands/provision/provisiontest"
	"github.com/anlindstrom/wt/internal/commands/retire"
	"github.com/anlindstrom/wt/internal/commands/retire/retiretest"
	"github.com/anlindstrom/wt/internal/commands/testkit"
	"github.com/anlindstrom/wt/internal/github"
)

// Trunk contains a branch from the moment it is cut from it. A worktree
// nothing was committed on yet is not a merged one, whether or not its
// branch was renamed or brought up to a newer trunk since: the plan keeps it
// and says why, and the sweep leaves it.
func TestSweepKeepsAWorktreeNothingWasCommittedOn(t *testing.T) {
	t.Parallel()
	for _, how := range []string{"as made", "its branch renamed", "rebased onto a newer trunk"} {
		t.Run(how, func(t *testing.T) {
			t.Parallel()
			ctx, main, _ := testkit.SweepRepo(t)
			_, path := provisiontest.SafetyWorktreeIn(t, ctx, "fix/just-made")
			switch how {
			case "its branch renamed":
				testkit.GitIn(t, path, "branch", "-m", "fix_wt/renamed")
			case "rebased onto a newer trunk":
				testkit.AddWork(t, main, "main", 1)
				testkit.GitIn(t, main, "push", "-q", "origin", "main")
				testkit.GitIn(t, main, "fetch", "-q", "origin")
				testkit.GitIn(t, path, "rebase", "-q", "origin/main")
			}
			opts := retire.SweepOptions{NoFetch: true, Agents: []agents.Agent{}, PRs: map[string]github.PR{}}

			plan, err := retiretest.SweepPlanJSON(t, ctx, opts)
			if err != nil {
				t.Fatal(err)
			}
			if len(plan.Items) != 1 {
				t.Fatalf("%d items, want the one worktree", len(plan.Items))
			}
			if it := plan.Items[0]; it.Category != retire.SweepInUse || !slices.Equal(it.Kept, []string{"notStarted"}) {
				t.Fatalf("the plan has it as %s, kept for %v; want it kept as notStarted", it.Category, it.Kept)
			}
			if _, human, err := retiretest.SweepJSON(t, ctx, opts); err != nil || !testkit.Exists(path) {
				t.Errorf("the sweep must leave the worktree: %v\n%s", err, human)
			}
		})
	}
}

// A branch trunk was fast-forwarded to has every commit it was ever at on
// trunk's own line, as a worktree nothing was committed on has. Its commits
// were its own before they were trunk's: it is merged work, and swept.
func TestSweepTakesAWorktreeTrunkWasFastForwardedTo(t *testing.T) {
	t.Parallel()
	ctx, main, _ := testkit.SweepRepo(t)
	_, path := provisiontest.SafetyWorktreeIn(t, ctx, "fix/landed")
	branch := testkit.GitOut(t, path, "rev-parse", "--abbrev-ref", "HEAD")
	testkit.CommitOn(t, main, branch, "work", time.Now())
	later := time.Now().Add(time.Hour)
	testkit.GitAt(t, main, later, "merge", "-q", "--ff-only", branch)
	testkit.GitAt(t, main, later, "push", "-q", "origin", "main")
	testkit.GitAt(t, main, later, "fetch", "-q", "origin")

	plan, err := retiretest.SweepPlanJSON(t, ctx, retire.SweepOptions{NoFetch: true, Agents: []agents.Agent{}, PRs: map[string]github.PR{}})
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Items) != 1 || plan.Items[0].Category != retire.SweepRemove {
		t.Fatalf("the plan must remove the merged worktree: %+v", plan.Items)
	}
}
