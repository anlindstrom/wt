package wtsync

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/anlindstrom/wt/internal/git"
	"github.com/anlindstrom/wt/internal/gittest"
)

func TestAcquireWritesTheLockAndReleaseRemovesIt(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	now := time.Unix(1_700_000_000, 0)
	l, err := Acquire(dir, now)
	if err != nil {
		t.Fatal(err)
	}
	if l.PID != os.Getpid() || !l.Started.Equal(now) || l.Path != filepath.Join(dir, LockName) {
		t.Fatalf("lock %+v", l)
	}
	got, ok, err := ReadLock(dir)
	if err != nil || !ok || got.PID != l.PID || !got.Started.Equal(now) {
		t.Fatalf("read %+v ok=%v err=%v", got, ok, err)
	}
	if err := l.Release(); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := ReadLock(dir); ok {
		t.Fatal("lock survived release")
	}
}

func TestAcquireRefusesALiveLockAndReplacesAnExpiredOne(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	now := time.Unix(1_700_000_000, 0)
	first, err := Acquire(dir, now)
	if err != nil {
		t.Fatal(err)
	}
	_, err = Acquire(dir, now.Add(5*time.Minute))
	var held *LockHeld
	if !errors.As(err, &held) || held.PID != first.PID {
		t.Fatalf("second acquire: %v", err)
	}
	second, err := Acquire(dir, now.Add(LockExpiry+time.Second))
	if err != nil {
		t.Fatalf("expired lock was not replaced: %v", err)
	}
	// The displaced owner's Release must not remove the replacement.
	if err := first.Release(); err != nil {
		t.Fatal(err)
	}
	if got, ok, _ := ReadLock(dir); !ok || !got.Started.Equal(second.Started) {
		t.Fatalf("replacement lock gone or wrong: %+v ok=%v", got, ok)
	}
	if err := second.Release(); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := ReadLock(dir); ok {
		t.Fatal("lock survived its owner's release")
	}
	if left, _ := filepath.Glob(filepath.Join(dir, LockName+"*")); len(left) != 0 {
		t.Fatalf("temp or stale files left behind: %v", left)
	}
}

func TestAcquireDoesNotTakeOverAnUnreadableLock(t *testing.T) {
	t.Parallel()
	if os.Geteuid() == 0 {
		t.Skip("root ignores file modes") //skip-ok: running as root: file modes do not stop a read, so no lock can be made unreadable
	}
	dir := t.TempDir()
	now := time.Unix(1_700_000_000, 0)
	l, err := Acquire(dir, now)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(l.Path, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = os.Chmod(l.Path, 0o644)
	})
	_, err = Acquire(dir, now.Add(LockExpiry+time.Hour))
	if err == nil {
		t.Fatal("expected an error for an unreadable lock")
	}
	var held *LockHeld
	if errors.As(err, &held) {
		t.Fatalf("unreadable lock reported as LockHeld: %v", err)
	}
	if _, statErr := os.Stat(l.Path); statErr != nil {
		t.Fatalf("unreadable lock was removed: %v", statErr)
	}
}

func TestGitDirOfAWorktreeIsItsOwnDirectoryUnderTheMainGitDir(t *testing.T) {
	t.Parallel()
	dir := linearRepo(t, nil, []map[string]string{{"a.txt": "a2\n"}})
	wt := featureWorktree(t, dir)
	got, err := GitDir(wt.Path)
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(dir, ".git", "worktrees", filepath.Base(wt.Path))
	if got != want {
		t.Fatalf("git dir %s, want %s", got, want)
	}
}

// A real run passes time.Now(), whose nanoseconds the lock file cannot
// record. Release must still recognise its own lock.
func TestReleaseRemovesALockAcquiredWithSubSecondPrecision(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	l, err := Acquire(dir, time.Unix(1_700_000_000, 123_456_789))
	if err != nil {
		t.Fatal(err)
	}
	if err := l.Release(); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := ReadLock(dir); ok {
		t.Fatal("lock survived release")
	}
}

