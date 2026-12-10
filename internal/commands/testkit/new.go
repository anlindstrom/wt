package testkit

import (
	"path/filepath"
	"testing"
)

// CommittedRepo is FixtureRepo with an identity and one commit.
func CommittedRepo(t *testing.T, conf string) string {
	t.Helper()
	parent, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return CommittedRepoIn(t, parent, conf)
}

// CommittedRepoIn is CommittedRepo at parent/demo.
func CommittedRepoIn(t *testing.T, parent, conf string) string {
	t.Helper()
	main := FixtureRepoIn(t, parent, conf)
	GitIn(t, main, "config", "user.email", "t@example.com")
	GitIn(t, main, "config", "user.name", "T")
	GitIn(t, main, "commit", "-q", "--allow-empty", "-m", "init")
	return main
}
