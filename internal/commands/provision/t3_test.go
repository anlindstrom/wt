package provision

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/anlindstrom/wt/internal/commands/testkit"
	"github.com/anlindstrom/wt/internal/gittest"
)

// t3Fixture is baseFixture with a T3 Code data directory of its own and the
// empty folder T3 makes for a thread before it runs the command.
type t3Fixture struct {
	*baseFixture
	root, settings string
}

func newT3Fixture(t *testing.T) *t3Fixture {
	t.Helper()
	f := &t3Fixture{baseFixture: newBaseFixture(t)}
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("T3CODE_HOME", filepath.Join(dir, "t3"))
	f.settings = filepath.Join(dir, "t3", "userdata", "settings.json")
	f.root = filepath.Join(dir, "worktrees", "demo", "t3-1a2b")
	if err := os.MkdirAll(f.root, 0o755); err != nil {
		t.Fatal(err)
	}
	return f
}

// request is what T3 sends for a thread of a project that is one repository.
func (f *t3Fixture) request(branch, base string) T3Request {
	return T3Request{ProjectRoot: f.main, Root: f.root, ProjectPath: f.root, Branch: branch, Base: base}
}

// another is request for a thread of its own, on branch t3/<name>.
func (f *t3Fixture) another(name, base string) T3Request {
	req := f.request("t3/"+name, base)
	req.Root += "-" + name
	req.ProjectPath = req.Root
	return req
}

func (f *t3Fixture) create(t *testing.T, req T3Request) (string, error) {
	t.Helper()
	var out bytes.Buffer
	err := T3Create(f.ctx(t), req, &out)
	return out.String(), err
}

func (f *t3Fixture) mustCreate(t *testing.T, req T3Request) string {
	t.Helper()
	out, err := f.create(t, req)
	if err != nil {
		t.Fatalf("T3Create: %v\n%s", err, out)
	}
	return out
}

// adoptable fails unless T3 would take the checkout at path: a worktree of
// the repository, registered at that very path, on the thread's branch.
func adoptable(t *testing.T, main, path, branch string) {
	t.Helper()
	gitDir := strings.TrimSpace(gittest.Git(t, path, "rev-parse", "--absolute-git-dir"))
	if filepath.Dir(gitDir) != filepath.Join(main, ".git", "worktrees") {
		t.Errorf("%s is a checkout of %s, not a worktree of %s", path, gitDir, main)
	}
	if listed := gittest.Git(t, main, "worktree", "list", "--porcelain"); !strings.Contains(listed, "worktree "+path+"\n") {
		t.Errorf("%s is not registered:\n%s", path, listed)
	}
	if got := gittest.Git(t, path, "branch", "--show-current"); strings.TrimSpace(got) != branch {
		t.Errorf("on %q, want %q", got, branch)
	}
}

func TestT3CreateCutsFromTrunkAsFetched(t *testing.T) {
	// In its own process: sets T3CODE_HOME.
	if gittest.OwnProcess(t) {
		return
	}
	f := newT3Fixture(t)
	f.moveOrigin(t, 2)
	f.mustCreate(t, f.request("t3/1a2b", "main"))
	adoptable(t, f.main, f.root, "t3/1a2b")
	if got, want := f.rev(t, f.root, "HEAD"), f.rev(t, f.other, "HEAD"); got != want {
		t.Errorf("cut from %s, want origin's %s", got, want)
	}
	for key, want := range map[string]string{
		"t3-merge-base":     "main",
		"t3-merge-base-ref": "refs/remotes/origin/main",
	} {
		if got := strings.TrimSpace(gittest.Git(t, f.main, "config", "branch.t3/1a2b."+key)); got != want {
			t.Errorf("%s is %q, want %q", key, got, want)
		}
	}
}

