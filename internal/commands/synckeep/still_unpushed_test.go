package synckeep

import (
	"testing"

	"github.com/anlindstrom/wt/internal/commands/synckeep/keepstate"
	"github.com/anlindstrom/wt/internal/commands/testkit"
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