func TestHeldLocksTracksWhatThisProcessHoldsUntilReleased(t *testing.T) {
	// Not parallel: counts the locks the whole test binary holds.
	dir := t.TempDir()
	before := len(HeldLocks())
	l, err := Acquire(dir, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if len(HeldLocks()) != before+1 {
		t.Fatalf("Acquire did not register the lock: %d, was %d", len(HeldLocks()), before)
	}
	if err := l.Release(); err != nil {
		t.Fatal(err)
	}
	if len(HeldLocks()) != before {
		t.Fatalf("Release did not forget the lock: %d, want %d", len(HeldLocks()), before)
	}
}

func TestTakeOverReclaimsTheRunsOwnLock(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	now := time.Now()
	l, err := Acquire(dir, now)
	if err != nil {
		t.Fatal(err)
	}
	l.Keep() // the run left it behind on purpose

	got, err := TakeOver(dir, now, State{Lock: LeftLock{PID: l.PID, Started: l.Started.Unix()}})
	if err != nil {
		t.Fatalf("TakeOver = %v, want the lock", err)
	}
	if err := got.Release(); err != nil {
		t.Fatal(err)
	}
}

func TestTakeOverRespectsSomebodyElsesLock(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	now := time.Now()
	l, err := Acquire(dir, now)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Release() }()

	// Both halves of the comparison have to hold. A different pid is the
	// obvious case; the same pid with a different start time is the one that
	// matters after a process id has been reused, or after the same process
	// acquired again.
	for _, prev := range []LeftLock{
		{PID: l.PID + 1, Started: l.Started.Unix()},
		{PID: l.PID, Started: l.Started.Unix() + 1},
		{PID: l.PID, Started: l.Started.Unix() - 1},
	} {
		if _, err := TakeOver(dir, now, State{Lock: prev}); err == nil {
			t.Fatalf("TakeOver took a lock that is not the run's: %+v", prev)
		}
	}
}

// Keep is the whole protection, not a note in a doc comment: a caller that
// releases a kept lock — or a defer it did not write — must not delete the
// file the next run has to respect.
func TestAKeptLockSurvivesRelease(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	now := time.Now()
	l, err := Acquire(dir, now)
	if err != nil {
		t.Fatal(err)
	}
	l.Keep()
	if err := l.Release(); err != nil {
		t.Fatal(err)
	}
	cur, ok, err := ReadLock(dir)
	if err != nil || !ok {
		t.Fatalf("ReadLock = %v, %v; Release deleted a kept lock", ok, err)
	}
	if cur.PID != l.PID {
		t.Fatalf("lock %+v is not the one that was kept", cur)
	}
}

