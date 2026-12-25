package commands

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/anlindstrom/wt/internal/commands/kit"
	"github.com/anlindstrom/wt/internal/commands/provision"
	"github.com/anlindstrom/wt/internal/commands/provision/provisiontest"
	"github.com/anlindstrom/wt/internal/commands/testkit"
	"github.com/anlindstrom/wt/internal/jsonout/jsonouttest"
	"github.com/anlindstrom/wt/internal/repo"
)

// listJSON is `wt list --json` for ctx, validated against its schema.
func listJSON(t *testing.T, ctx *kit.Context, opts ListOptions) ListDocument {
	t.Helper()
	var out bytes.Buffer
	if err := ListJSON(ctx, nil, opts, &out); err != nil {
		t.Fatalf("ListJSON: %v\n%s", err, out.String())
	}
	testkit.ValidateJSON(t, "list", out.Bytes())
	var doc ListDocument
	if err := json.Unmarshal(out.Bytes(), &doc); err != nil {
		t.Fatal(err)
	}
	return doc
}

func worktreeAt(t *testing.T, doc ListDocument, path string) ListWorktree {
	t.Helper()
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range doc.Worktrees {
		if w.Path == resolved {
			return w
		}
	}
	t.Fatalf("no worktree at %s in %+v", resolved, doc.Worktrees)
	return ListWorktree{}
}

// orNull is an optional field as the tests compare it.
func orNull(s *string) string {
	if s == nil {
		return "<null>"
	}
	return *s
}

