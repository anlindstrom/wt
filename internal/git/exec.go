package git

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/anlindstrom/wt/internal/giturl"
	"github.com/anlindstrom/wt/internal/printable"
)

// WaitDelay bounds how long RunBounded waits for a process's stdio to close
// once it has exited or the deadline has killed its group. A shell's last
// command often runs as a forked child, and a child that detached from the
// group before the kill reached it can keep a pipe open for good.
const WaitDelay = 2 * time.Second

// groups is the process group of every command RunBounded is waiting on. A
// signal handler runs on its own goroutine and has no other way to reach
// them; without this a Ctrl-C leaves a fetch, a script or a deferred step
// running after wt has exited.
var groups = struct {
	sync.Mutex
	pids map[int]bool
	// interrupted is set by Interrupt and never cleared.
	interrupted bool
	// parked is the groups Interrupt signalled: the RunBounded waiting on
	// each parks once its command is reaped, instead of returning.
	parked map[int]bool
	// starting is the commands that may be running already but whose group
	// is not registered yet.
	starting map[*startingCommand]bool
}{pids: map[int]bool{}, parked: map[int]bool{}, starting: map[*startingCommand]bool{}}

// startingCommand is a command between its start and its registration.
type startingCommand struct {
	// marked is set by a signalling call that came in during the start.
	marked bool
	// registered is closed once the start is over; signalled is then the
	// group a marked start sent SIGTERM, 0 when none was.
	registered chan struct{}
	signalled  int
}

// beforeTrack, when set, is called between a command's start and its group's
// registration: how a test interrupts a command that is still starting.
var beforeTrack func()

// TermGrace is how long a process group is given after SIGTERM before
// SIGKILL, whether a signal to wt, its deadline or the reaper stops it: long
// enough for a git to remove its lock files on the way out, short enough
// that Ctrl-C still feels immediate.
const TermGrace = 200 * time.Millisecond

// stopGroups ends the process groups pgids: SIGTERM to each, up to grace
// for them to go, then SIGKILL to those still there. signal sends sig to a
// group that is still the caller's to signal and reports whether it did;
// with sig 0 it only reports. It returns how many took the SIGTERM.
func stopGroups(pgids []int, grace time.Duration, signal func(pgid int, sig syscall.Signal) bool) int {
	var left []int
	for _, pgid := range pgids {
		if signal(pgid, syscall.SIGTERM) {
			left = append(left, pgid)
		}
	}
	killAfter(left, grace, signal)
	return len(left)
}

// killAfter is the second half of stopGroups, for groups already sent
// SIGTERM.
func killAfter(pgids []int, grace time.Duration, signal func(pgid int, sig syscall.Signal) bool) {
	there := func(pgid int) bool { return signal(pgid, 0) }
	left := filter(pgids, there)
	for deadline := time.Now().Add(grace); len(left) > 0 && time.Now().Before(deadline); left = filter(left, there) {
		time.Sleep(10 * time.Millisecond)
	}
	for _, pgid := range left {
		signal(pgid, syscall.SIGKILL)
	}
}

func filter(pgids []int, keep func(int) bool) []int {
	var out []int
	for _, pgid := range pgids {
		if keep(pgid) {
			out = append(out, pgid)
		}
	}
	return out
}

// signalRegistered signals a group RunBounded has not finished waiting on:
// one whose command has exited and been reaped is gone from the registry,
// and its id may be another process's by now.
func signalRegistered(pgid int, sig syscall.Signal) bool {
	groups.Lock()
	defer groups.Unlock()
	if !groups.pids[pgid] {
		return false
	}
	return sig == 0 || syscall.Kill(-pgid, sig) == nil
}

// untrack removes the group once its command is reaped, and reports whether
// Interrupt marked it to park.
func untrack(pid int) (park bool) {
	groups.Lock()
	defer groups.Unlock()
	delete(groups.pids, pid)
	park = groups.parked[pid]
	delete(groups.parked, pid)
	return park
}

