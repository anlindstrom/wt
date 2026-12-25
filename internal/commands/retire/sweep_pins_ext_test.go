package retire_test

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/anlindstrom/wt/internal/agents"
	"github.com/anlindstrom/wt/internal/commands/provision/provisiontest"
	"github.com/anlindstrom/wt/internal/commands/retire"
	"github.com/anlindstrom/wt/internal/commands/retire/retiretest"
	"github.com/anlindstrom/wt/internal/commands/testkit"
	"github.com/anlindstrom/wt/internal/github"
	"github.com/anlindstrom/wt/internal/jsonout"
	"github.com/anlindstrom/wt/internal/quarantine"
	"github.com/anlindstrom/wt/internal/refpins"
)

// A sweep that deletes nothing mints no run: not one with nothing to do,
// and not one whose only branch moved after the plan was made.
func TestSweepThatDeletesNothingMintsNoRun(t *testing.T) {
	t.Parallel()
	ctx, main, _ := testkit.SweepRepo(t)
	r, human, err := retiretest.SweepJSON(t, ctx, retire.SweepOptions{NoFetch: true, Agents: []agents.Agent{}, PRs: map[string]github.PR{}})
	if err != nil || r.RunID != nil {
		t.Fatalf("%v %+v\n%s", err, r, human)
	}

	testkit.BranchWithWork(t, main, "done-work", 1)
	testkit.LandOnMain(t, main, "done-work")
	var out, buf bytes.Buffer
	opts := retire.SweepOptions{NoFetch: true, Agents: []agents.Agent{}, PRs: map[string]github.PR{},
		Journal: retire.NewSweepJournal(&out), Confirm: func(retire.SweepPlan) bool {
			testkit.AddWork(t, main, "done-work", 1)
			return true
		}}
	if err := retire.Sweep(ctx, opts, &buf); err == nil {
		t.Fatalf("a branch that moved is kept, which is an error:\n%s", buf.String())
	}
	testkit.ValidateJSON(t, "sweep", out.Bytes())
	var res retire.SweepResult
	_ = json.Unmarshal(out.Bytes(), &res)
	if res.RunID != nil || retiretest.ResultItem(t, res, "done-work").Result != retire.SweepKept || !ctx.Repo.BranchExists("done-work") {
		t.Errorf("%+v\n%s", res, buf.String())
	}
	if left := testkit.GitOut(t, main, "for-each-ref", refpins.SweptPrefix); left != "" {
		t.Errorf("nothing may be left under %s: %s", refpins.SweptPrefix, left)
	}
}

// With --move-to, a worktree's branch is pinned by its quarantine only,
// and put back by wt restore; a branch in no worktree is still pinned in the
// run.
func TestSweepQuarantineDoesNotPinABranchTwice(t *testing.T) {
	t.Parallel()
	ctx, main, _ := testkit.SweepRepo(t)
	testkit.BranchWithWork(t, main, "done-work", 1)
	testkit.LandOnMain(t, main, "done-work")
	provisiontest.MergedWorktree(t, ctx, "fix/login")
	dir := testkit.TrashFor(t, ctx)
	r, human, err := retiretest.SweepJSON(t, ctx, retire.SweepOptions{NoFetch: true, Agents: []agents.Agent{},
		PRs: map[string]github.PR{}, Quarantine: dir})
	if err != nil || r.Outcome != jsonout.OutcomeDone || r.RunID == nil {
		t.Fatalf("%v %+v\n%s", err, r, human)
	}
	it := retiretest.ResultItem(t, r, "fix_wt/login")
	if it.Pin != nil || it.Quarantine == nil || !slices.Equal(it.RestoreCommand, []string{"wt", "restore", it.Quarantine.Dir}) {
		t.Errorf("fix_wt/login = %+v", it)
	}
	if it := retiretest.ResultItem(t, r, "done-work"); jsonout.Deref(it.Pin) != refpins.PinOf(*r.RunID, refpins.RefBranch, "done-work") {
		t.Errorf("done-work = %+v", it)
	}
	if pins := testkit.GitOut(t, main, "for-each-ref", "--format=%(refname)", refpins.SweptPrefix); pins !=
		refpins.PinOf(*r.RunID, refpins.RefBranch, "done-work")+"\n"+refpins.MetaRef(*r.RunID) {
		t.Errorf("only done-work is pinned in the run: %q", pins)
	}
}

