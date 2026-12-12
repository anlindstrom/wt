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
