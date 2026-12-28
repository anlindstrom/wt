package retire

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/anlindstrom/wt/internal/agents"
	"github.com/anlindstrom/wt/internal/commands/kit"
	"github.com/anlindstrom/wt/internal/commands/provision"
	"github.com/anlindstrom/wt/internal/commands/provision/provisiontest"
	"github.com/anlindstrom/wt/internal/commands/testkit"
	"github.com/anlindstrom/wt/internal/gittest"
	"github.com/anlindstrom/wt/internal/jsonout"
	"github.com/anlindstrom/wt/internal/repo"
)

// 5. A merged branch is deleted.
func TestRemoveDeletesMergedBranch(t *testing.T) {
	t.Parallel()
	ctx, _ := kit.Open(testkit.CommittedRepo(t, testkit.MinimalConf), io.Discard)
	var buf bytes.Buffer
	if _, err := provision.New(ctx, "fix/merged", provision.NewOptions{NoSetup: true}, &buf); err != nil {
		t.Fatal(err)
	}
	buf.Reset()
	if err := Remove(ctx, "fix/merged", RemoveOptions{}, &buf); err != nil {
		t.Fatalf("Remove: %v", err)
	}
	if ctx.Repo.BranchExists("fix_wt/merged") {
		t.Error("merged branch should have been deleted")
	}
	// The plan is printed before anything happens, and names the outcome.
	for _, want := range []string{"merged into main", "deleted"} {
		if !strings.Contains(buf.String(), want) {
			t.Errorf("plan should mention %q:\n%s", want, buf.String())
		}
	}
}

// 6. An unmerged branch keeps its name and its commits.
func TestRemoveKeepsAnUnmergedBranchUnderItsName(t *testing.T) {
	t.Parallel()
	ctx, _ := kit.Open(testkit.CommittedRepo(t, testkit.MinimalConf), io.Discard)
	var buf bytes.Buffer
	path, err := provision.New(ctx, "fix/unmerged", provision.NewOptions{NoSetup: true}, &buf)
	if err != nil {
		t.Fatal(err)
	}
	testkit.GitIn(t, path, "commit", "-q", "--allow-empty", "-m", "work")
	branches := testkit.GitOut(t, ctx.Repo.MainRoot, "for-each-ref", "refs/heads")
	buf.Reset()

	if err := Remove(ctx, "fix/unmerged", RemoveOptions{}, &buf); err != nil {
		t.Fatalf("Remove: %v", err)
	}
	if now := testkit.GitOut(t, ctx.Repo.MainRoot, "for-each-ref", "refs/heads"); now != branches {
		t.Errorf("the branches were\n%sand are\n%s", branches, now)
	}
	for _, want := range []string{path, "the branch will be kept: fix_wt/unmerged (not merged: 1 commit ahead of main)",
		"branch fix_wt/unmerged is kept (not merged: 1 commit ahead of main)"} {
		if !strings.Contains(buf.String(), want) {
			t.Errorf("want %q in:\n%s", want, buf.String())
		}
	}
}

// 2. A detached worktree has no branch to clean up; touch none.
func TestRemoveDetachedTouchesNoBranch(t *testing.T) {
	t.Parallel()
	main := testkit.CommittedRepo(t, testkit.MinimalConf)
	ctx, _ := kit.Open(main, io.Discard)
	dst := filepath.Join(ctx.Repo.Parent, "detached")
	testkit.GitIn(t, main, "worktree", "add", "-q", "--detach", dst)

	var buf bytes.Buffer
	if err := RemoveAt(ctx, dst, RemoveOptions{}, &buf); err != nil {
		t.Fatalf("RemoveAt: %v", err)
	}
	if _, err := os.Stat(dst); !os.IsNotExist(err) {
		t.Error("worktree should be gone")
	}
	if !strings.Contains(buf.String(), "no branch") {
		t.Errorf("want a note about having no branch:\n%s", buf.String())
	}
}

// 3. A branch this tooling does not own, carrying work of its own, is never
// deleted or renamed.
func TestRemoveLeavesAnUnmergedForeignBranchAlone(t *testing.T) {
	t.Parallel()
	main := testkit.CommittedRepo(t, testkit.MinimalConf)
	ctx, _ := kit.Open(main, io.Discard)
	dst := foreignWorktree(t, ctx, main, "someones-work", 3)

	var buf bytes.Buffer
	if err := RemoveAt(ctx, dst, RemoveOptions{}, &buf); err != nil {
		t.Fatalf("RemoveAt: %v", err)
	}
	if !ctx.Repo.BranchExists("someones-work") {
		t.Fatal("a branch this tooling did not create must survive removal")
	}
	if !strings.Contains(buf.String(), "3 commits ahead of main") {
		t.Errorf("the plan must say how much work is on it:\n%s", buf.String())
	}
}

