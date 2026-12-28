package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/anlindstrom/wt/internal/commands/testkit"
	"github.com/anlindstrom/wt/internal/gittest"
)

// twoBranches is a repository with two branches of two commits each, each in
// a worktree, and trunk moved on since they forked: a plain run moves both, and
// its check fails where the gate directory holds "fail". It is built once and
// copied for each test.
func twoBranches(t *testing.T) (dir string, paths map[string]string) {
	t.Helper()
	paths, dirs, move := gittest.Template(t, "twoBranches", 2, func(dirs []string) map[string]string {
		return buildTwoBranches(t, dirs[0], dirs[1])
	})
	moved := map[string]string{}
	for b, path := range paths {
		moved[b] = move(path)
	}
	return filepath.Join(dirs[0], "demo"), moved
}

// buildTwoBranches builds twoBranches at parent/demo with its worktrees under
// wtDir and returns each branch's worktree.
func buildTwoBranches(t *testing.T, parent, wtDir string) map[string]string {
	t.Helper()
	dir := testkit.CommittedRepoIn(t, parent, testkit.MinimalConf)
	gittest.Git(t, dir, "config", "core.hooksPath", filepath.Join(dir, ".git", "hooks"))
	commit := func(name string) {
		gittest.WriteFile(t, filepath.Join(dir, name), name+"\n")
		gittest.Git(t, dir, "add", "-A")
		gittest.Git(t, dir, "commit", "-q", "--no-verify", "-m", "feat: "+name)
	}
	gittest.WriteFile(t, filepath.Join(dir, ".wt-sync.yaml"), failCheck)
	gittest.Git(t, dir, "add", "-A")
	gittest.Git(t, dir, "commit", "-q", "--no-verify", "-m", "chore: declare")
	paths := map[string]string{}
	for _, b := range []string{"feat/a", "feat/b"} {
		gittest.Git(t, dir, "checkout", "-q", "-b", b)
		commit(strings.TrimPrefix(b, "feat/") + "1.txt")
		commit(strings.TrimPrefix(b, "feat/") + "2.txt")
		gittest.Git(t, dir, "checkout", "-q", "main")
	}
	commit("trunk.txt")
	gittest.Git(t, dir, "remote", "add", "origin", dir)
	gittest.Git(t, dir, "fetch", "-q", "origin")
	for _, b := range []string{"feat/a", "feat/b"} {
		paths[b] = filepath.Join(wtDir, strings.ReplaceAll(b, "/", "_"))
		gittest.Git(t, dir, "worktree", "add", "-q", paths[b], b)
	}
	return paths
}

const failCheck = "each_commit:\n  - run: test ! -e \"$WTGATE/fail\"\n"

// split is a run to its end with stdout and stderr apart.
func split(t *testing.T, dir, gate string, args ...string) (stdout, stderr string, code int) {
	t.Helper()
	cmd := exec.Command(builtWt(t), args...)
	cmd.Dir = dir
	cmd.Env = childEnv(gate)
	var o, e bytes.Buffer
	cmd.Stdout, cmd.Stderr = &o, &e
	err := cmd.Run()
	if err != nil {
		var exit *exec.ExitError
		if !errors.As(err, &exit) {
			t.Fatal(err)
		}
	}
	return o.String(), e.String(), cmd.ProcessState.ExitCode()
}

// A run that hands over at a failing check: wait shows the handover and
// exits 1 pointing at resume, and the resume is followed the same way to 0
// through a log and a pointer of its own. The final error line is in the
// log, and on stderr once.
func TestSyncWaitAfterAHandoverAndItsResume(t *testing.T) {
	t.Parallel()
	dir, paths := twoBranches(t)
	gate := t.TempDir()
	open(t, gate, "fail")
	stdout, stderr, code := split(t, dir, gate, "sync", "rebase", "feat/a", "--yes", "--no-push", "--no-fetch")
	if code != 1 {
		t.Fatalf("run exited %d:\n%s%s", code, stdout, stderr)
	}
	logs := logsOf(t, dir)
	if len(logs) != 1 {
		t.Fatalf("logs %v", logs)
	}
	log := read(t, logs[0])
	if want := stdout + stderr; len(log) != len(want) {
		t.Errorf("log is not what the run printed\nlog:\n%s\nrun:\n%s", log, want)
	}
	line := "wt: " // the error line Execute prints
	if n := strings.Count(stderr, line); n != 1 {
		t.Fatalf("stderr has %d error lines:\n%s", n, stderr)
	}
	errLine := stderr[strings.Index(stderr, line):]
	if !strings.HasSuffix(log, errLine) {
		t.Errorf("the log does not end with the error line %q:\n%s", errLine, log)
	}

	out, code := wtOut(t, dir, gate, "sync", "wait", "feat/a", "--last")
	if code != 1 || !strings.Contains(out, "wt sync resume feat/a") || !strings.Contains(out, "wt-sync-plan.md") {
		t.Fatalf("wait exited %d:\n%s", code, out)
	}

	if err := os.Remove(filepath.Join(gate, "fail")); err != nil {
		t.Fatal(err)
	}
	if out, code := wtOut(t, dir, gate, "sync", "resume", "feat/a", "--yes", "--no-push"); code != 0 {
		t.Fatalf("resume exited %d:\n%s", code, out)
	}
	if len(logsOf(t, dir)) != 2 {
		t.Fatalf("the resume wrote no log of its own: %v", logsOf(t, dir))
	}
	out, code = wtOut(t, dir, gate, "sync", "wait", "feat/a", "--last")
	if code != 0 {
		t.Fatalf("wait after the resume exited %d:\n%s", code, out)
	}
	if strings.Contains(out, "wt sync resume") {
		t.Errorf("the resume's wait still points at resume:\n%s", out)
	}
	_ = paths
}

