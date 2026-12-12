package wtsync

import (
	"path/filepath"
	"testing"
	"time"
)

func TestWriteSafetyPinsTheTipUnderTheBranchAndEpoch(t *testing.T) {
	t.Parallel()
	dir := linearRepo(t, nil, []map[string]string{{"a.txt": "a2\n"}})
	tip := gitIn(t, dir, "rev-parse", "feature")
	s, err := WriteSafety(dir, "feature", tip, 1700000000)
	if err != nil {
		t.Fatal(err)
	}
	if s.Ref != "refs/wt-sync/feature/1700000000" || s.Tip != tip || s.Branch != "feature" || s.Epoch != 1700000000 {
		t.Fatalf("got %+v", s)
	}
	if got := gitIn(t, dir, "rev-parse", s.Ref); got != tip {
		t.Fatalf("ref points at %s, want %s", got, tip)
	}
}

func TestWriteSafetyRefusesASecondWriteOfTheSameBranchAndEpoch(t *testing.T) {
	t.Parallel()
	dir := linearRepo(t, nil, []map[string]string{{"a.txt": "a2\n"}})
	first := gitIn(t, dir, "rev-parse", "feature")
	other := gitIn(t, dir, "rev-parse", "feature~1")
	if first == other {
		t.Fatal("fixture: the two tips must differ")
	}
	s, err := WriteSafety(dir, "feature", first, 1700000000)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := WriteSafety(dir, "feature", other, 1700000000); err == nil {
		t.Fatal("a second write with the same branch and epoch must be refused")
	}
	if got := gitIn(t, dir, "rev-parse", s.Ref); got != first {
		t.Fatalf("ref points at %s after the refused write, want the first tip %s", got, first)
	}
}

