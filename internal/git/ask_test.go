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

// git reads a full name that is not there among the tags and branches next.
func TestResolveOfAFullNameTakesThatRefAlone(t *testing.T) {
	t.Parallel()
	dir := newRepo(t)
	head, err := Run(dir, "rev-parse", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	const trunk, topic = "refs/remotes/origin/main", "refs/heads/topic"
	for _, args := range [][]string{
		{"tag", trunk}, {"branch", trunk}, {"branch", topic}, {"branch", "topic/below"},
		{"-c", "tag.gpgsign=false", "tag", "-a", "-m", "t", "noted"},
	} {
		if _, err := Run(dir, args...); err != nil {
			t.Fatal(err)
		}
	}
	odd := []string{"refs/heads/a@b", "refs/heads/a{b", "refs/heads/@", "refs/heads/a\u00a0b"}
	for _, name := range odd {
		if _, err := Run(dir, "tag", name); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range append([]string{trunk, topic, "refs/heads"}, odd...) {
		for _, rev := range []string{name, name + "^{commit}"} {
			if id, ok, err := Resolve(dir, rev); id != "" || ok || err != nil {
				t.Errorf("%s = %q, %v, %v; want none", rev, id, ok, err)
			}
		}
	}
	for _, name := range odd {
		if _, err := Tip(dir, name); err == nil || err.Error() != "there is no "+name {
			t.Errorf("Tip of %s = %v, want it missing", name, err)
		}
		if _, err := Run(dir, "update-ref", name, head); err != nil {
			t.Fatal(err)
		}
		if id, err := Tip(dir, name); id != head || err != nil {
			t.Errorf("Tip of %s = %q, %v; want %s", name, id, err, head)
		}
	}
	if id, ok, err := Resolve(dir, "refs/tags/noted^{commit}"); id != head || !ok || err != nil {
		t.Errorf("an annotated tag's commit = %q, %v, %v; want %s", id, ok, err, head)
	}
	if id, ok, err := Resolve(dir, "refs/tags/noted"); id == head || !ok || err != nil {
		t.Errorf("an annotated tag = %q, %v, %v; want the tag object", id, ok, err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".git", "refs", "tags", "broken"), []byte("not an id\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := Resolve(dir, "refs/tags"); ok || err != nil {
		t.Errorf("a folder with a broken ref in it = %v, %v; want none and no error", ok, err)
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
