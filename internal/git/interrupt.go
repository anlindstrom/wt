package git

import "time"

// CleanupTimeout is the most any command gets once the process is interrupted.
// A variable for the tests that wait it out.
var CleanupTimeout = 30 * time.Second

// Interrupt is for a signal's handler that is about to exit the process. It
// kills every command RunBounded is waiting on and reports how many it
// signalled. The callers of those commands park: they never return. So does,
// from here on, whoever starts a command that Writes. Reads go on. The handler's own git that writes sets
// Opts.AfterInterrupt; what it writes without a command needs nothing.
func Interrupt() int {
	groups.Lock()
	groups.interrupted = true
	groups.Unlock()
	return killRunning()
}

// killRunning ends every command running, SIGTERM and after TermGrace SIGKILL,
// and reports how many it signalled. It does not return before a command being
// started meanwhile is registered and has had the same.
func killRunning() int {
	pids, starting := listed()
	late := make(chan int, len(starting))
	for _, c := range starting {
		go func() {
			<-c.registered
			if c.signalled == 0 {
				late <- 0
				return
			}
			killAfter([]int{c.signalled}, TermGrace, signalRegistered)
			late <- 1
		}()
	}
	n := stopGroups(pids, TermGrace, signalRegistered)
	for range starting {
		n += <-late
	}
	return n
}

// listed is the process groups registered right now and the commands being
// started, marked to be signalled, and once the process is interrupted to park
// their callers.
func listed() (pids []int, starting []*startingCommand) {
	groups.Lock()
	defer groups.Unlock()
	for pid := range groups.pids {
		pids = append(pids, pid)
		if groups.interrupted {
			groups.parked[pid] = true
		}
	}
	for c := range groups.starting {
		starting = append(starting, c)
		c.marked = true
	}
	return pids, starting
}

// parkAfterInterrupt parks its caller for good once the process is
// interrupted. The caller holds groups, which a parked one lets go of.
func parkAfterInterrupt() {
	if groups.interrupted {
		groups.Unlock()
		select {}
	}
}

func interrupted() bool {
	groups.Lock()
	defer groups.Unlock()
	return groups.interrupted
}

// bounded is the deadline a command starting now runs under, given the one
// its caller asked for; zero or less is none.
func bounded(timeout time.Duration) time.Duration {
	if interrupted() && (timeout <= 0 || timeout > CleanupTimeout) {
		return CleanupTimeout
	}
	return timeout
}
