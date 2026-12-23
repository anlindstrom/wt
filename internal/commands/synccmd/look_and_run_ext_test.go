package synccmd_test

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/anlindstrom/wt/internal/commands/kit"
	"github.com/anlindstrom/wt/internal/commands/provision/provisiontest"
	"github.com/anlindstrom/wt/internal/commands/synccmd/synccmdtest"
	"github.com/anlindstrom/wt/internal/commands/testkit"
	"github.com/anlindstrom/wt/internal/gittest"
	"github.com/anlindstrom/wt/internal/wtsync"
)

// The look is taken in one repository and the run made in another built by the
// same script, so that nothing of the look can reach the run. The run then
// moves the branches the look says, and runs no check or step it does not
// list.
func TestARunDoesWhatItsLookSays(t *testing.T) {
	t.Parallel()
	skipShort(t)
	checked := "each_commit:\n  - run: " + synccmdtest.LoggedCheck + "\n"
	// The row of a line counts its checks from the nearest worktree below,
	// here s3's; a --stack run checks the whole line.
	belowS3 := []string{"feat(s1): a1.txt", "feat(s1): a2.txt", "feat(s2): b1.txt", "feat(s2): b2.txt",
		"feat(s3): c1.txt", "chore(s3): bump to 1.0.1"}
	layerStep := "defer:\n  - run: " + synccmdtest.LoggedStep("generate") + "\n    paths: [nothing/**]\n    each: layer\n"

	for name, c := range map[string]struct {
		build func(t *testing.T) *kit.Context
		work  string
		stack bool
		// moved, checked and steps hold the case to what its name says, so
		// that a look and a run that both do nothing do not pass for one.
		moved   []string
		checked int
		steps   []string
		// ends is what the run's error says, empty for a run that finishes.
		ends string
		// unlisted is the checks the run makes and the look leaves out.
		unlisted []string
	}{
		"one worktree, whose conflict is declared": {
			build: func(t *testing.T) *kit.Context { return declaredWorktree(t, checked) },
			work:  "bump", moved: []string{"feat_wt/bump"}, checked: 1, steps: []string{"lock at bump"},
		},
		"one worktree, whose conflict is a person's": {
			build: func(t *testing.T) *kit.Context {
				ctx, _ := provisiontest.ContestedFixture(t)
				return ctx
			},
			work: "bump", ends: "not completed: bump (needs you)",
		},
		"a stack of worktrees": {
			build: func(t *testing.T) *kit.Context {
				ctx := declaredWorktree(t, checked)
				provisiontest.StackFixture(t, ctx)
				return ctx
			},
			work: "child", moved: []string{"feat_wt/bump", "feat_wt/child"}, checked: 2, steps: []string{"lock at bump", "lock at child"},
		},
		"a stack of worktrees, one of them with changes": {
			build: func(t *testing.T) *kit.Context {
				ctx := declaredWorktree(t, checked)
				child := provisiontest.StackFixture(t, ctx)
				gittest.WriteFile(t, filepath.Join(child, "v.txt"), "edited\n")
				return ctx
			},
			work: "bump", ends: "not completed: bump, child",
		},
		"a line, two of its layers held": {
			build: func(t *testing.T) *kit.Context {
				ctx, _ := synccmdtest.StackLine(t, synccmdtest.StackYAML+checked)
				return ctx
			},
			work: gittest.StackTmp, stack: true, moved: []string{"s1", "s2", "s4", gittest.StackTmp}, ends: "(2 layers held)", checked: 9, unlisted: belowS3,
		},
		"a line, no layer held": {
			build: func(t *testing.T) *kit.Context {
				ctx, s := synccmdtest.StackLine(t, synccmdtest.StackYAML+checked)
				testkit.GitIn(t, s.Paths["s3"], "reset", "-q", "--hard")
				testkit.GitIn(t, s.Dir, "worktree", "remove", "--force", s.Paths["s5"])
				return ctx
			},
			work: gittest.StackTmp, stack: true, moved: []string{"s1", "s2", "s3", "s4", "s5", gittest.StackTmp}, checked: 9, unlisted: belowS3,
		},
		"a line with a step owed at a layer": {
			build: func(t *testing.T) *kit.Context {
				ctx, _ := synccmdtest.StackLine(t, synccmdtest.StackYAML+checked+layerStep)
				cfg, err := wtsync.LoadFromTrunk(ctx.Repo.MainRoot, "main")
				if err != nil {
					t.Fatal(err)
				}
				owed := &wtsync.Owed{Branch: gittest.StackTmp, Epoch: 1, Steps: []wtsync.OwedStep{
					{Step: cfg.Defer[0].Run, Layer: "s1", Why: "docker did not answer"}}}
				if err := wtsync.WriteOwed(ctx.Repo.MainRoot, owed); err != nil {
					t.Fatal(err)
				}
				return ctx
			},
			work: gittest.StackTmp, stack: true, moved: []string{"s1", "s2", "s4", gittest.StackTmp}, ends: "(2 layers held)", checked: 9, unlisted: belowS3, steps: []string{"generate at feat(s1): a2.txt"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			looked, run := c.build(t), c.build(t)
			if a, b := synccmdtest.Branches(t, looked), synccmdtest.Branches(t, run); !slices.Equal(a, b) {
				t.Fatalf("the script built two repositories: %q and %q", a, b)
			}
			promise := synccmdtest.LookOf(t, looked, c.work, c.stack)
			ran, human, err := synccmdtest.RunOf(t, run, c.work, c.stack)
			for _, broken := range promise.Broken(ran) {
				t.Error(broken)
			}
			if unlisted := promise.Unlisted(ran); !slices.Equal(unlisted, c.unlisted) {
				t.Errorf("the run checked %q beyond the look's %q; want %q", unlisted, promise.Checks, c.unlisted)
			}
			if !slices.Equal(ran.Moved, c.moved) || len(ran.Checked) != c.checked || !slices.Equal(ran.Steps, c.steps) {
				t.Errorf("the run moved %q, checked %q and ran %q; want %q, %d checks and %q",
					ran.Moved, ran.Checked, ran.Steps, c.moved, c.checked, c.steps)
			}
			if ended := fmt.Sprint(err); (err == nil) != (c.ends == "") || !strings.Contains(ended, c.ends) {
				t.Errorf("the run ended with %s, want %q", ended, c.ends)
			}
			if !strings.Contains(human, promise.Refusal) {
				t.Errorf("the look refuses for %q, the run does not say so", promise.Refusal)
			}
			if t.Failed() {
				t.Logf("the run said:\n%s", human)
			}
		})
	}
}

