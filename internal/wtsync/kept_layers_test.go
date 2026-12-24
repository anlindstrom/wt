package wtsync

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/anlindstrom/wt/internal/gittest"
)

// A step's commit ends the layer: a mark on the commit below it, the layer's
// last pick, is not taken as the layer's end.
func TestKeepLayerMapHoldsAMarkToTheEndAStepLeft(t *testing.T) {
	t.Parallel()
	dir := gittest.NewRepo(t, t.TempDir(), "r")
	base := gitIn(t, dir, "rev-parse", "HEAD")
	gitIn(t, dir, "checkout", "-q", "-b", "line")
	commit := func(file, subject string) string {
		gittest.WriteFile(t, filepath.Join(dir, file), subject+"\n")
		gitIn(t, dir, "add", file)
		gitIn(t, dir, "commit", "-q", "--no-verify", "-m", subject)
		return gitIn(t, dir, "rev-parse", "HEAD")
	}
	one := commit("one.txt", "feat: one")
	gitIn(t, dir, "branch", "low")
	two := commit("two.txt", "feat: two")
	old := two
	gitIn(t, dir, "reset", "-q", "--hard", one)
	// The step's commit has the subject of the pick below it, and a date of
	// its own.
	commit("gen.txt", "feat: one")
	gitIn(t, dir, "commit", "-q", "--amend", "--no-verify", "--no-edit", "--date=2001-02-03T04:05:06Z")
	step := gitIn(t, dir, "rev-parse", "HEAD")
	gitIn(t, dir, "cherry-pick", "--no-gpg-sign", two)
	head := gitIn(t, dir, "rev-parse", "HEAD")
	rec := &StackRecord{Format: StackFormat, Epoch: 7, Branch: "line", Onto: base,
		Line: Line{Branch: "line", Base: base, Head: old, Commits: []string{one, two}}}
	var plan LayerPlan
	if err := json.Unmarshal([]byte(`{"Branch":"low","Old":"`+one+`","Picks":["`+one+`"],"StepEnd":true,"Subject":"feat: one","StepTip":"`+step+`"}`), &plan); err != nil {
		t.Fatal(err)
	}
	kept := EditKeptRef("line", 7)
	m, err := keepLayerMap(dir, kept, head, rec, []LayerPlan{plan}, nil, func(LayerPlan) (string, error) { return one, nil })
	if err != nil {
		t.Fatal(err)
	}
	if low := m.Rows[0]; low.New != "" || !strings.Contains(low.Why, "where a step left the layer ending") {
		t.Errorf("the mark below the step's commit is taken as %+v", low)
	}
}

// A commit amended to a new subject at the edit stop, with another added after
// it, is the edited layer's: a lower layer's mark on it is not that layer's
// end.
func TestKeepLayerMapKeepsWhatWasMadeAtTheStopOutOfTheLayerBelow(t *testing.T) {
	t.Parallel()
	dir := gittest.NewRepo(t, t.TempDir(), "r")
	base := gitIn(t, dir, "rev-parse", "HEAD")
	gitIn(t, dir, "checkout", "-q", "-b", "line")
	commit := func(file, subject string) string {
		gittest.WriteFile(t, filepath.Join(dir, file), subject+"\n")
		gitIn(t, dir, "add", file)
		gitIn(t, dir, "commit", "-q", "--no-verify", "-m", subject)
		return gitIn(t, dir, "rev-parse", "HEAD")
	}
	one := commit("one.txt", "feat: one")
	stopped := commit("lib.txt", "feat: lib")
	gitIn(t, dir, "commit", "-q", "--amend", "--no-verify", "-m", "feat: lib, fixed")
	amended := gitIn(t, dir, "rev-parse", "HEAD")
	added := commit("note.txt", "feat: note")
	rec := &StackRecord{Format: StackFormat, Epoch: 7, Branch: "line", Onto: base,
		Line: Line{Branch: "line", Base: base, Head: stopped, Commits: []string{one, stopped}}}
	plan := LayerPlan{Branch: "low", Old: one, Picks: []string{one}}
	edit := &EditStop{Commit: stopped, Parent: one, Amended: added}
	m, err := keepLayerMap(dir, EditKeptRef("line", 7), added, rec, []LayerPlan{plan}, edit, func(LayerPlan) (string, error) { return amended, nil })
	if err != nil {
		t.Fatal(err)
	}
	if low := m.Rows[0]; low.New != "" {
		t.Errorf("the amended commit is taken as the end of the layer below: %+v", low)
	}
}

// Two picks of adjacent layers with the same author, date and subject: when one
// is gone from the kept line, the other is not taken as the lower layer's end.
func TestKeepLayerMapLeavesALayerWhoseLastPickHasATwinUnresolved(t *testing.T) {
	t.Parallel()
	dir := gittest.NewRepo(t, t.TempDir(), "r")
	base := gitIn(t, dir, "rev-parse", "HEAD")
	gitIn(t, dir, "checkout", "-q", "-b", "line")
	commit := func(file string) string {
		gittest.WriteFile(t, filepath.Join(dir, file), file+"\n")
		gitIn(t, dir, "add", file)
		gitIn(t, dir, "commit", "-q", "--no-verify", "--date=2001-02-03T04:05:06Z", "-m", "chore: twin")
		return gitIn(t, dir, "rev-parse", "HEAD")
	}
	one := commit("one.txt")
	two := commit("two.txt")
	gitIn(t, dir, "reset", "-q", "--hard", base)
	gitIn(t, dir, "cherry-pick", "--no-gpg-sign", two)
	head := gitIn(t, dir, "rev-parse", "HEAD")
	rec := &StackRecord{Format: StackFormat, Epoch: 7, Branch: "line", Onto: base,
		Line: Line{Branch: "line", Base: base, Head: two, Commits: []string{one, two}}}
	plan := LayerPlan{Branch: "low", Old: one, Picks: []string{one}}
	m, err := keepLayerMap(dir, EditKeptRef("line", 7), head, rec, []LayerPlan{plan}, nil, func(LayerPlan) (string, error) { return head, nil })
	if err != nil {
		t.Fatal(err)
	}
	if low := m.Rows[0]; low.New != "" {
		t.Errorf("the other layer's commit is taken as the lower layer's end: %+v", low)
	}
}
