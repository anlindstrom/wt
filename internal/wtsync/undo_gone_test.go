package wtsync

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/anlindstrom/wt/internal/gittest"
	"github.com/anlindstrom/wt/internal/repo"
)

// abortedByHand is handedOverRepo with its rebase aborted by hand, so that only the
// plan is left, and a second branch of the run, gone, that the run had moved.
func abortedByHand(t *testing.T) (dir, wt, gitDir, old, goneOld string) {
	t.Helper()
	dir, wt, gitDir, old = handedOverRepo(t, 5, false)
	gitIn(t, wt, "rebase", "--abort")
	goneOld = goneFromRun(t, dir, "gone", 5)
	return dir, wt, gitDir, old, goneOld
}

// goneFromRun gives the run of epoch a branch it moved, which was deleted since.
func goneFromRun(t *testing.T, dir, branch string, epoch int64) (old string) {
	t.Helper()
	old = gitIn(t, dir, "rev-parse", "main")
	if _, err := WriteSafety(dir, branch, old, epoch); err != nil {
		t.Fatal(err)
	}
	if err := WriteResult(dir, branch, gitIn(t, dir, "rev-parse", "origin/main"), epoch); err != nil {
		t.Fatal(err)
	}
	return old
}

func branchThere(t *testing.T, dir, branch string) bool {
	t.Helper()
	return gitIn(t, dir, "for-each-ref", "refs/heads/"+branch) != ""
}

func TestUndoClearsAPlanWhenABranchOfTheRunIsGone(t *testing.T) {
	t.Parallel()
	for _, force := range []bool{false, true} {
		dir, wt, gitDir, old, goneOld := abortedByHand(t)
		got, err := Undo(dir, listing([]repo.Worktree{{Path: wt, Branch: "feature"}}), nil, "feature", time.Now(), force)
		if err != nil {
			t.Fatalf("force %v: %v", force, err)
		}
		if has, err := HasPlan(gitDir); err != nil || has {
			t.Errorf("force %v: HasPlan = %v, %v; want the plan cleared", force, has, err)
		}
		if head := gitIn(t, wt, "rev-parse", "HEAD"); head != old {
			t.Errorf("force %v: feature is at %s, want %s", force, head, old)
		}
		if branchThere(t, dir, "gone") {
			t.Errorf("force %v: undo made the gone branch again", force)
		}
		var gone *Restored
		for i := range got {
			if got[i].Branch == "gone" {
				gone = &got[i]
			}
		}
		if len(got) != 2 || gone == nil || !gone.Gone || gone.To != goneOld || gone.Ref != SafetyRef("gone", 5) {
			t.Fatalf("force %v: restored %+v; want feature, and gone named with its safety ref", force, got)
		}
		// The command undo names has to work.
		gitIn(t, dir, strings.Fields(strings.TrimPrefix(gone.BringBack(), "git "))...)
		if at := gitIn(t, dir, "rev-parse", "gone"); at != goneOld {
			t.Errorf("force %v: the named command left gone at %s, want %s", force, at, goneOld)
		}
	}
}

func TestUndoPutsBackWhatItCanWhenABranchOfTheRunIsGone(t *testing.T) {
	t.Parallel()
	dir, wt, cfg := runRepo(t, []map[string]string{{"a.txt": "a2\n"}}, []map[string]string{{"b.txt": "b2\n"}})
	old := gitIn(t, wt, "rev-parse", "HEAD")
	if _, err := Rebase(dir, cfg, trunkReq(wt, 5), nil); err != nil {
		t.Fatal(err)
	}
	completed(t, dir, wt, "feature", 5)
	goneFromRun(t, dir, "gone", 5)
	// A later run of the gone branch cannot be undone first: nothing has it.
	if _, err := WriteSafety(dir, "gone", gitIn(t, dir, "rev-parse", "origin/main"), 6); err != nil {
		t.Fatal(err)
	}
	if err := WriteRun(dir, 5, []Pin{{Branch: "unfinished", Safety: old}, {Branch: "forwarded", Safety: old, Forward: gitIn(t, dir, "rev-parse", "origin/main")}}); err != nil {
		t.Fatal(err)
	}
	got, err := Undo(dir, listing([]repo.Worktree{{Path: wt, Branch: "feature"}}), nil, "feature", time.Now(), false)
	if err != nil {
		t.Fatal(err)
	}
	if res, ok, err := ResultTip(dir, "forwarded", 5); err != nil || ok {
		t.Errorf("ResultTip(forwarded) = %s, %v, %v", res, ok, err)
	}
	if res, ok, err := ResultTip(dir, "unfinished", 5); err != nil || !ok || res != old {
		t.Errorf("ResultTip(unfinished) = %s, %v, %v; want the tip it had, as for a branch put back", res, ok, err)
	}
	if at, ok, err := ForwardTip(dir, "forwarded", 5); err != nil || ok {
		t.Errorf("ForwardTip(forwarded) = %s, %v, %v; want it disowned", at, ok, err)
	}
	if head := gitIn(t, wt, "rev-parse", "HEAD"); head != old || len(got) != 4 {
		t.Errorf("feature at %s, want %s; restored %+v", head, old, got)
	}
	if branchThere(t, dir, "gone") {
		t.Error("undo made the gone branch again")
	}
}

