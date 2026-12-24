package git

import (
	"errors"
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

	"github.com/anlindstrom/wt/internal/gittest"
)

func TestExecReturnsStdoutUntrimmedAndReadsStdin(t *testing.T) {
	out, err := Exec(Opts{Dir: t.TempDir(), Stdin: strings.NewReader("hello\n")}, "hash-object", "--stdin")
	if err != nil {
		t.Fatal(err)
	}
	if got, want := string(out), "ce013625030ba8dba906f756967f9e9ca394464a\n"; got != want {
		t.Fatalf("out %q, want %q", got, want)
	}
}

// An inherited key must not win over the one a caller sets.
func TestExecSetsEnvOverTheInheritedEntry(t *testing.T) {
	dir := newRepo(t)
	t.Setenv("WT_TEST_VALUE", "inherited")
	out, err := Exec(Opts{Dir: dir, Env: []string{"WT_TEST_VALUE=ours"}}, "-c", "alias.print-value=!printenv WT_TEST_VALUE", "print-value")
	if err != nil {
		t.Fatal(err)
	}
	if got := string(out); got != "ours\n" {
		t.Fatalf("WT_TEST_VALUE %q, want ours", got)
	}
	t.Setenv("GIT_INDEX_FILE", "/inherited")
	n := 0
	for _, kv := range Environ("GIT_INDEX_FILE=/ours") {
		if strings.HasPrefix(kv, "GIT_INDEX_FILE=") {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("Environ kept %d GIT_INDEX_FILE entries, want 1", n)
	}
}

func TestExecErrorCarriesStderrAndTheExitStatus(t *testing.T) {
	dir := newRepo(t)
	_, err := Exec(Opts{Dir: dir}, "rev-parse", "--verify", "nope")
	var gerr *Error
	if !errors.As(err, &gerr) {
		t.Fatalf("err %T %v, want *Error", err, err)
	}
	if gerr.Code != 128 || gerr.TimedOut || strings.Join(gerr.Args, " ") != "rev-parse --verify nope" {
		t.Fatalf("error %+v", gerr)
	}
	if got, want := err.Error(), "fatal: Needed a single revision"; got != want {
		t.Fatalf("text %q, want %q", got, want)
	}

	_, err = Exec(Opts{Dir: dir}, "-c", "alias.fail=!exit 3", "fail")
	if got, want := err.Error(), "git -c alias.fail=!exit 3 fail: exit 3"; got != want {
		t.Fatalf("silent failure %q, want %q", got, want)
	}
}

func TestExecReportsADeadlineAndKillsWhatGitForked(t *testing.T) {
	dir := newRepo(t)
	start := time.Now()
	out, err := Exec(Opts{Dir: dir, Timeout: 100 * time.Millisecond}, "-c", "alias.slow=!sleep 5", "slow")
	var gerr *Error
	if !errors.As(err, &gerr) || !gerr.TimedOut || gerr.Code != -1 || out != nil {
		t.Fatalf("out %q err %v", out, err)
	}
	if got, want := err.Error(), "git -c alias.slow=!sleep 5 slow: timed out after 100ms"; got != want {
		t.Fatalf("text %q, want %q", got, want)
	}
	if elapsed := time.Since(start); elapsed > 4*time.Second {
		t.Fatalf("waited %s: the deadline did not take the forked child down", elapsed)
	}
}

// What a failed git says is printed: the credentials of an address in it and
// what steers a terminal are gone, whichever way git failed. The raw words
// stay on the Error, for wt to judge.
func TestAnErrorShowsNoCredentialsAndNoEscapes(t *testing.T) {
	const token = "sEcReT"
	dir, url := newRepo(t), "https://me:"+token+"@host.example/x.git"
	for name, c := range map[string]struct {
		opts Opts
		args []string
		want string
	}{
		"it said nothing": {Opts{}, []string{"-c", "alias.fail=!exit 3 #", "fail", url}, "https://host.example/x.git: exit 3"},
		"it timed out":    {Opts{Timeout: 100 * time.Millisecond}, []string{"-c", "alias.slow=!sleep 5 #", "slow", url}, "https://host.example/x.git: timed out"},
		"it named the address": {Opts{}, []string{"-c", `alias.say=!printf '\033[2Jno %s' "$1" >&2; exit 1 #`, "say", url},
			"[2Jno https://host.example/x.git"},
	} {
		t.Run(name, func(t *testing.T) {
			c.opts.Dir = dir
			_, err := Exec(c.opts, c.args...)
			var gerr *Error
			if !errors.As(err, &gerr) || !slices.Contains(gerr.Args, url) {
				t.Fatalf("err %v, want an *Error with git's arguments as they were", err)
			}
			if got := err.Error(); !strings.Contains(got, c.want) || strings.Contains(got, token) || strings.Contains(got, "\x1b") {
				t.Errorf("text %q, want %q in it and neither the token nor an escape", got, c.want)
			}
		})
	}
}

func TestAnswerTellsAnAnswerFromAFailure(t *testing.T) {
	dir := newRepo(t)
	if _, err := Exec(Opts{Dir: dir}, "commit", "-q", "--allow-empty", "-m", "second"); err != nil {
		t.Fatal(err)
	}
	_, err := Exec(Opts{Dir: dir}, "merge-base", "--is-ancestor", "HEAD", "HEAD~1")
	if code, err := Answer(err, 1); code != 1 || err != nil {
		t.Fatalf("exit 1 allowed: %d, %v", code, err)
	}
	if code, err := Answer(nil, 1); code != 0 || err != nil {
		t.Fatalf("success: %d, %v", code, err)
	}
	_, err = Exec(Opts{Dir: dir}, "cat-file", "-p", "notacommit")
	if _, got := Answer(err, 1); got != err { //nolint:errorlint // Answer hands back err itself, not a wrap of it
		t.Fatalf("exit 128 is not an answer: %v", got)
	}
	if _, got := Answer(&Error{Code: -1, TimedOut: true}, -1); got == nil {
		t.Fatal("a git with no exit status gave no answer")
	}
}

func TestRunBoundedReportsTheExitCode(t *testing.T) {
	timedOut, code, err := RunBounded(time.Minute, exec.Command("sh", "-c", "exit 3"))
	if timedOut || code != 3 || err == nil {
		t.Fatalf("timedOut %v code %d err %v", timedOut, code, err)
	}
	timedOut, code, err = RunBounded(time.Minute, exec.Command("wt-no-such-command"))
	if timedOut || code != -1 || err == nil {
		t.Fatalf("never started: timedOut %v code %d err %v", timedOut, code, err)
	}
}

// The shell's sleep is a child holding stdout, so only a kill of the whole
// group returns in time.
func TestRunBoundedKillsTheGroupAtTheDeadline(t *testing.T) {
	cmd := exec.Command("sh", "-c", "sleep 30; echo done")
	var out strings.Builder
	cmd.Stdout = &out
	start := time.Now()
	timedOut, _, _ := RunBounded(200*time.Millisecond, cmd)
	if !timedOut {
		t.Fatal("the deadline did not fire")
	}
	if elapsed := time.Since(start); elapsed > 200*time.Millisecond+WaitDelay+time.Second {
		t.Fatalf("took %s: the group was not killed", elapsed)
	}
}

// A command cut off at its deadline gets the SIGTERM and the grace a
// signalled one gets, before anything harder: a git removes its lock files
// on the way out.
func TestRunBoundedLetsACommandCleanUpAtTheDeadline(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "cleaned-up")
	cmd := exec.Command("sh", "-c", "trap 'touch \"$0\"; exit 0' TERM; sleep 30 & wait $!", marker)
	if timedOut, _, _ := RunBounded(2*time.Second, cmd); !timedOut {
		t.Fatal("the deadline did not fire")
	}
	if _, err := os.Stat(marker); err != nil {
		t.Fatalf("the command was not given the chance to clean up: %v", err)
	}
}

