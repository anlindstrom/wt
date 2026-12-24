package syncfix

import (
	"bytes"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/anlindstrom/wt/internal/commands/provision/provisiontest"
	"github.com/anlindstrom/wt/internal/commands/synccmd/synccmdtest"
	"github.com/anlindstrom/wt/internal/commands/syncrun"
	"github.com/anlindstrom/wt/internal/commands/testkit"
	"github.com/anlindstrom/wt/internal/gittest"
	"github.com/anlindstrom/wt/internal/wtsync"
)

func TestARewrittenRecordKeepsTheFormatItWasCreatedWith(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration: a stack over real repositories and worktrees")
	}
	ctx, s := synccmdtest.StackLine(t, "conflicts: []\n")
	main, tmp := ctx.Repo.MainRoot, s.Paths[gittest.StackTmp]
	if _, human, err := synccmdtest.StackRun(t, ctx, gittest.StackTmp, synccmdtest.NoAgents()); err == nil || !strings.Contains(err.Error(), "needs you") {
		t.Fatalf("err %v, want a handover\n%s", err, human)
	}
	stackRecord := func() *wtsync.StackRecord {
		t.Helper()
		rec, ok, err := wtsync.ReadStackRecord(main, 99)
		if err != nil || !ok {
			t.Fatalf("stack record %v %v", ok, err)
		}
		return rec
	}
	if st, rec := handover(t, tmp), stackRecord(); st.Format != wtsync.StateFormat || rec.Format != wtsync.StackFormat {
		t.Errorf("the run created its handover with format %d and its stack record with %d", st.Format, rec.Format)
	}
	gittest.WriteFile(t, filepath.Join(tmp, "v.txt"), "1.0.6\n")
	testkit.GitIn(t, tmp, "add", "v.txt")
	interrupted := errors.New("interrupted")
	resumeCutShort := func(hooks Hooks) {
		t.Helper()
		opts := noResumeAgents()
		opts.Push, opts.Hooks = syncrun.PushNever, hooks
		var out bytes.Buffer
		if err := SyncResume(ctx, gittest.StackTmp, opts, &out); err == nil || !strings.Contains(out.String()+err.Error(), interrupted.Error()) {
			t.Fatalf("resume: err %v, want it cut short\n%s", err, out.String())
		}
	}
	resumeCutShort(Hooks{AfterKeepStop: func() error { return interrupted }})
	if st := handover(t, tmp); len(st.Resolutions) == 0 || st.Format != wtsync.StateFormat {
		t.Errorf("the handover, with %d resolutions written into it, has format %d, want %d", len(st.Resolutions), st.Format, wtsync.StateFormat)
	}
	resumeCutShort(Hooks{Hooks: wtsync.Hooks{AfterMove: func(wtsync.LayerMove) error { return interrupted }}})
	if rec := stackRecord(); len(rec.Moves) == 0 || rec.Format != wtsync.StackFormat {
		t.Errorf("the stack record, with %d moves written into it, has format %d, want %d", len(rec.Moves), rec.Format, wtsync.StackFormat)
	}
}

func TestAResumeThatStopsAgainKeepsTheHandoversFormat(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration: a sync run over real repositories and worktrees")
	}
	ctx, bump := provisiontest.RunFixture(t, false)
	synccmdtest.DeclareSteps(t, ctx, "each_commit:\n  - run: \"! grep -q 1.0.6 v.txt\"\n    paths: [v.txt]\n")
	_, st := synccmdtest.HandOverNow(t, ctx, bump)
	if st.Format != wtsync.StateFormat {
		t.Errorf("the run created its handover with format %d, want %d", st.Format, wtsync.StateFormat)
	}
	var out bytes.Buffer
	if err := SyncResume(ctx, "bump", noResumeAgents(), &out); err == nil || !strings.Contains(out.String(), "stopped again") {
		t.Fatalf("resume: err %v, want it to stop again\n%s", err, out.String())
	}
	if got := handover(t, bump).Format; got != st.Format {
		t.Errorf("the handover has format %d after a second stop, want %d", got, st.Format)
	}
}
