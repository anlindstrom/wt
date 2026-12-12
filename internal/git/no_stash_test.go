package git

import (
	"go/ast"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// stashUses returns "file:line" for every string literal in the non-test Go
// files under root that is the git word "stash" (alone, or as the first word
// of a command line). In the file named by allowed, only the classifier's
// own comparison, `sub == "stash"`, is let through: any other use there is
// reported too.
func stashUses(t *testing.T, root, allowed string) []string {
	t.Helper()
	var found []string
	eachSource(t, root, func(rel string, fset *token.FileSet, file *ast.File) {
		classifier := map[*ast.BasicLit]bool{}
		if rel == allowed {
			ast.Inspect(file, func(n ast.Node) bool {
				if b, ok := n.(*ast.BinaryExpr); ok && b.Op == token.EQL {
					if x, ok := b.X.(*ast.Ident); ok && x.Name == "sub" {
						if lit, ok := b.Y.(*ast.BasicLit); ok {
							classifier[lit] = true
						}
					}
				}
				return true
			})
		}
		eachString(file, func(lit *ast.BasicLit, s string) {
			if first, _, _ := strings.Cut(strings.TrimSpace(s), " "); first == "stash" && !classifier[lit] {
				found = append(found, rel+":"+strconv.Itoa(fset.Position(lit.Pos()).Line))
			}
		})
	})
	return found
}

// wt never touches the stash: it is shared by every worktree of a repository
// and a stash entry is work nothing else pins. The scenario tests check that
// a run leaves the stash list as it was; this one catches a new git call that
// no scenario reaches. Writes names "stash" to tell the
// read-only list and show from the rest, and is the only place that may.
func TestNoCodePassesStashToGit(t *testing.T) {
	t.Parallel()
	if got := stashUses(t, filepath.Join("..", ".."), "internal/git/writes.go"); len(got) != 0 {
		t.Fatalf("non-test code names git's stash: %v", got)
	}
}

func TestTheStashScanSeesAStashCallItWasNotToldToAllow(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	src := "package x\n\nfunc f(run func(...string)) { run(\"stash\", \"push\") }\n"
	if err := os.WriteFile(filepath.Join(dir, "x.go"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := stashUses(t, dir, "writes.go"); len(got) != 1 || got[0] != "x.go:3" {
		t.Fatalf("got %v, want x.go:3", got)
	}
	if got := stashUses(t, dir, "x.go"); len(got) != 1 {
		t.Fatalf("a call in the allowed file must be reported too: %v", got)
	}
}

func TestTheStashScanOnlyLetsTheClassifierThrough(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	src := "package x\n\nfunc ro(sub string) bool {\n\tswitch {\n\tcase sub == \"stash\":\n\t\treturn true\n\t}\n\treturn false\n}\n\nfunc bad(run func(...string)) { run(\"stash\", \"push\") }\n"
	if err := os.WriteFile(filepath.Join(dir, "writes.go"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := stashUses(t, dir, "writes.go"); len(got) != 1 || got[0] != "writes.go:11" {
		t.Fatalf("got %v, want only the call at writes.go:11", got)
	}
}