// A signal right after a branch is moved ends the sweep there, and still writes
// the one object, with the run and the pin read back.
func TestSweepInterruptedAfterAMoveNamesThePin(t *testing.T) {
	t.Parallel()
	if os.Getenv(testkit.InterruptChild) != "" {
		ctx, main, _ := testkit.SweepRepo(t)
		for _, b := range []string{"one", "two"} {
			testkit.BranchWithWork(t, main, b, 1)
			testkit.LandOnMain(t, main, b)
		}
		out := testkit.NewInterruptedObject()
		moved := func(string) error { out.Interrupt(); return nil }
		err := retire.Sweep(ctx, retire.SweepOptions{NoFetch: true, Yes: true, Agents: []agents.Agent{}, PRs: map[string]github.PR{},
			AfterRefDeleted: moved, Journal: retire.NewSweepJournal(out)}, io.Discard)
		t.Fatalf("the sweep returned (%v) instead of being interrupted", err)
	}
	var r retire.SweepResult
	testkit.InterruptedResult(t, "sweep", &r)
	if r.Outcome != jsonout.OutcomeInterrupted || r.RunID == nil || r.Recovery == nil {
		t.Fatalf("%+v", r)
	}
	it := retiretest.ResultItem(t, r, "one")
	pin := refpins.PinOf(*r.RunID, refpins.RefBranch, "one")
	if it.Result != retire.SweepInterrupted || !it.BranchDeleted || jsonout.Deref(it.Pin) != pin ||
		!slices.Equal(it.RestoreCommand, refpins.RestoreFromRun(*r.RunID, "one")) {
		t.Errorf("one = %+v", it)
	}
	if testkit.GitOut(t, *r.Repo, "rev-parse", pin) != jsonout.Deref(it.Tip) {
		t.Error("the pin must hold the branch's tip")
	}
	if it := retiretest.ResultItem(t, r, "two"); it.Result != retire.SweepNotRun {
		t.Errorf("two = %+v", it)
	}
	if left := testkit.GitOut(t, *r.Repo, "for-each-ref", "--format=%(refname:short)", "refs/heads/one", "refs/heads/two"); left != "two" {
		t.Errorf("branches left: %q, want two", left)
	}
}

// An unmerged branch is left as it is, and no run is made.
func TestRemoveLeavesAnUnmergedBranchWithoutAPin(t *testing.T) {
	t.Parallel()
	ctx, path := provisiontest.SafetyWorktree(t, "fix/unfinished")
	testkit.GitIn(t, path, "commit", "-q", "--allow-empty", "-m", "unfinished")
	r, err := retiretest.RemoveJSON(t, ctx, path, retire.RemoveOptions{})
	if err != nil || r.Outcome != retire.RemoveRemoved || r.RunID != nil || r.KeepAs != nil {
		t.Fatalf("%v %+v", err, r)
	}
	if s := retiretest.Step(t, r, jsonout.StepBranch); s.Result != quarantine.BranchUntouched || s.Pin != nil {
		t.Errorf("branch %+v", s)
	}
	if left := testkit.GitOut(t, ctx.Repo.MainRoot, "for-each-ref", refpins.SweptPrefix); left != "" {
		t.Errorf("a kept branch pins nothing: %s", left)
	}
}

