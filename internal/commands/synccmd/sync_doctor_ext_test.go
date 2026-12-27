package synccmd_test

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"

	"github.com/anlindstrom/wt/internal/commands/synccmd"
	"github.com/anlindstrom/wt/internal/commands/synccmd/synccmdtest"
	"github.com/anlindstrom/wt/internal/commands/testkit"
	"github.com/anlindstrom/wt/internal/wtsync"
)

// The doctor's plan row says where each handover stands, as the overview's
// row does: waiting at its stop, or aborted by hand, which is sent to undo.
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
	var overview bytes.Buffer
	if err := synccmd.Sync(ctx, synccmd.SyncOptions{NoFetch: true}, &overview); err != nil {
		t.Fatalf("Sync: %v", err)
	}
	block := synccmd.SyncBlock(t, overview.String(), "bump")
	want := wtsync.WayOut(wtsync.Way{Plan: true, Aborted: true})
	if !strings.Contains(block, want) || !strings.Contains(want, "aborted") || !strings.Contains(want, "wt sync undo") {
		t.Fatalf("want %q in the bump block:\n%s", want, block)
	}
}
