package gittest

import (
	"path/filepath"
	"strings"
	"testing"
)

// The subjects of a SignatureLine's commits.
const (
	SigExtra    = "feat: extra arg"
	SigSetupTwo = "test: setup two"
	SigFix      = "fixup! feat: extra arg"
)

// SigTmp is the branch at the top of a SignatureLine.
const SigTmp = "tmp/sig"

// Foo is Foo.java, whose make takes extra when extra is set.
func Foo(extra bool) string {
	if extra {
		return "class Foo {\n  void make(int x, int extra) {}\n}\n"
	}
	return "class Foo {\n  void make(int x) {}\n}\n"
}

// FooTest is FooTest.java with setup's argument, the call make(x) has in
// each test, and, with three, a third test that calls it, far from the rest.
func FooTest(setup, call string, three bool) string {
	pad := "\n  void p1() {}\n  void p2() {}\n  void p3() {}\n  void p4() {}\n  void p5() {}\n  void p6() {}\n  void p7() {}\n\n"
	s := "class FooTest {\n  void one() {\n    setup(" + setup + ");\n    " + call + ";\n  }\n" + pad +
		"  void two() {\n    " + call + ";\n  }\n" + pad
	if three {
		s += "  void three() {\n    " + call + ";\n  }\n"
	}
	return s + "}\n"
}

// SignatureLine is a stack held on one line whose fixup changes a call its
// target needs, one line below a line only a later commit edits:
//
//	l1  feat: extra arg (make(x) becomes make(x, extra) in Foo.java)
//	l2  test: setup two (setup(1) becomes setup(1, 2), above one() 's make(x))
//	tmp/sig  l2 plus "fixup! feat: extra arg", which updates FooTest.java's
//	    calls to make(x, extra); in its own worktree
//
// Without the fixup, l1 has a test that calls make(x) as it no longer is.
// Trunk moved after the base with a commit of its own. origin is the
// repository itself.
type SignatureLine struct {
	Dir     string
	Base    string
	Tips    map[string]string // each layer's tip, and tmp/sig's
	Paths   map[string]string // the worktree of a branch that has one
	Commits map[string]string // each commit of the line by its subject
}

// NewSignatureLine builds a SignatureLine in dir, a repository on main with
// at least one commit; yaml, when not empty, is committed on trunk after the
// base.
func NewSignatureLine(t testing.TB, dir, wtDir, yaml string) *SignatureLine {
	t.Helper()
	s := &SignatureLine{Dir: dir, Tips: map[string]string{}, Paths: map[string]string{}, Commits: map[string]string{}}
	write := func(rel, content string) { WriteFile(t, filepath.Join(dir, rel), content) }
	commit := func(msg string) {
		Git(t, dir, "add", "-A")
		Git(t, dir, "commit", "-q", "--no-verify", "-m", msg)
		s.Commits[msg] = Git(t, dir, "rev-parse", "HEAD")
	}
	branch := func(name string) {
		s.Tips[name] = Git(t, dir, "rev-parse", "HEAD")
		Git(t, dir, "branch", name)
	}
	write("Foo.java", Foo(false))
	write("FooTest.java", FooTest("1", "make(x)", false))
	commit("base")
	s.Base = s.Commits["base"]
	Git(t, dir, "checkout", "-q", "-b", SigTmp)
	write("Foo.java", Foo(true))
	commit(SigExtra)
	branch("l1")
	write("FooTest.java", FooTest("1, 2", "make(x)", false))
	commit(SigSetupTwo)
	branch("l2")
	write("FooTest.java", FooTest("1, 2", "make(x, extra)", false))
	commit(SigFix)
	s.Tips[SigTmp] = Git(t, dir, "rev-parse", "HEAD")
	Git(t, dir, "checkout", "-q", "main")
	if yaml != "" {
		write(".wt-sync.yaml", yaml)
		commit("chore: declare")
	}
	write("trunk.txt", "trunk\n")
	commit("feat: trunk's own")
	Git(t, dir, "remote", "add", "origin", dir)
	Git(t, dir, "fetch", "-q", "origin")
	path := filepath.Join(wtDir, strings.ReplaceAll(SigTmp, "/", "_"))
	Git(t, dir, "worktree", "add", "-q", path, SigTmp)
	s.Paths[SigTmp] = path
	return s
}