// RunBounded runs cmd in its own process group, registered for Interrupt
// while it runs, and stops the whole group once timeout has passed, SIGTERM
// and then SIGKILL after TermGrace; zero or less means no deadline, and after
// Interrupt CleanupTimeout is the most any command gets. A command that Writes
// is on the reaper's list too, so SIGKILL to wt does not leave it running, and
// after Interrupt it does not start: its caller parks. cmd must not have been
// started.
//
// timedOut reports that the deadline fired before Wait returned. It wins over
// err: a command that exited 0 but left a child holding stdio open past
// WaitDelay comes back as exec.ErrWaitDelay, which looks like success, yet may
// have run past its deadline. code is the exit status: 0 when err is nil, -1
// when there is none (killed by a signal, never started, ErrWaitDelay). err is
// what Start or Wait returned, for the caller to judge.
func RunBounded(timeout time.Duration, cmd *exec.Cmd) (timedOut bool, code int, err error) {
	return run(cmd, runOpts{timeout: timeout})
}

// runOpts is how run runs a command: timeout as RunBounded's, and
// afterInterrupt as Opts.AfterInterrupt.
type runOpts struct {
	timeout        time.Duration
	afterInterrupt bool
}

func run(cmd *exec.Cmd, o runOpts) (timedOut bool, code int, err error) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.WaitDelay = WaitDelay
	timeout := bounded(o.timeout)
	deadline := time.Now().Add(timeout)
	writes := Writes(cmd.Args, cmd.Env)
	pid, park, err := start(cmd, writes && !o.afterInterrupt)
	if err != nil {
		if park {
			// Interrupt came in during the start: the caller must not act
			// on the failure.
			select {}
		}
		return false, -1, err
	}
	told := writes && tellReaper('+', pid)

	var mu sync.Mutex
	waited, fired := false, false
	stopped := make(chan struct{})
	if timeout > 0 {
		// Signalled only while Wait has not returned: the id is the
		// command's until then.
		signal := func(pgid int, sig syscall.Signal) bool {
			mu.Lock()
			defer mu.Unlock()
			if waited {
				return false
			}
			if sig != 0 {
				fired = true
				_ = syscall.Kill(-pgid, sig)
			}
			return true
		}
		timer := time.AfterFunc(time.Until(deadline), func() {
			defer close(stopped)
			stopGroups([]int{pid}, TermGrace, signal)
		})
		defer timer.Stop()
	}
	if told || timeout > 0 {
		// Exited and not yet reaped, the command still holds its pid, and
		// with it its group's id.
		waitExited(pid)
	}
	if told {
		// Off the reaper's list now, so the reaper never signals an id
		// reused since.
		tellReaper('-', pid)
	}
	mu.Lock()
	stopping := fired
	mu.Unlock()
	if stopping {
		// The deadline's SIGTERM went out. Reaping waits for the SIGKILL
		// after the grace, so that reaches what the command forked and
		// left running, under an id that is still the group's.
		<-stopped
	}
	err = cmd.Wait()
	mu.Lock()
	waited = true
	timedOut = fired
	mu.Unlock()
	if untrack(pid) {
		// Interrupt signalled this group and the process is on its way out:
		// the caller must not act on the failure.
		select {}
	}

	var exit *exec.ExitError
	switch {
	case err == nil:
		code = 0
	case errors.As(err, &exit):
		code = exit.ExitCode()
	default:
		code = -1
	}
	return timedOut, code, err
}

// start starts cmd and registers its process group. With parkIfInterrupted it
// parks instead once the process is interrupted. park reports that an Interrupt
// came in during the start.
func start(cmd *exec.Cmd, parkIfInterrupted bool) (pid int, park bool, err error) {
	c := &startingCommand{registered: make(chan struct{})}
	groups.Lock()
	if parkIfInterrupted {
		parkAfterInterrupt()
	}
	groups.starting[c] = true
	groups.Unlock()
	if err = cmd.Start(); err == nil {
		pid = cmd.Process.Pid
	}
	if beforeTrack != nil {
		beforeTrack()
	}
	return pid, register(c, pid), err
}

