package syncfix

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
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

// asAnOlderWtWroteIt takes the format and fields out of the record at path.
func asAnOlderWtWroteIt(t *testing.T, path string, fields ...string) {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var rec map[string]any
	if err := json.Unmarshal(b, &rec); err != nil {
		t.Fatal(err)
	}
	for _, f := range append(fields, "format") {
		delete(rec, f)
	}
	if b, err = json.Marshal(rec); err != nil {
		t.Fatal(err)
	}
	gittest.WriteFile(t, path, string(b))
}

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
	gitDir, err := wtsync.GitDir(tmp)
	if err != nil {
		t.Fatal(err)
	}
	stackRecord := func() *wtsync.StackRecord {
		t.Helper()
		rec, ok, err := wtsync.ReadStackRecord(main, 99)
		if err != nil || !ok {
			t.Fatalf("stack record %v %v", ok, err)
		}
		return rec
	}
	if st, rec := handover(t, tmp), stackRecord(); st.Format == 0 || rec.Format == 0 {
		t.Errorf("the run created its handover with format %d and its stack record with %d", st.Format, rec.Format)
	}

	asAnOlderWtWroteIt(t, wtsync.StatePath(gitDir))
	asAnOlderWtWroteIt(t, filepath.Join(main, ".git", "wt-sync-stack", "99.json"))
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
	if st := handover(t, tmp); len(st.Resolutions) == 0 || st.Format != 0 {
		t.Errorf("the older handover, with %d resolutions written into it, has format %d, want 0", len(st.Resolutions), st.Format)
	}
	resumeCutShort(Hooks{Hooks: wtsync.Hooks{AfterMove: func(wtsync.LayerMove) error { return interrupted }}})
	if rec := stackRecord(); len(rec.Moves) == 0 || rec.Format != 0 {
		t.Errorf("the older stack record, with %d moves written into it, has format %d, want 0", len(rec.Moves), rec.Format)
	}
}

func TestAResumeThatStopsAgainKeepsTheHandoversFormat(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration: a sync run over real repositories and worktrees")
	}
	ctx, bump := provisiontest.RunFixture(t, false)
	synccmdtest.DeclareSteps(t, ctx, "each_commit:\n  - run: \"! grep -q 1.0.6 v.txt\"\n    paths: [v.txt]\n")
	gitDir, st := synccmdtest.HandOverNow(t, ctx, bump)
	if st.Format != wtsync.StateFormat {
		t.Errorf("the run created its handover with format %d, want %d", st.Format, wtsync.StateFormat)
	}
	asAnOlderWtWroteIt(t, wtsync.StatePath(gitDir))
	var out bytes.Buffer
	if err := SyncResume(ctx, "bump", noResumeAgents(), &out); err == nil || !strings.Contains(out.String(), "stopped again") {
		t.Fatalf("resume: err %v, want it to stop again\n%s", err, out.String())
	}
	if got := handover(t, bump).Format; got != 0 {
		t.Errorf("the older handover has format %d after a second stop, want 0", got)
	}
}
