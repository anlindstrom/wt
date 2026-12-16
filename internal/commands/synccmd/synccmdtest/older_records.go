package synccmdtest

import (
	"strings"
	"testing"

	"github.com/anlindstrom/wt/internal/commands/kit"
	"github.com/anlindstrom/wt/internal/wtsync"
)

// OlderRecords is what the doctors name of the records an older wt wrote in
// ctx's repository, a line each.
func OlderRecords(t *testing.T, ctx *kit.Context) string {
	t.Helper()
	worktrees, err := ctx.Repo.Worktrees()
	if err != nil {
		t.Fatal(err)
	}
	lines, err := wtsync.OlderRecords(ctx.Repo.MainRoot, wtsync.WorktreeDirs(worktrees))
	if err != nil {
		t.Fatal(err)
	}
	return strings.Join(lines, "\n")
}