// register ends c's start, putting the process group pid in the registry
// unless it is 0, and reports whether c is to park. A marked group is sent
// SIGTERM here: RunBounded has yet to Wait for it, so the id is still its own.
func register(c *startingCommand, pid int) (park bool) {
	groups.Lock()
	defer groups.Unlock()
	delete(groups.starting, c)
	park = c.marked && groups.interrupted
	if pid != 0 {
		groups.pids[pid] = true
		if park {
			groups.parked[pid] = true
		}
		if c.marked && syscall.Kill(-pid, syscall.SIGTERM) == nil {
			c.signalled = pid
		}
	}
	close(c.registered)
	return park
}

// unsigned is NeverSign's: set once, never cleared.
var unsigned atomic.Bool

// NeverSign turns commit signing off for every git, and every script, that
// Environ's environment reaches from here on, on top of whatever
// GIT_CONFIG_* stack a launcher left in the process environment. The process
// environment itself is not touched. Only wt sync keep calls it: a pass
// makes commits, replayed and deferred, with nobody at the keyboard, and a
// signer that asks (1Password's does) would hang a background job or fail it
// while the vault is locked.
func NeverSign() { unsigned.Store(true) }

// unsignedConfig is commit.gpgsign=false appended to the GIT_CONFIG_* stack
// getenv holds.
func unsignedConfig(getenv func(string) string) []string {
	n, _ := strconv.Atoi(getenv("GIT_CONFIG_COUNT"))
	return []string{
		fmt.Sprintf("GIT_CONFIG_KEY_%d=commit.gpgsign", n),
		fmt.Sprintf("GIT_CONFIG_VALUE_%d=false", n),
		"GIT_CONFIG_COUNT=" + strconv.Itoa(n+1),
	}
}

// Environ is the process environment with extra set over it, and after
// NeverSign commit.gpgsign=false on its config stack. An existing entry for
// a key extra sets is dropped rather than shadowed: some getenv
// implementations return the first match, so an inherited GIT_INDEX_FILE
// ahead of ours must not survive.
func Environ(extra ...string) []string {
	if unsigned.Load() {
		extra = append(unsignedConfig(os.Getenv), extra...)
	}
	keys := make(map[string]bool, len(extra))
	for _, kv := range extra {
		if k, _, ok := strings.Cut(kv, "="); ok {
			keys[k] = true
		}
	}
	env := os.Environ()
	out := make([]string, 0, len(env)+len(extra))
	for _, kv := range env {
		if k, _, ok := strings.Cut(kv, "="); ok && keys[k] {
			continue
		}
		out = append(out, kv)
	}
	return append(out, extra...)
}

// Opts is how Exec runs one git.
type Opts struct {
	Dir string
	// Env is set over the process environment; see Environ.
	Env   []string
	Stdin io.Reader
	// Timeout is the deadline; zero means GitTimeout.
	Timeout time.Duration
	// AfterInterrupt lets a git that writes run after Interrupt: the signal
	// handler's own, and no other.
	AfterInterrupt bool
}

// Error is a git that failed or did not answer in time.
type Error struct {
	Args   []string
	Stderr string
	// Code is git's exit status, or -1 when it has none: cut off by the
	// deadline, killed by a signal, or never started.
	Code     int
	TimedOut bool
	// Timeout is the deadline git ran under.
	Timeout time.Duration
	// Err is what running git reported; nil when TimedOut.
	Err error
}

// Error is what git said on stderr. A git that failed silently still says
// something, since an empty error reads as success wherever it is printed:
// the command and its exit status, or what happened to it instead. An address
// in it shows no credentials, and nothing in it steers a terminal.
func (e *Error) Error() string { return giturl.RedactText(printable.Text(e.said())) }

