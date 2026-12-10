package syncfix

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/anlindstrom/wt/internal/commands/kit"
	"github.com/anlindstrom/wt/internal/commands/synccmd"
	"github.com/anlindstrom/wt/internal/commands/synccmd/synccmdtest"
	"github.com/anlindstrom/wt/internal/commands/syncrun"
	"github.com/anlindstrom/wt/internal/commands/testkit"
	"github.com/anlindstrom/wt/internal/gittest"
	"github.com/anlindstrom/wt/internal/wtsync"
)

// A fixup naming its target by revision keeps its gap at a later stop of the
// run: resume refuses a resolution there that drops its hunk, though HEAD has
// moved since the run resolved the name.
func TestResumeKeepsTheGapOfARevisionFixupAtALaterStop(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration: a stack over real repositories and worktrees")
	}
	ctx, tmp := twoStopLine(t, "fixup! HEAD~3")
	late := testkit.GitOut(t, ctx.Repo.MainRoot, "rev-parse", "tmp/rev")
	resolve, state := stopTools(t, tmp)
	if _, out, err := synccmdtest.StackRun(t, ctx, "tmp/rev", runAt(600, &synccmd.StackOptions{Autosquash: true})); err == nil || !strings.Contains(err.Error(), "needs you") {
		t.Fatalf("run: err %v, want the first fixup handed over\n%s", err, out)
	}
	resolve("u.txt", "u\nu2\n")
	opts := noResumeAgents()
	opts.Push = syncrun.PushNever
	if _, err := syncResumeJSON(t, ctx, "tmp/rev", opts); err == nil || !strings.Contains(err.Error(), "needs you") {
		t.Fatalf("resume: err %v, want the second fixup handed over", err)
	}
	if st := state(); st.StoppedCommit != late || len(st.Context) != 1 || st.Context[0].Fixup != late {
		t.Fatalf("stopped at %s with context %+v, want the revision fixup and its gap", st.StoppedCommit, st.Context)
	}
	resolve("t.txt", "one\n")
	_, err := syncResumeJSON(t, ctx, "tmp/rev", opts)
	if err == nil || !strings.Contains(err.Error(), "the resolution drops 1 line of") || !strings.Contains(err.Error(), "nothing is resumed") {
		t.Errorf("resume: err %v, want the dropped line refused", err)
	}
}

// An analysis that fails in the run is read again by the resume, from the
// targets the run recorded: a name by revision is not resolved in the main
// checkout, whose HEAD is another commit.
func TestResumeReadsAgainWhatTheRunCouldNotAnalyse(t *testing.T) {
	// In its own process: it swaps syncrun.AnalyseFixupsOf.
	if gittest.OwnProcess(t) {
		return
	}
	if testing.Short() {
		t.Skip("integration: a stack over real repositories and worktrees")
	}
	ctx, tmp := twoStopLine(t, "fixup! HEAD~3")
	main := ctx.Repo.MainRoot
	late := testkit.GitOut(t, main, "rev-parse", "tmp/rev")
	target := testkit.GitOut(t, main, "rev-parse", "tmp/rev~3")
	needs := testkit.GitOut(t, main, "rev-parse", "tmp/rev~2")
	resolve, state := stopTools(t, tmp)
	was := syncrun.AnalyseFixupsOf
	t.Cleanup(func() { syncrun.AnalyseFixupsOf = was })
	syncrun.AnalyseFixupsOf = failedAnalysis
	if _, out, err := synccmdtest.StackRun(t, ctx, "tmp/rev", runAt(601, &synccmd.StackOptions{Autosquash: true})); err == nil || !strings.Contains(err.Error(), "needs you") {
		t.Fatalf("run: err %v, want the first fixup handed over\n%s", err, out)
	}
	syncrun.AnalyseFixupsOf = was
	resolve("u.txt", "u\nu2\n")
	opts := noResumeAgents()
	opts.Push = syncrun.PushNever
	if _, err := syncResumeJSON(t, ctx, "tmp/rev", opts); err == nil || !strings.Contains(err.Error(), "needs you") {
		t.Fatalf("resume: err %v, want the second fixup handed over", err)
	}
	if st := state(); st.StoppedCommit != late || len(st.Context) != 1 || st.Context[0].Fixup != late ||
		st.Context[0].Target != target || st.Context[0].Needs != needs {
		t.Errorf("stopped at %s with context %+v, want the gap of %s into %s needing %s", st.StoppedCommit, st.Context, late, target, needs)
	}
}

