package wtsync

import (
	"os"
	"path/filepath"
	"testing"
)

// With no list left, a layer ends here. A list that is there and cannot be
// read is an error, not "a layer ends here": a check stop would be taken for
// a layer's end.
func TestLayerEndsNextFailsOnAListItCannotRead(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if ends, err := layerEndsNext(dir); err != nil || !ends {
		t.Fatalf("with no list: %v, %v", ends, err)
	}
	gittestWrite(t, filepath.Join(dir, "git-rebase-todo"), "pick 1111111 feat: a\n")
	if ends, err := layerEndsNext(dir); err != nil || ends {
		t.Fatalf("before a pick: %v, %v", ends, err)
	}
	if err := os.Remove(filepath.Join(dir, "git-rebase-todo")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "git-rebase-todo"), 0o755); err != nil {
		t.Fatal(err)
	}
	if ends, err := layerEndsNext(dir); err == nil {
		t.Fatalf("a list that cannot be read: %v, want an error", ends)
	}
}