func TestUndoNamesNoCommandForAGoneBranchWithoutASafetyRef(t *testing.T) {
	t.Parallel()
	dir, wt, gitDir, _, _ := abortedByHand(t)
	gitIn(t, dir, "update-ref", "-d", SafetyRef("gone", 5))
	got, err := Undo(dir, listing([]repo.Worktree{{Path: wt, Branch: "feature"}}), nil, "feature", time.Now(), false)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Branch != "feature" {
		t.Errorf("restored %+v; want feature alone", got)
	}
	if has, err := HasPlan(gitDir); err != nil || has {
		t.Errorf("HasPlan = %v, %v; want the plan cleared", has, err)
	}
}

func TestUndoThatStopsPartwayKeepsThePlanForASecondOne(t *testing.T) {
	t.Parallel()
	// The handed-over feature is aborted, and then the reset of second fails.
	dir, wt, gitDir, old := handedOverRepo(t, 5, false)
	goneFromRun(t, dir, "gone", 5)
	second := dir + "-second"
	gitIn(t, dir, "worktree", "add", "-q", "-b", "second", second, "main")
	oldS := gitIn(t, second, "rev-parse", "HEAD")
	if _, err := WriteSafety(dir, "second", oldS, 5); err != nil {
		t.Fatal(err)
	}
	gitIn(t, second, "commit", "-q", "--allow-empty", "-m", "the run's")
	completed(t, dir, second, "second", 5)
	secondGitDir, err := GitDir(second)
	if err != nil {
		t.Fatal(err)
	}
	lock := filepath.Join(secondGitDir, "index.lock")
	if err := os.WriteFile(lock, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	undo := func(rebasing bool) ([]Restored, error) {
		return Undo(dir, listing([]repo.Worktree{{Path: wt, Branch: "feature", Rebasing: rebasing}, {Path: second, Branch: "second"}}), nil, "feature", time.Now(), false)
	}
	if _, err := undo(true); err == nil || !strings.Contains(err.Error(), "index.lock") {
		t.Fatalf("err %v; want second's reset to fail", err)
	}
	if has, err := HasPlan(gitDir); err != nil || !has {
		t.Fatalf("HasPlan = %v, %v; want the plan kept while second is not back", has, err)
	}
	if err := os.Remove(lock); err != nil {
		t.Fatal(err)
	}
	if _, err := undo(false); err != nil {
		t.Fatalf("the second undo: %v", err)
	}
	if has, err := HasPlan(gitDir); err != nil || has {
		t.Errorf("HasPlan = %v, %v after the second undo; want it cleared", has, err)
	}
	if f, s := gitIn(t, wt, "rev-parse", "HEAD"), gitIn(t, second, "rev-parse", "HEAD"); f != old || s != oldS {
		t.Errorf("feature at %s, second at %s; want %s and %s", f, s, old, oldS)
	}
}

// threeOfARun is one run that handed over feature and moved the branches moved and
// second, where a person committed on moved since. Its undo stops at second until
// unlock.
type threeOfARun struct {
	dir, gitDir, old, base string
	paths                  map[string]string
}

func newThreeOfARun(t *testing.T) *threeOfARun {
	t.Helper()
	dir, wt, gitDir, old := handedOverRepo(t, 5, false)
	r := &threeOfARun{dir: dir, gitDir: gitDir, old: old, base: gitIn(t, dir, "rev-parse", "main"),
		paths: map[string]string{"feature": wt, "moved": dir + "-moved", "second": dir + "-second"}}
	for _, branch := range []string{"moved", "second"} {
		gitIn(t, dir, "worktree", "add", "-q", "-b", branch, r.paths[branch], "main")
		if _, err := WriteSafety(dir, branch, r.base, 5); err != nil {
			t.Fatal(err)
		}
		gitIn(t, r.paths[branch], "commit", "-q", "--allow-empty", "-m", "the run's")
		completed(t, dir, r.paths[branch], branch, 5)
	}
	r.commit(t, "a person's")
	gittestWrite(t, r.lock(t), "")
	return r
}

func (r *threeOfARun) commit(t *testing.T, subject string) {
	t.Helper()
	gitIn(t, r.paths["moved"], "commit", "-q", "--allow-empty", "-m", subject)
}

func (r *threeOfARun) lock(t *testing.T) string {
	t.Helper()
	gitDir, err := GitDir(r.paths["second"])
	if err != nil {
		t.Fatal(err)
	}
	return filepath.Join(gitDir, "index.lock")
}

func (r *threeOfARun) unlock(t *testing.T) {
	t.Helper()
	if err := os.Remove(r.lock(t)); err != nil {
		t.Fatal(err)
	}
}

// undo is wt sync undo [--force] branch; want is in its error, "" for none.
func (r *threeOfARun) undo(t *testing.T, branch string, force bool, want string) {
	t.Helper()
	_ = r.said(t, branch, force, want)
}

// said is undo with the error it gave.
func (r *threeOfARun) said(t *testing.T, branch string, force bool, want string) error {
	t.Helper()
	var wts []repo.Worktree
	for _, b := range []string{"feature", "moved", "second"} {
		busy, err := RebaseInProgress(r.paths[b])
		if err != nil {
			t.Fatal(err)
		}
		wts = append(wts, repo.Worktree{Path: r.paths[b], Branch: b, Rebasing: busy})
	}
	_, err := Undo(r.dir, listing(wts), nil, branch, time.Now(), force)
	if want == "" && err != nil || want != "" && (err == nil || !strings.Contains(err.Error(), want)) {
		t.Fatalf("undo %s, force %v: %v, want %q", branch, force, err, want)
	}
	return err
}

// undone checks that every branch is back and the plan is cleared.
func (r *threeOfARun) undone(t *testing.T) {
	t.Helper()
	for branch, want := range map[string]string{"feature": r.old, "moved": r.base, "second": r.base} {
		if at := gitIn(t, r.dir, "rev-parse", "refs/heads/"+branch); at != want {
			t.Errorf("%s is at %s, want %s", branch, at, want)
		}
	}
	if has, err := HasPlan(r.gitDir); err != nil || has {
		t.Errorf("HasPlan = %v, %v; want it cleared", has, err)
	}
}

// A forced undo pins what it discards as a run of its own. One that stops part way
// leaves those pins, which must not stand in the way of the undo that finishes it.
func TestAForcedUndoThatStopsPartwayIsFinishedByTheNext(t *testing.T) {
	t.Parallel()
	const goesOn = "with that solved, wt sync undo --force feature goes on"
	for name, then := range map[string]func(t *testing.T, r *threeOfARun){
		"by the command it names": func(t *testing.T, r *threeOfARun) {
			t.Helper()
			r.undo(t, "feature", true, "")
		},
		"by the branch that failed": func(t *testing.T, r *threeOfARun) {
			t.Helper()
			r.undo(t, "second", false, "")
		},
		"after its half was undone": func(t *testing.T, r *threeOfARun) {
			t.Helper()
			r.undo(t, "moved", false, "")
			r.undo(t, "feature", false, "moved has moved since that run (1 commits ahead of it); undo would discard them: the rebase stands; wt sync undo --force feature puts it back")
			r.undo(t, "feature", true, "")
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newThreeOfARun(t)
			r.undo(t, "feature", true, goesOn)
			if at := gitIn(t, r.dir, "rev-parse", "moved"); at != r.base {
				t.Fatalf("moved is at %s; the test wants it reset, with its pin", at)
			}
			r.unlock(t)
			then(t, r)
			r.undone(t)
		})
	}
}

