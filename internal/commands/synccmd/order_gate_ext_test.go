package synccmd_test

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/anlindstrom/wt/internal/commands/synccmd"
	"github.com/anlindstrom/wt/internal/commands/synccmd/synccmdtest"
	"github.com/anlindstrom/wt/internal/commands/syncrun"
	"github.com/anlindstrom/wt/internal/commands/testkit"
	"github.com/anlindstrom/wt/internal/gittest"
	"github.com/anlindstrom/wt/internal/wtsync"
)

// bareOrigin makes a bare repository holding every branch the line's origin.
func (o *ordered) bareOrigin(t *testing.T) string {
	t.Helper()
	main := o.ctx.Repo.MainRoot
	bare := filepath.Join(t.TempDir(), "origin.git")
	testkit.GitIn(t, main, "init", "-q", "--bare", bare)
	testkit.GitIn(t, main, "push", "-q", bare, "refs/heads/*:refs/heads/*")
	testkit.GitIn(t, main, "remote", "set-url", "origin", bare)
	testkit.GitIn(t, main, "fetch", "-q", "origin")
	return bare
}

// makeWritable undoes a test's chmod, for the temp directory to be removed.
func makeWritable(dir string) { _ = os.Chmod(dir, 0o755) }

// A finish that fails before the order is proved, at the content guard or at
// the record, leaves the line's remote branch where it was under --push.
func TestOrderPushesNothingAfterAFailedFinish(t *testing.T) {
	t.Parallel()
	skipShort(t)
	for name, hook := range map[string]string{
		"content guard": "echo slipped >> a.txt\ngit commit -q --no-verify -am 'feat: slipped in'\n",
		"record write":  "chmod a-w \"$(git rev-parse --path-format=absolute --git-common-dir)/wt-sync-stack\"\n",
		"record read": "d=\"$(git rev-parse --path-format=absolute --git-common-dir)/wt-sync-stack\"\n" +
			"for f in \"$d\"/*.json; do echo broken > \"$f\"; done\nchmod a-w \"$d\"\n",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			o := newOrdered(t)
			bare := o.bareOrigin(t)
			o.mark(t, o.bump, "Before", o.first)
			remote := bareRefs(t, bare)
			main := o.ctx.Repo.MainRoot
			gittest.WriteExecutable(t, filepath.Join(main, ".git", "hooks", "post-rewrite"),
				"#!/bin/sh\n[ \"$1\" = rebase ] || exit 0\n"+hook)
			t.Cleanup(func() { makeWritable(filepath.Join(main, ".git", "wt-sync-stack")) })
			opts := synccmdtest.NoAgents()
			opts.Push = syncrun.PushAlways
			res, out, err := o.run(t, opts)
			if err == nil {
				t.Fatalf("the run succeeded\n%s", out)
			}
			if got := bareRefs(t, bare); got != remote {
				t.Errorf("an unproved line was pushed: %s\n%s", got, out)
			}
			if p := synccmdtest.Participant(t, res, ordBranch); p.PushCommand != nil {
				t.Errorf("an unproved line has the push command %q", p.PushCommand)
			}
		})
	}
}

// The token covers the commit of a remote the branch has diverged from.
func TestOrderExpectRefusesADivergenceTheLookDidNotShow(t *testing.T) {
	t.Parallel()
	skipShort(t)
	o := newOrdered(t)
	bare := o.bareOrigin(t)
	o.mark(t, o.bump, "Before", o.first)
	human, err := o.human(t, synccmd.SyncOptions{})
	if err != nil {
		t.Fatal(err)
	}
	token := printedToken(t, human)
	main := o.ctx.Repo.MainRoot
	other := testkit.GitOut(t, main, "commit-tree", o.top+"^{tree}", "-p", o.top, "-m", "feat: elsewhere")
	testkit.GitIn(t, main, "push", "-q", bare, other+":refs/heads/"+ordBranch)
	testkit.GitIn(t, main, "fetch", "-q", "origin")
	before := o.refs(t)
	opts := synccmdtest.NoAgents()
	opts.Expect, opts.AllowDiverged = token, true
	_, out, err := o.run(t, opts)
	if err == nil || !strings.Contains(err.Error(), "the look changed") {
		t.Errorf("err %v, want the token refused\n%s", err, out)
	}
	if got := o.refs(t); !mapsEqual(got, before) {
		t.Errorf("a refused run moved %v, want %v", got, before)
	}
}

