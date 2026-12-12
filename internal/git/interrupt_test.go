package git

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/anlindstrom/wt/internal/gittest"
)

// A run that is between two commands when the signal lands makes no change
// after it, and can still read.
func TestNoChangeStartsAfterAnInterrupt(t *testing.T) {
	// In its own process: an interrupt parks every later change of its process.
	if gittest.OwnProcess(t) {
		return
	}
	dir := newRepo(t)
	made := filepath.Join(t.TempDir(), "made")
	Interrupt()
	before := gittest.Parked()
	go func() { _, _ = Run(dir, "branch", "late") }()
	go func() { _, _, _ = RunBounded(time.Minute, exec.Command("touch", made)) }()
	gittest.WaitParked(t, before, 2)
	branches, err := Run(dir, "for-each-ref", "refs/heads/late")
	if err != nil || branches != "" {
		t.Errorf("after the interrupt: branches %q, %v", branches, err)
	}
	if _, err := os.Stat(made); err == nil {
		t.Error("a script ran after the interrupt")
	}
}
