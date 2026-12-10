package synccmd_test

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"

	"github.com/anlindstrom/wt/internal/agents"
	"github.com/anlindstrom/wt/internal/commands/kit"
	"github.com/anlindstrom/wt/internal/commands/synccmd"
	"github.com/anlindstrom/wt/internal/commands/synccmd/synccmdtest"
	"github.com/anlindstrom/wt/internal/commands/syncrun"
	"github.com/anlindstrom/wt/internal/commands/testkit"
	"github.com/anlindstrom/wt/internal/gittest"
)

// foldLook is the look at the in-place fold of work.
func foldLook(t *testing.T, ctx *kit.Context, work string, alone bool) string {
	t.Helper()
	var look bytes.Buffer
	opts := synccmd.SyncOptions{NoFetch: true, Alone: alone, Stack: &synccmd.StackLook{Work: work, Autosquash: true}}
	if err := synccmd.SyncWorktree(ctx, work, opts, &look); err != nil {
		t.Fatalf("%v\n%s", err, look.String())
	}
	return look.String()
}

func tipsOf(t *testing.T, main string, branches ...string) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, b := range branches {
		out[b] = testkit.GitOut(t, main, "rev-parse", b)
	}
	return out
}

// lowLine is a line of two commits and a fixup of the first on branch
// tmp/low, in its own worktree, on top of trunk's tip, which declares the
// strategies: the line is current with trunk.
func lowLine(t *testing.T) (ctx *kit.Context, tmp string) {
	t.Helper()
	ctx, _ = synccmdtest.OpenLine(t, func(main, wtDir string) {
		write := func(rel, content string) { gittest.WriteFile(t, filepath.Join(main, rel), content) }
		commit := func(msg string) {
			gittest.Git(t, main, "add", "-A")
			gittest.Git(t, main, "commit", "-q", "--no-verify", "-m", msg)
		}
		write("base.txt", "base\n")
		write(".wt-sync.yaml", synccmdtest.StackYAML)
		commit("base")
		gittest.Git(t, main, "checkout", "-q", "-b", "tmp/low")
		write("a.txt", "a\n")
		commit("feat: a")
		write("b.txt", "b\n")
		commit("feat: b")
		write("a.txt", "a fixed\n")
		commit("fixup! feat: a")
		gittest.Git(t, main, "branch", "low1", "tmp/low~2")
		gittest.Git(t, main, "checkout", "-q", "main")
		gittest.Git(t, main, "remote", "add", "origin", main)
		gittest.Git(t, main, "fetch", "-q", "origin")
		tmp = filepath.Join(wtDir, "tmp_low")
		gittest.Git(t, main, "worktree", "add", "-q", tmp, "tmp/low")
	})
	return ctx, tmp
}

// Layers a run holds, or leaves with --alone, are not promised a move: the
// look says they stay and how the run then ends, and the run leaves exactly
// those where they are and ends so.
func TestFoldLookNamesTheLayersTheRunHolds(t *testing.T) {
	t.Parallel()
	skipShort(t)
	ctx, s := synccmdtest.StackLine(t, "")
	fixup(t, s.Paths[gittest.StackTmp], "b1.txt", "feat(s2): b1.txt")
	main := ctx.Repo.MainRoot
	got := foldLook(t, ctx, gittest.StackTmp, false)
	const ends = "not completed: 2 layers held"
	for _, want := range []string{"unchanged: s1", "re-pointed: s2, s4", "held where they are: s3 (", "s5 (", "folds the line in place; ends " + ends + "\n"} {
		if !strings.Contains(got, want) {
			t.Errorf("the look lacks %q:\n%s", want, got)
		}
	}
	before := tipsOf(t, main, append([]string{gittest.StackTmp}, s.Layers...)...)
	opts := synccmdtest.NoAgents()
	opts.Stack = &synccmd.StackOptions{Autosquash: true}
	if _, human, err := synccmdtest.StackRun(t, ctx, gittest.StackTmp, opts); err == nil || err.Error() != "not completed: "+gittest.StackTmp+" (2 layers held)" {
		t.Fatalf("the run ended with %v, the look said %q\n%s", err, ends, human)
	}
	after := tipsOf(t, main, append([]string{gittest.StackTmp}, s.Layers...)...)
	for b, moved := range map[string]bool{"s1": false, "s2": true, "s3": false, "s4": true, "s5": false, gittest.StackTmp: true} {
		if (after[b] != before[b]) != moved {
			t.Errorf("%s moved: %v, the look said %v", b, after[b] != before[b], moved)
		}
	}
}

