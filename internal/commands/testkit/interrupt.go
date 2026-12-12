package testkit

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/anlindstrom/wt/internal/commands/kit"
	"github.com/anlindstrom/wt/internal/wtsync"
)

// LockedBuffer is a bytes.Buffer a run goroutine may still be writing to
// while the test reads it.
type LockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *LockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *LockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// InterruptChild is set in the environment of a test binary that
// InterruptedChild re-ran: the test runs its child half there.
const InterruptChild = "WT_TEST_INTERRUPT_CHILD"

// InterruptedChild re-runs the calling test in a child process, where its
// child half runs a command that is interrupted, and returns what the child
// printed and its exit status. An interrupt ends the child with os.Exit and
// no cleanups, so its temporary files go under this test's TempDir instead.
func InterruptedChild(t *testing.T) (out string, status int) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^"+t.Name()+"$", "-test.count=1") //nolint:gosec // G702: re-runs this test binary with its own test name
	cmd.Env = append(os.Environ(), InterruptChild+"=1", "TMPDIR="+t.TempDir())
	b, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) {
		t.Fatal(err)
	}
	return string(b), cmd.ProcessState.ExitCode()
}

// InterruptWhileHandingOver makes the next sidecar write in gitDir block for
// good, on a FIFO nobody opens for reading, and sends this process SIGINT once
// briefWritten says the brief is on disk. The brief is written just before the
// sidecar, so the signal lands in the middle of writing the handover.
func InterruptWhileHandingOver(t *testing.T, gitDir string, briefWritten func() bool) {
	t.Helper()
	if err := syscall.Mkfifo(wtsync.StatePath(gitDir)+".tmp", 0o600); err != nil {
		t.Fatal(err)
	}
	go func() {
		for !briefWritten() {
			time.Sleep(10 * time.Millisecond)
		}
		_ = syscall.Kill(os.Getpid(), syscall.SIGINT)
	}()
}

// AssertInterruptFreesSyncLock checks that a command interrupted while it
// holds a worktree's wt-sync.lock takes the lock with it. start, called in a
// child process, sets the worktree up and returns its path and the command,
// which must block once it holds the lock.
func AssertInterruptFreesSyncLock(t *testing.T, start func() (path string, command func())) {
	t.Helper()
	const held = "interrupted holding "
	if os.Getenv(InterruptChild) == "" {
		out, status := InterruptedChild(t)
		_, after, found := strings.Cut(out, held)
		lock, _, _ := strings.Cut(after, "\n")
		if !found || status != kit.InterruptStatus {
			t.Fatalf("status %d; the command was not interrupted holding the lock:\n%s", status, out)
		}
		if Exists(lock) {
			t.Errorf("the interrupted command left %s\n%s", lock, out)
		}
		return
	}
	path, command := start()
	gitDir, err := wtsync.GitDir(path)
	if err != nil {
		t.Fatal(err)
	}
	lock := filepath.Join(gitDir, wtsync.LockName)
	go func() {
		for !Exists(lock) {
			time.Sleep(10 * time.Millisecond)
		}
		fmt.Fprintln(os.Stderr, held+lock)
		_ = syscall.Kill(os.Getpid(), syscall.SIGINT)
	}()
	command()
	t.Fatal("the command returned")
}

// InterruptedObject is the stdout of a --json command that a child process
// (InterruptedChild) interrupts at a chosen step. It holds the signal handler
// in writing the result object, so that a run that goes on past the signal
// changes something the object does not say.
type InterruptedObject struct {
	writing chan struct{}
	once    sync.Once
}

// NewInterruptedObject is an InterruptedObject no signal has come to yet.
func NewInterruptedObject() *InterruptedObject {
	return &InterruptedObject{writing: make(chan struct{})}
}

// Interrupt sends this process SIGINT and returns once the handler has read
// what it reports. The run calls it from a hook.
func (o *InterruptedObject) Interrupt() {
	_ = syscall.Kill(os.Getpid(), syscall.SIGINT)
	<-o.writing
}

func (o *InterruptedObject) Write(p []byte) (int, error) {
	o.once.Do(func() {
		close(o.writing)
		time.Sleep(time.Second)
	})
	return os.Stdout.Write(p)
}

// InterruptedResult is InterruptedChild for a child that writes its result to
// an InterruptedObject: it decodes that into result, once it matches the schema
// and the child has ended as interrupted.
func InterruptedResult(t *testing.T, schema string, result any) {
	t.Helper()
	out, status := InterruptedChild(t)
	if status != kit.InterruptStatus {
		t.Fatalf("status %d:\n%s", status, out)
	}
	object := objectOf(t, out)
	ValidateJSON(t, schema, object)
	if err := json.Unmarshal(object, result); err != nil {
		t.Fatal(err)
	}
}

// objectOf is the one JSON object among what an interrupted child printed.
func objectOf(t *testing.T, out string) []byte {
	t.Helper()
	_, object, found := strings.Cut(out, "{\n")
	object, _, ended := strings.Cut(object, "\n}")
	if !found || !ended {
		t.Fatalf("no result object:\n%s", out)
	}
	return []byte("{\n" + object + "\n}\n")
}