// Without a plan the branch undo was asked for says nothing of the run, and it is
// the branch that failed that goes on.
func TestAForcedUndoWithoutAPlanNamesTheBranchThatFailed(t *testing.T) {
	t.Parallel()
	r := newThreeOfARun(t)
	gitIn(t, r.paths["feature"], "rebase", "--abort")
	if err := RemovePlan(r.gitDir); err != nil {
		t.Fatal(err)
	}
	r.undo(t, "moved", true, "with that solved, wt sync undo --force second goes on")
	r.unlock(t)
	r.undo(t, "second", true, "")
	r.undone(t)
}

// command is what err prints between after and before, run by a shell as it stands.
func command(t *testing.T, dir string, err error, after, before string) string {
	t.Helper()
	_, rest, ok := strings.Cut(err.Error(), after)
	cmd, _, ends := strings.Cut(rest, before)
	if !ok || !ends {
		t.Fatalf("err %v; want a command between %q and %q", err, after, before)
	}
	sh := exec.Command("sh", "-c", cmd)
	sh.Dir = dir
	out, rerr := sh.CombinedOutput()
	if rerr != nil {
		t.Fatalf("%s: %v\n%s", cmd, rerr, out)
	}
	return string(out)
}

// A later run stays in the way, finished, undone or a forced undo of another run, and
// each command the refusal names works as it is printed.
func TestUndoBesideALaterRunNamesAWayOutThatWorks(t *testing.T) {
	t.Parallel()
	const giveUp = "which throws away what you changed or committed there since it stopped, and ignored files in the way: "
	for name, c := range map[string]struct {
		before func(t *testing.T, r *threeOfARun)
		plan   string // what stands before the command that drops the plan
	}{
		"while the run waits at its stop": {func(t *testing.T, r *threeOfARun) {
			t.Helper()
			laterRunOfMoved(t, r)
			resolved(t, r)
		}, giveUp},
		"with the later run undone": {func(t *testing.T, r *threeOfARun) {
			t.Helper()
			laterRunOfMoved(t, r)
			r.undo(t, "moved", false, "")
		}, giveUp},
		"with the rebase aborted by hand": {func(t *testing.T, r *threeOfARun) {
			t.Helper()
			laterRunOfMoved(t, r)
			gitIn(t, r.paths["feature"], "rebase", "--abort")
		}, "to drop the plan left in feature: "},
		"after half an undo and another of the other branch": {func(t *testing.T, r *threeOfARun) {
			t.Helper()
			gittestWrite(t, r.lock(t), "")
			r.undo(t, "feature", true, "with that solved, wt sync undo --force feature goes on")
			r.unlock(t)
			r.commit(t, "more")
			r.undo(t, "moved", true, "")
		}, "to drop the plan left in feature: "},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newThreeOfARun(t)
			r.unlock(t)
			c.before(t, r)
			was := gitIn(t, r.dir, "for-each-ref")
			err := r.said(t, "feature", true, "moved has a later run (")
			if now := gitIn(t, r.dir, "for-each-ref"); now != was {
				t.Fatalf("the refused undo changed refs:\n%s\nwant\n%s", now, was)
			}
			command(t, r.dir, err, c.plan, "; the old tips of this run stay: ")
			if has, err := HasPlan(r.gitDir); err != nil || has {
				t.Errorf("HasPlan = %v, %v; want it dropped", has, err)
			}
			if busy, err := RebaseInProgress(r.paths["feature"]); err != nil || busy {
				t.Errorf("RebaseInProgress = %v, %v; want the rebase ended", busy, err)
			}
			refs := command(t, r.dir, err, "the old tips of this run stay: ", " lists them")
			for _, b := range []string{"feature", "moved", "second"} {
				if !strings.Contains(refs, SafetyRef(b, 5)) {
					t.Errorf("%s is not among the refs listed:\n%s", SafetyRef(b, 5), refs)
				}
			}
			for _, b := range []string{"moved", "second"} {
				gitIn(t, r.paths[b], "reset", "--keep", SafetyRef(b, 5))
			}
			r.undone(t)
		})
	}
}

