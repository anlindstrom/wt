package synccmd_test

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/anlindstrom/wt/internal/commands/kit"
	"github.com/anlindstrom/wt/internal/commands/synccmd"
	"github.com/anlindstrom/wt/internal/commands/synccmd/synccmdtest"
	"github.com/anlindstrom/wt/internal/commands/syncfix"
	"github.com/anlindstrom/wt/internal/commands/testkit"
	"github.com/anlindstrom/wt/internal/gittest"
	"github.com/anlindstrom/wt/internal/wtsync"
)

// partwayLine is the layer low1 (feat: a1, docs: notes, feat: a2), then
// feat: b, feat: c and feat: d, the layer low2 ending at feat: c, and at the
// top the commit fold makes. The check logs the subject it ran at, and
// docs: notes changes no path of it.
func partwayLine(t *testing.T, script, defers string, fold lineStep) (*kit.Context, string) {
	t.Helper()
	log := filepath.Join(t.TempDir(), "checks.log")
	yaml := "conflicts: []\neach_commit:\n  - run: |\n      git log -1 --format=%s >> '" + log + "'\n" + script +
		"    paths: ['*.txt']\n" + defers
	ctx := builtLine(t, yaml, func(g gitLine) {
		g.commit("feat: a1", "a1.txt")
		g.commit("docs: notes", "notes.md")
		g.commit("feat: a2", "a2.txt")
		g.git("branch", "low1")
		g.commit("feat: b", "b.txt")
		g.commit("feat: c", "c.txt")
		g.git("branch", "low2")
		g.commit("feat: d", "d.txt")
		fold(g)
	}, nil)
	return ctx, log
}

func fixupOfC(g gitLine) { g.commit("fixup! feat: c", "c.txt") }

// subjects is the check log's lines, and empties it.
func subjects(t *testing.T, log string) []string {
	t.Helper()
	b, err := os.ReadFile(log)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(log); err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSpace(string(b)), "\n")
}

// listed is the subjects of the look's check list: those it checks, and
// those it says why not, as "subject: why".
func listed(look string) (checked, not []string) {
	for _, line := range strings.Split(checkSection(look), "\n") {
		f := strings.SplitN(strings.TrimSpace(line), "  ", 3)
		switch {
		case !strings.HasPrefix(line, "  ") || len(f) < 2 || strings.HasPrefix(f[0], "▸"):
		case len(f) == 2:
			checked = append(checked, f[1])
		default:
			not = append(not, f[1]+": "+strings.Trim(f[2], "()"))
		}
	}
	return checked, not
}

func foldWith(t *testing.T, ctx *kit.Context, mode string) (int, string) {
	t.Helper()
	opts := foldRun()
	opts.EachCommit = mode
	res, human, err := synccmdtest.StackRun(t, ctx, "tmp/low", opts)
	if err != nil {
		t.Fatalf("%v\n%s", err, human)
	}
	return synccmdtest.Participant(t, res, "tmp/low").Checked, human
}

// #264: a fold checks nothing at a commit it leaves as the very commit it
// was, in a layer it changes as in one it does not, says how many, and the
// look lists what the run then does.
func TestAFoldChecksNoCommitItLeavesAsItWas(t *testing.T) {
	t.Parallel()
	skipShort(t)
	const layer, commit = ": not checked: the fold leaves layer low1 unchanged", ": not checked: unchanged by this run"
	for _, tc := range []struct {
		mode    string
		checked []string
		not     []string
		count   string
	}{
		{"all", []string{"feat: c", "feat: d"}, []string{"feat: a1" + layer, "feat: a2" + layer, "feat: b" + commit}, "3 unchanged commits not checked"},
		{"targets", []string{"feat: c", "feat: d"}, []string{"feat: a2" + layer}, "1 unchanged commit not checked"},
		{"tips", []string{"feat: c", "feat: d"}, nil, "1 unchanged commit not checked"},
		{"off", nil, nil, ""},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			t.Parallel()
			ctx, log := partwayLine(t, "", "", fixupOfC)
			// The look takes no --each-commit=tips or off.
			if tc.mode == "all" || tc.mode == "targets" {
				opts := synccmd.SyncOptions{Stack: &synccmd.StackLook{}}
				if tc.mode == "targets" {
					opts.Stack.EachCommit = tc.mode
				}
				look := lookOf(t, ctx, opts)
				checked, not := listed(look)
				if !slices.Equal(checked, tc.checked) || !slices.Equal(not, tc.not) {
					t.Errorf("the look checks %q and not %q, want %q and %q\n%s", checked, not, tc.checked, tc.not, look)
				}
				wantAll(t, look, "\n  "+tc.count+"\n")
				subjects(t, log)
			}
			n, human := foldWith(t, ctx, tc.mode)
			if got := subjects(t, log); !slices.Equal(got, tc.checked) || n != len(tc.checked) {
				t.Errorf("checked %q (%d), want %q\n%s", got, n, tc.checked, human)
			}
			switch {
			case tc.count == "" && strings.Contains(human, "unchanged commit"):
				t.Errorf("the run counts commits with checks off:\n%s", human)
			case tc.count != "" && strings.Count(human, "⏭ "+tc.count+"\n") != 1:
				t.Errorf("the run does not say %q once:\n%s", tc.count, human)
			}
		})
	}
}

