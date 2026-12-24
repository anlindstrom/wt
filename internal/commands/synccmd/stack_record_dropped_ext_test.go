package synccmd_test

import (
	"maps"
	"os"
	"strings"
	"testing"

	"github.com/anlindstrom/wt/internal/commands/synccmd/synccmdtest"
	"github.com/anlindstrom/wt/internal/commands/syncfix"
	"github.com/anlindstrom/wt/internal/commands/syncrun"
	"github.com/anlindstrom/wt/internal/commands/testkit"
	"github.com/anlindstrom/wt/internal/gittest"
)

// The record of a stack run cut short after its first layer is deleted by hand,
// and its plan is gone. The next --stack rebase takes the line as it stands: it
// moves the line and the layer still on it, leaves the layers that never moved
// at their old commits, and its undo puts back what it moved. What the first
// run kept to go back to stays.
func TestStackRebaseAfterTheRecordOfARunCutShortWasDeleted(t *testing.T) {
	t.Parallel()
	skipShort(t)
	const line = gittest.StackTmp
	ctx, s := synccmdtest.StackLine(t, "")
	main := ctx.Repo.MainRoot
	tips := func() map[string]string {
		m := map[string]string{}
		for _, b := range append([]string{line}, s.Layers...) {
			m[b] = testkit.GitOut(t, main, "rev-parse", "refs/heads/"+b)
		}
		return m
	}
	opts := synccmdtest.NoAgents()
	opts.Push = syncrun.PushNever
	cutAfterS1(t, ctx, s, opts)
	if err := os.Remove(testkit.StackRecordPath(main, 99)); err != nil {
		t.Fatal(err)
	}
	between := tips()
	if between["s1"] == s.Tips["s1"] || between["s2"] != s.Tips["s2"] {
		t.Fatalf("the first run should have moved s1 and no other layer: %v", between)
	}
	safety := "refs/wt-sync/" + line + "/99"
	if got := testkit.GitOut(t, main, "rev-parse", safety); got != s.Tips[line] {
		t.Fatalf("%s is %s, want where the line was, %s", safety, got, s.Tips[line])
	}

	testkit.WriteFile(t, main, "later.txt", "later\n")
	testkit.GitOut(t, main, "add", "later.txt")
	testkit.GitOut(t, main, "commit", "-q", "-m", "feat: trunk moves on")
	testkit.GitOut(t, main, "fetch", "-q", "origin")
	opts.Now = nil // NoAgents' clock stands at 99, the first run's epoch
	r, human, err := synccmdtest.StackRun(t, ctx, line, opts)
	if err != nil {
		t.Fatalf("%v\n%s", err, human)
	}
	after := tips()
	for _, layer := range s.Layers[1:] {
		if after[layer] != s.Tips[layer] {
			t.Errorf("%s moved from %s to %s: it is not on the line", layer, s.Tips[layer], after[layer])
		}
	}
	trunk := testkit.GitOut(t, main, "rev-parse", "origin/main")
	if base := testkit.GitOut(t, main, "merge-base", "s1", line); base != after["s1"] || testkit.GitOut(t, main, "merge-base", "s1", trunk) != trunk {
		t.Errorf("s1 at %s should be on trunk %s and under the line, whose merge base with it is %s", after["s1"], trunk, base)
	}
	subjects := func(tip, base string) string {
		return testkit.GitOut(t, main, "log", "--format=%s", base+".."+tip)
	}
	if got, want := subjects(after[line], trunk), subjects(between[line], trunk+"~1"); got != want {
		t.Errorf("the line holds\n%s\nwant\n%s", got, want)
	}
	if got := testkit.GitOut(t, main, "rev-parse", safety); got != s.Tips[line] {
		t.Errorf("the second run changed %s to %s", safety, got)
	}

	var out strings.Builder
	if err := syncfix.SyncUndo(ctx, line, syncfix.UndoOptions{}, &out); err != nil {
		t.Fatalf("undo of run %+v: %v\n%s", r, err, out.String())
	}
	if got := tips(); !maps.Equal(got, between) {
		t.Errorf("undo left %v, want what was there before the run, %v", got, between)
	}
}
