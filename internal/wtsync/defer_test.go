package wtsync

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/anlindstrom/wt/internal/git"
	"github.com/anlindstrom/wt/internal/gittest"
)

func deferRepo(t *testing.T) (wt, oldTip, newTip string) {
	t.Helper()
	dir := linearRepo(t, []map[string]string{{"gen/in.txt": "trunk\n"}}, []map[string]string{{"b.txt": "b2\n"}})
	w := featureWorktree(t, dir)
	oldTip = gitIn(t, w.Path, "rev-parse", "HEAD")
	gitIn(t, w.Path, "rebase", "-q", "--no-gpg-sign", "main")
	newTip = gitIn(t, w.Path, "rev-parse", "HEAD")
	return w.Path, oldTip, newTip
}

// runDeferred runs steps after a rebase from oldTip to newTip and writes nothing
// down.
func runDeferred(wtPath string, steps []Deferred, oldTip, newTip string, timeout time.Duration) ([]DeferredResult, error) {
	after, err := StepsAfter(wtPath, steps, oldTip, newTip, nil, false)
	if err != nil {
		return nil, err
	}
	end, err := (&stepsRun{path: wtPath, branch: "feature", tip: newTip, timeout: timeout}).runAll(after)
	return end.Ran, err
}

func TestChangedPathsIsTheDiffBetweenTheTips(t *testing.T) {
	t.Parallel()
	wt, old, cur := deferRepo(t)
	got, err := ChangedPaths(wt, old, cur)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0] != "gen/in.txt" {
		t.Fatalf("changed %v", got)
	}
}

