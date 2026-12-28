package repo

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/anlindstrom/wt/internal/gittest"
)

// sweepGit runs git in dir and returns trimmed stdout, failing the test on error.
func sweepGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	return gittest.Git(t, dir, args...)
}

// sweepFixture is a repository on main with one commit and a bare origin, fetched.
func sweepFixture(t *testing.T) (*Repo, string) {
	t.Helper()
	dir := gittest.NewRepo(t, t.TempDir(), "demo")
	gittest.WithOrigin(t, dir)
	r, err := Discover(dir)
	if err != nil {
		t.Fatal(err)
	}
	return r, dir
}

func TestBranchesReportsTipUpstreamAndGone(t *testing.T) {
	t.Parallel()
	r, dir := sweepFixture(t)
	sweepGit(t, dir, "branch", "old-idea")
	sweepGit(t, dir, "config", "branch.old-idea.remote", "origin")
	sweepGit(t, dir, "config", "branch.old-idea.merge", "refs/heads/old-idea")
	// A tag with the same name is what makes refname:short print heads/...
	sweepGit(t, dir, "tag", "old-idea")

	got, err := r.Branches()
	if err != nil {
		t.Fatal(err)
	}
	var idea *Branch
	for i := range got {
		if got[i].Name == "old-idea" {
			idea = &got[i]
		}
	}
	if idea == nil {
		t.Fatalf("old-idea not listed by its exact name: %+v", got)
	}
	if idea.Tip != sweepGit(t, dir, "rev-parse", "main") {
		t.Errorf("tip = %q", idea.Tip)
	}
	if idea.Upstream != "refs/remotes/origin/old-idea" || !idea.Gone {
		t.Errorf("want a configured, gone upstream: %+v", *idea)
	}
	if idea.Subject != "init" || idea.Date == "" {
		t.Errorf("want the tip's subject and date: %+v", *idea)
	}
}

func TestBranchesWithoutUpstreamIsNotGone(t *testing.T) {
	t.Parallel()
	r, dir := sweepFixture(t)
	sweepGit(t, dir, "branch", "wip")
	got, err := r.Branches()
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(got, func(b Branch) bool { return b.Name == "wip" })
	if i < 0 {
		t.Fatalf("wip is not listed: %+v", got)
	}
	if got[i].Gone || got[i].Upstream != "" {
		t.Errorf("a branch with no upstream is not gone: %+v", got[i])
	}
}

func TestMergedIntoListsBranchesReachableFromACommit(t *testing.T) {
	t.Parallel()
	r, dir := sweepFixture(t)
	sweepGit(t, dir, "branch", "done-work")
	tree := sweepGit(t, dir, "rev-parse", "main^{tree}")
	ahead := sweepGit(t, dir, "commit-tree", "-p", "main", "-m", "wip work", tree)
	sweepGit(t, dir, "branch", "wip", ahead)

	got, err := r.MergedInto(sweepGit(t, dir, "rev-parse", "main"))
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(got, "done-work") || !slices.Contains(got, "main") {
		t.Errorf("want done-work and main: %v", got)
	}
	if slices.Contains(got, "wip") {
		t.Errorf("wip has a commit main lacks: %v", got)
	}
}

func TestResolveRefAndHasRemote(t *testing.T) {
	t.Parallel()
	r, dir := sweepFixture(t)
	tip, ok, err := r.ResolveRef("refs/remotes/origin/main")
	if err != nil || !ok || tip != sweepGit(t, dir, "rev-parse", "main") {
		t.Errorf("origin/main = %q, %v, %v", tip, ok, err)
	}
	if _, ok, err := r.ResolveRef("refs/remotes/origin/nope"); ok || err != nil {
		t.Errorf("a missing ref = %v, %v; want false and no error", ok, err)
	}
	if !r.HasRemote("origin") || r.HasRemote("upstream") {
		t.Error("HasRemote: want origin and not upstream")
	}
}

// A git that fails is an error, never "names no commit".
func TestResolveRefFailingGitIsAnError(t *testing.T) {
	t.Parallel()
	r := &Repo{MainRoot: t.TempDir()}
	if _, ok, err := r.ResolveRef("refs/heads/main"); ok || err == nil {
		t.Errorf("outside a repository = %v, %v; want an error", ok, err)
	}
}

// A branch whose ref file git cannot read is there, and broken.
func TestABrokenBranchIsAnErrorNotMissing(t *testing.T) {
	t.Parallel()
	r, dir := sweepFixture(t)
	gittest.WriteFile(t, filepath.Join(dir, ".git", "refs", "heads", "broken"), "not an id\n")
	if _, ok, err := r.ResolveRef("refs/heads/broken"); ok || err == nil || !strings.Contains(err.Error(), "refs/heads/broken is broken") {
		t.Errorf("ResolveRef of a broken ref = %v, %v; want an error that says so", ok, err)
	}
	if found, err := r.LookupBranch("broken"); found || err == nil || !strings.Contains(err.Error(), "refs/heads/broken is broken") {
		t.Errorf("LookupBranch of a broken ref = %v, %v; want an error that says so", found, err)
	}
}

