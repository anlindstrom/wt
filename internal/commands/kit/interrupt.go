package kit

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/anlindstrom/wt/internal/git"
	"github.com/anlindstrom/wt/internal/runlog"
)

// InterruptStatus is what a shell expects from a command a signal ended.
const InterruptStatus = 130

// An Interrupt is what a signal does inside one watch once every process
// group has been killed: it puts away what the run still has open and says
// on w how to get back what it left half done. It returns the work it caught
// in flight, "" for none. A nil Interrupt has nothing to put away and says
// "interrupted"; syncrun.WatchSignals is the one a run that rebases passes.
type Interrupt func(w io.Writer) (inFlight string)

// hangupIgnored is whether wt was started with SIGHUP ignored, as nohup
// starts it. Read once, before any Notify: Notify takes a signal out of the
// ignored set, and signal.Ignored answers false from then on.
var hangupIgnored = signal.Ignored(syscall.SIGHUP)

// EndingSignals are the signals that end a command: Ctrl-C, SIGTERM, and a
// hangup unless wt was started to outlive one.
func EndingSignals() []os.Signal {
	if hangupIgnored {
		return []os.Signal{os.Interrupt, syscall.SIGTERM}
	}
	return []os.Signal{os.Interrupt, syscall.SIGTERM, syscall.SIGHUP}
}

// WatchSignals handles EndingSignals for the length of one command,
// exiting 128+signal after on has cleaned up. The returned function stops
// the handler and must be deferred: a signal after the command has finished
// is the shell's business, not wt's.
//
// Watches nest: a bulk run watches for its whole length and each
// repository's rebase watches again inside it. One handler serves the
// process and acts on the innermost watch only, which is the one that knows
// the rebase in flight.
func WatchSignals(w io.Writer, on Interrupt) func() {
	f := &watchFrame{w: w, on: on}
	watchMu.Lock()
	watchStack = append(watchStack, f)
	if len(watchStack) == 1 {
		watchCh = make(chan os.Signal, 1)
		watchDone, watchFinished = make(chan struct{}), make(chan struct{})
		signal.Notify(watchCh, EndingSignals()...)
		go handleSignals(watchCh, watchDone, watchFinished)
	}
	watchMu.Unlock()
	return func() {
		watchMu.Lock()
		watchStack = without(watchStack, f)
		var finished chan struct{}
		if len(watchStack) == 0 && watchCh != nil {
			signal.Stop(watchCh)
			close(watchDone)
			finished = watchFinished
			watchCh, watchDone, watchFinished = nil, nil, nil
		}
		watchMu.Unlock()
		// The handler acts on a signal that came in before the stop, and
		// the command must not return, and exit 0, before it has. Waited
		// for outside the lock, which the handler takes.
		if finished != nil {
			<-finished
		}
	}
}

// watchFrame is one WatchSignals call still in force.
type watchFrame struct {
	w  io.Writer
	on Interrupt
}

var (
	watchMu    sync.Mutex
	watchStack []*watchFrame
	watchCh    chan os.Signal
	watchDone  chan struct{}
	// watchFinished is closed once the handler has returned: never, when
	// it acted on a signal, since that exits.
	watchFinished chan struct{}
)

// beforeHandle runs as the handler starts, before it waits for anything.
// Tests set it to hold the handler until the teardown has begun.
var beforeHandle func(done <-chan struct{})

func handleSignals(ch <-chan os.Signal, done <-chan struct{}, finished chan<- struct{}) {
	defer close(finished)
	if beforeHandle != nil {
		beforeHandle(done)
	}
	select {
	case sig := <-ch:
		watchMu.Lock()
		if len(watchStack) == 0 {
			// The last watch ended as the signal came in.
			watchMu.Unlock()
			exitLate(sig)
			return
		}
		f := watchStack[len(watchStack)-1]
		watchMu.Unlock()
		EndOn(sig, ch, f.w, f.on)
	case <-done:
		// The last watch stopped notifications before it closed done, so a
		// signal that came in before that is in ch now, and select may have
		// picked done over it.
		select {
		case sig := <-ch:
			exitLate(sig)
		default:
		}
	}
}

// EndOn ends the process for the signal sig, 128+signal, once on has cleaned
// up. It is what WatchSignals does at a signal, and what a command that watches
// for signals itself calls. A signal that comes in on next meanwhile ends a
// cleanup that is stuck.
func EndOn(sig os.Signal, next <-chan os.Signal, w io.Writer, on Interrupt) {
	go exitIfStuck(sig, next)
	var said bytes.Buffer
	inFlight := interrupt(io.MultiWriter(w, &said), on)
	// A --json run owes its one object even now: the participants
	// so far, the one in flight, and the way back that was printed.
	if j := CurrentInterruptJournal(); j != nil {
		j.Interrupted(inFlight, strings.TrimSpace(said.String()))
	}
	// The run's log is complete now: everything the interrupt callback
	// printed is in it, and the end file says how the run ended.
	runlog.EndActiveForExit(exitStatus(sig))
	os.Exit(exitStatus(sig))
}