// Local trunk is behind origin's, so the bases that are trunk give origin's
// commit and the ones that name a commit of local trunk do not.
func TestT3CreateBases(t *testing.T) {
	// In its own process: sets T3CODE_HOME.
	if gittest.OwnProcess(t) {
		return
	}
	f := newT3Fixture(t)
	gittest.Git(t, f.other, "switch", "-q", "-c", "topic")
	gittest.Git(t, f.other, "commit", "-q", "--allow-empty", "-m", "topic")
	gittest.Git(t, f.other, "push", "-q", "origin", "topic", "topic:unseen")
	testkit.GitIn(t, f.main, "branch", "own")
	f.commitLocal(t, 1)
	gittest.Git(t, f.main, "push", "-q", "origin", "main")
	earlier := f.rev(t, f.main, "main~1")
	gittest.Git(t, f.other, "switch", "-q", "main")
	gittest.Git(t, f.other, "pull", "-q")
	f.moveOrigin(t, 2)
	topic, trunk := f.rev(t, f.other, "topic"), f.rev(t, f.other, "main")

	// origin/topic is known here by now, or the tag is what topic means.
	gittest.Git(t, f.main, "fetch", "-q", "origin", "topic")
	gittest.Git(t, f.main, "tag", "topic", "own")
	for _, c := range []struct{ name, base, want string }{
		// First: the cases after it bring local trunk up.
		{"commit", "main~1", earlier},
		{"none-is-trunk", "", trunk},
		{"head-is-trunk", "HEAD", trunk},
		{"full-ref", "refs/heads/main", trunk},
		{"local-only", "own", f.rev(t, f.main, "own")},
		{"origins", "origin/topic", topic},
		{"on-origin-only", "topic", topic},
		{"never-fetched", "unseen", topic},
		{"origins-commit", "origin/main~1", f.rev(t, f.other, "main~1")},
	} {
		req := f.another(c.name, c.base)
		f.mustCreate(t, req)
		if got := f.rev(t, req.Root, "HEAD"); got != c.want {
			t.Errorf("%s: cut from %s, want %s", c.name, got, c.want)
		}
	}
}

// A name T3 sends in full, and origin/<branch>, is that ref: not a local branch
// or a tag whose own name reads the same.
func TestT3CreateTakesAFullNameForThatRef(t *testing.T) {
	// In its own process: sets T3CODE_HOME.
	if gittest.OwnProcess(t) {
		return
	}
	f := newT3Fixture(t)
	f.moveOrigin(t, 2)
	trunk, decoy := f.rev(t, f.other, "main"), f.rev(t, f.main, "HEAD")
	for _, name := range []string{"origin/main", "refs/remotes/origin/main", trunk} {
		testkit.GitIn(t, f.main, "update-ref", "refs/heads/"+name, decoy)
	}
	testkit.GitIn(t, f.main, "tag", "noted")
	below := f.rev(t, f.other, "main~1")
	testkit.GitIn(t, f.main, "fetch", "-q", "origin", "main:two")
	testkit.GitIn(t, f.main, "tag", "v1", below)
	for _, name := range []string{"refs/tags/v1", below} {
		gittest.Git(t, f.other, "push", "-q", "origin", "main:refs/heads/"+name)
		testkit.GitIn(t, f.main, "update-ref", "refs/remotes/origin/"+name, trunk)
	}
	testkit.GitIn(t, f.main, "update-ref", "refs/heads/origin/local", decoy)
	for _, c := range []struct{ name, base, want string }{
		{"origins", "origin/main", trunk},
		{"origins-in-full", "refs/remotes/origin/main", trunk},
		{"id", trunk, trunk},
		{"local-in-full", "refs/heads/origin/main", decoy},
		{"local-only", "origin/local", decoy},
		{"below-local-in-full", "refs/heads/two~1", below},
		{"tag-in-full", "refs/tags/v1", below},
		{"id-origin-has-as-a-branch", below, below},
	} {
		req := f.another(c.name, c.base)
		f.mustCreate(t, req)
		if got := f.rev(t, req.Root, "HEAD"); got != c.want {
			t.Errorf("%s: cut from %s, want %s", c.name, got, c.want)
		}
	}
	if out, err := f.create(t, f.request("t3/1a2b", "refs/heads/noted")); err == nil {
		t.Errorf("a tag was taken for the branch refs/heads/noted:\n%s", out)
	}
	for _, gone := range []string{"refs/tags/gone", strings.Repeat("ab", 20), strings.Repeat("CD", 20)} {
		gittest.Git(t, f.other, "push", "-q", "origin", "main:refs/heads/"+gone)
		if out, err := f.create(t, f.request("t3/1a2b", gone)); err == nil {
			t.Errorf("origin's branch %s was taken for what it is named like, which is not here:\n%s", gone, out)
		}
	}
}

