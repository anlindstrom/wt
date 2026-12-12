// Package syncwait is wt sync wait: it follows the log of the run in a
// worktree until the run ends, and exits with the run's own code.
//
// It only reads. It takes, breaks and renews no lock and writes and removes
// no file, so a wait can never change what a run does.
package syncwait

import (
	"cmp"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"strings"
	"time"

	"github.com/anlindstrom/wt/internal/commands/kit"
	"github.com/anlindstrom/wt/internal/runlog"
	"github.com/anlindstrom/wt/internal/wtsync"
)

// TimeoutStatus is the exit code of a wait whose --timeout passed with the
// run still going, as timeout(1) exits.
const TimeoutStatus = 124

// Options are what a wait is given.
type Options struct {
	// Timeout bounds the whole wait; 0 waits for as long as it takes.
	// TimeoutLabel is how it was spelled, for the line that says it passed.
	Timeout      time.Duration
	TimeoutLabel string
	// Poll is how often the log is read; zero is half a second.
	Poll time.Duration
	// Quiet is how long the log may stay still before a line says the run
	// is still going; zero is a minute.
	Quiet time.Duration
	// Now is the clock; nil is the real one.
	Now func() time.Time
	// Running says whether the process pid, started no later than notAfter,
	// still runs; nil is wtsync.ProcessRunning. Tests inject a slow or a
	// scripted one.
	Running func(pid int, notAfter time.Time) bool
	// Hold is how long a wait with no Timeout holds on for a run to start;
	// zero is a minute.
	Hold time.Duration
	// Last follows the worktree's last run even though it ended before the
	// wait began: its log is printed and its code is the wait's.
	Last bool
	// Resolve finds the worktree's own git dir and the name to call it by;
	// nil is the kit's lookup of <work> in the repository. Tests inject a
	// slow one.
	Resolve func(target string) (gitDir, name string, err error)
}

// Wait follows the log of the run in the worktree work names ("." for the one
// the caller is in), printing it to out; waiter.choose says which run. One that
// ended before the wait began is followed only with Options.Last. It returns
// nil when the run ended 0, kit.ExitError with the run's code when it did not
// and TimeoutStatus when the timeout came first, and an error for the cases
// where there is no run it can follow.
func Wait(ctx *kit.Context, work string, opts Options, out io.Writer) error {
	w := newWaiter(ctx, work, opts, out)
	err := w.resolve()
	if err == nil {
		err = w.wait()
	}
	if errors.Is(err, errTimeout) {
		return w.stillRunning()
	}
	return err
}

// errTimeout is a step the deadline cut off.
var errTimeout = errors.New("timeout")

// waiter is one wait under way. The timeout bounds all of it: resolving the
// worktree, reading and printing the log, every probe and every sleep.
type waiter struct {
	opts     Options
	out      io.Writer
	started  time.Time
	deadline time.Time // zero for a wait with no timeout
	work     string    // the worktree as the caller typed it
	name     string    // and as messages name it
	gitDir   string    // its own git dir
}