// A resume with no handover to go on from is refused before its lock, and a
// wait finds that refusal.
func TestSyncWaitFollowsAResumeRefusedBeforeItsLock(t *testing.T) {
	t.Parallel()
	dir, _ := twoBranches(t)
	gate := t.TempDir()
	const refusal = "nothing to resume"
	if out, code := wtOut(t, dir, gate, "sync", "resume", "feat/a"); code != 1 || !strings.Contains(out, refusal) {
		t.Fatalf("resume exited %d:\n%s", code, out)
	}
	if out, code := wtOut(t, dir, gate, "sync", "wait", "feat/a", "--last"); code != 1 || !strings.Contains(out, refusal) {
		t.Errorf("wait exited %d without the refusal:\n%s", code, out)
	}
}

// A run of two worktrees is one log; each worktree's pointer names it, and a
// wait on either ends with the command's code.
func TestSyncWaitOnEachWorktreeOfOneRun(t *testing.T) {
	t.Parallel()
	dir, paths := twoBranches(t)
	gate := t.TempDir()
	if out, code := wtOut(t, dir, gate, "sync", "rebase", "feat/a", "feat/b", "--yes", "--no-push", "--no-fetch"); code != 0 {
		t.Fatalf("run exited %d:\n%s", code, out)
	}
	logs := logsOf(t, dir)
	if len(logs) != 1 {
		t.Fatalf("logs %v", logs)
	}
	for b, path := range paths {
		raw, err := os.ReadFile(filepath.Join(gitDirOfWork(t, path), "wt-sync-run.json"))
		if err != nil {
			t.Fatal(err)
		}
		var p struct{ Log string }
		if err := json.Unmarshal(raw, &p); err != nil || p.Log != logs[0] {
			t.Errorf("%s: pointer %s, want %s (%v)", b, raw, logs[0], err)
		}
		if out, code := wtOut(t, dir, gate, "sync", "wait", b, "--last"); code != 0 {
			t.Errorf("wait %s exited %d:\n%s", b, code, out)
		}
	}
}

// wt up keeps a log as a rebase does, and a wait follows it.
func TestSyncWaitFollowsWtUp(t *testing.T) {
	t.Parallel()
	dir, _ := twoBranches(t)
	gate := t.TempDir()
	if out, code := wtOut(t, dir, gate, "up", "feat/a", "--yes", "--no-push", "--no-fetch"); code != 0 {
		t.Fatalf("wt up exited %d:\n%s", code, out)
	}
	if out, code := wtOut(t, dir, gate, "sync", "wait", "feat/a", "--last"); code != 0 || !strings.Contains(out, "wt up  onto ") {
		t.Errorf("wait exited %d without what wt up printed:\n%s", code, out)
	}
}

// A run that fails at its fetch never takes a lock: a wait begun before it
// still prints why, and exits with its code.
func TestSyncWaitFollowsARunRefusedAtItsFetch(t *testing.T) {
	t.Parallel()
	dir, _ := twoBranches(t)
	gate := t.TempDir()
	gittest.Git(t, dir, "remote", "set-url", "origin", filepath.Join(gate, "gone"))
	wait := startWt(t, dir, gate, "sync", "wait", "feat/a", "--timeout", "2m")
	wait.sees(t, "no run has been seen in feat/a")
	if out, code := wtOut(t, dir, gate, "sync", "rebase", "feat/a", "--yes", "--no-push"); code != 1 {
		t.Fatalf("the run exited %d:\n%s", code, out)
	}
	if code := wait.exit(t); code != 1 || !strings.Contains(wait.out.String(), "wt: fetch: ") {
		t.Errorf("wait exited %d without the run's refusal:\n%s", code, wait.out.String())
	}
}

