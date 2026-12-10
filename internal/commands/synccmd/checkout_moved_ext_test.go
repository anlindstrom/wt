package synccmd_test

import (
	"bytes"
	"strings"
	"testing"

	"github.com/anlindstrom/wt/internal/agents"
	"github.com/anlindstrom/wt/internal/commands/provision/provisiontest"
	"github.com/anlindstrom/wt/internal/commands/synccmd"
	"github.com/anlindstrom/wt/internal/commands/synccmd/synccmdtest"
	"github.com/anlindstrom/wt/internal/commands/testkit"
)

// allRefs is every ref of the repository with the commit it names.
func allRefs(t *testing.T, main string) string {
	t.Helper()
	return testkit.GitOut(t, main, "for-each-ref", "--format=%(refname) %(objectname)")
}

// The worktree is switched to another branch between triage and the lock. A
// rebase moves whatever the worktree has checked out, so the run moves no
// ref: not the branch it selected, and not the one checked out now.
func TestSyncRunMovesNoRefWhenTheWorktreeSwitchedBranchBeforeTheLock(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration: a sync run over real repositories and worktrees")
	}
	ctx, bump := provisiontest.RunFixture(t, false)
	main := ctx.Repo.MainRoot
	var before string
	opts := synccmdtest.NoAgents()
	// The second listing is the last thing before the lock.
	opts.Relist = func() ([]agents.Agent, error) {
		testkit.GitOut(t, bump, "checkout", "-q", "-b", "elsewhere")
		before = allRefs(t, main)
		return []agents.Agent{}, nil
	}
	var out bytes.Buffer
	err := synccmd.SyncRebase(ctx, []string{"bump"}, opts, &out)
	if err == nil || !strings.Contains(out.String(), "no longer on feat_wt/bump") {
		t.Errorf("err %v\n%s", err, out.String())
	}
	if after := allRefs(t, main); after != before {
		t.Fatalf("refs moved:\nbefore:\n%s\nafter:\n%s\n%s", before, after, out.String())
	}
}

// A commit lands on the branch between triage and the lock: the row the run
// printed, and the verdict it reached, describe the commit before it, so the
// run refuses and moves no ref.
func TestSyncRunRefusesABranchThatMovedSinceTriage(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration: a sync run over real repositories and worktrees")
	}
	ctx, bump := provisiontest.RunFixture(t, false)
	main := ctx.Repo.MainRoot
	var before string
	opts := synccmdtest.NoAgents()
	// The second listing is the last thing before the lock.
	opts.Relist = func() ([]agents.Agent, error) {
		testkit.GitOut(t, bump, "commit", "-q", "--allow-empty", "-m", "landed since triage")
		before = allRefs(t, main)
		return []agents.Agent{}, nil
	}
	var out bytes.Buffer
	err := synccmd.SyncRebase(ctx, []string{"bump"}, opts, &out)
	if err == nil || !strings.Contains(out.String(), "refused: bump: changed since triage: feat_wt/bump moved") {
		t.Errorf("err %v\n%s", err, out.String())
	}
	if after := allRefs(t, main); after != before {
		t.Fatalf("refs moved:\nbefore:\n%s\nafter:\n%s", before, after)
	}
}
