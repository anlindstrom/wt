package git

import (
	"go/ast"
	"go/token"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// Only this package asks git for ancestry or the common dir: IsAncestor and
// CommonDir tell a git that failed from an answer.
func TestAncestryAndTheCommonDirAreAskedThroughThisPackage(t *testing.T) {
	t.Parallel()
	var raw []string
	eachSource(t, filepath.Join("..", ".."), func(rel string, _ *token.FileSet, file *ast.File) {
		if strings.HasPrefix(rel, "internal/git/") {
			return
		}
		eachString(file, func(_ *ast.BasicLit, s string) {
			asks := strings.Contains(s, "--is-ancestor") || strings.Contains(s, "--git-common-dir")
			if asks && !slices.Contains(raw, rel) {
				raw = append(raw, rel)
			}
		})
	})
	if len(raw) > 0 {
		t.Errorf("asked raw in %v: use git.IsAncestor and git.CommonDir", raw)
	}
}
