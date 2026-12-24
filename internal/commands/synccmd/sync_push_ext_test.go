package synccmd_test

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/anlindstrom/wt/internal/commands/provision/provisiontest"
	"github.com/anlindstrom/wt/internal/commands/synccmd"
	"github.com/anlindstrom/wt/internal/commands/synccmd/synccmdtest"
	"github.com/anlindstrom/wt/internal/commands/syncrun"
	"github.com/anlindstrom/wt/internal/commands/testkit"
	"github.com/anlindstrom/wt/internal/wtsync"
)

func TestSyncRunPushesAFinishedWorktreeWithPush(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration: real repositories with an origin to push to")
	}
	ctx, bump := provisiontest.RunFixture(t, false)
	bare := testkit.PushOrigin(t, ctx)
	old := testkit.GitOut(t, bump, "rev-parse", "--short=7", "HEAD")
	opts := synccmdtest.NoAgents()
	opts.Push = syncrun.PushAlways
	var out bytes.Buffer
	if err := synccmd.SyncRebase(ctx, []string{"bump"}, opts, &out); err != nil {
		t.Fatalf("err %v\n%s", err, out.String())
	}
	if want := "✓ pushed feat_wt/bump  " + old + " → " + testkit.GitOut(t, bump, "rev-parse", "--short=7", "HEAD"); !strings.Contains(out.String(), want) {
		t.Fatalf("output lacks %q:\n%s", want, out.String())
	}
	if !testkit.Pushed(t, bare, bump) {
		t.Fatal("origin does not have the rebased tip")
	}
	if up := testkit.GitOut(t, bump, "rev-parse", "--abbrev-ref", "@{upstream}"); up != "origin/feat_wt/bump" {
		t.Fatalf("upstream %q", up)
	}
}

// Somebody else moved the branch on origin and nothing here fetched it: the
// lease refuses, the run says why and does not complete, origin keeps theirs.
func TestSyncRunDoesNotPushOverCommitsItHasNotSeen(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration: real repositories with an origin to push to")
	}
	ctx, bump := provisiontest.RunFixture(t, false)
	bare := testkit.PushOrigin(t, ctx)
	testkit.GitOut(t, bump, "push", "-q", "-u", "origin", "feat_wt/bump")
	theirs := testkit.GitOut(t, bump, "rev-parse", "HEAD~1")
	testkit.GitOut(t, bare, "update-ref", "refs/heads/feat_wt/bump", theirs)
	opts := synccmdtest.NoAgents()
	opts.Push = syncrun.PushAlways
	var out bytes.Buffer
	err := synccmd.SyncRebase(ctx, []string{"bump"}, opts, &out)
	if err == nil || !strings.Contains(err.Error(), "bump (push failed)") {
		t.Fatalf("err %v\n%s", err, out.String())
	}
	if !strings.Contains(out.String(), "✗ push of feat_wt/bump failed: ! [rejected]") {
		t.Fatalf("out %s", out.String())
	}
	if testkit.GitOut(t, bare, "rev-parse", "feat_wt/bump") != theirs {
		t.Fatal("origin's branch was overwritten")
	}
}

func TestSyncRunAsksToPushOnlyWhatFinishedAndPrintsTheCommandOnNo(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration: real repositories with an origin to push to")
	}
	ctx, bump := provisiontest.RunFixture(t, false)
	bare := testkit.PushOrigin(t, ctx)
	var asked []string
	opts := synccmdtest.NoAgents()
	opts.ConfirmPush = func(works []string) bool { asked = works; return false }
	var out bytes.Buffer
	if err := synccmd.SyncRebase(ctx, []string{"bump", "other"}, opts, &out); err != nil {
		t.Fatalf("err %v\n%s", err, out.String())
	}
	// other is already on trunk: skipped, so there is nothing of it to push.
	if len(asked) != 1 || asked[0] != "bump" {
		t.Fatalf("asked %v", asked)
	}
	s := out.String()
	for _, want := range []string{"1 rebased · 1 skipped", "push --force-with-lease --force-if-includes -u origin refs/heads/feat_wt/bump:refs/heads/feat_wt/bump"} {
		if !strings.Contains(s, want) {
			t.Errorf("output lacks %q:\n%s", want, s)
		}
	}
	if testkit.Pushed(t, bare, bump) {
		t.Fatal("pushed after no")
	}
}

