package syncwait

import (
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/anlindstrom/wt/internal/atomicfile"
	"github.com/anlindstrom/wt/internal/runlog"
)

// Which run a wait follows, of the one the worktree's pointer names, which
// has had the lock, and a pending one.
func TestWhichRunAWaitFollows(t *testing.T) {
	t.Parallel()
	const pointed, pending, unlogged = 4242, 5151, 6161
	start := time.Now().Add(-time.Hour)
	ended := func(after time.Duration) time.Time { return start.Add(after) }
	for _, c := range []struct {
		name string
		// running is the pids that run; each ends shortly after the wait
		// begins, the pointed run with 3 and the pending one with 4.
		running []int
		// holder is the pid that holds the lock, 0 for none.
		holder int
		// pointedEnd and pendingEnd are when a run ended before the wait.
		pointedEnd, pendingEnd time.Time
		last                   bool
		out                    string
		code                   int
	}{
		{name: "the one that holds the lock, though the pending one started later",
			running: []int{pointed, pending}, holder: pointed, out: "pointed\n", code: 3},
		{name: "the pending one, once the pointed one let the lock go, though it still runs",
			running: []int{pointed, pending}, out: "pending\n", code: 4},
		{name: "the pending one, while a command that keeps no log holds the lock",
			running: []int{pending, unlogged}, holder: unlogged, pointedEnd: ended(time.Second), out: "pending\n", code: 4},
		{name: "the pending one, once the pointed one has ended",
			running: []int{pending}, pointedEnd: ended(time.Second), out: "pending\n", code: 4},
		{name: "the pointed one that still runs, when the pending one has ended",
			running: []int{pointed}, pendingEnd: ended(2 * time.Minute), out: "pointed\n", code: 3},
		{name: "with --last, the pending one when it ended last",
			pointedEnd: ended(time.Second), pendingEnd: ended(2 * time.Minute), last: true, out: "pending\n", code: 4},
		{name: "with --last, the pointed one when it ended last, though it started first",
			pointedEnd: ended(3 * time.Minute), pendingEnd: ended(2 * time.Minute), last: true, out: "pointed\n", code: 3},
		{name: "with --last, not a pending one whose process died",
			pointedEnd: ended(time.Second), last: true, out: "pointed\n", code: 3},
		{name: "neither, when both ended before the wait",
			pointedEnd: ended(time.Second), pendingEnd: ended(2 * time.Minute), code: -1},
		{name: "neither, when the pending one's process died",
			pointedEnd: ended(time.Second), code: -1},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			pointedLog, pendingLog := logFile(t, "pointed\n"), logFile(t, "pending\n")
			gitDir := run(t, pointed, start, pointedLog)
			pend(t, gitDir, pending, start.Add(time.Minute), pendingLog)
			if c.holder != 0 {
				lock(t, gitDir, c.holder, start.Add(2*time.Minute), "")
			}
			if !c.pointedEnd.IsZero() {
				endsAt(t, pointedLog, 3, c.pointedEnd)
			}
			if !c.pendingEnd.IsZero() {
				endsAt(t, pendingLog, 4, c.pendingEnd)
			}
			runs := func(pid int, _ time.Time) bool { return slices.Contains(c.running, pid) }
			go func() {
				time.Sleep(100 * time.Millisecond)
				if runs(pointed, start) {
					_ = atomicfile.WriteUnsynced(runlog.EndPath(pointedLog), []byte("3\n"))
				}
				if runs(pending, start) {
					_ = atomicfile.WriteUnsynced(runlog.EndPath(pendingLog), []byte("4\n"))
				}
			}()
			opts := Options{Last: c.last, Hold: 300 * time.Millisecond, Poll: 10 * time.Millisecond, Running: runs}
			var out strings.Builder
			err := follows(t, 5*time.Second, gitDir, opts, &out)
			if exitCode(err) != c.code {
				t.Errorf("got %v, want exit %d", err, c.code)
			}
			if got := out.String(); got != c.out && (c.out != "" || !strings.HasPrefix(got, "… the last run in w ended at ")) {
				t.Errorf("printed %q, want %q", got, c.out)
			}
		})
	}
}

