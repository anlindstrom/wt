package wtsync

import (
	"path/filepath"
	"testing"

	"github.com/anlindstrom/wt/internal/gittest"
)

// Each distinct snapshot an edit run keeps gets a ref of its own, created
// only where none is: a second refusal in one run never overwrites the
// first one's, and keeping the same commit again reuses its ref.
func TestKeepEditSnapshotNeverOverwritesOne(t *testing.T) {
	t.Parallel()
	dir := gittest.NewRepo(t, t.TempDir(), "r")
	gittest.WriteFile(t, dir+"/a.txt", "a\n")
	gittest.Git(t, dir, "add", "-A")
	gittest.Git(t, dir, "commit", "-q", "-m", "one")
	first := gittest.Git(t, dir, "rev-parse", "HEAD")
	gittest.WriteFile(t, dir+"/a.txt", "b\n")
	gittest.Git(t, dir, "commit", "-q", "-am", "two")
	second := gittest.Git(t, dir, "rev-parse", "HEAD")
	r1, err := KeepEditSnapshot(dir, "line", 7, first)
	if err != nil {
		t.Fatal(err)
	}
	r2, err := KeepEditSnapshot(dir, "line", 7, second)
	if err != nil {
		t.Fatal(err)
	}
	again, err := KeepEditSnapshot(dir, "line", 7, first)
	if err != nil {
		t.Fatal(err)
	}
	if r1 == r2 || again != r1 {
		t.Fatalf("refs %s, %s, %s: want two refs, the first reused", r1, r2, again)
	}
	if got := gittest.Git(t, dir, "rev-parse", r1); got != first {
		t.Errorf("%s holds %s, want %s", r1, got, first)
	}
	if got := gittest.Git(t, dir, "rev-parse", r2); got != second {
		t.Errorf("%s holds %s, want %s", r2, got, second)
	}
}

// editedLine is a repository with a line of two layers, the second one commit,
// at which an edit stopped and a commit was added: base, one, two, added.
type editedLine struct {
	dir, base, one, two, added string
	commit                     func(file, subject string) string
}

func newEditedLine(t *testing.T) editedLine {
	t.Helper()
	l := editedLine{dir: gittest.NewRepo(t, t.TempDir(), "r")}
	l.base = gittest.Git(t, l.dir, "rev-parse", "HEAD")
	l.commit = func(file, subject string) string {
		gittest.WriteFile(t, filepath.Join(l.dir, file), subject+"\n")
		gittest.Git(t, l.dir, "add", file)
		gittest.Git(t, l.dir, "commit", "-q", "--no-verify", "-m", subject)
		return gittest.Git(t, l.dir, "rev-parse", "HEAD")
	}
	l.one = l.commit("one.txt", "feat: one")
	l.two = l.commit("two.txt", "feat: two")
	l.added = l.commit("note.txt", "feat: note")
	return l
}

func (l editedLine) plans(two LayerPlan) []LayerPlan {
	return []LayerPlan{
		{Branch: "low", Old: l.one, Ref: StackMapRef(7, 1), Picks: []string{l.one}, After: l.one, Expect: 1, Subject: "feat: one"},
		two,
	}
}

// A mark of the edited layer on the layer below, when the edited commit is the
// layer's only pick, is refused and never taken as the pick dropped.
func TestReconcileEditRefusesAMarkBelowTheEdit(t *testing.T) {
	t.Parallel()
	l := newEditedLine(t)
	plans := l.plans(LayerPlan{Branch: "mid", Old: l.two, Ref: StackMapRef(7, 2), Picks: []string{l.two}, After: l.two, Expect: 2, Subject: "feat: two"})
	for _, p := range plans {
		gittest.Git(t, l.dir, "update-ref", p.Ref, l.one)
	}
	got, err := ReconcileEdit(l.dir, l.base, l.added, plans, EditStop{Commit: l.two, Parent: l.one, Amended: l.added})
	if err != nil {
		t.Fatal(err)
	}
	if tips, err := CheckLayers(l.dir, l.added, l.base, got); err == nil {
		t.Errorf("the layers are accepted: %+v", tips)
	}
}

// A layer a step ended keeps the subject the step left, with the edited commit
// its last pick.
func TestReconcileEditKeepsTheEndAStepLeft(t *testing.T) {
	t.Parallel()
	l := newEditedLine(t)
	end := l.commit("gen.txt", "chore: regenerate")
	plans := l.plans(LayerPlan{Branch: "mid", Old: l.two, Ref: StackMapRef(7, 2), Picks: []string{l.two}, After: l.two, Expect: 2, Subject: "chore: regenerate", StepEnd: true})
	gittest.Git(t, l.dir, "update-ref", plans[0].Ref, l.one)
	gittest.Git(t, l.dir, "update-ref", plans[1].Ref, end)
	got, err := ReconcileEdit(l.dir, l.base, end, plans, EditStop{Commit: l.two, Parent: l.one, Amended: l.added})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := CheckLayers(l.dir, end, l.base, got); err != nil {
		t.Errorf("the step's end is refused: %v", err)
	}
}

// Editing the first commit of the line, a later commit that looks like the base
// is not taken for it: what was made at the stop is found where it is.
func TestMadeOnFindsWhatWasMadeAboveTheBase(t *testing.T) {
	t.Parallel()
	dir := gittest.NewRepo(t, t.TempDir(), "r")
	commit := func(file string) string {
		gittest.WriteFile(t, filepath.Join(dir, file), file+"\n")
		gittest.Git(t, dir, "add", file)
		gittest.Git(t, dir, "commit", "-q", "--no-verify", "--date=2001-02-03T04:05:06Z", "-m", "chore: twin")
		return gittest.Git(t, dir, "rev-parse", "HEAD")
	}
	base := commit("base.txt")
	one := commit("one.txt")
	added := commit("note.txt")
	head := commit("top.txt")
	_, at, err := EditStop{Commit: one, Parent: base, Amended: added}.MadeOn(dir, base, head)
	if err != nil {
		t.Fatal(err)
	}
	if len(at) != 2 || at[0] != one || at[1] != added {
		t.Errorf("found %q, want %s and %s", at, one, added)
	}
}
