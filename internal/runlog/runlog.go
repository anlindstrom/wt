// Package runlog keeps a copy of what one wt up or wt sync run prints, so that
// wt sync wait can follow a run it did not start.
//
// The log is anchored to the invocation, not to a worktree's lock: one file
// per invocation, written from when it knows a worktree it will work in to the
// end of the command, with the exit code in a separate end file beside it.
// Such a worktree gets a pending file that names the log, and one whose lock
// the invocation takes a pointer. The log is a copy: nothing it does may
// change what the run prints, decides or leaves behind, so every failure to
// write it is one warning and no more.
package runlog

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/anlindstrom/wt/internal/atomicfile"
	"github.com/anlindstrom/wt/internal/wtsync"
)

const (
	// LogsDir is the directory of the repository's common git dir that holds
	// the logs.
	LogsDir = "wt-sync-logs"
	// PointerName is the file in a worktree's own git dir that names the log
	// of the latest run that took its lock.
	PointerName = "wt-sync-run.json"
	// KeepFor is how long a log stays once its writer is gone.
	KeepFor = 7 * 24 * time.Hour
)

// running is wtsync.ProcessRunning; tests inject a slow or scripted one.
var running = wtsync.ProcessRunning

// afterLockCheck runs in Locked once the worktree's lock is known to be this
// invocation's, before the pointer is written. Tests hold a write there.
var afterLockCheck func()

// Quiesce stops the pointer writes of this log for good, once any in flight
// has finished: the signal path calls it before it releases the locks, so a
// successor that takes a freed lock is never overwritten.
func (l *Log) Quiesce() {
	l.ptrMu.Lock()
	l.frozen = true
	l.ptrMu.Unlock()
}

// Now is the clock the log's names and pointers use. It is the real one: a
// pointer's start time is compared with the process table.
var Now = time.Now

// Pointer says which log a worktree's latest run writes: the file, the pid of
// the writing process and when it started (Unix seconds), so that a reused
// pid is not mistaken for it.
type Pointer struct {
	Log   string `json:"log"`
	PID   int    `json:"pid"`
	Start int64  `json:"start"`
}

// Started is when the writer started.
func (p Pointer) Started() time.Time { return time.Unix(p.Start, 0) }

// EndPath is the end file of the log at path.
func EndPath(log string) string { return log + ".end" }

// ReadPointer reads the pointer in a worktree's own git dir; ok is false when
// there is none.
func ReadPointer(gitDir string) (p Pointer, ok bool, err error) {
	return readRunFile(filepath.Join(gitDir, PointerName))
}

// readRunFile reads a pointer or a pending file; ok is false for none.
func readRunFile(path string) (p Pointer, ok bool, err error) {
	data, err := os.ReadFile(path) //nolint:gosec // G304: a file wt wrote in the worktree's own git dir
	if errors.Is(err, os.ErrNotExist) {
		return p, false, nil
	}
	if err != nil {
		return p, false, err
	}
	if err := json.Unmarshal(data, &p); err != nil || p.Log == "" {
		return Pointer{}, false, fmt.Errorf("%s is not a run pointer", path)
	}
	return p, true, nil
}

// ReadEnd reads the exit code in the end file of the log at path; ok is
// false when the run has not written one.
func ReadEnd(log string) (code int, ok bool, err error) {
	data, err := os.ReadFile(EndPath(log)) //nolint:gosec // G304: beside a log wt wrote
	if errors.Is(err, os.ErrNotExist) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, err
	}
	code, err = strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil {
		return 0, false, fmt.Errorf("%s holds no exit code", EndPath(log))
	}
	return code, true, nil
}

// Log is the copy of one invocation's output.
type Log struct {
	// mu guards the log file and what is copied into it, and is held across
	// a write to the person and its copy, so the copy is in the order shown.
	// Nothing that waits on a process (housekeeping's probes) runs under it.
	mu sync.Mutex
	// ptrMu serialises pointer writes with Quiesce; frozen, guarded by it,
	// says the signal path has begun releasing locks. A pointer is written
	// or removed only under ptrMu, while this process holds the lock. A
	// pending file needs neither: pending.go writes and removes it under the
	// git dir's flock.
	ptrMu  sync.Mutex
	frozen bool
	warn   io.Writer
	start  time.Time
	pid    int

	buf     []byte // what was printed before the file was opened
	f       *os.File
	path    string
	logOff  bool // the log cannot be written; stop trying
	logWarn bool
	// fileWarn is whether a pointer or pending file that could not be
	// written has been said.
	fileWarn bool
	ended    bool
	exiting  bool // the process exits once it has ended: no write proceeds after
	opened   bool
}