// The way out goes by what is in the worktree now: a rebase of a person's own is not
// the run's to finish or abort, and one finished by hand is resume's to complete.
func TestUndoBesideALaterRunKnowsTheRebaseThere(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		do         func(t *testing.T, r *threeOfARun)
		want, last string
	}{
		"a person's own": {func(t *testing.T, r *threeOfARun) {
			t.Helper()
			wt := r.paths["feature"]
			gitIn(t, wt, "rebase", "--abort")
			gitIn(t, wt, "commit", "-q", "--allow-empty", "-m", "mine")
			rebase := exec.Command("git", "-C", wt, "rebase", "origin/main")
			if out, err := rebase.CombinedOutput(); err == nil {
				t.Fatalf("the rebase did not stop:\n%s", out)
			}
		}, "the rebase in feature is not the one the run stopped in: finish or abort it yourself, then drop the plan left there: rm ", "rebase --abort"},
		"finished by hand": {func(t *testing.T, r *threeOfARun) {
			t.Helper()
			resolved(t, r)
			gitIn(t, r.paths["feature"], "-c", "core.editor=true", "rebase", "--continue")
		}, "nothing undone: wt sync resume feature finishes the run stopped in feature; the old tips", "rm "},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newThreeOfARun(t)
			r.unlock(t)
			laterRunOfMoved(t, r)
			c.do(t, r)
			if err := r.said(t, "feature", true, c.want); strings.Contains(err.Error(), c.last) {
				t.Errorf("err %v; it must not name %q", err, c.last)
			}
		})
	}
}

