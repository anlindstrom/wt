package syncwait

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/anlindstrom/wt/internal/atomicfile"
	"github.com/anlindstrom/wt/internal/commands/kit"
	"github.com/anlindstrom/wt/internal/runlog"
	"github.com/anlindstrom/wt/internal/wtsync"
)

// run is a worktree's git dir holding a pointer to a log.
func run(t *testing.T, pid int, start time.Time, log string) (gitDir string) {
	t.Helper()
	gitDir = t.TempDir()
	point(t, gitDir, pid, start, log)
	return gitDir
}

// point makes log the run gitDir points at.
func point(t *testing.T, gitDir string, pid int, start time.Time, log string) {
	t.Helper()
	nameRun(t, filepath.Join(gitDir, runlog.PointerName), pid, start, log)
}

// pend makes log the run about to work in gitDir's worktree.
func pend(t *testing.T, gitDir string, pid int, start time.Time, log string) {
	t.Helper()
	nameRun(t, filepath.Join(gitDir, runlog.PendingName), pid, start, log)
}

// nameRun writes a pointer at path, in one rename as a run does.
func nameRun(t *testing.T, path string, pid int, start time.Time, log string) {
	t.Helper()
	b, err := json.Marshal(runlog.Pointer{Log: log, PID: pid, Start: start.Unix()})
	if err != nil {
		t.Fatal(err)
	}
	if err := atomicfile.WriteUnsynced(path, b); err != nil {
		t.Fatal(err)
	}
}