func (e *Error) said() string {
	cmd := "git " + strings.Join(e.Args, " ")
	if e.TimedOut {
		return fmt.Sprintf("%s: timed out after %s", cmd, e.Timeout)
	}
	if msg := strings.TrimSpace(e.Stderr); msg != "" {
		return msg
	}
	var exit *exec.ExitError
	if errors.As(e.Err, &exit) {
		// A process killed by a signal has no exit code (-1); say what
		// actually happened to it instead of printing that.
		if code := exit.ExitCode(); code >= 0 {
			return fmt.Sprintf("%s: exit %d", cmd, code)
		}
		return fmt.Sprintf("%s: %s", cmd, exit.ProcessState)
	}
	return fmt.Sprintf("%s: %v", cmd, e.Err)
}

// Unwrap returns what running git reported.
func (e *Error) Unwrap() error { return e.Err }

// Exec runs git under a deadline, in its own process group so the deadline
// and Interrupt take down whatever git forked, and returns its stdout
// untrimmed. A failure is an *Error, returned with the stdout git wrote before
// failing; a timeout returns no stdout.
//
// git runs with GIT_TERMINAL_PROMPT=0, so a repository wanting credentials
// fails instead of blocking on a prompt nobody is there to answer.
func Exec(o Opts, args ...string) ([]byte, error) {
	out, _, err := execute(o, args...)
	return out, err
}

// Walk is Exec for a read of the history of the commits from. git goes on
// past a commit it cannot read and exits 0, saying error: on stderr, where
// merge-base fails. It says error: of harmless things too, a stale alternate
// among them, so after any Walk reads that history once more, leaving nothing
// out: that fails on a commit that cannot be read, and only then. git runs
// untranslated, for the word.
func Walk(o Opts, from []string, args ...string) ([]byte, error) {
	o.Env = append(slices.Clip(o.Env), untranslated...)
	out, said, err := execute(o, args...)
	if err != nil || !strings.Contains("\n"+said, "\nerror: ") {
		return out, err
	}
	o.Stdin = strings.NewReader(strings.Join(from, "\n") + "\n")
	if _, err := Exec(o, "rev-list", "--count", "--stdin"); err != nil {
		return nil, err
	}
	return out, nil
}

// execute is Exec, with what git said on stderr also when it did not fail.
func execute(o Opts, args ...string) ([]byte, string, error) {
	timeout := o.Timeout
	if timeout <= 0 {
		timeout = GitTimeout
	}
	timeout = bounded(timeout)
	cmd := exec.Command("git", parsed(args)...)
	cmd.Dir = o.Dir
	cmd.Env = EnvironIn(o.Dir, append([]string{"GIT_TERMINAL_PROMPT=0", "NO_COLOR=1"}, o.Env...)...)
	cmd.Stdin = o.Stdin
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	timedOut, code, err := run(cmd, runOpts{timeout: timeout, afterInterrupt: o.AfterInterrupt})
	if timedOut {
		return nil, stderr.String(), &Error{Args: args, Stderr: stderr.String(), Code: -1, TimedOut: true, Timeout: timeout}
	}
	if err != nil {
		return stdout.Bytes(), stderr.String(), &Error{Args: args, Stderr: stderr.String(), Code: code, Timeout: timeout, Err: err}
	}
	return stdout.Bytes(), stderr.String(), nil
}

// parsed is args as wt runs them to read the answer: a log or show without
// signature checks, which log.showSignature would print into its output.
func parsed(args []string) []string {
	if !slices.Contains(args, "log") && !slices.Contains(args, "show") {
		return args
	}
	return append([]string{"-c", "log.showSignature=false"}, args...)
}

// Answer reads an exit status that is an answer rather than a failure, such
// as merge-base --is-ancestor's 1 for "no". It returns 0 for a nil err, the
// status for a git that exited with one of answers, and err itself otherwise.
func Answer(err error, answers ...int) (int, error) {
	if err == nil {
		return 0, nil
	}
	var gerr *Error
	if errors.As(err, &gerr) && gerr.Code >= 0 && slices.Contains(answers, gerr.Code) {
		return gerr.Code, nil
	}
	return 0, err
}