// Resume finishes a stack stopped after its line was rebased, but not inside the move of
// a layer: the way out for where it refuses has to be there too.
func TestUndoBesideALaterRunOfAStackStoppedInItsMoves(t *testing.T) {
	t.Parallel()
	r := newThreeOfARun(t)
	r.unlock(t)
	laterRunOfMoved(t, r)
	resolved(t, r)
	gitIn(t, r.paths["feature"], "-c", "core.editor=true", "rebase", "--continue")
	st, ok, err := ReadState(r.gitDir)
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	head := gitIn(t, r.dir, "rev-parse", "feature")
	st.Settle = &Settling{NewTip: head, Head: head}
	if err := WriteState(r.gitDir, st); err != nil {
		t.Fatal(err)
	}
	err = r.said(t, "feature", true, "wt sync resume feature finishes the run stopped in feature; where that refuses, ")
	command(t, r.dir, err, "which moves no branch: ", "; the old tips")
	if has, err := HasPlan(r.gitDir); err != nil || has {
		t.Errorf("HasPlan = %v, %v; want it dropped", has, err)
	}
	if now := gitIn(t, r.dir, "rev-parse", "feature"); now != head {
		t.Errorf("feature is at %s, want %s", now, head)
	}
}

// The record of a stack's run holds up the next one, so it goes with the plan, or by
// itself where the plan is gone.
func TestUndoBesideALaterRunDropsTheRecordOfAStack(t *testing.T) {
	t.Parallel()
	for _, planned := range []bool{true, false} {
		t.Run(fmt.Sprintf("planned %v", planned), func(t *testing.T) {
			t.Parallel()
			r := newThreeOfARun(t)
			r.unlock(t)
			laterRunOfMoved(t, r)
			gitIn(t, r.paths["feature"], "rebase", "--abort")
			if err := WriteStackRecord(r.dir, &StackRecord{Format: StackFormat, Epoch: 5, Branch: "feature"}); err != nil {
				t.Fatal(err)
			}
			before := "to drop the plan left in feature: "
			if !planned {
				before = "to drop the record it left: "
				if err := RemovePlan(r.gitDir); err != nil {
					t.Fatal(err)
				}
			}
			command(t, r.dir, r.said(t, "second", true, "moved has a later run (9)"), before, "; the old tips")
			if _, ok, err := ReadStackRecord(r.dir, 5); err != nil || ok {
				t.Errorf("ReadStackRecord = %v, %v; want it dropped", ok, err)
			}
			if has, err := HasPlan(r.gitDir); err != nil || has {
				t.Errorf("HasPlan = %v, %v; want it dropped", has, err)
			}
		})
	}
}

// laterRunOfMoved is a run after r's that rebased moved alone and finished.
func laterRunOfMoved(t *testing.T, r *threeOfARun) {
	t.Helper()
	if _, err := WriteSafety(r.dir, "moved", gitIn(t, r.dir, "rev-parse", "moved"), 9); err != nil {
		t.Fatal(err)
	}
	r.commit(t, "the later run's")
	completed(t, r.dir, r.paths["moved"], "moved", 9)
}

// resolved is the stop of feature with its conflict resolved and staged.
func resolved(t *testing.T, r *threeOfARun) {
	t.Helper()
	gittestWrite(t, filepath.Join(r.paths["feature"], "a.txt"), "merged by hand\n")
	gitIn(t, r.paths["feature"], "add", "--", "a.txt")
}

