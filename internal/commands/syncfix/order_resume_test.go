package syncfix

import (
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/anlindstrom/wt/internal/agents"
	"github.com/anlindstrom/wt/internal/commands/kit"
	"github.com/anlindstrom/wt/internal/commands/synccmd"
	"github.com/anlindstrom/wt/internal/commands/synccmd/synccmdtest"
	"github.com/anlindstrom/wt/internal/commands/syncrun"
	"github.com/anlindstrom/wt/internal/commands/testkit"
	"github.com/anlindstrom/wt/internal/gittest"
	"github.com/anlindstrom/wt/internal/wtsync"
)

const orderTmp = "tmp/order"

// orderStopped is a line whose reorder stops at its first check: layer-a
// (first), layer-b (second, third, bump), then plain and endpoint on top, with
// bump moved before first. The check fails once at each subject of fails.
func orderStopped(t *testing.T, alone bool, fails ...string) (ctx *kit.Context, path, log string) {
	t.Helper()
	return orderStoppedWith(t, "", alone, fails...)
}

// orderStoppedWith is orderStopped with more of a declaration on trunk.
func orderStoppedWith(t *testing.T, yaml string, alone bool, fails ...string) (ctx *kit.Context, path, log string) {
	t.Helper()
	dir := t.TempDir()
	log = filepath.Join(dir, "checked.log")
	if len(fails) == 0 {
		fails = []string{"chore: bump version"}
	}
	for i, subject := range fails {
		testkit.WriteFile(t, dir, "fail."+strconv.Itoa(i), subject+"\n")
	}
	var bump, first string
	ctx, _ = synccmdtest.OpenLine(t, func(main, wtDir string) {
		commit := func(subject, file string) string {
			gittest.WriteFile(t, filepath.Join(main, file), subject+"\n")
			testkit.GitIn(t, main, "add", "-A")
			testkit.GitIn(t, main, "commit", "-q", "--no-verify", "-m", subject)
			return testkit.GitOut(t, main, "rev-parse", "HEAD")
		}
		gittest.WriteFile(t, filepath.Join(main, ".wt-sync.yaml"),
			"each_commit:\n  - run: |\n      git log -1 --format=%s >> '"+log+"'\n"+
				"      for f in '"+dir+"'/fail.*; do\n"+
				"        if [ -f \"$f\" ] && [ \"$(cat \"$f\")\" = \"$(git log -1 --format=%s)\" ]; then rm \"$f\"; exit 1; fi\n"+
				"      done\n"+yaml)
		commit("chore: declare", "base.txt")
		testkit.GitIn(t, main, "checkout", "-q", "-b", orderTmp)
		first = commit("feat: first", "a.txt")
		testkit.GitIn(t, main, "branch", "layer-a")
		commit("feat: second", "b.txt")
		commit("feat: third", "c.txt")
		bump = commit("chore: bump version", "v.txt")
		testkit.GitIn(t, main, "branch", "layer-b")
		commit("feat: plain", "p.txt")
		commit("feat: add endpoint", "f.txt")
		testkit.GitIn(t, main, "commit", "-q", "--no-verify", "--allow-empty",
			"-m", "order! "+bump, "-m", "Before: "+first)
		testkit.GitIn(t, main, "checkout", "-q", "main")
		testkit.GitIn(t, main, "remote", "add", "origin", main)
		testkit.GitIn(t, main, "fetch", "-q", "origin")
		path = filepath.Join(wtDir, "tmp_order")
		testkit.GitIn(t, main, "worktree", "add", "-q", path, orderTmp)
	})
	run := runAt(700, &synccmd.StackOptions{Autosquash: true})
	run.Alone, run.EachCommit = alone, "targets"
	res, human, err := synccmdtest.StackRun(t, ctx, orderTmp, run)
	if err == nil || synccmdtest.Participant(t, res, orderTmp).Result != syncrun.ResultHandedOver {
		t.Fatalf("err %v, want the first check handed over\n%s", err, human)
	}
	return ctx, path, log
}

// A resume from the stop wt handed over goes on with the reorder: the later
// reordered commits are checked and the order proved.
func TestOrderResumeChecksTheRestAndProvesTheOrder(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration: real repositories and worktrees")
	}
	ctx, _, log := orderStopped(t, false)
	opts := noResumeAgents()
	opts.Push = syncrun.PushNever
	res, err := syncResumeJSON(t, ctx, orderTmp, opts)
	if err != nil {
		t.Fatalf("resume: %v", err)
	}
	if got := synccmdtest.CheckedSubjects(t, log); !slices.Contains(got, "feat: first") || !slices.Contains(got, "feat: second") || slices.Contains(got, "feat: plain") {
		t.Errorf("checked %q, want the later reordered commits and not the plain one above them", got)
	}
	p := synccmdtest.Participant(t, res, orderTmp)
	if p.Stack == nil || p.Stack.Refusal != nil || p.Fold == nil || len(p.Fold.Reorders) != 1 {
		t.Fatalf("participant %+v", p)
	}
	main := ctx.Repo.MainRoot
	if got := testkit.GitOut(t, main, "log", "-1", "--format=%s", "layer-a"); got != "feat: first" {
		t.Errorf("layer-a ends at %q", got)
	}
}