// sideAt cuts the side branch name from at with a commit of its own, in a
// worktree it returns.
func sideAt(t *testing.T, main, name, at string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	testkit.GitIn(t, main, "worktree", "add", "-q", "-b", name, path, at)
	gittest.WriteFile(t, filepath.Join(path, name+".txt"), name+"\n")
	testkit.GitIn(t, path, "add", "-A")
	testkit.GitIn(t, path, "commit", "-q", "--no-verify", "-m", "feat("+name+"): its own")
	return path
}

// A side branch the run holds ends it "not completed", as a held layer does:
// the look's run line says how the run ends, and the run ends so. One the
// run leaves unchanged, dirty as it is, ends nothing.
func TestFoldLookSaysHowARunWithHeldSideBranchesEnds(t *testing.T) {
	t.Parallel()
	skipShort(t)
	dirty := func(t *testing.T, path, name string) {
		gittest.WriteFile(t, filepath.Join(path, name+".txt"), "work in progress\n")
	}
	noFixup := func(g gitLine) {
		g.commit("feat: low", "low.txt")
		g.git("branch", "low1")
		g.commit("feat: top", "top.txt")
	}
	cases := map[string]struct {
		line  lineStep
		sides func(t *testing.T, main string)
		ends  string
	}{
		"dirty above the top, with one stacked on it": {line: twoLayers, ends: "2 side branches held", sides: func(t *testing.T, main string) {
			path := sideAt(t, main, "side", "tmp/low")
			testkit.GitIn(t, main, "worktree", "remove", "--force", sideAt(t, main, "side2", "side"))
			dirty(t, path, "side")
		}},
		"dirty below every fold": {line: twoLayers, sides: func(t *testing.T, main string) {
			dirty(t, sideAt(t, main, "side", "low1"), "side")
		}},
		"the same commit as a dirty one, below every fold": {line: twoLayers, ends: "2 side branches held", sides: func(t *testing.T, main string) {
			testkit.GitIn(t, main, "worktree", "remove", "--force", sideAt(t, main, "side", "low1"))
			twin := filepath.Join(t.TempDir(), "twin")
			testkit.GitIn(t, main, "worktree", "add", "-q", "-b", "twin", twin, "side")
			dirty(t, twin, "side")
		}},
		"a merge commit, and no fixup to fold": {line: noFixup, ends: "1 side branch held", sides: func(t *testing.T, main string) {
			testkit.GitIn(t, main, "worktree", "remove", "--force", sideAt(t, main, "other", "low1"))
			path := sideAt(t, main, "side", "low1")
			testkit.GitIn(t, path, "merge", "-q", "--no-edit", "--no-verify", "other")
			testkit.GitIn(t, main, "worktree", "remove", "--force", path)
			testkit.GitIn(t, main, "branch", "-q", "-D", "other")
		}},
		"a held layer too": {ends: "1 layer held, 1 side branch held", line: func(g gitLine) {
			g.commit("feat: low", "low.txt")
			g.git("branch", "low1")
			g.commit("feat: top", "top.txt")
			g.commit("fixup! feat: low", "low.txt")
		}, sides: func(t *testing.T, main string) {
			low1 := filepath.Join(t.TempDir(), "low1")
			testkit.GitIn(t, main, "worktree", "add", "-q", low1, "low1")
			gittest.WriteFile(t, filepath.Join(low1, "low.txt"), "work in progress\n")
			dirty(t, sideAt(t, main, "side", "tmp/low"), "side")
		}},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx := builtLine(t, "conflicts: []\n", c.line, nil)
			c.sides(t, ctx.Repo.MainRoot)
			look := foldLook(t, ctx, "tmp/low", false)
			said := ""
			if _, after, ok := strings.Cut(look, "; ends not completed: "); ok {
				said, _, _ = strings.Cut(after, "\n")
			}
			if said != c.ends {
				t.Errorf("the look says the run ends %q, want %q:\n%s", said, c.ends, look)
			}
			_, human, err := synccmdtest.StackRun(t, ctx, "tmp/low", foldRun())
			ended := ""
			if err != nil {
				ended = err.Error()
			}
			want := ""
			if c.ends != "" {
				want = "not completed: tmp/low (" + c.ends + ")"
			}
			if ended != want {
				t.Errorf("the run ended %q, want %q\n%s", ended, want, human)
			}
		})
	}
}

