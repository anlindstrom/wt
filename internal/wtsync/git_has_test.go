package wtsync

import (
	"path/filepath"
	"testing"

	"github.com/anlindstrom/wt/internal/gittest"
)

// A commit that lacks a script is one thing, a commit git cannot read
// another: taken for the first, a check would be owed "because the commit
// predates the script". A submodule's entry is no script.
func TestGitHasFailsOnATreeItCannotRead(t *testing.T) {
	t.Parallel()
	parent, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dir := gittest.NewRepo(t, parent, "repo")
	gittest.WriteExecutable(t, filepath.Join(dir, "bin", "check.sh"), "#!/bin/sh\n")
	gitIn(t, dir, "add", "-A")
	gitIn(t, dir, "update-index", "--add", "--cacheinfo", "160000,2222222222222222222222222222222222222222,sub")
	gitIn(t, dir, "commit", "-q", "-m", "chore: the check")
	for p, want := range map[string]bool{"bin/check.sh": true, "bin/none.sh": false, "sub": false} {
		if has, err := gitHas(dir, "HEAD", p); err != nil || has != want {
			t.Errorf("gitHas %s = %v, %v; want %v", p, has, err, want)
		}
	}
	if has, err := gitHas(dir, "no-such-ref", "bin/check.sh"); err != nil || has {
		t.Errorf("gitHas at a ref that is not there = %v, %v; want false", has, err)
	}
	corruptObject(t, dir, gitIn(t, dir, "rev-parse", "HEAD:bin"))
	if has, err := gitHas(dir, "HEAD", "bin/check.sh"); err == nil {
		t.Fatalf("gitHas under a tree git cannot read = %v, want an error", has)
	}
}