// What a command forked and left ignoring SIGTERM is killed once the grace
// has passed, though the command itself went at once: the deadline leaves
// nothing of the group running.
func TestRunBoundedKillsWhatOutlivesTheDeadlinesSIGTERM(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "child.pid")
	cmd := exec.Command("sh", "-c",
		`sh -c 'trap "" TERM; echo $$ > "$0"; while :; do sleep 1; done' "$0" >/dev/null 2>&1 & `+
			`while [ ! -s "$0" ]; do sleep 0.05; done; sleep 30`, pidFile)
	if timedOut, _, _ := RunBounded(2*time.Second, cmd); !timedOut {
		t.Fatal("the deadline did not fire")
	}
	raw, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatal(err)
	}
	child, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil {
		t.Fatalf("child pid %q: %v", raw, err)
	}
	t.Cleanup(func() { _ = syscall.Kill(child, syscall.SIGKILL) })
	for deadline := time.Now().Add(2 * time.Second); syscall.Kill(child, 0) == nil; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("pid %d, which ignores SIGTERM, outlived the deadline", child)
		}
	}
}

func TestKillRunningTakesDownABoundedCommand(t *testing.T) {
	killRunningTakesDown(t, 1)
}

// Several commands waited on at once, as the sync overview runs them, are
// all registered and all killed by the one call.
func TestKillRunningTakesDownEveryBoundedCommand(t *testing.T) {
	killRunningTakesDown(t, 3)
}

