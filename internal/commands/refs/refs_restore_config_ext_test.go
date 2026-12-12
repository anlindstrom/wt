package refs_test

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/anlindstrom/wt/internal/agents"
	"github.com/anlindstrom/wt/internal/commands/kit"
	"github.com/anlindstrom/wt/internal/commands/refs"
	"github.com/anlindstrom/wt/internal/commands/refs/refstest"
	"github.com/anlindstrom/wt/internal/commands/retire"
	"github.com/anlindstrom/wt/internal/commands/retire/retiretest"
	"github.com/anlindstrom/wt/internal/commands/testkit"
	"github.com/anlindstrom/wt/internal/git"
	"github.com/anlindstrom/wt/internal/github"
	"github.com/anlindstrom/wt/internal/jsonout"
	"github.com/anlindstrom/wt/internal/refpins"
)

// section is the config section of done-work in main, one "key value" a line.
func section(t *testing.T, main string) string {
	t.Helper()
	out, _ := git.Run(main, "config", "--local", "--get-regexp", `^branch\.done-work\.`)
	return out
}

// doneWorkSection is what configuredBranch gives done-work.
const doneWorkSection = "branch.done-work.remote origin\n" +
	"branch.done-work.merge refs/heads/done-work\n" +
	"branch.done-work.wtpushto origin refs/heads/team/done-work"

// sectionAroundMerge is doneWorkSection restored around a merge set since.
const sectionAroundMerge = "branch.done-work.merge refs/heads/elsewhere\n" +
	"branch.done-work.remote origin\n" +
	"branch.done-work.wtpushto origin refs/heads/team/done-work"

// configuredBranch is a repository whose merged branch done-work has an
// upstream and a recorded push destination.
func configuredBranch(t *testing.T) (ctx *kit.Context, main string) {
	t.Helper()
	ctx, main, _ = testkit.SweepRepo(t)
	testkit.BranchWithWork(t, main, "done-work", 1)
	testkit.LandOnMain(t, main, "done-work")
	for _, line := range strings.Split(doneWorkSection, "\n") {
		key, value, _ := strings.Cut(line, " ")
		testkit.GitIn(t, main, "config", key, value)
	}
	return ctx, main
}

// sweptRun sweeps ctx's merged branches and returns the run.
func sweptRun(t *testing.T, ctx *kit.Context, opts retire.SweepOptions) string {
	t.Helper()
	opts.NoFetch, opts.Agents, opts.PRs = true, []agents.Agent{}, map[string]github.PR{}
	r, human, _ := retiretest.SweepJSON(t, ctx, opts)
	if r.RunID == nil || ctx.Repo.BranchExists("done-work") {
		t.Fatalf("done-work must be swept: %+v\n%s", r, human)
	}
	return *r.RunID
}

// A restore that cannot write the config back keeps the pin and the config
// pinned beside it, and the restore after it finishes as the first would have:
// the branch is its own, so a setting made since the sweep does not cost the
// others. One killed between the branch and its config leaves the same state.
func TestRefsRestoreThatCannotWriteTheConfigIsFinishedByTheNext(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name, setSince, config, want string
	}{
		{"nothing set since", "", refs.ConfigRestored, doneWorkSection},
		{"one key set since", "refs/heads/elsewhere", refs.ConfigKept, sectionAroundMerge},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			ctx, main := configuredBranch(t)
			run := sweptRun(t, ctx, retire.SweepOptions{})
			if c.setSince != "" {
				testkit.GitIn(t, main, "config", "branch.done-work.merge", c.setSince)
			}
			unlock := testkit.LockConfig(t, main)
			res, err := refstest.RestoreJSON(t, ctx, run, refs.RestoreRefsOptions{})
			if err == nil || res.Outcome != jsonout.OutcomePartial || len(res.Items) != 1 {
				t.Fatalf("%v %+v", err, res)
			}
			if it := res.Items[0]; it.Result != refs.RefFailed || !it.Restored || it.PinDeleted || it.Config != nil {
				t.Fatalf("the branch is back, its config is not, so the pin stays: %+v", it)
			}
			unlock()
			plan, err := refstest.RestorePlanJSON(t, ctx, run, nil)
			if err != nil || jsonout.Deref(plan.Items[0].Config) != c.config {
				t.Fatalf("%v %+v", err, plan)
			}
			res, err = refstest.RestoreJSON(t, ctx, run, refs.RestoreRefsOptions{Expect: *plan.Token})
			if err != nil || res.Outcome != jsonout.OutcomeDone || jsonout.Deref(res.Items[0].Config) != c.config {
				t.Fatalf("%v %+v", err, res)
			}
			if got := section(t, main); got != c.want {
				t.Errorf("config:\n%s\nwant:\n%s", got, c.want)
			}
			if left := testkit.GitOut(t, main, "for-each-ref", refpins.SweptPrefix); left != "" {
				t.Errorf("a run restored whole leaves nothing: %s", left)
			}
		})
	}
}

