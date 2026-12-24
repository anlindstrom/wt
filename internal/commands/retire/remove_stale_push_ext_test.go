package retire_test

import (
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/anlindstrom/wt/internal/commands/kit"
	"github.com/anlindstrom/wt/internal/commands/provision/provisiontest"
	"github.com/anlindstrom/wt/internal/commands/retire"
	"github.com/anlindstrom/wt/internal/commands/retire/retiretest"
	"github.com/anlindstrom/wt/internal/commands/testkit"
	"github.com/anlindstrom/wt/internal/jsonout"
)

// stalePushWorktree is a worktree on fix_wt/stale-push, which a removal
// renames: it has no upstream and was never pushed under its name. origin
// has its commit as dest, and moved on from there.
func stalePushWorktree(t *testing.T, dest string) (*kit.Context, string) {
	t.Helper()
	if testing.Short() {
		t.Skip("integration: real repositories with an origin to push to")
	}
	ctx, path := provisiontest.SafetyWorktree(t, "fix/stale-push")
	testkit.GitIn(t, path, "commit", "-q", "--allow-empty", "-m", "work")
	bare := filepath.Join(t.TempDir(), "origin.git")
	testkit.GitOut(t, ctx.Repo.MainRoot, "init", "-q", "--bare", bare)
	testkit.GitOut(t, ctx.Repo.MainRoot, "remote", "add", "origin", bare)
	testkit.GitOut(t, path, "push", "-q", "origin", "fix_wt/stale-push:refs/heads/"+dest)
	movedRemote(t, ctx.Repo.MainRoot, dest)
	return ctx, path
}

// movedRemote moves branch on origin by a commit and fetches it, as another
// machine's push would.
func movedRemote(t *testing.T, main, branch string) {
	t.Helper()
	bare := strings.TrimSpace(testkit.GitOut(t, main, "config", "--get", "remote.origin.url"))
	clone := filepath.Join(t.TempDir(), "clone")
	testkit.GitOut(t, filepath.Dir(clone), "clone", "-q", "-b", branch, bare, clone)
	testkit.GitIn(t, clone, "-c", "user.name=O", "-c", "user.email=o@example.com", "commit", "-q", "--allow-empty", "-m", "moved on")
	testkit.GitIn(t, clone, "push", "-q", "origin", branch)
	testkit.GitIn(t, main, "fetch", "-q", "origin")
}

// removeKept is wt remove with a quarantine, and what it printed.
func removeKept(t *testing.T, ctx *kit.Context, path string) (string, error) {
	t.Helper()
	var out bytes.Buffer
	err := retire.RemoveAt(ctx, path, retire.RemoveOptions{Quarantine: testkit.TrashFor(t, ctx)}, &out)
	return out.String(), err
}

// untouched says a refused removal changed nothing: the worktree, the branch
// under its own name, and no kept copy.
func untouched(t *testing.T, ctx *kit.Context, path string) {
	t.Helper()
	if !testkit.Exists(path) || !ctx.Repo.BranchExists("fix_wt/stale-push") || ctx.Repo.BranchExists("stale-push") {
		t.Errorf("a refused removal changes nothing: worktree there %v, branch there %v, copy there %v",
			testkit.Exists(path), ctx.Repo.BranchExists("fix_wt/stale-push"), ctx.Repo.BranchExists("stale-push"))
	}
}

// Renamed, the branch would push to a remote branch of its new name that
// holds commits it lacks. The plan and the removal say so, and the token
// follows that remote branch.
func TestRemoveSaysWhenTheKeptNameIsOnARemoteThatMovedOn(t *testing.T) {
	t.Parallel()
	ctx, path := stalePushWorktree(t, "stale-push")
	want := jsonout.List[retire.RemoveStaleRoute]{{Ref: "origin/stale-push", Via: retire.ViaSameName}}
	before, err := retire.RemovePlanOf(t, ctx, path, retire.RemoveOptions{})
	if err != nil || !reflect.DeepEqual(before.Branch.StaleRoutes, want) {
		t.Fatalf("%v, routes %+v, want %+v", err, before.Branch.StaleRoutes, want)
	}
	movedRemote(t, ctx.Repo.MainRoot, "stale-push")
	if _, err := retiretest.RemoveJSON(t, ctx, path, retire.RemoveOptions{Expect: jsonout.Deref(before.Token)}); err == nil {
		t.Error("the token of a plan read before the remote moved further must refuse")
	}
	untouched(t, ctx, path)
	out, err := removeKept(t, ctx, path)
	if err != nil {
		t.Fatalf("RemoveAt: %v\n%s", err, out)
	}
	line := "a plain git push from stale-push goes to origin/stale-push, which has moved on; git refuses it unless forced"
	if strings.Count(out, line) != 2 {
		t.Errorf("the plan and the result should each say %q:\n%s", line, out)
	}
}

