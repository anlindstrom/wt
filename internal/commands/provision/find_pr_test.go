package provision

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/anlindstrom/wt/internal/commands/kit"
	"github.com/anlindstrom/wt/internal/commands/testkit"
	"github.com/anlindstrom/wt/internal/github"
)

// num is a pull request number no temporary path can contain.
const num = 2000000056

var bare, hash = strconv.Itoa(num), "#" + strconv.Itoa(num)

// prFixture is a repository with a worktree per spec.
func prFixture(t *testing.T, specs ...string) (*kit.Context, map[string]string) {
	t.Helper()
	root := testkit.RealTempDir(t)
	ctx, err := kit.Open(testkit.ManagedRepo(t, root, "demo"), io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	ctx.Roots = []string{root}
	paths := map[string]string{}
	for _, spec := range specs {
		paths[spec] = addWorktree(t, ctx, spec)
	}
	return ctx, paths
}

func addWorktree(t *testing.T, ctx *kit.Context, spec string) string {
	t.Helper()
	path, err := New(ctx, spec, NewOptions{NoSetup: true}, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	return path
}

// neighbour puts a second repository beside ctx's, with a worktree named for
// the number that no lookup may ever choose.
func neighbour(t *testing.T, ctx *kit.Context) {
	t.Helper()
	other, err := kit.Open(testkit.ManagedRepo(t, ctx.Roots[0], "other"), io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	addWorktree(t, other, "feat/"+bare)
}

// found is the one path pattern resolves to.
func found(t *testing.T, ctx *kit.Context, pattern string) string {
	t.Helper()
	got, err := kit.Find(ctx, pattern)
	if err != nil || len(got) != 1 {
		t.Fatalf("Find(%q) = %+v, %v", pattern, got, err)
	}
	return got[0].Path
}

func findFails(t *testing.T, ctx *kit.Context, pattern string, want ...string) {
	t.Helper()
	got, err := kit.Find(ctx, pattern)
	if err == nil {
		t.Fatalf("Find(%q) = %+v, want an error", pattern, got)
	}
	for _, w := range want {
		if !strings.Contains(err.Error(), w) {
			t.Errorf("Find(%q) error %q lacks %q", pattern, err, w)
		}
	}
	if strings.Contains(err.Error(), "\n") {
		t.Errorf("Find(%q) error is more than one line: %q", pattern, err)
	}
}

func asked(t *testing.T, log string) int {
	t.Helper()
	data, err := os.ReadFile(log)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return strings.Count(string(data), "\n")
}

// The PR's head branch decides, never a name that looks like the number.
func TestFindPRNumberResolvesTheHeadBranchWorktree(t *testing.T) {
	t.Parallel()
	ctx, paths := prFixture(t, "feat/login", "feat/pr-"+bare+"-unrelated")
	log := testkit.FakeGitHub(t, ctx, testkit.OpenPR(num, "feat_wt/login", "Login"))
	defer func() {
		if data, _ := os.ReadFile(log); !strings.Contains(string(data), "--repo github.com/t/demo") {
			t.Errorf("gh was not told which repository: %s", data)
		}
	}()
	for _, pattern := range []string{bare, hash} {
		if got := found(t, ctx, pattern); got != paths["feat/login"] {
			t.Errorf("Find(%q) = %s, want %s", pattern, got, paths["feat/login"])
		}
	}
}

func TestFindPRNumberOnTrunkIsTheMainCheckout(t *testing.T) {
	t.Parallel()
	ctx, _ := prFixture(t)
	testkit.FakeGitHub(t, ctx, testkit.OpenPR(num, "main", "From trunk"))
	if got := found(t, ctx, bare); got != ctx.Repo.MainRoot {
		t.Errorf("Find = %s, want the main checkout", got)
	}
}

func TestFindPRNumberWithoutAWorktreeNamesTheCheckout(t *testing.T) {
	t.Parallel()
	ctx, _ := prFixture(t, "feat/pr-"+bare+"-unrelated")
	testkit.FakeGitHub(t, ctx, testkit.OpenPR(num, "feat_wt/login", "Login"))
	findFails(t, ctx, bare, hash, "GH_REPO=github.com/t/demo wt pr checkout "+bare)
}

func TestFindUnknownPRNumberFallsBackWithinTheRepository(t *testing.T) {
	t.Parallel()
	ctx, paths := prFixture(t, "feat/issue-"+bare)
	neighbour(t, ctx)
	testkit.FakeGitHub(t, ctx)
	if got := found(t, ctx, bare); got != paths["feat/issue-"+bare] {
		t.Errorf("Find = %s, want the local worktree", got)
	}
	findFails(t, ctx, hash, "no pull request "+hash)

	empty, _ := prFixture(t)
	neighbour(t, empty)
	testkit.FakeGitHub(t, empty)
	findFails(t, empty, bare, "no pull request "+hash)
}

// A gh that failed did not say there is no such pull request.
func TestFindPRNumberFailsWhenGhFails(t *testing.T) {
	t.Parallel()
	ctx, _ := prFixture(t, "feat/issue-"+bare)
	testkit.FakeGitHubWith(t, ctx, `echo 'could not reach github.com' >&2; exit 1`)
	findFails(t, ctx, bare, "could not reach github.com")
	findFails(t, ctx, hash, "could not reach github.com")
}

func TestFindPRNumberWithoutGitHub(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		disable func(*kit.Context)
		why     string
	}{
		"off":   {func(c *kit.Context) { u := *c.UserConfig(); u.GitHub = false; c.User = &u }, "GitHub is off"},
		"no gh": {func(c *kit.Context) { testkit.StubGitHub(c, github.CLI{}, testkit.GhRepo, true) }, "gh is not on your PATH"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx, paths := prFixture(t, "feat/issue-"+bare, "feat/login")
			testkit.FakeGitHub(t, ctx)
			// A warm cache does not outlive the integration being off.
			pr := testkit.OpenPR(num, "feat_wt/login", "Login")
			kit.WritePRCache(ctx, testkit.GhRepo, map[string]*github.PR{pr.HeadRefName: &pr}, time.Now(), false)
			tc.disable(ctx)
			if got := found(t, ctx, bare); got != paths["feat/issue-"+bare] {
				t.Errorf("Find = %s, want the fuzzy match", got)
			}
			findFails(t, ctx, hash, tc.why)
		})
	}
}

func TestFindPRNumberAnswersFromTheCacheOfThisRemote(t *testing.T) {
	t.Parallel()
	ctx, paths := prFixture(t, "feat/login", "feat/cached")
	log := testkit.FakeGitHub(t, ctx, testkit.OpenPR(num, "feat_wt/login", "Login"))
	pr := testkit.OpenPR(num, "feat_wt/cached", "Cached")
	answers := map[string]*github.PR{pr.HeadRefName: &pr}

	elsewhere := testkit.GhRepo
	elsewhere.Slug = "t/elsewhere"
	kit.WritePRCache(ctx, elsewhere, answers, time.Now(), false)
	if got := found(t, ctx, bare); got != paths["feat/login"] {
		t.Errorf("another remote's cache answered: %s", got)
	}

	kit.WritePRCache(ctx, testkit.GhRepo, answers, time.Now(), false)
	before := asked(t, log)
	if got := found(t, ctx, bare); got != paths["feat/cached"] || asked(t, log) != before {
		t.Errorf("Find = %s after %d calls, want the cached branch and none", got, asked(t, log)-before)
	}
}

// A fork's "topic" is not this repository's "topic".
func TestFindForkPRNumberNeedsTheForksBranch(t *testing.T) {
	t.Parallel()
	ctx, paths := prFixture(t, "feat/topic")
	fork := testkit.OpenPR(num, "feat_wt/topic", "From a fork")
	fork.IsCrossRepository = true
	fork.HeadRepositoryOwner.Login = "robin"
	fork.HeadRepository.Name = "demo"
	testkit.FakeGitHub(t, ctx, fork)
	findFails(t, ctx, bare, "robin", "cannot tell")

	testkit.GitIn(t, ctx.Repo.MainRoot, "config", "branch.feat_wt/topic.remote", "https://github.com/robin/other.git")
	testkit.GitIn(t, ctx.Repo.MainRoot, "config", "branch.feat_wt/topic.merge", "refs/heads/feat_wt/topic")
	findFails(t, ctx, bare, "has no worktree here")
	testkit.GitIn(t, ctx.Repo.MainRoot, "config", "branch.feat_wt/topic.merge", "refs/pull/"+bare+"/head")
	findFails(t, ctx, bare, "has no worktree here")

	testkit.GitIn(t, ctx.Repo.MainRoot, "config", "branch.feat_wt/topic.remote", "https://github.com/robin/demo.git")
	testkit.GitIn(t, ctx.Repo.MainRoot, "config", "branch.feat_wt/topic.merge", "refs/heads/feat_wt/topic")
	if got := found(t, ctx, bare); got != paths["feat/topic"] {
		t.Errorf("Find = %s, want the fork's branch", got)
	}

	own := testkit.OpenPR(num+1, "feat_wt/topic", "Our own topic")
	testkit.FakeGitHub(t, ctx, own)
	findFails(t, ctx, strconv.Itoa(num+1), "has no worktree here")

	// A fork that takes no pushes is tracked by the pull request's ref.
	testkit.GitIn(t, ctx.Repo.MainRoot, "remote", "add", "origin", "https://github.com/t/demo.git")
	testkit.GitIn(t, ctx.Repo.MainRoot, "config", "branch.feat_wt/topic.remote", "origin")
	testkit.GitIn(t, ctx.Repo.MainRoot, "config", "branch.feat_wt/topic.merge", "refs/pull/"+bare+"/head")
	testkit.FakeGitHub(t, ctx, fork)
	if got := found(t, ctx, bare); got != paths["feat/topic"] {
		t.Errorf("Find = %s, want the branch on refs/pull/56/head", got)
	}
}

func TestFindPRNumberOutsideARepository(t *testing.T) {
	// Not parallel: sets environment variables for the whole test binary.
	root := testkit.RealTempDir(t)
	t.Setenv("WT_ROOTS", root)
	for _, name := range []string{"one", "two"} {
		ctx, err := kit.Open(testkit.ManagedRepo(t, root, name), io.Discard)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := New(ctx, "feat/issue-"+bare, NewOptions{NoSetup: true}, io.Discard); err != nil {
			t.Fatal(err)
		}
	}
	for _, pattern := range []string{bare, hash} {
		findFails(t, nil, pattern, "a PR number needs a repository: cd into one first")
	}
}

// The branch's own upstream, as its worktree reads it, decides.
func TestFindPRNumberReadsTheWorktreesUpstream(t *testing.T) {
	t.Parallel()
	ctx, paths := prFixture(t, "feat/topic", "feat/renamed")
	main := ctx.Repo.MainRoot
	testkit.FakeGitHub(t, ctx, testkit.OpenPR(num, "feat_wt/topic", "Topic"))
	testkit.GitIn(t, main, "remote", "add", "origin", "https://github.com/t/demo.git")
	testkit.GitIn(t, main, "config", "extensions.worktreeConfig", "true")
	set := func(spec, key, value string) {
		testkit.GitIn(t, paths[spec], "config", "--worktree", key, value)
	}

	set("feat/topic", "branch.feat_wt/topic.remote", "origin")
	set("feat/topic", "branch.feat_wt/topic.merge", "refs/heads/main")
	findFails(t, ctx, bare, "has no worktree here")

	// Git fetches from the first URL, rewritten by insteadOf.
	testkit.GitIn(t, main, "config", "url.https://github.com/t/other.git.insteadOf", "work:")
	testkit.GitIn(t, main, "remote", "add", "alias", "work:")
	testkit.GitIn(t, main, "remote", "add", "two", "https://github.com/t/other.git")
	testkit.GitIn(t, main, "remote", "set-url", "--add", "two", "https://github.com/t/demo.git")
	set("feat/topic", "branch.feat_wt/topic.merge", "refs/heads/feat_wt/topic")
	for _, remote := range []string{"alias", "two"} {
		set("feat/topic", "branch.feat_wt/topic.remote", remote)
		findFails(t, ctx, bare, "has no worktree here")
	}
	set("feat/topic", "branch.feat_wt/topic.remote", "origin")

	set("feat/topic", "branch.feat_wt/topic.merge", "refs/heads/feat_wt/topic")
	set("feat/renamed", "branch.feat_wt/renamed.remote", "origin")
	set("feat/renamed", "branch.feat_wt/renamed.merge", "refs/heads/feat_wt/topic")
	got, err := kit.Find(ctx, bare)
	if err != nil || len(got) != 2 {
		t.Fatalf("Find = %+v, %v, want both worktrees tracking the head", got, err)
	}

	if err := os.WriteFile(filepath.Join(main, ".git", "worktrees", "topic", "config.worktree"),
		[]byte("[broken\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	findFails(t, ctx, bare, "config")
}

// Digits that are no pull request number stay in this repository too.
func TestFindNumberOutOfRange(t *testing.T) {
	t.Parallel()
	ctx, _ := prFixture(t)
	neighbour(t, ctx)
	testkit.FakeGitHub(t, ctx)
	huge := strings.Repeat("7", 30)
	for _, pattern := range []string{"#0", "#3000000000", "#" + huge} {
		findFails(t, ctx, pattern, "is not a pull request number")
	}
	other, err := kit.Open(filepath.Join(ctx.Roots[0], "other"), io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	addWorktree(t, other, "feat/x"+huge)
	if got, err := kit.Find(ctx, huge); err != nil || len(got) != 0 {
		t.Errorf("Find(huge) = %+v, %v, want nothing from another repository", got, err)
	}
}

// A checkout that is not there cannot say what its branch tracks.
func TestFindPRNumberOnAMissingCheckout(t *testing.T) {
	t.Parallel()
	ctx, paths := prFixture(t, "feat/login")
	testkit.FakeGitHub(t, ctx, testkit.OpenPR(num, "feat_wt/login", "Login"))
	if err := os.Rename(paths["feat/login"], paths["feat/login"]+".moved"); err != nil {
		t.Fatal(err)
	}
	findFails(t, ctx, bare, "cannot tell")
}

func TestFindPRNumberUnlistedWorktreesAreUnknown(t *testing.T) {
	t.Parallel()
	ctx, _ := prFixture(t)
	testkit.FakeGitHub(t, ctx)
	broken := *ctx.Repo
	broken.MainRoot = filepath.Join(ctx.Roots[0], "gone")
	ctx.Repo = &broken
	for _, off := range []bool{false, true} {
		u := *ctx.UserConfig()
		u.GitHub = !off
		ctx.User = &u
		if _, err := kit.Find(ctx, bare); !errors.Is(err, kit.ErrPRUnknown) {
			t.Errorf("GitHub off=%v: err = %v, want ErrPRUnknown", off, err)
		}
	}
}

// A fork's cache entry from before wt read the head repository's name cannot
// answer.
func TestFindPRNumberAsksAgainOnAnIncompleteCacheEntry(t *testing.T) {
	t.Parallel()
	ctx, paths := prFixture(t, "feat/login")
	testkit.GitIn(t, ctx.Repo.MainRoot, "config", "branch.feat_wt/login.remote", "https://github.com/t/demo.git")
	testkit.GitIn(t, ctx.Repo.MainRoot, "config", "branch.feat_wt/login.merge", "refs/pull/"+bare+"/head")
	pr := testkit.OpenPR(num, "feat_wt/login", "Login")
	pr.IsCrossRepository = true
	pr.HeadRepositoryOwner.Login = "robin"
	log := testkit.FakeGitHub(t, ctx, pr)
	kit.WritePRCache(ctx, testkit.GhRepo, map[string]*github.PR{pr.HeadRefName: &pr}, time.Now(), false)
	if got := found(t, ctx, bare); got != paths["feat/login"] || asked(t, log) != 1 {
		t.Errorf("Find = %s after %d calls, want one live lookup", got, asked(t, log))
	}
}
