package synccmdtest

import (
	"io"
	"path/filepath"
	"testing"

	"github.com/anlindstrom/wt/internal/commands/kit"
	"github.com/anlindstrom/wt/internal/commands/testkit"
	"github.com/anlindstrom/wt/internal/gittest"
)

// TrunkFixture is a main checkout on main with a bare origin of its own, both
// at the same commit, and a second clone that can move origin on. push
// commits n times in that clone and pushes; the main checkout then fetches.
type TrunkFixture struct {
	Ctx    *kit.Context
	Main   string
	Origin string
	Other  string
}

// NewTrunkFixture builds a TrunkFixture.
func NewTrunkFixture(t *testing.T) *TrunkFixture {
	t.Helper()
	built, _, move := gittest.Template(t, "TrunkFixture", 3, func(dirs []string) TrunkFixture {
		main := testkit.CommittedRepoIn(t, dirs[0], testkit.MinimalConf)
		testkit.GitIn(t, main, "add", "-A")
		testkit.GitIn(t, main, "commit", "-q", "-m", "configure")
		origin := gittest.WithOriginIn(t, main, dirs[1])
		other := filepath.Join(dirs[2], "other")
		testkit.GitIn(t, dirs[2], "clone", "-q", origin, other)
		testkit.GitIn(t, other, "config", "user.email", "t@example.com")
		testkit.GitIn(t, other, "config", "user.name", "T")
		return TrunkFixture{Main: main, Origin: origin, Other: other}
	})
	f := &TrunkFixture{Main: move(built.Main), Origin: move(built.Origin), Other: move(built.Other)}
	ctx, err := kit.Open(f.Main, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	f.Ctx = ctx
	return f
}

// AdvanceOrigin commits n times on origin's main and fetches it into the
// main checkout, leaving local main where it was.
func (f *TrunkFixture) AdvanceOrigin(t *testing.T, n int) string {
	t.Helper()
	testkit.GitIn(t, f.Other, "pull", "-q", "--ff-only")
	for i := 0; i < n; i++ {
		testkit.GitIn(t, f.Other, "commit", "-q", "--allow-empty", "-m", "origin moves")
	}
	testkit.GitIn(t, f.Other, "push", "-q", "origin", "main")
	testkit.GitIn(t, f.Main, "fetch", "-q", "origin")
	return testkit.GitOut(t, f.Main, "rev-parse", "origin/main")
}

// Local is the fixture's local main.
func (f *TrunkFixture) Local(t *testing.T) string {
	t.Helper()
	return testkit.GitOut(t, f.Main, "rev-parse", "refs/heads/main")
}
