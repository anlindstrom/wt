package provision

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/anlindstrom/wt/internal/commands/testkit"
	"github.com/anlindstrom/wt/internal/git"
	"github.com/anlindstrom/wt/internal/gittest"
)

// A setup that is between two files when the signal lands copies, links and
// makes nothing after it.
func TestSetupCopiesNothingAfterAnInterrupt(t *testing.T) {
	// In its own process: an interrupt parks every later change of its process.
	if gittest.OwnProcess(t) {
		return
	}
	from, to := t.TempDir(), t.TempDir()
	file, link := filepath.Join(from, "file"), filepath.Join(from, "link")
	testkit.MustWrite(t, file, "x")
	if err := os.Symlink("file", link); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(to)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = root.Close() }()
	git.Interrupt()
	before := gittest.Parked()
	go func() { _ = copyTree(file, root, "file") }()
	go func() { _ = copyTree(link, root, "link") }()
	go func() { _ = copyTree(from, root, "dir") }()
	go func() { _, _ = makeParents(to, filepath.Join(to, "a", "cache")) }()
	gittest.WaitParked(t, before, 4)
	if left, err := os.ReadDir(to); err != nil || len(left) != 0 {
		t.Errorf("after the interrupt: %v, %v", left, err)
	}
}
