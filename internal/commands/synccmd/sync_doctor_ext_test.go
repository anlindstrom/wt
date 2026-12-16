package synccmd_test

import (
	"bytes"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/anlindstrom/wt/internal/commands/admin"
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

// A handover an older wt wrote is named by both doctors with the way out of
// its run, and the plain undo they name takes it away.
func TestDoctorsNameAHandoverAnOlderWtWrote(t *testing.T) {
	t.Parallel()
	ctx, bump, gitDir, _ := synccmdtest.HandedOver(t)
	if got := synccmdtest.OlderRecords(t, ctx); got != "" {
		t.Fatalf("a current handover is named:\n%s", got)
	}
	testkit.OlderRecord(t, wtsync.StatePath(gitDir))
	want := "the handover of bump, from an older wt; a wt after v0.26.0 refuses it: " +
		wtsync.WayOut(wtsync.Way{Work: "bump", Path: bump, Plan: true, Rebasing: true})
	var out bytes.Buffer
	if err := synccmd.SyncDoctor(ctx, synccmd.DoctorOptions{}, &out); err != nil {
		t.Fatalf("err %v\n%s", err, out.String())
	}
	if !slices.ContainsFunc(synccmd.DoctorRows(t, out.String()), func(row string) bool {
		return strings.HasPrefix(row, "old-records  warn") && strings.Contains(row, want)
	}) {
		t.Errorf("wt sync doctor lacks %q:\n%s", want, out.String())
	}
	out.Reset()
	if _, err := admin.Doctor(ctx, &out); err != nil || !strings.Contains(out.String(), want) {
		t.Errorf("wt doctor: err %v, lacks %q:\n%s", err, want, out.String())
	}
	if err := syncfix.SyncUndo(ctx, "bump", syncfix.UndoOptions{}, &out); err != nil {
		t.Fatalf("undo: %v\n%s", err, out.String())
	}
	if got := synccmdtest.OlderRecords(t, ctx); got != "" {
		t.Errorf("named after the undo:\n%s", got)
	}
}

// A rebase an older wt stopped keeps where its layers start in a file of its
// own: named with its worktree's way out, and gone once that is taken.
func TestDoctorNamesARebaseAnOlderWtStopped(t *testing.T) {
	t.Parallel()
	ctx, bump, _, _ := synccmdtest.HandedOver(t)
	rebase := testkit.GitOut(t, bump, "rev-parse", "--path-format=absolute", "--git-path", "rebase-merge")
	testkit.WriteFile(t, rebase, "wt-sync-layer-start", "2 "+testkit.GitOut(t, bump, "rev-parse", "HEAD")+"\n")
	got := synccmdtest.OlderRecords(t, ctx)
	want := "wt-sync-layer-start: the rebase of bump, from an older wt; a wt after v0.26.0 refuses it: " +
		wtsync.WayOut(wtsync.Way{Work: "bump", Path: bump, Plan: true, Rebasing: true})
	if !strings.Contains(got, want) {
		t.Fatalf("doctor lacks %q:\n%s", want, got)
	}
	var out bytes.Buffer
	if err := syncfix.SyncUndo(ctx, "bump", syncfix.UndoOptions{}, &out); err != nil {
		t.Fatalf("undo: %v\n%s", err, out.String())
	}
	if got := synccmdtest.OlderRecords(t, ctx); got != "" {
		t.Errorf("named after the undo:\n%s", got)
	}
}
