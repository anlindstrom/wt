package git

import (
	"time"

	"golang.org/x/sys/unix"
)

// exitCheck is how often waitExited asks the process table whether pid has
// exited.
const exitCheck = 100 * time.Millisecond

// szomb is SZOMB from <sys/proc.h>: exited and not yet reaped.
const szomb = 5

// waitExited blocks until the process pid has exited, without reaping it, and
// leaves the zombie to Wait. kqueue's NOTE_EXIT reports the exit, but has gone
// missing on macOS (#329), so the process table is checked every exitCheck too.
func waitExited(pid int) {
	kq, err := unix.Kqueue()
	if err != nil {
		return
	}
	defer func() { _ = unix.Close(kq) }()
	var ev unix.Kevent_t
	unix.SetKevent(&ev, pid, unix.EVFILT_PROC, unix.EV_ADD|unix.EV_ONESHOT)
	ev.Fflags = unix.NOTE_EXIT
	// With no room for events the registration does not wait; it fails with
	// ESRCH once the process has exited.
	for {
		_, err := unix.Kevent(kq, []unix.Kevent_t{ev}, nil, nil)
		if err == nil {
			break
		}
		if err != unix.EINTR {
			return
		}
	}
	out := make([]unix.Kevent_t, 1)
	timeout := unix.NsecToTimespec(exitCheck.Nanoseconds())
	for {
		n, err := unix.Kevent(kq, nil, out, &timeout)
		if n > 0 {
			return
		}
		if err != nil && err != unix.EINTR {
			return
		}
		if exited(pid) {
			return
		}
	}
}

// exited reports whether pid is a zombie, or the process table no longer
// answers for it.
func exited(pid int) bool {
	info, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	return err != nil || info.Proc.P_stat == szomb
}