// foreignWorktree makes a worktree on a branch outside the convention, with
// ahead commits of its own on top of the main branch.
func foreignWorktree(t *testing.T, ctx *kit.Context, main, branch string, ahead int) string {
	t.Helper()
	testkit.GitIn(t, main, "branch", branch)
	dst := filepath.Join(ctx.Repo.Parent, branch)
	testkit.GitIn(t, main, "worktree", "add", "-q", dst, branch)
	for i := 0; i < ahead; i++ {
		testkit.GitIn(t, dst, "commit", "-q", "--allow-empty", "-m", "theirs")
	}
	return dst
}

// Merged means nothing is lost, whoever made the branch — and `git branch -d`
// refuses anything else anyway. Leaving a merged branch behind because wt did
// not create it just leaves litter nobody will ever clean up.
func TestRemoveDeletesAMergedBranchWhoeverMadeIt(t *testing.T) {
	t.Parallel()
	main := testkit.CommittedRepo(t, testkit.MinimalConf)
	ctx, _ := kit.Open(main, io.Discard)
	dst := foreignWorktree(t, ctx, main, "someones-work", 0)

	var buf bytes.Buffer
	if err := RemoveAt(ctx, dst, RemoveOptions{}, &buf); err != nil {
		t.Fatalf("RemoveAt: %v", err)
	}
	if ctx.Repo.BranchExists("someones-work") {
		t.Error("a merged branch should have been deleted")
	}
	if !strings.Contains(buf.String(), "merged into main") {
		t.Errorf("the plan must say why it may be deleted:\n%s", buf.String())
	}
}

// The merge state is the fact a removal turns on, so it is stated for every
// branch — not only for the ones wt made.
func TestRemovePlanStatesTheMergeStateOfAForeignBranch(t *testing.T) {
	t.Parallel()
	main := testkit.CommittedRepo(t, testkit.MinimalConf)
	ctx, _ := kit.Open(main, io.Discard)
	dst := foreignWorktree(t, ctx, main, "someones-work", 1)

	var buf bytes.Buffer
	opts := RemoveOptions{Confirm: func(Plan) bool { return false }}
	if err := RemoveAt(ctx, dst, opts, &buf); err != nil {
		t.Fatalf("RemoveAt: %v", err)
	}
	out := buf.String()
	if !strings.Contains(out, "not merged: 1 commit ahead of main") {
		t.Errorf("want the merge state and the count, singular:\n%s", out)
	}
	if strings.Contains(out, "1 commits") {
		t.Errorf("one commit is not 1 commits:\n%s", out)
	}
}

// 1. The branch is read from the worktree, not rebuilt from the work name.
func TestRemoveReadsBranchFromWorktree(t *testing.T) {
	t.Parallel()
	ctx, _ := kit.Open(testkit.CommittedRepo(t, testkit.MinimalConf), io.Discard)
	var buf bytes.Buffer
	path, err := provision.New(ctx, "fix/renamed", provision.NewOptions{NoSetup: true}, &buf)
	if err != nil {
		t.Fatal(err)
	}
	// Rename the branch by hand: name and branch now disagree.
	testkit.GitIn(t, path, "branch", "-m", "fix_wt/renamed", "spike_wt/actually")

	if err := RemoveAt(ctx, path, RemoveOptions{}, &buf); err != nil {
		t.Fatalf("RemoveAt: %v", err)
	}
	if ctx.Repo.BranchExists("spike_wt/actually") {
		t.Error("the branch actually checked out should have been handled")
	}
	if ctx.Repo.BranchExists("fix_wt/renamed") {
		t.Error("the rebuilt-from-name branch must never be resurrected")
	}
}