// A commit git replays is checked, though its tree and its parent's are what
// they were: only a commit with the same id counts as unchanged.
func TestAFoldChecksARewrittenCommitWithTheSameTree(t *testing.T) {
	t.Parallel()
	skipShort(t)
	ctx, log := partwayLine(t, "", "", func(g gitLine) {
		g.git("commit", "-q", "--no-verify", "--allow-empty", "-m", "amend! feat: b", "-m", "feat: b reworded")
	})
	main := ctx.Repo.MainRoot
	tree := testkit.GitOut(t, main, "rev-parse", "tmp/low^{tree}")
	_, human := foldWith(t, ctx, "")
	if got, want := subjects(t, log), []string{"feat: b reworded", "feat: c", "feat: d"}; !slices.Equal(got, want) {
		t.Errorf("checked %q, want %q\n%s", got, want, human)
	}
	if got := testkit.GitOut(t, main, "rev-parse", "tmp/low^{tree}"); got != tree {
		t.Fatalf("the tree changed: %s, was %s", got, tree)
	}
}

// #253: where an owed step runs, the layer's tip is checked, in the default
// mode too, and no other commit that keeps its id. The step may rewrite what
// is above, so the look gives those as an upper bound, and says its layer may
// be re-pointed where the step can commit: the run then moves it, and leaves
// it where the step declares no commit.
func TestAFoldChecksTheTipOfALayerWhoseOwedStepRuns(t *testing.T) {
	t.Parallel()
	skipShort(t)
	for _, tc := range []struct {
		name, step, commit string
		checked            []string
		count              string
	}{
		{"the step changes nothing", "true", "", []string{"feat: a2", "feat: c", "feat: d"}, "2 unchanged commits not checked"},
		{"the step commits", "echo made > gen.lock; git add gen.lock", "    commit: \"chore: gen\"\n", []string{"feat: a2", "feat: b", "feat: c", "feat: d"}, "1 unchanged commit not checked"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			defers := fmt.Sprintf("defer:\n  - run: %q\n    each: layer\n    paths: [gen.lock]\n%s", tc.step, tc.commit)
			ctx, log := partwayLine(t, "", defers, fixupOfC)
			oweAt(t, ctx, tc.step, "low1")
			look := lookOf(t, ctx, synccmd.SyncOptions{})
			checked, not := listed(look)
			if want := []string{"feat: a2", "feat: b", "feat: c", "feat: d"}; !slices.Equal(checked, want) ||
				!slices.Equal(not, []string{"feat: a1: not checked: unchanged by this run"}) {
				t.Errorf("the look checks %q and not %q\n%s", checked, not, look)
			}
			layers := "\n  layers unchanged: low1; re-pointed: low2\n"
			if tc.commit != "" {
				layers = "\n  layers unchanged: none; re-pointed: low2\n  may be re-pointed, if a step commits on them or below: low1\n"
			}
			wantAll(t, look, "checks up to 4 commits", "\n  at least 1 unchanged commit not checked\n", layers)
			old := testkit.GitOut(t, ctx.Repo.MainRoot, "rev-parse", "low1")
			_, human := foldWith(t, ctx, "")
			if got := subjects(t, log); !slices.Equal(got, tc.checked) {
				t.Errorf("checked %q, want %q\n%s", got, tc.checked, human)
			}
			wantAll(t, human, "step "+tc.step+" layer 1/3 low1", "⏭ "+tc.count+"\n")
			if moved := testkit.GitOut(t, ctx.Repo.MainRoot, "rev-parse", "low1") != old; moved != (tc.commit != "") {
				t.Errorf("low1 moved: %v, with a step that commits: %v\n%s", moved, tc.commit != "", human)
			}
		})
	}
}

// With no fixup on the line an owed step still runs, and one that commits
// moves its layer and the ones above: the look says they may be re-pointed,
// and does not say the fold changes nothing.
func TestAFoldWithNoFixupSaysAnOwedStepMayMoveItsLayer(t *testing.T) {
	t.Parallel()
	skipShort(t)
	const step = "echo made > gen.lock; git add gen.lock"
	defers := fmt.Sprintf("defer:\n  - run: %q\n    each: layer\n    paths: [gen.lock]\n    commit: \"chore: gen\"\n", step)
	ctx, _ := partwayLine(t, "", defers, func(gitLine) {})
	oweAt(t, ctx, step, "low1")
	look := lookOf(t, ctx, synccmd.SyncOptions{})
	wantAll(t, look, "\n  may be re-pointed, if a step commits on them or below: low1, low2\n")
	if strings.Contains(look, "changes nothing") {
		t.Errorf("the look says the fold changes nothing:\n%s", look)
	}
	main := ctx.Repo.MainRoot
	old := tipsOf(t, main, "low1", "low2")
	_, human := foldWith(t, ctx, "")
	for b, tip := range tipsOf(t, main, "low1", "low2") {
		if tip == old[b] {
			t.Errorf("%s did not move, the look said it may\n%s", b, human)
		}
	}
}

