package wtsync

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/anlindstrom/wt/internal/gittest"
)

// A tree with no such path, and a submodule's entry, have no file. A tree
// git cannot read is an error, and so is a file whose blob the store lacks:
// read as "no such file", the fixup analysis would answer from a file it
// never saw.
func TestBlobCacheTellsAnUnreadableTreeFromAnAbsentFile(t *testing.T) {
	t.Parallel()
	parent, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dir := gittest.NewRepo(t, parent, "repo")
	gittest.WriteFile(t, filepath.Join(dir, "src", "a.txt"), "a\n")
	gittest.WriteFile(t, filepath.Join(dir, "src", "gone.txt"), "gone\n")
	gitIn(t, dir, "add", "-A")
	gitIn(t, dir, "update-index", "--add", "--cacheinfo", "160000,2222222222222222222222222222222222222222,sub")
	gitIn(t, dir, "commit", "-q", "-m", "feat: a")
	tree := gitIn(t, dir, "rev-parse", "HEAD^{tree}")
	blobs := blobCache{dir: dir, got: map[string]*string{}}
	if got, err := blobs.file(tree, "src/a.txt"); err != nil || got == nil || *got != "a" {
		t.Fatalf("src/a.txt = %v, %v", got, err)
	}
	gone := gitIn(t, dir, "rev-parse", "HEAD:src/gone.txt")
	if err := os.Remove(filepath.Join(dir, ".git", "objects", gone[:2], gone[2:])); err != nil {
		t.Fatal(err)
	}
	if got, err := blobs.file(tree, "src/gone.txt"); err == nil {
		t.Errorf("src/gone.txt, whose blob the store lacks = %v, want an error", got)
	}
	for _, path := range []string{"src/none.txt", "sub"} {
		if got, err := blobs.file(tree, path); err != nil || got != nil {
			t.Errorf("%s = %v, %v; want no file", path, got, err)
		}
	}
	corruptObject(t, dir, gitIn(t, dir, "rev-parse", "HEAD:src"))
	fresh := blobCache{dir: dir, got: map[string]*string{}}
	if got, err := fresh.file(tree, "src/a.txt"); err == nil {
		t.Fatalf("src/a.txt under a tree git cannot read = %v, want an error", got)
	}
}

// corruptObject overwrites the loose object id of the repository in dir, so
// git fails to read it.
func corruptObject(t *testing.T, dir, id string) {
	t.Helper()
	object := filepath.Join(dir, ".git", "objects", id[:2], id[2:])
	if err := os.Chmod(object, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(object, []byte("not an object\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}