// declaredWorktree is RunFixture's bump, whose conflict trunk's declaration
// resolves, with checks and a step for v.txt, which bump changes.
func declaredWorktree(t *testing.T, checks string) *kit.Context {
	t.Helper()
	ctx, _ := provisiontest.RunFixture(t, false)
	synccmdtest.DeclareSteps(t, ctx, checks+"defer:\n  - run: "+synccmdtest.LoggedStep("lock")+"\n    paths: [v.txt]\n"+
		"  - run: "+synccmdtest.LoggedStep("never")+"\n    paths: [nothing/**]\n")
	return ctx
}

func TestAPromiseIsBrokenByWhatTheLookDidNotSay(t *testing.T) {
	t.Parallel()
	look := synccmdtest.Promise{Moves: []string{"a", "b"}, Checks: []string{"one", "two"}, Steps: []string{"make"}}
	for name, c := range map[string]struct {
		ran    synccmdtest.Ran
		broken bool
	}{
		"as it said":                     {synccmdtest.Ran{Moved: []string{"a", "b"}, Checked: []string{"one", "two"}, Steps: []string{"make at two"}}, false},
		"fewer checks and steps":         {synccmdtest.Ran{Moved: []string{"a", "b"}, Checked: []string{"two"}}, false},
		"a branch left":                  {synccmdtest.Ran{Moved: []string{"a"}}, true},
		"a branch the look does not say": {synccmdtest.Ran{Moved: []string{"a", "b", "c"}}, true},
		"a check it does not list":       {synccmdtest.Ran{Moved: []string{"a", "b"}, Checked: []string{"three"}}, true},
		"a commit checked twice":         {synccmdtest.Ran{Moved: []string{"a", "b"}, Checked: []string{"one", "one"}}, true},
		"a conflict it does not say":     {synccmdtest.Ran{Moved: []string{"a", "b"}, Conflicts: []string{"f"}}, true},
		"a step it does not list":        {synccmdtest.Ran{Moved: []string{"a", "b"}, Steps: []string{"make all at two"}}, true},
	} {
		if broken := append(look.Broken(c.ran), look.Unlisted(c.ran)...); (len(broken) > 0) != c.broken {
			t.Errorf("%s: %q", name, broken)
		}
	}
}