// A plain removal stopped right after its branch moved into the pin still
// names the run, and the pin holds the branch's tip.
func TestRemoveStoppedAfterTheMoveNamesTheRunOfThePin(t *testing.T) {
	t.Parallel()
	ctx, path := provisiontest.SafetyWorktree(t, "fix/stopped")
	branch := "fix_wt/stopped"
	tip := testkit.GitOut(t, path, "rev-parse", "HEAD")
	var moved []string
	stop := func(name string) error {
		moved = append(moved, name)
		return testkit.ErrCrash
	}
	r, err := retiretest.RemoveJSON(t, ctx, path, retire.RemoveOptions{AfterRefDeleted: stop})
	if err == nil || !slices.Equal(moved, []string{branch}) {
		t.Fatalf("err %v, stopped after %v, want the removal stopped after %s moved: %+v", err, moved, branch, r)
	}
	if r.RunID == nil || ctx.Repo.BranchExists(branch) {
		t.Fatalf("the branch is moved and its run named: %+v", r)
	}
	if pin := refpins.PinOf(*r.RunID, refpins.RefBranch, branch); testkit.GitOut(t, ctx.Repo.MainRoot, "rev-parse", pin) != tip {
		t.Errorf("%s must hold the branch's tip %s", pin, tip)
	}
}

// configLocked is an AfterRefDeleted that locks the config of the repository
// at main before the branch's section is removed.
func configLocked(t *testing.T, main string) func(string) error {
	return func(string) error {
		testkit.LockConfig(t, main)
		return nil
	}
}

// A branch whose config section cannot be removed is deleted and pinned all
// the same, and the sweep says the section stayed and what clears it.
func TestSweepSaysWhenABranchsConfigStayed(t *testing.T) {
	t.Parallel()
	ctx, main, _ := testkit.SweepRepo(t)
	testkit.BranchWithWork(t, main, "done-work", 1)
	testkit.LandOnMain(t, main, "done-work")
	testkit.GitIn(t, main, "config", "branch.done-work.description", "left behind")
	r, human, err := retiretest.SweepJSON(t, ctx, retire.SweepOptions{NoFetch: true, Agents: []agents.Agent{},
		PRs: map[string]github.PR{}, AfterRefDeleted: configLocked(t, main)})
	if err == nil || r.Outcome != jsonout.OutcomePartial {
		t.Fatalf("%v %+v\n%s", err, r, human)
	}
	it := retiretest.ResultItem(t, r, "done-work")
	clears := "git config --remove-section branch.done-work"
	if it.Result != retire.SweepFailed || !it.BranchDeleted || it.Pin == nil || !strings.Contains(jsonout.Deref(it.Reason), clears) {
		t.Errorf("done-work = %+v, reason %q", it, jsonout.Deref(it.Reason))
	}
	if strings.Contains(human, "kept done-work") || !strings.Contains(human, clears) {
		t.Errorf("the branch is gone, its section is not:\n%s", human)
	}
}

// A removal says the same, that the branch itself is deleted, and how to
// restore it.
func TestRemoveSaysWhenABranchsConfigStayed(t *testing.T) {
	t.Parallel()
	ctx, path := provisiontest.SafetyWorktree(t, "fix/stayed")
	testkit.GitIn(t, path, "config", "branch.fix_wt/stayed.description", "left behind")
	var out, human bytes.Buffer
	err := retire.RemoveJSON(ctx, retire.RemoveTarget{Path: path},
		retire.RemoveOptions{AfterRefDeleted: configLocked(t, ctx.Repo.MainRoot)}, &out, &human)
	r := retiretest.DecodeRemoveOutput(t, out.Bytes())
	if err == nil || r.Outcome != retire.RemovePartial {
		t.Fatalf("%v %+v", err, r)
	}
	s := retiretest.Step(t, r, jsonout.StepBranch)
	if why := jsonout.Deref(s.Reason); s.Pin == nil || strings.Contains(why, "deleting it failed") ||
		!strings.Contains(why, "git config --remove-section branch.fix_wt/stayed") {
		t.Errorf("branch %+v, reason %q", s, why)
	}
	if restores := strings.Join(r.RestoreCommand, " ") + " puts the branch back"; !strings.Contains(human.String(), restores) {
		t.Errorf("the output must say %q:\n%s", restores, human.String())
	}
}