func newWaiter(ctx *kit.Context, work string, opts Options, out io.Writer) *waiter {
	if opts.Poll <= 0 {
		opts.Poll = 500 * time.Millisecond
	}
	if opts.Quiet <= 0 {
		opts.Quiet = time.Minute
	}
	if opts.Hold <= 0 {
		opts.Hold = time.Minute
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.Running == nil {
		opts.Running = wtsync.ProcessRunning
	}
	if opts.Resolve == nil {
		opts.Resolve = func(target string) (string, string, error) { return locate(ctx, target) }
	}
	w := &waiter{opts: opts, out: out, work: work, started: opts.Now()}
	if opts.Timeout > 0 {
		w.deadline = w.started.Add(opts.Timeout)
	}
	return w
}

// locate is the own git dir of the worktree target names, and its name.
func locate(ctx *kit.Context, target string) (gitDir, name string, err error) {
	wt, err := kit.Locate(ctx, target)
	if err != nil {
		return "", "", err
	}
	gitDir, err = wtsync.GitDir(wt.Path)
	return gitDir, kit.WorktreeName(ctx, wt.Branch, wt.Path), err
}

// left is the time until the deadline, errTimeout once it has passed.
func (w *waiter) left() (time.Duration, error) {
	if w.deadline.IsZero() {
		return math.MaxInt64, nil
	}
	left := w.deadline.Sub(w.opts.Now())
	if left <= 0 {
		return 0, errTimeout
	}
	return left, nil
}

// beforeDeadline is ask's answer, or errTimeout when the deadline comes
// first: an ask that hangs is given up on.
func beforeDeadline[T any](w *waiter, ask func() T) (answer T, err error) {
	left, err := w.left()
	if err != nil {
		return answer, err
	}
	answered := make(chan T, 1)
	go func() { answered <- ask() }()
	select {
	case answer = <-answered:
		return answer, nil
	case <-time.After(left):
		return answer, errTimeout
	}
}

// running is Options.Running within the deadline.
func (w *waiter) running(pid int, notAfter time.Time) (bool, error) {
	return beforeDeadline(w, func() bool { return w.opts.Running(pid, notAfter) })
}

// resolve finds the worktree the wait is for.
func (w *waiter) resolve() error {
	type worktree struct {
		gitDir, name string
		err          error
	}
	found, err := beforeDeadline(w, func() (f worktree) {
		f.gitDir, f.name, f.err = w.opts.Resolve(cmp.Or(w.work, "."))
		return f
	})
	if err != nil {
		return err
	}
	w.gitDir, w.name = found.gitDir, found.name
	return found.err
}

// wait holds on for a run to follow, and follows it.
func (w *waiter) wait() error {
	until, label := w.deadline, w.opts.TimeoutLabel
	if until.IsZero() {
		until, label = w.started.Add(w.opts.Hold), short(w.opts.Hold)
	}
	var last *end
	for said := false; ; said = true {
		run, ended, err := w.choose()
		if said && errors.Is(err, errTimeout) {
			// This look was cut off; the one before it found no run.
			break
		}
		if err != nil {
			return err
		}
		if run != nil {
			return w.follow(run)
		}
		last = ended
		if !said {
			fmt.Fprintln(w.out, w.holdLine(last, label))
		}
		time.Sleep(min(w.opts.Poll, until.Sub(w.opts.Now())))
		if !w.opts.Now().Before(until) {
			break
		}
	}
	return w.noRun(last, label)
}

// follow prints run's log until the run ends, and ends as it did. A run that
// takes the worktree's lock before that is followed from there on.
func (w *waiter) follow(run *runlog.Pointer) error {
	for {
		next, err := w.tail(run)
		if errors.Is(err, errTimeout) {
			return w.timedOut(run)
		}
		if err != nil || next == nil {
			return err
		}
		fmt.Fprintf(w.out, "… another run (pid %d) has taken the lock in %s: following that one\n", next.PID, w.name)
		run = next
	}
}

// tail prints run's log until the run ends, or until another takes the
// worktree's lock: next is that one.
func (w *waiter) tail(run *runlog.Pointer) (next *runlog.Pointer, err error) {
	log, err := os.Open(run.Log) //nolint:gosec // G304: the log a run of wt wrote, named by its pointer
	if err != nil {
		return nil, fmt.Errorf("cannot read the run log %s: %w", run.Log, err)
	}
	defer log.Close() //nolint:errcheck // read only
	lastGrew := w.opts.Now()
	for {
		grew, err := w.print(log)
		if err != nil {
			return nil, err
		}
		if grew {
			lastGrew = w.opts.Now()
		}
		// Asked before the end file is read: a writer that is gone by then
		// has written the end it will ever write.
		alive, err := w.running(run.PID, run.Started())
		if err != nil {
			return nil, err
		}
		code, ended, err := runlog.ReadEnd(run.Log)
		if err != nil {
			return nil, err
		}
		if !ended {
			if next, err := w.overtakenBy(run, alive); err != nil || next != nil {
				return next, err
			}
		}
		if ended || !alive {
			// Everything the run printed was written before its end file.
			if _, err := w.print(log); err != nil {
				return nil, err
			}
			if !ended {
				return nil, fmt.Errorf("the run in %s ended without saying how (killed, a crash or a racing signal); wt sync doctor shows what it left", w.name)
			}
			return nil, w.finish(code)
		}
		left, err := w.left()
		if err != nil {
			return nil, err
		}
		if now := w.opts.Now(); now.Sub(lastGrew) >= w.opts.Quiet {
			fmt.Fprintf(w.out, "… still running (%dm)\n", int(now.Sub(run.Started())/time.Minute))
			lastGrew = now
		}
		time.Sleep(min(w.opts.Poll, left))
	}
}

// print prints what the log has gained since the last call; grew is whether
// it had gained any.
func (w *waiter) print(log *os.File) (grew bool, err error) {
	buf := make([]byte, 32*1024)
	for {
		if _, err := w.left(); err != nil {
			return grew, err
		}
		n, err := log.Read(buf)
		if n > 0 {
			grew = true
			if _, err := w.out.Write(buf[:n]); err != nil {
				return grew, err
			}
		}
		if errors.Is(err, io.EOF) || n == 0 && err == nil {
			return grew, nil
		}
		if err != nil {
			return grew, fmt.Errorf("cannot read the run log %s: %w", log.Name(), err)
		}
	}
}

// timedOut ends a wait whose deadline passed while it followed run: with the
// run's own code when it has ended, however late the replay of its log was.
func (w *waiter) timedOut(run *runlog.Pointer) error {
	code, ended, err := runlog.ReadEnd(run.Log)
	if err != nil {
		return err
	}
	if !ended {
		return w.stillRunning()
	}
	return w.finish(code)
}

func (w *waiter) stillRunning() error {
	fmt.Fprintf(w.out, "… still running after %s; %s again to keep waiting\n", w.opts.TimeoutLabel, w.again())
	return kit.ExitError{Code: TimeoutStatus}
}

// finish ends the wait with the run's code, pointing a failed run's reader at
// resume when the worktree has a plan.
func (w *waiter) finish(code int) error {
	if code == 0 {
		return nil
	}
	if _, err := os.Stat(wtsync.PlanPath(w.gitDir)); err == nil {
		fmt.Fprintf(w.out, "wt sync resume %s continues what the run handed over\n", cmp.Or(w.work, "."))
	}
	return kit.ExitError{Code: code}
}

// again is the command that waits again.
func (w *waiter) again() string {
	return strings.TrimSuffix("wt sync wait "+w.work, " ")
}

// short is d as a person writes it: 1m, not 1m0s.
func short(d time.Duration) string {
	if m, ok := strings.CutSuffix(d.String(), "m0s"); ok {
		return m + "m"
	}
	return d.String()
}
