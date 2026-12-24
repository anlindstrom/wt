package synckeep

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/anlindstrom/wt/internal/commands/kit"
	"github.com/anlindstrom/wt/internal/commands/provision/provisiontest"
	"github.com/anlindstrom/wt/internal/commands/synckeep/keepstate"
	"github.com/anlindstrom/wt/internal/commands/testkit"
	"github.com/anlindstrom/wt/internal/gittest"
	"github.com/anlindstrom/wt/internal/repo"
)

func stillOwed(t *testing.T, ctx *kit.Context, prev ...keepstate.UnpushedTarget) (still []keepstate.UnpushedTarget, held map[string]string) {
	t.Helper()
	still, held, err := stillUnpushed(ctx.Repo, "refs/heads/main", prev)
	if err != nil {
		t.Fatal(err)
	}
	return still, held
}

// Only origin's own branch at the tip says that the push is done, or trunk with it
// once that branch is gone.
func TestAPushIsOwedUntilOriginHasTheTip(t *testing.T) {
	t.Parallel()
	ctx, _ := provisiontest.RunFixture(t, false)
	main := ctx.Repo.MainRoot
	path, tip := onTrunk(t, main, "feat_wt/topic")
	owed := keepstate.UnpushedTarget{Work: "topic", Branch: "feat_wt/topic", Path: path, Tip: tip}
	testkit.GitIn(t, main, "tag", "refs/remotes/origin/feat_wt/topic", tip)
	if got, _ := stillOwed(t, ctx, owed); len(got) != 1 {
		t.Errorf("a tag named as origin's branch ends the push that is owed: %+v", got)
	}
	testkit.GitIn(t, main, "update-ref", "refs/remotes/origin/feat_wt/topic", tip)
	if got, _ := stillOwed(t, ctx, owed); len(got) != 0 {
		t.Errorf("a pushed branch is still owed: %+v", got)
	}
	testkit.GitIn(t, main, "update-ref", "-d", "refs/remotes/origin/feat_wt/topic")
	if still, held, err := stillUnpushed(ctx.Repo, "refs/heads/nowhere", []keepstate.UnpushedTarget{owed}); err != nil || len(still) != 1 || !strings.Contains(held[owed.Branch], "could not be read") {
		t.Errorf("owed %+v, held %v, %v while trunk cannot be read; want it kept and not offered", still, held, err)
	}
	testkit.GitIn(t, main, "merge", "-q", "--no-ff", "--no-edit", "feat_wt/topic")
	testkit.GitIn(t, main, "update-ref", "refs/remotes/origin/feat_wt/topic", tip+"~1")
	if got, _ := stillOwed(t, ctx, owed); len(got) != 1 {
		t.Errorf("trunk with the tip ends the push of a branch origin has elsewhere: %+v", got)
	}
	testkit.GitIn(t, main, "update-ref", "-d", "refs/remotes/origin/feat_wt/topic")
	if got, _ := stillOwed(t, ctx, owed); len(got) != 0 {
		t.Errorf("a branch merged to trunk and gone from origin is still owed: %+v", got)
	}
}

// A branch git cannot read may still be at the tip: its push stays owed, as does that
// of one whose worktree was moved. One whose worktree has something else checked out is
// owed too, and not offered. One that is gone or moved, or whose worktree is
// gone, whatever is in its place, is no longer the keeper's.
func TestAPushIsOwedWhileTheBranchIsInAWorktree(t *testing.T) {
	t.Parallel()
	ctx, _ := provisiontest.RunFixture(t, false)
	main := ctx.Repo.MainRoot
	elsewhere, ref := filepath.Join(t.TempDir(), "elsewhere"), filepath.Join(main, ".git", "refs", "heads", "feat_wt", "topic")
	same := func(path string) string { return path }
	for _, c := range []struct {
		name string
		then func(t *testing.T, branch, path string)
		at   func(path string) string
		held string
	}{
		{"as it was", func(*testing.T, string, string) {}, same, ""},
		{"unread", func(t *testing.T, _, _ string) {
			gittest.WriteFile(t, ref, "no commit\n")
		}, same, "its tip could not be read"},
		{"detached", func(t *testing.T, _, path string) { testkit.GitIn(t, path, "checkout", "-q", "--detach") }, same, "something else checked out"},
		{"in a rebase that stopped", func(t *testing.T, _, path string) {
			testkit.GitIn(t, path, "-c", "sequence.editor=echo break >", "rebase", "-q", "-i", "--root")
		}, same, "something else checked out"},
		{"in a worktree moved", func(t *testing.T, _, path string) { testkit.GitIn(t, main, "worktree", "move", path, elsewhere) }, func(string) string { return elsewhere }, ""},
		{"moved", func(t *testing.T, _, path string) {
			testkit.GitIn(t, path, "commit", "-q", "--allow-empty", "-m", "mine")
		}, nil, ""},
		{"gone", func(t *testing.T, branch, path string) {
			testkit.GitIn(t, path, "checkout", "-q", "--detach")
			testkit.GitIn(t, main, "branch", "-q", "-D", branch)
		}, nil, ""},
		{"in a worktree removed, a folder in its place", func(t *testing.T, _, path string) {
			testkit.GitIn(t, main, "worktree", "remove", path)
			testkit.WriteFile(t, path, "left.txt", "")
		}, nil, ""},
		{"in a worktree deleted, a folder in its place", func(t *testing.T, _, path string) {
			if err := os.RemoveAll(path); err != nil {
				t.Fatal(err)
			}
			testkit.WriteFile(t, path, "left.txt", "")
		}, nil, ""},
		{"in a worktree deleted, another repository in its place", func(t *testing.T, branch, path string) {
			if err := os.RemoveAll(path); err != nil {
				t.Fatal(err)
			}
			testkit.GitIn(t, main, "clone", "-q", "-b", branch, main, path)
		}, nil, ""},
	} {
		branch := "feat_wt/topic"
		path, tip := onTrunk(t, main, branch)
		c.then(t, branch, path)
		got, held := stillOwed(t, ctx, keepstate.UnpushedTarget{Work: "topic", Branch: branch, Path: path, Tip: tip})
		if (len(got) == 1) != (c.at != nil) || len(got) == 1 && !repo.SamePath(got[0].Path, c.at(path)) {
			t.Errorf("%s: still owed %+v", c.name, got)
		}
		if why := held[branch]; c.held == "" && why != "" || !strings.Contains(why, c.held) {
			t.Errorf("%s: held for %q, want %q", c.name, why, c.held)
		}
		for _, p := range []string{path, elsewhere, ref} {
			if err := os.RemoveAll(p); err != nil {
				t.Fatal(err)
			}
		}
		testkit.GitIn(t, main, "worktree", "prune")
	}
}