// A record that names no commit for its fixups, as an older wt wrote it, is
// resumed without the gaps of later stops, and says so.
func TestResumeSaysARecordWithNoFixupTargetsLeavesLaterStopsUnchecked(t *testing.T) {
	// In its own process: it swaps syncrun.AnalyseFixupsOf.
	if gittest.OwnProcess(t) {
		return
	}
	if testing.Short() {
		t.Skip("integration: a stack over real repositories and worktrees")
	}
	ctx, tmp := twoStopLine(t, "fixup! feat: b")
	late := testkit.GitOut(t, ctx.Repo.MainRoot, "rev-parse", "tmp/rev")
	resolve, state := stopTools(t, tmp)
	if _, out, err := synccmdtest.StackRun(t, ctx, "tmp/rev", runAt(603, &synccmd.StackOptions{Autosquash: true})); err == nil || !strings.Contains(err.Error(), "needs you") {
		t.Fatalf("run: err %v, want the first fixup handed over\n%s", err, out)
	}
	asAnOlderRecord(t, ctx.Repo.MainRoot, state().Epoch)
	resolve("u.txt", "u\nu2\n")
	opts := noResumeAgents()
	opts.Push = syncrun.PushNever
	var out bytes.Buffer
	if err := SyncResume(ctx, "tmp/rev", opts, &out); err == nil || !strings.Contains(err.Error(), "needs you") {
		t.Fatalf("resume: err %v, want the second fixup handed over\n%s", err, out.String())
	}
	if want := "names no commit its fixups name"; !strings.Contains(out.String(), want) {
		t.Errorf("resume lacks %q:\n%s", want, out.String())
	}
	if st := state(); st.StoppedCommit != late || len(st.Context) != 0 {
		t.Errorf("stopped at %s with context %+v, want the second fixup with none", st.StoppedCommit, st.Context)
	}
}

// With no recorded targets, the gap saved with the stop at hand still refuses
// a resolution that drops its line.
func TestResumeChecksTheStopsOwnGapWithNoRecordedTargets(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration: a stack over real repositories and worktrees")
	}
	ctx, _, _ := handedAtFixup(t, 604, gittest.StateTS("size: 20,", ""))
	records, err := filepath.Glob(filepath.Join(ctx.Repo.MainRoot, ".git", "wt-sync-stack", "*.json"))
	if err != nil || len(records) != 1 {
		t.Fatalf("records %v %v", records, err)
	}
	asAnOlderRecord(t, ctx.Repo.MainRoot, 604)
	opts := noResumeAgents()
	opts.Push = syncrun.PushNever
	_, err = syncResumeJSON(t, ctx, gittest.ContextTmp, opts)
	if err == nil || !strings.Contains(err.Error(), "the resolution drops 1 line of") {
		t.Errorf("resume: err %v, want the dropped line refused", err)
	}
}

func failedAnalysis(string, []string, wtsync.FoldTargets, *wtsync.Config) (wtsync.FixupAnalysis, error) {
	return wtsync.FixupAnalysis{}, errors.New("merge-tree: out of cheese")
}

// asAnOlderRecord takes out of the stack's record of epoch what a wt that
// recorded neither a fold's context nor its targets did not write.
func asAnOlderRecord(t *testing.T, main string, epoch int64) {
	t.Helper()
	path := filepath.Join(main, ".git", "wt-sync-stack", strconv.FormatInt(epoch, 10)+".json")
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var rec map[string]any
	if err := json.Unmarshal(b, &rec); err != nil {
		t.Fatal(err)
	}
	delete(rec, "context")
	delete(rec, "foldTargets")
	if b, err = json.Marshal(rec); err != nil {
		t.Fatal(err)
	}
	gittest.WriteFile(t, path, string(b))
}