func TestSyncRunPushesWhenTheAnswerIsYes(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration: real repositories with an origin to push to")
	}
	ctx, bump := provisiontest.RunFixture(t, false)
	bare := testkit.PushOrigin(t, ctx)
	opts := synccmdtest.NoAgents()
	opts.ConfirmPush = func([]string) bool { return true }
	var out bytes.Buffer
	if err := synccmd.SyncRebase(ctx, []string{"bump"}, opts, &out); err != nil {
		t.Fatalf("err %v\n%s", err, out.String())
	}
	if !testkit.Pushed(t, bare, bump) {
		t.Fatalf("origin does not have the rebased tip:\n%s", out.String())
	}
}

func TestSyncRunLetsItsLocksGoBeforeItAsksToPush(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration: real repositories with an origin to push to")
	}
	ctx, bump := provisiontest.RunFixture(t, false)
	testkit.PushOrigin(t, ctx)
	gitDir, err := wtsync.GitDir(bump)
	if err != nil {
		t.Fatal(err)
	}
	asked := false
	opts := synccmdtest.NoAgents()
	opts.ConfirmPush = func([]string) bool {
		asked = true
		if _, err := os.Stat(filepath.Join(gitDir, wtsync.LockName)); err == nil {
			t.Error("the push question was put with the worktree still locked")
		}
		return false
	}
	var out bytes.Buffer
	if err := synccmd.SyncRebase(ctx, []string{"bump"}, opts, &out); err != nil {
		t.Fatalf("err %v\n%s", err, out.String())
	}
	if !asked {
		t.Fatalf("no push question was put:\n%s", out.String())
	}
}

func TestSyncRunNoPushNeitherAsksNorPushes(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration: real repositories with an origin to push to")
	}
	ctx, bump := provisiontest.RunFixture(t, false)
	bare := testkit.PushOrigin(t, ctx)
	opts := synccmdtest.NoAgents()
	opts.Push = syncrun.PushNever
	opts.ConfirmPush = func([]string) bool { t.Error("asked despite --no-push"); return true }
	var out bytes.Buffer
	if err := synccmd.SyncRebase(ctx, []string{"bump"}, opts, &out); err != nil {
		t.Fatalf("err %v\n%s", err, out.String())
	}
	if !strings.Contains(out.String(), "push: git -C") {
		t.Fatalf("no push command:\n%s", out.String())
	}
	if testkit.Pushed(t, bare, bump) {
		t.Fatal("pushed despite --no-push")
	}
}

func TestSyncRunPushesNothingThatDidNotFinish(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration: real repositories with an origin to push to")
	}
	ctx, bump := provisiontest.ContestedFixture(t)
	bare := testkit.PushOrigin(t, ctx)
	before := testkit.GitOut(t, bare, "rev-parse", "feat_wt/bump")
	opts := synccmdtest.NoAgents()
	opts.Push = syncrun.PushAlways
	var out bytes.Buffer
	if err := synccmd.SyncRebase(ctx, []string{"bump"}, opts, &out); err == nil {
		t.Fatalf("the run should have handed over:\n%s", out.String())
	}
	if s := out.String(); strings.Contains(s, "pushed") || strings.Contains(s, "push:") {
		t.Fatalf("a handed-over worktree was offered for push:\n%s", s)
	}
	if testkit.GitOut(t, bare, "rev-parse", "feat_wt/bump") != before {
		t.Fatalf("origin's branch moved; %s is mid-rebase", bump)
	}
}