// A run stopped at a conflict holds what a person staged there. Undo of an earlier run,
// asked for by another branch, leaves it alone, whatever other run came between.
func TestUndoLeavesTheStoppedRebaseOfAnotherRunAlone(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		safety bool // of the stopped run
		want   string
	}{
		"with its safety ref":    {true, "feature has a later run (9)"},
		"without its safety ref": {false, "feature waits in the rebase of another run (9); nothing undone: with its conflicts resolved, wt sync resume feature finishes the run"},
	} {
		for _, force := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, force %v", name, force), func(t *testing.T) {
				t.Parallel()
				dir, wt, gitDir, old := handedOverRepo(t, 9, false)
				base := gitIn(t, dir, "rev-parse", "main")
				gitIn(t, dir, "branch", "sibling", "origin/main")
				// Run 5 moved both from base, and run 7 of feature was undone.
				for _, b := range []string{"feature", "sibling"} {
					if err := WriteRun(dir, 5, []Pin{{Branch: b, Safety: base, Result: gitIn(t, dir, "rev-parse", b)}}); err != nil {
						t.Fatal(err)
					}
				}
				if c.safety {
					if err := WriteRun(dir, 7, []Pin{{Branch: "feature", Safety: old, Result: base}}); err != nil {
						t.Fatal(err)
					}
				} else {
					gitIn(t, dir, "update-ref", "-d", SafetyRef("feature", 9))
				}
				gittestWrite(t, filepath.Join(wt, "a.txt"), "merged by hand\n")
				gitIn(t, wt, "add", "--", "a.txt")
				status := gitIn(t, wt, "status", "--porcelain")
				_, err := Undo(dir, listing([]repo.Worktree{{Path: wt, Branch: "feature", Rebasing: true}}), nil, "sibling", time.Now(), force)
				if err == nil || !strings.Contains(err.Error(), c.want) {
					t.Fatalf("err %v, want %q", err, c.want)
				}
				if c.safety && strings.Contains(err.Error(), "rebase --abort") {
					t.Errorf("err %v; the stopped rebase is not of the run undo was asked for", err)
				}
				if busy, err := RebaseInProgress(wt); err != nil || !busy {
					t.Errorf("RebaseInProgress = %v, %v; want the rebase as it was", busy, err)
				}
				if now := gitIn(t, wt, "status", "--porcelain"); now != status {
					t.Errorf("status %q, want %q", now, status)
				}
				if has, err := HasPlan(gitDir); err != nil || !has {
					t.Errorf("HasPlan = %v, %v; want the plan kept", has, err)
				}
			})
		}
	}
}

// The plan of another run is not this undo's to clear.
func TestUndoKeepsThePlanOfAnotherRun(t *testing.T) {
	t.Parallel()
	dir, wt, gitDir, old := handedOverRepo(t, 3, false)
	gitIn(t, wt, "rebase", "--abort")
	if err := WriteRun(dir, 5, []Pin{{Branch: "feature", Safety: old, Result: old}}); err != nil {
		t.Fatal(err)
	}
	gitIn(t, dir, "update-ref", "-d", SafetyRef("feature", 3))
	if _, err := Undo(dir, listing([]repo.Worktree{{Path: wt, Branch: "feature"}}), nil, "feature", time.Now(), false); err != nil {
		t.Fatal(err)
	}
	if has, err := HasPlan(gitDir); err != nil || !has {
		t.Errorf("HasPlan = %v, %v; want the plan of run 3 kept", has, err)
	}
}

// What the run left is cleared before its plan: with the plan gone, the next undo would
// take back the forced one and leave the rest behind.
func TestUndoKeepsThePlanUntilWhatTheRunLeftIsCleared(t *testing.T) {
	t.Parallel()
	dir, wt, gitDir, old := handedOverRepo(t, 5, false)
	resolveAndCommit(t, wt)
	broken := filepath.Join(dir, ".git", forwardRef("feature", 5))
	gittestWrite(t, broken, "garbage\n")
	undo := func(rebasing, force bool) error {
		_, err := Undo(dir, listing([]repo.Worktree{{Path: wt, Branch: "feature", Rebasing: rebasing}}), nil, "feature", time.Now(), force)
		return err
	}
	const clears = "the plan stays until that is solved: then wt sync undo feature clears both"
	if err := undo(true, true); err == nil || !strings.Contains(err.Error(), clears) {
		t.Fatalf("err %v, want %q", err, clears)
	}
	if has, err := HasPlan(gitDir); err != nil || !has {
		t.Fatalf("HasPlan = %v, %v; want it kept", has, err)
	}
	if err := os.Remove(broken); err != nil {
		t.Fatal(err)
	}
	if err := undo(false, false); err != nil {
		t.Fatalf("the next undo: %v", err)
	}
	if has, err := HasPlan(gitDir); err != nil || has {
		t.Errorf("HasPlan = %v, %v; want it cleared", has, err)
	}
	if at := gitIn(t, wt, "rev-parse", "HEAD"); at != old {
		t.Errorf("feature is at %s, want %s", at, old)
	}
}