// A marker committed between the token being classified and the line being
// read is a reorder nobody was shown: an overview token does not run it.
func TestOrderExpectRefusesAMarkerAddedAfterTheTokenWasRead(t *testing.T) {
	t.Parallel()
	skipShort(t)
	o := newOrdered(t)
	main := o.ctx.Repo.MainRoot
	token := synccmdtest.OverviewJSON(t, o.ctx).Token
	if token == nil {
		t.Fatal("no token")
	}
	before := testkit.GitOut(t, main, "rev-parse", "layer-a", "layer-b")
	opts := synccmdtest.NoAgents()
	opts.Expect = *token
	opts.Stack = &synccmd.StackOptions{Autosquash: true}
	opts.Hooks.AfterExpect = func() { o.mark(t, o.bump, "Before", o.first) }
	_, out, err := o.run(t, opts)
	if err == nil || !strings.Contains(err.Error(), "the look changed") {
		t.Errorf("err %v, want the token refused\n%s", err, out)
	}
	if got := testkit.GitOut(t, main, "rev-parse", "layer-a", "layer-b"); got != before {
		t.Errorf("a refused run moved a layer")
	}
}

// A run refused under the lock leaves local trunk where it was.
func TestOrderRefusedUnderTheLockLeavesLocalTrunk(t *testing.T) {
	t.Parallel()
	skipShort(t)
	o := newOrdered(t)
	main := o.ctx.Repo.MainRoot
	o.bareOrigin(t)
	o.mark(t, o.bump, "Before", o.first)
	human, err := o.human(t, synccmd.SyncOptions{})
	if err != nil {
		t.Fatal(err)
	}
	// Local trunk is one behind its remote, which the run would fetch.
	testkit.GitIn(t, main, "checkout", "-q", "--detach")
	behind := testkit.GitOut(t, main, "rev-parse", "main~1")
	testkit.GitIn(t, main, "branch", "-f", "main", behind)
	opts := synccmdtest.NoAgents()
	opts.NoFetch = false
	opts.Expect = printedToken(t, human)
	opts.Stack = &synccmd.StackOptions{Autosquash: true}
	opts.Hooks.BeforeRebase = func() {
		testkit.GitIn(t, main, "branch", "layer-new", o.second)
	}
	_, out, err := o.run(t, opts)
	if err == nil || !strings.Contains(err.Error()+out, "changed since the reorder was read") {
		t.Fatalf("err %v, want a refusal under the lock\n%s", err, out)
	}
	if got := testkit.GitOut(t, main, "rev-parse", "main"); got != behind {
		t.Errorf("a refused run moved local trunk to %s", got)
	}
}

// --edit on a line with an order! commit is refused before anything moves.
func TestOrderRefusesAnEditRun(t *testing.T) {
	t.Parallel()
	skipShort(t)
	o := newOrdered(t)
	o.mark(t, o.bump, "Before", o.first)
	before := o.refs(t)
	opts := synccmdtest.NoAgents()
	opts.Stack = &synccmd.StackOptions{Edit: o.second}
	_, out, err := o.run(t, opts)
	if err == nil || !strings.Contains(err.Error(), "cannot be made by an edit run") {
		t.Errorf("err %v, want the edit refused\n%s", err, out)
	}
	if got := o.refs(t); !mapsEqual(got, before) {
		t.Errorf("a refused run moved %v, want %v", got, before)
	}
}

// A step that commits and a later one that folds into a commit below it: the
// layer ends at the step's commit as the fold remade it.
func TestOrderLayerEndsAtAStepCommitAnOwnerFoldRemade(t *testing.T) {
	t.Parallel()
	skipShort(t)
	o := newOrderedWith(t, "defer:\n"+
		"  - run: git log -1 --format=%s > gen.txt\n    paths: ['*.txt']\n    each: layer\n    commit: \"chore: regenerate\"\n"+
		"  - run: grep -q fixed a.txt || echo fixed >> a.txt\n    paths: [a.txt]\n    each: layer\n    fold: owner\n")
	o.mark(t, o.bump, "Before", o.first)
	res, human, err := o.run(t, synccmdtest.NoAgents())
	if err != nil {
		t.Fatalf("run: %v\n%s", err, human)
	}
	p := synccmdtest.Participant(t, res, ordBranch)
	if p.Stack == nil || p.Stack.Refusal != nil {
		t.Fatalf("no layer moved\n%s", human)
	}
	got := o.subjects(t, "layer-a")
	if want := []string{ordBump, ordFirst, "chore: regenerate"}; !slices.Equal(got, want) {
		t.Errorf("layer-a is %q, want %q\n%s", got, want, human)
	}
	if p.Fold == nil || p.Fold.Guard == nil || len(p.Fold.Guard.ExcludedGlobs) == 0 {
		t.Errorf("guard %+v, want the steps' paths left out", p.Fold)
	}
}