func TestFoldLookWithAloneMovesNoLayer(t *testing.T) {
	t.Parallel()
	skipShort(t)
	ctx, s := synccmdtest.StackLine(t, "")
	fixup(t, s.Paths[gittest.StackTmp], "b1.txt", "feat(s2): b1.txt")
	main := ctx.Repo.MainRoot
	got := foldLook(t, ctx, gittest.StackTmp, true)
	if strings.Contains(got, "re-pointed: s") {
		t.Errorf("the look with --alone re-points a layer:\n%s", got)
	}
	if !strings.Contains(got, "--alone") {
		t.Errorf("the look does not say --alone leaves the layers:\n%s", got)
	}
	before := tipsOf(t, main, append([]string{gittest.StackTmp}, s.Layers...)...)
	opts := synccmdtest.NoAgents()
	opts.Alone = true
	opts.Stack = &synccmd.StackOptions{Autosquash: true}
	if _, human, err := synccmdtest.StackRun(t, ctx, gittest.StackTmp, opts); err != nil {
		t.Fatalf("%v\n%s", err, human)
	}
	for b, tip := range tipsOf(t, main, s.Layers...) {
		if tip != before[b] {
			t.Errorf("%s moved with --alone", b)
		}
	}
	if testkit.GitOut(t, main, "rev-parse", gittest.StackTmp) == before[gittest.StackTmp] {
		t.Error("the run did not fold the line with --alone")
	}
}

// A line on trunk's tip is skipped by a plain run, and folded by an in-place
// fold: the look says the second.
func TestFoldLookProceedsWhereTheLineIsCurrentWithTrunk(t *testing.T) {
	t.Parallel()
	skipShort(t)
	ctx, tmp := lowLine(t)
	main := ctx.Repo.MainRoot
	got := foldLook(t, ctx, "tmp/low", false)
	if strings.Contains(got, "skipped") || !strings.Contains(got, "folds the line in place") {
		t.Errorf("the look does not promise the fold:\n%s", got)
	}
	if want := "  fold: 1 fixup, applies at its target"; summaryBlock(got) != want {
		t.Errorf("summary %q, want %q:\n%s", summaryBlock(got), want, got)
	}
	wantSummary(t, synccmdtest.OverviewJSONWith(t, ctx, summaryLook()).Fold, "done 1 1 0 0 0")
	old := tipsOf(t, main, "tmp/low", "low1")
	opts := synccmdtest.NoAgents()
	opts.Stack = &synccmd.StackOptions{Autosquash: true}
	if _, human, err := synccmdtest.StackRun(t, ctx, "tmp/low", opts); err != nil {
		t.Fatalf("%v\n%s", err, human)
	}
	for b, tip := range tipsOf(t, main, "tmp/low", "low1") {
		if tip == old[b] {
			t.Errorf("%s did not move, the look said it folds", b)
		}
	}
	if out := testkit.GitOut(t, tmp, "log", "--format=%s", "--grep=^fixup!"); out != "" {
		t.Errorf("a fixup is left: %s", out)
	}
}

