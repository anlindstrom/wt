package retiretest

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/anlindstrom/wt/internal/commands/kit"
	"github.com/anlindstrom/wt/internal/commands/provision/provisiontest"
	"github.com/anlindstrom/wt/internal/commands/retire"
	"github.com/anlindstrom/wt/internal/commands/testkit"
	"github.com/anlindstrom/wt/internal/jsonout"
	"github.com/anlindstrom/wt/internal/naming"
	"github.com/anlindstrom/wt/internal/quarantine"
)

// Quarantined is a wt worktree for work, moved into a quarantine; it
// returns the context, the worktree's path, its branch, its tip and the
// folder. commit gives the branch a commit of its own, and leaves it as wt
// v0.28.0 and older did: kept under its bare name.
func Quarantined(t *testing.T, work string, commit bool) (*kit.Context, string, string, string, string) {
	t.Helper()
	return QuarantinedWith(t, work, commit, nil)
}

// QuarantinedWith is Quarantined with hooks the removal runs.
func QuarantinedWith(t *testing.T, work string, commit bool, h *quarantine.Hooks) (*kit.Context, string, string, string, string) {
	t.Helper()
	ctx, path := provisiontest.SafetyWorktree(t, work)
	branch := strings.TrimSpace(testkit.GitOut(t, path, "symbolic-ref", "--short", "HEAD"))
	if commit {
		testkit.GitIn(t, path, "commit", "-q", "--allow-empty", "-m", "work")
	}
	testkit.GitIn(t, ctx.Repo.MainRoot, "config", "branch."+branch+".description", "mine")
	tip := strings.TrimSpace(testkit.GitOut(t, path, "rev-parse", "HEAD"))
	dir := testkit.TrashFor(t, ctx)
	var buf bytes.Buffer
	if err := retire.RemoveAt(ctx, path, retire.RemoveOptions{Quarantine: dir, QuarantineHooks: h}, &buf); err != nil {
		t.Fatalf("RemoveAt: %v\n%s", err, buf.String())
	}
	if commit {
		renamedByOldWT(t, ctx, branch, dir)
	}
	return ctx, path, branch, tip, dir
}

// renamedByOldWT gives the kept branch its bare name, and the record what wt
// v0.28.0 and older wrote about it.
func renamedByOldWT(t *testing.T, ctx *kit.Context, branch, dir string) {
	t.Helper()
	bare := naming.StripPrefix(branch, ctx.Scheme().Suffix)
	testkit.GitIn(t, ctx.Repo.MainRoot, "branch", "-m", branch, bare)
	rec := testkit.LoadRecord(t, dir)
	rec.Branch.Plan, rec.Branch.KeepAs, rec.Branch.Result = quarantine.BranchPlanKeep, &bare, jsonout.Strp(quarantine.BranchRenamed)
	data, err := json.Marshal(rec)
	if err != nil {
		t.Fatal(err)
	}
	testkit.MustWrite(t, filepath.Join(dir, quarantine.FileName), string(data))
}
