package synckeep

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/anlindstrom/wt/internal/agents"
	"github.com/anlindstrom/wt/internal/commands/kit"
	"github.com/anlindstrom/wt/internal/commands/provision/provisiontest"
	"github.com/anlindstrom/wt/internal/commands/synccmd"
	"github.com/anlindstrom/wt/internal/commands/synckeep/keepstate"
	"github.com/anlindstrom/wt/internal/commands/syncrun"
	"github.com/anlindstrom/wt/internal/commands/testkit"
	"github.com/anlindstrom/wt/internal/gittest"
)

// keepDay is the day the test clock runs on: not today, so a time printed
// against the real clock carries the date.
var keepDay = time.Date(2025, 3, 4, 14, 20, 0, 0, time.Local)

// keepOpts is a keeper pass with no sessions anywhere and a clock that moves
// a second per reading (a run's safety ref is named by its epoch, so two
// passes at one instant would collide).
func keepOpts(push syncrun.PushMode) KeepOptions {
	tick := 0
	return KeepOptions{
		Push: push,
		VerbOptions: syncrun.VerbOptions{
			Agents: []agents.Agent{},
			Now: func() time.Time {
				tick++
				return keepDay.Add(time.Duration(tick-1) * time.Second)
			},
		},
	}
}

// A pass rebases the ready worktree, pushes it, and leaves the log and the
// json behind: the json's trunk is the tip the pass saw.
func TestSyncKeepRunRebasesAReadyWorktreeAndRecordsThePass(t *testing.T) {
	t.Parallel()
	ctx, bump := provisiontest.RunFixture(t, false)
	var out bytes.Buffer
	if err := Run(ctx, keepOpts(syncrun.PushAlways), &out); err != nil {
		t.Fatalf("err %v\n%s", err, out.String())
	}
	s := out.String()
	for _, want := range []string{"wt sync keep once  origin/main ", "→", "every ready worktree: bump\n", "✓ rebased 1 commit", "✓ pushed feat_wt/bump", "kept: rebased 1, pushed 1, left 0 · log "} {
		if !strings.Contains(s, want) {
			t.Errorf("output lacks %q:\n%s", want, s)
		}
	}
	if !testkit.GitAncestor(t, ctx.Repo.MainRoot, "origin/main", "feat_wt/bump") {
		t.Fatal("bump is not on trunk")
	}
	if testkit.GitOut(t, ctx.Repo.MainRoot, "rev-parse", "refs/remotes/origin/feat_wt/bump") != testkit.GitOut(t, bump, "rev-parse", "HEAD") {
		t.Fatal("bump was not pushed")
	}
	logPath, _ := keepFiles(t, ctx)
	logged, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"2025-03-04 14:20:00  origin/main ", "\n  rebased  bump\n", "\n  pushed   bump\n", "\n  left     none\n", "\n  result   rebased 1, pushed 1, left 0\n", "\n    wt sync rebase  onto origin/main"} {
		if !strings.Contains(string(logged), want) {
			t.Errorf("log lacks %q:\n%s", want, logged)
		}
	}
	st := readKeep(t, ctx)
	if st.TrunkSHA != testkit.GitOut(t, ctx.Repo.MainRoot, "rev-parse", "origin/main") || st.Result != "rebased 1, pushed 1, left 0" || st.PID != 0 {
		t.Fatalf("state %+v", st)
	}
	if st.Interval != "30m" || !st.NextRun.Equal(st.LastRun.Add(30*time.Minute)) {
		t.Fatalf("next run %+v", st)
	}
}

// A keeper has nobody to ask: a worktree with a session in it, even an idle
// one a run would ask about, is left alone and named with the session.
func TestSyncKeepRunLeavesAWorktreeWithAnIdleSessionAlone(t *testing.T) {
	t.Parallel()
	ctx, bump := provisiontest.RunFixture(t, false)
	old := testkit.GitOut(t, bump, "rev-parse", "HEAD")
	opts := keepOpts(syncrun.PushAlways)
	opts.Agents = testkit.IdleIn(t, bump, "parked")
	opts.Confirm = func([]string) bool { t.Fatal("a keeper asked a question"); return false }
	var out bytes.Buffer
	if err := Run(ctx, opts, &out); err != nil {
		t.Fatalf("nothing to do is not an error: %v\n%s", err, out.String())
	}
	s := out.String()
	for _, want := range []string{"nothing is ready to rebase\n", "left as they are: bump recipe, session parked (idle)\n", "kept: nothing to rebase, left 1"} {
		if !strings.Contains(s, want) {
			t.Errorf("output lacks %q:\n%s", want, s)
		}
	}
	if testkit.GitOut(t, bump, "rev-parse", "HEAD") != old {
		t.Fatal("bump moved under the session")
	}
}

// Trunk where the last pass left it is nothing to do: one line, one log
// entry, no run.
func TestSyncKeepRunDoesNothingWhileTrunkIsUnchanged(t *testing.T) {
	t.Parallel()
	ctx, _ := provisiontest.RunFixture(t, false)
	opts := keepOpts(syncrun.PushAlways) // one clock across the passes
	var out bytes.Buffer
	if err := Run(ctx, opts, &out); err != nil {
		t.Fatalf("err %v\n%s", err, out.String())
	}
	out.Reset()
	if err := Run(ctx, opts, &out); err != nil {
		t.Fatalf("err %v\n%s", err, out.String())
	}
	sha := testkit.GitOut(t, ctx.Repo.MainRoot, "rev-parse", "origin/main")
	if want := "wt sync keep once  origin/main " + sha[:7] + " unchanged; nothing to do\n"; out.String() != want {
		t.Fatalf("second pass printed %q, want %q", out.String(), want)
	}
	logPath, _ := keepFiles(t, ctx)
	logged, _ := os.ReadFile(logPath)
	if !strings.HasSuffix(string(logged), "  origin/main "+sha[:7]+" unchanged; nothing to do\n") {
		t.Fatalf("log:\n%s", logged)
	}
	if st := readKeep(t, ctx); st.Result != "trunk unchanged" {
		t.Fatalf("state %+v", st)
	}
	// Trunk moves: the next pass runs again.
	testkit.WriteFile(t, ctx.Repo.MainRoot, "b.txt", "b\n")
	testkit.GitOut(t, ctx.Repo.MainRoot, "add", "-A")
	testkit.GitOut(t, ctx.Repo.MainRoot, "commit", "-q", "-m", "trunk again")
	out.Reset()
	if err := Run(ctx, opts, &out); err != nil {
		t.Fatalf("err %v\n%s", err, out.String())
	}
	if !strings.Contains(out.String(), "(fetched)\nwt sync rebase  onto origin/main") {
		t.Fatalf("trunk moved and the pass did not run:\n%s", out.String())
	}
}