// A line behind its own remote is refused by a stack run, on trunk's tip or
// behind it: the look says so, where it would otherwise promise the fold.
func TestFoldLookRefusesALineBehindItsOwnRemote(t *testing.T) {
	t.Parallel()
	skipShort(t)
	for name, behindTrunk := range map[string]bool{"on trunk's tip": false, "behind trunk": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			refusedBehindOwnRemote(t, behindTrunk)
		})
	}
}

func refusedBehindOwnRemote(t *testing.T, behindTrunk bool) {
	t.Helper()
	ctx, tmp := lowLine(t)
	main := ctx.Repo.MainRoot
	if behindTrunk {
		testkit.GitIn(t, main, "commit", "-q", "--no-verify", "--allow-empty", "-m", "feat: trunk's own")
		testkit.GitIn(t, main, "fetch", "-q", "origin")
	}
	gittest.WriteFile(t, filepath.Join(tmp, "c.txt"), "c\n")
	testkit.GitIn(t, tmp, "add", "-A")
	testkit.GitIn(t, tmp, "commit", "-q", "--no-verify", "-m", "feat: c")
	testkit.GitIn(t, tmp, "update-ref", "refs/remotes/origin/tmp/low", testkit.GitOut(t, tmp, "rev-parse", "HEAD"))
	testkit.GitIn(t, tmp, "reset", "-q", "--hard", "HEAD~1")
	old := testkit.GitOut(t, main, "rev-parse", "tmp/low")
	got := foldLook(t, ctx, "tmp/low", false)
	if !strings.Contains(got, "refused: behind its own remote") || strings.Contains(got, "folds the line in place") {
		t.Errorf("the look does not refuse:\n%s", got)
	}
	opts := synccmdtest.NoAgents()
	opts.Stack = &synccmd.StackOptions{Autosquash: true}
	if _, human, err := synccmdtest.StackRun(t, ctx, "tmp/low", opts); err == nil {
		t.Fatalf("the run was not refused\n%s", human)
	}
	if testkit.GitOut(t, main, "rev-parse", "tmp/low") != old {
		t.Error("a refused run moved the line")
	}
}

