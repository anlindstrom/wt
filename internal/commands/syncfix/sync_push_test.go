package syncfix

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/anlindstrom/wt/internal/commands/synccmd/synccmdtest"
	"github.com/anlindstrom/wt/internal/commands/syncrun"
	"github.com/anlindstrom/wt/internal/commands/testkit"
	"github.com/anlindstrom/wt/internal/wtsync"
)

func TestSyncResumePushesWithPush(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration: real repositories with an origin to push to")
	}
	ctx, bump, _, _ := synccmdtest.HandedOver(t)
	bare := testkit.PushOrigin(t, ctx)
	testkit.WriteFile(t, bump, "a.txt", "merged by hand\n")
	testkit.GitOut(t, bump, "add", "--", "a.txt")
	opts := noResumeAgents()
	opts.Push = syncrun.PushAlways
	var out bytes.Buffer
	if err := SyncResume(ctx, "bump", opts, &out); err != nil {
		t.Fatalf("err %v\n%s", err, out.String())
	}
	if !strings.Contains(out.String(), "✓ pushed feat_wt/bump") {
		t.Fatalf("out %s", out.String())
	}
	if !testkit.Pushed(t, bare, bump) {
		t.Fatal("origin does not have the resumed tip")
	}
}

func TestSyncResumeLetsItsLockGoBeforeItAsksToPush(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration: real repositories with an origin to push to")
	}
	ctx, bump, _, _ := synccmdtest.HandedOver(t)
	testkit.PushOrigin(t, ctx)
	testkit.WriteFile(t, bump, "a.txt", "merged by hand\n")
	testkit.GitOut(t, bump, "add", "--", "a.txt")
	gitDir, err := wtsync.GitDir(bump)
	if err != nil {
		t.Fatal(err)
	}
	asked := false
	opts := noResumeAgents()
	opts.ConfirmPush = func([]string) bool {
		asked = true
		if _, err := os.Stat(filepath.Join(gitDir, wtsync.LockName)); err == nil {
			t.Error("the push question was put with the worktree still locked")
		}
		return false
	}
	var out bytes.Buffer
	if err := SyncResume(ctx, "bump", opts, &out); err != nil {
		t.Fatalf("err %v\n%s", err, out.String())
	}
	if !asked {
		t.Fatalf("no push question was put:\n%s", out.String())
	}
}
