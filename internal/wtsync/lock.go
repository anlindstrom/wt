package wtsync

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/anlindstrom/wt/internal/git"
)

// LockName is the file a run holds in the worktree's own git dir
// (.git/worktrees/<name>/), so a second run, or the watcher, sees it.
const LockName = "wt-sync.lock"

// LockExpiry is how long a lock is believed while its process is gone. A run
// that died without releasing must not block its worktree forever. A lock
// whose process still runs never expires (see LockLive): a long fold holds
// its worktree for as long as it runs.
const LockExpiry = 30 * time.Minute

// Lock is a held or observed lock.
type Lock struct {
	Path    string
	PID     int
	Started time.Time
	Owner   string
	// By is what took the lock, and Host the machine it ran on, which a sync
	// run does not record.
	By   LockBy
	Host string
	// Undated is a lock file that does not say when it was taken: Started is
	// then when the file was last written.
	Undated bool
	// kept is set by Keep and read by Release, both under held's mutex. A
	// kept lock is the run's deliberate leftover, so Release must leave the
	// file alone however the caller reaches it — a deferred release two
	// call frames up included.
	kept bool
}

// LockBy is what took a lock, as its file records it.
type LockBy string

// The takers a lock can record; a sync run records none.
const (
	LockByRun     LockBy = ""
	LockByFixup   LockBy = "fixup"
	LockByRemoval LockBy = "remove"
	LockByMigrate LockBy = "migrate"
)

// SyncRun is whether b is a wt sync verb.
func (b LockBy) SyncRun() bool { return b == LockByRun || b == LockByFixup }

// Command names what took a lock that is no sync run's, "" for any other.
func (b LockBy) Command() string {
	switch b {
	case LockByRemoval:
		return "wt remove or wt sweep"
	case LockByMigrate:
		return "wt migrate"
	}
	return ""
}

// held is every lock this process has acquired and not yet released. A
// signal handler runs on its own goroutine with no access to the caller's
// bookkeeping, so the locks are tracked here instead of being threaded
// through every caller down to it.
var held = struct {
	sync.Mutex
	locks map[string]*Lock
}{locks: map[string]*Lock{}}

// HeldLocks is every lock this process currently holds, in no order.
func HeldLocks() []*Lock {
	held.Lock()
	defer held.Unlock()
	out := make([]*Lock, 0, len(held.locks))
	for _, l := range held.locks {
		out = append(out, l)
	}
	return out
}

// LockHeld is the error for a live lock held by someone else. Running is set
// when the lock is older than LockExpiry and held only because its process
// still runs.
type LockHeld struct {
	Lock
	Running bool
	// Until is set for a run on another host, whose process cannot be seen.
	Until time.Time
}

func (e *LockHeld) Error() string {
	if e.Undated {
		msg := fmt.Sprintf("locked by %s, which does not say when it was taken", e.Path)
		if e.Running {
			return msg + fmt.Sprintf("; pid %d is still running, and stopping it frees the worktree", e.PID)
		}
		return msg + "; it holds until " + e.Started.Add(LockExpiry).Format(time.RFC3339)
	}
	holder := fmt.Sprintf("pid %d (%s)", e.PID, e.Owner)
	if c := e.By.Command(); c != "" {
		holder = c + ", " + holder + ","
	}
	msg := fmt.Sprintf("locked by %s since %s", holder, e.Started.Format(time.RFC3339))
	switch {
	case !e.Until.IsZero():
		msg += "; it was taken on another host, and holds until " + e.Until.Format(time.RFC3339)
	case e.Running:
		msg += "; that process is still running, and stopping it frees the worktree"
	}
	return msg
}

// probeProcess reads one process: whether it exists, and when it started when
// that can be read. Tests replace it.
var probeProcess = osProbe

// osProbe asks the kernel whether pid exists (signal 0: success, or EPERM for
// a process of another user) and ps when it started. ps -o lstart= prints the
// start, asked for in UTC, whole seconds, in the same fixed layout on macOS and
// Linux (procps); a sysctl or /proc would each serve one of the two only.
func osProbe(pid int) (exists bool, started time.Time, startKnown bool) {
	err := syscall.Kill(pid, 0)
	switch {
	case errors.Is(err, syscall.ESRCH):
		return false, time.Time{}, false
	case err != nil && !errors.Is(err, syscall.EPERM):
		return true, time.Time{}, false
	}
	out, perr := psStart(pid)
	if perr != nil {
		// ps exits non-zero for a pid that went since the signal.
		if errors.Is(syscall.Kill(pid, 0), syscall.ESRCH) {
			return false, time.Time{}, false
		}
		return true, time.Time{}, false
	}
	t, ok := parsePSStart(out)
	return true, t, ok
}

