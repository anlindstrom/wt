package testkit

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/anlindstrom/wt/internal/commands/kit"
	"github.com/anlindstrom/wt/internal/gittest"
)

// SweepRepoWith is a main checkout on main with a bare origin beside it,
// fetched, origin/HEAD pointing at main, opened after all of that. It is built
// once for each conf and copied for each test.
func SweepRepoWith(t *testing.T, conf string) (ctx *kit.Context, main, origin string) {
	t.Helper()
	_, dirs, _ := gittest.Template(t, fmt.Sprintf("SweepRepo %q", conf), 2, func(dirs []string) struct{} {
		buildSweepRepo(t, conf, dirs[0], dirs[1])
		return struct{}{}
	})
	main, origin = filepath.Join(dirs[0], "demo"), filepath.Join(dirs[1], "origin.git")
	return openSweepRepo(t, main), main, origin
}

// buildSweepRepo puts SweepRepoWith's main checkout at parent/demo and its
// origin at originParent/origin.git, and returns the former.
func buildSweepRepo(t *testing.T, conf, parent, originParent string) (main string) {
	t.Helper()
	main = CommittedRepoIn(t, parent, conf)
	origin := filepath.Join(originParent, "origin.git")
	GitIn(t, main, "clone", "-q", "--bare", main, origin)
	GitIn(t, main, "remote", "add", "origin", origin)
	GitIn(t, main, "fetch", "-q", "origin")
	GitIn(t, main, "remote", "set-head", "origin", "main")
	return main
}

func openSweepRepo(t *testing.T, main string) *kit.Context {
	t.Helper()
	ctx, err := kit.Open(main, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	return ctx
}

// SweepRepo is SweepRepoWith the minimal configuration.
func SweepRepo(t *testing.T) (ctx *kit.Context, main, origin string) {
	t.Helper()
	return SweepRepoWith(t, MinimalConf)
}

// AddWork puts n empty commits on branch through update-ref, so no checkout
// moves. Messages are unique: two empty commits with the same parent, message
// and second would otherwise be the same commit.
func AddWork(t *testing.T, main, branch string, n int) {
	t.Helper()
	for i := 0; i < n; i++ {
		tree := GitOut(t, main, "rev-parse", branch+"^{tree}")
		c := GitOut(t, main, "commit-tree", "-p", branch, "-m", fmt.Sprintf("%s work %d", branch, i), tree)
		GitIn(t, main, "update-ref", "refs/heads/"+branch, c)
	}
}

// BranchWithWork cuts branch from main and gives it n commits of its own.
func BranchWithWork(t *testing.T, main, branch string, n int) {
	t.Helper()
	GitIn(t, main, "branch", branch, "main")
	AddWork(t, main, branch, n)
}

// LandOnMain merges branch into main and pushes, which is what merging its
// pull request amounts to.
func LandOnMain(t *testing.T, main, branch string) {
	t.Helper()
	GitIn(t, main, "merge", "-q", "--no-ff", "-m", "merge "+branch, branch)
	GitIn(t, main, "push", "-q", "origin", "main")
	GitIn(t, main, "fetch", "-q", "origin")
}

// Exists reports whether path exists.
func Exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}