// A rebase taken on by hand is not the list the reorder wrote: no layer
// moves, whether the run moves layers or not.
func TestOrderResumeRefusesAListAdvancedByHand(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration: real repositories and worktrees")
	}
	for _, alone := range []bool{false, true} {
		name := "stack"
		if alone {
			name = "alone"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx, path, _ := orderStopped(t, alone)
			main := ctx.Repo.MainRoot
			was := testkit.GitOut(t, main, "rev-parse", "layer-a", "layer-b")
			// Taken to the end by hand.
			testkit.GitIn(t, path, "-c", "core.editor=true", "rebase", "--continue")
			opts := noResumeAgents()
			opts.Push = syncrun.PushNever
			res, err := syncResumeJSON(t, ctx, orderTmp, opts)
			p := synccmdtest.Participant(t, res, orderTmp)
			if err == nil || p.Stack == nil || p.Stack.Refusal == nil || !strings.Contains(*p.Stack.Refusal, "changed by hand") {
				t.Fatalf("err %v, participant %+v, want the order refused", err, p)
			}
			if got := testkit.GitOut(t, main, "rev-parse", "layer-a", "layer-b"); got != was {
				t.Errorf("a layer moved: %s, was %s", got, was)
			}
		})
	}
}

// A resume whose finish failed after the rebase is retried from the handover
// it kept, and settles the layers.
func TestOrderResumeIsRetriedFromBeforeTheLayersSettled(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration: real repositories and worktrees")
	}
	ctx, path, _ := orderStopped(t, false)
	main := ctx.Repo.MainRoot
	gitDir, err := wtsync.GitDir(path)
	if err != nil {
		t.Fatal(err)
	}
	st, ok, err := wtsync.ReadState(gitDir)
	if err != nil || !ok {
		t.Fatalf("no handover: %v", err)
	}
	blocker := wtsync.ResultPrefix + orderTmp + "/" + strconv.FormatInt(st.Epoch, 10) + "/x"
	testkit.GitIn(t, main, "update-ref", blocker, "main")
	opts := noResumeAgents()
	opts.Push = syncrun.PushNever
	if _, err := syncResumeJSON(t, ctx, orderTmp, opts); err == nil {
		t.Fatal("the blocked resume succeeded")
	}
	testkit.GitIn(t, main, "update-ref", "-d", blocker)
	res, err := syncResumeJSON(t, ctx, orderTmp, opts)
	if err != nil {
		t.Fatalf("retry: %v", err)
	}
	p := synccmdtest.Participant(t, res, orderTmp)
	if p.Stack == nil || p.Stack.Refusal != nil {
		t.Fatalf("participant %+v", p)
	}
	if got := testkit.GitOut(t, main, "log", "-1", "--format=%s", "layer-a"); got != "feat: first" {
		t.Errorf("layer-a ends at %q", got)
	}
}

// refusedResume resumes until the run ends and holds it to a refusal saying
// why, with no layer moved.
func refusedResume(t *testing.T, ctx *kit.Context, was, why string) {
	t.Helper()
	opts := noResumeAgents()
	opts.Push = syncrun.PushNever
	res, err := syncResumeJSON(t, ctx, orderTmp, opts)
	p := synccmdtest.Participant(t, res, orderTmp)
	if err == nil || p.Stack == nil || p.Stack.Refusal == nil || !strings.Contains(*p.Stack.Refusal, why) {
		t.Fatalf("err %v, participant %+v, stack %+v, want a refusal saying %q", err, p, p.Stack, why)
	}
	if got := testkit.GitOut(t, ctx.Repo.MainRoot, "rev-parse", "layer-a", "layer-b"); got != was {
		t.Errorf("a layer moved: %s, was %s", got, was)
	}
}

// A leg advanced by hand stays refused through a later handover resumed as
// wt left it.
func TestOrderRefusesAfterAnEarlierStopTakenByHand(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration: real repositories and worktrees")
	}
	ctx, path, _ := orderStopped(t, false, "chore: bump version", "feat: first")
	was := testkit.GitOut(t, ctx.Repo.MainRoot, "rev-parse", "layer-a", "layer-b")
	// On past the next pick by hand, to a break added to git's list.
	testkit.GitIn(t, path, "-c", "sequence.editor=sed -i.bak '/# feat: first/a\\\nbreak\n'", "rebase", "--edit-todo")
	testkit.GitIn(t, path, "-c", "core.editor=true", "rebase", "--continue")
	opts := noResumeAgents()
	opts.Push = syncrun.PushNever
	if _, err := syncResumeJSON(t, ctx, orderTmp, opts); err == nil {
		t.Fatal("want a second handover")
	}
	refusedResume(t, ctx, was, "changed by hand")
}

