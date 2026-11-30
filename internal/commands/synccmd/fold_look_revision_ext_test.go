package synccmd_test

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/anlindstrom/wt/internal/agents"
	"github.com/anlindstrom/wt/internal/commands/kit"
	"github.com/anlindstrom/wt/internal/commands/synccmd"
	"github.com/anlindstrom/wt/internal/commands/synccmd/synccmdtest"
	"github.com/anlindstrom/wt/internal/commands/testkit"
	"github.com/anlindstrom/wt/internal/gittest"
	"github.com/anlindstrom/wt/internal/wtsync"
)

// revisionLine is branch tmp/rev in its own worktree, on trunk's tip, with
// the layer low1 at "feat: a" and then each step as subject, file, content.
// The main checkout stays on trunk, so a revision names another commit there.
func revisionLine(t *testing.T, steps ...[3]string) (ctx *kit.Context, tmp string) {
	t.Helper()
	return revisionLineUnder(t, synccmdtest.StackYAML, steps...)
}

// revisionLineUnder is revisionLine with declaration on trunk.
func revisionLineUnder(t *testing.T, declaration string, steps ...[3]string) (ctx *kit.Context, tmp string) {
	t.Helper()
	ctx, _ = synccmdtest.OpenLine(t, func(main, wtDir string) {
		commit := func(msg, rel, content string) {
			gittest.WriteFile(t, filepath.Join(main, rel), content)
			gittest.Git(t, main, "add", "-A")
			gittest.Git(t, main, "commit", "-q", "--no-verify", "-m", msg)
		}
		commit("base", ".wt-sync.yaml", declaration)
		gittest.Git(t, main, "checkout", "-q", "-b", "tmp/rev")
		commit("feat: a", "a.txt", "a\n")
		gittest.Git(t, main, "branch", "low1")
		for _, s := range steps {
			commit(s[0], s[1], s[2])
		}
		gittest.Git(t, main, "checkout", "-q", "main")
		gittest.Git(t, main, "remote", "add", "origin", main)
		gittest.Git(t, main, "fetch", "-q", "origin")
		tmp = filepath.Join(wtDir, "tmp_rev")
		gittest.Git(t, main, "worktree", "add", "-q", tmp, "tmp/rev")
	})
	return ctx, tmp
}

// lookWithNotices is the look at the in-place fold of work, and what it said
// while working.
func lookWithNotices(t *testing.T, ctx *kit.Context, work string) (look, notices string) {
	t.Helper()
	var out, progress bytes.Buffer
	opts := synccmd.SyncOptions{NoFetch: true, Progress: &progress, Stack: &synccmd.StackLook{Work: work, Autosquash: true}}
	if err := synccmd.SyncWorktree(ctx, work, opts, &out); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	return out.String(), progress.String()
}

// A fixup naming its target by a revision of the line's worktree folds in the
// run, so the look names that target, with no refusal said early or late.
func TestFoldLookResolvesAFixupRevisionInTheLinesWorktree(t *testing.T) {
	t.Parallel()
	skipShort(t)
	ctx, tmp := revisionLine(t,
		[3]string{"feat: b", "b.txt", "b\n"},
		[3]string{"fixup! HEAD~1", "b.txt", "b fixed\n"})
	main := ctx.Repo.MainRoot
	target := testkit.GitOut(t, main, "rev-parse", "--short=7", "tmp/rev~1")
	look, notices := lookWithNotices(t, ctx, "tmp/rev")
	if strings.Contains(look, "refuse") || strings.Contains(notices, "refuse") {
		t.Errorf("the look refuses:\n%s%s", notices, look)
	}
	if want := "→ " + target + " feat: b"; !strings.Contains(look, want) {
		t.Errorf("the look lacks %q:\n%s", want, look)
	}
	opts := synccmdtest.NoAgents()
	opts.Stack = &synccmd.StackOptions{Autosquash: true}
	if _, human, err := synccmdtest.StackRun(t, ctx, "tmp/rev", opts); err != nil {
		t.Fatalf("%v\n%s", err, human)
	}
	if got := testkit.GitOut(t, tmp, "log", "--format=%s", "-2"); got != "feat: b\nfeat: a" {
		t.Errorf("the folded line ends %q", got)
	}
	if got := testkit.GitOut(t, tmp, "show", "HEAD:b.txt"); got != "b fixed" {
		t.Errorf("b.txt in feat: b is %q", got)
	}
}

