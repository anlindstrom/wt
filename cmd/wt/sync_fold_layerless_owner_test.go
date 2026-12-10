package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/anlindstrom/wt/internal/commands/synccmd/synccmdtest"
	"github.com/anlindstrom/wt/internal/commands/testkit"
	"github.com/anlindstrom/wt/internal/gittest"
)

// ownerStep is a fold: owner step whose output, gen.txt, follows parse.txt.
func ownerStep(run, each string) string {
	return "defer:\n  - run: " + run + "\n    paths: [gen.txt, parse.txt]\n    fold: owner\n" + each
}

const regen = "cat parse.txt > gen.txt"

// holds fails unless gen.txt at every commit of the line from the owner,
// "feat: parse", is the folded parse.txt, and the line's tree is the one a
// hand fold of the same line makes plus that output.
func holds(t *testing.T, l *synccmdtest.Layerless, old string) {
	t.Helper()
	// 11 commits are left: the owner is the first, base..tip.
	if got := testkit.GitOut(t, l.Main, "rev-list", "--count", "main~1.."+work); got != "11" {
		t.Fatalf("%s commits on the line", got)
	}
	for i := 0; i < 11; i++ {
		rev := work + "~" + strconv.Itoa(i)
		if got := testkit.GitOut(t, l.Main, "show", rev+":gen.txt"); got != "p1\np2" {
			t.Errorf("gen.txt at %s: %q", rev, got)
		}
	}
	if got := testkit.GitOut(t, l.Main, "diff", "--name-only", old, work); got != "gen.txt" {
		t.Errorf("the fold changed more than the step's output: %q", got)
	}
	if got := testkit.GitOut(t, l.Main, "log", "--format=%s", "--grep=^fixup!", "main~1.."+work); got != "" {
		t.Errorf("fixups left: %s", got)
	}
}

// A line with no layer branch folds with a fold: owner step, with and without
// each: layer: the step's output goes into the last commit that changed one of
// its paths.
func TestLayerlessFoldRunsAFoldOwnerStep(t *testing.T) {
	// In its own process: runs wt in this process, from a directory it changes to.
	if gittest.OwnProcess(t) {
		return
	}
	for name, each := range map[string]string{"whole rebase": "", "each layer": "    each: layer\n"} {
		t.Run(name, func(t *testing.T) {
			l := layerless(t, ownerStep(regen, each), true)
			old := tip(t, l, work)
			run, err := wtRun("sync", "rebase", work, "--stack", "--autosquash", "--no-push", "--yes")
			if err != nil || strings.Contains(run, "owed steps:") {
				t.Fatalf("%v\n%s", err, run)
			}
			holds(t, l, old)
		})
	}
}

// A step that fails is owed, and the run names the command that runs it.
func TestLayerlessFoldOwedFoldOwnerStep(t *testing.T) {
	// In its own process: runs wt in this process, from a directory it changes to.
	if gittest.OwnProcess(t) {
		return
	}
	down := filepath.Join(t.TempDir(), "down")
	testkit.WriteFile(t, filepath.Dir(down), "down", "")
	l := layerless(t, ownerStep("test ! -e "+down+" && "+regen, ""), true)
	old := tip(t, l, work)
	run, err := runStreams("sync", "rebase", work, "--stack", "--autosquash", "--no-push", "--yes", "--json")
	var ran struct {
		Worktrees []struct {
			OwedStepsCommand []string `json:"owedStepsCommand"`
			LayerSteps       []struct {
				Result string `json:"result"`
			} `json:"layerSteps"`
		} `json:"worktrees"`
	}
	if uerr := json.Unmarshal([]byte(run), &ran); err == nil || uerr != nil || len(ran.Worktrees) != 1 {
		t.Fatalf("%v %v\n%s", err, uerr, run)
	}
	testkit.ValidateJSON(t, "sync-run", []byte(run))
	if got := ran.Worktrees[0]; strings.Join(got.OwedStepsCommand, " ") != "wt sync steps "+work || len(got.LayerSteps) != 1 || got.LayerSteps[0].Result != "failed" {
		t.Fatalf("%+v\n%s", got, run)
	}
	if err := os.Remove(down); err != nil {
		t.Fatal(err)
	}
	if steps, err := wtRun("sync", "steps", work, "--no-push", "--yes"); err != nil {
		t.Fatalf("%v\n%s", err, steps)
	}
	holds(t, l, old)
}

