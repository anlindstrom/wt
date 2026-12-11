package wtsync

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// The audit of a resolution reads the commits still to replay from the
// sequencer's list. An id there that names no commit is an error: left out,
// a commit to come that brings a dropped line back would not be looked at.
func TestTodoCommitsFailsOnAnIdThatNamesNoCommit(t *testing.T) {
	t.Parallel()
	_, wt, _ := runRepo(t, nil, []map[string]string{{"a.txt": "a2\n"}})
	sequencer, err := rebaseDir(wt)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(sequencer, 0o755); err != nil {
		t.Fatal(err)
	}
	head := gitIn(t, wt, "rev-parse", "HEAD")
	todo := filepath.Join(sequencer, "git-rebase-todo")
	gittestWrite(t, todo, "pick "+head[:12]+" branch 1\nbreak\n")
	if got, err := todoCommits(wt); err != nil || !slices.Equal(got, []string{head}) {
		t.Fatalf("todoCommits = %v, %v; want %s", got, err, head)
	}
	gittestWrite(t, todo, "pick "+head[:12]+" branch 1\nfixup -C 1111111111111111111111111111111111111111 # gone\n")
	if got, err := todoCommits(wt); err == nil {
		t.Fatalf("todoCommits = %v with an id that names no commit, want an error", got)
	}
}
