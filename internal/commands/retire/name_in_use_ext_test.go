package retire_test

import (
	"bytes"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/anlindstrom/wt/internal/agents"
	"github.com/anlindstrom/wt/internal/commands/kit"
	"github.com/anlindstrom/wt/internal/commands/provision/provisiontest"
	"github.com/anlindstrom/wt/internal/commands/retire"
	"github.com/anlindstrom/wt/internal/commands/retire/retiretest"
	"github.com/anlindstrom/wt/internal/commands/testkit"
	"github.com/anlindstrom/wt/internal/github"
	"github.com/anlindstrom/wt/internal/jsonout"
)

// ghStack writes gh stack's file, holding content, into the git dir.
func ghStack(t *testing.T, main, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(main, ".git", "gh-stack"), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

// syncRecord writes content as wt sync's record of name in dir, a directory
// of the git dir.
func syncRecord(dir, name, content string) func(*testing.T, *kit.Context, string) {
	return func(t *testing.T, ctx *kit.Context, _ string) {
		t.Helper()
		path := filepath.Join(ctx.Repo.MainRoot, ".git", dir, url.PathEscape(name)+".json")
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// withOrigin gives main a bare origin.
func withOrigin(t *testing.T, main string) {
	t.Helper()
	bare := filepath.Join(t.TempDir(), "origin.git")
	testkit.GitOut(t, main, "init", "-q", "--bare", bare)
	testkit.GitOut(t, main, "remote", "add", "origin", bare)
}

// An unmerged branch wt made keeps its name when anything here knows it by
// that name, and is renamed when nothing does. The plan, the result and
// --json each say why.
func TestRemoveKeepsTheNameOfABranchSomethingElseUses(t *testing.T) {
	t.Parallel()
	const branch = "feat_wt/layer-a"
	for _, tc := range []struct {
		name  string
		setup func(t *testing.T, ctx *kit.Context, path string)
		why   string // "" for a branch that is renamed
	}{
		{"an upstream", func(t *testing.T, ctx *kit.Context, path string) {
			withOrigin(t, ctx.Repo.MainRoot)
			testkit.GitOut(t, path, "push", "-q", "-u", "origin", branch+":refs/heads/review")
		}, "its upstream is origin/review"},
		{"an upstream whose ref is gone", func(t *testing.T, ctx *kit.Context, path string) {
			withOrigin(t, ctx.Repo.MainRoot)
			testkit.GitOut(t, path, "push", "-q", "-u", "origin", branch)
			testkit.GitIn(t, path, "update-ref", "-d", "refs/remotes/origin/"+branch)
		}, "its upstream is origin/" + branch},
		{"pushed without an upstream", func(t *testing.T, ctx *kit.Context, path string) {
			withOrigin(t, ctx.Repo.MainRoot)
			testkit.GitOut(t, path, "push", "-q", "origin", branch)
		}, "it was pushed to origin/" + branch},
		{"pushed, and the remote moved on", func(t *testing.T, ctx *kit.Context, path string) {
			withOrigin(t, ctx.Repo.MainRoot)
			testkit.GitOut(t, path, "push", "-q", "origin", branch)
			movedRemote(t, ctx.Repo.MainRoot, branch)
		}, "it was pushed to origin/" + branch + "; origin/" + branch + " has 1 commit it lacks"},
		{"a recorded destination", func(t *testing.T, _ *kit.Context, path string) {
			testkit.GitIn(t, path, "config", "--local", "branch."+branch+".wtPushTo", "origin review")
		}, "wt pushes it to origin/review"},
		{"a recorded push", func(t *testing.T, _ *kit.Context, path string) {
			testkit.GitIn(t, path, "config", "--local", "branch."+branch+".wtPushed", branch+" https://git.example.localhost/r")
		}, "wt has pushed it"},
		{"a safety ref of wt sync", func(t *testing.T, _ *kit.Context, path string) {
			testkit.GitIn(t, path, "update-ref", "refs/wt-sync/"+branch+"/1700000000000000000", "HEAD")
		}, "wt sync has a record of it"},
		{"owed steps", syncRecord("wt-sync-owed", branch, `{}`), "wt sync has a record of it"},
		{"what it owed before a run", syncRecord("wt-sync-owed-before", branch, `{}`), "wt sync has a record of it"},
		{"a kept push", syncRecord("wt-sync-push", branch, `{}`), "wt sync has a record of it"},
		{"a layer of another line's kept push", syncRecord("wt-sync-push", "tmp/line",
			`{"format":1,"branch":"tmp/line","epoch":1,"layersRead":true,"items":[{"branch":"`+branch+`"}]}`), "wt sync has a record of it"},
		{"still to be moved by another line's run", syncRecord("wt-sync-owed", "tmp/line",
			`{"format":1,"branch":"tmp/line","epoch":1,"unmoved":["`+branch+`"]}`), "wt sync has a record of it"},
		{"a layer of a stack run that is not over", syncRecord("wt-sync-stack", "1",
			`{"format":1,"epoch":1,"branch":"tmp/line","line":{"Layers":[{"Branch":"`+branch+`"}]}}`), "wt sync has a record of it"},
		{"a side branch of a stack run that is not over", syncRecord("wt-sync-stack", "1",
			`{"format":1,"epoch":1,"branch":"tmp/line","sides":[{"Branch":"`+branch+`"}]}`), "wt sync has a record of it"},
		{"a layer of a stack run that is over", syncRecord("wt-sync-stack", "1",
			`{"format":1,"epoch":1,"branch":"tmp/line","settled":true,"line":{"Layers":[{"Branch":"`+branch+`"}]}}`), ""},
		{"a wt sync record that cannot be read", syncRecord("wt-sync-push", "tmp/line", `{"format":`), "wt cannot tell what uses its name: "},
		{"a layer of a gh stack", func(t *testing.T, ctx *kit.Context, _ string) {
			ghStack(t, ctx.Repo.MainRoot, `{"schemaVersion":1,"stacks":[{"trunk":{"branch":"main"},"branches":[{"branch":"other"},{"branch":"`+branch+`"}]}]}`)
		}, "it is in a gh stack"},
		{"the trunk of a gh stack", func(t *testing.T, ctx *kit.Context, _ string) {
			ghStack(t, ctx.Repo.MainRoot, `{"schemaVersion":1,"stacks":[{"trunk":{"branch":"`+branch+`"},"branches":[]}]}`)
		}, "it is in a gh stack"},
		{"a gh stack file that cannot be read", func(t *testing.T, ctx *kit.Context, _ string) {
			ghStack(t, ctx.Repo.MainRoot, `{"stacks":`)
		}, "wt cannot tell what uses its name: "},
		{"an open pull request in the cache", func(t *testing.T, ctx *kit.Context, _ string) {
			cachePR(t, ctx, branch, "OPEN")
		}, "#12 is open for it"},
		{"a pull request cache that cannot be read", func(t *testing.T, ctx *kit.Context, _ string) {
			cachePR(t, ctx, branch, "CLOSED")
			testkit.WriteFile(t, filepath.Join(ctx.Repo.MainRoot, ".git"), "wt-pr-cache.json", "{")
		}, "wt cannot tell what uses its name: "},
		{"a closed pull request in the cache", func(t *testing.T, ctx *kit.Context, _ string) {
			cachePR(t, ctx, branch, "CLOSED")
		}, ""},
		{"a gh stack of other branches", func(t *testing.T, ctx *kit.Context, _ string) {
			ghStack(t, ctx.Repo.MainRoot, `{"schemaVersion":1,"stacks":[{"trunk":{"branch":"main"},"branches":[{"branch":"other"}]}]}`)
		}, ""},
		{"records of another branch", func(t *testing.T, _ *kit.Context, path string) {
			testkit.GitIn(t, path, "update-ref", "refs/wt-sync/"+branch+"-2/1700000000000000000", "HEAD")
			testkit.GitIn(t, path, "config", "--local", "branch."+branch+"-2.wtPushTo", "origin review")
		}, ""},
		{"nothing", func(*testing.T, *kit.Context, string) {}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx, path := provisiontest.SafetyWorktree(t, "feat/layer-a")
			testkit.GitIn(t, path, "commit", "-q", "--allow-empty", "-m", "work")
			tc.setup(t, ctx, path)
			tip := testkit.GitOut(t, path, "rev-parse", "HEAD")
			p, err := retire.RemovePlanOf(t, ctx, path, retire.RemoveOptions{})
			if err != nil {
				t.Fatal(err)
			}
			b, name, outcome, result := p.Branch, branch, "none", "untouched"
			said, why := "the branch will keep its name, "+branch+" (1 commit ahead of ", "because "+tc.why
			if tc.why == "" {
				name, outcome, result = "layer-a", "keep", "renamed"
				said, why = `the branch will be kept as "layer-a" (1 commit ahead of `, "renamed, since nothing here uses its name"
			}
			if b.Outcome != outcome || !strings.Contains(jsonout.Deref(b.Reason), why) {
				t.Errorf("the plan has outcome %q, reason %q; want %q and %q", b.Outcome, jsonout.Deref(b.Reason), outcome, why)
			}
			var text bytes.Buffer
			if err := retire.RemoveAt(ctx, path, retire.RemoveOptions{DryRun: true}, &text); err != nil {
				t.Fatal(err)
			}
			if !slices.ContainsFunc(strings.Split(text.String(), "\n"), func(l string) bool {
				return strings.Contains(l, said) && strings.Contains(l, why)
			}) {
				t.Errorf("one line of the plan should say %q and %q:\n%s", said, why, text.String())
			}
			r, err := retiretest.RemoveJSON(t, ctx, path, retire.RemoveOptions{Expect: jsonout.Deref(p.Token)})
			if err != nil {
				t.Fatalf("%v %+v", err, r)
			}
			if s := retiretest.Step(t, r, jsonout.StepBranch); s.Result != result {
				t.Errorf("the branch step came to %q, want %q", s.Result, result)
			}
			if got := testkit.GitOut(t, ctx.Repo.MainRoot, "for-each-ref", "--format=%(refname:lstrip=2) %(objectname)", "refs/heads/*layer-a", "refs/heads/feat_wt"); strings.TrimSpace(got) != name+" "+strings.TrimSpace(tip) {
				t.Errorf("branches left %q, want %s at %s", got, name, tip)
			}
		})
	}
}

// A name that something begins or stops using after the plan is not renamed,
// or kept, on what the plan read: the token refuses, and so does the last look
// before the checkout goes.
func TestRemoveRefusesWhenTheUseOfANameChangedSinceThePlan(t *testing.T) {
	t.Parallel()
	const branch = "feat_wt/layer-a"
	setup := func(t *testing.T) (*kit.Context, string, func()) {
		ctx, path := provisiontest.SafetyWorktree(t, "feat/layer-a")
		testkit.GitIn(t, path, "commit", "-q", "--allow-empty", "-m", "work")
		withOrigin(t, ctx.Repo.MainRoot)
		return ctx, path, func() { testkit.GitOut(t, path, "push", "-q", "-u", "origin", branch) }
	}
	untouched := func(t *testing.T, ctx *kit.Context, path string) {
		t.Helper()
		if !testkit.Exists(path) || !ctx.Repo.BranchExists(branch) || ctx.Repo.BranchExists("layer-a") {
			t.Error("a refused removal changes nothing")
		}
	}
	t.Run("the token", func(t *testing.T) {
		t.Parallel()
		ctx, path, push := setup(t)
		push()
		p, err := retire.RemovePlanOf(t, ctx, path, retire.RemoveOptions{})
		if err != nil {
			t.Fatal(err)
		}
		testkit.GitIn(t, path, "branch", "--unset-upstream")
		if _, err := retiretest.RemoveJSON(t, ctx, path, retire.RemoveOptions{Expect: jsonout.Deref(p.Token)}); err == nil {
			t.Error("the branch keeps its name for another reason now, and the token still holds")
		}
		untouched(t, ctx, path)
	})
	t.Run("the last look", func(t *testing.T) {
		t.Parallel()
		ctx, path, push := setup(t)
		pushed := sync.OnceFunc(push)
		opts := retire.RemoveOptions{Agents: []agents.Agent{}, Relist: func() ([]agents.Agent, error) {
			pushed()
			return []agents.Agent{}, nil
		}}
		err := retire.RemoveAt(ctx, path, opts, io.Discard)
		if err == nil || !strings.Contains(err.Error(), branch+" was to be renamed, and now its upstream is origin/"+branch) {
			t.Errorf("err %v", err)
		}
		untouched(t, ctx, path)
	})
}

// cachePR puts pull request #12 of branch, in that state, in the cache wt
// list fills, read a week ago.
func cachePR(t *testing.T, ctx *kit.Context, branch, state string) {
	t.Helper()
	testkit.StubGitHub(ctx, github.CLI{}, testkit.GhRepo, true)
	kit.WritePRCache(ctx, testkit.GhRepo, map[string]*github.PR{branch: {Number: 12, State: state, HeadRefName: branch}},
		time.Now().Add(-7*24*time.Hour))
}
