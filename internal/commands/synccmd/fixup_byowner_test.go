package synccmd

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/anlindstrom/wt/internal/commands/kit"
	"github.com/anlindstrom/wt/internal/commands/testkit"
	"github.com/anlindstrom/wt/internal/gittest"
	"github.com/anlindstrom/wt/internal/wtsync"
)

// allocating asks for a temporary directory, as the command may while a signal
// is ending it, when the handler first says something.
type allocating struct {
	repo string
	once sync.Once
}

func (a *allocating) Write(p []byte) (int, error) {
	a.once.Do(func() {
		made := make(chan struct{})
		go func() {
			if held, _, _ := wtsync.HoldIndex(a.repo); held != nil {
				held.Release()
			}
			close(made)
		}()
		select {
		case <-made:
			fmt.Println("ALLOCATED")
		case <-time.After(time.Second):
		}
	})
	return len(p), nil
}

// A signal queued as --by-owner turns to its two writes ends the command with
// the run's lock let go and its object printed, and no temporary directory is
// made once it is ending.
func TestFixupSignalAtTheHandoffLeavesNoLock(t *testing.T) {
	t.Parallel()
	if os.Getenv(testkit.InterruptChild) == "" {
		out, status := testkit.InterruptedChild(t)
		_, rest, found := strings.Cut(out, "FIXTURE ")
		if !found || status != kit.InterruptStatus || !strings.Contains(out, `"refusal": "interrupted; nothing is committed"`) {
			t.Fatalf("status %d:\n%s", status, out)
		}
		if strings.Contains(out, "ALLOCATED") {
			t.Error("a temporary directory was made while the signal was ending the command")
		}
		gitDir, _, _ := strings.Cut(rest, "\n")
		if _, err := os.Stat(filepath.Join(gitDir, wtsync.LockName)); err == nil {
			t.Errorf("%s is left", wtsync.LockName)
		}
		return
	}
	// The parent reads the repository after this process is gone, so it is
	// not under a directory the test removes.
	parent, err := os.MkdirTemp("", "handoff")
	if err != nil {
		t.Fatal(err)
	}
	repo := gittest.NewRepo(t, parent, "r")
	gittest.WriteFile(t, filepath.Join(repo, "f.txt"), "f\n")
	gittest.Git(t, repo, "add", "-A")
	gitDir := filepath.Join(repo, ".git")
	guard := &fixupGuard{}
	guard.watch(os.Stdout, io.Writer(&allocating{repo: repo}), FixupOptions{ByOwner: true, JSON: true})
	if _, err := wtsync.Acquire(gitDir, time.Now()); err != nil {
		t.Fatal(err)
	}
	fmt.Printf("FIXTURE %s\n", gitDir)
	guard.caught <- os.Interrupt
	guard.holdOff()
	t.Fatal("holdOff returned with a signal queued")
}