func exitStatus(sig os.Signal) int { return 128 + int(sig.(syscall.Signal)) }

// endGrace is how long a stuck cleanup's end waits for the --json object and
// the run log's end file.
const endGrace = time.Second

// exitIfStuck ends the process while the cleanup for the signal sig is still
// going, at the next signal or after twice what one git of the cleanup may
// take: a cleanup stuck on a git, or behind a writer nobody reads, must not
// need SIGKILL. A --json run is still owed its one object, and the log its end
// file: each is tried for endGrace and no longer, since what it needs may be
// what the cleanup is stuck behind. The object goes out without the work in
// flight or the way back, which the stuck cleanup never got to say; a journal
// writes once, so the handler adds no second one.
func exitIfStuck(sig os.Signal, next <-chan os.Signal) {
	select {
	case sig = <-next:
	case <-time.After(2 * git.CleanupTimeout):
	}
	code := exitStatus(sig)
	var last sync.WaitGroup
	last.Go(func() {
		if j := CurrentInterruptJournal(); j != nil {
			j.Interrupted("", "")
		}
	})
	last.Go(func() { runlog.EndActiveForExit(code) })
	ended := make(chan struct{})
	go func() {
		last.Wait()
		close(ended)
	}()
	select {
	case <-ended:
	case <-time.After(endGrace):
	}
	os.Exit(code)
}

// interrupt cleans up what a signal caught mid-flight: it stops the run and
// every process group it still has (a git, a script, a deferred step, claude
// agents), then leaves the rest to on. Everything is best effort; the process
// exits straight after.
func interrupt(w io.Writer, on Interrupt) (inFlight string) {
	// The run stops first: nothing may still be writing to a worktree whose
	// lock on is about to drop, or to a temporary index it is about to remove.
	git.Interrupt()
	if on == nil {
		fmt.Fprintln(w, "\ninterrupted")
		return ""
	}
	return on(w)
}

// exitLate ends the process for a signal that came in as the last watch
// ended, as a handled one would: 128+signal. The command's own cleanup has
// run by then, so there is nothing left to clean up or say. Sending the
// signal back to the process instead would race the command's exit, and
// does nothing at all where the shell started wt with it ignored.
var exitLate = func(sig os.Signal) { os.Exit(exitStatus(sig)) }

// without is stack less the frame e, wherever it sits: a watch normally ends
// innermost first, but one that does not must not take another with it.
func without[T comparable](stack []T, e T) []T {
	for i := len(stack) - 1; i >= 0; i-- {
		if stack[i] == e {
			return append(stack[:i:i], stack[i+1:]...)
		}
	}
	return stack
}

// interruptJournals are the journals a signal could finish, innermost last:
// a --json run under way sets one, and WatchSignals hands the innermost the
// worktree in flight and the recovery it printed.
var (
	interruptMu       sync.Mutex
	interruptJournals []*journalFrame
)

// journalFrame is one SetInterruptJournal call still in force. It is a
// pointer so that the same journal set twice is still two frames.
type journalFrame struct{ j Interruptible }

// Interruptible is a journal a signal can finish, such as syncrun.RunJournal or retire.SweepJournal.
type Interruptible interface {
	Interrupted(inFlight, recovery string)
}

// SetInterruptJournal makes j the journal a signal finishes, and returns
// the func that hands that back to the journal set before it, if any.
func SetInterruptJournal(j Interruptible) func() {
	f := &journalFrame{j: j}
	interruptMu.Lock()
	interruptJournals = append(interruptJournals, f)
	interruptMu.Unlock()
	return func() {
		interruptMu.Lock()
		interruptJournals = without(interruptJournals, f)
		interruptMu.Unlock()
	}
}

// CurrentInterruptJournal is the journal a signal would finish now, if any.
func CurrentInterruptJournal() Interruptible {
	interruptMu.Lock()
	defer interruptMu.Unlock()
	if len(interruptJournals) == 0 {
		return nil
	}
	return interruptJournals[len(interruptJournals)-1].j
}

// WatchJournal makes a handled signal (EndingSignals), until the returned function
// is called, stop every git and script still running with its process group,
// have j write its object with the step in flight caught, and exit
// 128+signal.
func WatchJournal(j Interruptible, w io.Writer) func() {
	unset := SetInterruptJournal(j)
	stop := WatchSignals(w, nil)
	return func() {
		stop()
		unset()
	}
}
