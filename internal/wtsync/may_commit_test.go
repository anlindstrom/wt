package wtsync

import (
	"path/filepath"
	"testing"

	"github.com/anlindstrom/wt/internal/gittest"
)

// git quotes a path with bytes outside ASCII unless asked for -z. A layer
// whose commit changes such a path under a committing step's glob is one the
// step may commit at.
func TestMayCommitAtReadsAPathGitWouldQuote(t *testing.T) {
	t.Parallel()
	parent, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dir := gittest.NewRepo(t, parent, "repo")
	base := gitIn(t, dir, "rev-parse", "HEAD")
	gittest.WriteFile(t, filepath.Join(dir, "gen", "spéc.json"), "{}\n")
	gitIn(t, dir, "add", "-A")
	gitIn(t, dir, "commit", "-q", "-m", "feat: the spec")
	tip := gitIn(t, dir, "rev-parse", "HEAD")
	cfg, err := Parse([]byte("defer:\n  - run: ./gen.sh\n    paths: [gen/**]\n    each: layer\n    commit: \"chore: regenerate\"\n"))
	if err != nil {
		t.Fatal(err)
	}
	o := &Reordered{Line: Line{Branch: "top", Head: tip, Base: base, Commits: []string{tip},
		Layers: []LineLayer{{Branch: "layer-a", Tip: tip, Count: 1}}}}
	may, err := MayCommitAt(dir, cfg, o, "layer-a")
	if err != nil || !may {
		t.Fatalf("MayCommitAt = %v, %v; want true: the layer changes gen/spéc.json", may, err)
	}
}