// The context analysis resolves the revision there too: the look names the
// gap the run stops at.
func TestFoldLookFindsTheGapOfAFixupNamedByARevision(t *testing.T) {
	t.Parallel()
	skipShort(t)
	ctx, tmp := revisionLine(t,
		[3]string{"feat: b", "t.txt", "one\n"},
		[3]string{"feat: c", "c.txt", "c\n"},
		[3]string{"fixup! HEAD~3", "t.txt", "one\ntwo\n"})
	look, _ := lookWithNotices(t, ctx, "tmp/rev")
	if want := "fixup moved ahead of its context: t.txt:2 needs"; !strings.Contains(look, want) {
		t.Errorf("the look lacks %q:\n%s", want, look)
	}
	opts := synccmdtest.NoAgents()
	opts.Stack = &synccmd.StackOptions{Autosquash: true}
	fixup := testkit.GitOut(t, ctx.Repo.MainRoot, "rev-parse", "tmp/rev")
	if _, human, err := synccmdtest.StackRun(t, ctx, "tmp/rev", opts); err == nil || !strings.Contains(err.Error(), "needs you") {
		t.Fatalf("run: err %v, want the fixup handed over\n%s", err, human)
	}
	gitDir, err := wtsync.GitDir(tmp)
	if err != nil {
		t.Fatal(err)
	}
	st, ok, err := wtsync.ReadState(gitDir)
	if err != nil || !ok || st.StoppedCommit != fixup || len(st.Context) != 1 || st.Context[0].Fixup != fixup {
		t.Errorf("state %v %v: stopped at %s with context %+v, want the fixup and its gap", ok, err, st.StoppedCommit, st.Context)
	}
}

// The look reads the run's declaration: a fixup a layer step may change the
// input of keeps its note.
func TestFoldLookAnalysesTheFixupsUnderTheDeclaration(t *testing.T) {
	t.Parallel()
	skipShort(t)
	ctx, _ := revisionLineUnder(t, synccmdtest.StackYAML+"defer:\n  - run: \"true\"\n    paths: [t.txt]\n    commit: \"chore: gen\"\n    each: layer\n",
		[3]string{"feat: b", "b.txt", "b\n"},
		[3]string{"fixup! feat: a", "t.txt", "one\n"},
		[3]string{"fixup! feat: b", "t.txt", "one\ntwo\n"})
	look, _ := lookWithNotices(t, ctx, "tmp/rev")
	if want := "not analysed"; !strings.Contains(look, want) {
		t.Errorf("the look lacks %q:\n%s", want, look)
	}
}

// The in-place look says a fixup it proves applying does not stop the fold in
// place, and offers no retarget for it.
func TestFoldLookSaysAGapOfAFixupThatAppliesDoesNotStopThisFold(t *testing.T) {
	t.Parallel()
	skipShort(t)
	ctx, _ := revisionLine(t,
		[3]string{"feat: f", "f.txt", "0\n"},
		[3]string{"feat: b", "b.txt", "b\n"},
		[3]string{"feat: c", "f.txt", "1\n"},
		[3]string{"feat: back", "f.txt", "0\n"},
		[3]string{"fixup! feat: f", "f.txt", "1\n"},
		[3]string{"fixup! feat: b", "f.txt", "2\n"})
	look, _ := lookWithNotices(t, ctx, "tmp/rev")
	if want := "the fold in place applies this fixup"; !strings.Contains(look, want) {
		t.Errorf("the look lacks %q:\n%s", want, look)
	}
	if strings.Contains(look, "the fold stops there") || strings.Contains(look, "move each hunk") {
		t.Errorf("the look predicts a stop for a fixup that applies:\n%s", look)
	}
}

// What a fixup names is read before the run asks and locks. When it names
// another commit by then, or none, the run refuses and moves nothing.
func TestRunRefusesAFixupThatNamesAnotherCommitByTheLock(t *testing.T) {
	t.Parallel()
	skipShort(t)
	for name, c := range map[string]struct {
		retag []string
		now   string
	}{
		"moved":   {retag: []string{"tag", "-f", "mark", "tmp/rev~2"}, now: "tmp/rev~2"},
		"deleted": {retag: []string{"tag", "-d", "mark"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx, tmp := markedLine(t)
			main := ctx.Repo.MainRoot
			short := func(rev string) string { return testkit.GitOut(t, main, "rev-parse", "--short=7", rev) }
			now := "now names no one commit"
			if c.now != "" {
				now = "now names " + short(c.now)
			}
			wants := []string{short("tmp/rev") + ` "fixup! mark"`, "was analysed naming " + short("tmp/rev~1"), now,
				"nothing is rebased", "run the look again: wt sync tmp/rev --stack --autosquash"}
			before := tipsOf(t, main, "tmp/rev", "low1")
			opts := synccmdtest.NoAgents()
			opts.Stack = &synccmd.StackOptions{Autosquash: true}
			opts.Agents = []agents.Agent{{Name: "s", Cwd: tmp, Status: "idle"}}
			asked := false
			opts.Confirm = func([]string) bool {
				asked = true
				testkit.GitIn(t, main, c.retag...)
				return true
			}
			_, human, err := synccmdtest.StackRun(t, ctx, "tmp/rev", opts)
			if !asked || err == nil {
				t.Fatalf("run: asked %v, err %v, want it refused\n%s", asked, err, human)
			}
			for _, want := range wants {
				if !strings.Contains(human, want) {
					t.Errorf("the refusal lacks %q:\n%s", want, human)
				}
			}
			assertNothingRebased(t, ctx, tmp, before)
		})
	}
}