// The look that replays the fold visits the commits the step's fold rewrote
// as the run does, holding the same patches.
func TestLayerlessFoldOwnerLookAndRunFoldTheSameCommits(t *testing.T) {
	// In its own process: runs wt in this process, from a directory it changes to.
	if gittest.OwnProcess(t) {
		return
	}
	log := filepath.Join(t.TempDir(), "visits")
	l := layerless(t, ownerStep(regen, "")+"each_commit:\n  - run: |\n      { git log -1 --format='== %s'; git diff HEAD~1 HEAD; } >> "+log+"\n", true)
	visits := func() string {
		data, err := os.ReadFile(log)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(log); err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	flags := []string{"--stack", "--autosquash", "--each-commit=targets"}
	human, err := wtRun(append([]string{"sync", work}, flags...)...)
	if err != nil {
		t.Fatal(human)
	}
	looked := visits()
	if !strings.Contains(looked, "+++ b/gen.txt") {
		t.Errorf("the look visited no commit holding the step's output:\n%s", looked)
	}
	if run, code := runPrinted(t, l.Main, human, "--no-push --yes"); code != 0 {
		t.Fatal(run)
	}
	if got := visits(); got != looked {
		t.Errorf("the run visited\n%s\nthe look\n%s", got, looked)
	}
}

// A conflict hands the fold over; the resume owes the failed step and names
// the command, and undo puts the line back.
func TestLayerlessFoldOwnerResumeAndUndo(t *testing.T) {
	// In its own process: runs wt in this process, from a directory it changes to.
	if gittest.OwnProcess(t) {
		return
	}
	l := layerless(t, ownerStep("false", ""), false)
	// Outside the step's paths, so the fold's conflict is handed over.
	l.Commit(t, "feat: one", "other.txt", "one\n")
	l.Commit(t, "feat: two", "other.txt", "two\n")
	l.Commit(t, "fixup! feat: one", "other.txt", "fixed\n")
	old := tip(t, l, work)
	run, err := wtRun("sync", "rebase", work, "--stack", "--autosquash", "--no-push", "--yes")
	if err == nil || !strings.Contains(run, "needs you") {
		t.Fatalf("no handover: %v\n%s", err, run)
	}
	for i := 0; i < 3 && strings.Contains(run, "needs you"); i++ {
		testkit.WriteFile(t, l.Path, "other.txt", "fixed\n")
		testkit.GitIn(t, l.Path, "add", "other.txt")
		run, err = wtRun("sync", "resume", work, "--yes")
	}
	if err == nil || !strings.Contains(run, "owed steps: wt sync steps "+work+" runs them") {
		t.Fatalf("%v\n%s", err, run)
	}
	if out, err := wtRun("sync", "undo", work, "--yes"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if got := tip(t, l, work); got != old {
		t.Errorf("undo left %s, was %s", got, old)
	}
}

// A reorder of a line with no layer runs the step too.
func TestLayerlessReorderRunsAFoldOwnerStep(t *testing.T) {
	// In its own process: runs wt in this process, from a directory it changes to.
	if gittest.OwnProcess(t) {
		return
	}
	l := layerless(t, ownerStep(regen, ""), false)
	if out, err := wtRun("sync", "order", work, "feat: filler 9", "--before", "feat: parse"); err != nil {
		t.Fatal(out)
	}
	if out, err := wtRun("sync", "rebase", work, "--stack", "--autosquash", "--no-push", "--yes"); err != nil {
		t.Fatal(out)
	}
	owner := testkit.GitOut(t, l.Main, "log", "--format=%s", "--diff-filter=A", "main~1.."+work, "--", "gen.txt")
	if owner != "feat: parse" {
		t.Errorf("gen.txt was added by %q", owner)
	}
}

// A layer added between the look and the run makes it a stack's run, which
// takes no fold: owner without each: layer: nothing moves.
func TestLayerlessFoldOwnerLayerAddedAfterTheLook(t *testing.T) {
	// In its own process: runs wt in this process, from a directory it changes to.
	if gittest.OwnProcess(t) {
		return
	}
	l := layerless(t, ownerStep(regen, ""), true)
	look, err := wtRun("sync", work, "--stack", "--autosquash")
	if err != nil || strings.Contains(look, "refused") {
		t.Fatalf("%v\n%s", err, look)
	}
	testkit.GitIn(t, l.Main, "branch", "layer-a", work+"~8")
	old := tip(t, l, work)
	run, code := runPrinted(t, l.Main, look, "--no-push --yes")
	if code == 0 || !strings.Contains(run, "fold: owner without each: layer") {
		t.Fatalf("%d\n%s", code, run)
	}
	if tip(t, l, work) != old || testkit.GitOut(t, l.Main, "for-each-ref", "refs/wt-sync/") != "" {
		t.Errorf("a refused run moved or kept something:\n%s", run)
	}
}