func TestListSafetyIsNewestFirstAndLatestPicksPerBranch(t *testing.T) {
	t.Parallel()
	dir := linearRepo(t, nil, []map[string]string{{"a.txt": "a2\n"}})
	tip := gitIn(t, dir, "rev-parse", "feature")
	for _, e := range []int64{100, 300, 200} {
		if _, err := WriteSafety(dir, "feature", tip, e); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := WriteSafety(dir, "team/other", tip, 250); err != nil {
		t.Fatal(err)
	}
	all, err := ListSafety(dir)
	if err != nil {
		t.Fatal(err)
	}
	var epochs []int64
	for _, s := range all {
		epochs = append(epochs, s.Epoch)
	}
	if len(epochs) != 4 || epochs[0] != 300 || epochs[1] != 250 || epochs[2] != 200 || epochs[3] != 100 {
		t.Fatalf("epochs %v", epochs)
	}
	latest, ok, err := LatestSafety(dir, "team/other")
	if err != nil || !ok || latest.Epoch != 250 || latest.Branch != "team/other" {
		t.Fatalf("latest %+v ok=%v err=%v", latest, ok, err)
	}
	if _, ok, _ := LatestSafety(dir, "nobody"); ok {
		t.Fatal("a branch with no safety ref reported one")
	}
}

func TestPrunableKeepsEveryNewestRunGroupAndAnythingYoung(t *testing.T) {
	t.Parallel()
	now := time.Unix(10_000_000, 0)
	ago := func(days int) int64 { return now.Add(-time.Duration(days) * 24 * time.Hour).UnixNano() }
	all := []Safety{
		{Branch: "a", Epoch: ago(1)},  // newest for a, young
		{Branch: "a", Epoch: ago(40)}, // old: prunable
		{Branch: "b", Epoch: ago(50)}, // old but newest for b: kept
		{Branch: "b", Epoch: ago(60)}, // prunable
		{Branch: "c", Epoch: ago(2)},  // young
		{Branch: "c", Epoch: ago(3)},  // young, not newest: kept because young
		{Branch: "p", Epoch: ago(45)}, // old, not p's newest ...
		{Branch: "p", Epoch: ago(10)}, // p's newest
		{Branch: "q", Epoch: ago(45)}, // ... but ago(45) is q's newest: the whole group is kept
	}
	got := Prunable(all, now, 30*24*time.Hour)
	if len(got) != 2 || got[0].Epoch != ago(40) || got[1].Epoch != ago(60) {
		t.Fatalf("prunable %+v", got)
	}
}

func TestResultTipReadsWhatARunLeftAndIsAbsentUntilWritten(t *testing.T) {
	t.Parallel()
	dir := linearRepo(t, nil, []map[string]string{{"a.txt": "a2\n"}})
	tip := gitIn(t, dir, "rev-parse", "feature")
	if _, ok, err := ResultTip(dir, "feature", 5); err != nil || ok {
		t.Fatalf("ok %v err %v", ok, err)
	}
	if err := WriteResult(dir, "feature", tip, 5); err != nil {
		t.Fatal(err)
	}
	got, ok, err := ResultTip(dir, "feature", 5)
	if err != nil || !ok || got != tip {
		t.Fatalf("got %q ok %v err %v", got, ok, err)
	}
}

func TestDeleteSafetyAlsoDropsTheRunsResultRef(t *testing.T) {
	t.Parallel()
	dir := linearRepo(t, nil, []map[string]string{{"a.txt": "a2\n"}})
	tip := gitIn(t, dir, "rev-parse", "feature")
	s, err := WriteSafety(dir, "feature", tip, 5)
	if err != nil {
		t.Fatal(err)
	}
	if err := WriteResult(dir, "feature", tip, 5); err != nil {
		t.Fatal(err)
	}
	if err := DeleteSafety(dir, s); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := ResultTip(dir, "feature", 5); err != nil || ok {
		t.Fatalf("result ref survived: ok %v err %v", ok, err)
	}
	if all, err := ListSafety(dir); err != nil || len(all) != 0 {
		t.Fatalf("the safety ref is still listed: %+v %v", all, err)
	}
}

// No git deletes a broken ref. It stays, and does not keep the run's other
// refs from going with the safety ref.
func TestDeleteSafetyLeavesOnlyABrokenRef(t *testing.T) {
	t.Parallel()
	dir := linearRepo(t, nil, []map[string]string{{"a.txt": "a2\n"}})
	tip := gitIn(t, dir, "rev-parse", "feature")
	if err := WriteRun(dir, 5, []Pin{{Branch: "feature", Safety: tip, Result: tip, Forward: tip}}); err != nil {
		t.Fatal(err)
	}
	gittestWrite(t, filepath.Join(dir, ".git", forwardRef("feature", 5)), "garbage\n")
	if err := DeleteSafety(dir, Safety{Branch: "feature", Epoch: 5, Ref: SafetyRef("feature", 5), Tip: tip}); err != nil {
		t.Fatal(err)
	}
	if left := gitIn(t, dir, "for-each-ref", "--format=%(refname)", SafetyPrefix, ResultPrefix); left != "" {
		t.Errorf("left: %s", left)
	}
}

// A branch with no reflog has nothing to remove: a deleted one, or one
// written with reflogs off.
func TestDropReflogOfABranchWithNoReflogIsNothingToDo(t *testing.T) {
	t.Parallel()
	dir := linearRepo(t, nil, []map[string]string{{"a.txt": "a2\n"}})
	tip := gitIn(t, dir, "rev-parse", "feature")
	gitIn(t, dir, "-c", "core.logAllRefUpdates=false", "branch", "nolog", tip)
	for _, branch := range []string{"nolog", "deleted"} {
		if err := dropReflog(dir, branch, tip, 0); err != nil {
			t.Errorf("%s: %v", branch, err)
		}
	}
}

// Any other failure to read the reflog is an error, never "no reflog".
func TestDropReflogSurfacesAGitThatFails(t *testing.T) {
	t.Parallel()
	if err := dropReflog(t.TempDir(), "feature", "0123456789abcdef0123456789abcdef01234567", 0); err == nil {
		t.Fatal("a reflog git could not read must be an error")
	}
}