// A name that moves after the locked check, as git is about to arrange the
// fold, is caught in the list git made: nothing is replayed. So is one that
// stays behind the same commit and changes only the order of its folds.
func TestRunRefusesAFixupRetargetedAfterTheLockedCheck(t *testing.T) {
	t.Parallel()
	skipShort(t)
	for name, c := range map[string]struct {
		steps    [][3]string
		from, to string
	}{
		"to another commit": {
			steps: [][3]string{{"feat: b", "t.txt", "one\n"}, {"fixup! mark", "t.txt", "one\ntwo\n"}},
			from:  "tmp/rev~1", to: "tmp/rev~2",
		},
		// Behind the fixup it names then, git lists the last fixup ahead of
		// the one that adds its file.
		"within its group": {
			steps: [][3]string{{"fixup! feat: a", "a.txt", "a\nf\n"}, {"fixup! mark", "t.txt", "one\n"}, {"fixup! feat: a", "t.txt", "one\ntwo\n"}},
			from:  "tmp/rev~3", to: "tmp/rev~2",
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx, tmp := revisionLine(t, c.steps...)
			main := ctx.Repo.MainRoot
			testkit.GitIn(t, main, "tag", "mark", c.from)
			hook := filepath.Join(main, ".git", "hooks", "pre-rebase")
			gittest.WriteFile(t, hook, "#!/bin/sh\ngit tag -f mark "+testkit.GitOut(t, main, "rev-parse", c.to)+" >/dev/null\n")
			if err := os.Chmod(hook, 0o755); err != nil {
				t.Fatal(err)
			}
			before := tipsOf(t, main, "tmp/rev", "low1")
			opts := synccmdtest.NoAgents()
			opts.Stack = &synccmd.StackOptions{Autosquash: true}
			_, human, err := synccmdtest.StackRun(t, ctx, "tmp/rev", opts)
			if err == nil {
				t.Fatalf("run: want it refused\n%s", human)
			}
			for _, want := range []string{"git would fold", "which the run analysed behind", "run the look again"} {
				if !strings.Contains(human, want) {
					t.Errorf("the refusal lacks %q:\n%s", want, human)
				}
			}
			assertNothingRebased(t, ctx, tmp, before)
		})
	}
}

// Folds of folds are listed where git puts them, behind later folds of the
// first target: the run takes that order as the one it read.
func TestRunFoldsFixupsOfFixupsInGitsOrder(t *testing.T) {
	t.Parallel()
	skipShort(t)
	ctx, tmp := revisionLine(t,
		[3]string{"fixup! feat: a", "b.txt", "b\n"},
		[3]string{"fixup! mark", "c.txt", "c\n"},
		[3]string{"fixup! other", "d.txt", "d\n"},
		[3]string{"fixup! feat: a", "e.txt", "e\n"},
		[3]string{"fixup! mark", "f.txt", "f\n"})
	main := ctx.Repo.MainRoot
	testkit.GitIn(t, main, "tag", "mark", "tmp/rev~4")
	testkit.GitIn(t, main, "tag", "other", "tmp/rev~3")
	opts := synccmdtest.NoAgents()
	opts.Stack = &synccmd.StackOptions{Autosquash: true}
	if _, human, err := synccmdtest.StackRun(t, ctx, "tmp/rev", opts); err != nil {
		t.Fatalf("%v\n%s", err, human)
	}
	if got := testkit.GitOut(t, tmp, "log", "--format=%s", "-2"); got != "feat: a\nbase" {
		t.Errorf("the folded line ends %q", got)
	}
}

