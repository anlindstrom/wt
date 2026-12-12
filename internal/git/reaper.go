package git

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"strconv"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// The reaper stops what wt started when wt itself is killed in a way it
// cannot handle. RunBounded gives every command a process group of its own,
// which its deadline and a handled signal kill as a whole; SIGKILL leaves
// those groups running, writing into a worktree nobody is watching. So the
// first writing command wt starts also starts one reaper: wt's own binary,
// named "wt reaper", in a process group of its own, reading the other end of
// a pipe. wt tells it "+<pgid>" as each writing command starts and
// "-<pgid>" once it has exited but before it is reaped, so an id the reaper
// holds is never free for another group. When wt is gone however it went —
// its end of the pipe closes, or its parent changes — the reaper kills the
// groups still listed and exits.
//
// It holds none of wt's stdio, so a `wt … | jq` pipeline ends when wt does.
// A command started and killed before wt has told the reaper escapes it.

const (
	reaperName = "wt reaper"
	reaperEnv  = "WT_REAPER=1"
	// drainGrace is how long the reaper, finding wt gone with the pipe still
	// open, waits for the list wt wrote before acting on it.
	drainGrace = 500 * time.Millisecond
)

// parentGone, when set, is called as reap finds its parent gone, before it
// gives the pipe drainGrace: how a test knows what it writes next arrives
// after that.
var parentGone func()

var reaper = struct {
	sync.Mutex
	// exe is wt's binary, set by UseReaper; empty means no reaper.
	exe string
	// w is the pipe to the running reaper; nil before it starts, or when it
	// could not be started or stopped listening.
	w       io.Writer
	started bool
}{}

// UseReaper lets the first writing command RunBounded starts also start a
// reaper from exe, wt's own binary. Without it — as in tests — there is none.
func UseReaper(exe string) {
	reaper.Lock()
	reaper.exe = exe
	reaper.Unlock()
}

// IsReaper is whether this process was started as the reaper.
func IsReaper() bool {
	return len(os.Args) == 1 && os.Args[0] == reaperName && os.Getenv("WT_REAPER") == "1"
}

// Reap is the reaper's whole life: read wt's list from stdin until wt is
// gone, then kill what is left on it.
func Reap() {
	closeInherited()
	signal.Ignore(syscall.SIGHUP, syscall.SIGINT, syscall.SIGPIPE)
	reap(os.Stdin, os.Getppid())
}

// closeInherited closes every descriptor above stderr that wt's own parent
// passed down — a caller's pipe on fd 3, say — so the reaper never keeps a
// pipeline open after wt is gone. Go opens its own descriptors
// close-on-exec, so one without that flag was inherited.
func closeInherited() {
	for fd := 3; fd < 1024; fd++ {
		if flags, err := unix.FcntlInt(uintptr(fd), unix.F_GETFD, 0); err == nil && flags&unix.FD_CLOEXEC == 0 {
			_ = unix.Close(fd)
		}
	}
}

// reap reads "+pgid" and "-pgid" lines from in until it ends, or until the
// process's parent is no longer parent (0: do not watch) and what was
// written before has been read, then sends every
// group still listed SIGTERM, waits up to TermGrace, and sends SIGKILL to
// what remains. A group that no longer exists is not signalled.
func reap(in io.Reader, parent int) {
	var mu sync.Mutex
	listed := map[int]bool{}
	gone := make(chan struct{})
	go func() {
		sc := bufio.NewScanner(in)
		for sc.Scan() {
			line := sc.Text()
			if len(line) < 2 {
				continue
			}
			pgid, err := strconv.Atoi(line[1:])
			if err != nil || pgid <= 1 {
				continue
			}
			mu.Lock()
			if line[0] == '+' {
				listed[pgid] = true
			} else {
				delete(listed, pgid)
			}
			mu.Unlock()
		}
		close(gone)
	}()
	tick := time.NewTicker(250 * time.Millisecond)
	defer tick.Stop()
wait:
	for {
		select {
		case <-gone:
			break wait
		case <-tick.C:
			if parent != 0 && os.Getppid() != parent {
				if parentGone != nil {
					parentGone()
				}
				// wt is gone, so all it wrote is in the pipe: give the
				// reader a moment to take it, in case something else holds
				// the pipe open and it never ends.
				select {
				case <-gone:
				case <-time.After(drainGrace):
				}
				break wait
			}
		}
	}
	mu.Lock()
	var left []int
	for pgid := range listed {
		if syscall.Kill(-pgid, 0) == nil {
			left = append(left, pgid)
		}
	}
	mu.Unlock()
	stopGroups(left, TermGrace, func(pgid int, sig syscall.Signal) bool { return syscall.Kill(-pgid, sig) == nil })
}

// tellReaper puts the group pgid on the reaper's list (sign '+') or takes
// it off ('-'), starting the reaper first if none runs yet. Best effort: a
// reaper that cannot be started or reached is given up on.
func tellReaper(sign byte, pgid int) bool {
	reaper.Lock()
	defer reaper.Unlock()
	if reaper.w == nil && !reaper.started && reaper.exe != "" && sign == '+' {
		reaper.started = true
		reaper.w = startReaper(reaper.exe)
	}
	if reaper.w == nil {
		return false
	}
	if _, err := fmt.Fprintf(reaper.w, "%c%d\n", sign, pgid); err != nil {
		reaper.w = nil
		return false
	}
	return true
}

// startReaper starts exe as the reaper and returns the pipe to it, nil if it
// did not start. wt's end of the pipe is close-on-exec, as every descriptor
// Go opens is, so no other child holds it open after wt is gone. The reaper
// is never waited for: it outlives wt by design, and exits on its own.
func startReaper(exe string) io.Writer {
	r, w, err := os.Pipe()
	if err != nil {
		return nil
	}
	defer func() { _ = r.Close() }()
	cmd := &exec.Cmd{Path: exe, Args: []string{reaperName}, Stdin: r, Env: Environ(reaperEnv),
		SysProcAttr: &syscall.SysProcAttr{Setpgid: true}}
	if err := cmd.Start(); err != nil {
		_ = w.Close()
		return nil
	}
	return w
}

// setReaperWriter makes w the reaper's pipe, for a test; the returned
// function puts back what was there.
func setReaperWriter(w io.Writer) func() {
	reaper.Lock()
	prev, prevStarted := reaper.w, reaper.started
	reaper.w, reaper.started = w, true
	reaper.Unlock()
	return func() {
		reaper.Lock()
		reaper.w, reaper.started = prev, prevStarted
		reaper.Unlock()
	}
}