// 4. A worktree declaring submodules cannot go through a plain `git worktree
// remove`.
func TestRemoveHandlesSubmodulesWorktree(t *testing.T) {
	t.Parallel()
	ctx, _ := kit.Open(testkit.CommittedRepo(t, testkit.MinimalConf), io.Discard)
	var buf bytes.Buffer
	path, err := provision.New(ctx, "fix/subs", provision.NewOptions{NoSetup: true}, &buf)
	if err != nil {
		t.Fatal(err)
	}
	testkit.MustWrite(t, filepath.Join(path, ".gitmodules"), "")
	testkit.GitIn(t, path, "add", ".gitmodules")
	testkit.GitIn(t, path, "commit", "-qm", "declare submodules")

	if err := RemoveAt(ctx, path, RemoveOptions{}, &buf); err != nil {
		t.Fatalf("RemoveAt with submodules: %v", err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Error("worktree should be gone")
	}
}

func TestRemoveUnknownWorkIsAnError(t *testing.T) {
	t.Parallel()
	ctx, _ := kit.Open(testkit.CommittedRepo(t, testkit.MinimalConf), io.Discard)
	var buf bytes.Buffer
	if err := Remove(ctx, "fix/nope", RemoveOptions{}, &buf); err == nil {
		t.Error("want an error removing work that does not exist")
	}
}

// The regression this whole change exists for: the WORK column of `wt list` is
// a valid argument whatever type the worktree is. The old resolution rebuilt a
// branch from the default type and reported a path that never existed.
func TestRemoveAcceptsWorkNameOfAnyType(t *testing.T) {
	t.Parallel()
	ctx, _ := kit.Open(testkit.CommittedRepo(t, testkit.MinimalConf), io.Discard)
	var buf bytes.Buffer
	if _, err := provision.New(ctx, "chore/wt-migration", provision.NewOptions{NoSetup: true}, &buf); err != nil {
		t.Fatal(err)
	}

	if err := Remove(ctx, "wt-migration", RemoveOptions{}, &buf); err != nil {
		t.Fatalf("Remove by bare work name: %v", err)
	}
	if ctx.Repo.BranchExists("chore_wt/wt-migration") {
		t.Error("the chore worktree's branch should have been handled")
	}
}

// Declining leaves the checkout and the branch exactly as they were.
func TestRemoveDeclinedChangesNothing(t *testing.T) {
	t.Parallel()
	ctx, _ := kit.Open(testkit.CommittedRepo(t, testkit.MinimalConf), io.Discard)
	var buf bytes.Buffer
	path, err := provision.New(ctx, "fix/kept", provision.NewOptions{NoSetup: true}, &buf)
	if err != nil {
		t.Fatal(err)
	}

	opts := RemoveOptions{Confirm: func(Plan) bool { return false }}
	if err := Remove(ctx, "fix/kept", opts, &buf); err != nil {
		t.Fatalf("Remove: %v", err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Error("worktree should still be there after declining")
	}
	if !ctx.Repo.BranchExists("fix_wt/kept") {
		t.Error("branch should still be there after declining")
	}
}

// The confirmation sees the same facts the plan prints, so a caller can render
// its own prompt without recomputing them.
func TestRemoveConfirmReceivesThePlan(t *testing.T) {
	t.Parallel()
	ctx, _ := kit.Open(testkit.CommittedRepo(t, testkit.MinimalConf), io.Discard)
	var buf bytes.Buffer
	path, err := provision.New(ctx, "fix/inspected", provision.NewOptions{NoSetup: true}, &buf)
	if err != nil {
		t.Fatal(err)
	}

	var got Plan
	opts := RemoveOptions{Confirm: func(p Plan) bool { got = p; return false }}
	if err := Remove(ctx, "fix/inspected", opts, &buf); err != nil {
		t.Fatalf("Remove: %v", err)
	}
	if got.Path != path {
		t.Errorf("plan path = %q, want %q", got.Path, path)
	}
	if got.Branch != "fix_wt/inspected" {
		t.Errorf("plan branch = %q, want fix_wt/inspected", got.Branch)
	}
}

// A branch this tooling did not create is still named in the plan, so the
// confirmation identifies what is being removed; the outcome says it is kept.
func TestRemovePlanNamesForeignBranch(t *testing.T) {
	t.Parallel()
	main := testkit.CommittedRepo(t, testkit.MinimalConf)
	ctx, _ := kit.Open(main, io.Discard)
	dst := foreignWorktree(t, ctx, main, "someones-work", 2)

	var got Plan
	var buf bytes.Buffer
	opts := RemoveOptions{Confirm: func(p Plan) bool { got = p; return false }}
	if err := RemoveAt(ctx, dst, opts, &buf); err != nil {
		t.Fatalf("RemoveAt: %v", err)
	}
	if got.Branch != "someones-work" {
		t.Errorf("plan branch = %q, want someones-work", got.Branch)
	}
	if got.Outcome != BranchUntouched {
		t.Errorf("plan outcome = %v, want BranchUntouched", got.Outcome)
	}
	if !strings.Contains(buf.String(), "the branch will be kept: someones-work (not merged: 2 commits ahead of main)") {
		t.Errorf("rendered plan should name the branch and the reason, got:\n%s", buf.String())
	}
	if !strings.Contains(buf.String(), "someones-work — not merged: 2 commits ahead of main") {
		t.Errorf("rendered plan should state the merge state, got:\n%s", buf.String())
	}
}

// Facts can change while the prompt is open: another session can land commits
// on the branch. The plan the user confirmed is the plan that runs, or nothing
// runs.
func TestRemoveRefusesWhenFactsChangedDuringConfirmation(t *testing.T) {
	t.Parallel()
	ctx, _ := kit.Open(testkit.CommittedRepo(t, testkit.MinimalConf), io.Discard)
	var buf bytes.Buffer
	path, err := provision.New(ctx, "fix/racing", provision.NewOptions{NoSetup: true}, &buf)
	if err != nil {
		t.Fatal(err)
	}

	opts := RemoveOptions{Confirm: func(p Plan) bool {
		if p.Outcome != BranchDeleted {
			t.Fatalf("precondition: expected a merged branch, got outcome %v", p.Outcome)
		}
		testkit.GitIn(t, path, "commit", "-q", "--allow-empty", "-m", "landed while the prompt was open")
		return true
	}}
	if err := Remove(ctx, "fix/racing", opts, &buf); err == nil {
		t.Fatal("expected an error when the plan changed under the prompt")
	}
	if _, err := os.Stat(path); err != nil {
		t.Error("worktree should still be there")
	}
	if !ctx.Repo.BranchExists("fix_wt/racing") {
		t.Error("branch should still be there")
	}
	if !strings.Contains(buf.String(), "Nothing was removed.") {
		t.Errorf("should say nothing was removed, got:\n%s", buf.String())
	}
}

// `git branch -d` measures "merged" against whatever the main checkout is
// standing on, which in this layout is rarely the main branch — so it refuses
// branches that are merged into the branch that matters. wt has already asked
// the right question by the time it deletes, so the plan is carried out rather
// than second-guessed by a comparison against an unrelated branch.
func TestRemoveDeletesAMergedBranchWithTheMainCheckoutElsewhere(t *testing.T) {
	t.Parallel()
	main := testkit.CommittedRepo(t, testkit.MinimalConf)
	ctx, _ := kit.Open(main, io.Discard)
	testkit.GitIn(t, main, "branch", "sidetrack")
	testkit.GitIn(t, main, "commit", "-q", "--allow-empty", "-m", "on main")
	dst := foreignWorktree(t, ctx, main, "someones-work", 0)
	// The main checkout moves off main, behind the branch being removed, which
	// is what makes `git branch -d` refuse.
	testkit.GitIn(t, main, "switch", "-q", "sidetrack")

	var buf bytes.Buffer
	if err := RemoveAt(ctx, dst, RemoveOptions{}, &buf); err != nil {
		t.Fatalf("RemoveAt: %v\n%s", err, buf.String())
	}
	if ctx.Repo.BranchExists("someones-work") {
		t.Error("the branch was merged into main; the plan said it would go")
	}
	if _, err := os.Stat(dst); !os.IsNotExist(err) {
		t.Error("the worktree should be gone")
	}
}

// An unmerged branch is never on this path: the plan reaches BranchDeleted
// only after wt has compared it against the main branch itself.
func TestRemoveStillKeepsUnmergedWorkWhenTheMainCheckoutIsElsewhere(t *testing.T) {
	t.Parallel()
	main := testkit.CommittedRepo(t, testkit.MinimalConf)
	ctx, _ := kit.Open(main, io.Discard)
	testkit.GitIn(t, main, "branch", "sidetrack")
	dst := foreignWorktree(t, ctx, main, "someones-work", 2)
	testkit.GitIn(t, main, "switch", "-q", "sidetrack")

	var buf bytes.Buffer
	if err := RemoveAt(ctx, dst, RemoveOptions{}, &buf); err != nil {
		t.Fatalf("RemoveAt: %v", err)
	}
	if !ctx.Repo.BranchExists("someones-work") {
		t.Fatal("two commits of somebody else's work were deleted")
	}
}

// A confirmed removal re-reads the whole plan before acting; --yes and a hook
// go straight from the plan to the delete. So the checkout is read once more
// right before it goes, and a commit made in that window keeps all of it.
func TestRemoveDoesNotDeleteABranchThatGainedWorkAfterThePlan(t *testing.T) {
	t.Parallel()
	main := testkit.CommittedRepo(t, testkit.MinimalConf)
	ctx, _ := kit.Open(main, io.Discard)
	dst := foreignWorktree(t, ctx, main, "someones-work", 0)

	plan := planFor(ctx, worktreeRecord(ctx, dst), RemoveOptions{Agents: []agents.Agent{}})
	if plan.Outcome != BranchDeleted {
		t.Fatalf("precondition: want a merged branch, got outcome %v", plan.Outcome)
	}
	// Another session lands a commit in the window the plan cannot see.
	testkit.GitIn(t, dst, "commit", "-q", "--allow-empty", "-m", "landed in the window")

	var buf bytes.Buffer
	_, err := plan.run(ctx, &buf)
	if err == nil {
		t.Fatal("want a refusal once the branch is no longer merged")
	}
	if !ctx.Repo.BranchExists("someones-work") {
		t.Fatal("a commit that landed after the plan was deleted with the branch")
	}
	if !strings.Contains(err.Error(), "HEAD moved") {
		t.Errorf("the message must say what it found instead: %v", err)
	}
	if _, err := os.Stat(dst); err != nil {
		t.Error("the worktree must still be there")
	}
}

// The other half of the guard: the main branch itself can move out from under
// a run, and a comparison that cannot be made is not a merge.
func TestRemoveDoesNotDeleteWhenTheMainBranchDisappears(t *testing.T) {
	t.Parallel()
	main := testkit.CommittedRepo(t, testkit.MinimalConf)
	ctx, _ := kit.Open(main, io.Discard)
	dst := foreignWorktree(t, ctx, main, "someones-work", 0)
	plan := planFor(ctx, worktreeRecord(ctx, dst), RemoveOptions{Agents: []agents.Agent{}})

	testkit.GitIn(t, main, "branch", "-m", "main", "renamed-trunk")

	var buf bytes.Buffer
	_, err := plan.run(ctx, &buf)
	if err == nil {
		t.Fatal("want a refusal when the comparison cannot be made")
	}
	if !ctx.Repo.BranchExists("someones-work") {
		t.Fatal("the branch was deleted on an answer nobody could check")
	}
}

// Claude Code locks the worktree its session lives in and names the session
// and its pid in the reason. Once that session is over the lock is litter,
// and nobody should have to learn `git worktree unlock` to get past it.
func TestRemoveReleasesAStaleLockAndRemoves(t *testing.T) {
	t.Parallel()
	main := testkit.CommittedRepo(t, testkit.MinimalConf)
	ctx, _ := kit.Open(main, io.Discard)
	pid := gittest.DeadPID(t)
	reason := fmt.Sprintf("claude session gone (pid %d start Thu Sep 10 04:58:38 2026)", pid)
	path := provisiontest.LockedWorktree(t, ctx, main, "fix/gone", reason)

	var buf bytes.Buffer
	if err := RemoveAt(ctx, path, RemoveOptions{Agents: []agents.Agent{}}, &buf); err != nil {
		t.Fatalf("RemoveAt: %v\n%s", err, buf.String())
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Error("the worktree should be gone")
	}
	out := buf.String()
	if !strings.Contains(out, "stale") || !strings.Contains(out, reason) {
		t.Errorf("the plan must show the lock and call it stale:\n%s", out)
	}
	if !strings.Contains(out, fmt.Sprintf("pid %d is gone", pid)) {
		t.Errorf("the plan must say how it knows:\n%s", out)
	}
}

// A lock whose holder is still running is the one case where the answer is
// no — before any question is asked, because the answer does not depend on it.
func TestRemoveRefusesALockHeldByARunningProcess(t *testing.T) {
	t.Parallel()
	main := testkit.CommittedRepo(t, testkit.MinimalConf)
	ctx, _ := kit.Open(main, io.Discard)
	reason := fmt.Sprintf("claude session live (pid %d start Thu Sep 10 04:58:38 2026)", os.Getpid())
	path := provisiontest.LockedWorktree(t, ctx, main, "fix/live", reason)

	asked := false
	opts := RemoveOptions{
		Agents:  []agents.Agent{},
		Confirm: func(Plan) bool { asked = true; return true },
	}
	var buf bytes.Buffer
	err := RemoveAt(ctx, path, opts, &buf)
	if err == nil {
		t.Fatal("want a refusal while the holder is running")
	}
	if asked {
		t.Error("nothing should be asked when the answer is already no")
	}
	if !strings.Contains(err.Error(), "--force") {
		t.Errorf("the refusal must name the way past it: %v", err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Error("the worktree must still be there")
	}
	if !strings.Contains(buf.String(), reason) {
		t.Errorf("the plan must show whose lock it is:\n%s", buf.String())
	}
	// git's own answer for a locked worktree tells the reader to run
	// `remove -f -f`, which is not a wt command and not what they should type.
	if said := buf.String() + err.Error(); strings.Contains(said, "-f -f") {
		t.Errorf("git's advice must not reach the user:\n%s", said)
	}
}

func TestRemoveForceBreaksALockHeldByARunningProcess(t *testing.T) {
	t.Parallel()
	main := testkit.CommittedRepo(t, testkit.MinimalConf)
	ctx, _ := kit.Open(main, io.Discard)
	reason := fmt.Sprintf("claude session live (pid %d)", os.Getpid())
	path := provisiontest.LockedWorktree(t, ctx, main, "fix/live", reason)

	var buf bytes.Buffer
	opts := RemoveOptions{Force: kit.ForceAll, Agents: []agents.Agent{}}
	if err := RemoveAt(ctx, path, opts, &buf); err != nil {
		t.Fatalf("RemoveAt --force: %v\n%s", err, buf.String())
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Error("--force should have removed it")
	}
	if !strings.Contains(buf.String(), "broke the lock") {
		t.Errorf("--force must say what it overrode:\n%s", buf.String())
	}
}

// A lock with no pid in it says nothing about who holds it, so the sessions
// wt can see are the second opinion.
func TestRemoveTreatsALockWithAnAgentInTheWorktreeAsHeld(t *testing.T) {
	t.Parallel()
	main := testkit.CommittedRepo(t, testkit.MinimalConf)
	ctx, _ := kit.Open(main, io.Discard)
	path := provisiontest.LockedWorktree(t, ctx, main, "fix/agented", "held by something")
	resolved, _ := filepath.EvalSymlinks(path)

	var buf bytes.Buffer
	opts := RemoveOptions{Agents: []agents.Agent{{Name: "agented-7", Cwd: resolved}}}
	err := RemoveAt(ctx, path, opts, &buf)
	if err == nil {
		t.Fatal("want a refusal: a session is living in it")
	}
	if !strings.Contains(buf.String(), "agented-7") {
		t.Errorf("the plan must name the session it found:\n%s", buf.String())
	}
	if _, err := os.Stat(path); err != nil {
		t.Error("the worktree must still be there")
	}
}

// A lock nobody claims and nothing explains is still a lock somebody took on
// purpose: assume it is held.
func TestRemoveRefusesALockNothingExplains(t *testing.T) {
	t.Parallel()
	main := testkit.CommittedRepo(t, testkit.MinimalConf)
	ctx, _ := kit.Open(main, io.Discard)
	path := provisiontest.LockedWorktree(t, ctx, main, "fix/mystery", "reasons")

	var buf bytes.Buffer
	if err := RemoveAt(ctx, path, RemoveOptions{Agents: []agents.Agent{}}, &buf); err == nil {
		t.Fatal("want a refusal")
	}
	if _, err := os.Stat(path); err != nil {
		t.Error("the worktree must still be there")
	}
}

// A pull request merged on GitHub is in origin/main once fetched, while the
// main checkout's own main is still behind. Its commits cannot be lost.
func TestRemoveDeletesABranchMergedOnlyOnOrigin(t *testing.T) {
	t.Parallel()
	ctx, main, origin := testkit.SweepRepo(t)
	var buf bytes.Buffer
	path, err := provision.New(ctx, "fix/landed", provision.NewOptions{NoSetup: true}, &buf)
	if err != nil {
		t.Fatal(err)
	}
	testkit.GitIn(t, path, "commit", "-q", "--allow-empty", "-m", "landed work")
	mergeOnOrigin(t, main, origin, "fix_wt/landed")
	testkit.GitIn(t, main, "fetch", "-q", "origin")
	buf.Reset()

	if err := RemoveAt(ctx, path, RemoveOptions{Agents: []agents.Agent{}}, &buf); err != nil {
		t.Fatalf("RemoveAt: %v\n%s", err, buf.String())
	}
	if ctx.Repo.BranchExists("fix_wt/landed") || ctx.Repo.BranchExists("landed") {
		t.Error("a branch origin/main contains should be deleted, not kept")
	}
	if !strings.Contains(buf.String(), "merged into origin/main") {
		t.Errorf("the plan must say which trunk contains it:\n%s", buf.String())
	}
}

// Remove never fetches, so a merge origin has that this clone has not seen is
// not a merge yet: the branch is kept.
func TestRemoveKeepsABranchOnlyAnUnreadOriginHas(t *testing.T) {
	t.Parallel()
	for name, hide := range map[string]func(t *testing.T, main string){
		"origin never fetched": func(*testing.T, string) {},
		"origin has no such ref": func(t *testing.T, main string) {
			testkit.GitIn(t, main, "fetch", "-q", "origin")
			testkit.GitIn(t, main, "update-ref", "-d", "refs/remotes/origin/main")
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			main := testkit.CommittedRepo(t, testkit.MinimalConf)
			origin := filepath.Join(t.TempDir(), "origin.git")
			testkit.GitIn(t, main, "clone", "-q", "--bare", main, origin)
			testkit.GitIn(t, main, "remote", "add", "origin", origin)
			ctx, err := kit.Open(main, io.Discard)
			if err != nil {
				t.Fatal(err)
			}
			var buf bytes.Buffer
			// NoFetch: wt new fetches trunk now, and this origin must stay unread.
			path, err := provision.New(ctx, "fix/unseen", provision.NewOptions{NoSetup: true, NoFetch: true}, &buf)
			if err != nil {
				t.Fatal(err)
			}
			testkit.GitIn(t, path, "commit", "-q", "--allow-empty", "-m", "unseen work")
			mergeOnOrigin(t, main, origin, "fix_wt/unseen")
			hide(t, main)
			buf.Reset()

			if err := RemoveAt(ctx, path, RemoveOptions{Agents: []agents.Agent{}}, &buf); err != nil {
				t.Fatalf("RemoveAt: %v\n%s", err, buf.String())
			}
			if !ctx.Repo.BranchExists("fix_wt/unseen") {
				t.Fatalf("the branch must be kept:\n%s", buf.String())
			}
			if !strings.Contains(buf.String(), "1 commit ahead of main") {
				t.Errorf("with no origin/main to read, the count is against main:\n%s", buf.String())
			}
		})
	}
}

// The delete names the tip the plan showed, so a branch that moves in the
// window is kept even when its new tip is merged too.
func TestRemoveDoesNotDeleteABranchThatMovedAfterThePlan(t *testing.T) {
	t.Parallel()
	main := testkit.CommittedRepo(t, testkit.MinimalConf)
	ctx, _ := kit.Open(main, io.Discard)
	dst := foreignWorktree(t, ctx, main, "someones-work", 0)
	plan := planFor(ctx, worktreeRecord(ctx, dst), RemoveOptions{Agents: []agents.Agent{}})
	if plan.Outcome != BranchDeleted {
		t.Fatalf("precondition: want a merged branch, got outcome %v", plan.Outcome)
	}

	// main moves on, and the branch is moved to it: still merged, but no
	// longer the commit the plan showed.
	testkit.AddWork(t, main, "main", 1)
	testkit.GitIn(t, main, "update-ref", "refs/heads/someones-work", "main")

	var buf bytes.Buffer
	_, err := plan.run(ctx, &buf)
	if err == nil {
		t.Fatal("want a refusal once the branch has moved")
	}
	if !ctx.Repo.BranchExists("someones-work") {
		t.Fatal("a branch that moved after the plan was deleted")
	}
	if !strings.Contains(err.Error(), "moved after the plan") {
		t.Errorf("say why it was kept: %v", err)
	}
	if !refusedToDelete(err) {
		t.Errorf("a sweep would not count the kept branch as refused on purpose: %v", err)
	}
}

// branch -D refused a branch another worktree was using; update-ref does not,
// so remove asks the worktrees itself.
func TestRemoveKeepsAMergedBranchAnotherWorktreeIsUsing(t *testing.T) {
	t.Parallel()
	main := testkit.CommittedRepo(t, testkit.MinimalConf)
	ctx, _ := kit.Open(main, io.Discard)
	dst := foreignWorktree(t, ctx, main, "someones-work", 0)
	twin := filepath.Join(ctx.Repo.Parent, "twin")
	testkit.GitIn(t, main, "worktree", "add", "-q", "--force", twin, "someones-work")

	var buf bytes.Buffer
	err := RemoveAt(ctx, dst, RemoveOptions{Agents: []agents.Agent{}}, &buf)
	if err == nil {
		t.Fatal("want a refusal to delete a branch another worktree is on")
	}
	if !ctx.Repo.BranchExists("someones-work") {
		t.Fatal("a branch another worktree is using was deleted")
	}
	if !strings.Contains(err.Error(), "twin") {
		t.Errorf("name the worktree using it: %v", err)
	}
	var inUse *repo.BranchInUseError
	if !errors.As(err, &inUse) || !refusedToDelete(err) {
		t.Errorf("the error hides the worktree using the branch from errors.As: %v", err)
	}
}

// A branch that moves after the last look at the checkout, between the
// checkout going and the branch step, is kept by the delete at the planned
// tip, and the error says it moved in a way a sweep can tell from a failure.
func TestRemoveKeepsABranchThatMovedAfterTheFinalCheck(t *testing.T) {
	t.Parallel()
	main := testkit.CommittedRepo(t, testkit.MinimalConf)
	ctx, _ := kit.Open(main, io.Discard)
	dst := foreignWorktree(t, ctx, main, "someones-work", 0)
	moved := func() {
		testkit.GitIn(t, main, "update-ref", "refs/heads/someones-work", "main")
	}
	plan := planFor(ctx, worktreeRecord(ctx, dst), RemoveOptions{Agents: []agents.Agent{}, AfterFinalCheck: moved})
	if plan.Outcome != BranchDeleted {
		t.Fatalf("precondition: want a merged branch, got outcome %v", plan.Outcome)
	}
	testkit.AddWork(t, main, "main", 1)

	var buf bytes.Buffer
	_, err := plan.run(ctx, &buf)
	if !ctx.Repo.BranchExists("someones-work") {
		t.Fatal("a branch that moved after the plan was deleted")
	}
	if err == nil || !strings.Contains(err.Error(), "branch someones-work was kept: it moved after the plan was made") {
		t.Fatalf("want the branch kept as moved, got %v\n%s", err, buf.String())
	}
	if !errors.Is(err, ErrMovedSincePlan) || !refusedToDelete(err) {
		t.Errorf("a sweep would not count the kept branch as refused on purpose: %v", err)
	}
}

// Orca stores the path of each worktree it makes and removes the worktree
// and its branch itself: the plan says so before anything goes.
func TestRemoveWarnsBeforeRemovingAnOrcaWorktree(t *testing.T) {
	// Not parallel: testkit.Orca sets HOME.
	main := testkit.CommittedRepo(t, testkit.MinimalConf)
	home := testkit.Orca(t, "", "")
	path := filepath.Join(home, "orca", "workspaces", "demo", "fix-login")
	testkit.GitIn(t, main, "worktree", "add", "-q", "-b", "someone/fix-login", path)
	ctx, _ := kit.Open(main, io.Discard)

	var buf bytes.Buffer
	if err := RemoveAt(ctx, path, RemoveOptions{Confirm: func(Plan) bool { return false }}, &buf); err != nil {
		t.Fatalf("RemoveAt: %v", err)
	}
	out := buf.String()
	warning := strings.Index(out, "! this is Orca's layout")
	if warning < 0 {
		t.Fatalf("want the workspace warning:\n%s", out)
	}
	if warning > strings.Index(out, "the checkout will be deleted") {
		t.Errorf("the warning must come before what it warns about:\n%s", out)
	}
	if p, _ := RemovePlanOf(t, ctx, path, RemoveOptions{}); jsonout.Deref(p.Holder) != "orca" {
		t.Errorf("holder = %v, want orca", p.Holder)
	}
}

// Orca's settings that cannot be read, or were read without its latest
// changes, may hide that a worktree is Orca's: the removal says so before it
// asks.
func TestRemoveWarnsWhenOrcasSettingsCannotBeReadInFull(t *testing.T) {
	cases := map[string]struct {
		spoil func(t *testing.T, db string)
		says  string
	}{
		"unreadable": {func(t *testing.T, db string) { testkit.OrcaSQL(t, db, "create table other (x);") },
			"cannot read Orca's settings"},
		"read without the log": {func(t *testing.T, db string) {
			testkit.OrcaSQL(t, db, "create table profile_state_documents (domain text, payload text);")
			testkit.OrcaRunning(t)
			testkit.OrcaSqliteFails(t, true)
		}, "may not be seen"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			_, db := testkit.OrcaHome(t)
			c.spoil(t, db)
			main := testkit.CommittedRepo(t, testkit.MinimalConf)
			path := filepath.Join(t.TempDir(), "fix-login")
			testkit.GitIn(t, main, "worktree", "add", "-q", "-b", "someone/fix-login", path)
			ctx, _ := kit.Open(main, io.Discard)
			var warned bytes.Buffer
			ctx.WarnTo(&warned)

			if err := RemoveAt(ctx, path, RemoveOptions{Confirm: func(Plan) bool { return false }}, io.Discard); err != nil {
				t.Fatalf("RemoveAt: %v", err)
			}
			if !strings.Contains(warned.String(), c.says) {
				t.Errorf("want the warning saying %q, got %q", c.says, warned.String())
			}
		})
	}
}