// Where a later run left its branch cannot be read, so it stays in the way, also with
// the branch at the tip that run found.
func TestUndoRefusesBesideALaterRunItCannotRead(t *testing.T) {
	t.Parallel()
	r := newThreeOfARun(t)
	r.unlock(t)
	if _, err := WriteSafety(r.dir, "moved", gitIn(t, r.dir, "rev-parse", "moved"), 9); err != nil {
		t.Fatal(err)
	}
	gittestWrite(t, filepath.Join(r.dir, ".git", resultRef("moved", 9)), "garbage\n")
	r.undo(t, "feature", true, "moved has a later run (9)")
}

// The plan names the run to undo only beside forced undos of it: a later run of the
// branch itself is undone before it.
func TestUndoTakesTheLaterRunOfABranchWithAnOldPlan(t *testing.T) {
	t.Parallel()
	dir, wt, _, _, _ := abortedByHand(t)
	was := gitIn(t, wt, "rev-parse", "HEAD")
	if _, err := WriteSafety(dir, "feature", was, 9); err != nil {
		t.Fatal(err)
	}
	gitIn(t, wt, "commit", "-q", "--allow-empty", "-m", "the later run's")
	completed(t, dir, wt, "feature", 9)
	got, err := Undo(dir, listing([]repo.Worktree{{Path: wt, Branch: "feature"}}), nil, "feature", time.Now(), false)
	if err != nil || len(got) != 1 || got[0].Ref != SafetyRef("feature", 9) || gitIn(t, wt, "rev-parse", "HEAD") != was {
		t.Errorf("restored %+v, %v; want run 9 undone", got, err)
	}
}

// A handover that could not be removed is the one thing left of a forced undo, and
// the next undo of its branch takes it away.
func TestUndoIsFinishedOnceTheHandoverCanBeRemoved(t *testing.T) {
	t.Parallel()
	dir, wt, cfg := runRepo(t, []map[string]string{{"a.txt": "a2\n"}}, []map[string]string{{"b.txt": "b2\n"}})
	old := gitIn(t, wt, "rev-parse", "HEAD")
	if _, err := Rebase(dir, cfg, trunkReq(wt, 5), nil); err != nil {
		t.Fatal(err)
	}
	completed(t, dir, wt, "feature", 5)
	gitIn(t, wt, "commit", "-q", "--allow-empty", "-m", "after the run")
	later, brief := unremovableHandover(t, dir, old, 5)
	wts := []repo.Worktree{{Path: wt, Branch: "feature"}, {Path: later, Branch: "later", Rebasing: true}}
	_, err := Undo(dir, listing(wts), nil, "later", time.Now(), true)
	if err == nil || !strings.Contains(err.Error(), "later is back, but its handover was not removed") || !strings.Contains(err.Error(), "with that solved, wt sync undo later removes it") {
		t.Fatalf("err %v; want the handover and the command that removes it named", err)
	}
	if at := gitIn(t, wt, "rev-parse", "HEAD"); at != old {
		t.Fatalf("feature is at %s, want %s", at, old)
	}
	if err := os.RemoveAll(brief); err != nil {
		t.Fatal(err)
	}
	wts[1].Rebasing = false
	if _, err := Undo(dir, listing(wts), nil, "later", time.Now(), false); err != nil {
		t.Fatalf("the next undo: %v", err)
	}
	gitDir, err := GitDir(later)
	if err != nil {
		t.Fatal(err)
	}
	if has, err := HasPlan(gitDir); err != nil || has {
		t.Errorf("HasPlan = %v, %v; want it cleared", has, err)
	}
}

// Only a branch that is deleted is left out: one whose ref git cannot read, or that
// a worktree still has checked out, refuses the undo.
func TestUndoTakesNoOtherBranchForADeletedOne(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		do   func(t *testing.T, dir string)
		want string
	}{
		"broken": {func(t *testing.T, dir string) {
			t.Helper()
			gittestWrite(t, filepath.Join(dir, ".git", "refs", "heads", "gone"), "garbage\n")
		}, "refs/heads/gone is broken"},
		"checked out": {func(t *testing.T, dir string) {
			t.Helper()
			gitIn(t, dir, "worktree", "add", "-q", "-b", "gone", dir+"-gone", "main")
			gitIn(t, dir, "update-ref", "-d", "refs/heads/gone")
		}, "gone is deleted, but still checked out in "},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir, wt, gitDir, _, _ := abortedByHand(t)
			c.do(t, dir)
			wts := []repo.Worktree{{Path: wt, Branch: "feature"}}
			if name == "checked out" {
				wts = append(wts, repo.Worktree{Path: dir + "-gone", Branch: "gone"})
			}
			if _, err := Undo(dir, listing(wts), nil, "feature", time.Now(), true); err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("err %v, want %q", err, c.want)
			}
			if has, err := HasPlan(gitDir); err != nil || !has {
				t.Errorf("HasPlan = %v, %v; want it kept", has, err)
			}
		})
	}
}