// A symref whose target was pruned still says which branch is trunk.
func TestOriginHeadReadsADanglingHead(t *testing.T) {
	t.Parallel()
	r, dir := sweepFixture(t)
	sweepGit(t, dir, "remote", "set-head", "origin", "main")
	if got, ok, err := r.OriginHead(); err != nil || !ok || got != "main" {
		t.Errorf("OriginHead = %q, %v, %v; want main", got, ok, err)
	}
	sweepGit(t, dir, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/integration")
	if got, ok, err := r.OriginHead(); err != nil || !ok || got != "integration" {
		t.Errorf("dangling OriginHead = %q, %v, %v; want integration", got, ok, err)
	}
	sweepGit(t, dir, "remote", "set-head", "origin", "--delete")
	if _, ok, err := r.OriginHead(); ok || err != nil {
		t.Errorf("no origin/HEAD = %v, %v; want false and no error", ok, err)
	}
}

// A git that fails is an error, never "origin has no HEAD".
func TestOriginHeadFailingGitIsAnError(t *testing.T) {
	t.Parallel()
	r := &Repo{MainRoot: t.TempDir()}
	if _, ok, err := r.OriginHead(); ok || err == nil {
		t.Errorf("outside a repository = %v, %v; want an error", ok, err)
	}
}

// A local ref named origin/<x> makes --short print remotes/origin/<x>.
func TestOriginHeadIsNotConfusedByASameNamedLocalRef(t *testing.T) {
	t.Parallel()
	r, dir := sweepFixture(t)
	sweepGit(t, dir, "remote", "set-head", "origin", "main")
	sweepGit(t, dir, "branch", "origin/main", "main")
	if got, ok, err := r.OriginHead(); err != nil || !ok || got != "main" {
		t.Errorf("OriginHead = %q, %v, %v; want main", got, ok, err)
	}
}

func TestDeleteBranchAtRefusesAMovedBranchAndCleansConfig(t *testing.T) {
	t.Parallel()
	r, dir := sweepFixture(t)
	sweepGit(t, dir, "branch", "done-work")
	sweepGit(t, dir, "config", "branch.done-work.remote", "origin")
	seen := sweepGit(t, dir, "rev-parse", "done-work")
	tree := sweepGit(t, dir, "rev-parse", "main^{tree}")
	moved := sweepGit(t, dir, "commit-tree", "-p", "done-work", "-m", "landed late", tree)
	sweepGit(t, dir, "update-ref", "refs/heads/done-work", moved)

	if err := r.DeleteBranchAt("done-work", seen, nil); err == nil {
		t.Fatal("a branch that moved since it was seen must not be deleted")
	}
	if !r.BranchExists("done-work") {
		t.Fatal("the refused delete removed the branch")
	}
	if err := r.DeleteBranchAt("done-work", moved, nil); err != nil {
		t.Fatalf("DeleteBranchAt at the current tip: %v", err)
	}
	if r.BranchExists("done-work") {
		t.Error("the branch should be gone")
	}
	if out, err := exec.Command("git", "-C", dir, "config", "branch.done-work.remote").Output(); err == nil {
		t.Errorf("branch config should be removed with the branch, still %q", out)
	}
}

func TestAppliedFindsEveryCommitUnderAnotherID(t *testing.T) {
	t.Parallel()
	r, dir := sweepFixture(t)
	commit := func(name string) {
		sweepGit(t, dir, "commit", "-q", "--allow-empty", "-m", name)
	}
	file := func(name string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(name+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		sweepGit(t, dir, "add", name)
		sweepGit(t, dir, "commit", "-q", "-m", name)
	}
	sweepGit(t, dir, "switch", "-q", "-c", "feat")
	file("a")
	file("b")
	sweepGit(t, dir, "switch", "-q", "main")
	file("trunk")
	sweepGit(t, dir, "cherry-pick", "main..feat")

	if !r.Applied("feat", "main") {
		t.Error("every commit of feat is on main under a new id")
	}
	if r.Applied("main", "main") {
		t.Error("a branch base contains is not this question")
	}
	// An empty commit on each side: git cherry pairs them, and the branch's
	// is still not on main.
	commit("trunk empty")
	sweepGit(t, dir, "switch", "-q", "feat")
	commit("empty")
	if r.Applied("feat", "main") {
		t.Error("an empty commit is not found on main by matching main's own empty commit")
	}
	sweepGit(t, dir, "reset", "-q", "--hard", "HEAD~1")
	sweepGit(t, dir, "merge", "-q", "--no-ff", "-m", "merge main", "main")
	if r.Applied("feat", "main") {
		t.Error("a merge commit can carry changes git cherry never compares")
	}
}

// A commit on trunk that differs from the branch's only in whitespace is not
// the same change: git cherry's patch id ignores whitespace, so Applied checks
// the patch byte for byte.
func TestAppliedKeepsABranchDifferingOnlyInWhitespace(t *testing.T) {
	t.Parallel()
	r, dir := sweepFixture(t)
	write := func(name, content, msg string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		sweepGit(t, dir, "add", name)
		sweepGit(t, dir, "commit", "-q", "-m", msg)
	}
	write("code.go", "package x\n", "base")
	sweepGit(t, dir, "switch", "-q", "-c", "feat")
	write("code.go", "package x\n\nfunc f() {\n\treturn\n}\n", "tabs")
	sweepGit(t, dir, "switch", "-q", "main")
	write("code.go", "package x\n\nfunc f() {\n    return\n}\n", "spaces")

	if r.Applied("feat", "main") {
		t.Error("a change trunk has only with other whitespace is not on trunk")
	}

	// The same change byte for byte, under another id, still is.
	sweepGit(t, dir, "reset", "-q", "--hard", "HEAD~1")
	write("other.txt", "trunk moved on\n", "trunk")
	sweepGit(t, dir, "cherry-pick", "main..feat")
	if !r.Applied("feat", "main") {
		t.Error("every commit of feat is on main under a new id")
	}
}