// psCommand is the ps call that reads a process's start. Tests replace it.
var psCommand = func(pid int) *exec.Cmd {
	cmd := exec.Command("ps", "-o", "lstart=", "-p", strconv.Itoa(pid))
	// ps prints local time with no offset, and an hour that occurs twice
	// when the clocks go back cannot be told apart: ask for UTC.
	cmd.Env = append(os.Environ(), "LC_ALL=C", "LANG=C", "TZ=UTC")
	return cmd
}

// psTimeout bounds that call.
var psTimeout = 5 * time.Second

// psStart runs ps under psTimeout: it runs under the git dir's flock, which a
// hung ps would hold against every Acquire, TakeOver, Release and doctor. A
// timeout is an error, so the start counts as unknown.
func psStart(pid int) (string, error) {
	cmd := psCommand(pid)
	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	timedOut, _, err := git.RunBounded(psTimeout, cmd)
	if timedOut {
		return "", errors.New("ps timed out")
	}
	return stdout.String(), err
}

// parsePSStart reads what ps -o lstart= printed under TZ=UTC.
func parsePSStart(out string) (time.Time, bool) {
	t, err := time.ParseInLocation("Mon Jan 2 15:04:05 2006", strings.Join(strings.Fields(out), " "), time.UTC)
	return t, err == nil
}

// ProcessRunning reports whether a process with pid that started no later
// than notAfter still runs on this machine. A process that started after
// notAfter reused the pid and is somebody else. Whatever cannot be told (the
// start time unreadable) counts as running: the cost is a refused run, never
// two runs at once. notAfter is whole seconds in a lock, and ps's start is
// too, so a second of slack is allowed.
func ProcessRunning(pid int, notAfter time.Time) bool {
	if pid <= 0 {
		return false
	}
	exists, started, known := probeProcess(pid)
	if !exists {
		return false
	}
	return !known || !started.After(notAfter.Add(time.Second))
}

// LockLive reports whether the lock still holds its worktree at now: it is
// younger than LockExpiry, or its process still runs, whatever its age. A
// lock that names no process is never probed and keeps the age-only rule. A
// removal's or a migrate's goes with its process: unlike a run, it leaves
// nothing a person has to finish.
func LockLive(l *Lock, now time.Time) bool {
	if (l.By == LockByRemoval || l.By == LockByMigrate) && l.killedHere() {
		return false
	}
	if now.Sub(l.Started) < LockExpiry {
		return true
	}
	return ProcessRunning(l.PID, l.Started)
}

// killedHere is whether l says it was taken on this host and its process is
// gone. Any other lock may be held by a process that cannot be seen from
// here, as one in a container over the same checkout.
func (l *Lock) killedHere() bool {
	host, err := os.Hostname()
	return err == nil && l.Host == host && l.PID > 0 && !ProcessRunning(l.PID, l.Started)
}

// holds is whether l keeps the worktree at now from a command that takes the
// lock as by: a killed fixup's does not keep it from the next fixup.
func (l *Lock) holds(now time.Time, by LockBy) bool {
	if by == LockByFixup && l.By == LockByFixup && l.killedHere() {
		return false
	}
	return LockLive(l, now)
}

// lockHeld is the LockHeld for a lock LockLive found live at now.
func lockHeld(l *Lock, now time.Time) *LockHeld {
	return &LockHeld{Lock: *l, Running: now.Sub(l.Started) >= LockExpiry}
}

// Held is HeldFor a sync run.
func Held(gitDir string, now time.Time) error { return HeldFor(gitDir, now, LockByRun) }

// HeldFor is the LockHeld AcquireAs would refuse by with for the worktree
// whose git dir is gitDir, or why its lock cannot be read; nil when none
// holds it. Nothing is written.
func HeldFor(gitDir string, now time.Time, by LockBy) error {
	l, ok, err := ReadLock(gitDir)
	if err != nil || !ok || !l.holds(now, by) {
		return err
	}
	return lockHeld(l, now)
}

// GitDir is the worktree's own git dir, absolute.
func GitDir(wtPath string) (string, error) {
	return gitEnv(wtPath, nil, nil, "rev-parse", "--absolute-git-dir")
}

// afterExpiredRead runs once Acquire has found the lock expired and before it
// moves it aside. Tests set it to stand another contender in that gap.
var afterExpiredRead func()

// Acquire is AcquireAs a sync run.
func Acquire(gitDir string, now time.Time) (*Lock, error) { return AcquireAs(gitDir, now, LockByRun) }

