package synccmd_test

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/anlindstrom/wt/internal/commands/kit"
	"github.com/anlindstrom/wt/internal/commands/provision"
	"github.com/anlindstrom/wt/internal/commands/provision/provisiontest"
	"github.com/anlindstrom/wt/internal/commands/synccmd"
	"github.com/anlindstrom/wt/internal/commands/synccmd/synccmdtest"
	"github.com/anlindstrom/wt/internal/commands/syncfix"
	"github.com/anlindstrom/wt/internal/commands/testkit"
	"github.com/anlindstrom/wt/internal/git"
	"github.com/anlindstrom/wt/internal/gittest"
)

// emptyLayer is bump with its commit and layer-b cut at its tip with
// nothing of its own.
func emptyLayer(t *testing.T) (ctx *kit.Context, bump, layer, old string) {
	t.Helper()
	ctx, bump = provisiontest.RunFixture(t, false)
	var buf bytes.Buffer
	layer, err := provision.New(ctx, "feat/layer-b", provision.NewOptions{NoSetup: true, Base: "feat_wt/bump"}, &buf)
	if err != nil {
		t.Fatal(err)
	}
	return ctx, bump, layer, testkit.GitOut(t, layer, "rev-parse", "HEAD")
}

// fold rewrites bump's commit, as a fold of a fix into it does.
func fold(t *testing.T, bump string) string {
	t.Helper()
	gittest.WriteFile(t, filepath.Join(bump, "fix.txt"), "fix\n")
	testkit.GitOut(t, bump, "add", "-A")
	testkit.GitOut(t, bump, "commit", "-q", "--amend", "--no-edit")
	return testkit.GitOut(t, bump, "rev-parse", "HEAD")
}

func mustBeAt(t *testing.T, path, sha string) {
	t.Helper()
	if got := testkit.GitOut(t, path, "rev-parse", "HEAD"); got != sha {
		t.Fatalf("%s is at %s, want %s", path, got, sha)
	}
	if got := testkit.GitOut(t, path, "status", "--porcelain", "--untracked-files=no"); got != "" {
		t.Fatalf("%s is not clean: %s", path, got)
	}
}

// A layer with nothing of its own on a base that was rewritten is moved to
// the base's new tip, as the look says it will be; undo takes it back.
func TestUpMovesAnEmptyLayerWhoseBaseWasRewritten(t *testing.T) {
	t.Parallel()
	skipShort(t)
	ctx, bump, layer, old := emptyLayer(t)
	tip := fold(t, bump)

	var look bytes.Buffer
	if err := synccmd.SyncWorktree(ctx, "layer-b", synccmd.SyncOptions{NoFetch: true, Onto: "feat_wt/bump", Upstream: old}, &look); err != nil {
		t.Fatalf("look: %v\n%s", err, look.String())
	}
	for _, want := range []string{"0 ahead", "a run moves it to feat_wt/bump", "wt sync rebase layer-b"} {
		if !strings.Contains(look.String(), want) {
			t.Errorf("look lacks %q:\n%s", want, look.String())
		}
	}
	row := synccmdtest.OverviewJSONWith(t, ctx, synccmd.SyncOptions{NoFetch: true, Work: "layer-b", Onto: "feat_wt/bump", Upstream: old}).Worktrees[0]
	if row.Verdict != synccmd.VerdictProceed || row.Group != synccmd.GroupReady || !row.Runnable || len(row.Notes) != 1 {
		t.Errorf("row %+v", row)
	}
	mustBeAt(t, layer, old)

	opts := synccmdtest.Onto("feat_wt/bump", old)
	opts.Push = synccmdtest.PushAlways().Push
	var out bytes.Buffer
	if err := synccmd.Up(ctx, "layer-b", opts, &out); err != nil {
		t.Fatalf("err %v\n%s", err, out.String())
	}
	mustBeAt(t, layer, tip)
	main := ctx.Repo.MainRoot
	for _, want := range []string{"moved " + git.ShortID(old, 7) + " → " + git.ShortID(tip, 7), "wt sync undo layer-b"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("out lacks %q:\n%s", want, out.String())
		}
	}
	if got := testkit.GitOut(t, main, "ls-remote", "origin", "refs/heads/feat_wt/layer-b"); !strings.HasPrefix(got, tip) {
		t.Errorf("not pushed: %q\n%s", got, out.String())
	}
	out.Reset()
	if err := syncfix.SyncUndo(ctx, "layer-b", syncfix.UndoOptions{VerbOptions: synccmdtest.NoAgents().VerbOptions}, &out); err != nil {
		t.Fatalf("undo: %v\n%s", err, out.String())
	}
	mustBeAt(t, layer, old)
}

func TestUpRefusesToMoveADirtyEmptyLayer(t *testing.T) {
	t.Parallel()
	skipShort(t)
	ctx, bump, layer, old := emptyLayer(t)
	fold(t, bump)
	gittest.WriteFile(t, filepath.Join(layer, "a.txt"), "edited\n")
	var out bytes.Buffer
	err := synccmd.Up(ctx, "layer-b", synccmdtest.Onto("feat_wt/bump", old), &out)
	if err == nil || !strings.Contains(out.String(), "tracked changes in the worktree") {
		t.Fatalf("err %v\n%s", err, out.String())
	}
	if got := testkit.GitOut(t, layer, "rev-parse", "HEAD"); got != old {
		t.Fatalf("moved to %s", got)
	}
}