func killRunningTakesDown(t *testing.T, n int) {
	t.Helper()
	done := make(chan error, n)
	for range n {
		go func() {
			_, _, err := RunBounded(time.Minute, exec.Command("sleep", "30"))
			done <- err
		}()
	}
	waitRegistered(t, n)
	if killed := killRunning(); killed < n {
		t.Fatalf("killRunning signalled %d groups, want %d", killed, n)
	}
	for range n {
		select {
		case err := <-done:
			if err == nil {
				t.Fatal("a killed command must report an error")
			}
		case <-time.After(10 * time.Second):
			t.Fatal("a command outlived the kill")
		}
	}
}

// waitRegistered blocks until n process groups are registered.
func waitRegistered(t *testing.T, n int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		groups.Lock()
		registered := len(groups.pids)
		groups.Unlock()
		if registered >= n {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("RunBounded registered %d process groups, want %d", registered, n)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// An interrupt that arrives while a command is starting signals what already
// runs without waiting for that start, and signals the starting one as soon
// as it is registered, parking its caller like any other.
func TestInterruptSignalsACommandThatIsStarting(t *testing.T) {
	// In its own process: an interrupt parks every later change of its process.
	if gittest.OwnProcess(t) {
		return
	}
	held := exec.Command("sleep", "30")
	before := gittest.Parked()
	if n := interruptDuringStart(t, held); n != 2 {
		t.Fatalf("Interrupt signalled %d groups, want the running one and the starting one", n)
	}
	gittest.WaitParked(t, before, 2)
	if err := syscall.Kill(held.Process.Pid, 0); err == nil {
		t.Fatal("the command that was starting outlived the interrupt")
	}
}

// A start that fails under an interrupt must not hand the failure to its
// caller, which would act on it while the handler cleans up.
func TestInterruptParksTheCallerOfAStartThatFails(t *testing.T) {
	// In its own process: an interrupt parks every later change of its process.
	if gittest.OwnProcess(t) {
		return
	}
	before := gittest.Parked()
	if n := interruptDuringStart(t, exec.Command("wt-no-such-command")); n != 1 {
		t.Fatalf("Interrupt signalled %d groups, want the running one alone", n)
	}
	gittest.WaitParked(t, before, 2)
}

// interruptDuringStart calls Interrupt while held is between its start and
// its registration, with another command already running. It releases the
// start once that command's caller has parked, and returns how many groups
// Interrupt signalled.
func interruptDuringStart(t *testing.T, held *exec.Cmd) int {
	t.Helper()
	starting, release := make(chan struct{}), make(chan struct{})
	releaseStart := sync.OnceFunc(func() { close(release) })
	var interrupt chan struct{}
	hooked := false
	t.Cleanup(func() {
		releaseStart()
		if interrupt != nil {
			select {
			case <-interrupt:
			case <-time.After(10 * time.Second):
				t.Error("Interrupt is still running")
			}
		}
		killRunning()
		if hooked {
			beforeTrack = nil
		}
	})

	before := gittest.Parked()
	running := exec.Command("sleep", "30")
	go func() { _, _, _ = RunBounded(time.Minute, running) }()
	waitRegistered(t, 1)

	beforeTrack, hooked = func() {
		close(starting)
		<-release
	}, true
	returned := make(chan struct{})
	go func() {
		_, _, _ = RunBounded(time.Minute, held)
		close(returned)
	}()
	select {
	case <-starting:
	case <-returned:
		t.Fatal("the command returned before its start was held")
	}

	var signalled int
	interrupt = make(chan struct{})
	go func(done chan<- struct{}) {
		signalled = Interrupt()
		close(done)
	}(interrupt)
	gittest.WaitParked(t, before, 1)
	if signalRegistered(running.Process.Pid, 0) {
		t.Fatal("the running command is still registered")
	}
	releaseStart()
	select {
	case <-interrupt:
	case <-time.After(10 * time.Second):
		t.Fatal("Interrupt did not return after the start was released")
	}
	return signalled
}

// A command that handles SIGTERM gets to finish its cleanup before anything
// harder arrives: a git fetch removes its lock files that way.
func TestKillRunningLetsACommandCleanUpOnSIGTERM(t *testing.T) {
	dir := t.TempDir()
	marker, ready := filepath.Join(dir, "cleaned-up"), filepath.Join(dir, "ready")
	// The shell says when its trap is in place: a SIGTERM before that ends it
	// the default way, with nothing to show for it.
	cmd := exec.Command("sh", "-c", "trap 'touch \"$0\"; exit 0' TERM; touch \"$1\"; sleep 30 & wait $!", marker, ready)
	done := make(chan struct{})
	go func() {
		_, _, _ = RunBounded(time.Minute, cmd)
		close(done)
	}()
	waitRegistered(t, 1)
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		if _, err := os.Stat(ready); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the shell never installed its trap")
		}
	}
	killRunning()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("the command outlived the kill")
	}
	if _, err := os.Stat(marker); err != nil {
		t.Fatalf("the command was not given the chance to clean up: %v", err)
	}
}