var (
	activeMu sync.Mutex
	active   *Log
)

// Begin starts the log of this invocation and makes it the active one. warn is
// where a failure to write is said, once.
func Begin(warn io.Writer) *Log {
	l := &Log{warn: warn, start: Now(), pid: os.Getpid()}
	activeMu.Lock()
	active = l
	activeMu.Unlock()
	return l
}

// Active is the log of this invocation, nil when there is none.
func Active() *Log {
	activeMu.Lock()
	defer activeMu.Unlock()
	return active
}

// Wrap is w with everything written to it copied into the log. The person's
// output is w's, byte for byte: a failing copy never reaches the caller. A
// terminal file keeps its descriptor visible, so colour is still decided by
// the terminal.
func (l *Log) Wrap(w io.Writer) io.Writer {
	t := &tee{l: l, w: w}
	if f, ok := w.(interface{ Fd() uintptr }); ok {
		return &fdTee{tee: t, fd: f.Fd}
	}
	return t
}

type tee struct {
	l *Log
	w io.Writer
}

// Write shows p to the person and copies what was shown, under one lock: two
// writers (the run and the signal handler) are copied in the order they were
// shown, and an end cannot come between a write and its copy.
func (t *tee) Write(p []byte) (int, error) {
	t.l.mu.Lock()
	if t.l.exiting {
		// The end is published and the process is about to exit: what this
		// would show, the log would not hold.
		t.l.mu.Unlock()
		select {}
	}
	defer t.l.mu.Unlock()
	n, err := t.w.Write(p)
	if n > 0 {
		t.l.copyLocked(p[:n])
	}
	return n, err
}

type fdTee struct {
	*tee
	fd func() uintptr
}

// Fd is the wrapped terminal's descriptor.
func (t *fdTee) Fd() uintptr { return t.fd() }

// Copy appends p to the log: held in memory until the file is opened.
func (l *Log) Copy(p []byte) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.copyLocked(p)
}

func (l *Log) copyLocked(p []byte) {
	if l.ended {
		return
	}
	if l.f == nil {
		if !l.opened {
			l.buf = append(l.buf, p...)
		}
		return
	}
	l.writeLocked(p)
}

func (l *Log) writeLocked(p []byte) {
	if l.logOff {
		return
	}
	if _, err := l.f.Write(p); err != nil {
		l.failLog(err)
	}
}

func (l *Log) failLog(err error) {
	l.logOff = true
	l.warnOnce(&l.logWarn, err)
}

func (l *Log) warnOnce(flag *bool, err error) {
	if *flag || l.warn == nil {
		*flag = true
		return
	}
	*flag = true
	fmt.Fprintf(l.warn, "wt: could not write the run log (%v); wt sync wait cannot follow this run\n", err)
}

// Locked records that this invocation has taken the lock of the worktree whose
// own git dir is gitDir: the worktree's pointer names the log, and the pending
// file goes. commonDir is the repository's common git dir.
func (l *Log) Locked(commonDir, gitDir string) {
	defer l.openOnce(commonDir)()
	if l.point(gitDir) {
		l.removePending(gitDir)
	}
}

// openOnce opens the log file at the first call, and returns the housekeeping
// due then. That runs last, with no lock of the log held: it asks the process
// table, which a signal must not be kept waiting for.
func (l *Log) openOnce(commonDir string) (housekeep func()) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.opened || l.ended {
		return func() {}
	}
	l.opened = true
	l.open(commonDir)
	return func() { prune(filepath.Join(commonDir, LogsDir), l.start) }
}

// writtenTo is the log's path, "" while there is none or when it cannot be
// written.
func (l *Log) writtenTo() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.logOff {
		return ""
	}
	return l.path
}

