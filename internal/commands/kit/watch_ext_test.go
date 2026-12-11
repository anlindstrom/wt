package kit_test

import (
	"fmt"
	"io"
	"os"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/anlindstrom/wt/internal/commands/kit"
	"github.com/anlindstrom/wt/internal/commands/testkit"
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

// objectOnce is a --json run's journal, which says when it is finished.
type objectOnce struct{}

func (objectOnce) Interrupted(string, string) { fmt.Println("the object") }
