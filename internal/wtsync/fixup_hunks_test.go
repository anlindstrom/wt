package wtsync

import (
	"path/filepath"
	"slices"
	"testing"

	"github.com/anlindstrom/wt/internal/gittest"
)

// A hunk is read the same whatever the person's git settings say: under
// diff.suppressBlankEmpty git prints a blank context line as an empty line,
// and a reader that takes it for no line looks for the fixup's context one
// line short, in the wrong place.
func TestFixupHunksReadABlankContextLineUnderSuppressBlankEmpty(t *testing.T) {
	t.Parallel()
	parent, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dir := gittest.NewRepo(t, parent, "repo")
	gittest.WriteFile(t, filepath.Join(dir, "f.txt"), "one\n\ntwo\nthree\n")
	gitIn(t, dir, "add", "-A")
	gitIn(t, dir, "commit", "-q", "-m", "feat: f")
	gittest.WriteFile(t, filepath.Join(dir, "f.txt"), "one\n\ntwo\nthree\nfour\n")
	gitIn(t, dir, "commit", "-q", "-am", "fixup! feat: f")
	gitIn(t, dir, "config", "diff.suppressBlankEmpty", "true")

	hunks, err := fixupHunks(dir, "HEAD", "f.txt")
	if err != nil {
		t.Fatal(err)
	}
	if len(hunks) != 1 {
		t.Fatalf("hunks = %+v, want one", hunks)
	}
	h := hunks[0]
	if want := []string{"", "two", "three"}; !slices.Equal(h.before, want) {
		t.Errorf("before = %q, want %q", h.before, want)
	}
	if want := []string{"four"}; !slices.Equal(h.added, want) || h.lines() != "5" {
		t.Errorf("added = %q at %s, want %q at 5", h.added, h.lines(), want)
	}
}