// A commit given to the upper layer with no pick changing places still takes
// its paths out of the lower layer, whose step then runs and needs its tool,
// though the upper layer ends where it did.
func TestOrderNeedsTheToolOfALayerThatGaveACommitAway(t *testing.T) {
	t.Parallel()
	skipShort(t)
	o := newOrderedWith(t, "defer:\n  - run: 'true'\n    paths: [v.txt]\n    each: layer\n    needs: [docker]\n")
	testkit.GitIn(t, o.path, "branch", "layer-c")
	o.mark(t, o.bump, "Before", o.top)
	o.refusedForDocker(t)
}

// A commit above the dropped order! commit is replayed onto another parent:
// what its check needs is asked for before anything moves.
func TestOrderNeedsTheToolOfACommitAboveTheMarker(t *testing.T) {
	t.Parallel()
	skipShort(t)
	o := newOrderedWith(t, "  - run: 'true'\n    paths: [above.txt]\n    needs: [docker]\n")
	o.mark(t, o.second, "After", o.first)
	gittest.WriteFile(t, filepath.Join(o.path, "above.txt"), "above\n")
	testkit.GitIn(t, o.path, "add", "above.txt")
	testkit.GitIn(t, o.path, "commit", "-q", "--no-verify", "-m", "feat: above the marker")
	o.refusedForDocker(t)
}

func (o *ordered) refusedForDocker(t *testing.T) {
	t.Helper()
	refs := []string{"layer-a", "layer-b", ordBranch}
	before := refsOf(t, o.ctx.Repo.MainRoot, refs)
	opts := synccmdtest.NoAgents()
	opts.Probes = synccmdtest.DockerDown().Probes()
	_, out, err := o.run(t, opts)
	if err == nil || !strings.Contains(out, "needs docker") {
		t.Errorf("err %v, want the run refused for docker\n%s", err, out)
	}
	if got := refsOf(t, o.ctx.Repo.MainRoot, refs); !mapsEqual(got, before) {
		t.Errorf("a refused run moved %v, want %v", got, before)
	}
}

// An ownership-only move re-points the upper layer only if a step commits
// below it: the look says it may, and the refs go either way.
func TestOrderLookSaysAnUpperLayerMayMove(t *testing.T) {
	t.Parallel()
	skipShort(t)
	for step, commits := range map[string]bool{"git log -1 --format=%s > gen.txt": true, "true": false} {
		t.Run(step, func(t *testing.T) {
			t.Parallel()
			o := newOrderedWith(t, "defer:\n  - run: "+step+"\n    paths: ['*.txt']\n    each: layer\n    commit: \"chore: regenerate\"\n")
			o.mark(t, o.second, "After", o.first)
			f := o.look(t).Fold
			if f == nil || !slices.Equal(f.Repointed, []string{"layer-a"}) || !slices.Equal(f.MayRepoint, []string{"layer-b"}) {
				t.Fatalf("fold %+v, want layer-a re-pointed and layer-b maybe", f)
			}
			before := o.refs(t)
			if _, human, err := o.run(t, synccmdtest.NoAgents()); err != nil {
				t.Fatalf("run: %v\n%s", err, human)
			}
			if got := o.refs(t); (got["layer-b"] != before["layer-b"]) != commits {
				t.Errorf("layer-b moved: %v, want %v", !commits, commits)
			}
		})
	}
}

