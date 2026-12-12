// Package syncwait is wt sync wait: it follows the log of the run in a
// worktree until the run ends, and exits with the run's own code.
//
// It only reads. It takes, breaks and renews no lock and writes and removes
// no file, so a wait can never change what a run does.
package syncwait

import (
	"errors"
	"fmt"
	"io"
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
	// Hold is how long a wait with no Timeout holds on for a run to take a
	// lock; zero is a minute.
	Hold time.Duration
	// Last follows the run the pointer names even though it ended before the
	// wait began: its log is printed and its code is the wait's.
	Last bool
	// Resolve finds the worktree's own git dir and the name to call it by;
	// nil is the kit's lookup of <work> in the repository. Tests inject a
	// slow one.
	Resolve func(target string) (gitDir, name string, err error)
}

// Wait follows the log of the latest run to take the lock of the worktree
// work names ("." for the one the caller is in), printing it to w. A run that
// ended before the wait began is followed only with Options.Last. It returns
// nil when the run ended 0, kit.ExitError with the run's code when it did not
// and TimeoutStatus when the timeout came first, and an error for the cases
// where there is no run it can follow.
func Wait(ctx *kit.Context, work string, opts Options, w io.Writer) error {
	if opts.Now == nil {
		opts.Now = time.Now
	}
	// The timeout bounds the whole wait, resolving the worktree included.
	started := opts.Now()
	target := work
	if target == "" {
		target = "."
	}
	resolve := opts.Resolve
	if resolve == nil {
		resolve = func(target string) (string, string, error) {
			wt, err := kit.Locate(ctx, target)
			if err != nil {
				return "", "", err
			}
			gitDir, err := wtsync.GitDir(wt.Path)
			if err != nil {
				return "", "", err
			}
			return gitDir, kit.WorktreeName(ctx, wt.Branch, wt.Path), nil
		}
	}
	// Resolving runs git, so it is inside the timeout too: a lookup still
	// going when the deadline comes is given up on.
	type resolved struct {
		gitDir, name string
		err          error
	}
	res := make(chan resolved, 1)
	go func() {
		g, n, err := resolve(target)
		res <- resolved{g, n, err}
	}()
	var r resolved
	if opts.Timeout > 0 {
		select {
		case r = <-res:
		case <-time.After(max(opts.Timeout-opts.Now().Sub(started), 0)):
			fmt.Fprintf(w, "… still running after %s; %s again to keep waiting\n", opts.TimeoutLabel, againLine(work))
			return kit.ExitError{Code: TimeoutStatus}
		}
	} else {
		r = <-res
	}
	if r.err != nil {
		return r.err
	}
	gitDir, name := r.gitDir, r.name
	return follow(gitDir, name, work, opts, started, w)
}

