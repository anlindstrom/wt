package retire

import (
	"bytes"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/anlindstrom/wt/internal/commands/provision/provisiontest"
	"github.com/anlindstrom/wt/internal/commands/testkit"
	"github.com/anlindstrom/wt/internal/gittest"
)

// A plain removal that git refuses after wt took a stale lock off the
// checkout puts the lock back, with the reason it had: the worktree stays,
// and stays locked.
func TestRemovePutsTheLockBackWhenGitThenRefusesTheRemoval(t *testing.T) {
	t.Parallel()
	ctx, path := provisiontest.SafetyWorktree(t, "fix/relock")
	reason := fmt.Sprintf("session gone (pid %d)", gittest.DeadPID(t))
	testkit.GitIn(t, ctx.Repo.MainRoot, "worktree", "lock", "--reason", reason, path)
	// An untracked file written after the last check: git refuses the removal.
	late := func() { testkit.MustWrite(t, filepath.Join(path, "late.txt"), "written after the check") }

	var buf bytes.Buffer
	if err := RemoveAt(ctx, path, RemoveOptions{AfterFinalCheck: late}, &buf); err == nil {
		t.Fatalf("the removal went through:\n%s", buf.String())
	}
	if wt := worktreeRecord(ctx, path); !wt.Locked || wt.LockReason != reason {
		t.Errorf("the checkout is left locked=%v with reason %q, want its lock back\n%s", wt.Locked, wt.LockReason, buf.String())
	}
	if !strings.Contains(buf.String(), "- released a stale lock: ") || !strings.Contains(buf.String(), "- put the lock back: ") {
		t.Errorf("the lock was not released and put back in the open:\n%s", buf.String())
	}
}