// A sweep stopped between the branch and its config section leaves the
// section, and the restore does not double it.
func TestRefsRestoreDoesNotDoubleASectionTheSweepLeft(t *testing.T) {
	t.Parallel()
	ctx, main := configuredBranch(t)
	run := sweptRun(t, ctx, retire.SweepOptions{AfterRefDeleted: func(string) error { return testkit.ErrCrash }})
	if res, err := refstest.RestoreJSON(t, ctx, run, refs.RestoreRefsOptions{}); err != nil || res.Outcome != jsonout.OutcomeDone {
		t.Fatalf("%v %+v", err, res)
	}
	if got := section(t, main); got != doneWorkSection {
		t.Errorf("config:\n%s\nwant:\n%s", got, doneWorkSection)
	}
}

// A setting made since the sweep stays: in the section of a branch the
// restore makes, the other settings go back around it, and a branch that was
// there already keeps its section whole. The plan says so before the run does.
func TestRefsRestoreLeavesConfigSetSinceTheSweep(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name  string
		there bool
		want  string
	}{
		{"branch made again", false, sectionAroundMerge},
		{"branch already there", true, "branch.done-work.merge refs/heads/elsewhere"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			ctx, main := configuredBranch(t)
			run := sweptRun(t, ctx, retire.SweepOptions{})
			testkit.GitIn(t, main, "config", "branch.done-work.merge", "refs/heads/elsewhere")
			if c.there {
				testkit.GitIn(t, main, "branch", "done-work", refpins.PinOf(run, refpins.RefBranch, "done-work"))
			}
			planned, err := refstest.RestorePlanJSON(t, ctx, run, nil)
			if err != nil || jsonout.Deref(planned.Items[0].Config) != refs.ConfigKept {
				t.Fatalf("%v %+v", err, planned)
			}
			var object, out bytes.Buffer
			opts := refs.RestoreRefsOptions{Yes: true, Journal: refs.NewRefsRestoreJournal(&object, run)}
			if err := refs.RestoreRefs(ctx, run, opts, &out); err != nil {
				t.Fatalf("%v\n%s", err, out.String())
			}
			var res refs.RestoreRefsResult
			if err := json.Unmarshal(object.Bytes(), &res); err != nil || jsonout.Deref(res.Items[0].Config) != refs.ConfigKept {
				t.Errorf("%v %+v", err, res)
			}
			if got := section(t, main); got != c.want {
				t.Errorf("config:\n%s\nwant:\n%s", got, c.want)
			}
			plan, ran, _ := strings.Cut(out.String(), "✓ restored")
			const stays = "config set since the sweep stays"
			if !strings.Contains(plan, stays) || !strings.Contains(ran, stays) {
				t.Errorf("the plan and the run must both say %q:\n%s", stays, out.String())
			}
		})
	}
}
