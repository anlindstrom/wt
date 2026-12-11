package quarantinecmd_test

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/anlindstrom/wt/internal/commands/provision/provisiontest"
	"github.com/anlindstrom/wt/internal/commands/quarantinecmd/quarantinecmdtest"
	"github.com/anlindstrom/wt/internal/commands/retire"
	"github.com/anlindstrom/wt/internal/commands/testkit"
	"github.com/anlindstrom/wt/internal/gittest"
	"github.com/anlindstrom/wt/internal/quarantine"
	"github.com/anlindstrom/wt/internal/wtsync"
)

// journalPoints is every journal write run makes, in order, given hooks
// that record them.
func journalPoints(run func(h *quarantine.Hooks)) []string {
	var points []string
	run(&quarantine.Hooks{AfterSave: func(_ *quarantine.Record, at string) error {
		points = append(points, at)
		return nil
	}})
	return points
}

// A move whose rename went through and whose fsync then failed has moved
// the checkout: the lock stays, so no prune can take the registration, and
// the run says it is partial.
func TestQuarantineKeepsTheLockWhenAMovedCheckoutFailsToSync(t *testing.T) {
	t.Parallel()
	ctx, path := provisiontest.SafetyWorktree(t, "fix/unsynced")
	dir := testkit.TrashFor(t, ctx)
	h := &quarantine.Hooks{AfterRename: func(to string) error {
		if to == filepath.Join(dir, "checkout") {
			return errors.New("fsync: input/output error")
		}
		return nil
	}}
	var res retire.RemoveResult
	var buf bytes.Buffer
	if err := retire.RemoveAt(ctx, path, retire.RemoveOptions{Quarantine: dir, QuarantineHooks: h, Result: &res}, &buf); err == nil {
		t.Fatalf("want an error\n%s", buf.String())
	}
	if res.Outcome != retire.RemovePartial || !res.CheckoutMoved {
		t.Errorf("result %+v", res)
	}
	list, _ := ctx.Repo.Worktrees()
	if wt, ok := list.ByPath(path); !ok || !wt.Locked {
		t.Fatalf("the registration must stay, locked: %+v", wt)
	}
	quarantinecmdtest.Restore(t, ctx, dir)
	testkit.AssertBack(t, ctx, path, dir, "ref: refs/heads/fix_wt/unsynced")
}

// A removal killed after its git dir moved leaves its wt-sync.lock in the
// quarantine; a restore puts the worktree back without it. One whose process
// still runs holds the worktree, and its lock stays.
func TestRestoreDropsOnlyTheLockAKilledRemovalLeft(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		pid  int
		left bool
	}{
		"killed":  {pid: gittest.DeadPID(t)},
		"running": {pid: os.Getpid(), left: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx, path := provisiontest.SafetyWorktree(t, "fix/"+name)
			gitDir, err := wtsync.GitDir(path)
			if err != nil {
				t.Fatal(err)
			}
			dir := testkit.TrashFor(t, ctx)
			var buf bytes.Buffer
			if err := retire.RemoveAt(ctx, path, retire.RemoveOptions{Quarantine: dir}, &buf); err != nil {
				t.Fatalf("RemoveAt: %v\n%s", err, buf.String())
			}
			testkit.WriteRemovalLock(t, filepath.Join(dir, "admin"), tc.pid)
			quarantinecmdtest.Restore(t, ctx, dir)
			testkit.AssertBack(t, ctx, path, dir, "ref: refs/heads/fix_wt/"+name)
			if left := testkit.Exists(filepath.Join(gitDir, wtsync.LockName)); left != tc.left {
				t.Errorf("the removal's lock is there after the restore: %v, want %v", left, tc.left)
			}
		})
	}
}
