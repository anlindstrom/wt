package synckeep

import (
	"path/filepath"
	"testing"

	"github.com/anlindstrom/wt/internal/commands/synckeep/keepstate"
	"github.com/anlindstrom/wt/internal/commands/testkit"
	"github.com/anlindstrom/wt/internal/gittest"
)

// Only origin's own branch at the tip says that the push is done.
func TestAPushIsOwedUntilOriginHasTheTip(t *testing.T) {
	t.Parallel()
	dir := testkit.CommittedRepo(t, testkit.MinimalConf)
	testkit.GitIn(t, dir, "branch", "topic")
	tip := testkit.GitOut(t, dir, "rev-parse", "refs/heads/topic")
	owed := []keepstate.UnpushedTarget{{Work: "topic", Branch: "topic", Path: dir, Tip: tip}}
	testkit.GitIn(t, dir, "tag", "refs/remotes/origin/topic", tip)
	if got := stillUnpushed(dir, owed); len(got) != 1 {
		t.Errorf("a tag named as origin's branch ends the push that is owed: %+v", got)
	}
	testkit.GitIn(t, dir, "update-ref", "refs/remotes/origin/topic", tip)
	if got := stillUnpushed(dir, owed); len(got) != 0 {
		t.Errorf("a pushed branch is still owed: %+v", got)
	}
}

// A branch git cannot read may still be at the tip: its push stays owed. One that
// is gone or moved, or whose worktree is gone, is no longer the keeper's.
func TestAPushIsOwedWhileTheBranchCannotBeRead(t *testing.T) {
	t.Parallel()
	dir := testkit.CommittedRepo(t, testkit.MinimalConf)
	testkit.GitIn(t, dir, "branch", "topic")
	tip := testkit.GitOut(t, dir, "rev-parse", "refs/heads/topic")
	gittest.WriteFile(t, filepath.Join(dir, ".git", "refs", "heads", "unread"), "no commit\n")
	for _, c := range []struct {
		name string
		u    keepstate.UnpushedTarget
		owed bool
	}{
		{"unread", keepstate.UnpushedTarget{Branch: "unread", Path: dir, Tip: tip}, true},
		{"gone", keepstate.UnpushedTarget{Branch: "gone", Path: dir, Tip: tip}, false},
		{"moved", keepstate.UnpushedTarget{Branch: "topic", Path: dir, Tip: "0123456789012345678901234567890123456789"}, false},
		{"no worktree", keepstate.UnpushedTarget{Branch: "topic", Path: filepath.Join(dir, "gone"), Tip: tip}, false},
	} {
		if got := stillUnpushed(dir, []keepstate.UnpushedTarget{c.u}); len(got) == 1 != c.owed {
			t.Errorf("%s: still owed %v, want %v", c.name, len(got) == 1, c.owed)
		}
	}
}