func TestRunDeferredRunsAMatchingStepAndCommitsTrackedOutput(t *testing.T) {
	t.Parallel()
	wt, old, _ := deferRepo(t)
	steps := []Deferred{{Run: "cp gen/in.txt gen/out.txt && echo regenerated", Paths: []string{"gen/**"}, Commit: "chore: regenerate"}}
	// gen/out.txt must be tracked for `add -u` to pick it up.
	if err := os.WriteFile(filepath.Join(wt, "gen", "out.txt"), []byte("stale\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitIn(t, wt, "add", "-A")
	gitIn(t, wt, "commit", "-q", "-m", "track out")
	cur := gitIn(t, wt, "rev-parse", "HEAD")
	rs, err := runDeferred(wt, steps, old, cur, DeferTimeout)
	if err != nil {
		t.Fatal(err)
	}
	r := rs[0]
	if !r.Ran || r.Err != nil || r.Commit == "" || len(r.Files) != 1 || !strings.Contains(r.Output, "regenerated") {
		t.Fatalf("result %+v", r)
	}
	if gitIn(t, wt, "log", "-1", "--format=%s") != "chore: regenerate" {
		t.Fatal("no regeneration commit")
	}
	if out := gitIn(t, wt, "status", "--porcelain"); out != "" {
		t.Fatalf("dirty after: %q", out)
	}
}

func TestRunDeferredSkipsAStepWhoseListedPathsDidNotChange(t *testing.T) {
	t.Parallel()
	wt, old, cur := deferRepo(t)
	rs, err := runDeferred(wt, []Deferred{{Run: "exit 1", Paths: []string{"other/**"}}}, old, cur, DeferTimeout)
	if err != nil || rs[0].Ran || rs[0].Why == "" {
		t.Fatalf("rs %+v err %v", rs, err)
	}
}

func TestRunDeferredAStepWithoutPathsAlwaysRunsAndNeedsNoCommit(t *testing.T) {
	t.Parallel()
	wt, old, cur := deferRepo(t)
	rs, err := runDeferred(wt, []Deferred{{Run: "echo hi > /dev/null"}}, old, cur, DeferTimeout)
	if err != nil || !rs[0].Ran || rs[0].Err != nil || rs[0].Commit != "" {
		t.Fatalf("rs %+v err %v", rs, err)
	}
}

func TestRunDeferredAFailingStepIsOwedStopsLaterStepsAndTheRebaseStays(t *testing.T) {
	t.Parallel()
	wt, old, cur := deferRepo(t)
	rs, err := runDeferred(wt, []Deferred{{Run: "echo boom >&2; exit 3"}, {Run: "true"}}, old, cur, DeferTimeout)
	if err != nil {
		t.Fatal(err)
	}
	if rs[0].Err == nil || !strings.Contains(rs[0].Err.Error(), "exit 3") || !strings.Contains(rs[0].Output, "boom") {
		t.Fatalf("rs[0] %+v", rs[0])
	}
	if rs[1].Ran || !strings.Contains(rs[1].Why, "earlier step failed") {
		t.Fatalf("second step ran after a failure: %+v", rs[1])
	}
	if gitIn(t, wt, "rev-parse", "HEAD") != cur {
		t.Fatal("HEAD moved")
	}
}

func TestRunDeferredTimesOut(t *testing.T) {
	t.Parallel()
	wt, old, cur := deferRepo(t)
	rs, err := runDeferred(wt, []Deferred{{Run: "sleep 5"}}, old, cur, 300*time.Millisecond)
	if err != nil || rs[0].Err == nil || !strings.Contains(rs[0].Err.Error(), "timed out") {
		t.Fatalf("rs %+v err %v", rs, err)
	}
}

// TestRunDeferredTimesOutEvenWhenAnOrphanedChildMakesTheStepLookClean covers
// a step whose own process exits 0 quickly but leaves a child detached into
// its own process group (so our group kill can't reach it) still holding
// stdout/stderr open past the wait delay: exec reports that as
// exec.ErrWaitDelay, which looks like success, but ctx already timed out by
// the time Wait returns. The deadline must win over that appearance of
// success (script.go's proven order), or the step is silently reported as a
// clean success even though it ran past its deadline.
//
// setsid isn't on macOS, so a perl one-liner stands in for it: it calls
// setpgrp(0,0) to leave the shell's process group before exec'ing sleep.
func TestRunDeferredTimesOutEvenWhenAnOrphanedChildMakesTheStepLookClean(t *testing.T) {
	// Not parallel: bounds wall time to the timeout plus git.WaitDelay.
	if testing.Short() {
		t.Skip("waits out a real deadline")
	}
	if _, err := exec.LookPath("perl"); err != nil {
		t.Skip("perl not on PATH") //skip-ok: the step is a perl one-liner (setsid is not on macOS) and perl is not on PATH
	}
	wt, old, cur := deferRepo(t)
	timeout := 300 * time.Millisecond
	start := time.Now()
	rs, err := runDeferred(wt, []Deferred{{Run: `perl -e 'setpgrp(0,0); exec "sleep", "5"' & true`}}, old, cur, timeout)
	elapsed := time.Since(start)
	if err != nil {
		t.Fatal(err)
	}
	if rs[0].Err == nil || !strings.Contains(rs[0].Err.Error(), "timed out") {
		t.Fatalf("rs[0] %+v", rs[0])
	}
	if bound := timeout + git.WaitDelay + time.Second; elapsed > bound {
		t.Fatalf("elapsed %s exceeds bound %s", elapsed, bound)
	}
}

func TestRunDeferredAStepThatDirtiesTrackedFilesWithoutACommitIsReported(t *testing.T) {
	t.Parallel()
	wt, old, cur := deferRepo(t)
	rs, err := runDeferred(wt, []Deferred{{Run: "echo x >> b.txt"}}, old, cur, DeferTimeout)
	if err != nil || rs[0].Err == nil || !strings.Contains(rs[0].Err.Error(), "no commit") {
		t.Fatalf("rs %+v err %v", rs, err)
	}
}

func TestRunDeferredACommitAHookRefusesIsOwedAndLeavesTheOutputBehind(t *testing.T) {
	t.Parallel()
	wt, old, _ := deferRepo(t)
	// gen/out.txt must be tracked for `add -u` to pick it up.
	if err := os.WriteFile(filepath.Join(wt, "gen", "out.txt"), []byte("stale\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitIn(t, wt, "add", "-A")
	gitIn(t, wt, "commit", "-q", "-m", "track out")
	cur := gitIn(t, wt, "rev-parse", "HEAD")
	// A pre-commit hook that refuses everything, pinned so no ambient
	// core.hooksPath decides this test either way.
	hooks := t.TempDir()
	gittest.WriteExecutable(t, filepath.Join(hooks, "pre-commit"), "#!/bin/sh\nexit 1\n")
	gitIn(t, wt, "config", "core.hooksPath", hooks)

	steps := []Deferred{
		{Run: "cp gen/in.txt gen/out.txt", Paths: []string{"gen/**"}, Commit: "chore: regenerate"},
		{Run: "echo later", Commit: "chore: later"},
	}
	rs, err := runDeferred(wt, steps, old, cur, DeferTimeout)
	if err != nil {
		t.Fatalf("a refused commit must not be a returned error: %v", err)
	}
	if len(rs) != 2 {
		t.Fatalf("results %+v", rs)
	}
	if !rs[0].Ran || rs[0].Err == nil || !strings.Contains(rs[0].Err.Error(), "commit failed") {
		t.Fatalf("first step %+v", rs[0])
	}
	if rs[1].Ran {
		t.Fatalf("a later step ran after a failure: %+v", rs[1])
	}
	if got := gitIn(t, wt, "rev-parse", "HEAD"); got != cur {
		t.Fatal("HEAD moved despite the refused commit")
	}
	if _, err := gittest.Try(t, wt, "diff", "--cached", "--quiet"); err != nil {
		t.Fatalf("index not left clean: %v", err)
	}
	if got, _ := os.ReadFile(filepath.Join(wt, "gen", "out.txt")); string(got) != "trunk\n" {
		t.Fatalf("the step's output is not in the worktree: %q", got)
	}
}