// follow is Wait once the worktree is resolved: gitDir is its own git dir,
// name what the person called it and started when the wait began. The timeout
// bounds all of it: reading and printing the log, every probe and every sleep.
func follow(gitDir, name, work string, opts Options, started time.Time, w io.Writer) error {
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
	now := opts.Now
	var deadline time.Time
	if opts.Timeout > 0 {
		deadline = started.Add(opts.Timeout)
	}
	// left is the time until the deadline; ok is false once it has passed.
	left := func() (time.Duration, bool) {
		if deadline.IsZero() {
			return time.Hour, true
		}
		d := deadline.Sub(now())
		return d, d > 0
	}
	// probe is opts.Running within the time left: a probe still going when
	// the deadline comes is given up on, and the wait ends at 124.
	var probeTimedOut bool
	probe := func(pid int, notAfter time.Time) bool {
		d, ok := left()
		if !ok {
			probeTimedOut = true
			return true
		}
		res := make(chan bool, 1)
		go func() { res <- opts.Running(pid, notAfter) }()
		if deadline.IsZero() {
			return <-res
		}
		select {
		case r := <-res:
			return r
		case <-time.After(d):
			probeTimedOut = true
			return true
		}
	}

	ptr, seen, err := runlog.ReadPointer(gitDir)
	if err != nil {
		return fmt.Errorf("cannot read the run pointer of %s: %w", name, err)
	}
	if opts.Last && !seen {
		return fmt.Errorf("no run has been seen in %s", name)
	}
	// The run this wait was started for fetches and asks before its first
	// lock: until then the worktree points at the run before it, or at none.
	// The wait holds on for that lock until the timeout, or for Hold.
	holdUntil, held := deadline, opts.TimeoutLabel
	if deadline.IsZero() {
		holdUntil, held = started.Add(opts.Hold), short(opts.Hold)
	}
	for said := false; !opts.Last; {
		end, stale := "", !seen
		if seen {
			end, stale, err = endedBefore(gitDir, ptr, name, started, probe)
			if probeTimedOut {
				fmt.Fprintf(w, "… still running after %s; %s again to keep waiting\n", opts.TimeoutLabel, againLine(work))
				return kit.ExitError{Code: TimeoutStatus}
			}
			if err != nil {
				return err
			}
		}
		if !stale {
			break
		}
		d := holdUntil.Sub(now())
		if d <= 0 {
			return noRun(name, work, end, held)
		}
		if !said {
			fmt.Fprintln(w, holdLine(name, work, end, held))
			said = true
		}
		time.Sleep(min(opts.Poll, d))
		if ptr, seen, err = runlog.ReadPointer(gitDir); err != nil {
			return fmt.Errorf("cannot read the run pointer of %s: %w", name, err)
		}
	}
	f, err := os.Open(ptr.Log) //nolint:gosec // G304: the log a run of wt wrote, named by its pointer
	if err != nil {
		return fmt.Errorf("cannot read the run log %s: %w", ptr.Log, err)
	}
	defer f.Close() //nolint:errcheck // read only

	// timedOut ends a wait whose deadline passed: with 124, unless the run
	// has ended, whose code wins however late the replay of its log was. An
	// end file that cannot be read is said, as a poll says it, and a newer
	// run holding the worktree is said before any end of this one is taken.
	timedOut := func() error {
		code, ended, err := runlog.ReadEnd(ptr.Log)
		if err != nil {
			return err
		}
		if ended {
			if err := newerRun(gitDir, ptr, name, func() bool { return probe(ptr.PID, ptr.Started()) }, probe); err != nil {
				return err
			}
			return finish(w, gitDir, work, code)
		}
		fmt.Fprintf(w, "… still running after %s; %s again to keep waiting\n", opts.TimeoutLabel, againLine(work))
		return kit.ExitError{Code: TimeoutStatus}
	}

	lastGrew := started
	buf := make([]byte, 32*1024)
	errTimeout := errors.New("timeout")
	// drain prints what the log has gained since the last call, until the
	// deadline.
	drain := func() error {
		for {
			if _, ok := left(); !ok {
				return errTimeout
			}
			n, rerr := f.Read(buf)
			if n > 0 {
				if _, werr := w.Write(buf[:n]); werr != nil {
					return werr
				}
				lastGrew = now()
			}
			if rerr == io.EOF || n == 0 && rerr == nil {
				return nil
			}
			if rerr != nil {
				return fmt.Errorf("cannot read the run log %s: %w", ptr.Log, rerr)
			}
		}
	}
	// stop turns what ended a step into the wait's result.
	stop := func(err error) error {
		if errors.Is(err, errTimeout) || probeTimedOut {
			return timedOut()
		}
		return err
	}

	for {
		// The writer's liveness is asked once per poll.
		var alive, asked bool
		writerRunning := func() bool {
			if !asked {
				alive, asked = probe(ptr.PID, ptr.Started()), true
			}
			return alive
		}
		if err := drain(); err != nil {
			return stop(err)
		}
		err := newerRun(gitDir, ptr, name, writerRunning, probe)
		if probeTimedOut {
			return timedOut()
		}
		if err != nil {
			return err
		}
		code, ended, err := runlog.ReadEnd(ptr.Log)
		if err != nil {
			return err
		}
		if ended {
			// Everything the run printed was written before its end file.
			if err := drain(); err != nil {
				return stop(err)
			}
			return finish(w, gitDir, work, code)
		}
		if !writerRunning() {
			if probeTimedOut {
				return timedOut()
			}
			// It may have ended between the two looks above.
			if err := drain(); err != nil {
				return stop(err)
			}
			if code, ended, err := runlog.ReadEnd(ptr.Log); err != nil {
				return err
			} else if ended {
				return finish(w, gitDir, work, code)
			}
			return fmt.Errorf("the run in %s ended without saying how (killed, a crash or a racing signal); wt sync doctor shows what it left", name)
		}
		if probeTimedOut {
			return timedOut()
		}
		d, ok := left()
		if !ok {
			return timedOut()
		}
		if now().Sub(lastGrew) >= opts.Quiet {
			fmt.Fprintf(w, "… still running (%dm)\n", int(now().Sub(ptr.Started())/time.Minute))
			lastGrew = now()
		}
		time.Sleep(min(opts.Poll, d))
	}
}