// What a run left owed on a branch goes with the run, also when the branch is
// deleted, and the text beside an older owed record brings such a branch back first.
func TestUndoSettlesWhatTheRunLeftOwedOnADeletedBranch(t *testing.T) {
	t.Parallel()
	dir, wt, _, _, _ := abortedByHand(t)
	undo := func() error {
		_, err := Undo(dir, listing([]repo.Worktree{{Path: wt, Branch: "feature"}}), nil, "feature", time.Now(), false)
		return err
	}
	older, err := owedPath(dir, "feature")
	if err != nil {
		t.Fatal(err)
	}
	placeRecord(t, older, []byte(`{"branch":"feature","epoch":1,"steps":[{"step":"./gen.sh"}]}`))
	want := "(git branch gone " + SafetyRef("gone", 5) + "), then undo this run with that wt too; nothing undone"
	if err := undo(); err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("err %v, want %q", err, want)
	}
	if err := os.Remove(older); err != nil {
		t.Fatal(err)
	}
	owed, err := owedPath(dir, "gone")
	if err != nil {
		t.Fatal(err)
	}
	placeRecord(t, owed, []byte(`{"format":1,"branch":"gone","epoch":5,"by":5,"steps":[{"step":"./gen.sh"}]}`))
	if err := undo(); err != nil {
		t.Fatal(err)
	}
	if o, err := ReadOwed(dir, "gone"); err != nil || o != nil {
		t.Errorf("gone still owes %+v, %v", o, err)
	}
}

// v0.26.0, which an older record sends a person to, refuses to undo a run with a
// deleted branch, so the way out brings that back first, or is another.
func TestAnOlderRecordOfARunWithADeletedBranchNamesAWayOutThatWorks(t *testing.T) {
	t.Parallel()
	const undo, drop, forget = "wt sync undo line puts everything back", "when no rebase is in progress, rm ", "--forget drops it"
	bring := "first bring back the run's deleted branches (git branch gone " + SafetyRef("gone", 5) + "), then "
	for _, c := range []struct {
		name        string
		runs        map[string][]int64 // beside the run 5 of line
		there       bool               // the other branch
		state, push string
		never       []string
	}{
		{"nothing is deleted", nil, false, "or " + undo, undo, []string{"git branch", "rm "}},
		{"one is", map[string][]int64{"gone": {5}}, false, "or " + bring + undo, bring + undo, []string{"rm "}},
		{"one is, and had a later run", map[string][]int64{"gone": {5, 6}}, false, drop, forget, []string{"wt sync undo", "git branch"}},
		{"one that is there had a later run", map[string][]int64{"gone": {5, 6}}, true, drop, forget, []string{"wt sync undo", "git branch"}},
	} {
		dir := gittest.NewRepo(t, t.TempDir(), "r")
		wt := filepath.Join(t.TempDir(), "line")
		gitIn(t, dir, "worktree", "add", "-q", "-b", "line", wt)
		gitDir, err := GitDir(wt)
		if err != nil {
			t.Fatal(err)
		}
		gitIn(t, dir, "update-ref", SafetyRef("line", 5), "HEAD")
		for b, epochs := range c.runs {
			for _, epoch := range epochs {
				gitIn(t, dir, "update-ref", SafetyRef(b, epoch), "HEAD")
			}
			if c.there {
				gitIn(t, dir, "branch", b)
			}
		}
		placeRecord(t, StatePath(gitDir), []byte(`{"branch":"line","work":"line","epoch":5,"head":"c0ffee"}`))
		_, _, stateErr := ReadState(gitDir)
		path, err := pushRecordPath(dir, "line")
		if err != nil {
			t.Fatal(err)
		}
		placeRecord(t, path, []byte(`{"branch":"line","epoch":5,"items":[{"branch":"line","new":"b1"}]}`))
		for _, r := range []struct {
			kind string
			err  error
			want string
		}{{"state", stateErr, c.state}, {"push", refuseOlderPushOf(dir, 5, "line"), c.push}} {
			got := fmt.Sprint(r.err)
			if !strings.Contains(got, r.want) {
				t.Errorf("%s, %s: %q lacks %q", c.name, r.kind, got, r.want)
			}
			for _, never := range append(c.never, "--force") {
				if strings.Contains(got, never) {
					t.Errorf("%s, %s: %q has %q", c.name, r.kind, got, never)
				}
			}
		}
	}
}
