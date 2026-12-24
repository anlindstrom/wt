package wtsync

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// An undo stopped between putting the branch back and putting back what it owes is
// read as done, from then on and once the next run has settled it.
func TestAnUndoStoppedBeforeItPutBackWhatIsOwedIsReadAsDone(t *testing.T) {
	t.Parallel()
	earlier := Owed{Branch: "", Epoch: 1, By: 1, Steps: []OwedStep{{Step: "a"}, {Step: "b"}}}
	for name, was := range map[string]*Owed{"over an earlier record": &earlier, "over none": nil} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			wt, old, cur := deferRepo(t)
			branch := gitIn(t, wt, "symbolic-ref", "--short", "HEAD")
			s, err := WriteSafety(wt, branch, old, 100)
			if err != nil {
				t.Fatal(err)
			}
			var want *Owed
			if was != nil {
				w := *was
				w.Branch = branch
				if err := WriteOwed(wt, &w); err != nil {
					t.Fatal(err)
				}
				want = &w
			}
			run := &StepsRecord{MainRoot: wt, Owed: Owed{Branch: branch, Epoch: 100, By: 100, Tip: cur}}
			if err := run.Begin([]OwedStep{{Step: "b"}}); err != nil {
				t.Fatal(err)
			}
			if err := startOwedUndo(wt, s, cur, 0); err != nil {
				t.Fatal(err)
			}
			owes := func(when string, want *Owed) {
				t.Helper()
				if got, err := ReadOwed(wt, branch); err != nil || !reflect.DeepEqual(got, want) {
					t.Errorf("%s: %+v %v, want %+v", when, got, err, want)
				}
			}
			own := run.Owed
			owes("before the branch is back", &own)
			gitIn(t, wt, "reset", "-q", "--hard", old)
			owes("once it is", want)
			gitIn(t, wt, "commit", "-q", "--allow-empty", "-m", "mine")
			owes("with a commit made since", want)
			if got, err := SettleOwed(wt, branch); err != nil || !reflect.DeepEqual(got, want) {
				t.Errorf("settled: %+v %v, want %+v", got, err, want)
			}
			next := &Owed{Branch: branch, Epoch: 200, By: 200, Steps: []OwedStep{{Step: "c"}}}
			if err := WriteOwed(wt, next); err != nil {
				t.Fatal(err)
			}
			owes("after the next run", next)
		})
	}
}

// Which of the two tips the branch was built on since says whether a stopped undo
// had put it back, whatever its reflog holds. Neither is no answer.
func TestAStoppedUndoIsJudgedByWhatTheBranchIsBuiltOn(t *testing.T) {
	t.Parallel()
	const notDone, done, unknown = "not done", "done", "unknown"
	for name, c := range map[string]struct {
		since []string // git commands after the undo wrote its mark, "OLD" for the tip it puts back
		want  string
		from  string // the tip it takes the branch from, when that is not the run's
	}{
		"stopped before the reset": {want: notDone},
		"and a commit":             {since: []string{"commit -q --allow-empty -m mine"}, want: notDone},
		"after it":                 {since: []string{"reset -q --hard OLD"}, want: done},
		"and a commit on that":     {since: []string{"reset -q --hard OLD", "commit -q --allow-empty -m mine"}, want: done},
		"and its reflog expired":   {since: []string{"reset -q --hard OLD", "commit -q --allow-empty -m mine", "reflog expire --expire=now --all"}, want: done},
		"and the branch at a commit that has neither": {since: []string{"reset -q --hard OLD", "commit -q --amend -m other"}, want: unknown},
		"from a commit below the one it puts back":    {since: []string{"reset -q --hard OLD", "commit -q --allow-empty -m mine"}, want: done, from: "^"},
		"from the commit it puts back":                {since: []string{"commit -q --allow-empty -m mine"}, want: done, from: "^0"},
		"and both tips merged":                        {since: []string{"merge -q -s ours --no-edit OLD"}, want: unknown},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			wt, old, cur := deferRepo(t)
			branch := gitIn(t, wt, "symbolic-ref", "--short", "HEAD")
			// The branch went there and back once before.
			gitIn(t, wt, "reset", "-q", "--hard", old)
			gitIn(t, wt, "reset", "-q", "--hard", cur)
			s, err := WriteSafety(wt, branch, old, 100)
			if err != nil {
				t.Fatal(err)
			}
			run := &StepsRecord{MainRoot: wt, Owed: Owed{Branch: branch, Epoch: 100, By: 100, Tip: cur}}
			if err := run.Begin([]OwedStep{{Step: "b"}}); err != nil {
				t.Fatal(err)
			}
			if c.from != "" {
				cur = gitIn(t, wt, "rev-parse", old+c.from)
				gitIn(t, wt, "reset", "-q", "--hard", cur)
			}
			if err := startOwedUndo(wt, s, cur, 0); err != nil {
				t.Fatal(err)
			}
			for _, cmd := range c.since {
				gitIn(t, wt, strings.Fields(strings.ReplaceAll(cmd, "OLD", old))...)
			}
			for _, read := range []func(string, string) (*Owed, error){ReadOwed, SettleOwed, ReadOwed} {
				o, err := read(wt, branch)
				got := notDone
				var unread *OwedUnread
				switch {
				case errors.As(err, &unread):
					got = unknown
				case err != nil:
					t.Fatal(err)
				case o == nil:
					got = done
				}
				if got != c.want {
					t.Errorf("the undo is %s, want %s", got, c.want)
				}
			}
		})
	}
}