// Another run can take the lock while the one a wait follows still runs,
// before that one has had it or after it let it go: the wait says so and
// follows the one with the lock.
func TestAWaitSwitchesToTheRunThatTakesTheLock(t *testing.T) {
	t.Parallel()
	const first, second = 4242, 5151
	for _, c := range []struct {
		name string
		// firstPending is whether the first run is still to take the lock.
		// Its pending file then keeps the second run from leaving one.
		firstPending bool
	}{
		{"from a run still to take it", true},
		{"from a run that let it go", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			firstLog, secondLog := logFile(t, "first\n"), logFile(t, "second\n")
			gitDir := t.TempDir()
			if c.firstPending {
				pend(t, gitDir, first, time.Now(), firstLog)
			} else {
				point(t, gitDir, first, time.Now(), firstLog)
			}
			done := make(chan struct{})
			defer func() { <-done }()
			go func() {
				defer close(done)
				time.Sleep(100 * time.Millisecond)
				start := time.Now()
				if !c.firstPending {
					pend(t, gitDir, second, start, secondLog)
				}
				// As a run does: the lock first, then the pointer.
				lock(t, gitDir, second, time.Now(), "")
				time.Sleep(50 * time.Millisecond)
				point(t, gitDir, second, start, secondLog)
				time.Sleep(200 * time.Millisecond)
				_ = atomicfile.WriteUnsynced(runlog.EndPath(secondLog), []byte("3\n"))
			}()
			opts := Options{Timeout: 3 * time.Second, TimeoutLabel: "3s", Poll: 10 * time.Millisecond,
				Running: func(int, time.Time) bool { return true }}
			var out strings.Builder
			err := follows(t, 5*time.Second, gitDir, opts, &out)
			want := "first\n… another run (pid 5151) has taken the lock in w: following that one\nsecond\n"
			if exitCode(err) != 3 || out.String() != want {
				t.Errorf("got %v and %q, want the second run's 3 and %q", err, out.String(), want)
			}
		})
	}
}

// A run that ends is done, whoever takes the lock before the wait looks
// again: the wait ends with that run's last output and code, and with its code
// when the deadline comes first.
func TestAWaitKeepsTheEndOfARunWhenAnotherTakesTheLock(t *testing.T) {
	t.Parallel()
	const first, second = 4242, 5151
	for _, c := range []struct {
		name     string
		pastTime bool
		out      string
	}{
		{"by the next look", false, "first\nits last line\n"},
		{"by the deadline", true, "first\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			firstLog, secondLog := logFile(t, "first\n"), logFile(t, "second\n")
			gitDir := run(t, first, time.Now(), firstLog)
			opts := Options{Timeout: time.Second, TimeoutLabel: "1s", Poll: 10 * time.Millisecond}
			probes := 0
			opts.Running = func(int, time.Time) bool {
				// The first probe chooses the run; by the second its log has
				// been printed once.
				if probes++; probes == 2 {
					if err := os.WriteFile(firstLog, []byte("first\nits last line\n"), 0o644); err != nil {
						t.Error(err)
					}
					endsAt(t, firstLog, 5, time.Now())
					now := time.Now()
					lock(t, gitDir, second, now, "")
					point(t, gitDir, second, now, secondLog)
					if c.pastTime {
						time.Sleep(opts.Timeout + 100*time.Millisecond)
					}
				}
				return true
			}
			var out strings.Builder
			if err := follows(t, 5*time.Second, gitDir, opts, &out); exitCode(err) != 5 || out.String() != c.out {
				t.Errorf("got %v and %q, want the first run's 5 and %q", err, out.String(), c.out)
			}
		})
	}
}

// A run refused before the wait began is over: a command that keeps no log
// and holds the worktree is named at once, not held on behind.
func TestAWaitNamesTheUnloggedHolderAfterARefusedRun(t *testing.T) {
	t.Parallel()
	const refused, unlogged = 4242, 6161
	hourAgo := time.Now().Add(-time.Hour)
	log := logFile(t, "refused\n")
	gitDir := t.TempDir()
	pend(t, gitDir, refused, hourAgo, log)
	endsAt(t, log, 1, hourAgo.Add(time.Minute))
	lock(t, gitDir, unlogged, time.Now(), "")
	opts := Options{Hold: 300 * time.Millisecond, Poll: 10 * time.Millisecond,
		Running: func(pid int, _ time.Time) bool { return pid == unlogged }}
	var out strings.Builder
	err := follows(t, 5*time.Second, gitDir, opts, &out)
	if err == nil || !strings.Contains(err.Error(), "a newer run (pid 6161) holds w") || out.String() != "" {
		t.Errorf("got %v and %q, want the holder named at once", err, out.String())
	}
}
