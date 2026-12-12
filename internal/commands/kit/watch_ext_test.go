package kit_test

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/anlindstrom/wt/internal/commands/kit"
	"github.com/anlindstrom/wt/internal/commands/testkit"
	"github.com/anlindstrom/wt/internal/git"
)

func TestWatchSignalsSIGINTStatus(t *testing.T) {
	t.Parallel()
	watchSignalStatus(t, syscall.SIGINT)
}

func TestWatchSignalsSIGTERMStatus(t *testing.T) {
	t.Parallel()
	watchSignalStatus(t, syscall.SIGTERM)
}

func watchSignalStatus(t *testing.T, sig syscall.Signal) {
	t.Helper()
	if os.Getenv(testkit.InterruptChild) == "" {
		out, status := testkit.InterruptedChild(t)
		if status != 128+int(sig) || !strings.Contains(out, "interrupted") {
			t.Fatalf("signal %s: status %d, output %q", sig, status, out)
		}
		return
	}
	defer kit.WatchSignals(os.Stderr, nil)()
	if err := syscall.Kill(os.Getpid(), sig); err != nil {
		t.Fatal(err)
	}
	select {}
}

// tagWriter prefixes everything written through it, so the parent can tell
// which handler printed.
type tagWriter struct {
	tag string
	w   *os.File
}

func (t tagWriter) Write(p []byte) (int, error) {
	_, err := fmt.Fprintf(t.w, "%s%s", t.tag, p)
	return len(p), err
}

// Once the inner watch ends, the outer one is the one a signal finds again.
func TestWatchSignalsOuterActsAgainOnceTheInnerEnds(t *testing.T) {
	t.Parallel()
	if os.Getenv(testkit.InterruptChild) == "" {
		out, status := testkit.InterruptedChild(t)
		if status != kit.InterruptStatus || !strings.Contains(out, "OUTER\ninterrupted") || strings.Contains(out, "INNER") {
			t.Fatalf("status %d; want only the outer handler:\n%s", status, out)
		}
		return
	}
	defer kit.WatchSignals(tagWriter{tag: "OUTER", w: os.Stderr}, nil)()
	kit.WatchSignals(tagWriter{tag: "INNER", w: os.Stderr}, nil)()
	if err := syscall.Kill(os.Getpid(), syscall.SIGINT); err != nil {
		t.Fatal(err)
	}
	select {}
}

// A second signal ends the process while the first one's cleanup is stuck,
// and a --json run still gets its one object.
func TestWatchSignalsSecondSignalExitsAStuckCleanup(t *testing.T) {
	t.Parallel()
	const stuck = 3
	if os.Getenv(testkit.InterruptChild) == "" {
		out, status := testkit.InterruptedChild(t)
		if status != 128+int(syscall.SIGTERM) || !strings.Contains(out, "cleaning up") {
			t.Fatalf("status %d, want the second signal's %d; a %d is the cleanup still stuck:\n%s",
				status, 128+int(syscall.SIGTERM), stuck, out)
		}
		if strings.Count(out, "the object") != 1 {
			t.Errorf("the journal must write its object once:\n%s", out)
		}
		return
	}
	defer kit.SetInterruptJournal(objectOnce{})()
	defer kit.WatchSignals(os.Stderr, func(w io.Writer) string {
		fmt.Fprintln(w, "cleaning up")
		_ = syscall.Kill(os.Getpid(), syscall.SIGTERM)
		time.Sleep(20 * time.Second)
		os.Exit(stuck)
		return ""
	})()
	if err := syscall.Kill(os.Getpid(), syscall.SIGINT); err != nil {
		t.Fatal(err)
	}
	select {}
}

// A cleanup that never ends does not hold the process until somebody sends a
// second signal.
func TestWatchSignalsEndsAStuckCleanupAfterOneSignal(t *testing.T) {
	t.Parallel()
	const stuck = 3
	if os.Getenv(testkit.InterruptChild) == "" {
		if out, status := testkit.InterruptedChild(t); status != kit.InterruptStatus {
			t.Fatalf("status %d, want %d; a %d is the cleanup still stuck:\n%s", status, kit.InterruptStatus, stuck, out)
		}
		return
	}
	git.CleanupTimeout = 100 * time.Millisecond
	defer kit.WatchSignals(os.Stderr, func(io.Writer) string {
		time.Sleep(20 * time.Second)
		os.Exit(stuck)
		return ""
	})()
	if err := syscall.Kill(os.Getpid(), syscall.SIGINT); err != nil {
		t.Fatal(err)
	}
	select {}
}

// objectOnce is a --json run's journal, which says when it is finished.
type objectOnce struct{}

func (objectOnce) Interrupted(string, string) { fmt.Println("the object") }

// A hangup (a closed terminal, a dropped connection) ends a command as
// Ctrl-C does, cleanup included.
func TestWatchSignalsSIGHUPStatus(t *testing.T) {
	t.Parallel()
	if os.Getenv(testkit.InterruptChild) == "" && !slices.Contains(kit.EndingSignals(), os.Signal(syscall.SIGHUP)) {
		t.Skip("started with the hangup ignored") //skip-ok: the test binary runs under nohup or a runner that ignores SIGHUP, the child inherits that and wt leaves an ignored hangup ignored, so no hangup can end it
	}
	watchSignalStatus(t, syscall.SIGHUP)
}

// Started to outlive a hangup, as nohup starts a command, wt still does: the
// watch leaves a SIGHUP that was ignored at the start ignored.
func TestWatchSignalsLeavesAnIgnoredHangupIgnored(t *testing.T) {
	t.Parallel()
	if os.Getenv(testkit.InterruptChild) == "" {
		cmd := exec.Command("sh", "-c", `trap "" HUP; exec "$0" "$@"`, os.Args[0], "-test.run=^"+t.Name()+"$", "-test.count=1") //nolint:gosec // G204: re-runs this test binary with its own test name
		cmd.Env = append(os.Environ(), testkit.InterruptChild+"=1")
		out, err := cmd.CombinedOutput()
		if err != nil || !strings.Contains(string(out), "outlived the hangup") {
			t.Fatalf("%v:\n%s", err, out)
		}
		return
	}
	defer kit.WatchSignals(os.Stderr, nil)()
	if err := syscall.Kill(os.Getpid(), syscall.SIGHUP); err != nil {
		t.Fatal(err)
	}
	// A watch that took the hangup would exit from its handler within this.
	time.Sleep(300 * time.Millisecond)
	fmt.Fprintln(os.Stderr, "outlived the hangup")
}