// The count of unchanged commits is the whole run's: it is kept across a
// handover and across a resume an interrupt cut short.
func TestTheUnchangedCountSurvivesAHandoverAndAnInterrupt(t *testing.T) {
	t.Parallel()
	skipShort(t)
	const count = "⏭ 3 unchanged commits not checked\n"
	if os.Getenv(testkit.InterruptChild) == "" {
		out, status := testkit.InterruptedChild(t)
		_, rest, found := strings.Cut(out, "MAIN=")
		if status != kit.InterruptStatus || !found {
			t.Fatalf("status %d:\n%s", status, out)
		}
		main, _, _ := strings.Cut(rest, "\n")
		ctx, err := kit.Open(main, &bytes.Buffer{})
		if err != nil {
			t.Fatal(err)
		}
		var human bytes.Buffer
		if err := syncfix.SyncResume(ctx, "tmp/low", syncfix.ResumeOptions{VerbOptions: synccmdtest.NoAgents().VerbOptions}, &human); err != nil {
			t.Fatalf("%v\n%s\n%s", err, human.String(), out)
		}
		if strings.Count(human.String(), count) != 1 {
			t.Errorf("the last resume does not say %q once:\n%s\n%s", count, human.String(), out)
		}
		return
	}
	flags := t.TempDir()
	fail, kill := filepath.Join(flags, "fail"), filepath.Join(flags, "kill")
	script := "      s=$(git log -1 --format=%s)\n" +
		"      if [ \"$s\" = 'feat: c' ] && [ -f '" + fail + "' ]; then rm '" + fail + "'; exit 1; fi\n" +
		"      if [ \"$s\" = 'feat: d' ] && [ -f '" + kill + "' ]; then rm '" + kill + "'; kill -INT $PPID; sleep 30; fi\n"
	ctx, _ := partwayLine(t, script, "", fixupOfC)
	testkit.WriteFile(t, flags, "fail", "")
	testkit.WriteFile(t, flags, "kill", "")
	fmt.Printf("MAIN=%s\n", ctx.Repo.MainRoot)
	res, human, _ := synccmdtest.StackRun(t, ctx, "tmp/low", foldRun())
	if p := synccmdtest.Participant(t, res, "tmp/low"); !strings.Contains(human, count) {
		fmt.Printf("%s: the handover does not say the count:\n%s\n", p.Result, human)
		os.Exit(1)
	}
	err := syncfix.SyncResume(ctx, "tmp/low", syncfix.ResumeOptions{VerbOptions: synccmdtest.NoAgents().VerbOptions}, os.Stdout)
	t.Fatalf("the resume returned (%v) instead of being interrupted", err)
}

// resume goes on with the stopped run of tmp/low.
func resume(t *testing.T, ctx *kit.Context) string {
	t.Helper()
	var human bytes.Buffer
	if err := syncfix.SyncResume(ctx, "tmp/low", syncfix.ResumeOptions{VerbOptions: synccmdtest.NoAgents().VerbOptions}, &human); err != nil {
		t.Fatalf("%v\n%s", err, human.String())
	}
	return human.String()
}

func oweAt(t *testing.T, ctx *kit.Context, step, layer string) {
	t.Helper()
	owed := &wtsync.Owed{Branch: "tmp/low", Epoch: 1, Steps: []wtsync.OwedStep{{Step: step, Layer: layer, Why: "docker did not answer"}}}
	if err := wtsync.WriteOwed(ctx.Repo.MainRoot, owed); err != nil {
		t.Fatal(err)
	}
}

// loggedChecks is a declaration with one check of the .txt files, logging the
// subject it ran at, and defers after it.
func loggedChecks(t *testing.T, defers string) (yaml, log string) {
	t.Helper()
	log = filepath.Join(t.TempDir(), "checks.log")
	return "conflicts: []\neach_commit:\n  - run: git log -1 --format=%s >> '" + log + "'\n    paths: ['*.txt']\n" + defers, log
}

