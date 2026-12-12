package retire_test

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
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
	"github.com/anlindstrom/wt/internal/gittest"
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

// A removal holds the worktree's wt-sync.lock from its last check to its
// end: a run that tries to start there meanwhile is refused and told it is
// a removal, and no lock is left behind, whether git deletes the checkout,
// refuses to, or it goes into a quarantine.
func TestARemovalHoldsTheSyncLockUntilItEnds(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name       string
		gitRefuses bool
		quarantine bool
	}{
		{name: "removed"},
		{name: "refused by git", gitRefuses: true},
		{name: "quarantined", quarantine: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx, path := provisiontest.SafetyWorktree(t, "fix/held-by-removal")
			gitDir, err := wtsync.GitDir(path)
			if err != nil {
				t.Fatal(err)
			}
			var runErr error
			opts := retire.RemoveOptions{Agents: []agents.Agent{}, AfterFinalCheck: func() {
				lock, err := wtsync.Acquire(gitDir, time.Now())
				if err == nil {
					_ = lock.Release()
				}
				runErr = err
				if tc.gitRefuses {
					testkit.MustWrite(t, filepath.Join(path, "late.txt"), "written after the check")
				}
			}}
			leftAt := []string{gitDir}
			if tc.quarantine {
				opts.Quarantine = testkit.TrashFor(t, ctx)
				leftAt = append(leftAt, filepath.Join(opts.Quarantine, "admin"))
			}
			var buf bytes.Buffer
			if err := retire.RemoveAt(ctx, path, opts, &buf); (err != nil) != tc.gitRefuses {
				t.Fatalf("RemoveAt = %v\n%s", err, buf.String())
			}
			var held *wtsync.LockHeld
			if !errors.As(runErr, &held) || !strings.Contains(runErr.Error(), "wt remove") {
				t.Errorf("a run starting during the removal got %v, want the lock held by wt remove", runErr)
			}
			for _, dir := range leftAt {
				if testkit.Exists(filepath.Join(dir, wtsync.LockName)) {
					t.Errorf("the removal left its lock in %s\n%s", dir, buf.String())
				}
			}
		})
	}
}

// A removal that was killed leaves a lock nothing holds: running it again
// takes it over rather than refusing for it.
func TestARemovalTakesOverTheLockAKilledRemovalLeft(t *testing.T) {
	t.Parallel()
	ctx, path := provisiontest.SafetyWorktree(t, "fix/killed-removal")
	gitDir, err := wtsync.GitDir(path)
	if err != nil {
		t.Fatal(err)
	}
	testkit.WriteRemovalLock(t, gitDir, gittest.DeadPID(t))
	var buf bytes.Buffer
	if err := retire.RemoveAt(ctx, path, retire.RemoveOptions{Agents: []agents.Agent{}}, &buf); err != nil || testkit.Exists(path) {
		t.Fatalf("RemoveAt = %v\n%s", err, buf.String())
	}
}

// Interrupted between its last check and the delete, a removal lets the lock
// go.
func TestAnInterruptedRemovalLetsTheSyncLockGo(t *testing.T) {
	t.Parallel()
	testkit.AssertInterruptFreesSyncLock(t, func() (string, func()) {
		ctx, path := provisiontest.SafetyWorktree(t, "fix/interrupted")
		opts := retire.RemoveOptions{Agents: []agents.Agent{}, AfterFinalCheck: func() { select {} }}
		return path, func() { _ = retire.RemoveAt(ctx, path, opts, os.Stderr) }
	})
}