// A dropped hunk of a gap in doubt is refused with no commit to move it to.
func TestResumeOffersNoRetargetForADroppedHunkInDoubt(t *testing.T) {
	// In its own process: it swaps syncrun.AnalyseFixupsOf.
	if gittest.OwnProcess(t) {
		return
	}
	if testing.Short() {
		t.Skip("integration: a stack over real repositories and worktrees")
	}
	was := syncrun.AnalyseFixupsOf
	t.Cleanup(func() { syncrun.AnalyseFixupsOf = was })
	syncrun.AnalyseFixupsOf = func(dir string, commits []string, targets wtsync.FoldTargets, cfg *wtsync.Config) (wtsync.FixupAnalysis, error) {
		a, err := was(dir, commits, targets, cfg)
		for i := range a.Gaps {
			a.Gaps[i].Doubt = "wt cannot tell"
		}
		return a, err
	}
	ctx, _, _ := handedAtFixup(t, 602, gittest.StateTS("size: 20,", ""))
	opts := noResumeAgents()
	opts.Push = syncrun.PushNever
	_, err := syncResumeJSON(t, ctx, gittest.ContextTmp, opts)
	if err == nil || !strings.Contains(err.Error(), "the resolution drops 1 line of") || !strings.Contains(err.Error(), "--allow-dropped") {
		t.Fatalf("resume: err %v, want the dropped line refused", err)
	}
	if strings.Contains(err.Error(), "into a fixup of") {
		t.Errorf("resume: %v, offers a retarget for a gap in doubt", err)
	}
}

// twoStopLine is branch tmp/rev in its own worktree: a fixup of "feat: a"
// that stops the fold, and then the fixup named second, which changes a file
// only "feat: c" adds.
func twoStopLine(t *testing.T, second string) (*kit.Context, string) {
	t.Helper()
	var tmp string
	ctx, _ := synccmdtest.OpenLine(t, func(main, wtDir string) {
		commit := func(msg string, files ...string) {
			for i := 0; i < len(files); i += 2 {
				gittest.WriteFile(t, filepath.Join(main, files[i]), files[i+1])
			}
			gittest.Git(t, main, "add", "-A")
			gittest.Git(t, main, "commit", "-q", "--no-verify", "-m", msg)
		}
		commit("base", ".wt-sync.yaml", synccmdtest.StackYAML)
		gittest.Git(t, main, "checkout", "-q", "-b", "tmp/rev")
		commit("feat: a", "a.txt", "a\n")
		gittest.Git(t, main, "branch", "low1")
		commit("feat: b", "b.txt", "b\n")
		commit("feat: c", "t.txt", "one\n", "u.txt", "u\n")
		commit("fixup! feat: a", "u.txt", "u\nu2\n")
		commit(second, "t.txt", "one\ntwo\n")
		gittest.Git(t, main, "checkout", "-q", "main")
		gittest.Git(t, main, "remote", "add", "origin", main)
		gittest.Git(t, main, "fetch", "-q", "origin")
		tmp = filepath.Join(wtDir, "tmp_rev")
		gittest.Git(t, main, "worktree", "add", "-q", tmp, "tmp/rev")
	})
	return ctx, tmp
}

// stopTools stages a resolution in tmp, and reads the handover's state there.
func stopTools(t *testing.T, tmp string) (resolve func(path, content string), state func() wtsync.State) {
	t.Helper()
	resolve = func(path, content string) {
		t.Helper()
		gittest.WriteFile(t, filepath.Join(tmp, path), content)
		testkit.GitIn(t, tmp, "add", path)
	}
	state = func() wtsync.State {
		t.Helper()
		gitDir, err := wtsync.GitDir(tmp)
		if err != nil {
			t.Fatal(err)
		}
		st, ok, err := wtsync.ReadState(gitDir)
		if err != nil || !ok {
			t.Fatalf("state %v %v", ok, err)
		}
		return st
	}
	return resolve, state
}
