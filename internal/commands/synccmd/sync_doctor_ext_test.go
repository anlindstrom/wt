package synccmd_test

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"

	"github.com/anlindstrom/wt/internal/commands/synccmd"
	"github.com/anlindstrom/wt/internal/commands/synccmd/synccmdtest"
	"github.com/anlindstrom/wt/internal/commands/syncfix"
	"github.com/anlindstrom/wt/internal/commands/testkit"
	"github.com/anlindstrom/wt/internal/wtsync"
)

// The doctor's plan row says where each handover stands, as the overview's
// row does: waiting at its stop, or aborted by hand.
func TestSyncDoctorSaysWhereAHandoverStands(t *testing.T) {
	t.Parallel()
	ctx, bump, _, _ := synccmdtest.HandedOver(t)
	testkit.GitOut(t, ctx.Repo.MainRoot, "config", "core.hooksPath", filepath.Join(ctx.Repo.MainRoot, ".git", "hooks"))
	planRow := func() string {
		t.Helper()
		var out bytes.Buffer
		if err := synccmd.SyncDoctor(ctx, synccmd.DoctorOptions{}, &out); err != nil {
			t.Fatalf("err %v\n%s", err, out.String())
		}
		for _, row := range synccmd.DoctorRows(t, out.String()) {
			if strings.HasPrefix(row, "plan ") {
				return row
			}
		}
		t.Fatalf("no plan row:\n%s", out.String())
		return ""
	}
	if row, want := planRow(), "bump: "+wtsync.WayOut(wtsync.Way{Work: "bump", Path: bump, Plan: true, Rebasing: true}); !strings.Contains(row, want) {
		t.Fatalf("waiting: row %q, want %q", row, want)
	}
	testkit.GitOut(t, bump, "rebase", "--abort")
	if row, want := planRow(), "bump: "+wtsync.WayOut(wtsync.Way{Work: "bump", Path: bump, Plan: true, Aborted: true}); !strings.Contains(row, want) {
		t.Fatalf("aborted: row %q, want %q", row, want)
	}
}

// A handover an older wt wrote without where it left HEAD: a plain undo
// refuses it, so the plan row and the overview offer resume or the forced
// undo, and the forced undo does put the run back.
func TestSyncDoctorOffersTheForcedUndoForAHandoverWithNoHead(t *testing.T) {
	t.Parallel()
	ctx, bump, gitDir, _ := synccmdtest.HandedOver(t)
	testkit.OlderRecord(t, wtsync.StatePath(gitDir), "head")
	var out bytes.Buffer
	if err := synccmd.SyncDoctor(ctx, synccmd.DoctorOptions{}, &out); err != nil {
		t.Fatalf("err %v\n%s", err, out.String())
	}
	want := "bump: " + wtsync.WayOut(wtsync.Way{Work: "bump", Path: bump, Plan: true, Rebasing: true, Unproven: true})
	if !strings.Contains(out.String(), want) {
		t.Fatalf("doctor lacks %q:\n%s", want, out.String())
	}
	out.Reset()
	if err := synccmd.Sync(ctx, synccmd.SyncOptions{NoFetch: true}, &out); err != nil {
		t.Fatalf("overview: %v\n%s", err, out.String())
	}
	if forced := wtsync.WayOut(wtsync.Way{Plan: true, Rebasing: true, Unproven: true}); !strings.Contains(out.String(), forced) {
		t.Fatalf("overview lacks %q:\n%s", forced, out.String())
	}
	if err := syncfix.SyncUndo(ctx, "bump", syncfix.UndoOptions{}, &out); err == nil {
		t.Fatalf("a plain undo of a handover with no head went through:\n%s", out.String())
	}
	if err := syncfix.SyncUndo(ctx, "bump", syncfix.UndoOptions{Force: true}, &out); err != nil {
		t.Fatalf("undo --force: %v\n%s", err, out.String())
	}
}