// Two keepers never overlap: a pass holds the lock for its length, and a
// pass that finds it held exits saying so, naming the pid the json records,
// touching nothing. The json alone holds nobody: a pid left behind by an
// interrupted pass, alive again as some other process, does not block.
func TestSyncKeepRunRefusesToOverlapALivePass(t *testing.T) {
	t.Parallel()
	ctx, bump := provisiontest.RunFixture(t, false)
	gitDir, _, statePath, err := keepstate.KeepPaths(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := writeKeepState(statePath, keepstate.KeepState{PID: os.Getpid(), Started: keepDay.Add(-20 * time.Minute)}); err != nil {
		t.Fatal(err)
	}
	lock, held, err := acquireKeepLock(gitDir)
	if err != nil || held {
		t.Fatalf("lock: %v, held %v", err, held)
	}
	old := testkit.GitOut(t, bump, "rev-parse", "HEAD")
	opts := keepOpts(syncrun.PushAlways)
	var out bytes.Buffer
	err = Run(ctx, opts, &out)
	if err == nil || err.Error() != "a keeper pass is already running (pid "+strconv.Itoa(os.Getpid())+" since 14:00); nothing rebased" {
		t.Fatalf("err %v\n%s", err, out.String())
	}
	if testkit.GitOut(t, bump, "rev-parse", "HEAD") != old {
		t.Fatal("bump moved under a live pass")
	}
	// The lock released, the pid in the json is this very test, alive and
	// not a keeper: it holds nothing, and the pass goes ahead.
	_ = keepstate.ReleaseKeepLock(lock)
	out.Reset()
	if err := Run(ctx, opts, &out); err != nil {
		t.Fatalf("a stale pid held the keeper: %v\n%s", err, out.String())
	}
}

// Two passes started at the same moment: exactly one runs.
func TestSyncKeepRunStartedTwiceAtOnceRunsOnce(t *testing.T) {
	t.Parallel()
	ctx, _ := provisiontest.RunFixture(t, false)
	var wg sync.WaitGroup
	errs := make([]error, 2)
	outs := make([]testkit.LockedBuffer, 2)
	for i := range errs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs[i] = Run(ctx, keepOpts(syncrun.PushAlways), &outs[i])
		}()
	}
	wg.Wait()
	refused, ran := 0, 0
	for i, err := range errs {
		switch {
		case err == nil && strings.Contains(outs[i].String(), "rebased 1 commit"):
			ran++
		case err != nil && strings.Contains(err.Error(), "a keeper pass is already running"):
			refused++
		default:
			t.Errorf("pass %d: err %v\n%s", i, err, outs[i].String())
		}
	}
	if ran != 1 || refused != 1 {
		t.Fatalf("%d ran, %d refused; want one of each", ran, refused)
	}
}

