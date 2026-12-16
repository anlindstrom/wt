package kit

import (
	"testing"

	"github.com/anlindstrom/wt/internal/github"
)

// A pull request merged into a branch that is not trunk names it, as a
// stacked one does; one merged into trunk, or not merged, names nothing.
func TestMergedIntoNamesABaseThatIsNotTrunk(t *testing.T) {
	t.Parallel()
	trunks := []string{"main", "master"}
	for _, c := range []struct {
		state, base, want string
	}{
		{"MERGED", "feat_wt/parent", "feat_wt/parent"},
		{"MERGED", "master", ""},
		{"MERGED", "", ""},
		{"OPEN", "feat_wt/parent", ""},
		{"CLOSED", "feat_wt/parent", ""},
	} {
		pr := github.PR{Number: 1, State: c.state, BaseRefName: c.base}
		if got := MergedInto(pr, trunks); got != c.want {
			t.Errorf("%s into %q: %q, want %q", c.state, c.base, got, c.want)
		}
	}
}
