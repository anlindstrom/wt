package wtsync

import (
	"errors"
	"strings"
	"testing"
)

// A step not run because an earlier one failed is owed as much as the one that
// failed, with why it did not run.
func TestStepsRecordKeepsTheStepsAFailureLeftUnrun(t *testing.T) {
	t.Parallel()
	wt, old, cur := deferRepo(t)
	after, err := StepsAfter(wt, []Deferred{{Run: "true"}, {Run: "exit 3"}, {Run: "echo late"}, {Run: "echo elsewhere", Paths: []string{"other/**"}}}, old, cur, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	r := &StepsRecord{MainRoot: wt, Owed: Owed{Branch: "b", Epoch: 1, By: 1, Tip: cur}}
	if err := r.Begin(OwedAfter(after)); err != nil {
		t.Fatal(err)
	}
	if _, err := RunAfterSteps(wt, "feature", cur, after, nil, r); err != nil {
		t.Fatal(err)
	}
	owed, err := ReadOwed(wt, "b")
	if err != nil || owed == nil || len(owed.Steps) != 2 {
		t.Fatalf("owed %+v %v, want the failed step and the one after it", owed, err)
	}
	if s := owed.Steps[0]; s.Step != "exit 3" || s.Why == NotRunYet || s.Why == "" {
		t.Errorf("the failed step is owed as %+v", s)
	}
	if s := owed.Steps[1]; s.Step != "echo late" || s.Why != "not run: an earlier step failed: exit 3" {
		t.Errorf("the step after it is owed as %+v", s)
	}
}

// Only a run stopped after its rebase is cut short: not one whose rebase was put
// back, whatever was committed since.
func TestCutShortIsOnlyARunStoppedAfterItsRebase(t *testing.T) {
	t.Parallel()
	wt, old, cur := deferRepo(t)
	branch := gitIn(t, wt, "symbolic-ref", "--short", "HEAD")
	if _, err := WriteSafety(wt, branch, old, 100); err != nil {
		t.Fatal(err)
	}
	is := func(want bool, when string) {
		t.Helper()
		if got, err := newestCutShort(wt, branch); err != nil || got != want {
			t.Errorf("%s: %v %v, want %v", when, got, err, want)
		}
	}
	is(true, "stopped after the rebase")
	gitIn(t, wt, "commit", "-q", "--allow-empty", "-m", "since")
	is(true, "with a commit made since")
	gitIn(t, wt, "reset", "-q", "--hard", old)
	is(false, "put back")
	gitIn(t, wt, "commit", "-q", "--allow-empty", "-m", "since")
	is(false, "put back, with a commit made since")

	gitIn(t, wt, "reset", "-q", "--hard", cur)
	is(false, "moved by a reset")
}

// The rebase that made the tip a run found is not that run's.
func TestARunStoppedBeforeItsRebaseIsNotCutShort(t *testing.T) {
	t.Parallel()
	wt, _, cur := deferRepo(t)
	branch := gitIn(t, wt, "symbolic-ref", "--short", "HEAD")
	if _, err := WriteSafety(wt, branch, cur, 100); err != nil {
		t.Fatal(err)
	}
	gitIn(t, wt, "commit", "-q", "--allow-empty", "-m", "since")
	if got, err := newestCutShort(wt, branch); err != nil || got {
		t.Errorf("cut short: %v %v", got, err)
	}
}

// A rebase wt put back is over: one made by hand from the same tip is not the
// run's.
func TestARebasePutBackAndMadeAgainByHandIsNotCutShort(t *testing.T) {
	t.Parallel()
	wt, old, cur := deferRepo(t)
	branch := gitIn(t, wt, "symbolic-ref", "--short", "HEAD")
	gitIn(t, wt, "reset", "-q", "--hard", old)
	safety, err := WriteSafety(wt, branch, old, 100)
	if err != nil {
		t.Fatal(err)
	}
	d := newDriver(wt, nil, Request{Path: wt, Branch: branch, Safety: safety}, nil)
	d.old, d.res.Safety = old, safety
	if err := d.putBack(d.stoppedAt); err != nil {
		t.Fatal(err)
	}
	gitIn(t, wt, "rebase", "-q", cur+"^")
	if head := gitIn(t, wt, "rev-parse", "HEAD"); head == old {
		t.Fatal("the rebase by hand moved nothing")
	}
	if got, err := newestCutShort(wt, branch); err != nil || got {
		t.Errorf("cut short: %v %v", got, err)
	}
}

// Only a record that cannot be read is one to move away: a worktree another run
// holds is not.
func TestOwedWayOutLeavesEveryOtherErrorAlone(t *testing.T) {
	t.Parallel()
	for _, err := range []error{&LockHeld{Lock: Lock{PID: 1}}, &NewerError{File: "f", Format: 9, Reads: 1}} {
		if got := OwedWayOut(nil, "bump", err); got.Error() != err.Error() {
			t.Errorf("%v became %v", err, got)
		}
	}
	if got := OwedWayOut(&Config{Defer: []Deferred{{Run: "gen"}}}, "bump", &OwedUnread{errors.New("f: bad")}).Error(); !strings.Contains(got, "f: bad; move that file away and run this again; what it says is owed is not known then, and wt sync steps bump --all") {
		t.Errorf("got %q", got)
	}
}

// Without a step declared, --all is refused, so it is not advised.
func TestOwedWayOutNamesNoStepsWhereNoneIsDeclared(t *testing.T) {
	t.Parallel()
	got := OwedWayOut(&Config{}, "bump", &OwedUnread{errors.New("f: bad")}).Error()
	if !strings.HasSuffix(got, "f: bad; move that file away and run this again") {
		t.Errorf("got %q", got)
	}
}

// newestCutShort is cutShort of the newest run of branch.
func newestCutShort(dir, branch string) (bool, error) {
	s, ok, err := LatestSafety(dir, branch)
	if err != nil || !ok {
		return false, err
	}
	return cutShort(dir, s)
}