// A refspec without + is refused by git unless forced, so the plan and the
// result say it, in --json too, and the removal goes ahead.
func TestRemoveSaysWhenAnUnforcedPushRefspecReachesTheRemoteThatMovedOn(t *testing.T) {
	t.Parallel()
	ctx, path := stalePushWorktree(t, "review")
	const spec = "HEAD:refs/heads/review"
	testkit.GitIn(t, ctx.Repo.MainRoot, "config", "--local", "remote.origin.push", spec)
	want := jsonout.List[retire.RemoveStaleRoute]{
		{Ref: "origin/review", Via: retire.ViaRefspec, Refspec: jsonout.Strp("remote.origin.push=" + spec)}}
	p, err := retire.RemovePlanOf(t, ctx, path, retire.RemoveOptions{})
	if err != nil || !reflect.DeepEqual(p.Branch.StaleRoutes, want) {
		t.Fatalf("%v, routes %+v, want %+v", err, p.Branch.StaleRoutes, want)
	}
	var out bytes.Buffer
	if err := retire.RemoveAt(ctx, path, retire.RemoveOptions{DryRun: true}, &out); err != nil {
		t.Fatal(err)
	}
	if line := "remote.origin.push sends stale-push to origin/review, which has moved on; git refuses it unless forced"; !strings.Contains(out.String(), line) {
		t.Errorf("the plan should say %q:\n%s", line, out.String())
	}
	r, err := retiretest.RemoveJSON(t, ctx, path, retire.RemoveOptions{Expect: jsonout.Deref(p.Token)})
	if err != nil || !reflect.DeepEqual(r.StaleRoutes, want) {
		t.Errorf("the result repeats them: %v, %+v", err, r.StaleRoutes)
	}
}

// A refspec that forces makes a plain git push from the kept copy overwrite a
// branch that moved on, whichever way it is written. The removal refuses
// before changing anything; the remote's setting is left alone.
func TestRemoveRefusesWhenAForcingPushRefspecReachesTheRemoteThatMovedOn(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, refspec, dest string }{
		{"HEAD", "+HEAD:refs/heads/review", "review"},
		{"a revision of HEAD", "+HEAD~0:refs/heads/review", "review"},
		{"the kept branch", "+refs/heads/stale-push:refs/heads/review", "review"},
		{"a pattern", "+refs/heads/*:refs/heads/team/*", "team/stale-push"},
		{"matching", "+:", "stale-push"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx, path := stalePushWorktree(t, tc.dest)
			main := ctx.Repo.MainRoot
			testkit.GitIn(t, main, "config", "--local", "remote.origin.push", tc.refspec)
			p, err := retire.RemovePlanOf(t, ctx, path, retire.RemoveOptions{})
			if err == nil || p.Token != nil || !slices.Contains(retire.ProblemCodes(p.Problems), retire.ProblemStaleForcedPush) {
				t.Errorf("the plan refuses with its own code and no token: %v, %+v", err, p.Problems)
			}
			out, err := removeKept(t, ctx, path)
			if err == nil {
				t.Fatalf("the removal must refuse:\n%s", out)
			}
			for _, want := range []string{"remote.origin.push", tc.refspec, "origin/" + tc.dest, "git branch -D"} {
				if !strings.Contains(out+err.Error(), want) {
					t.Errorf("the refusal should name %q:\n%s\n%v", want, out, err)
				}
			}
			untouched(t, ctx, path)
			if got := strings.TrimSpace(testkit.GitOut(t, main, "config", "--local", "--get", "remote.origin.push")); got != tc.refspec {
				t.Errorf("the remote's setting is shared and left alone: %q", got)
			}
		})
	}
}

// Git reads its configuration from every scope, and so does wt.
func TestRemoveReadsAPushRefspecFromAnIncludedFile(t *testing.T) {
	t.Parallel()
	ctx, path := stalePushWorktree(t, "review")
	extra := filepath.Join(t.TempDir(), "extra.conf")
	if err := os.WriteFile(extra, []byte("[remote \"origin\"]\n\tpush = +HEAD:refs/heads/review\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	testkit.GitIn(t, ctx.Repo.MainRoot, "config", "--local", "include.path", extra)
	out, err := removeKept(t, ctx, path)
	if err == nil || !strings.Contains(out+err.Error(), "remote.origin.push") {
		t.Fatalf("the removal must refuse over the included refspec: %v\n%s", err, out)
	}
	untouched(t, ctx, path)
}

// A refspec that sends the branch elsewhere is not a route to the remote
// branch that moved on, and nothing is said of it.
func TestRemoveIgnoresAPushRefspecToAnotherBranch(t *testing.T) {
	t.Parallel()
	ctx, path := stalePushWorktree(t, "stale-push")
	testkit.GitIn(t, ctx.Repo.MainRoot, "config", "--local", "remote.origin.push", "+HEAD:refs/heads/elsewhere")
	out, err := removeKept(t, ctx, path)
	if err != nil {
		t.Fatalf("RemoveAt: %v\n%s", err, out)
	}
	if strings.Contains(out, "remote.origin.push") || strings.Contains(out, "moved on") {
		t.Errorf("no route to say:\n%s", out)
	}
}
