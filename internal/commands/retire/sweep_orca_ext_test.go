package retire_test

import (
	"bytes"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/anlindstrom/wt/internal/agents"
	"github.com/anlindstrom/wt/internal/commands/retire"
	"github.com/anlindstrom/wt/internal/commands/retire/retiretest"
	"github.com/anlindstrom/wt/internal/commands/testkit"
	"github.com/anlindstrom/wt/internal/github"
)

// Orca stores the path of each worktree it makes, and removes the worktree
// and its branch itself: a merged one is kept, and the row says whose it is.
func TestSweepLeavesOrcasWorktreesToOrca(t *testing.T) {
	// Not parallel: testkit.Orca sets HOME.
	home := testkit.Orca(t, "", "")
	ctx, main, _ := testkit.SweepRepo(t)
	testkit.BranchWithWork(t, main, "someone/fix-login", 1)
	testkit.LandOnMain(t, main, "someone/fix-login")
	path := filepath.Join(home, "orca", "workspaces", "demo", "fix-login")
	testkit.GitIn(t, main, "worktree", "add", "-q", path, "someone/fix-login")
	opts := retire.SweepOptions{NoFetch: true, Agents: []agents.Agent{}, PRs: map[string]github.PR{}}

	plan, err := retiretest.SweepPlanJSON(t, ctx, opts)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Items) != 1 {
		t.Fatalf("%d items, want the one worktree", len(plan.Items))
	}
	if it := plan.Items[0]; it.Category != retire.SweepInUse || !slices.Equal(it.Kept, []string{"orcaWorkspace"}) {
		t.Fatalf("the plan has it as %s, kept for %v; want it kept as orcaWorkspace", it.Category, it.Kept)
	}
	if !strings.Contains(plan.Items[0].Reason, "Orca") {
		t.Errorf("the row must say Orca removes it: %q", plan.Items[0].Reason)
	}
	if _, human, err := retiretest.SweepJSON(t, ctx, opts); err != nil || !testkit.Exists(path) {
		t.Errorf("the sweep must leave the worktree: %v\n%s", err, human)
	}
	testkit.GitIn(t, main, "rev-parse", "--verify", "-q", "refs/heads/someone/fix-login")
}

// Orca's settings that cannot be read may hide one of its worktrees in a
// directory of its own: the sweep goes on, and says so once.
func TestSweepWarnsOnceWhenOrcasSettingsCannotBeRead(t *testing.T) {
	_, db := testkit.OrcaHome(t)
	testkit.OrcaSQL(t, db, "create table other (x);")
	ctx, main, _ := testkit.SweepRepo(t)
	var warned bytes.Buffer
	ctx.WarnTo(&warned)
	testkit.BranchWithWork(t, main, "fix_wt/done", 1)
	testkit.LandOnMain(t, main, "fix_wt/done")
	opts := retire.SweepOptions{NoFetch: true, Agents: []agents.Agent{}, PRs: map[string]github.PR{}}

	if _, err := retiretest.SweepPlanJSON(t, ctx, opts); err != nil {
		t.Fatal(err)
	}
	if _, _, err := retiretest.SweepJSON(t, ctx, opts); err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(warned.String(), "cannot read Orca's settings"); n != 1 {
		t.Errorf("warned %d times, want once:\n%s", n, warned.String())
	}
}