// A commit dropped from git's list above every layer leaves the layers'
// ends as planned, and is still refused.
func TestOrderRefusesADroppedCommitAboveTheLayers(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration: real repositories and worktrees")
	}
	ctx, path, _ := orderStopped(t, false)
	was := testkit.GitOut(t, ctx.Repo.MainRoot, "rev-parse", "layer-a", "layer-b")
	testkit.GitIn(t, path, "-c", "sequence.editor=sed -i.bak '/add endpoint/d'", "rebase", "--edit-todo")
	refusedResume(t, ctx, was, "changed the line's content")
}

// A step that commits after the stop is still known to a retry of a finish
// that failed.
func TestOrderResumeRetryKnowsTheStepsCommits(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration: real repositories and worktrees")
	}
	ctx, path, _ := orderStoppedWith(t, "defer:\n  - run: git log -1 --format=%s > gen.txt\n"+
		"    paths: ['*.txt']\n    each: layer\n    commit: \"chore: regenerate\"\n", false)
	main := ctx.Repo.MainRoot
	blocker := blockResult(t, main, path)
	opts := noResumeAgents()
	opts.Push = syncrun.PushNever
	if _, err := syncResumeJSON(t, ctx, orderTmp, opts); err == nil {
		t.Fatal("the blocked resume succeeded")
	}
	testkit.GitIn(t, main, "update-ref", "-d", blocker)
	res, err := syncResumeJSON(t, ctx, orderTmp, opts)
	p := synccmdtest.Participant(t, res, orderTmp)
	if err != nil || p.Stack == nil || p.Stack.Refusal != nil {
		t.Fatalf("retry: %v, stack %+v", err, p.Stack)
	}
}

// blockResult makes the next finish of the run handed over in path fail at
// its result ref, and returns what to delete for it to work.
func blockResult(t *testing.T, main, path string) string {
	t.Helper()
	blocker := wtsync.ResultPrefix + orderTmp + "/" + strconv.FormatInt(handover(t, path).Epoch, 10) + "/x"
	testkit.GitIn(t, main, "update-ref", blocker, "main")
	return blocker
}

func handover(t *testing.T, path string) wtsync.State {
	t.Helper()
	gitDir, err := wtsync.GitDir(path)
	if err != nil {
		t.Fatal(err)
	}
	st, ok, err := wtsync.ReadState(gitDir)
	if err != nil || !ok {
		t.Fatalf("no handover: %v", err)
	}
	return st
}

// cutShort resumes and is interrupted once the rebase is kept as done, as
// the layers are about to be settled.
func cutShort(t *testing.T, ctx *kit.Context, path string) {
	t.Helper()
	opts := noResumeAgents()
	opts.Push = syncrun.PushNever
	opts.Relist = func() ([]agents.Agent, error) {
		if handover(t, path).Settle != nil {
			panic("cut short")
		}
		return []agents.Agent{}, nil
	}
	defer func() {
		if recover() == nil {
			t.Fatal("the resume was not cut short")
		}
	}()
	_, _ = syncResumeJSON(t, ctx, orderTmp, opts)
}

// A commit or reset on the line after the rebase was kept as done is neither
// proved nor pushed in its place.
func TestOrderResumeRefusesALineThatMovedBeforeSettling(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration: real repositories and worktrees")
	}
	ctx, path, _ := orderStopped(t, false)
	main := ctx.Repo.MainRoot
	was := testkit.GitOut(t, main, "rev-parse", "layer-a", "layer-b")
	cutShort(t, ctx, path)
	testkit.GitIn(t, path, "commit", "-q", "--no-verify", "--allow-empty", "-m", "feat: since")
	opts := noResumeAgents()
	opts.Push = syncrun.PushAlways
	if _, err := syncResumeJSON(t, ctx, orderTmp, opts); err == nil || !strings.Contains(err.Error(), "moved since its rebase finished") {
		t.Fatalf("err %v, want the retry refused", err)
	}
	if got := testkit.GitOut(t, main, "rev-parse", "layer-a", "layer-b"); got != was {
		t.Errorf("a layer moved: %s, was %s", got, was)
	}
}

// A handover of a reorder whose record is gone is not taken for an ordinary
// run's.
func TestOrderResumeRefusesAHandoverWithoutItsRecord(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration: real repositories and worktrees")
	}
	ctx, path, _ := orderStopped(t, false)
	cutShort(t, ctx, path)
	if err := wtsync.ForgetStack(ctx.Repo.MainRoot, handover(t, path).Epoch); err != nil {
		t.Fatal(err)
	}
	opts := noResumeAgents()
	opts.Push = syncrun.PushAlways
	if _, err := syncResumeJSON(t, ctx, orderTmp, opts); err == nil || !strings.Contains(err.Error(), "wt sync undo") {
		t.Fatalf("err %v, want a refusal naming undo", err)
	}
}