// Trunk is told by what the target resolves to: nothing ahead of it stays a
// lifecycle question however it is named.
func TestOntoTrunkLeavesABranchWithNothingAheadSkipped(t *testing.T) {
	t.Parallel()
	skipShort(t)
	ctx, _, layer, _ := emptyLayer(t)
	main := ctx.Repo.MainRoot
	testkit.GitOut(t, layer, "reset", "-q", "--hard", "main")
	old := testkit.GitOut(t, layer, "rev-parse", "HEAD")
	gittest.WriteFile(t, filepath.Join(main, "t.txt"), "t\n")
	testkit.GitOut(t, main, "add", "-A")
	testkit.GitOut(t, main, "commit", "-q", "-m", "trunk moves")
	testkit.GitOut(t, main, "fetch", "-q", "origin")
	for _, onto := range []string{"main", "origin/main", testkit.GitOut(t, main, "rev-parse", "main")} {
		var look, out bytes.Buffer
		if err := synccmd.SyncWorktree(ctx, "layer-b", synccmd.SyncOptions{NoFetch: true, Onto: onto}, &look); err != nil {
			t.Fatalf("look --onto %s: %v\n%s", onto, err, look.String())
		}
		if strings.Contains(look.String(), "a run moves it") {
			t.Errorf("look --onto %s promises a move:\n%s", onto, look.String())
		}
		if err := synccmd.Up(ctx, "layer-b", synccmdtest.Onto(onto, ""), &out); err != nil {
			t.Fatalf("--onto %s: %v\n%s", onto, err, out.String())
		}
		if !strings.Contains(out.String(), "skipped: nothing ahead of "+onto) {
			t.Errorf("--onto %s:\n%s", onto, out.String())
		}
		mustBeAt(t, layer, old)
	}

	// Another remote's main is not trunk.
	fork := filepath.Join(t.TempDir(), "fork")
	testkit.GitOut(t, main, "clone", "-q", main, fork)
	testkit.GitOut(t, fork, "commit", "-q", "--allow-empty", "-m", "fork moves")
	testkit.GitOut(t, main, "remote", "add", "fork", fork)
	testkit.GitOut(t, main, "fetch", "-q", "fork")
	var out bytes.Buffer
	if err := synccmd.Up(ctx, "layer-b", synccmdtest.Onto("fork/main", ""), &out); err != nil {
		t.Fatalf("--onto fork/main: %v\n%s", err, out.String())
	}
	mustBeAt(t, layer, testkit.GitOut(t, fork, "rev-parse", "HEAD"))
}

// stackedOnPushed is a TrunkFixture with x, its commit, and y cut at x's tip
// with nothing of its own.
func stackedOnPushed(t *testing.T) (f *synccmdtest.TrunkFixture, y string, opts synccmd.RunOptions, old string) {
	t.Helper()
	f = synccmdtest.NewTrunkFixture(t)
	f.Declare(t)
	testkit.GitIn(t, f.Main, "fetch", "-q", "origin")
	opts = f.WithWork(t)
	var buf bytes.Buffer
	y, err := provision.New(f.Ctx, "feat/y", provision.NewOptions{NoSetup: true, Base: "feat_wt/x"}, &buf)
	if err != nil {
		t.Fatal(err)
	}
	opts.Onto = "feat_wt/x"
	return f, y, opts, testkit.GitOut(t, y, "rev-parse", "HEAD")
}

func TestUpRefusesToMoveAnEmptyLayerDivergedFromItsRemote(t *testing.T) {
	t.Parallel()
	skipShort(t)
	f, y, opts, old := stackedOnPushed(t)
	testkit.GitIn(t, f.Other, "checkout", "-q", "-b", "feat_wt/y")
	testkit.WriteFile(t, f.Other, "theirs.txt", "theirs\n")
	testkit.GitIn(t, f.Other, "add", "-A")
	testkit.GitIn(t, f.Other, "commit", "-q", "-m", "theirs")
	testkit.GitIn(t, f.Other, "push", "-q", "origin", "feat_wt/y")
	x, err := kit.Locate(f.Ctx, "x")
	if err != nil {
		t.Fatal(err)
	}
	testkit.GitIn(t, x.Path, "commit", "-q", "--amend", "-m", "x folded")
	opts.Upstream = old
	var out bytes.Buffer
	if err := synccmd.Up(f.Ctx, "y", opts, &out); err == nil || !strings.Contains(out.String(), "diverged") {
		t.Fatalf("err %v\n%s", err, out.String())
	}
	mustBeAt(t, y, old)
}

// Behind its own remote and with nothing of its own on the base: the first
// run is the fast-forward to the remote alone, the next moves it on.
func TestUpFastForwardsAnEmptyLayerToItsRemoteBeforeMovingIt(t *testing.T) {
	t.Parallel()
	skipShort(t)
	f, y, opts, _ := stackedOnPushed(t)
	testkit.GitIn(t, y, "push", "-q", "-u", "origin", "feat_wt/y")
	x, err := kit.Locate(f.Ctx, "x")
	if err != nil {
		t.Fatal(err)
	}
	commit := func(file string) string {
		testkit.WriteFile(t, x.Path, file, file)
		testkit.GitIn(t, x.Path, "add", "-A")
		testkit.GitIn(t, x.Path, "commit", "-q", "-m", file)
		return testkit.GitOut(t, x.Path, "rev-parse", "HEAD")
	}
	mid := commit("one.txt")
	testkit.GitIn(t, x.Path, "push", "-q", "origin", mid+":refs/heads/feat_wt/y")
	tip := commit("two.txt")

	var out bytes.Buffer
	if err := synccmd.Up(f.Ctx, "y", opts, &out); err != nil {
		t.Fatalf("err %v\n%s", err, out.String())
	}
	mustBeAt(t, y, mid)
	opts.Now = func() time.Time { return time.Unix(0, 100) }
	out.Reset()
	if err := synccmd.Up(f.Ctx, "y", opts, &out); err != nil {
		t.Fatalf("err %v\n%s", err, out.String())
	}
	mustBeAt(t, y, tip)
}