// endsAt ends the run of log with code, at a time.
func endsAt(t *testing.T, log string, code int, at time.Time) {
	t.Helper()
	if err := os.WriteFile(runlog.EndPath(log), []byte(strconv.Itoa(code)+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(runlog.EndPath(log), at, at); err != nil {
		t.Fatal(err)
	}
}

// lock makes pid hold gitDir's worktree since start; by is the line of the
// lock file that says what took it, "" for a run.
func lock(t *testing.T, gitDir string, pid int, start time.Time, by string) {
	t.Helper()
	body := fmt.Sprintf("pid=%d\nstart=%d\nowner=t\n%s", pid, start.Unix(), by)
	if err := atomicfile.WriteUnsynced(filepath.Join(gitDir, wtsync.LockName), []byte(body)); err != nil {
		t.Fatal(err)
	}
}

func logFile(t *testing.T, content string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "run.log")
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

type slowWriter struct{ delay time.Duration }

func (s slowWriter) Write(p []byte) (int, error) { time.Sleep(s.delay); return len(p), nil }

// follows is waits in the worktree w whose own git dir is gitDir.
func follows(t *testing.T, d time.Duration, gitDir string, opts Options, w io.Writer) error {
	t.Helper()
	opts.Resolve = func(string) (string, string, error) { return gitDir, "w", nil }
	return waits(t, d, "w", opts, w)
}

func is124(err error) bool {
	var e kit.ExitError
	return errors.As(err, &e) && e.Code == TimeoutStatus
}

// A log that has a great deal to print, to a slow reader, still ends at the
// timeout.
func TestTheTimeoutBoundsDrainingALongLog(t *testing.T) {
	log := logFile(t, strings.Repeat("x", 8*1024*1024))
	gitDir := run(t, os.Getpid(), time.Now().Add(-time.Minute), log)
	opts := Options{Timeout: 300 * time.Millisecond, TimeoutLabel: "300ms", Poll: 10 * time.Millisecond,
		Running: func(int, time.Time) bool { return true }}
	if err := follows(t, 3*time.Second, gitDir, opts, slowWriter{20 * time.Millisecond}); !is124(err) {
		t.Errorf("got %v, want exit 124", err)
	}
}

// A probe that takes longer than the timeout does not hold the wait past it.
func TestTheTimeoutBoundsASlowProbe(t *testing.T) {
	log := logFile(t, "x\n")
	gitDir := run(t, os.Getpid(), time.Now().Add(-time.Minute), log)
	release := make(chan struct{})
	defer close(release)
	opts := Options{Timeout: 300 * time.Millisecond, TimeoutLabel: "300ms", Poll: 10 * time.Millisecond,
		Running: func(int, time.Time) bool { <-release; return true }}
	if err := follows(t, 3*time.Second, gitDir, opts, io.Discard); !is124(err) {
		t.Errorf("got %v, want exit 124", err)
	}
}

// A poll's sleep does not carry the wait past the timeout.
func TestTheTimeoutCapsThePollSleep(t *testing.T) {
	log := logFile(t, "x\n")
	gitDir := run(t, os.Getpid(), time.Now().Add(-time.Minute), log)
	opts := Options{Timeout: 200 * time.Millisecond, TimeoutLabel: "200ms", Poll: time.Hour,
		Running: func(int, time.Time) bool { return true }}
	if err := follows(t, 3*time.Second, gitDir, opts, io.Discard); !is124(err) {
		t.Errorf("got %v, want exit 124", err)
	}
}

// A lock with the pointer's pid, taken after the pointer's run began, held by
// a process that is not the pointer's: the pid was reused, so it is a newer
// run, never the old run's end. A removal's or a migrate's is named as that.
func TestAReusedPidIsANewerHolder(t *testing.T) {
	for record, want := range map[string]string{
		"":             "a newer run",
		"by=remove\n":  "wt remove or wt sweep",
		"by=migrate\n": "wt migrate",
	} {
		log := logFile(t, "x\n")
		if err := os.WriteFile(runlog.EndPath(log), []byte("0\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		pid := 4242
		pointerStart := time.Now().Add(-time.Hour).Truncate(time.Second)
		gitDir := run(t, pid, pointerStart, log)
		lockStart := time.Now().Truncate(time.Second)
		lock(t, gitDir, pid, lockStart, record)
		opts := Options{Poll: 10 * time.Millisecond, Running: func(p int, notAfter time.Time) bool {
			// The process now named pid started after the pointer's run did.
			return p == pid && !notAfter.Before(lockStart)
		}}
		err := follows(t, 3*time.Second, gitDir, opts, io.Discard)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("a lock with %q: got %v, want %s", record, err, want)
		}
	}
}

// The pointer's own run, still running, holds its own lock: not a newer run.
func TestTheWritersOwnLockIsNotANewerRun(t *testing.T) {
	log := logFile(t, "x\n")
	if err := os.WriteFile(runlog.EndPath(log), []byte("0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	pid := 4242
	start := time.Now().Add(-time.Hour).Truncate(time.Second)
	gitDir := run(t, pid, start, log)
	lock(t, gitDir, pid, start.Add(5*time.Second), "")
	opts := Options{Last: true, Poll: 10 * time.Millisecond, Running: func(p int, _ time.Time) bool { return p == pid }}
	if err := follows(t, 3*time.Second, gitDir, opts, io.Discard); err != nil {
		t.Errorf("got %v, want the run's 0", err)
	}
}

// waits runs Wait and returns what it returned within d, or fails.
func waits(t *testing.T, d time.Duration, work string, opts Options, w io.Writer) error {
	t.Helper()
	res := make(chan error, 1)
	go func() { res <- Wait(nil, work, opts, w) }()
	select {
	case err := <-res:
		return err
	case <-time.After(d):
		t.Fatalf("Wait did not end within %s", d)
		return nil
	}
}

func exitCode(err error) int {
	var e kit.ExitError
	if errors.As(err, &e) {
		return e.Code
	}
	return -1
}

// Resolving the worktree is inside the timeout: a lookup that does not come
// back ends the wait at 124.
func TestTheTimeoutBoundsResolvingTheWorktree(t *testing.T) {
	release := make(chan struct{})
	defer close(release)
	opts := Options{Timeout: 300 * time.Millisecond, TimeoutLabel: "300ms",
		Resolve: func(string) (string, string, error) { <-release; return "", "", errors.New("late") }}
	if err := waits(t, 3*time.Second, "w", opts, io.Discard); !is124(err) {
		t.Errorf("got %v, want exit 124", err)
	}
}

// A run that has ended exits with its own code even when the timeout passes
// while its log is still being replayed.
func TestAFinishedRunIsNeverReportedAs124(t *testing.T) {
	log := logFile(t, strings.Repeat("x", 8*1024*1024))
	if err := os.WriteFile(runlog.EndPath(log), []byte("7\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitDir := run(t, 4242, time.Now().Add(-time.Hour), log)
	opts := Options{Last: true, Timeout: 200 * time.Millisecond, TimeoutLabel: "200ms", Poll: 10 * time.Millisecond,
		Running: func(int, time.Time) bool { return false }}
	err := follows(t, 5*time.Second, gitDir, opts, slowWriter{20 * time.Millisecond})
	if got := exitCode(err); got != 7 {
		t.Errorf("exit %d (%v), want the run's 7", got, err)
	}
}

// A run that ended before the wait began is not the run the caller started
// and is waiting for: the wait prints none of it, says at once when it ended
// and with what, and refuses when the timeout passes with no run starting. --last follows it all the same.
func TestAWaitDoesNotFollowARunThatEndedBeforeItBegan(t *testing.T) {
	log := logFile(t, "yesterday's run\n")
	ended := time.Now().Add(-time.Hour)
	endsAt(t, log, 0, ended)
	gitDir := run(t, 4242, ended.Add(-time.Minute), log)
	opts := Options{Timeout: 200 * time.Millisecond, TimeoutLabel: "200ms", Poll: 10 * time.Millisecond,
		Running: func(int, time.Time) bool { return false }}
	var out strings.Builder
	err := follows(t, 3*time.Second, gitDir, opts, &out)
	end := "ended at " + ended.Format("2006-01-02 15:04:05") + " with exit 0"
	if err == nil || is124(err) || !strings.Contains(err.Error(), "no run started in w in the 200ms") ||
		!strings.Contains(err.Error(), end) || !strings.Contains(err.Error(), "wt sync wait w --last") {
		t.Errorf("got %v, want a refusal naming the run's end and --last", err)
	}
	if got := out.String(); !strings.HasPrefix(got, "… the last run in w "+end) || strings.Count(got, "\n") != 1 {
		t.Errorf("want one line saying what the wait holds on for, and none of the ended run's log:\n%s", got)
	}
	out.Reset()
	opts.Last = true
	if err := follows(t, 3*time.Second, gitDir, opts, &out); err != nil || out.String() != "yesterday's run\n" {
		t.Errorf("--last: got %v and %q, want the run's log and its 0", err, out.String())
	}
}

// A wait can begin before the run it is for has come as far as naming the
// worktree, which still points at the run before it: the wait holds on for
// the new run and follows that one.
func TestAWaitBegunBeforeItsRunFollowsThatRun(t *testing.T) {
	old := logFile(t, "yesterday's run\n")
	ended := time.Now().Add(-time.Hour)
	endsAt(t, old, 0, ended)
	gitDir := run(t, 4242, ended.Add(-time.Minute), old)
	locked := make(chan struct{})
	go func() {
		defer close(locked)
		time.Sleep(100 * time.Millisecond)
		log := logFile(t, "today's run\n")
		if err := os.WriteFile(runlog.EndPath(log), []byte("3\n"), 0o644); err != nil {
			t.Error(err)
		}
		point(t, gitDir, 5151, time.Now(), log)
	}()
	opts := Options{Timeout: 3 * time.Second, TimeoutLabel: "3s", Poll: 10 * time.Millisecond,
		Running: func(int, time.Time) bool { return false }}
	var out strings.Builder
	err := follows(t, 5*time.Second, gitDir, opts, &out)
	<-locked
	if exitCode(err) != 3 || !strings.Contains(out.String(), "today's run\n") || strings.Contains(out.String(), "yesterday's run") {
		t.Errorf("got %v and %q, want the new run's log and its 3", err, out.String())
	}
}

// In a worktree that has seen no run the wait holds on for one all the same.
func TestAWaitBegunBeforeAWorktreesFirstRunFollowsThatRun(t *testing.T) {
	gitDir := t.TempDir()
	locked := make(chan struct{})
	go func() {
		defer close(locked)
		time.Sleep(100 * time.Millisecond)
		log := logFile(t, "the first run\n")
		if err := os.WriteFile(runlog.EndPath(log), []byte("3\n"), 0o644); err != nil {
			t.Error(err)
		}
		point(t, gitDir, 5151, time.Now(), log)
	}()
	opts := Options{Timeout: 3 * time.Second, TimeoutLabel: "3s", Poll: 10 * time.Millisecond,
		Running: func(int, time.Time) bool { return false }}
	var out strings.Builder
	err := follows(t, 5*time.Second, gitDir, opts, &out)
	<-locked
	if exitCode(err) != 3 || !strings.Contains(out.String(), "the first run\n") {
		t.Errorf("got %v and %q, want the first run's log and its 3", err, out.String())
	}
}