// A committing step that matches nothing of the re-pointed layer cannot move
// the layers above: their tools are not asked for.
func TestOrderAsksNoToolForALayerNoStepCanMove(t *testing.T) {
	t.Parallel()
	skipShort(t)
	o := newOrderedWith(t, "  - run: 'true'\n    paths: [f.txt]\n    needs: [docker]\n"+
		"defer:\n  - run: 'true'\n    paths: [none.txt]\n    each: layer\n    commit: \"chore: regenerate\"\n")
	o.mark(t, o.second, "After", o.first)
	opts := synccmdtest.NoAgents()
	opts.Probes = synccmdtest.DockerDown().Probes()
	if _, human, err := o.run(t, opts); err != nil {
		t.Fatalf("run: %v\n%s", err, human)
	}
}

// Two displaced picks inside a layer: the second is looked at, asked a tool
// for, and not only the layer's tip.
func TestOrderNeedsTheToolOfASecondDisplacedPick(t *testing.T) {
	t.Parallel()
	skipShort(t)
	o := newOrderedWith(t, "  - run: 'true'\n    paths: [b.txt]\n    needs: [docker]\n")
	testkit.GitIn(t, o.ctx.Repo.MainRoot, "branch", "-f", "layer-b", o.top)
	o.mark(t, o.top, "Before", o.second)
	opts := synccmdtest.NoAgents()
	opts.EachCommit = "targets"
	opts.Probes = synccmdtest.DockerDown().Probes()
	before := o.refs(t)
	_, out, err := o.run(t, opts)
	if err == nil || !strings.Contains(out, "needs docker") {
		t.Errorf("err %v, want the run refused for docker\n%s", err, out)
	}
	if got := o.refs(t); !mapsEqual(got, before) {
		t.Errorf("a refused run moved %v, want %v", got, before)
	}
}

// Two layer branches at one commit end alike, and are reported alike.
func TestOrderMapsBranchesAtOneCommitAlike(t *testing.T) {
	t.Parallel()
	skipShort(t)
	o := newOrdered(t)
	testkit.GitIn(t, o.ctx.Repo.MainRoot, "branch", "layer-c", o.bump)
	o.mark(t, o.bump, "Before", o.second)
	res, human, err := o.run(t, synccmdtest.NoAgents())
	if err != nil {
		t.Fatalf("run: %v\n%s", err, human)
	}
	p := synccmdtest.Participant(t, res, ordBranch)
	if p.Stack == nil {
		t.Fatalf("no stack\n%s", human)
	}
	for _, l := range p.Stack.Layers {
		if l.Branch != "layer-a" && jsonString(l.Mapped) != wtsync.MappedReordered {
			t.Errorf("%s is mapped %s, want reordered", l.Branch, jsonString(l.Mapped))
		}
	}
}

// trunkBehind puts local trunk one commit behind its remote, which a run
// that fetches would bring it to, and returns where it is.
func (o *ordered) trunkBehind(t *testing.T) string {
	t.Helper()
	main := o.ctx.Repo.MainRoot
	testkit.GitIn(t, main, "checkout", "-q", "--detach")
	behind := testkit.GitOut(t, main, "rev-parse", "main~1")
	testkit.GitIn(t, main, "branch", "-f", "main", behind)
	return behind
}

// A refused run of a marked line leaves local trunk: a marker that arrived
// after the token was read, and an edit run.
func TestOrderRefusalsOfAMarkedLineLeaveLocalTrunk(t *testing.T) {
	t.Parallel()
	skipShort(t)
	for name, late := range map[string]bool{"late marker": true, "edit": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			o := newOrdered(t)
			o.bareOrigin(t)
			opts := synccmdtest.NoAgents()
			opts.NoFetch = false
			if late {
				token := synccmdtest.OverviewJSON(t, o.ctx).Token
				if token == nil {
					t.Fatal("no token")
				}
				opts.Expect = *token
				opts.Stack = &synccmd.StackOptions{Autosquash: true}
				opts.Hooks.AfterExpect = func() { o.mark(t, o.bump, "Before", o.first) }
			} else {
				o.mark(t, o.bump, "Before", o.first)
				opts.Stack = &synccmd.StackOptions{Edit: o.second}
			}
			behind := o.trunkBehind(t)
			if _, out, err := o.run(t, opts); err == nil {
				t.Fatalf("the run succeeded\n%s", out)
			}
			if got := testkit.GitOut(t, o.ctx.Repo.MainRoot, "rev-parse", "main"); got != behind {
				t.Errorf("a refused run moved local trunk to %s", got)
			}
		})
	}
}