// Undo again after a forced one that was stopped is undo of that one: the mark of
// the first is not read into a commit made afterwards.
func TestUndoOfAStoppedForcedUndoLeavesNoMark(t *testing.T) {
	t.Parallel()
	wt, old, cur := deferRepo(t)
	branch := gitIn(t, wt, "symbolic-ref", "--short", "HEAD")
	first, err := WriteSafety(wt, branch, old, 100)
	if err != nil {
		t.Fatal(err)
	}
	run := &StepsRecord{MainRoot: wt, Owed: Owed{Branch: branch, Epoch: 100, By: 100, Tip: cur}}
	if err := run.Begin([]OwedStep{{Step: "b"}}); err != nil {
		t.Fatal(err)
	}
	if err := startOwedUndo(wt, first, cur, 200); err != nil {
		t.Fatal(err)
	}
	forced, err := WriteSafety(wt, branch, cur, 200)
	if err != nil {
		t.Fatal(err)
	}
	gitIn(t, wt, "reset", "-q", "--hard", old)
	if err := startOwedUndo(wt, forced, old, 0); err != nil {
		t.Fatal(err)
	}
	gitIn(t, wt, "reset", "-q", "--hard", cur)
	if err := ForgetOwedOfRun(wt, branch, 200); err != nil {
		t.Fatal(err)
	}
	gitIn(t, wt, "commit", "-q", "--allow-empty", "-m", "mine")
	if o, err := ReadOwed(wt, branch); err != nil || o == nil || len(o.Steps) != 1 {
		t.Errorf("owed %+v, %v; want the step of the first run", o, err)
	}
}

// A record that names another branch than its file is neither read nor put back.
func TestAnOwedRecordOfAnotherBranchIsNotRead(t *testing.T) {
	t.Parallel()
	wt, _, _ := deferRepo(t)
	other := &Owed{Branch: "other", Epoch: 1, By: 1, Steps: []OwedStep{{Step: "a"}}}
	if err := WriteOwed(wt, other); err != nil {
		t.Fatal(err)
	}
	if err := keepOwedBefore(wt, other, 2); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{owedDir, owedBeforeDir} {
		from, err := recordPath(wt, dir, "other")
		if err != nil {
			t.Fatal(err)
		}
		to, err := recordPath(wt, dir, "b")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(from, to); err != nil {
			t.Fatal(err)
		}
		var unread *OwedUnread
		if o, err := ReadOwed(wt, "b"); !errors.As(err, &unread) || !strings.Contains(err.Error(), filepath.Base(to)) {
			t.Errorf("%s: read %+v, %v; want it refused with its file named", dir, o, err)
		}
		if err := ForgetOwedOfRun(wt, "b", 2); !errors.As(err, &unread) {
			t.Errorf("%s: put back: %v, want it refused", dir, err)
		}
		if o, err := ReadOwed(wt, "other"); err != nil || o != nil {
			t.Errorf("%s: other owes %+v, %v", dir, o, err)
		}
		if err := os.Remove(to); err != nil {
			t.Fatal(err)
		}
	}
}

// A record there is no reading for now may be a good one: nothing says to take it away.
func TestAnOwedRecordThatCannotBeOpenedIsLeftWhereItIs(t *testing.T) {
	t.Parallel()
	if os.Geteuid() == 0 {
		t.Skip("root opens every file") //skip-ok: a mode bit keeps nobody out who is root
	}
	wt, _, _ := deferRepo(t)
	if err := WriteOwed(wt, &Owed{Branch: "b", Epoch: 1, By: 1, Steps: []OwedStep{{Step: "a"}}}); err != nil {
		t.Fatal(err)
	}
	path, err := owedPath(wt, "b")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0); err != nil {
		t.Fatal(err)
	}
	_, err = ReadOwed(wt, "b")
	if err == nil || strings.Contains(OwedWayOut(nil, "b", err).Error(), "move") {
		t.Errorf("read: %v, want an error that does not say to move it", err)
	}
}
