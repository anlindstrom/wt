package git

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestResolveTellsABrokenRefFromAMissingOne(t *testing.T) {
	// Not parallel: a git in another language must be read the same.
	t.Setenv("LC_ALL", "")
	t.Setenv("LANG", "de_DE.UTF-8")
	dir := newRepo(t)
	head, err := Run(dir, "rev-parse", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Run(dir, "symbolic-ref", "refs/heads/dangling", "refs/heads/gone"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".git", "refs", "heads", "broken"), []byte("not an id\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if id, ok, err := Resolve(dir, "refs/heads/main"); id != head || !ok || err != nil {
		t.Errorf("main = %q, %v, %v; want %s", id, ok, err, head)
	}
	for _, missing := range []string{"refs/heads/gone", "refs/heads/dangling"} {
		if _, ok, err := Resolve(dir, missing); ok || err != nil {
			t.Errorf("%s = %v, %v; want no commit and no error", missing, ok, err)
		}
	}
	if _, ok, err := Resolve(dir, "refs/heads/broken^{commit}"); ok || err == nil || !strings.HasPrefix(err.Error(), "refs/heads/broken is broken") {
		t.Errorf("a broken ref = %v, %v; want an error that names it", ok, err)
	}
}

func TestIsAncestorTellsNoFromAFailure(t *testing.T) {
	dir := newRepo(t)
	if _, err := Run(dir, "commit", "-q", "--allow-empty", "-m", "second"); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		ancestor, descendant string
		want, fails          bool
	}{
		{"HEAD~1", "HEAD", true, false},
		{"HEAD", "HEAD", true, false},
		{"HEAD", "HEAD~1", false, false},
		{"no-such-commit", "HEAD", false, true},
	} {
		if got, err := IsAncestor(Opts{Dir: dir}, c.ancestor, c.descendant); got != c.want || (err != nil) != c.fails {
			t.Errorf("IsAncestor %s %s = %v, %v; want %v, an error: %v", c.ancestor, c.descendant, got, err, c.want, c.fails)
		}
	}
}

func TestCommonDirOfALinkedWorktreeIsTheMainCheckouts(t *testing.T) {
	dir := newRepo(t)
	linked := filepath.Join(t.TempDir(), "linked")
	if _, err := Run(dir, "worktree", "add", "-q", linked); err != nil {
		t.Fatal(err)
	}
	want, err := filepath.EvalSymlinks(filepath.Join(dir, ".git"))
	if err != nil {
		t.Fatal(err)
	}
	for _, at := range []string{dir, linked} {
		if got, err := CommonDir(at); err != nil || got != want {
			t.Errorf("CommonDir %s = %q, %v; want %q", at, got, err, want)
		}
	}
}