// A fold or edit moves local trunk once its line is read, refused or not, and
// one that reorders only under the lock.
func TestLocalTrunkMovesOnceTheLineIsReadOrUnderTheLock(t *testing.T) {
	t.Parallel()
	skipShort(t)
	for name, c := range map[string]struct {
		stack             synccmd.StackOptions
		reorder, refused  bool
		movedBeforeRebase bool
	}{
		"overview token, fold":                            {stack: synccmd.StackOptions{Autosquash: true}, movedBeforeRebase: true},
		"overview token, edit of a commit below the line": {stack: synccmd.StackOptions{Edit: "main"}, refused: true},
		"no token, reorder":                               {stack: synccmd.StackOptions{Autosquash: true}, reorder: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			o := newOrdered(t)
			o.bareOrigin(t)
			behind := o.trunkBehind(t)
			moved := func() bool { return testkit.GitOut(t, o.ctx.Repo.MainRoot, "rev-parse", "main") != behind }
			opts := synccmdtest.NoAgents()
			opts.NoFetch, opts.Stack = false, &c.stack
			if c.reorder {
				o.mark(t, o.bump, "Before", o.first)
			} else {
				opts.Expect = *synccmdtest.OverviewJSON(t, o.ctx).Token
			}
			opts.Hooks.AfterExpect = func() {
				if moved() {
					t.Error("local trunk moved before the line was read")
				}
			}
			opts.Hooks.BeforeRebase = func() {
				if got := moved(); got != c.movedBeforeRebase {
					t.Errorf("local trunk moved before the locked checks: %v, want %v", got, c.movedBeforeRebase)
				}
			}
			_, out, err := o.run(t, opts)
			if (err != nil) != c.refused {
				t.Fatalf("err %v, want refused %v\n%s", err, c.refused, out)
			}
			if !moved() {
				t.Errorf("local trunk was left behind\n%s", out)
			}
		})
	}
}

// A line the run cannot read as a stack, so cannot tell has a layer, leaves
// local trunk where it was.
func TestStackRunOfAnUnmarkedMergeLeavesLocalTrunk(t *testing.T) {
	t.Parallel()
	skipShort(t)
	o := newOrdered(t)
	o.bareOrigin(t)
	testkit.GitIn(t, o.path, "checkout", "-q", "-b", "side", o.bump)
	testkit.GitIn(t, o.path, "commit", "-q", "--no-verify", "--allow-empty", "-m", "feat: side")
	testkit.GitIn(t, o.path, "checkout", "-q", ordBranch)
	testkit.GitIn(t, o.path, "merge", "-q", "--no-ff", "--no-verify", "-m", "merge side", "side")
	behind := o.trunkBehind(t)
	opts := synccmdtest.NoAgents()
	opts.NoFetch = false
	if _, out, err := o.run(t, opts); err == nil {
		t.Fatalf("a line with a merge was taken\n%s", out)
	}
	if got := testkit.GitOut(t, o.ctx.Repo.MainRoot, "rev-parse", "main"); got != behind {
		t.Errorf("a refused run moved local trunk to %s", got)
	}
}

// Without a marker an owner fold leaves a step's commit under the id the step
// made it with.
func TestStackRunWithNoMarkerKeepsAStepCommitsID(t *testing.T) {
	t.Parallel()
	skipShort(t)
	o := newOrderedWith(t, "defer:\n"+
		"  - run: git log -1 --format=%s > gen.txt\n    paths: ['*.txt']\n    each: layer\n    commit: \"chore: regenerate\"\n"+
		"  - run: grep -q fixed a.txt || echo fixed >> a.txt\n    paths: [a.txt]\n    each: layer\n    fold: owner\n")
	opts := synccmdtest.NoAgents()
	opts.Stack = &synccmd.StackOptions{}
	res, human, _ := o.run(t, opts)
	p := synccmdtest.Participant(t, res, ordBranch)
	main := o.ctx.Repo.MainRoot
	line := testkit.GitOut(t, main, "rev-list", ordBranch)
	for _, s := range p.LayerSteps {
		if s.Result == wtsync.LayerCommitted && s.Branch == "layer-a" {
			if s.Commit == nil || strings.Contains(line, *s.Commit) {
				t.Errorf("step %+v, want the id from before the fold\n%s", s, human)
			}
			return
		}
	}
	t.Fatalf("no step committed at layer-a: %+v\n%s", p.LayerSteps, human)
}