// A clone that tracks one branch only has no origin/<branch> to say that its
// own copy of another is behind.
func TestT3CreateRefreshesABranchOriginIsNotTrackedFor(t *testing.T) {
	// In its own process: sets T3CODE_HOME.
	if gittest.OwnProcess(t) {
		return
	}
	f := newT3Fixture(t)
	gittest.Git(t, f.main, "config", "remote.origin.fetch", "+refs/heads/main:refs/remotes/origin/main")
	gittest.Git(t, f.main, "branch", "topic")
	gittest.Git(t, f.other, "switch", "-q", "-c", "topic")
	gittest.Git(t, f.other, "commit", "-q", "--allow-empty", "-m", "topic")
	gittest.Git(t, f.other, "push", "-q", "origin", "topic")
	f.mustCreate(t, f.request("t3/1a2b", "topic"))
	if got, want := f.rev(t, f.root, "HEAD"), f.rev(t, f.other, "topic"); got != want {
		t.Errorf("cut from %s, want origin's %s", got, want)
	}
}

// T3 compares with the ref recorded here, so a branch cut from local trunk
// must not be compared with an origin/main that lacks trunk's own commits.
func TestT3CreateRecordsTheBaseItCutFrom(t *testing.T) {
	// In its own process: sets T3CODE_HOME.
	if gittest.OwnProcess(t) {
		return
	}
	f := newT3Fixture(t)
	f.commitLocal(t, 1)
	f.mustCreate(t, f.request("t3/1a2b", "main"))
	if got := gittest.Git(t, f.main, "config", "--get-regexp", `^branch\.t3/1a2b\.t3-`); strings.TrimSpace(got) != "branch.t3/1a2b.t3-merge-base main\nbranch.t3/1a2b.t3-merge-base-ref refs/heads/main" {
		t.Errorf("recorded:\n%s", got)
	}
}

// T3 deletes the branch of a thread that is cancelled, so a new thread must
// not take over a branch that is there.
func TestT3CreateRefusesATakenBranchForANewThread(t *testing.T) {
	// In its own process: sets T3CODE_HOME.
	if gittest.OwnProcess(t) {
		return
	}
	f := newT3Fixture(t)
	req := f.request("t3/1a2b", "main")
	gittest.Git(t, f.main, "branch", req.Branch)
	refused := func(when string) {
		if out, err := f.create(t, req); err == nil || !strings.Contains(err.Error(), "already exists") {
			t.Errorf("%s: err = %v\n%s", when, err, out)
		}
	}
	refused("a branch alone")

	gittest.Git(t, f.main, "worktree", "add", "-q", f.root, req.Branch)
	if err := os.RemoveAll(f.root); err != nil {
		t.Fatal(err)
	}
	refused("a branch whose worktree folder is gone")
}

// A rebuild whose branch is on two remotes fails, and T3 then picks the newer
// itself. A fresh branch from trunk would hide the work.
func TestT3CreateDoesNotReplacePublishedWork(t *testing.T) {
	// In its own process: sets T3CODE_HOME.
	if gittest.OwnProcess(t) {
		return
	}
	f := newT3Fixture(t)
	gittest.Git(t, f.main, "remote", "add", "fork", t.TempDir())
	for _, remote := range []string{"origin", "fork"} {
		gittest.Git(t, f.main, "update-ref", "refs/remotes/"+remote+"/t3/1a2b", "main")
	}
	if out, err := f.create(t, f.request("t3/1a2b", "")); err == nil || !strings.Contains(err.Error(), "more than one remote") {
		t.Errorf("err = %v\n%s", err, out)
	}
	gittest.Git(t, f.main, "update-ref", "refs/remotes/origin/topic", "main")
	if out, err := f.create(t, f.request("origin/topic", "")); err == nil {
		t.Errorf("a branch named as origin's was made again:\n%s", out)
	}
}