// point writes the worktree's pointer and reports whether it names this log.
// A pointer is only ever written, or removed, while the worktree's lock is
// this process's: after that the worktree is another run's.
func (l *Log) point(gitDir string) bool {
	l.ptrMu.Lock()
	defer l.ptrMu.Unlock()
	if l.frozen || l.hasEnded() || !l.holds(gitDir) {
		return false
	}
	pointer := filepath.Join(gitDir, PointerName)
	path := l.writtenTo()
	if path == "" {
		// No log to point at: an older pointer would send a wait to an older
		// run, so it goes.
		_ = os.Remove(pointer)
		return false
	}
	if afterLockCheck != nil {
		afterLockCheck()
	}
	if err := l.writeRunFile(pointer, path); err != nil {
		_ = os.Remove(pointer)
		l.runFileFailed(err)
		return false
	}
	return true
}

func (l *Log) hasEnded() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.ended
}

// holds reports whether the lock file of the worktree is this process's.
func (l *Log) holds(gitDir string) bool {
	lock, ok, err := wtsync.ReadLock(gitDir)
	return err == nil && ok && lock.PID == l.pid
}

func (l *Log) open(commonDir string) {
	dir := filepath.Join(commonDir, LogsDir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		l.failLog(err)
		l.buf = nil
		return
	}
	path := filepath.Join(dir, l.start.UTC().Format("20060102T150405Z")+"-"+strconv.Itoa(l.pid)+".log")
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o644) //nolint:gosec // G304: in the repository's own git dir
	if err != nil {
		l.failLog(err)
		l.buf = nil
		return
	}
	l.f, l.path = f, path
	if len(l.buf) > 0 {
		l.writeLocked(l.buf)
	}
	l.buf = nil
}

// writeRunFile makes file, a pointer or a pending file, name this run's log.
func (l *Log) writeRunFile(file, log string) error {
	b, err := json.Marshal(Pointer{Log: log, PID: l.pid, Start: l.start.Unix()})
	if err != nil {
		return err
	}
	return atomicfile.WriteUnsynced(file, append(b, '\n'))
}

func (l *Log) runFileFailed(err error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.warnOnce(&l.fileWarn, err)
}

// End records how the command ended: the exit code, in the end file beside
// the log. Only the first call counts. With no log it writes nothing.
func (l *Log) End(code int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.ended {
		return
	}
	l.ended = true
	if l.f == nil {
		return
	}
	_ = l.f.Close()
	l.f = nil
	if l.logOff {
		return
	}
	if err := atomicfile.WriteUnsynced(EndPath(l.path), []byte(strconv.Itoa(code)+"\n")); err != nil {
		l.warnOnce(&l.logWarn, err)
	}
}

// prune removes logs older than KeepFor whose writer is not running, with
// their end files. A log's name carries the writer's pid.
func prune(dir string, now time.Time) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range entries {
		name := e.Name()
		if !strings.HasSuffix(name, ".log") {
			continue
		}
		info, err := e.Info()
		if err != nil || now.Sub(info.ModTime()) < KeepFor {
			continue
		}
		start, pid, ok := parseName(name)
		if ok && running(pid, start) {
			continue
		}
		path := filepath.Join(dir, name)
		_ = os.Remove(path)
		_ = os.Remove(EndPath(path))
	}
}

func parseName(name string) (start time.Time, pid int, ok bool) {
	base := strings.TrimSuffix(name, ".log")
	ts, p, found := strings.Cut(base, "-")
	if !found {
		return start, 0, false
	}
	start, err := time.Parse("20060102T150405Z", ts)
	if err != nil {
		return start, 0, false
	}
	pid, err = strconv.Atoi(p)
	return start, pid, err == nil
}

// QuiesceActive is Log.Quiesce on the active log, and nothing without one.
func QuiesceActive() {
	if l := Active(); l != nil {
		l.Quiesce()
	}
}

// EndForExit is End for a process about to exit: once the end is published,
// no write through this log's writers proceeds (it waits for the exit), so
// nothing is shown that the log does not hold.
func (l *Log) EndForExit(code int) {
	l.mu.Lock()
	l.exiting = true
	l.mu.Unlock()
	l.End(code)
}

// EndActiveForExit is Log.EndForExit on the active log, and nothing without one.
func EndActiveForExit(code int) {
	if l := Active(); l != nil {
		l.EndForExit(code)
	}
}

// EndActive is Log.End on the active log, and nothing without one.
func EndActive(code int) {
	if l := Active(); l != nil {
		l.End(code)
	}
}

// CopyActive is Log.Copy on the active log, and nothing without one.
func CopyActive(p []byte) {
	if l := Active(); l != nil {
		l.Copy(p)
	}
}
