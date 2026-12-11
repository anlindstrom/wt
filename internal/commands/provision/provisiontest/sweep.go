package provisiontest

import (
	"bytes"
	"testing"

	"github.com/anlindstrom/wt/internal/commands/kit"
	"github.com/anlindstrom/wt/internal/commands/provision"
	"github.com/anlindstrom/wt/internal/commands/testkit"
)

// MergedWorktree is a worktree wt new made, with one commit on its branch
// that has landed on trunk: what is left behind once a pull request lands
// and nobody ran wt remove. ctx's repository needs an origin to land it on,
// as testkit.SweepRepo's has.
func MergedWorktree(t *testing.T, ctx *kit.Context, work string) string {
	t.Helper()
	var buf bytes.Buffer
	path, err := provision.New(ctx, work, provision.NewOptions{NoSetup: true}, &buf)
	if err != nil {
		t.Fatal(err)
	}
	testkit.GitIn(t, path, "commit", "-q", "--allow-empty", "-m", "work on "+work)
	testkit.LandOnMain(t, ctx.Repo.MainRoot, ctx.Repo.BranchAt(path))
	return path
}
