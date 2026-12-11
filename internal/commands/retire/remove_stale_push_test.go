package retire

import (
	"path/filepath"
	"slices"
	"testing"

	"github.com/anlindstrom/wt/internal/commands/kit"
	"github.com/anlindstrom/wt/internal/config"
	"github.com/anlindstrom/wt/internal/repo"
)

// A push setting git could not read is not a setting that is absent: the
// routes are unknown, and the removal refuses for that.
func TestStaleRoutesThatCannotBeReadAreAProblem(t *testing.T) {
	t.Parallel()
	ctx := &kit.Context{Repo: &repo.Repo{MainRoot: filepath.Join(t.TempDir(), "gone")}, Config: &config.Config{MainBranch: "main"}}
	p := Plan{planFacts: planFacts{Branch: "feature-a", KeepAs: "feature-a"}}
	p.readStale(ctx)
	codes := []string{}
	for _, pr := range p.problems() {
		codes = append(codes, pr.code)
	}
	if !slices.Contains(codes, "staleRoutesUnknown") {
		t.Errorf("problems %v, want staleRoutesUnknown", codes)
	}
}