// One that ignores SIGTERM is killed once the grace has passed, so Ctrl-C
// stays snappy.
func TestKillRunningKillsWhatIgnoresSIGTERMAfterTheGrace(t *testing.T) {
	cmd := exec.Command("sh", "-c", "trap '' TERM; while :; do sleep 1; done")
	done := make(chan struct{})
	go func() {
		_, _, _ = RunBounded(time.Minute, cmd)
		close(done)
	}()
	waitRegistered(t, 1)
	start := time.Now()
	killRunning()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("the command outlived the kill")
	}
	if elapsed := time.Since(start); elapsed > TermGrace+WaitDelay+time.Second {
		t.Fatalf("took %s: the group was not killed after the grace", elapsed)
	}
}

// A signal handler that exits the process must not race the goroutine whose
// git it killed: that goroutine would go on to report a failure, drop a lock
// or start another git during the grace. Interrupt marks the groups it
// signals, and the RunBounded waiting on each parks once it is reaped.
func TestInterruptParksTheCallerOfAKilledCommand(t *testing.T) {
	// In its own process: an interrupt parks every later change of its process.
	if gittest.OwnProcess(t) {
		return
	}
	cmd := exec.Command("sleep", "30")
	returned := make(chan struct{})
	go func() {
		_, _, _ = RunBounded(time.Minute, cmd)
		close(returned)
	}()
	waitRegistered(t, 1)
	before := gittest.Parked()
	if n := Interrupt(); n != 1 {
		t.Fatalf("Interrupt signalled %d groups, want 1", n)
	}
	if signalRegistered(cmd.Process.Pid, 0) {
		t.Fatal("the group is still registered after the grace")
	}
	gittest.WaitParked(t, before, 1)
	select {
	case <-returned:
		t.Fatal("RunBounded returned after an interrupt")
	default:
	}
}

// NeverSign's config goes on top of whatever stack a launcher left.
func TestUnsignedConfigAppendsToTheConfigStack(t *testing.T) {
	t.Parallel()
	launched := map[string]string{"GIT_CONFIG_COUNT": "1", "GIT_CONFIG_KEY_0": "user.name", "GIT_CONFIG_VALUE_0": "T"}
	got := unsignedConfig(func(k string) string { return launched[k] })
	want := []string{"GIT_CONFIG_KEY_1=commit.gpgsign", "GIT_CONFIG_VALUE_1=false", "GIT_CONFIG_COUNT=2"}
	if !slices.Equal(got, want) {
		t.Fatalf("stack %q, want %q", got, want)
	}
	if got := unsignedConfig(func(string) string { return "" }); !slices.Equal(got, []string{"GIT_CONFIG_KEY_0=commit.gpgsign", "GIT_CONFIG_VALUE_0=false", "GIT_CONFIG_COUNT=1"}) {
		t.Fatalf("empty stack %q", got)
	}
}

// A signal handler's own git starts after the interrupt, and runs under
// CleanupTimeout, whatever deadline its caller named.
func TestAnInterruptCutsOffTheHandlersGitAtCleanupTimeout(t *testing.T) {
	// In its own process: an interrupt parks every later change of its process.
	if gittest.OwnProcess(t) {
		return
	}
	was := CleanupTimeout
	CleanupTimeout = 100 * time.Millisecond
	t.Cleanup(func() { CleanupTimeout = was })
	Interrupt()
	if timedOut, _, _ := run(exec.Command("sleep", "30"), runOpts{afterInterrupt: true}); !timedOut {
		t.Error("a command with no deadline of its own ran to its end")
	}
	_, err := Exec(Opts{Dir: t.TempDir(), AfterInterrupt: true}, "-c", "alias.wait=!sleep 30", "wait")
	var gerr *Error
	if !errors.As(err, &gerr) || !gerr.TimedOut || gerr.Timeout != CleanupTimeout {
		t.Errorf("a git under GitTimeout: %v, want it cut off after %s", err, CleanupTimeout)
	}
}