// An unattended pass has to know who is in a worktree. Without a claude to
// ask it rebases nothing, says so, and records that as the problem.
func TestSyncKeepRunRebasesNothingWhenSessionsCannotBeListed(t *testing.T) {
	// Not parallel: sets PATH for the whole test binary, so that no claude is on it.
	ctx, bump := provisiontest.RunFixture(t, false)
	// A PATH with git and nothing else on it: no claude, wherever this runs.
	gitPath, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	if err := os.Symlink(gitPath, filepath.Join(bin, "git")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	// The real listing, which looks for claude before it reads anything.
	testkit.AgentsOf(ctx).Required = agents.ListOtherAgentsRequired
	old := testkit.GitOut(t, bump, "rev-parse", "HEAD")
	opts := keepOpts(syncrun.PushAlways)
	opts.Agents = nil
	var out bytes.Buffer
	err = Run(ctx, opts, &out)
	want := "cannot list agent sessions (claude is not on the PATH); an unattended pass needs them, nothing rebased"
	if err == nil || err.Error() != want {
		t.Fatalf("err %v\n%s", err, out.String())
	}
	if testkit.GitOut(t, bump, "rev-parse", "HEAD") != old {
		t.Fatal("bump moved with nobody able to say who was in it")
	}
	st := readKeep(t, ctx)
	if st.TrunkSHA != "" || st.Problem != "failed: "+want {
		t.Fatalf("state %+v", st)
	}
	logPath, _ := keepFiles(t, ctx)
	if logged, _ := os.ReadFile(logPath); !strings.Contains(string(logged), "    "+want+"\n") {
		t.Fatalf("log:\n%s", logged)
	}
}

// A log that cannot be written fails the pass before anything moves: the
// log is the record a background job promises.
func TestSyncKeepRunFailsWhenTheLogCannotBeWritten(t *testing.T) {
	t.Parallel()
	ctx, bump := provisiontest.RunFixture(t, false)
	logPath, _ := keepFiles(t, ctx)
	if err := os.MkdirAll(logPath, 0o755); err != nil {
		t.Fatal(err)
	}
	old := testkit.GitOut(t, bump, "rev-parse", "HEAD")
	var out bytes.Buffer
	err := Run(ctx, keepOpts(syncrun.PushAlways), &out)
	if err == nil || !strings.HasPrefix(err.Error(), "cannot write the log "+logPath+": ") || !strings.HasSuffix(err.Error(), "; nothing rebased") {
		t.Fatalf("err %v\n%s", err, out.String())
	}
	if testkit.GitOut(t, bump, "rev-parse", "HEAD") != old {
		t.Fatal("bump moved with no log to say so")
	}
	if st := readKeep(t, ctx); st.TrunkSHA != "" || !strings.HasPrefix(st.Problem, "failed: cannot write the log: ") {
		t.Fatalf("state %+v", st)
	}
}

// The log is written as the pass goes: a pass interrupted in the middle of
// a slow deferred step leaves everything up to the interrupt, and the way
// back, on disk, where a launchd job with its stdout on /dev/null has
// nothing else.
func TestSyncKeepRunInterruptedLeavesTheOutputSoFarInTheLog(t *testing.T) {
	t.Parallel()
	if os.Getenv(testkit.InterruptChild) == "" {
		out, status := testkit.InterruptedChild(t)
		_, rest, ok := strings.Cut(out, "LOG=")
		logPath, _, _ := strings.Cut(rest, "\n")
		if !ok || status != kit.InterruptStatus {
			t.Fatalf("status %d, log path %q:\n%s", status, logPath, out)
		}
		logged, err := os.ReadFile(logPath)
		if err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		for _, want := range []string{"    wt sync rebase  onto origin/main", "      ✓ rebased 1 commit onto origin/main", "interrupted after rebasing bump"} {
			if !strings.Contains(string(logged), want) {
				t.Errorf("log lacks %q:\n%s", want, logged)
			}
		}
		return
	}
	ctx, _ := provisiontest.RunFixture(t, false)
	main := ctx.Repo.MainRoot
	started := filepath.Join(t.TempDir(), "started")
	yaml, err := os.ReadFile(filepath.Join(main, ".wt-sync.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	testkit.WriteFile(t, main, ".wt-sync.yaml", string(yaml)+"defer:\n  - run: touch "+started+"; sleep 30\n    paths: [v.txt]\n")
	testkit.GitIn(t, main, "commit", "-q", "-am", "declare a slow step")
	testkit.GitIn(t, main, "fetch", "-q", "origin")
	logPath, _ := keepFiles(t, ctx)
	fmt.Println("LOG=" + logPath)
	go func() {
		for {
			if _, err := os.Stat(started); err == nil {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		_ = syscall.Kill(os.Getpid(), syscall.SIGINT)
	}()
	err = Run(ctx, keepOpts(syncrun.PushAlways), os.Stdout)
	t.Fatalf("the pass returned (%v) instead of being interrupted", err)
}

// --no-push rebases and prints the push command for each worktree that
// finished, into the log when the job runs it.
func TestSyncKeepRunNoPushPrintsThePushCommands(t *testing.T) {
	t.Parallel()
	ctx, bump := provisiontest.RunFixture(t, false)
	var out bytes.Buffer
	if err := Run(ctx, keepOpts(syncrun.PushNever), &out); err != nil {
		t.Fatalf("err %v\n%s", err, out.String())
	}
	if !strings.Contains(out.String(), "push: git -C "+bump+" push --force-with-lease --force-if-includes") {
		t.Fatalf("out:\n%s", out.String())
	}
	if !strings.Contains(out.String(), "kept: rebased 1, pushed 0, left 0, unpushed 1") {
		t.Fatalf("out:\n%s", out.String())
	}
	if testkit.GitOut(t, ctx.Repo.MainRoot, "rev-parse", "refs/remotes/origin/feat_wt/bump") == testkit.GitOut(t, bump, "rev-parse", "HEAD") {
		t.Fatal("bump was pushed under --no-push")
	}
}

// Under --no-push the push is a person's, and the keeper keeps reminding:
// the command is printed again every pass, trunk moved or not, until origin
// has the tip, after which the pass has nothing to do again.
func TestSyncKeepRunNoPushRepeatsThePushCommandUntilItIsPushedByHand(t *testing.T) {
	t.Parallel()
	ctx, bump := provisiontest.RunFixture(t, false)
	testkit.BareOrigin(t, ctx)
	onMachine(t, ctx, "darwin")
	opts := keepOpts(syncrun.PushNever)
	var out bytes.Buffer
	if err := Run(ctx, opts, &out); err != nil {
		t.Fatalf("err %v\n%s", err, out.String())
	}
	st := readKeep(t, ctx)
	if len(st.Unpushed) != 1 || st.Unpushed[0].Work != "bump" || st.Unpushed[0].Tip != testkit.GitOut(t, bump, "rev-parse", "HEAD") || st.Problem != "" {
		t.Fatalf("state %+v", st)
	}
	sha := testkit.GitOut(t, ctx.Repo.MainRoot, "rev-parse", "origin/main")
	out.Reset()
	if err := Run(ctx, opts, &out); err != nil {
		t.Fatalf("err %v\n%s", err, out.String())
	}
	s := out.String()
	for _, want := range []string{"wt sync keep once  origin/main " + sha[:7] + " unchanged; 1 push to retry\n", "push: git -C " + bump + " push --force-with-lease --force-if-includes", "kept: trunk unchanged, pushed 0, unpushed 1 · log "} {
		if !strings.Contains(s, want) {
			t.Errorf("output lacks %q:\n%s", want, s)
		}
	}
	if strings.Contains(s, "wt sync rebase  onto") {
		t.Fatalf("trunk unchanged, yet the run ran:\n%s", s)
	}
	out.Reset()
	if err := Status(ctx, keepDay, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "\nunpushed bump\n") {
		t.Fatalf("status:\n%s", out.String())
	}
	testkit.GitOut(t, bump, "push", "-q", "--force-with-lease", "origin", "feat_wt/bump")
	out.Reset()
	if err := Run(ctx, opts, &out); err != nil {
		t.Fatalf("err %v\n%s", err, out.String())
	}
	if want := "wt sync keep once  origin/main " + sha[:7] + " unchanged; nothing to do\n"; out.String() != want {
		t.Fatalf("pushed by hand, yet: %q", out.String())
	}
	if st := readKeep(t, ctx); len(st.Unpushed) != 0 {
		t.Fatalf("state %+v", st)
	}
}

// The pass that only retries says how many pushes it retries, the plural
// spelt as a person spells it.
func TestSyncKeepRunCountsThePushesItRetries(t *testing.T) {
	t.Parallel()
	ctx, bump := provisiontest.RunFixture(t, false)
	testkit.BareOrigin(t, ctx)
	opts := keepOpts(syncrun.PushNever)
	var out bytes.Buffer
	if err := Run(ctx, opts, &out); err != nil {
		t.Fatalf("err %v\n%s", err, out.String())
	}
	// A second branch the last pass left unpushed: origin lacks its tip.
	tip := testkit.GitOut(t, bump, "rev-parse", "HEAD")
	second := filepath.Join(filepath.Dir(bump), "second")
	testkit.GitOut(t, ctx.Repo.MainRoot, "worktree", "add", "-q", "-b", "feat_wt/second", second, tip)
	_, statePath := keepFiles(t, ctx)
	st := readKeep(t, ctx)
	st.Unpushed = append(st.Unpushed, keepstate.UnpushedTarget{Work: "second", Branch: "feat_wt/second", Path: second, Tip: tip})
	if err := writeKeepState(statePath, st); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := Run(ctx, opts, &out); err != nil {
		t.Fatalf("err %v\n%s", err, out.String())
	}
	sha := testkit.GitOut(t, ctx.Repo.MainRoot, "rev-parse", "origin/main")
	if want := "wt sync keep once  origin/main " + sha[:7] + " unchanged; 2 pushes to retry\n"; !strings.Contains(out.String(), want) {
		t.Fatalf("output lacks %q:\n%s", want, out.String())
	}
}

// The overview says when the repository was last kept, and the doctor has
// a keeper row; neither says anything about a repository never kept.
func TestSyncTableAndDoctorSayWhenTheRepositoryWasKept(t *testing.T) {
	t.Parallel()
	ctx, _ := provisiontest.RunFixture(t, false)
	onMachine(t, ctx, "darwin")
	var out bytes.Buffer
	if err := synccmd.Sync(ctx, synccmd.SyncOptions{NoFetch: true}, &out); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), "kept") {
		t.Fatalf("never kept, yet:\n%s", out.String())
	}
	out.Reset()
	if err := synccmd.SyncDoctor(ctx, synccmd.DoctorOptions{}, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "keeper       ok     not installed; wt sync keep start\n") {
		t.Fatalf("doctor:\n%s", out.String())
	}

	out.Reset()
	if err := Run(ctx, keepOpts(syncrun.PushAlways), &out); err != nil {
		t.Fatalf("err %v\n%s", err, out.String())
	}
	out.Reset()
	if err := synccmd.Sync(ctx, synccmd.SyncOptions{NoFetch: true}, &out); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(out.String(), "\n")
	if len(lines) < 2 || !strings.HasPrefix(lines[0], "against origin/main ") || lines[1] != "kept at Mar 4 14:20 · wt sync keep status" {
		t.Fatalf("table:\n%s", out.String())
	}
	out.Reset()
	if err := synccmd.SyncDoctor(ctx, synccmd.DoctorOptions{}, &out); err != nil {
		t.Fatal(err)
	}
	logPath, _ := keepFiles(t, ctx)
	if !strings.Contains(out.String(), "keeper       ok     not installed; wt sync keep start; last pass Mar 4 14:20 rebased 1, pushed 1, left 0; log "+logPath+"\n") {
		t.Fatalf("doctor:\n%s", out.String())
	}

	// A problem no clean pass has cleared is the doctor's business, whatever
	// the last pass itself came to.
	_, statePath := keepFiles(t, ctx)
	st := readKeep(t, ctx)
	st.Result = "trunk unchanged"
	st.Problem, st.ProblemAt = "failed: not completed: bump (push failed)", keepDay
	if err := writeKeepState(statePath, st); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := synccmd.SyncDoctor(ctx, synccmd.DoctorOptions{}, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "keeper       warn   not installed; wt sync keep start; last pass Mar 4 14:20 trunk unchanged; problem since Mar 4 14:20: failed: not completed: bump (push failed); log ") {
		t.Fatalf("doctor:\n%s", out.String())
	}

	// Without launchd only the installed part changes: a pass run from cron
	// still shows in the row, the table and the status.
	ctx.Machine.GOOS = "linux"
	out.Reset()
	if err := synccmd.SyncDoctor(ctx, synccmd.DoctorOptions{}, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "keeper       warn   no launchd here; run wt sync keep once from cron; last pass Mar 4 14:20 trunk unchanged; problem since Mar 4 14:20: failed: not completed: bump (push failed); log "+logPath+"\n") {
		t.Fatalf("doctor off macOS:\n%s", out.String())
	}
	out.Reset()
	if err := synccmd.Sync(ctx, synccmd.SyncOptions{NoFetch: true}, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "\nkept at Mar 4 14:20, problem since Mar 4 14:20 · wt sync keep status\n") {
		t.Fatalf("table off macOS:\n%s", out.String())
	}
	out.Reset()
	if err := Status(ctx, time.Now(), &out); err != nil {
		t.Fatal(err)
	}
	if want := "keeper   no launchd on this platform; run wt sync keep once from cron\nlast     Mar 4 14:20  trunk unchanged\nproblem  since Mar 4 14:20: failed: not completed: bump (push failed)\nlog      " + logPath + "\n"; out.String() != want {
		t.Fatalf("status off macOS:\n%s\nwant:\n%s", out.String(), want)
	}
}

// The plist is a pure function of the job, checked against a golden file.
func TestKeepPlistMatchesTheGoldenFile(t *testing.T) {
	t.Parallel()
	got := keepPlist(keepstate.KeepJob{
		Label:    "se.wt.sync-keep.myrepo-0123abcd",
		Exe:      "/usr/local/bin/wt",
		MainRoot: "/Users/me/code/myrepo",
		GitDir:   "/Users/me/code/myrepo/.git",
		Every:    90 * time.Minute,
		NoPush:   true,
		Env: map[string]string{
			"PATH":          "/opt/homebrew/bin:/usr/bin:/bin",
			"HOME":          "/Users/me",
			"SSH_AUTH_SOCK": "/Users/me/Library/Group Containers/1P&co/t/agent.sock",
		},
	})
	want, err := os.ReadFile(filepath.Join("testdata", "keep.plist"))
	if err != nil {
		t.Fatal(err)
	}
	if got != string(want) {
		t.Fatalf("plist differs from testdata/keep.plist:\n%s", got)
	}
}

// fakeLaunchctl writes a launchctl that records its arguments and
// remembers which jobs were bootstrapped so print answers as launchd would,
// and returns it and the file it records the calls in.
func fakeLaunchctl(t *testing.T) (exe, calls string) {
	t.Helper()
	dir := t.TempDir()
	log := filepath.Join(dir, "calls")
	loaded := filepath.Join(dir, "loaded.")
	script := "#!/bin/sh\necho \"$@\" >> " + log + "\ncase \"$1\" in\n" +
		"  bootstrap) touch " + loaded + "$(basename \"$3\" .plist) ;;\n" +
		"  bootout) rm -f " + loaded + "${2##*/} ;;\n" +
		"  print) [ -e " + loaded + "${2##*/} ] || exit 113 ;;\n" +
		"esac\nexit 0\n"
	exe = filepath.Join(dir, "launchctl")
	gittest.WriteExecutable(t, exe, script)
	return exe, log
}

// start writes the plist under the home's LaunchAgents with what the shell
// had, bootstraps it and refuses a second time; stop boots it out and
// removes it, and the table then says stopped.
func TestSyncKeepStartAndStopDriveLaunchd(t *testing.T) {
	t.Parallel()
	ctx, _ := provisiontest.RunFixture(t, false)
	calls := onMachine(t, ctx, "darwin")
	home := ctx.Machine.Home
	env := map[string]string{"PATH": "/usr/bin:/bin", "HOME": home, "SSH_AUTH_SOCK": "/tmp/agent.sock"}
	opts := KeepStartOptions{
		Every:  time.Hour,
		Getenv: func(k string) string { return env[k] },
		Now:    func() time.Time { return keepDay },
	}
	var out bytes.Buffer
	if err := Start(ctx, opts, &out); err != nil {
		t.Fatalf("err %v\n%s", err, out.String())
	}
	plists, _ := filepath.Glob(filepath.Join(home, "Library", "LaunchAgents", "se.wt.sync-keep.*.plist"))
	if len(plists) != 1 {
		t.Fatalf("plists %v", plists)
	}
	plist := plists[0]
	s := out.String()
	for _, want := range []string{
		"installed " + plist + "\n",
		"runs wt sync keep once every 1h in " + ctx.Repo.MainRoot + "; first at 15:20\n",
		"pushes through this shell's ssh agent (SSH_AUTH_SOCK captured; 1Password may ask to approve the key)\n",
		"· wt sync keep status\n",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("start lacks %q:\n%s", want, s)
		}
	}
	// The plist carries the shell's ssh command verbatim: the owner's alone.
	if info, err := os.Stat(plist); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("plist mode %v, err %v; want 0600", info.Mode().Perm(), err)
	}
	body, _ := os.ReadFile(plist)
	for _, want := range []string{"<string>sync</string>", "<string>--every</string>\n\t\t<string>1h</string>", "<integer>3600</integer>", "<key>SSH_AUTH_SOCK</key>\n\t\t<string>/tmp/agent.sock</string>", "<key>WorkingDirectory</key>\n\t<string>" + ctx.Repo.MainRoot + "</string>", "<key>GIT_CONFIG_KEY_0</key>\n\t\t<string>commit.gpgsign</string>\n\t\t<key>GIT_CONFIG_VALUE_0</key>\n\t\t<string>false</string>"} {
		if !strings.Contains(string(body), want) {
			t.Errorf("plist lacks %q:\n%s", want, body)
		}
	}
	if strings.Contains(string(body), "GIT_SSH_COMMAND") {
		t.Errorf("GIT_SSH_COMMAND captured though the shell had none:\n%s", body)
	}
	// It asks launchd whether a job with no plist is still loaded, then loads.
	called, _ := os.ReadFile(calls)
	domain := "gui/" + strconv.Itoa(os.Getuid())
	label := strings.TrimSuffix(filepath.Base(plist), ".plist")
	if want := "print " + domain + "/" + label + "\nbootstrap " + domain + " " + plist + "\n"; string(called) != want {
		t.Fatalf("launchctl was called with %q, want %q", called, want)
	}

	out.Reset()
	err := Start(ctx, opts, &out)
	if err == nil || err.Error() != "a keeper is already installed here: "+plist+"; wt sync keep status" {
		t.Fatalf("second start: %v", err)
	}

	out.Reset()
	if err := Status(ctx, opts.Now(), &out); err != nil {
		t.Fatal(err)
	}
	if want := "keeper   installed, every 1h, loaded · " + plist + "\nlast     never\nnext     15:20\nlog      "; !strings.HasPrefix(out.String(), want) {
		t.Fatalf("status:\n%s", out.String())
	}
	out.Reset()
	if err := synccmd.Sync(ctx, synccmd.SyncOptions{NoFetch: true}, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "\nkeeper installed, first pass at ") {
		t.Fatalf("table:\n%s", out.String())
	}

	out.Reset()
	if err := Stop(ctx, &out); err != nil {
		t.Fatalf("stop: %v\n%s", err, out.String())
	}
	if want := "stopped " + label + "; removed " + plist + "\n"; out.String() != want {
		t.Fatalf("stop printed %q, want %q", out.String(), want)
	}
	if _, err := os.Stat(plist); !os.IsNotExist(err) {
		t.Fatal("the plist is still there")
	}
	called, _ = os.ReadFile(calls)
	if !strings.HasSuffix(string(called), "bootout gui/"+strconv.Itoa(os.Getuid())+"/"+label+"\n") {
		t.Fatalf("launchctl calls:\n%s", called)
	}
	out.Reset()
	if err := Status(ctx, opts.Now(), &out); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(out.String(), "keeper   stopped · wt sync keep start\n") {
		t.Fatalf("status after stop:\n%s", out.String())
	}
	if err := Stop(ctx, &out); err == nil || err.Error() != "no keeper is installed here; wt sync keep start" {
		t.Fatalf("second stop: %v", err)
	}
}

// start names an agent launcher's agent-ssh for what it is: a push through
// it needs fnox's cache, which a launchd job cannot refill.
func TestSyncKeepStartWarnsAboutAnAgentLaunchersKey(t *testing.T) {
	t.Parallel()
	env := map[string]string{"PATH": "/usr/bin:/bin", "TMPDIR": "/var/folders/xy/T/", "GIT_SSH_COMMAND": "/Users/me/dotfiles/.config/agents/bin/agent-ssh", "FNOX_SECRET": "secret"}
	ctx, _ := provisiontest.RunFixture(t, false)
	onMachine(t, ctx, "darwin")
	var out bytes.Buffer
	if err := Start(ctx, KeepStartOptions{Getenv: func(k string) string { return env[k] }}, &out); err != nil {
		t.Fatalf("err %v\n%s", err, out.String())
	}
	if !strings.Contains(out.String(), "an agent launcher's agent-ssh: it works while fnox has the agent key cached") {
		t.Fatalf("start:\n%s", out.String())
	}
	job, err := keepstate.KeepJobFor(ctx)
	if err != nil {
		t.Fatal(err)
	}
	body, err := os.ReadFile(job.PlistPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(body), "secret") {
		t.Fatalf("an uncaptured variable reached the plist:\n%s", body)
	}
	if !strings.Contains(string(body), "<string>/var/folders/xy/T/</string>") {
		t.Fatalf("TMPDIR, where fnox's socket is, is not in the plist:\n%s", body)
	}
}

// A plist removed by hand leaves the job loaded until logout: status says
// so, and stop boots it out by its label.
func TestSyncKeepStopBootsOutAJobWhosePlistIsGone(t *testing.T) {
	t.Parallel()
	ctx, _ := provisiontest.RunFixture(t, false)
	calls := onMachine(t, ctx, "darwin")
	var out bytes.Buffer
	if err := Start(ctx, KeepStartOptions{Getenv: func(string) string { return "" }}, &out); err != nil {
		t.Fatalf("err %v\n%s", err, out.String())
	}
	job, err := keepstate.KeepJobFor(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(job.PlistPath); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := Status(ctx, keepDay, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(out.String(), "keeper   loaded but its plist is gone · wt sync keep stop, then start\n") {
		t.Fatalf("status:\n%s", out.String())
	}
	out.Reset()
	if err := Stop(ctx, &out); err != nil {
		t.Fatalf("stop: %v", err)
	}
	if want := "stopped " + job.Label + "; its plist was already gone\n"; out.String() != want {
		t.Fatalf("stop printed %q, want %q", out.String(), want)
	}
	if called, _ := os.ReadFile(calls); !strings.HasSuffix(string(called), "bootout gui/"+strconv.Itoa(os.Getuid())+"/"+job.Label+"\n") {
		t.Fatalf("launchctl calls:\n%s", called)
	}
}

// A pass that failed keeps the trunk it saw out of the record, so the next
// pass tries again, and leaves a problem the status, the table and the
// doctor carry. A refused push is the case that matters: the branch is
// rebased, so the retry has nothing to rebase, and the push itself is
// offered again every pass until it goes through; only then is the problem
// cleared.
func TestSyncKeepRunRetriesARefusedPushUntilItGoesThrough(t *testing.T) {
	t.Parallel()
	ctx, bump := provisiontest.RunFixture(t, false)
	testkit.BareOrigin(t, ctx)
	onMachine(t, ctx, "darwin")
	pushURL := testkit.GitOut(t, ctx.Repo.MainRoot, "remote", "get-url", "--push", "origin")
	testkit.GitOut(t, ctx.Repo.MainRoot, "remote", "set-url", "--push", "origin", filepath.Join(t.TempDir(), "nowhere"))
	opts := keepOpts(syncrun.PushAlways)
	var out bytes.Buffer
	err := Run(ctx, opts, &out)
	if err == nil || err.Error() != "not completed: bump (push failed)" {
		t.Fatalf("err %v\n%s", err, out.String())
	}
	command := "push: git -C " + bump + " push --force-with-lease --force-if-includes"
	if !strings.Contains(out.String(), command) {
		t.Fatalf("the failed push is not spelled out:\n%s", out.String())
	}
	// In the log too: under launchd stdout goes nowhere.
	logPath, _ := keepFiles(t, ctx)
	if logged, _ := os.ReadFile(logPath); !strings.Contains(string(logged), "    "+command) || !strings.Contains(string(logged), "      ✗ push of feat_wt/bump failed") {
		t.Fatalf("log:\n%s", logged)
	}
	tip := testkit.GitOut(t, bump, "rev-parse", "HEAD")
	st := readKeep(t, ctx)
	if st.TrunkSHA != "" || st.Problem != "failed: not completed: bump (push failed)" || !st.ProblemAt.Equal(keepDay) {
		t.Fatalf("state %+v", st)
	}
	if len(st.Unpushed) != 1 || st.Unpushed[0] != (keepstate.UnpushedTarget{Work: "bump", Branch: "feat_wt/bump", Path: bump, Tip: tip}) {
		t.Fatalf("unpushed %+v", st.Unpushed)
	}
	out.Reset()
	if err := Status(ctx, keepDay, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "\nproblem  since 14:20: failed: not completed: bump (push failed)\nunpushed bump\n") {
		t.Fatalf("status:\n%s", out.String())
	}
	out.Reset()
	if err := synccmd.Sync(ctx, synccmd.SyncOptions{NoFetch: true}, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "\nkept at Mar 4 14:20, problem since Mar 4 14:20 · wt sync keep status\n") {
		t.Fatalf("table:\n%s", out.String())
	}
	out.Reset()
	if err := synccmd.SyncDoctor(ctx, synccmd.DoctorOptions{}, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "keeper       warn   not installed; wt sync keep start; last pass Mar 4 14:20 failed: not completed: bump (push failed); problem since Mar 4 14:20: failed: not completed: bump (push failed); unpushed: bump; log ") {
		t.Fatalf("doctor:\n%s", out.String())
	}

	// Still refused: the retry is the pass's failure, and the problem stays.
	out.Reset()
	if err := Run(ctx, opts, &out); err == nil || err.Error() != "not completed: bump (push failed)" {
		t.Fatalf("err %v\n%s", err, out.String())
	}
	if !strings.Contains(out.String(), "✗ push of feat_wt/bump failed") {
		t.Fatalf("the push was not retried:\n%s", out.String())
	}
	if st := readKeep(t, ctx); st.TrunkSHA != "" || st.Problem == "" || len(st.Unpushed) != 1 {
		t.Fatalf("state %+v", st)
	}

	// Origin reachable again: the next pass has nothing to rebase (bump is
	// current) and pushes it anyway, which clears the problem and records
	// trunk.
	testkit.GitOut(t, ctx.Repo.MainRoot, "remote", "set-url", "--push", "origin", pushURL)
	out.Reset()
	if err := Run(ctx, opts, &out); err != nil {
		t.Fatalf("err %v\n%s", err, out.String())
	}
	s := out.String()
	for _, want := range []string{"nothing is ready to rebase\n", "✓ pushed feat_wt/bump", "kept: nothing to rebase, left 0, pushed 1 · log "} {
		if !strings.Contains(s, want) {
			t.Errorf("output lacks %q:\n%s", want, s)
		}
	}
	if strings.Contains(s, "rebased 1 commit") {
		t.Fatalf("rebased again:\n%s", s)
	}
	if testkit.GitOut(t, ctx.Repo.MainRoot, "rev-parse", "refs/remotes/origin/feat_wt/bump") != tip {
		t.Fatal("bump did not reach origin")
	}
	st = readKeep(t, ctx)
	if st.TrunkSHA != testkit.GitOut(t, ctx.Repo.MainRoot, "rev-parse", "origin/main") || st.Problem != "" || !st.ProblemAt.IsZero() || len(st.Unpushed) != 0 {
		t.Fatalf("state %+v", st)
	}
	out.Reset()
	if err := Status(ctx, keepDay, &out); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), "problem") || strings.Contains(out.String(), "unpushed") {
		t.Fatalf("status:\n%s", out.String())
	}
}

// A branch somebody moved after the refused push is theirs: it is dropped
// from the retries without a push, and the pass ends clean.
func TestSyncKeepRunDropsAnUnpushedBranchThatMoved(t *testing.T) {
	t.Parallel()
	ctx, bump := provisiontest.RunFixture(t, false)
	pushURL := testkit.GitOut(t, ctx.Repo.MainRoot, "remote", "get-url", "--push", "origin")
	testkit.GitOut(t, ctx.Repo.MainRoot, "remote", "set-url", "--push", "origin", filepath.Join(t.TempDir(), "nowhere"))
	opts := keepOpts(syncrun.PushAlways)
	var out bytes.Buffer
	if err := Run(ctx, opts, &out); err == nil {
		t.Fatalf("the push went through to nowhere:\n%s", out.String())
	}
	testkit.WriteFile(t, bump, "mine.txt", "mine\n")
	testkit.GitOut(t, bump, "add", "-A")
	testkit.GitOut(t, bump, "commit", "-q", "-m", "moved by hand")
	testkit.GitOut(t, ctx.Repo.MainRoot, "remote", "set-url", "--push", "origin", pushURL)
	out.Reset()
	if err := Run(ctx, opts, &out); err != nil {
		t.Fatalf("err %v\n%s", err, out.String())
	}
	if strings.Contains(out.String(), "pushed feat_wt/bump") {
		t.Fatalf("a branch that moved was pushed:\n%s", out.String())
	}
	if st := readKeep(t, ctx); len(st.Unpushed) != 0 || st.Problem != "" {
		t.Fatalf("state %+v", st)
	}
}

// A pass Ctrl-C or a bootout ended leaves its pid in the json: the status
// says it was interrupted rather than running, and the next pass goes ahead.
func TestSyncKeepStatusSaysWhenAPassWasInterrupted(t *testing.T) {
	t.Parallel()
	ctx, _ := provisiontest.RunFixture(t, false)
	onMachine(t, ctx, "darwin")
	_, statePath := keepFiles(t, ctx)
	// The largest pid the kernel hands out is below this on every platform
	// wt runs on, so nothing is running under it.
	dead := 1<<31 - 1
	if err := writeKeepState(statePath, keepstate.KeepState{PID: dead, Started: keepDay.Add(-20 * time.Minute)}); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := Status(ctx, keepDay, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "\npass     interrupted at 14:00 (pid "+strconv.Itoa(dead)+"); the next one goes ahead\n") {
		t.Fatalf("status:\n%s", out.String())
	}
	// With the lock held a pass is running, whatever pid the json names.
	gitDir, _, _, err := keepstate.KeepPaths(ctx)
	if err != nil {
		t.Fatal(err)
	}
	lock, held, err := acquireKeepLock(gitDir)
	if err != nil || held {
		t.Fatalf("lock: %v, held %v", err, held)
	}
	defer func() { _ = keepstate.ReleaseKeepLock(lock) }()
	out.Reset()
	if err := Status(ctx, keepDay, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "\npass     running, pid "+strconv.Itoa(dead)+" since 14:00\n") {
		t.Fatalf("status:\n%s", out.String())
	}
}

// An installed keeper whose next pass is more than an interval overdue is
// said to be: launchd is not running it.
func TestSyncKeepStatusSaysWhenTheNextPassIsOverdue(t *testing.T) {
	t.Parallel()
	ctx, _ := provisiontest.RunFixture(t, false)
	onMachine(t, ctx, "darwin")
	var out bytes.Buffer
	if err := Start(ctx, KeepStartOptions{Getenv: func(string) string { return "" }, Now: func() time.Time { return keepDay }}, &out); err != nil {
		t.Fatalf("err %v\n%s", err, out.String())
	}
	out.Reset()
	if err := Status(ctx, keepDay.Add(2*time.Hour), &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "\nnext     14:50 (overdue)\n") {
		t.Fatalf("status:\n%s", out.String())
	}
}

// A pass turns commit signing off for every git it starts, read by a
// deferred step while the pass runs, without touching the process
// environment. The flag is the process's, so the pass runs in a child test
// binary where no other test has run one.
func TestSyncKeepRunTurnsCommitSigningOff(t *testing.T) {
	t.Parallel()
	if os.Getenv(testkit.InterruptChild) == "" {
		out, status := testkit.InterruptedChild(t)
		if status != 0 || !strings.Contains(out, "\nSIGNING=false\n") {
			t.Fatalf("status %d; want the deferred step to see commit.gpgsign=false:\n%s", status, out)
		}
		return
	}
	ctx, _ := provisiontest.RunFixture(t, false)
	main := ctx.Repo.MainRoot
	seen := filepath.Join(t.TempDir(), "signing")
	yaml, err := os.ReadFile(filepath.Join(main, ".wt-sync.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	testkit.WriteFile(t, main, ".wt-sync.yaml", string(yaml)+"defer:\n  - run: git config --get commit.gpgsign > "+seen+"\n    paths: [v.txt]\n")
	testkit.GitIn(t, main, "commit", "-q", "-am", "declare a step that reads the signing setting")
	testkit.GitIn(t, main, "fetch", "-q", "origin")
	before := os.Environ()
	var out bytes.Buffer
	if err := Run(ctx, keepOpts(syncrun.PushNever), &out); err != nil {
		t.Fatalf("err %v\n%s", err, out.String())
	}
	got, err := os.ReadFile(seen)
	if err != nil {
		t.Fatalf("the deferred step did not run: %v\n%s", err, out.String())
	}
	fmt.Printf("\nSIGNING=%s\n", strings.TrimSpace(string(got)))
	if !slices.Equal(os.Environ(), before) {
		t.Fatal("the pass changed the process environment")
	}
}

// Off macOS, start and stop say so and exit 2; run and status still work.
func TestSyncKeepStartAndStopAreRefusedWithoutLaunchd(t *testing.T) {
	t.Parallel()
	ctx, _ := provisiontest.RunFixture(t, false)
	onMachine(t, ctx, "linux")
	var out bytes.Buffer
	if err := Start(ctx, KeepStartOptions{}, &out); !errors.Is(err, ErrNoLaunchd) {
		t.Fatalf("start: %v", err)
	}
	if err := Stop(ctx, &out); !errors.Is(err, ErrNoLaunchd) {
		t.Fatalf("stop: %v", err)
	}
	if err := Status(ctx, time.Now(), &out); err != nil || !strings.HasPrefix(out.String(), "keeper   no launchd on this platform; run wt sync keep once from cron\n") {
		t.Fatalf("status: %v\n%s", err, out.String())
	}
}

// Looking is not keeping: the table line and the status ask whether a pass
// is running without leaving a lock file in a repository never kept.
func TestLookingAtTheKeeperLeavesNoLockFile(t *testing.T) {
	t.Parallel()
	ctx, _ := provisiontest.RunFixture(t, false)
	onMachine(t, ctx, "darwin")
	gitDir, _, _, err := keepstate.KeepPaths(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := synccmd.Sync(ctx, synccmd.SyncOptions{NoFetch: true}, &out); err != nil {
		t.Fatal(err)
	}
	if err := Status(ctx, keepDay, &out); err != nil {
		t.Fatal(err)
	}
	if err := synccmd.SyncDoctor(ctx, synccmd.DoctorOptions{}, &out); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(gitDir, keepstate.KeepLockName)); !os.IsNotExist(err) {
		t.Fatalf("a look left the lock file behind: %v", err)
	}
	if strings.Contains(out.String(), "pass     running") {
		t.Fatalf("nothing runs, yet:\n%s", out.String())
	}
}

// A pass that ends just as the next one starts leaves a push to retry: the
// next pass reads the state once the lock is its own, so it retries that push
// and keeps it on record.
func TestSyncKeepRunReadsItsStateUnderTheLock(t *testing.T) {
	t.Parallel()
	ctx, _ := provisiontest.RunFixture(t, false)
	testkit.BareOrigin(t, ctx)
	opts := keepOpts(syncrun.PushNever)
	var out bytes.Buffer
	if err := Run(ctx, opts, &out); err != nil {
		t.Fatalf("err %v\n%s", err, out.String())
	}
	_, statePath := keepFiles(t, ctx)
	left := readKeep(t, ctx)
	if len(left.Unpushed) != 1 {
		t.Fatalf("state %+v", left)
	}
	// The state as it was before that pass wrote what it left unpushed, and
	// the pass writing it as this one comes to the lock.
	before := left
	before.Unpushed = nil
	if err := writeKeepState(statePath, before); err != nil {
		t.Fatal(err)
	}
	opts.BeforeLock = func() {
		if err := writeKeepState(statePath, left); err != nil {
			t.Error(err)
		}
	}
	out.Reset()
	if err := Run(ctx, opts, &out); err != nil {
		t.Fatalf("err %v\n%s", err, out.String())
	}
	if !strings.Contains(out.String(), "1 push to retry") {
		t.Errorf("the push the earlier pass left was not retried:\n%s", out.String())
	}
	if st := readKeep(t, ctx); len(st.Unpushed) != 1 {
		t.Errorf("the push the earlier pass left is off the record: %+v", st)
	}
}

// A start that cannot keep its state leaves no job behind: one loaded with
// nothing on record would run with no first pass known to the table.
func TestSyncKeepStartLeavesNoJobWhenItsStateCannotBeKept(t *testing.T) {
	t.Parallel()
	ctx, _ := provisiontest.RunFixture(t, false)
	calls := onMachine(t, ctx, "darwin")
	gitDir, _, _, err := keepstate.KeepPaths(ctx)
	if err != nil {
		t.Fatal(err)
	}
	// The lock is there to take, and nothing new can be written beside it.
	if err := os.WriteFile(filepath.Join(gitDir, keepstate.KeepLockName), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(gitDir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(gitDir, 0o755) })
	opts := KeepStartOptions{Every: time.Hour, Getenv: func(string) string { return "" }, Now: func() time.Time { return keepDay }}
	var out bytes.Buffer
	if err := Start(ctx, opts, &out); err == nil {
		t.Fatalf("a start that could not write its state went through:\n%s", out.String())
	}
	if plists, _ := filepath.Glob(filepath.Join(ctx.Machine.Home, "Library", "LaunchAgents", "*.plist")); len(plists) != 0 {
		t.Errorf("the plist is left: %v", plists)
	}
	called, _ := os.ReadFile(calls)
	if lines := strings.Split(strings.TrimSpace(string(called)), "\n"); !strings.HasPrefix(lines[len(lines)-1], "bootout ") {
		t.Errorf("the job is left loaded; launchctl calls:\n%s", called)
	}
}

// A look at the keeper (the overview, the status, the doctor) takes the pass
// lock for an instant to ask whether a pass holds it. A pass that starts in
// that instant is not refused as overlapping one.
func TestSyncKeepRunIsNotRefusedByALookAtTheLock(t *testing.T) {
	t.Parallel()
	ctx, _ := provisiontest.RunFixture(t, false)
	gitDir, _, _, err := keepstate.KeepPaths(ctx)
	if err != nil {
		t.Fatal(err)
	}
	look, held, err := acquireKeepLock(gitDir)
	if err != nil || held {
		t.Fatalf("lock: %v, held %v", err, held)
	}
	opts := keepOpts(syncrun.PushNever)
	opts.BeforeLock = func() {
		time.AfterFunc(10*time.Millisecond, func() { _ = keepstate.ReleaseKeepLock(look) })
	}
	var out bytes.Buffer
	if err := Run(ctx, opts, &out); err != nil {
		t.Fatalf("err %v\n%s", err, out.String())
	}
}

// onOutput is a writer that calls then once, when what is written holds mark.
type onOutput struct {
	bytes.Buffer
	mark string
	then func()
}

func (o *onOutput) Write(p []byte) (int, error) {
	if o.then != nil && strings.Contains(string(p), o.mark) {
		then := o.then
		o.then = nil
		then()
	}
	return o.Buffer.Write(p)
}

// What a pass leaves unpushed is on record at the commit its run left the
// branch at. A commit made on the branch after that is nobody's the keeper
// checked: the next pass finds the branch moved and does not push it.
func TestSyncKeepRunRecordsTheTipItsRunLeft(t *testing.T) {
	t.Parallel()
	ctx, bump := provisiontest.RunFixture(t, false)
	testkit.BareOrigin(t, ctx)
	// The push command is printed once the run has finished the branch.
	out := &onOutput{mark: "push: git -C"}
	out.then = func() {
		testkit.GitOut(t, bump, "commit", "-q", "--allow-empty", "-m", "made after the run finished")
	}
	if err := Run(ctx, keepOpts(syncrun.PushNever), out); err != nil {
		t.Fatalf("err %v\n%s", err, out.String())
	}
	left := testkit.GitOut(t, bump, "rev-parse", "HEAD~1")
	if st := readKeep(t, ctx); len(st.Unpushed) != 1 || st.Unpushed[0].Tip != left {
		t.Fatalf("unpushed %+v, want bump at %s, the commit the run left", st.Unpushed, left)
	}
}

// A branch that moved while its push failed gets no command to push it by hand: that
// would send what is there now.
func TestSyncKeepRunOffersNoPushOfABranchThatMoved(t *testing.T) {
	t.Parallel()
	for name, commit := range map[string]string{"moved": "git commit -q --allow-empty -m mine", "as it was": ":"} {
		t.Run(strings.ReplaceAll(name, " ", "_"), func(t *testing.T) {
			t.Parallel()
			ctx, bump := provisiontest.RunFixture(t, false)
			testkit.BareOrigin(t, ctx)
			hooks := t.TempDir()
			gittest.WriteExecutable(t, filepath.Join(hooks, "pre-push"), "#!/bin/sh\n"+commit+"\nexit 1\n")
			testkit.GitIn(t, bump, "config", "core.hooksPath", hooks)
			var out bytes.Buffer
			err := Run(ctx, keepOpts(syncrun.PushAlways), &out)
			if offered := strings.Contains(out.String(), "push: "); err == nil || offered == (name == "moved") {
				t.Errorf("%v, a push command: %v\n%s", err, offered, out.String())
			}
			if at := testkit.GitOut(t, bump, "log", "-1", "--format=%s"); (at == "mine") != (name == "moved") {
				t.Errorf("the branch ends with %q", at)
			}
		})
	}
}

// failGitWhen puts a git on the PATH that fails the one command whose
// arguments contain match once the returned file exists, and runs the real
// git for everything else.
func failGitWhen(t *testing.T, match string) (armed string) {
	t.Helper()
	gitPath, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	stub := t.TempDir()
	armed = filepath.Join(stub, "armed")
	body := "#!/bin/sh\nif [ -e '" + armed + "' ]; then case \"$*\" in\n*'" + match + "'*) echo 'fatal: boom' >&2; exit 128 ;;\nesac; fi\nexec " + gitPath + " \"$@\"\n"
	path := filepath.Join(stub, "git")
	gittest.WriteExecutable(t, path, body)
	// The first exec of a new file can be slow (macOS vets it).
	if err := exec.Command(path, "--version").Run(); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", stub+string(os.PathListSeparator)+os.Getenv("PATH"))
	return armed
}

// A branch git cannot read before its push is not pushed, and with --push the run
// has said so: the pass's problem names it once. The push stays on record, at the
// commit the run left the branch at.
func TestSyncKeepRunNamesABranchWithAnUnreadTipOnce(t *testing.T) {
	// Not parallel: puts a fake git on the process-wide PATH.
	ctx, bump := provisiontest.RunFixture(t, false)
	testkit.BareOrigin(t, ctx)
	armed := failGitWhen(t, "%(objecttype) refs/heads/feat_wt/bump")
	out := &onOutput{mark: "✓ rebased"}
	out.then = func() {
		if err := os.WriteFile(armed, nil, 0o644); err != nil {
			t.Error(err)
		}
	}
	err := Run(ctx, keepOpts(syncrun.PushAlways), out)
	if err == nil || strings.Count(err.Error(), "bump (") != 1 || !strings.Contains(err.Error(), "bump (not pushed: tip unread)") {
		t.Fatalf("err %v, want bump named once, as not pushed\n%s", err, out.String())
	}
	tip := testkit.GitOut(t, bump, "rev-parse", "HEAD")
	if st := readKeep(t, ctx); len(st.Unpushed) != 1 || st.Unpushed[0].Tip != tip {
		t.Errorf("unpushed %+v, want bump at %s", st.Unpushed, tip)
	}
}

// A pass leaves a worktree that owes steps in a record of a wt from before v0.21.0
// as it is, and says why.
func TestSyncKeepRunLeavesAWorktreeWithAnOlderRecord(t *testing.T) {
	t.Parallel()
	ctx, bump := provisiontest.RunFixture(t, false)
	path := testkit.OwedRecordPath(ctx.Repo.MainRoot, "feat_wt/bump")
	const record = `{"branch":"feat_wt/bump","epoch":1,"steps":[{"step":"./gen.sh"}]}`
	gittest.WriteFile(t, path, record)
	tip := testkit.GitOut(t, bump, "rev-parse", "HEAD")
	var out bytes.Buffer
	err := Run(ctx, keepOpts(syncrun.PushAlways), &out)
	if said := out.String(); !strings.Contains(said, "feat_wt%2Fbump.json is from a wt before v0.21.0") || !strings.Contains(said, "wt sync steps feat_wt/bump") {
		t.Errorf("err %v, want the record named:\n%s", err, said)
	}
	if got := testkit.GitOut(t, bump, "rev-parse", "HEAD"); got != tip {
		t.Errorf("the pass moved the branch from %s to %s", tip, got)
	}
	if b, err := os.ReadFile(path); err != nil || string(b) != record {
		t.Errorf("the pass changed the record: %s %v", b, err)
	}
}