// AcquireAs takes the lock atomically, recording by: the content is written
// to a private temp file and hard-linked into place, so a contender never
// sees a half-written lock. An existing lock that holds the worktree is
// respected; any other is broken (see breakLock) and the link tried again.
func AcquireAs(gitDir string, now time.Time, by LockBy) (*Lock, error) {
	path := filepath.Join(gitDir, LockName)
	owner := "?"
	if u, err := user.Current(); err == nil {
		owner = u.Username
	}
	// Started is truncated to the second the file records. Release compares
	// it against what ReadLock parses back, so keeping the caller's
	// nanoseconds here would make every release a silent no-op and leave
	// the lock behind for LockExpiry.
	l := &Lock{Path: path, PID: os.Getpid(), Started: time.Unix(now.Unix(), 0), Owner: owner}
	body := fmt.Sprintf("pid=%d\nstart=%d\nowner=%s\n", l.PID, now.Unix(), owner)
	if by != LockByRun {
		host, err := os.Hostname()
		if err != nil {
			return nil, err
		}
		body += fmt.Sprintf("by=%s\nhost=%s\n", by, host)
	}
	for attempt := 0; attempt < 2; attempt++ {
		err := git.UnlessInterrupted(func() error { return l.link(body) })
		if err == nil {
			return l, nil
		}
		if !errors.Is(err, os.ErrExist) {
			return nil, err
		}
		existing, ok, rerr := ReadLock(gitDir)
		if rerr != nil {
			return nil, rerr
		}
		if !ok {
			// Gone between the link and the read: link again.
			continue
		}
		if existing.holds(now, by) {
			return nil, lockHeld(existing, now)
		}
		if afterExpiredRead != nil {
			afterExpiredRead()
		}
		// Nobody's any more. Another contender may have broken it since the
		// read and linked a fresh one, which breakLock judges again and
		// leaves; the next link then finds it.
		if _, err := breakLock(gitDir, func(cur *Lock) bool { return !cur.holds(now, by) }); err != nil {
			return nil, err
		}
	}
	return nil, fmt.Errorf("could not acquire %s", path)
}

// link puts the lock in place, holding body, and registers it as held, in one
// bracket: a signal's handler finds every lock that is on disk.
func (l *Lock) link(body string) error {
	tmp := fmt.Sprintf("%s.%d", l.Path, l.PID)
	if err := os.WriteFile(tmp, []byte(body), 0o644); err != nil {
		return err
	}
	defer os.Remove(tmp) //nolint:errcheck // best effort: the temp file is ours alone
	if err := os.Link(tmp, l.Path); err != nil {
		return err
	}
	held.Lock()
	held.locks[l.Path] = l
	held.Unlock()
	return nil
}

// BreakRemovalLock removes the lock a killed removal left in gitDir: an admin
// dir it was moving into a quarantine comes back with it inside.
func BreakRemovalLock(gitDir string) error {
	_, err := breakLock(gitDir, func(l *Lock) bool { return l.By == LockByRemoval && l.killedHere() })
	return err
}

// Keep detaches the lock from this process without removing the file: a run
// that leaves a worktree mid-rebase leaves its lock behind, so a second run
// does not start where somebody has to finish first. It is not a forever
// lock — LockExpiry still frees it — and the sidecar, not this, is the
// durable marker that a run is waiting.
//
// A kept lock is also proof against Release: a caller that keeps a lock and
// then releases it, or that keeps one under a defer it did not write, must
// not silently delete the file the next run has to respect.
func (l *Lock) Keep() {
	held.Lock()
	delete(held.locks, l.Path)
	l.kept = true
	held.Unlock()
}

// Moved tells a lock this process holds that its git dir is now dir, so
// Release finds the file there. A nil l holds nothing.
func (l *Lock) Moved(dir string) {
	if l == nil {
		return
	}
	held.Lock()
	defer held.Unlock()
	if held.locks[l.Path] != l {
		return
	}
	delete(held.locks, l.Path)
	l.Path = filepath.Join(dir, LockName)
	held.locks[l.Path] = l
}

// TakeOver acquires the lock, displacing the one a run left behind when it
// handed a stop over. It tries an ordinary Acquire first and only displaces
// a lock whose pid and start time are exactly what the run recorded in its
// sidecar st, so a live run, or any lock that is not this handover's, is
// respected the way Acquire respects it. A run whose rebase is done has its
// handover on disk while it works, so its lock goes only once its process has.
func TakeOver(gitDir string, now time.Time, st State) (*Lock, error) {
	l, err := Acquire(gitDir, now)
	if err == nil {
		return l, nil
	}
	prev := st.Lock
	var busy *LockHeld
	if !errors.As(err, &busy) || prev.PID == 0 || busy.PID != prev.PID || busy.Started.Unix() != prev.Started {
		return nil, err
	}
	atWork := false
	if _, err := breakLock(gitDir, func(cur *Lock) bool {
		if cur.PID != prev.PID || cur.Started.Unix() != prev.Started {
			return false
		}
		atWork = st.AtWork()
		return !atWork
	}); err != nil {
		return nil, err
	}
	if atWork {
		return nil, &LockHeld{Lock: busy.Lock, Running: true, Until: prev.BelievedUntil()}
	}
	return Acquire(gitDir, now)
}