// A divergence that appears between the token's check and the lock is not
// rebased over.
func TestOrderRefusesADivergenceFetchedBeforeTheLock(t *testing.T) {
	t.Parallel()
	skipShort(t)
	o := newOrdered(t)
	bare := o.bareOrigin(t)
	o.mark(t, o.bump, "Before", o.first)
	human, err := o.human(t, synccmd.SyncOptions{})
	if err != nil {
		t.Fatal(err)
	}
	before := o.refs(t)
	opts := synccmdtest.NoAgents()
	opts.Expect, opts.AllowDiverged = printedToken(t, human), true
	opts.Stack = &synccmd.StackOptions{Autosquash: true}
	opts.Hooks.BeforeRebase = func() { o.diverge(t, bare) }
	_, out, err := o.run(t, opts)
	if err == nil || !strings.Contains(err.Error()+out, "changed since the reorder was read") {
		t.Errorf("err %v, want a refusal under the lock\n%s", err, out)
	}
	if got := o.refs(t); !mapsEqual(got, before) {
		t.Errorf("a refused run moved %v, want %v", got, before)
	}
}

// diverge puts a commit of someone else on the line's remote branch and
// fetches it.
func (o *ordered) diverge(t *testing.T, bare string) {
	t.Helper()
	main := o.ctx.Repo.MainRoot
	other := testkit.GitOut(t, main, "commit-tree", o.top+"^{tree}", "-p", o.top, "-m", "feat: elsewhere "+o.was)
	testkit.GitIn(t, main, "push", "-q", "-f", bare, other+":refs/heads/"+ordBranch)
	testkit.GitIn(t, main, "fetch", "-q", "origin")
	o.was = other
}

// The look of a line already diverged gives the token the allowed run takes,
// until the remote moves again.
func TestOrderExpectTakesALineAlreadyDiverged(t *testing.T) {
	t.Parallel()
	skipShort(t)
	for name, moves := range map[string]bool{"same remote": false, "remote moved": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			o := newOrdered(t)
			bare := o.bareOrigin(t)
			o.mark(t, o.bump, "Before", o.first)
			o.diverge(t, bare)
			look := o.look(t)
			if look.Token == nil || look.Fold == nil || look.Fold.Refusal == nil {
				t.Fatalf("look %+v", look.Fold)
			}
			if moves {
				o.diverge(t, bare)
			}
			opts := synccmdtest.NoAgents()
			opts.Expect, opts.AllowDiverged = *look.Token, true
			_, out, err := o.run(t, opts)
			if (err != nil) != moves {
				t.Errorf("err %v, want refused: %v\n%s", err, moves, out)
			}
		})
	}
}

// A commit made between the run's lock and its push is not sent.
func TestOrderPushSendsOnlyTheProvedTip(t *testing.T) {
	t.Parallel()
	skipShort(t)
	o := newOrdered(t)
	bare := o.bareOrigin(t)
	o.mark(t, o.bump, "Before", o.first)
	remote := bareRefs(t, bare)
	opts := synccmdtest.NoAgents()
	opts.Push = syncrun.PushAlways
	opts.Stack = &synccmd.StackOptions{Autosquash: true}
	opts.Hooks.BeforePush = func() {
		testkit.GitIn(t, o.path, "commit", "-q", "--no-verify", "--allow-empty", "-m", "feat: too late")
	}
	_, out, err := o.run(t, opts)
	if err == nil || !strings.Contains(out, "moved since its reorder was proved") {
		t.Errorf("err %v, want the push refused\n%s", err, out)
	}
	if got := bareRefs(t, bare); got != remote {
		t.Errorf("pushed %s\n%s", got, out)
	}
}