// An owed step's layer is checked at its tip where the fold rewrote it too,
// though the tip itself changes nothing a check lists.
func TestAFoldChecksARewrittenTipOfALayerWhoseOwedStepRuns(t *testing.T) {
	t.Parallel()
	skipShort(t)
	yaml, log := loggedChecks(t, "defer:\n  - run: 'true'\n    each: layer\n    paths: [none]\n")
	ctx := builtLine(t, yaml, func(g gitLine) {
		g.commit("feat: low", "low.txt")
		g.git("branch", "low1")
		g.commit("feat: src", "src.txt")
		g.commit("docs: tip", "notes.md")
		g.git("branch", "low2")
		g.commit("fixup! feat: low", "low.txt")
	}, nil)
	oweAt(t, ctx, "true", "low2")
	look := lookOf(t, ctx, synccmd.SyncOptions{})
	_, human := foldWith(t, ctx, "")
	want := []string{"feat: low", "feat: src", "docs: tip"}
	if checked, _ := listed(look); !slices.Equal(checked, want) {
		t.Errorf("the look checks %q, want %q\n%s", checked, want, look)
	}
	if got := subjects(t, log); !slices.Equal(got, want) {
		t.Errorf("checked %q, want %q\n%s", got, want, human)
	}
}

// An owed step that folds into a commit of its layer rewrites it and what is
// above it there: a commit passed over as unchanged is then checked, and not
// counted, and the look does not promise it stays.
func TestAFoldChecksACommitAnOwnerFoldRewritesAfterPassingItOver(t *testing.T) {
	t.Parallel()
	skipShort(t)
	const step = "echo regenerated > gen.lock"
	yaml, log := loggedChecks(t, "defer:\n  - run: "+step+"\n    each: layer\n    fold: owner\n    paths: [gen.lock]\n")
	ctx := builtLine(t, yaml, func(g gitLine) {
		g.commit("feat: a1", "a1.txt")
		g.commit("feat: own", "own.txt", "gen.lock")
		g.commit("feat: after", "after.txt")
		g.git("branch", "low1")
		g.commit("feat: c", "c.txt")
		g.commit("fixup! feat: c", "c.txt")
	}, nil)
	oweAt(t, ctx, step, "low1")
	look := lookOf(t, ctx, synccmd.SyncOptions{})
	checked, not := listed(look)
	if !slices.Contains(checked, "feat: own") || !slices.Equal(not, []string{"feat: a1: not checked: unchanged by this run"}) {
		t.Errorf("the look checks %q and not %q\n%s", checked, not, look)
	}
	wantAll(t, look, "\n  at least 1 unchanged commit not checked\n")
	_, human := foldWith(t, ctx, "")
	if got, want := subjects(t, log), []string{"feat: after", "feat: own", "feat: c"}; !slices.Equal(got, want) {
		t.Errorf("checked %q, want %q\n%s", got, want, human)
	}
	wantAll(t, human, "⏭ 1 unchanged commit not checked\n")
}

// editLine is partwayLine with no fixup, stopped at feat: b by an --edit run,
// whose check log is emptied.
func editLine(t *testing.T, defers string) (*kit.Context, string) {
	t.Helper()
	ctx, log := partwayLine(t, "", defers, func(gitLine) {})
	opts := synccmdtest.NoAgents()
	opts.Stack = &synccmd.StackOptions{Edit: testkit.GitOut(t, ctx.Repo.MainRoot, "rev-parse", "low2~1")}
	if _, human, err := synccmdtest.StackRun(t, ctx, "tmp/low", opts); !strings.Contains(human, "needs you") {
		t.Fatalf("not stopped at the edit: %v\n%s", err, human)
	}
	subjects(t, log)
	return ctx, log
}

// A resume of an edit with no per-layer step is still a stack run: what is
// above an edit nobody amended is unchanged.
func TestAnUnamendedEditChecksTheEditedCommitAlone(t *testing.T) {
	t.Parallel()
	skipShort(t)
	ctx, log := editLine(t, "")
	human := resume(t, ctx)
	if got, want := subjects(t, log), []string{"feat: b"}; !slices.Equal(got, want) {
		t.Errorf("checked %q, want %q\n%s", got, want, human)
	}
	wantAll(t, human, "⏭ 2 unchanged commits not checked\n")
}

