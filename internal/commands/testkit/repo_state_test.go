package testkit

import (
	"os"
	"path/filepath"
	"testing"
)

func TestMain(m *testing.M) { Main(m) }

func TestRepoStateSeesEveryPlaceAChangeCanLand(t *testing.T) {
	if testing.Short() {
		t.Skip("builds a repository")
	}
	t.Parallel()
	main := CommittedRepo(t, MinimalConf)
	GitIn(t, main, "add", "-A")
	GitIn(t, main, "commit", "-q", "-m", "configure")
	wt := filepath.Join(filepath.Dir(main), "feature")
	GitIn(t, main, "worktree", "add", "-q", "-b", "feature", wt)
	conf := filepath.Join(wt, "bin", "worktree", "worktree.conf")
	gitDir := GitOut(t, wt, "rev-parse", "--absolute-git-dir")

	state := RepoState(t, main)
	GitIn(t, wt, "status")
	if diff := StateDiff(state, RepoState(t, main)); diff != "" {
		t.Fatalf("a read changed the state:\n%s", diff)
	}
	write := func(path, content string) func() {
		return func() {
			if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, change := range []struct {
		what string
		make func()
	}{
		{"a ref outside refs/heads", func() { GitIn(t, main, "update-ref", "refs/wt-sync/feature/1", "HEAD") }},
		{"a worktree's HEAD", func() { GitIn(t, wt, "checkout", "-q", "--detach") }},
		{"a tracked file, same size", write(conf, "MAIN_BRANCH=\"mein\"\nBUILD_INIT_ENABLED=false\n")},
		{"the index", func() { GitIn(t, wt, "add", "-A") }},
		{"an untracked file", write(filepath.Join(wt, "new.txt"), "new\n")},
		{"the repository's config", func() { GitIn(t, main, "config", "branch.feature.wtPushTo", "origin") }},
		{"a lock in a worktree's git dir", write(filepath.Join(gitDir, "wt-sync.lock"), "{}\n")},
		{"wt's state in the common git dir", write(filepath.Join(main, ".git", "wt-pr-cache.json"), "{}\n")},
		{"an object", func() { GitIn(t, main, "hash-object", "-w", filepath.Join(wt, "new.txt")) }},
	} {
		change.make()
		next := RepoState(t, main)
		if StateDiff(state, next) == "" {
			t.Errorf("RepoState did not see a change to %s", change.what)
		}
		state = next
	}
}