// With a commit above the dropped order! commit, git replays it: the look's
// checks are the run's.
func TestOrderLookStopsAreTheRunsStops(t *testing.T) {
	t.Parallel()
	skipShort(t)
	for name, c := range map[string]struct{ above, interior bool }{
		"marker on top": {}, "a commit above the marker": {above: true}, "two displaced picks in a layer": {interior: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			o := newOrdered(t)
			if c.interior {
				testkit.GitIn(t, o.ctx.Repo.MainRoot, "branch", "-f", "layer-b", o.top)
				o.mark(t, o.top, "Before", o.second)
			} else {
				o.mark(t, o.second, "After", o.first)
			}
			if c.above {
				testkit.GitIn(t, o.path, "commit", "-q", "--no-verify", "--allow-empty", "-m", "feat: after the marker")
			}
			look := synccmdtest.OverviewJSONWith(t, o.ctx, synccmd.SyncOptions{NoFetch: true, Work: ordBranch,
				Stack: &synccmd.StackLook{Work: ordBranch, Autosquash: true, EachCommit: "targets"}})
			if look.Fold == nil || look.Fold.Refusal != nil {
				t.Fatalf("fold %+v", look.Fold)
			}
			var looked []string
			for _, c := range look.Fold.Checks {
				if c.TargetSubject != nil {
					looked = append(looked, *c.TargetSubject)
				}
			}
			if c.interior && !slices.Contains(looked, ordSecond) {
				t.Errorf("the look checks %q, want %q among them", looked, ordSecond)
			}
			if err := os.Remove(o.log); err != nil && !os.IsNotExist(err) {
				t.Fatal(err)
			}
			opts := synccmdtest.NoAgents()
			opts.EachCommit = "targets"
			if _, human, err := o.run(t, opts); err != nil {
				t.Fatalf("run: %v\n%s", err, human)
			}
			if ran := synccmdtest.CheckedSubjects(t, o.log); !slices.Equal(ran, looked) {
				raw, _ := json.Marshal(look.Fold.Checks)
				t.Errorf("the run checked %q, the look said %q\n%s", ran, looked, raw)
			}
		})
	}
}

// The writer leaves out a dirty branch that shares a layer's tip, as the run
// does: the refusal names the layer, not the stray.
func TestSyncOrderSkipsAStrayAsTheRunDoes(t *testing.T) {
	t.Parallel()
	skipShort(t)
	o := newOrdered(t)
	main := o.ctx.Repo.MainRoot
	peg := filepath.Join(t.TempDir(), "peg")
	testkit.GitIn(t, main, "worktree", "add", "-q", "-b", "a-peg", peg, o.first)
	gittest.WriteFile(t, filepath.Join(peg, "a.txt"), "dirty\n")
	if f := o.look(t); f.Stack == nil || slices.ContainsFunc(f.Stack.Layers, func(l syncrun.StackLayer) bool { return l.Branch == "a-peg" }) {
		t.Fatalf("the run takes the stray: %+v", f.Stack)
	}
	var out bytes.Buffer
	err := synccmd.SyncOrder(o.ctx, ordBranch, synccmd.OrderOptions{Moved: ordFirst, Anchor: ordSecond, Place: wtsync.PlaceAfter}, &out)
	if err == nil || !strings.Contains(err.Error(), "leaves layer-a with no commit of its own") {
		t.Errorf("err %v\n%s", err, out.String())
	}
	if got := testkit.GitOut(t, main, "rev-parse", ordBranch); got != o.top {
		t.Errorf("a refused order wrote %s", got)
	}
}

// The writer reads the line as the run will, with the marker on top: a dirty
// branch at the old tip is a layer then, and a move that empties it is
// refused.
func TestSyncOrderTakesABranchAtTheOldTipForALayer(t *testing.T) {
	t.Parallel()
	skipShort(t)
	o := newOrdered(t)
	main := o.ctx.Repo.MainRoot
	peg := filepath.Join(t.TempDir(), "peg")
	testkit.GitIn(t, main, "worktree", "add", "-q", "-b", "peg", peg, o.top)
	gittest.WriteFile(t, filepath.Join(peg, "a.txt"), "dirty\n")
	var out bytes.Buffer
	err := synccmd.SyncOrder(o.ctx, ordBranch, synccmd.OrderOptions{Moved: ordTop, Anchor: ordBump, Place: wtsync.PlaceBefore}, &out)
	if err == nil || !strings.Contains(err.Error(), "leaves peg with no commit of its own") {
		t.Errorf("err %v\n%s", err, out.String())
	}
	if got := testkit.GitOut(t, main, "rev-parse", ordBranch); got != o.top {
		t.Errorf("a refused order wrote %s", got)
	}
}