// short is d as a person writes it: 1m, not 1m0s.
func short(d time.Duration) string {
	if m, ok := strings.CutSuffix(d.String(), "m0s"); ok {
		return m + "m"
	}
	return d.String()
}

// againLine is the command that waits again.
func againLine(work string) string {
	if work == "" {
		return "wt sync wait"
	}
	return "wt sync wait " + work
}

// holdLine says what a wait holds on for, and for how long at most: end is
// when and how the worktree's last run ended, "" when it has seen none.
func holdLine(name, work, end, held string) string {
	if end == "" {
		return fmt.Sprintf("… no run has been seen in %s: waiting up to %s for one to take a lock there", name, held)
	}
	return fmt.Sprintf("… the last run in %s %s, before this wait began: waiting up to %s for a run to take a lock there (%s --last prints the ended one)",
		name, end, held, againLine(work))
}

// noRun is the refusal of a wait that held on for waited and saw no run take
// a lock; end is as holdLine's.
func noRun(name, work, end, waited string) error {
	const since = "A run started since ended before any lock, or keeps no log (" + unlogged + ")"
	if end == "" {
		return fmt.Errorf("no run has been seen in %s, and none took a lock there in the %s this wait waited. %s", name, waited, since)
	}
	return fmt.Errorf("no run took a lock in %s in the %s this wait waited: the last one %s, before this wait began. "+
		"%s --last prints it and exits with its code. %s", name, waited, end, againLine(work), since)
}

// endedBefore says whether the pointer's run ended before the wait began:
// stale, with end saying when and how. It is the last run the worktree saw,
// not one the caller can be waiting for. A newer run holding the worktree is
// the error, said before the wait holds on for a lock.
func endedBefore(gitDir string, ptr runlog.Pointer, name string, started time.Time, probe func(int, time.Time) bool) (end string, stale bool, err error) {
	code, ended, err := runlog.ReadEnd(ptr.Log)
	if err != nil || !ended {
		return "", false, err
	}
	at, err := os.Stat(runlog.EndPath(ptr.Log))
	if err != nil || !at.ModTime().Before(started) {
		return "", false, nil //nolint:nilerr // an end that cannot be dated is followed as before
	}
	if err := newerRun(gitDir, ptr, name, func() bool { return probe(ptr.PID, ptr.Started()) }, probe); err != nil {
		return "", false, err
	}
	return fmt.Sprintf("ended at %s with exit %d", at.ModTime().Format("2006-01-02 15:04:05"), code), true, nil
}

// unlogged names the runs that hold a worktree's lock and keep no log.
const unlogged = "wt up, wt sync undo, push and fixup, the keeper, a rebase across repositories"

// newerRun is the error for a worktree that a run this wait cannot follow, or
// a command that is no run, holds now: a lock taken after the log's run began
// by a process other than the log's writer, that still runs. A lock with the writer's pid is the
// writer's own only while that pid still names the writer's process (started
// when the pointer says); otherwise the pid was reused.
func newerRun(gitDir string, ptr runlog.Pointer, name string, writerRunning func() bool, probe func(int, time.Time) bool) error {
	lock, ok, err := wtsync.ReadLock(gitDir)
	if err != nil || !ok {
		return nil //nolint:nilerr // a lock that cannot be read is not a reason to stop following the log
	}
	if lock.Started.Before(ptr.Started()) {
		return nil
	}
	if lock.PID == ptr.PID && writerRunning() {
		return nil
	}
	if !probe(lock.PID, lock.Started) {
		return nil
	}
	if command := lock.By.Command(); command != "" {
		return fmt.Errorf("%s (pid %d) holds %s now, and keeps no log wt sync wait could follow", command, lock.PID, name)
	}
	return fmt.Errorf("a newer run (pid %d) holds %s that wt sync wait cannot follow: it keeps no log (%s), or its log could not be written", lock.PID, name, unlogged)
}

// finish ends the wait with the run's code, pointing a failed run's reader at
// resume when the worktree has a plan.
func finish(w io.Writer, gitDir, work string, code int) error {
	if code == 0 {
		return nil
	}
	if _, err := os.Stat(wtsync.PlanPath(gitDir)); err == nil {
		target := work
		if target == "" {
			target = "."
		}
		fmt.Fprintf(w, "wt sync resume %s continues what the run handed over\n", target)
	}
	return kit.ExitError{Code: code}
}
