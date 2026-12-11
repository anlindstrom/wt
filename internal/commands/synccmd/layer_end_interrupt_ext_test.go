package synccmd_test

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/anlindstrom/wt/internal/commands/synccmd/synccmdtest"
	"github.com/anlindstrom/wt/internal/commands/testkit"
)

// stepLine is the layer low1 (feat: a1) under feat: c and its fixup.
func stepLine(g gitLine) {
	g.commit("feat: a1", "a1.txt")
	g.git("branch", "low1")
	g.commit("feat: c", "c.txt")
	g.commit("fixup! feat: c", "c.txt")
}

// stepYAML is a check of the .txt files that logs the subject it ran at, fails
// once at feat: a1 while fail is there and is interrupted once at killAt while
// kill is there, and a per-layer step that commits gen.txt as chore: gen.
func stepYAML(log, fail, kill, killAt, step string) string {
	script := "      s=$(git log -1 --format=%s)\n      echo \"$s\" >> '" + log + "'\n" +
		"      if [ \"$s\" = 'feat: a1' ] && [ -f '" + fail + "' ]; then rm '" + fail + "'; exit 1; fi\n" +
		"      if [ \"$s\" = '" + killAt + "' ] && [ -f '" + kill + "' ]; then rm '" + kill + "'; kill -INT $PPID; sleep 30; fi\n"
	return "conflicts: []\neach_commit:\n  - run: |\n" + script + "    paths: ['*.txt']\n" +
		"defer:\n  - run: " + step + "\n    each: layer\n    paths: [gen.txt]\n    commit: 'chore: gen'\n"
}

// An interrupt at the recheck of a step's commit leaves the next resume to run
// the layer's end again from where its steps started: the step commits again,
// once, the layer ends at its commit, and the check cut short runs there.
func TestAnInterruptedStepCommitIsMadeAgainFromTheStart(t *testing.T) {
	t.Parallel()
	skipShort(t)
	if os.Getenv(testkit.InterruptChild) == "" {
		out, status := testkit.InterruptedChild(t)
		ctx, log := interrupted(t, out, status)
		subjects(t, log)
		human := resume(t, ctx)
		wantAll(t, human, "committed")
		if got := subjects(t, log); !slices.Contains(got, "chore: gen") {
			t.Errorf("checked %q, not the step's commit\n%s\n%s", got, human, out)
		}
		if got, want := testkit.GitOut(t, ctx.Repo.MainRoot, "log", "--format=%s", "main..tmp/low"), "feat: c\nchore: gen\nfeat: a1"; got != want {
			t.Errorf("the line is\n%s\nwant\n%s\n%s\n%s", got, want, human, out)
		}
		if got := testkit.GitOut(t, ctx.Repo.MainRoot, "log", "-1", "--format=%s", "low1"); got != "chore: gen" {
			t.Errorf("low1 ends at %q, not the step's commit\n%s", got, human)
		}
		return
	}
	flags := t.TempDir()
	fail, kill := filepath.Join(flags, "fail"), filepath.Join(flags, "kill")
	log := filepath.Join(flags, "checks.log")
	const step = "echo regenerated > gen.txt"
	ctx := builtLine(t, stepYAML(log, fail, kill, "chore: gen", step), stepLine, nil)
	oweAt(t, ctx, step, "low1")
	testkit.WriteFile(t, flags, "fail", "")
	testkit.WriteFile(t, flags, "kill", "")
	fmt.Printf("MAIN=%s\nLOG=%s\n", ctx.Repo.MainRoot, log)
	_, _, _ = synccmdtest.StackRun(t, ctx, "tmp/low", foldRun())
	t.Fatalf("the resume returned instead of being interrupted:\n%s", resume(t, ctx))
}