// breakLock moves the lock aside when may says it can go. It reads the lock
// again and moves it while holding an exclusive flock on the git dir, which
// every move or removal of a lock somebody else may hold takes: the lock
// judged is then the lock moved, never a fresh one a contender linked in
// between. Linking a new lock needs no flock, since a link cannot replace a
// lock that is there. The kernel drops the flock with its process, so a
// contender that dies here leaves nothing behind.
func breakLock(gitDir string, may func(*Lock) bool) (broke bool, err error) {
	unlock, err := LockGitDir(gitDir)
	if errors.Is(err, os.ErrNotExist) {
		// The worktree went, and its git dir and lock with it.
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer unlock()
	cur, ok, err := ReadLock(gitDir)
	if err != nil || !ok || !may(cur) {
		return false, err
	}
	stale := fmt.Sprintf("%s.stale.%d", cur.Path, os.Getpid())
	// Not in git.UnlessInterrupted: parked there, it would keep the flock the
	// signal handler's Release waits for.
	if err := os.Rename(cur.Path, stale); err != nil {
		return false, err
	}
	_ = os.Remove(stale)
	return true, nil
}

// LockGitDir waits for the flock on the git dir, and returns the func that
// lets it go. breakLock, Release and the run log's pending file hold it, each
// only to read a file and replace or remove it.
func LockGitDir(gitDir string) (func(), error) {
	f, err := os.Open(gitDir)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil { //nolint:gosec // an fd fits an int
		_ = f.Close()
		return nil, err
	}
	return func() {
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN) //nolint:gosec // as above
		_ = f.Close()
	}, nil
}

// Release removes the lock, but only while it is still this acquisition's: a
// displaced owner must not delete its replacement's lock. Within this
// process that is the handle held registers for the path, so a handle
// released twice, or displaced by a later Acquire here, removes nothing.
// Against another process it is the pid and start the file records. A lock
// Keep was called on is never removed.
//
// The lock stays registered until its file is gone: a signal's handler that
// comes in between releases it too.
func (l *Lock) Release() error {
	path, mine := l.releasable()
	if !mine {
		return nil
	}
	unlock, err := LockGitDir(filepath.Dir(path))
	if errors.Is(err, os.ErrNotExist) {
		// The worktree went, and its git dir and lock with it.
		l.unregister(path)
		return nil
	}
	if err != nil {
		return err
	}
	defer unlock()
	// Again, under the flock: another release of this handle may have been
	// first, and the file may be a later acquisition's.
	if _, mine := l.releasable(); !mine {
		return nil
	}
	cur, ok, err := ReadLock(filepath.Dir(path))
	if err != nil {
		return err
	}
	if ok && cur.PID == l.PID && cur.Started.Equal(l.Started) {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	l.unregister(path)
	return nil
}

// releasable is the lock's path, and whether it is this process's to remove.
func (l *Lock) releasable() (path string, mine bool) {
	held.Lock()
	defer held.Unlock()
	return l.Path, held.locks[l.Path] == l && !l.kept
}

// unregister takes the lock, whose file at path is gone, off the held ones.
func (l *Lock) unregister(path string) {
	held.Lock()
	defer held.Unlock()
	if held.locks[path] == l {
		delete(held.locks, path)
	}
}

// ReadLock parses an existing lock file; ok is false when there is none. A
// file with no start it can read is Undated, and as old as the file.
func ReadLock(gitDir string) (*Lock, bool, error) {
	path := filepath.Join(gitDir, LockName)
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	l := &Lock{Path: path, Undated: true}
	for _, line := range strings.Split(string(data), "\n") {
		k, v, _ := strings.Cut(line, "=")
		switch k {
		case "pid":
			l.PID, _ = strconv.Atoi(v)
		case "start":
			if sec, err := strconv.ParseInt(v, 10, 64); err == nil {
				l.Started, l.Undated = time.Unix(sec, 0), false
			}
		case "owner":
			l.Owner = v
		case "by":
			l.By = LockBy(v)
		case "host":
			l.Host = v
		}
	}
	if l.Undated {
		info, err := os.Stat(path)
		if errors.Is(err, os.ErrNotExist) {
			return nil, false, nil
		}
		if err != nil {
			return nil, false, err
		}
		l.Started = info.ModTime()
	}
	return l, true, nil
}