// Two contenders read the same expired lock. One renames it aside and links
// its fresh lock; the other, arriving at its own rename only then, must find
// that fresh lock and respect it, not move it aside and hold the worktree
// too. afterExpiredRead stands the first contender, another process, in
// between this one's read and its rename.
func TestAcquireNeverDisplacesAFreshLockAnotherContenderTookOverWith(t *testing.T) {
	// Not parallel: sets afterExpiredRead for the package.
	dir := t.TempDir()
	path := filepath.Join(dir, LockName)
	now := time.Unix(1_700_000_000, 0)
	writeLock := func(name string, pid int, start time.Time) {
		t.Helper()
		body := fmt.Sprintf("pid=%d\nstart=%d\nowner=other\n", pid, start.Unix())
		if err := os.WriteFile(name, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	writeLock(path, 4242, now.Add(-LockExpiry-time.Minute))
	const otherPID = 4343
	afterExpiredRead = func() {
		afterExpiredRead = nil
		// The other contender, as it went: the expired lock aside and gone,
		// its own linked into place.
		if err := os.Rename(path, path+".stale.4343"); err != nil {
			t.Fatal(err)
		}
		_ = os.Remove(path + ".stale.4343")
		writeLock(path+".4343", otherPID, now)
		if err := os.Link(path+".4343", path); err != nil {
			t.Fatal(err)
		}
		_ = os.Remove(path + ".4343")
	}
	t.Cleanup(func() { afterExpiredRead = nil })
	l, err := Acquire(dir, now)
	var busy *LockHeld
	if !errors.As(err, &busy) || busy.PID != otherPID {
		if l != nil {
			_ = l.Release()
		}
		t.Fatalf("Acquire = %+v, %v; want the other contender's fresh lock held", l, err)
	}
	if got, ok, _ := ReadLock(dir); !ok || got.PID != otherPID {
		t.Fatalf("the other contender's lock was displaced: %+v ok=%v", got, ok)
	}
}

// A contender that comes between breakLock's second reading and its rename
// waits for the flock, so the lock moved aside is the one that was judged and
// the contender's own is in place afterwards.
func TestBreakLockMovesOnlyTheLockItJudged(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, LockName)
	now := time.Unix(1_700_000_000, 0)
	expired := now.Add(-LockExpiry - time.Minute)
	if err := os.WriteFile(path, fmt.Appendf(nil, "pid=4242\nstart=%d\nowner=other\n", expired.Unix()), 0o644); err != nil {
		t.Fatal(err)
	}
	type took struct {
		lock *Lock
		err  error
	}
	contender := make(chan took, 1)
	broke, err := breakLock(dir, func(l *Lock) bool {
		if l.PID != 4242 {
			t.Errorf("judged the lock of pid %d", l.PID)
		}
		go func() {
			l, err := Acquire(dir, now)
			contender <- took{l, err}
		}()
		if !waitsForFlock("wtsync.Acquire(", func() bool { return len(contender) > 0 }) {
			t.Error("the contender took the lock while it was being judged")
		}
		return true
	})
	if err != nil || !broke {
		t.Fatalf("breakLock = %v, %v", broke, err)
	}
	c := <-contender
	if c.err != nil {
		t.Fatalf("the contender: %v", c.err)
	}
	if got, ok, err := ReadLock(dir); err != nil || !ok || !got.Started.Equal(now) {
		t.Fatalf("the contender's lock was moved aside: %+v ok=%v err=%v", got, ok, err)
	}
	if err := c.lock.Release(); err != nil {
		t.Fatal(err)
	}
}

// waitsForFlock returns true once a goroutine is parked on a flock inside
// call, and false when done is true first.
func waitsForFlock(call string, done func() bool) bool {
	for ; !done(); time.Sleep(time.Millisecond) {
		stacks := make([]byte, 1<<20)
		stacks = stacks[:runtime.Stack(stacks, true)]
		for _, stack := range strings.Split(string(stacks), "\n\n") {
			if strings.Contains(stack, call) && strings.Contains(stack, "syscall.Flock(") {
				return true
			}
		}
	}
	return false
}

// A removal can take the worktree's git dir, lock and all, before the run's
// deferred release: there is nothing left to release then.
func TestReleaseAfterTheGitDirIsGoneIsANoOp(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "gitdir")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	l, err := Acquire(dir, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	if err := l.Release(); err != nil {
		t.Fatalf("Release: %v", err)
	}
}

// A fresh lock whose process is gone is taken over at once when this host
// wrote it as a removal or a migrate, and by a fixup when a fixup did. Any
// other may be a run this process cannot see.
func TestAcquireAsTakesOverOnlyADeadCommandOfThisHost(t *testing.T) {
	t.Parallel()
	host, err := os.Hostname()
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	const dead = 999_999_999
	here := "host=" + host + "\n"
	for _, tc := range []struct {
		name   string
		by     LockBy
		record string
		pid    int
		taken  bool
	}{
		{"a run, a dead run's", LockByRun, "", dead, false},
		{"a run, a dead fixup's", LockByRun, "by=fixup\n" + here, dead, false},
		{"a run, a dead removal's", LockByRun, "by=remove\n" + here, dead, true},
		{"a run, a dead migrate's", LockByRun, "by=migrate\n" + here, dead, true},
		{"a run, a dead removal's of another host", LockByRun, "by=remove\nhost=elsewhere\n", dead, false},
		{"a run, a running removal's", LockByRun, "by=remove\n" + here, os.Getpid(), false},
		{"a fixup, a dead run's", LockByFixup, "", dead, false},
		{"a fixup, a dead fixup's", LockByFixup, "by=fixup\n" + here, dead, true},
		{"a fixup, a dead fixup's of another host", LockByFixup, "by=fixup\nhost=elsewhere\n", dead, false},
		{"a fixup, a running fixup's", LockByFixup, "by=fixup\n" + here, os.Getpid(), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			body := fmt.Sprintf("pid=%d\nstart=%d\nowner=x\n%s", tc.pid, now.Unix(), tc.record)
			if err := os.WriteFile(filepath.Join(dir, LockName), []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
			if look := HeldFor(dir, now, tc.by); (look == nil) != tc.taken {
				t.Errorf("the look: %v", look)
			}
			lock, err := AcquireAs(dir, now, tc.by)
			var busy *LockHeld
			if tc.taken != (err == nil) || !tc.taken && !errors.As(err, &busy) {
				t.Fatalf("AcquireAs = %v, want it taken over: %v", err, tc.taken)
			}
			if lock != nil {
				if err := lock.Release(); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}

// A handle released twice must not remove the lock the same process took in
// the same second after the first release: pid and start second are then
// the same on disk.
func TestASecondReleaseLeavesTheLockTakenSince(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	now := time.Unix(1_700_000_000, 0)
	first, err := Acquire(dir, now)
	if err != nil {
		t.Fatal(err)
	}
	if err := first.Release(); err != nil {
		t.Fatal(err)
	}
	second, err := Acquire(dir, now)
	if err != nil {
		t.Fatal(err)
	}
	if err := first.Release(); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := ReadLock(dir); !ok {
		t.Fatal("the second release removed the lock taken since")
	}
	if err := second.Release(); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := ReadLock(dir); ok {
		t.Fatal("the lock survived its own release")
	}
}

// A lock file that does not say when it was taken is somebody's lock all the
// same: it holds the worktree until the file itself is older than LockExpiry.
func TestALockThatDoesNotParseHoldsUntilItsFileIsOld(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	now := time.Now()
	writeLockFile(t, dir, "junk\n")
	var held *LockHeld
	if _, err := Acquire(dir, now); !errors.As(err, &held) {
		t.Fatalf("Acquire = %v, want LockHeld", err)
	}
	old := now.Add(-LockExpiry - time.Minute)
	if err := os.Chtimes(filepath.Join(dir, LockName), old, old); err != nil {
		t.Fatal(err)
	}
	l, err := Acquire(dir, now)
	if err != nil {
		t.Fatalf("an old lock that does not parse was not broken: %v", err)
	}
	_ = l.Release()
}

// A lock with no start time that holds only because its process still runs
// says that, and gives no time it would end at: that time has passed.
func TestAnUndatedLockHeldByARunningProcessSaysSo(t *testing.T) {
	t.Parallel()
	held := &LockHeld{Lock: Lock{Path: "wt-sync.lock", PID: 7, Undated: true, Started: time.Now().Add(-2 * LockExpiry)}, Running: true}
	if msg := held.Error(); !strings.Contains(msg, "pid 7 is still running") || strings.Contains(msg, "holds until") {
		t.Fatalf("the refusal reads %q", msg)
	}
}

// A run that is between two commands when the signal lands writes no record,
// removes none and takes no lock after it.
func TestNoRecordOrLockChangesAfterAnInterrupt(t *testing.T) {
	// In its own process: an interrupt parks every later change of its process.
	if gittest.OwnProcess(t) {
		return
	}
	stopped, free := t.TempDir(), t.TempDir()
	if err := WriteState(stopped, State{Format: StateFormat}); err != nil {
		t.Fatal(err)
	}
	git.Interrupt()
	before := gittest.Parked()
	go func() { _ = RemovePlan(stopped) }()
	go func() { _ = WriteState(free, State{Format: StateFormat}) }()
	go func() { _, _ = Acquire(free, time.Now()) }()
	gittest.WaitParked(t, before, 3)
	for path, want := range map[string]bool{StatePath(stopped): true, StatePath(free): false, filepath.Join(free, LockName): false} {
		if _, err := os.Stat(path); (err == nil) != want {
			t.Errorf("%s is there: %v, want %v", filepath.Base(path), err == nil, want)
		}
	}
}

// A lock being released is one a signal's handler still finds, until its file
// is gone: wt may exit in between.
func TestALockBeingReleasedIsHeldUntilItsFileIsGone(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	l, err := Acquire(dir, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	// Release waits for the git dir's flock before it removes the file.
	unlock, err := LockGitDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	released := make(chan error, 1)
	go func() { released <- l.Release() }()
	for end := time.Now().Add(300 * time.Millisecond); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		if !slices.Contains(HeldLocks(), l) {
			t.Error("the lock's file is there, and the lock is not held")
			break
		}
	}
	unlock()
	if err := <-released; err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(l.Path); err == nil || slices.Contains(HeldLocks(), l) {
		t.Errorf("after the release: file %v, held %v", err == nil, slices.Contains(HeldLocks(), l))
	}
}