// A fixup whose name finds no commit refuses the whole fold: the look says
// so, with the run's reason, and lists no fold it will not make. The run is
// refused before it reads the stack, as docs/json.md says of its --json.
func TestFoldLookRefusesAnUnresolvedFixup(t *testing.T) {
	t.Parallel()
	skipShort(t)
	ctx, tmp := lowLine(t)
	main := ctx.Repo.MainRoot
	fixup(t, tmp, "b.txt", "feat: nowhere")
	old := testkit.GitOut(t, main, "rev-parse", "tmp/low")
	got := foldLook(t, ctx, "tmp/low", false)
	for _, want := range []string{"refused:", `names no commit earlier on the line ("feat: nowhere")`} {
		if !strings.Contains(got, want) {
			t.Errorf("the look lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "folds the line in place") || strings.Contains(got, "fold in place") || strings.Contains(got, "re-pointed") {
		t.Errorf("the look promises a fold:\n%s", got)
	}
	opts := synccmdtest.NoAgents()
	opts.Stack = &synccmd.StackOptions{Autosquash: true}
	res, human, err := synccmdtest.StackRun(t, ctx, "tmp/low", opts)
	if err == nil || !strings.Contains(err.Error()+human, "names no commit earlier on the line") {
		t.Fatalf("the run was not refused for it: %v\n%s", err, human)
	}
	p := synccmdtest.Participant(t, res, "tmp/low")
	if res.Outcome != "refused" || res.Error == nil || *res.Error != err.Error() || p.Result != syncrun.ResultNotRun || p.Reason != nil || p.Stack != nil || p.Fold != nil {
		t.Errorf("outcome %s, error %v, the worktree %s (%v) with stack %v and fold %v; want refused with the error, notRun and neither", res.Outcome, res.Error, p.Result, p.Reason, p.Stack, p.Fold)
	}
	if testkit.GitOut(t, main, "rev-parse", "tmp/low") != old {
		t.Error("a refused run moved the line")
	}
}

// A layer whose worktree another run has locked is held by the run, clean as
// it is: the look names it held, in the run's words, and promises it no move.
func TestFoldLookHoldsALayerAnotherRunHasLocked(t *testing.T) {
	t.Parallel()
	skipShort(t)
	ctx, tmp := lowLine(t)
	main := ctx.Repo.MainRoot
	low1 := filepath.Join(filepath.Dir(tmp), "low1")
	testkit.GitIn(t, main, "worktree", "add", "-q", low1, "low1")
	holdLock(t, low1)
	fold := synccmdtest.OverviewJSONWith(t, ctx, summaryLook()).Fold
	if len(fold.Held) != 1 || fold.Held[0].Branch != "low1" || len(fold.Repointed) != 0 {
		t.Fatalf("the look holds %+v and re-points %v, want low1 held", fold.Held, fold.Repointed)
	}
	old := testkit.GitOut(t, main, "rev-parse", "low1")
	res, human, err := synccmdtest.StackRun(t, ctx, "tmp/low", foldRun())
	if err == nil || !strings.Contains(err.Error(), "1 layer held") {
		t.Fatalf("err %v, want the held layer\n%s", err, human)
	}
	layers := synccmdtest.Participant(t, res, "tmp/low").Stack.Layers
	if len(layers) != 1 || layers[0].Held == nil || *layers[0].Held != fold.Held[0].Why {
		t.Errorf("the run holds %+v, the look said %q\n%s", layers, fold.Held[0].Why, human)
	}
	if testkit.GitOut(t, main, "rev-parse", "low1") != old {
		t.Errorf("the run moved a locked layer\n%s", human)
	}
}

// A line with no fixup has nothing to fold: the look says the fold changes
// nothing, and the run moves no ref.
func TestFoldLookOfALineWithNoFixupChangesNothing(t *testing.T) {
	t.Parallel()
	skipShort(t)
	ctx := builtLine(t, "conflicts: []\n", func(g gitLine) {
		g.commit("feat: low", "low.txt")
		g.git("branch", "low1")
		g.commit("feat: top", "top.txt")
	}, nil)
	main := ctx.Repo.MainRoot
	wantAll(t, foldLook(t, ctx, "tmp/low", false), "has no fixup to fold", "the fold changes nothing")
	before := tipsOf(t, main, "low1", "tmp/low")
	if _, human, err := synccmdtest.StackRun(t, ctx, "tmp/low", foldRun()); err != nil {
		t.Fatalf("%v\n%s", err, human)
	}
	for b, tip := range tipsOf(t, main, "low1", "tmp/low") {
		if tip != before[b] {
			t.Errorf("%s moved from %s to %s", b, before[b], tip)
		}
	}
}

// With an idle session in the worktree the look says the run asks first, and
// the run asks before it folds anything.
func TestFoldLookSaysTheRunAsksFirstUnderAnIdleSession(t *testing.T) {
	t.Parallel()
	skipShort(t)
	ctx := builtLine(t, "conflicts: []\n", twoLayers, nil)
	main := ctx.Repo.MainRoot
	parked := agents.Agent{ID: "p1", Name: "parked-1", Kind: "interactive", Status: "idle", Cwd: worktreeOf(t, ctx, "tmp/low")}
	testkit.ListedSessions(ctx, parked)
	wantAll(t, foldLook(t, ctx, "tmp/low", false), "folds the line in place; asks first: session parked-1 (idle) is in it")
	before := tipsOf(t, main, "tmp/low")
	run := foldRun()
	run.Agents = []agents.Agent{parked}
	var asked []string
	run.Confirm = func(works []string) bool { asked = works; return false }
	_, human, err := synccmdtest.StackRun(t, ctx, "tmp/low", run)
	if err != nil || len(asked) != 1 || asked[0] != "tmp/low" {
		t.Fatalf("the run asked about %v and ended %v\n%s", asked, err, human)
	}
	if after := tipsOf(t, main, "tmp/low"); after["tmp/low"] != before["tmp/low"] {
		t.Errorf("the run folded the line after a no:\n%s", human)
	}
}