// An interrupt at an unchanged commit's stop, before it is recorded as passed
// over, leaves nothing for the next resume to run there.
func TestAResumeRunsNoCheckAtAnUnchangedStopNoCheckStartedAt(t *testing.T) {
	skipShort(t)
	if os.Getenv(testkit.InterruptChild) == "" {
		t.Parallel()
		out, status := testkit.InterruptedChild(t)
		ctx, log := interrupted(t, out, status)
		human := resume(t, ctx)
		if got, want := subjects(t, log), []string{"feat: b"}; !slices.Equal(got, want) {
			t.Errorf("checked %q, want %q\n%s\n%s", got, want, human, out)
		}
		wantAll(t, human, "⏭ 2 unchanged commits not checked\n")
		return
	}
	ctx, log := editLine(t, "")
	fmt.Printf("MAIN=%s\nLOG=%s\n", ctx.Repo.MainRoot, log)
	// A git that interrupts the run as it reads what feat: c changes.
	bin, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	shim := t.TempDir()
	gittest.WriteExecutable(t, filepath.Join(shim, "git"), "#!/bin/sh\n"+
		"case \" $* \" in *' diff-tree '*) if [ \"$('"+bin+"' log -1 --format=%s 2>/dev/null)\" = 'feat: c' ] && [ ! -f '"+shim+"/done' ]; then touch '"+shim+"/done'; kill -INT $PPID; sleep 30; fi ;; esac\n"+
		"exec '"+bin+"' \"$@\"\n")
	t.Setenv("PATH", shim+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Fatalf("the resume returned instead of being interrupted:\n%s", resume(t, ctx))
}

// interrupted is the repository and the check log an interrupted child named.
func interrupted(t *testing.T, out string, status int) (*kit.Context, string) {
	t.Helper()
	_, rest, found := strings.Cut(out, "MAIN=")
	if status != kit.InterruptStatus || !found {
		t.Fatalf("status %d:\n%s", status, out)
	}
	main, rest, _ := strings.Cut(rest, "\n")
	ctx, err := kit.Open(main, &bytes.Buffer{})
	if err != nil {
		t.Fatal(err)
	}
	log := ""
	if _, after, ok := strings.Cut(rest, "LOG="); ok {
		log, _, _ = strings.Cut(after, "\n")
	}
	return ctx, log
}

// The count outlives the rebase itself: a resume interrupted once git has
// finished leaves it for the next one to say.
func TestTheUnchangedCountSurvivesAnInterruptAfterTheRebase(t *testing.T) {
	t.Parallel()
	skipShort(t)
	if os.Getenv(testkit.InterruptChild) == "" {
		out, status := testkit.InterruptedChild(t)
		ctx, _ := interrupted(t, out, status)
		if human := resume(t, ctx); !strings.Contains(human, "⏭ 3 unchanged commits not checked\n") {
			t.Errorf("the last resume does not say the count:\n%s\n%s", human, out)
		}
		return
	}
	flags := t.TempDir()
	fail, kill := filepath.Join(flags, "fail"), filepath.Join(flags, "kill")
	script := "      if [ \"$(git log -1 --format=%s)\" = 'feat: c' ] && [ -f '" + fail + "' ]; then rm '" + fail + "'; exit 1; fi\n"
	after := "defer:\n  - run: |\n      if [ -f '" + kill + "' ]; then rm '" + kill + "'; kill -INT $PPID; sleep 30; fi\n"
	ctx, _ := partwayLine(t, script, after, fixupOfC)
	testkit.WriteFile(t, flags, "fail", "")
	testkit.WriteFile(t, flags, "kill", "")
	fmt.Printf("MAIN=%s\n", ctx.Repo.MainRoot)
	_, _, _ = synccmdtest.StackRun(t, ctx, "tmp/low", foldRun())
	t.Fatalf("the resume returned instead of being interrupted:\n%s", resume(t, ctx))
}

// The look counts an unchanged commit as one that would be checked only where
// the run finds the check's script: a tracked one added above it is not there.
func TestTheUncheckedCountLeavesOutACommitThatPredatesTheScript(t *testing.T) {
	t.Parallel()
	skipShort(t)
	ctx := builtLine(t, "conflicts: []\neach_commit:\n  - run: bin/check.sh\n    paths: ['*.txt']\n", func(g gitLine) {
		g.commit("feat: a1", "a1.txt")
		gittest.WriteExecutable(g.t, filepath.Join(g.main, "bin", "check.sh"), "#!/bin/sh\n")
		g.commit("chore: the check")
		g.commit("feat: a2", "a2.txt")
		g.git("branch", "low1")
		g.commit("feat: c", "c.txt")
		g.commit("fixup! feat: c", "c.txt")
	}, func(g gitLine) {
		gittest.WriteExecutable(g.t, filepath.Join(g.main, "bin", "check.sh"), "#!/bin/sh\n")
		g.commit("chore: the check on trunk")
	})
	wantAll(t, lookOf(t, ctx, synccmd.SyncOptions{}), "\n  1 unchanged commit not checked\n")
	_, human := foldWith(t, ctx, "")
	wantAll(t, human, "⏭ 1 unchanged commit not checked\n")
}

// A need only an unchanged commit calls for is not probed, so whether that
// commit would have been checked is not known: the count is a lower bound.
func TestTheUncheckedCountIsALowerBoundOverAnUnprobedNeed(t *testing.T) {
	t.Parallel()
	skipShort(t)
	yaml := "conflicts: []\neach_commit:\n  - run: 'true'\n    paths: [a1.txt]\n    needs: [docker]\n  - run: 'true'\n    paths: [a2.txt, c.txt]\n"
	ctx := builtLine(t, yaml, func(g gitLine) {
		g.commit("feat: a1", "a1.txt")
		g.commit("feat: a2", "a2.txt")
		g.git("branch", "low1")
		g.commit("feat: c", "c.txt")
		g.commit("fixup! feat: c", "c.txt")
	}, nil)
	look := lookOf(t, ctx, synccmd.SyncOptions{})
	wantAll(t, look, "\n  at least 1 unchanged commit not checked\n")
	if strings.Contains(look, "did not answer") {
		t.Errorf("the look probes a need nothing due has:\n%s", look)
	}
	opts := foldRun()
	opts.Probes = synccmdtest.DockerDown().Probes()
	_, human, err := synccmdtest.StackRun(t, ctx, "tmp/low", opts)
	if err != nil {
		t.Fatalf("%v\n%s", err, human)
	}
	wantAll(t, human, "⏭ at least 1 unchanged commit not checked\n")
}

// wt sync steps checks every commit it replays under all, the first included,
// which git leaves where it is without recording it.
func TestSyncStepsUnderAllChecksTheFirstCommit(t *testing.T) {
	t.Parallel()
	skipShort(t)
	ctx, log := partwayLine(t, "", "defer:\n  - run: 'true'\n    each: layer\n", func(gitLine) {})
	opts := synccmdtest.NoAgents()
	opts.Stack = &synccmd.StackOptions{}
	opts.Steps = &synccmd.StepsOptions{All: true, EachCommit: "all"}
	_, human, err := synccmdtest.StackRun(t, ctx, "tmp/low", opts)
	if err != nil {
		t.Fatalf("%v\n%s", err, human)
	}
	if got, want := subjects(t, log), []string{"feat: a1", "feat: a2", "feat: b", "feat: c", "feat: d"}; !slices.Equal(got, want) {
		t.Errorf("checked %q, want %q\n%s", got, want, human)
	}
}

// shimGit puts in front of PATH a git that runs the real one, after running
// when at the first call whose arguments match the shell pattern args, once.
func shimGit(t *testing.T, args, when string) {
	t.Helper()
	bin, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	shim := t.TempDir()
	gittest.WriteExecutable(t, filepath.Join(shim, "git"), "#!/bin/sh\n"+
		"case \" $* \" in "+args+") if [ ! -f '"+shim+"/done' ]; then touch '"+shim+"/done'; "+when+"; fi ;; esac\n"+
		"exec '"+bin+"' \"$@\"\n")
	t.Setenv("PATH", shim+string(os.PathListSeparator)+os.Getenv("PATH"))
}

// An interrupt at the recheck of an owner fold leaves the next resume to fold
// again from where the layer's steps started: no commit is lost, and each one
// the fold replaces gets its check.
func TestAnInterruptedOwnerFoldIsFoldedAgainFromTheStart(t *testing.T) {
	t.Parallel()
	skipShort(t)
	if os.Getenv(testkit.InterruptChild) == "" {
		out, status := testkit.InterruptedChild(t)
		ctx, log := interrupted(t, out, status)
		subjects(t, log)
		human := resume(t, ctx)
		if got, want := subjects(t, log), []string{"feat: after", "feat: own", "feat: c"}; !slices.Equal(got, want) {
			t.Errorf("checked %q, want %q\n%s\n%s", got, want, human, out)
		}
		wantAll(t, human, "⏭ 1 unchanged commit not checked\n")
		if got, want := testkit.GitOut(t, ctx.Repo.MainRoot, "log", "--format=%s", "main..tmp/low"), "feat: c\nfeat: after\nfeat: own\nfeat: a1"; got != want {
			t.Errorf("the line is\n%s\nwant\n%s\n%s", got, want, human)
		}
		return
	}
	flags := t.TempDir()
	fail, kill := filepath.Join(flags, "fail"), filepath.Join(flags, "kill")
	log := filepath.Join(flags, "checks.log")
	const step = "echo regenerated > gen.lock"
	script := "      s=$(git log -1 --format=%s)\n      echo \"$s\" >> '" + log + "'\n" +
		"      if [ \"$s\" = 'feat: after' ] && [ -f '" + fail + "' ]; then rm '" + fail + "'; exit 1; fi\n" +
		"      if [ \"$s\" = 'feat: own' ] && [ -f '" + kill + "' ]; then rm '" + kill + "'; kill -INT $PPID; sleep 30; fi\n"
	yaml := "conflicts: []\neach_commit:\n  - run: |\n" + script + "    paths: ['*.txt']\n" +
		"defer:\n  - run: " + step + "\n    each: layer\n    fold: owner\n    paths: [gen.lock]\n"
	ctx := builtLine(t, yaml, ownerLine, nil)
	oweAt(t, ctx, step, "low1")
	testkit.WriteFile(t, flags, "fail", "")
	testkit.WriteFile(t, flags, "kill", "")
	fmt.Printf("MAIN=%s\nLOG=%s\n", ctx.Repo.MainRoot, log)
	_, _, _ = synccmdtest.StackRun(t, ctx, "tmp/low", foldRun())
	t.Fatalf("the resume returned instead of being interrupted:\n%s", resume(t, ctx))
}

// ownerLine is the layer low1 (feat: a1, feat: own, which owns gen.lock, and
// feat: after) under a feat: c with its fixup.
func ownerLine(g gitLine) {
	g.commit("feat: a1", "a1.txt")
	g.commit("feat: own", "own.txt", "gen.lock")
	g.commit("feat: after", "after.txt")
	g.git("branch", "low1")
	g.commit("feat: c", "c.txt")
	g.commit("fixup! feat: c", "c.txt")
}

// A tip passed over under tips and rewritten by an owner fold after gets the
// checks the whole layer called for at it.
func TestAPassedTipAFoldRewritesKeepsItsLayersChecks(t *testing.T) {
	t.Parallel()
	skipShort(t)
	const bad, step = "false", "echo regenerated > gen.lock"
	yaml, log := loggedChecks(t, "defer:\n  - run: '"+bad+"'\n    each: layer\n    paths: [none]\n"+
		"  - run: "+step+"\n    each: layer\n    fold: owner\n    paths: [gen.lock]\n")
	ctx := builtLine(t, yaml, func(g gitLine) {
		g.commit("feat: a1", "a1.txt")
		g.git("branch", "low1")
		g.commit("feat: src", "src.txt")
		g.commit("feat: own", "gen.lock")
		g.commit("docs: tip", "notes.md")
		g.git("branch", "low2")
		g.commit("feat: c", "c.txt")
		g.commit("fixup! feat: c", "c.txt")
	}, nil)
	oweAt(t, ctx, bad, "low1")
	opts := foldRun()
	opts.EachCommit = "tips"
	_, human, _ := synccmdtest.StackRun(t, ctx, "tmp/low", opts)
	if got, want := subjects(t, log), []string{"feat: a1", "docs: tip", "feat: c"}; !slices.Equal(got, want) {
		t.Errorf("checked %q, want %q\n%s", got, want, human)
	}
}

// A check an owner fold calls for at a commit that predates its script is owed,
// as at any such commit, and the fold stands.
func TestAnOwnerFoldOwesACheckWhoseScriptACommitPredates(t *testing.T) {
	t.Parallel()
	skipShort(t)
	const step = "echo regenerated > gen.lock"
	yaml := "conflicts: []\neach_commit:\n  - run: bin/check.sh\n    paths: [own.txt]\n" +
		"defer:\n  - run: " + step + "\n    each: layer\n    fold: owner\n    paths: [gen.lock]\n"
	script := func(g gitLine) {
		gittest.WriteExecutable(g.t, filepath.Join(g.main, "bin", "check.sh"), "#!/bin/sh\n")
	}
	ctx := builtLine(t, yaml, func(g gitLine) {
		g.commit("feat: a1", "a1.txt")
		g.commit("feat: own", "own.txt", "gen.lock")
		script(g)
		g.commit("chore: the check")
		g.git("branch", "low1")
		g.commit("feat: c", "c.txt")
		g.commit("fixup! feat: c", "c.txt")
	}, func(g gitLine) {
		script(g)
		g.commit("chore: the check on trunk")
	})
	oweAt(t, ctx, step, "low1")
	res, human, _ := synccmdtest.StackRun(t, ctx, "tmp/low", foldRun())
	if p := synccmdtest.Participant(t, res, "tmp/low"); p.CheckFailed != nil {
		t.Errorf("%+v\n%s", p.CheckFailed, human)
	}
	wantAll(t, human, "✓ folded into ", "bin/check.sh not checked at ")
}

// A fixup that takes its target's change of a step's paths back leaves an
// earlier commit the owner, so the look promises nothing from the first commit
// that changes them.
func TestTheLookPromisesNothingAboveAPossibleOwner(t *testing.T) {
	t.Parallel()
	skipShort(t)
	yaml, log := loggedChecks(t, "defer:\n  - run: echo regenerated > gen.lock\n    each: layer\n    fold: owner\n    paths: [gen.lock]\n")
	ctx := builtLine(t, yaml, func(g gitLine) {
		g.commit("feat: own1", "own1.txt", "gen.lock")
		g.commit("feat: kept", "kept.txt")
		g.write("gen.lock", "second\n")
		g.write("own2.txt", "own2\n")
		g.commit("feat: own2")
		g.git("branch", "low1")
		g.write("gen.lock", "feat: own1\n")
		g.commit("fixup! feat: own2")
	}, nil)
	look := lookOf(t, ctx, synccmd.SyncOptions{})
	checked, not := listed(look)
	if len(not) != 0 || !slices.Equal(checked, []string{"feat: own1", "feat: kept", "feat: own2"}) {
		t.Errorf("the look checks %q and not %q\n%s", checked, not, look)
	}
	_, human := foldWith(t, ctx, "")
	if got := subjects(t, log); !slices.Contains(got, "feat: own1") {
		t.Errorf("checked %q, want feat: own1 among them\n%s", got, human)
	}
}

// An interrupt while a resume goes on from an unamended edit leaves the edited
// commit's check to the next one.
func TestAnInterruptAtAnUnamendedEditKeepsItsCheck(t *testing.T) {
	skipShort(t)
	if os.Getenv(testkit.InterruptChild) == "" {
		t.Parallel()
		out, status := testkit.InterruptedChild(t)
		ctx, log := interrupted(t, out, status)
		human := resume(t, ctx)
		if got, want := subjects(t, log), []string{"feat: b"}; !slices.Equal(got, want) {
			t.Errorf("checked %q, want %q\n%s\n%s", got, want, human, out)
		}
		return
	}
	ctx, log := editLine(t, "")
	fmt.Printf("MAIN=%s\nLOG=%s\n", ctx.Repo.MainRoot, log)
	// The first edit of the list is the resume putting its stops back.
	shimGit(t, "*' --edit-todo '*", "kill -INT $PPID; sleep 30")
	t.Fatalf("the resume returned instead of being interrupted:\n%s", resume(t, ctx))
}

// The count of a first run is kept with its handover: a rebase then finished
// by hand still has it said.
func TestTheUnchangedCountSurvivesAHandFinish(t *testing.T) {
	t.Parallel()
	skipShort(t)
	fail := filepath.Join(t.TempDir(), "fail")
	script := "      if [ \"$(git log -1 --format=%s)\" = 'feat: c' ] && [ -f '" + fail + "' ]; then rm '" + fail + "'; exit 1; fi\n"
	ctx, _ := partwayLine(t, script, "", fixupOfC)
	testkit.WriteFile(t, filepath.Dir(fail), "fail", "")
	_, human, _ := synccmdtest.StackRun(t, ctx, "tmp/low", foldRun())
	wantAll(t, human, "needs you")
	gittest.Git(t, worktreeOf(t, ctx, "tmp/low"), "-c", "core.editor=true", "rebase", "--continue")
	wantAll(t, resume(t, ctx), "⏭ 3 unchanged commits not checked\n")
}

func worktreeOf(t *testing.T, ctx *kit.Context, branch string) string {
	t.Helper()
	wt, err := kit.LocateBranch(ctx, branch)
	if err != nil {
		t.Fatal(err)
	}
	return wt.Path
}

// An unamended edit finishes on the tip it started from: a resume interrupted
// once git has finished is not taken for an abort.
func TestAnUnamendedEditFinishedUnderAnInterruptCompletes(t *testing.T) {
	t.Parallel()
	skipShort(t)
	if os.Getenv(testkit.InterruptChild) == "" {
		out, status := testkit.InterruptedChild(t)
		ctx, _ := interrupted(t, out, status)
		wantAll(t, resume(t, ctx), "⏭ 2 unchanged commits not checked\n")
		return
	}
	kill := filepath.Join(t.TempDir(), "kill")
	ctx, _ := editLine(t, "defer:\n  - run: |\n      if [ -f '"+kill+"' ]; then rm '"+kill+"'; kill -INT $PPID; sleep 30; fi\n")
	testkit.WriteFile(t, filepath.Dir(kill), "kill", "")
	fmt.Printf("MAIN=%s\n", ctx.Repo.MainRoot)
	t.Fatalf("the resume returned instead of being interrupted:\n%s", resume(t, ctx))
}

// The replay of a targets look knows the probes the printed plan made.
func TestTheTargetsLookReplaysWithTheProbesItMade(t *testing.T) {
	t.Parallel()
	skipShort(t)
	yaml := "conflicts: []\neach_commit:\n  - run: 'true'\n    needs: [docker]\n"
	ctx := builtLine(t, yaml, func(g gitLine) {
		g.commit("feat: low", "low.txt")
		g.git("branch", "low1")
		g.commit("feat: c", "c.txt")
		g.commit("fixup! feat: c", "c.txt")
	}, nil)
	opts := targetsLookOptions("tmp/low")
	opts.NoFetch = true
	var out, progress bytes.Buffer
	opts.Progress = &progress
	if err := synccmd.SyncWorktree(ctx, "tmp/low", opts, &out); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if said := out.String() + progress.String(); strings.Contains(said, "not probed") || !strings.Contains(progress.String(), "⏭ 1 unchanged commit not checked") {
		t.Errorf("the look:\n%s\nits progress:\n%s", out.String(), progress.String())
	}
}