// Each worktree comes with its name, type, branch, commit and subject, and
// the main checkout first: a detached one names no work and no branch, but
// still its commit.
func TestListJSONNamesEveryWorktree(t *testing.T) {
	t.Parallel()
	main, wt := testkit.RepoWithWorktree(t, func(parent string) string {
		return filepath.Join(parent, "demo_wt", "feat_wt", "thing")
	})
	detached := filepath.Join(filepath.Dir(main), "elsewhere")
	testkit.GitIn(t, main, "worktree", "add", "-q", "--detach", detached)
	ctx, err := kit.Open(main, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	admin, err := repo.AdminDir(wt)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(admin, "wt-t3-threads"), []byte("t-1\nt-2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	doc := listJSON(t, ctx, ListOptions{NoPR: true})

	if got := worktreeAt(t, doc, wt).Threads; !slices.Equal(got, []string{"t-1", "t-2"}) {
		t.Errorf("t3Threads = %q", got)
	}
	if orNull(doc.Repo) != ctx.Repo.MainRoot || doc.Error != nil {
		t.Errorf("repo %s, error %s; want %s and none", orNull(doc.Repo), orNull(doc.Error), ctx.Repo.MainRoot)
	}
	if len(doc.Worktrees) != 3 || !doc.Worktrees[0].IsMain || doc.Worktrees[0].Layout != "main" {
		t.Fatalf("want the main checkout first of three: %+v", doc.Worktrees)
	}
	type fields struct{ work, typ, branch, head, subject, layout string }
	head := testkit.GitOut(t, main, "rev-parse", "HEAD")
	for path, want := range map[string]fields{
		wt:       {"thing", "feat", "feat_wt/thing", head, "init", "wt"},
		detached: {"<null>", "<null>", "<null>", head, "init", "foreign"},
	} {
		w := worktreeAt(t, doc, path)
		got := fields{orNull(w.Work), orNull(w.Type), orNull(w.Branch), orNull(w.Head), orNull(w.Subject), w.Layout}
		if got != want || w.IsMain || w.PullRequest != nil {
			t.Errorf("%s = %+v, isMain %v, pullRequest %+v; want %+v", path, got, w.IsMain, w.PullRequest, want)
		}
	}
}

// The layout is the one wt list marks the row with, for every layout there
// is: the look and the JSON come from one rule.
func TestListJSONLayoutIsTheMarkOfTheTable(t *testing.T) {
	// Not parallel: T3 Code's directory is found through T3CODE_HOME.
	data := t.TempDir()
	t.Setenv("T3CODE_HOME", data)
	main, _ := testkit.RepoWithWorktree(t, func(parent string) string {
		return filepath.Join(parent, "demo_wt", "feat_wt", "thing")
	})
	parent := filepath.Dir(main)
	for _, add := range [][]string{
		{"-b", "feat_wt/legacy", filepath.Join(parent, "demo-legacy")},
		{"-b", "feat_wt/superset", filepath.Join(parent, "demo_wt", "demo", "feat_wt", "superset")},
		{"-b", "t3_wt/thread", filepath.Join(data, "worktrees", "demo", "t3-0a1b2c3d")},
		{"--detach", filepath.Join(data, "worktrees", "demo", "t3-4e5f6a7b")},
		{"-b", "someone/branch", filepath.Join(parent, "plain")},
	} {
		testkit.GitIn(t, main, append([]string{"worktree", "add", "-q"}, add...)...)
	}
	ctx, err := kit.Open(main, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	doc := listJSON(t, ctx, ListOptions{NoPR: true})
	table := listing(t, ctx, ListOptions{NoPR: true, NoSessions: true})

	marks := map[string]string{"wt": "", "t3": "t", "superset": "s", "foreign": "!"}
	seen := map[string]bool{}
	for _, w := range doc.Worktrees[1:] {
		seen[w.Layout] = true
		mark, ok := marks[w.Layout]
		if !ok {
			t.Errorf("%s: layout %q", w.Path, w.Layout)
			continue
		}
		line := lineContaining(t, table, filepath.Base(w.Path))
		if got, _, _ := strings.Cut(line, " "); got != mark {
			t.Errorf("%s: --json says %s, wt list marks %q:\n%s", w.Path, w.Layout, got, line)
		}
	}
	for layout := range marks {
		if !seen[layout] {
			t.Errorf("no worktree in the %s layout: %+v", layout, doc.Worktrees)
		}
	}
	plain := worktreeAt(t, doc, filepath.Join(parent, "plain"))
	if orNull(plain.Work) != "someone/branch" || plain.Type != nil {
		t.Errorf("a branch off the convention: work %s, type %s; want the branch, no type", orNull(plain.Work), orNull(plain.Type))
	}
}

// The pull request on each branch comes with what its checks say, as the PR
// column marks them.
func TestListJSONCarriesThePullRequests(t *testing.T) {
	t.Parallel()
	ctx, _ := provisiontest.FourWorktreesWithChecks(t)
	doc := listJSON(t, ctx, ListOptions{})
	want := map[string]string{
		"fix_wt/passing": "passing", "fix_wt/failing": "failing",
		"fix_wt/running": "running", "fix_wt/unchecked": "<null>",
	}
	for _, w := range doc.Worktrees[1:] {
		pr := w.PullRequest
		if pr == nil {
			t.Errorf("%s: no pull request", orNull(w.Branch))
			continue
		}
		if got := orNull(pr.Checks); got != want[orNull(w.Branch)] || pr.State != "OPEN" || pr.Draft || pr.MergedInto != nil {
			t.Errorf("%s: %+v, checks %s; want checks %s, open", orNull(w.Branch), *pr, got, want[orNull(w.Branch)])
		}
	}
	if doc.PullRequestsError != nil || doc.ChecksError != nil {
		t.Errorf("pullRequestsError %s, checksError %s; want neither", orNull(doc.PullRequestsError), orNull(doc.ChecksError))
	}
}

// When GitHub shows the pull requests but not their checks, the pull requests
// are listed with null checks, and checksError says why.
func TestListJSONSaysWhyTheChecksAreMissing(t *testing.T) {
	t.Parallel()
	ctx, err := kit.Open(testkit.CommittedRepo(t, testkit.MinimalConf), io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	var errs bytes.Buffer
	if _, err := provision.New(ctx, "fix/failing", provision.NewOptions{}, &errs); err != nil {
		t.Fatal(err)
	}
	testkit.FakeGitHubWith(t, ctx, `case "$*" in *headCommit*)
  echo '{"data":{"repository":{"b0":{"nodes":[{"number":13,"headCommit":null}]}}},"errors":[{"type":"FORBIDDEN","path":["repository","b0","nodes",0,"headCommit"],"message":"Resource not accessible by personal access token"}]}'
  echo 'gh: Resource not accessible by personal access token' >&2
  exit 1 ;;
esac`, provisiontest.WithChecks(testkit.OpenPR(13, "fix_wt/failing", "Failing"), "FAILURE"))

	doc := listJSON(t, ctx, ListOptions{})
	pr := doc.Worktrees[1].PullRequest
	if pr == nil || pr.Number != 13 || pr.Checks != nil {
		t.Errorf("want #13 with null checks: %+v", pr)
	}
	if !strings.Contains(orNull(doc.ChecksError), "Resource not accessible") || doc.PullRequestsError != nil {
		t.Errorf("checksError %s, pullRequestsError %s; want why the checks are missing, and no failure",
			orNull(doc.ChecksError), orNull(doc.PullRequestsError))
	}
}

// --no-pr asks GitHub nothing; a gh that fails is said in pullRequestsError,
// and the worktrees are listed regardless.
func TestListJSONWithoutGitHub(t *testing.T) {
	t.Parallel()
	ctx, log := provisiontest.FourWorktreesWithChecks(t)
	calls := len(testkit.ArgvOf(t, log))
	doc := listJSON(t, ctx, ListOptions{NoPR: true})
	if got := testkit.ArgvOf(t, log); len(got) != calls {
		t.Errorf("--no-pr ran gh: %q", got[calls:])
	}
	for _, w := range doc.Worktrees {
		if w.PullRequest != nil {
			t.Errorf("--no-pr listed %+v", *w.PullRequest)
		}
	}

	ctx, _ = provisiontest.FourWorktreesWithChecks(t)
	testkit.FakeGitHubWith(t, ctx, `[ "$1 $2" = 'api graphql' ] && { echo offline >&2; exit 1; }`)
	doc = listJSON(t, ctx, ListOptions{Refresh: true})
	if !strings.Contains(orNull(doc.PullRequestsError), "offline") {
		t.Errorf("pullRequestsError = %s; want gh's offline", orNull(doc.PullRequestsError))
	}
	if len(doc.Worktrees) != 5 {
		t.Errorf("want the five worktrees listed regardless: %+v", doc.Worktrees)
	}
}

// Outside a repository, or in one that would not open, the object still
// comes, saying why, and the exit status is a failure.
func TestListJSONWhenThereIsNoRepository(t *testing.T) {
	t.Parallel()
	broken := errors.New("git: fatal: bad config line 1")
	for name, openErr := range map[string]error{"outside": nil, "unopened": broken} {
		t.Run(name, func(t *testing.T) {
			var out bytes.Buffer
			err := ListJSON(nil, openErr, ListOptions{}, &out)
			want := openErr
			if want == nil {
				want = kit.ErrNotInRepo
			}
			if !errors.Is(err, want) {
				t.Errorf("err = %v; want %v", err, want)
			}
			testkit.ValidateJSON(t, "list", out.Bytes())
			var doc ListDocument
			if err := json.Unmarshal(out.Bytes(), &doc); err != nil {
				t.Fatal(err)
			}
			if doc.Repo != nil || len(doc.Worktrees) != 0 || orNull(doc.Error) != want.Error() {
				t.Errorf("repo %s, %d worktrees, error %s; want none, none, %q", orNull(doc.Repo), len(doc.Worktrees), orNull(doc.Error), want)
			}
			if !strings.Contains(out.String(), `"worktrees": []`) {
				t.Errorf("want an empty array, not null:\n%s", out.String())
			}
		})
	}
}

func TestListJSONListsPrintArrays(t *testing.T) {
	t.Parallel()
	for _, gap := range jsonouttest.ListGaps([]any{ListDocument{}}, nil) {
		t.Error(gap)
	}
}