// A fixup --onto already carries is not replayed, so what it names by the lock
// does not refuse the run. Above an explicit --upstream git lists it all the
// same, and the run refuses.
func TestACarriedFixupIsComparedOnlyWhereTheRunReplaysIt(t *testing.T) {
	t.Parallel()
	skipShort(t)
	for name, upstream := range map[string]bool{"left out": false, "above an upstream": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx, tmp := markedLine(t)
			main := ctx.Repo.MainRoot
			base := testkit.GitOut(t, main, "rev-parse", "main")
			gittest.WriteFile(t, filepath.Join(main, "z.txt"), "z\n")
			gittest.Git(t, main, "add", "-A")
			gittest.Git(t, main, "commit", "-q", "--no-verify", "-m", "trunk: z")
			gittest.Git(t, main, "fetch", "-q", "origin")
			gittest.WriteFile(t, filepath.Join(tmp, "z.txt"), "z\n")
			testkit.GitIn(t, tmp, "add", "z.txt")
			testkit.GitIn(t, tmp, "commit", "-q", "--no-verify", "-m", "fixup! carried")
			testkit.GitIn(t, main, "tag", "carried", "tmp/rev~2")
			before := tipsOf(t, main, "tmp/rev", "low1")
			opts := synccmdtest.NoAgents()
			opts.Stack = &synccmd.StackOptions{Autosquash: true}
			opts.Onto = "origin/main"
			if upstream {
				opts.Upstream = base
			}
			opts.Agents = []agents.Agent{{Name: "s", Cwd: tmp, Status: "idle"}}
			asked := false
			opts.Confirm = func([]string) bool {
				asked = true
				testkit.GitIn(t, main, "tag", "-f", "carried", "tmp/rev~3")
				return true
			}
			_, human, err := synccmdtest.StackRun(t, ctx, "tmp/rev", opts)
			switch {
			case !asked:
				t.Fatalf("the run asked nothing: %v\n%s", err, human)
			case !upstream && err != nil:
				t.Fatalf("%v\n%s", err, human)
			case upstream:
				if err == nil || !strings.Contains(human, `"fixup! carried" was analysed naming`) {
					t.Errorf("run: err %v, want the moved tag refused\n%s", err, human)
				}
				assertNothingRebased(t, ctx, tmp, before)
			}
		})
	}
}

// The look a refusal names is of the stack the run was asked to take.
func TestTheRetargetRefusalNamesTheLookOfTheSameStack(t *testing.T) {
	t.Parallel()
	skipShort(t)
	for name, c := range map[string]struct {
		onto, upstream, each string
		alone                bool
		flags                string
	}{
		"alone":  {alone: true, flags: "--layer 'low*' --alone --no-side-branches"},
		"onto":   {onto: "origin/main", upstream: "main", flags: "--onto origin/main --upstream main --layer 'low*' --no-side-branches"},
		"checks": {each: wtsync.EachTargets, flags: "--layer 'low*' --no-side-branches --each-commit=targets"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx, tmp := markedLine(t)
			main := ctx.Repo.MainRoot
			opts := synccmdtest.NoAgents()
			opts.Stack = &synccmd.StackOptions{Autosquash: true, Layers: []string{"low*"}, NoSideBranches: true}
			opts.Onto, opts.Upstream, opts.Alone, opts.EachCommit = c.onto, c.upstream, c.alone, c.each
			opts.Agents = []agents.Agent{{Name: "s", Cwd: tmp, Status: "idle"}}
			opts.Confirm = func([]string) bool {
				testkit.GitIn(t, main, "tag", "-f", "mark", "tmp/rev~2")
				return true
			}
			_, human, err := synccmdtest.StackRun(t, ctx, "tmp/rev", opts)
			want := "run the look again: wt sync tmp/rev --stack --autosquash " + c.flags
			if err == nil || !strings.Contains(human, want) {
				t.Errorf("run: err %v, the refusal lacks %q:\n%s", err, want, human)
			}
		})
	}
}

// markedLine is a revisionLine whose fixup names the tag mark, at its target
// "feat: b".
func markedLine(t *testing.T) (ctx *kit.Context, tmp string) {
	t.Helper()
	ctx, tmp = revisionLine(t,
		[3]string{"feat: b", "t.txt", "one\n"},
		[3]string{"fixup! mark", "t.txt", "one\ntwo\n"})
	testkit.GitIn(t, ctx.Repo.MainRoot, "tag", "mark", "tmp/rev~1")
	return ctx, tmp
}

// assertNothingRebased is that a refused run left the branches at before, with
// no rebase, no handover and no stack record.
func assertNothingRebased(t *testing.T, ctx *kit.Context, tmp string, before map[string]string) {
	t.Helper()
	main := ctx.Repo.MainRoot
	for b, tip := range before {
		if got := testkit.GitOut(t, main, "rev-parse", b); got != tip {
			t.Errorf("%s moved from %s to %s", b, tip, got)
		}
	}
	if busy, err := wtsync.RebaseInProgress(tmp); err != nil || busy {
		t.Errorf("rebase in progress %v %v", busy, err)
	}
	gitDir, err := wtsync.GitDir(tmp)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok, err := wtsync.ReadState(gitDir); err != nil || ok {
		t.Errorf("handover %v %v, want none", ok, err)
	}
	if left, err := filepath.Glob(filepath.Join(main, ".git", "wt-sync-stack", "*.json")); err != nil || len(left) > 0 {
		t.Errorf("stack records left %v %v", left, err)
	}
}