// An unknown base is refused, and one that reads as an option or a refspec
// never reaches git fetch as one.
func TestT3CreateRefusesABaseThatIsNone(t *testing.T) {
	// In its own process: sets T3CODE_HOME.
	if gittest.OwnProcess(t) {
		return
	}
	f := newT3Fixture(t)
	touched := filepath.Join(t.TempDir(), "touched")
	for _, base := range []string{
		"nowhere",
		"--upload-pack=touch " + touched,
		"origin/--upload-pack=touch " + touched,
		"+main:refs/heads/written",
		"origin/main:refs/heads/written",
	} {
		if out, err := f.create(t, f.request("t3/1a2b", base)); err == nil {
			t.Errorf("base %q was taken:\n%s", base, out)
		}
	}
	if _, err := os.Stat(touched); err == nil {
		t.Error("a base ran as an option of git fetch")
	}
	if got := strings.Fields(gittest.Git(t, f.main, "for-each-ref", "--format=%(refname:short)", "refs/heads")); len(got) != 1 {
		t.Errorf("a refused create left branches: %q", got)
	}
}

// T3 runs the command again, with no base, when the folder went missing: the
// branch keeps its commits, and the checkout is provisioned although T3's own
// setup script provisions new ones, because it does not run for a rebuild.
func TestT3CreateRebuildsAMissingFolder(t *testing.T) {
	// In its own process: sets T3CODE_HOME.
	if gittest.OwnProcess(t) {
		return
	}
	f := newT3Fixture(t)
	gittest.WriteFile(t, f.settings, `{"projectSettingsFolded":true,"defaultProjectScripts":[{"command":"wt setup --source t3","runOnWorktreeCreate":true}]}`)
	if out := f.mustCreate(t, f.request("t3/1a2b", "main")); strings.Contains(out, "Worktree setup complete") {
		t.Errorf("provisioned what T3's setup script provisions:\n%s", out)
	}
	testkit.GitIn(t, f.root, "commit", "-q", "--allow-empty", "-m", "work")
	testkit.GitIn(t, f.root, "branch", "-m", "t3_wt/named")
	work := f.rev(t, f.root, "HEAD")

	for _, left := range []string{"no folder", "an empty folder"} {
		if err := os.RemoveAll(f.root); err != nil {
			t.Fatal(err)
		}
		if left == "an empty folder" {
			if err := os.Mkdir(f.root, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		out := f.mustCreate(t, f.request("t3_wt/named", ""))
		adoptable(t, f.main, f.root, "t3_wt/named")
		if got := f.rev(t, f.root, "HEAD"); got != work {
			t.Errorf("%s: rebuilt at %s, want the branch's %s", left, got, work)
		}
		if !strings.Contains(out, "Worktree setup complete") {
			t.Errorf("%s: the rebuilt checkout was not provisioned:\n%s", left, out)
		}
	}

	testkit.WriteFile(t, f.root, "scratch.txt", "mine\n")
	f.mustCreate(t, f.request("t3_wt/named", ""))
	if _, err := os.Stat(filepath.Join(f.root, "scratch.txt")); err != nil {
		t.Error("a checkout that was there was made again")
	}
}

// Taking over a stale registration forces git past its own check that the
// branch is not checked out elsewhere, so wt makes that check.
func TestT3CreateDoesNotCheckABranchOutTwice(t *testing.T) {
	// In its own process: sets T3CODE_HOME.
	if gittest.OwnProcess(t) {
		return
	}
	f := newT3Fixture(t)
	f.mustCreate(t, f.request("t3/1a2b", "main"))
	if err := os.RemoveAll(f.root); err != nil {
		t.Fatal(err)
	}
	elsewhere := filepath.Join(t.TempDir(), "elsewhere")
	testkit.GitIn(t, f.main, "worktree", "add", "-q", "-b", "taken", elsewhere)
	if out, err := f.create(t, f.request("taken", "")); err == nil || !strings.Contains(err.Error(), "elsewhere") {
		t.Errorf("err = %v\n%s", err, out)
	}
}

// Without T3's setup script nothing else provisions, so the command does, and
// a provisioning that fails is a worktree T3 should not start an agent in.
func TestT3CreateProvisionsWhereT3DoesNot(t *testing.T) {
	// In its own process: sets T3CODE_HOME.
	if gittest.OwnProcess(t) {
		return
	}
	f := newT3Fixture(t)
	script := filepath.Join(f.main, "bin", "worktree", "provision.sh")
	gittest.WriteExecutable(t, script, "#!/bin/sh\ntouch provisioned\n")
	f.mustCreate(t, f.request("t3/1a2b", "main"))
	if _, err := os.Stat(filepath.Join(f.root, "provisioned")); err != nil {
		t.Error("provision.sh did not run in the new checkout")
	}

	gittest.WriteExecutable(t, script, "#!/bin/sh\nexit 3\n")
	if _, err := f.create(t, f.another("failing", "main")); err == nil {
		t.Error("a failed provision.sh passed for a worktree")
	}
}

// A project beside two repositories, one inside the other and listed first.
// T3's folder mirrors the one that holds them all, and where the base is
// missing, the project's own included, the branch starts from trunk.
func TestT3CreateChecksOutTheOtherRepositories(t *testing.T) {
	// In its own process: sets T3CODE_HOME.
	if gittest.OwnProcess(t) {
		return
	}
	f := newT3Fixture(t)
	parent := filepath.Dir(f.main)
	web := gittest.NewRepo(t, parent, "web")
	gittest.Git(t, web, "commit", "-q", "--allow-empty", "-m", "web")
	lib := gittest.NewRepo(t, web, "lib")
	gittest.Git(t, lib, "commit", "-q", "--allow-empty", "-m", "lib")
	gittest.Git(t, lib, "switch", "-q", "-c", "own")
	gittest.Git(t, lib, "commit", "-q", "--allow-empty", "-m", "own")

	req := f.request("t3/1a2b", "own")
	req.ProjectPath = filepath.Join(f.root, filepath.Base(f.main))
	req.Repositories = []string{lib, web}
	f.mustCreate(t, req)
	adoptable(t, f.main, req.ProjectPath, "t3/1a2b")
	adoptable(t, web, filepath.Join(f.root, "web"), "t3/1a2b")
	adoptable(t, lib, filepath.Join(f.root, "web", "lib"), "t3/1a2b")
	if got, want := f.rev(t, filepath.Join(f.root, "web", "lib"), "HEAD"), f.rev(t, lib, "own"); got != want {
		t.Errorf("the one repository with the base was cut from %s, want %s", got, want)
	}

	again := req
	again.Branch, again.Base, again.Root = "t3/3c4d", "nowhere", f.root+"-2"
	again.ProjectPath = filepath.Join(again.Root, filepath.Base(f.main))
	if out, err := f.create(t, again); err == nil {
		t.Errorf("a base none of them has was taken:\n%s", out)
	}
}

// What the project has checked in may be a symlink where a repository goes.
func TestT3CreateStaysInTheThreadsFolder(t *testing.T) {
	// In its own process: sets T3CODE_HOME.
	if gittest.OwnProcess(t) {
		return
	}
	f := newT3Fixture(t)
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(f.main, "libs")); err != nil {
		t.Fatal(err)
	}
	gittest.Git(t, f.main, "add", "libs")
	gittest.Git(t, f.main, "commit", "-q", "-m", "link")
	inner := gittest.NewRepo(t, outside, "inner")
	gittest.Git(t, inner, "commit", "-q", "--allow-empty", "-m", "inner")

	req := f.request("t3/1a2b", "main")
	req.Repositories = []string{filepath.Join(f.main, "libs", "new")}
	if err := os.Rename(inner, filepath.Join(outside, "new")); err != nil {
		t.Fatal(err)
	}
	if out, err := f.create(t, req); err == nil || !strings.Contains(err.Error(), "outside the thread's folder") {
		t.Errorf("err = %v\n%s", err, out)
	}
}

func TestT3RequestFromEnv(t *testing.T) {
	t.Parallel()
	env := map[string]string{
		"T3_PROJECT_ROOT": "/src/demo", "T3_WORKTREE_ROOT": "/t3/x", "T3_WORKTREE_PROJECT_PATH": "/t3/x",
		"T3_WORKTREE_BRANCH": "t3/1a2b", "T3_WORKTREE_REPOSITORIES": "/src/a b\n/src/c",
	}
	r, err := T3RequestFromEnv(func(k string) string { return env[k] })
	if err != nil || len(r.Repositories) != 2 || r.Repositories[0] != "/src/a b" || r.Base != "" {
		t.Errorf("got %+v, %v", r, err)
	}
	delete(env, "T3_WORKTREE_BRANCH")
	if _, err := T3RequestFromEnv(func(k string) string { return env[k] }); err == nil {
		t.Error("a request without a branch was taken")
	}
}