// A run with nothing named is found in each worktree it picked, though it
// ended at its question.
func TestSyncWaitFindsARunThatEndedAtItsQuestion(t *testing.T) {
	t.Parallel()
	dir, paths := twoBranches(t)
	gate := t.TempDir()
	const unasked = "There is no terminal to ask"
	if out, _ := wtOut(t, dir, gate, "sync", "rebase", "--no-push", "--no-fetch"); !strings.Contains(out, unasked) {
		t.Fatalf("the run did not ask:\n%s", out)
	}
	for b := range paths {
		if out, _ := wtOut(t, dir, gate, "sync", "wait", b, "--last"); !strings.Contains(out, unasked) {
			t.Errorf("wait %s --last does not print the run:\n%s", b, out)
		}
	}
}

// A log that cannot be written leaves the run as it is: it finishes, moves
// what it moves and prints what it prints, plus one warning; a wait then
// finds no run.
func TestARunWhoseLogCannotBeWrittenFinishesAsBefore(t *testing.T) {
	t.Parallel()
	dir, paths := twoBranches(t)
	gate := t.TempDir()
	gittest.WriteFile(t, filepath.Join(dir, ".git", "wt-sync-logs"), "in the way\n")
	stdout, stderr, code := split(t, dir, gate, "sync", "rebase", "feat/a", "--yes", "--no-push", "--no-fetch")
	if code != 0 {
		t.Fatalf("run exited %d:\n%s%s", code, stdout, stderr)
	}
	if n := strings.Count(stdout+stderr, "could not write the run log"); n != 1 {
		t.Errorf("%d warnings:\n%s%s", n, stdout, stderr)
	}
	trunk := gittest.Git(t, dir, "rev-parse", "main")
	if base := gittest.Git(t, dir, "merge-base", "feat/a", "main"); base != trunk {
		t.Errorf("feat/a was not rebased: merge base %s, trunk %s", base, trunk)
	}
	if _, err := os.Stat(filepath.Join(gitDirOfWork(t, paths["feat/a"]), "wt-sync-run.json")); err == nil {
		t.Error("a pointer was written")
	}
	if out, code := wtOut(t, dir, gate, "sync", "wait", "feat/a", "--timeout", "1s"); code != 1 || !strings.Contains(out, "no run has been seen") {
		t.Errorf("wait exited %d:\n%s", code, out)
	}
}

// With --json the result object stays on stdout, alone, and the log holds
// exactly what went to stderr.
func TestTheRunLogOfAJSONRunHoldsStderrOnly(t *testing.T) {
	t.Parallel()
	dir, _ := twoBranches(t)
	gate := t.TempDir()
	stdout, stderr, code := split(t, dir, gate, "sync", "rebase", "feat/a", "--json", "--yes", "--no-push", "--no-fetch")
	if code != 0 {
		t.Fatalf("run exited %d:\n%s%s", code, stdout, stderr)
	}
	var result map[string]any
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatalf("stdout is not one JSON object: %v\n%s", err, stdout)
	}
	logs := logsOf(t, dir)
	if len(logs) != 1 {
		t.Fatalf("logs %v", logs)
	}
	if got := read(t, logs[0]); got != stderr {
		t.Errorf("log is not stderr\nlog:\n%s\nstderr:\n%s", got, stderr)
	}
}

// A run killed outright, as a crash would leave it, writes no end file: a
// wait says it ended without saying how.
func TestSyncWaitOnARunThatWasKilled(t *testing.T) {
	t.Parallel()
	dir, tmp, gate := pacedFold(t)
	run := startWt(t, dir, gate, append(append([]string{}, runArgs...), tmp)...)
	run.sees(t, "▸ check")
	// The check script it leaves behind ends once its gates are open.
	t.Cleanup(func() { open(t, gate, "check"); open(t, gate, "step") })
	if err := run.cmd.Process.Signal(syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	run.exit(t)
	logs := logsOf(t, dir)
	if len(logs) != 1 {
		t.Fatalf("logs %v", logs)
	}
	if _, err := os.Stat(logs[0] + ".end"); err == nil {
		t.Fatal("an end file")
	}
	out, code := wtOut(t, dir, gate, "sync", "wait", tmp)
	if code != 1 || !strings.Contains(out, "ended without saying how") {
		t.Errorf("wait exited %d:\n%s", code, out)
	}
}

// A rebase across repositories is not logged: no log, no pointer, and a wait
// on a worktree it moved finds no run.
func TestARebaseAcrossRepositoriesWritesNoLog(t *testing.T) {
	t.Parallel()
	dir, paths := twoBranches(t)
	gate := t.TempDir()
	cmd := exec.Command(builtWt(t), "sync", "rebase", "--all", "--yes", "--no-push", "--no-fetch")
	cmd.Dir = dir
	cmd.Env = childEnv(gate, "WT_ROOTS="+filepath.Dir(dir))
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	} else if !strings.Contains(string(out), "feat/a") {
		t.Fatalf("the run did not reach the repository:\n%s", out)
	}
	if logs := logsOf(t, dir); len(logs) != 0 {
		t.Errorf("logs %v", logs)
	}
	if _, err := os.Stat(filepath.Join(gitDirOfWork(t, paths["feat/a"]), "wt-sync-run.json")); err == nil {
		t.Error("a pointer was written")
	}
}
