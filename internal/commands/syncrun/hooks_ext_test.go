package syncrun_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A test hook declared beside the options gets copied from struct to struct by
// name. This checks where hooks are declared, not that every hop passes them.
func TestOnlyHooksTypesDeclareTestHooks(t *testing.T) {
	t.Parallel()
	for _, dir := range []string{".", "../synccmd", "../syncfix", "../../wtsync"} {
		files, err := filepath.Glob(filepath.Join(dir, "*.go"))
		if err != nil {
			t.Fatal(err)
		}
		for _, path := range files {
			if strings.HasSuffix(path, "_test.go") {
				continue
			}
			for _, field := range hookFieldsOutsideHooks(t, path) {
				t.Errorf("%s: %s is a test hook outside a Hooks type: put it in the package's Hooks", path, field)
			}
		}
	}
}

func hookFieldsOutsideHooks(t *testing.T, path string) []string {
	t.Helper()
	src, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	f, err := parser.ParseFile(token.NewFileSet(), path, src, 0)
	if err != nil {
		t.Fatal(err)
	}
	var found []string
	ast.Inspect(f, func(n ast.Node) bool {
		spec, ok := n.(*ast.TypeSpec)
		if !ok || strings.HasSuffix(spec.Name.Name, "Hooks") {
			return true
		}
		st, ok := spec.Type.(*ast.StructType)
		if !ok {
			return true
		}
		for _, field := range st.Fields.List {
			if _, isFunc := field.Type.(*ast.FuncType); !isFunc {
				continue
			}
			for _, name := range field.Names {
				if isHookName(name.Name) {
					found = append(found, spec.Name.Name+"."+name.Name)
				}
			}
		}
		return true
	})
	return found
}

func isHookName(name string) bool {
	for _, prefix := range []string{"After", "Before", "During", "Between"} {
		if strings.HasPrefix(name, prefix) {
			return true
		}
	}
	return false
}
