package git

import (
	"go/ast"
	"go/token"
	"path/filepath"
	"slices"
	"strconv"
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

// rev-parse goes on from a full ref name that is not there to a tag or a branch
// that has the whole of it for its name. This finds a name that starts in the
// call; one held in a variable is for the reader.
func TestARefByItsFullNameIsReadThroughThisPackage(t *testing.T) {
	t.Parallel()
	eachSource(t, filepath.Join("..", ".."), func(rel string, fset *token.FileSet, file *ast.File) {
		if strings.HasPrefix(rel, "internal/git/") || slices.Contains([]string{"testkit", "synccmdtest"}, filepath.Base(filepath.Dir(rel))) {
			return
		}
		ast.Inspect(file, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok || !slices.ContainsFunc(call.Args, func(a ast.Expr) bool { return literal(a) == "rev-parse" }) {
				return true
			}
			for _, a := range call.Args {
				if sum, ok := a.(*ast.BinaryExpr); ok {
					a = sum.X
				}
				if strings.HasPrefix(literal(a), "refs/") {
					t.Errorf("%s: rev-parse of a full ref name: use git.Tip or git.Resolve", fset.Position(a.Pos()))
				}
			}
			return true
		})
	})
}

// literal is the value of a string literal, "" for any other expression.
func literal(e ast.Expr) string {
	lit, ok := e.(*ast.BasicLit)
	if !ok || lit.Kind != token.STRING {
		return ""
	}
	s, _ := strconv.Unquote(lit.Value)
	return s
}
