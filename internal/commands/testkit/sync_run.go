package testkit

import (
	"path/filepath"
	"testing"

	"github.com/anlindstrom/wt/internal/agents"
	"github.com/anlindstrom/wt/internal/git"
)

// GitAncestor is git.IsAncestor, its error the test's failure.
func GitAncestor(t *testing.T, dir, a, b string) bool {
	t.Helper()
	yes, err := git.IsAncestor(git.Opts{Dir: dir}, a, b)
	if err != nil {
		t.Fatal(err)
	}
	return yes
}

// IdleIn is one interactive session parked in path, as claude lists it: the
// cwd resolved.
func IdleIn(t *testing.T, path, name string) []agents.Agent {
	t.Helper()
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		t.Fatal(err)
	}
	return []agents.Agent{{ID: name, Name: name, Cwd: resolved, Kind: "interactive", Status: "idle"}}
}
