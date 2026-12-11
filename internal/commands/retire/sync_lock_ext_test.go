package retire_test

import (
	"bytes"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/anlindstrom/wt/internal/agents"
	"github.com/anlindstrom/wt/internal/commands/kit"
	"github.com/anlindstrom/wt/internal/commands/provision/provisiontest"
	"github.com/anlindstrom/wt/internal/commands/retire"
	"github.com/anlindstrom/wt/internal/commands/retire/retiretest"
	"github.com/anlindstrom/wt/internal/commands/testkit"
	"github.com/anlindstrom/wt/internal/github"
	"github.com/anlindstrom/wt/internal/wtsync"
)

// A worktree a wt sync run holds stays where the run expects it: a sweep
// keeps it and says why, wt remove refuses, and --force=lock is what goes
// past.
func TestRemovalLeavesAWorktreeASyncRunHolds(t *testing.T) {
	t.Parallel()
	ctx, _, _ := testkit.SweepRepo(t)
	path := provisiontest.MergedWorktree(t, ctx, "fix/held")
	gitDir, err := wtsync.GitDir(path)
	if err != nil {
		t.Fatal(err)
	}
	lock, err := wtsync.Acquire(gitDir, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = lock.Release() })

	sweep := retire.SweepOptions{NoFetch: true, Agents: []agents.Agent{}, PRs: map[string]github.PR{}}
	p, err := retiretest.SweepPlanJSON(t, ctx, sweep)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Items) != 1 || !slices.Contains(p.Items[0].Kept, retire.KeptSyncRun) ||
		!strings.Contains(p.Items[0].Reason, "wt sync run") {
		t.Fatalf("the plan must keep the worktree for the run: %+v", p.Items)
	}
	if _, human, err := retiretest.SweepJSON(t, ctx, sweep); err != nil || !testkit.Exists(path) {
		t.Fatalf("a sweep must leave it: %v\n%s", err, human)
	}

	var buf bytes.Buffer
	remove := retire.RemoveOptions{Agents: []agents.Agent{}}
	if err := retire.RemoveAt(ctx, path, remove, &buf); err == nil || !strings.Contains(err.Error(), "wt sync run") ||
		!testkit.Exists(path) {
		t.Fatalf("wt remove must refuse for the run: %v\n%s", err, buf.String())
	}
	remove.Force = kit.ForceLock
	if err := retire.RemoveAt(ctx, path, remove, &buf); err != nil || testkit.Exists(path) {
		t.Fatalf("--force=lock goes past it: %v\n%s", err, buf.String())
	}
}