// The question waits with the worktree's lock released, so a commit can land
// on the branch before the answer: the run checked none of it, and pushes
// none of it.
func TestSyncRunDoesNotPushATipThatMovedWhileTheQuestionWaited(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration: real repositories with an origin to push to")
	}
	ctx, bump := provisiontest.RunFixture(t, false)
	bare := testkit.PushOrigin(t, ctx)
	before := testkit.GitOut(t, bare, "rev-parse", "feat_wt/bump")
	opts := synccmdtest.NoAgents()
	opts.ConfirmPush = func([]string) bool {
		testkit.GitOut(t, bump, "commit", "-q", "--allow-empty", "-m", "made while the question waited")
		return true
	}
	var out bytes.Buffer
	err := synccmd.SyncRebase(ctx, []string{"bump"}, opts, &out)
	if err == nil || !strings.Contains(err.Error(), "bump (not pushed: moved since the rebase)") {
		t.Fatalf("err %v\n%s", err, out.String())
	}
	if !strings.Contains(out.String(), "✗ feat_wt/bump not pushed: it moved since the rebase") {
		t.Fatalf("out %s", out.String())
	}
	if now := testkit.GitOut(t, bare, "rev-parse", "feat_wt/bump"); now != before {
		t.Fatalf("origin's branch moved from %s to %s", before, now)
	}
}

// A branch deleted while the question waited is said to be gone, not one
// whose commit the run never knew.
func TestSyncRunSaysABranchDeletedWhileTheQuestionWaitedIsGone(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration: real repositories with an origin to push to")
	}
	ctx, bump := provisiontest.RunFixture(t, false)
	testkit.PushOrigin(t, ctx)
	opts := synccmdtest.NoAgents()
	opts.ConfirmPush = func([]string) bool {
		testkit.GitOut(t, bump, "checkout", "-q", "--detach")
		testkit.GitOut(t, bump, "update-ref", "-d", "refs/heads/feat_wt/bump")
		return true
	}
	var out bytes.Buffer
	err := synccmd.SyncRebase(ctx, []string{"bump"}, opts, &out)
	if err == nil || !strings.Contains(err.Error(), "bump (not pushed: branch gone)") {
		t.Errorf("err %v", err)
	}
	if !strings.Contains(out.String(), "✗ feat_wt/bump not pushed: the branch is gone (deleted or renamed since the rebase)") {
		t.Errorf("out %s", out.String())
	}
}

// git runs a push in the branch's worktree, so one whose folder is another
// repository's by then, or is no repository, is not pushed and gets no command.
func TestOfferPushLeavesABranchWhoseWorktreeIsNotItsOwn(t *testing.T) {
	t.Parallel()
	skipShort(t)
	ctx, bump := provisiontest.RunFixture(t, false)
	testkit.PushOrigin(t, ctx)
	testkit.WriteFile(t, bump, "p.txt", "push me\n")
	testkit.GitOut(t, bump, "add", "-A")
	testkit.GitOut(t, bump, "commit", "-q", "-m", "ahead of origin")
	dir := t.TempDir()
	testkit.GitOut(t, dir, "clone", "-q", "--bare", ctx.Repo.MainRoot, "theirs.git")
	testkit.GitOut(t, dir, "clone", "-q", "theirs.git", "theirs")
	bare := filepath.Join(dir, "theirs.git")
	testkit.GitOut(t, bare, "update-ref", "-d", "refs/heads/feat_wt/bump")
	theirs := testkit.GitOut(t, bare, "for-each-ref")
	for path, why := range map[string]string{
		filepath.Join(dir, "theirs"): "is another repository's now",
		t.TempDir():                  "its worktree could not be read",
		filepath.Join(dir, "gone"):   "its worktree could not be read",
	} {
		target := syncrun.PushTarget{Work: "bump", Branch: "feat_wt/bump", Path: path, Tip: testkit.GitOut(t, bump, "rev-parse", "HEAD")}
		for _, mode := range []syncrun.PushMode{syncrun.PushAlways, syncrun.PushNever} {
			var out bytes.Buffer
			pushed, failed, err := syncrun.OfferPush(ctx, &out, mode, syncrun.PushOptions{}, []syncrun.PushTarget{target})
			if err != nil || len(pushed) != 0 || (len(failed) == 1) != (mode == syncrun.PushAlways) || !strings.Contains(out.String(), why) || strings.Contains(out.String(), "push: ") {
				t.Errorf("%s: pushed %v, failed %v, %v; want %q\n%s", path, pushed, failed, err, why, out.String())
			}
		}
	}
	if got := testkit.GitOut(t, bare, "for-each-ref"); got != theirs {
		t.Errorf("the other repository's origin has\n%s\nwas\n%s", got, theirs)
	}
}
