package synccmd_test

import (
	"bytes"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/anlindstrom/wt/internal/commands/kit"
	"github.com/anlindstrom/wt/internal/commands/synccmd"
	"github.com/anlindstrom/wt/internal/commands/synccmd/synccmdtest"
	"github.com/anlindstrom/wt/internal/commands/syncfix"
	"github.com/anlindstrom/wt/internal/commands/syncrun"
	"github.com/anlindstrom/wt/internal/commands/testkit"
	"github.com/anlindstrom/wt/internal/gittest"
	"github.com/anlindstrom/wt/internal/wtsync"
)

const (
	ordBranch = "tmp/order"
	ordFirst  = "feat: first"
	ordSecond = "feat: second"
	ordBump   = "chore: bump version"
	ordTop    = "feat: add endpoint"
)

// ordered is a line with layer-a (first), layer-b (second, bump) and the top
// tmp/order (endpoint) in its own worktree, with trunk one commit ahead.
type ordered struct {
	ctx                           *kit.Context
	path, log, base               string
	first, second, bump, top, was string
}

func newOrdered(t *testing.T) *ordered {
	t.Helper()
	return newOrderedWith(t, "")
}

// newOrderedWith is newOrdered with more of a declaration on trunk. The line
// is a template: its check logs in the git dir.
func newOrderedWith(t *testing.T, yaml string) *ordered {
	t.Helper()
	ctx, built, move := synccmdtest.LineTemplate(t, "ordered "+yaml, 0, func(main, wtDir string, _ []string) ordered {
		var o ordered
		commit := func(subject, file string) string {
			gittest.WriteFile(t, filepath.Join(main, file), subject+"\n")
			testkit.GitIn(t, main, "add", "-A")
			testkit.GitIn(t, main, "commit", "-q", "--no-verify", "-m", subject)
			return testkit.GitOut(t, main, "rev-parse", "HEAD")
		}
		gittest.WriteFile(t, filepath.Join(main, ".wt-sync.yaml"),
			"each_commit:\n  - run: "+synccmdtest.LoggedCheck+"\n"+yaml)
		o.base = commit("chore: declare", "base.txt")
		testkit.GitIn(t, main, "checkout", "-q", "-b", ordBranch)
		o.first = commit(ordFirst, "a.txt")
		testkit.GitIn(t, main, "branch", "layer-a")
		o.second = commit(ordSecond, "b.txt")
		o.bump = commit(ordBump, "v.txt")
		testkit.GitIn(t, main, "branch", "layer-b")
		o.top = commit(ordTop, "f.txt")
		testkit.GitIn(t, main, "checkout", "-q", "main")
		commit("chore: trunk moves on", "t.txt")
		testkit.GitIn(t, main, "remote", "add", "origin", main)
		testkit.GitIn(t, main, "fetch", "-q", "origin")
		o.path = filepath.Join(wtDir, "tmp_order")
		testkit.GitIn(t, main, "worktree", "add", "-q", o.path, ordBranch)
		return o
	})
	o := &built
	o.ctx, o.log, o.path, o.was = ctx, synccmdtest.CheckLog(ctx), move(o.path), o.top
	return o
}

// mark commits an order! commit at the top of the line.
func (o *ordered) mark(t *testing.T, moved, place, anchor string) {
	t.Helper()
	testkit.GitIn(t, o.path, "commit", "-q", "--no-verify", "--allow-empty",
		"-m", "order! "+moved, "-m", place+": "+anchor)
	o.was = testkit.GitOut(t, o.path, "rev-parse", "HEAD")
}

func (o *ordered) refs(t *testing.T) map[string]string {
	t.Helper()
	return refsOf(t, o.ctx.Repo.MainRoot, []string{"layer-a", "layer-b", ordBranch})
}

func (o *ordered) subjects(t *testing.T, rev string) []string {
	t.Helper()
	return strings.Split(testkit.GitOut(t, o.ctx.Repo.MainRoot, "log", "--reverse", "--format=%s", o.base+".."+rev), "\n")
}

func ordLook() *synccmd.StackLook {
	return &synccmd.StackLook{Work: ordBranch, Autosquash: true}
}

func (o *ordered) look(t *testing.T) synccmd.SyncOverview {
	t.Helper()
	return synccmdtest.OverviewJSONWith(t, o.ctx, synccmd.SyncOptions{NoFetch: true, Work: ordBranch, Stack: ordLook()})
}

func (o *ordered) human(t *testing.T, opts synccmd.SyncOptions) (string, error) {
	t.Helper()
	opts.NoFetch = true
	if opts.Stack == nil {
		opts.Stack = ordLook()
	}
	var out bytes.Buffer
	err := synccmd.SyncWorktree(o.ctx, ordBranch, opts, &out)
	return out.String(), err
}

func (o *ordered) run(t *testing.T, opts synccmd.RunOptions) (syncrun.RunResult, string, error) {
	t.Helper()
	if opts.Stack == nil {
		opts.Stack = &synccmd.StackOptions{Autosquash: true}
	}
	return synccmdtest.StackRun(t, o.ctx, ordBranch, opts)
}

func jsonString(s *string) string {
	if s == nil {
		return "null"
	}
	return *s
}

// printedToken is the --expect token of the run command a look printed.
func printedToken(t *testing.T, look string) string {
	t.Helper()
	_, rest, ok := strings.Cut(look, "wt sync rebase "+ordBranch+" --stack --autosquash --expect ")
	if !ok {
		t.Fatalf("the look prints no run command with --expect:\n%s", look)
	}
	return strings.Fields(rest)[0]
}

// The look names the move and what it does to each layer, the run does just
// that on the line's own base though trunk is ahead, and undo puts every
// branch back.
func TestOrderDoesWhatTheLookSaidAndUndoPutsItBack(t *testing.T) {
	t.Parallel()
	skipShort(t)
	o := newOrdered(t)
	o.mark(t, o.bump, "Before", o.first)
	before := o.refs(t)

	look := o.look(t)
	f := look.Fold
	if f == nil || f.Refusal != nil || len(f.Reorders) != 1 {
		t.Fatalf("fold %+v", f)
	}
	r := f.Reorders[0]
	if r.Moved != o.bump || r.Anchor != o.first || r.Place != wtsync.PlaceBefore || r.FromLayer != "layer-b" || r.Layer != "layer-a" {
		t.Errorf("reorder %+v", r)
	}
	if f.Base != o.base || !slices.Equal(f.Repointed, []string{"layer-a", "layer-b"}) || len(f.Unchanged) != 0 {
		t.Errorf("fold %+v", f)
	}

	res, human, err := o.run(t, synccmdtest.NoAgents())
	if err != nil {
		t.Fatalf("run: %v\n%s", err, human)
	}
	want := []string{ordBump, ordFirst, ordSecond, ordTop}
	if got := o.subjects(t, ordBranch); !slices.Equal(got, want) {
		t.Errorf("the line is %q, want %q\n%s", got, want, human)
	}
	if got := o.subjects(t, "layer-a"); !slices.Equal(got, want[:2]) {
		t.Errorf("layer-a is %q, want %q", got, want[:2])
	}
	if got := o.subjects(t, "layer-b"); !slices.Equal(got, want[:3]) {
		t.Errorf("layer-b is %q, want %q", got, want[:3])
	}
	p := synccmdtest.Participant(t, res, ordBranch)
	if p.Fold == nil || !p.Fold.InPlace || !slices.Equal(p.Fold.Reorders, f.Reorders) {
		t.Errorf("run fold %+v, want in place with the look's reorders", p.Fold)
	}
	mapped := map[string]string{}
	if p.Stack == nil {
		t.Fatalf("no stack in %+v", p)
	}
	for _, l := range p.Stack.Layers {
		if l.Mapped != nil {
			mapped[l.Branch] = *l.Mapped
		}
	}
	if mapped["layer-b"] != wtsync.MappedReordered {
		t.Errorf("mapped %v, want layer-b reordered", mapped)
	}
	for _, say := range []string{"the line has the planned order (4 commits)", "reordered: another commit ends it"} {
		if !strings.Contains(human, say) {
			t.Errorf("the run does not say %q:\n%s", say, human)
		}
	}
	// A reorder has no fixup, so no closing report on one.
	if regexp.MustCompile(`(?m)^  [0-9a-f]{7}: `).MatchString(human) {
		t.Errorf("the run reports on a fixup:\n%s", human)
	}
	checked := synccmdtest.CheckedSubjects(t, o.log)
	for _, c := range []string{ordBump, ordFirst, ordSecond} {
		if !slices.Contains(checked, c) {
			t.Errorf("no check ran at %q: %q", c, checked)
		}
	}

	var undone bytes.Buffer
	if err := syncfix.SyncUndo(o.ctx, ordBranch, syncfix.UndoOptions{VerbOptions: synccmdtest.NoAgents().VerbOptions}, &undone); err != nil {
		t.Fatalf("undo: %v\n%s", err, undone.String())
	}
	if got := o.refs(t); !mapsEqual(got, before) {
		t.Errorf("undo left %v, want %v\n%s", got, before, undone.String())
	}
}

// A commit moved across a layer's end with nothing else changing places
// moves only the lower layer.
func TestOrderOwnershipOnlyMoveRepointsOnlyTheLowerLayer(t *testing.T) {
	t.Parallel()
	skipShort(t)
	o := newOrdered(t)
	o.mark(t, o.second, "After", o.first)
	before := o.refs(t)
	f := o.look(t).Fold
	if f == nil || f.Refusal != nil || !slices.Equal(f.Repointed, []string{"layer-a"}) || !slices.Equal(f.Unchanged, []string{"layer-b"}) {
		t.Fatalf("fold %+v", f)
	}
	if _, human, err := o.run(t, synccmdtest.NoAgents()); err != nil {
		t.Fatalf("run: %v\n%s", err, human)
	}
	got := o.refs(t)
	if got["layer-a"] != o.second || got["layer-b"] != before["layer-b"] || got[ordBranch] != o.top {
		t.Errorf("refs %v, want layer-a at %s and the rest unmoved", got, o.second)
	}
}

// The command the look prints runs while nothing moved, and is refused with
// nothing moved once the line holds another move.
func TestOrderRunHoldsTheLooksExpectToken(t *testing.T) {
	t.Parallel()
	skipShort(t)
	o := newOrdered(t)
	o.mark(t, o.bump, "Before", o.first)
	// Trunk conflicts with the line, which a fold in place never meets.
	main := o.ctx.Repo.MainRoot
	gittest.WriteFile(t, filepath.Join(main, "a.txt"), "trunk's own\n")
	testkit.GitIn(t, main, "add", "a.txt")
	testkit.GitIn(t, main, "commit", "-q", "--no-verify", "-m", "chore: trunk takes a.txt")
	testkit.GitIn(t, main, "fetch", "-q", "origin")
	human, err := o.human(t, synccmd.SyncOptions{})
	if err != nil {
		t.Fatalf("look: %v\n%s", err, human)
	}
	for _, say := range []string{"1 reorder in place on the line's own base", "joins layer-a, from layer-b"} {
		if !strings.Contains(human, say) {
			t.Errorf("the look does not say %q:\n%s", say, human)
		}
	}
	token := printedToken(t, human)
	if jt := o.look(t).Token; jt == nil || *jt != token {
		t.Errorf("--json token %s, the printed one %s", jsonString(jt), token)
	}

	opts := synccmdtest.NoAgents()
	opts.Expect = token
	for _, change := range [][2][]string{
		{{"branch", "layer-new", o.second}, {"branch", "-D", "layer-new"}},
		// The same line and marker, with a layer ending elsewhere.
		{{"branch", "-f", "layer-a", o.second}, {"branch", "-f", "layer-a", o.first}},
	} {
		testkit.GitIn(t, main, change[0]...)
		before := o.refs(t)
		_, out, err := o.run(t, opts)
		if err == nil || !strings.Contains(err.Error(), "nothing is rebased") {
			t.Fatalf("err %v, want a refusal after %q\n%s", err, change[0], out)
		}
		if got := o.refs(t); !mapsEqual(got, before) {
			t.Errorf("a refused run moved %v, want %v", got, before)
		}
		testkit.GitIn(t, main, change[1]...)
	}
	if _, out, err := o.run(t, opts); err != nil {
		t.Fatalf("run with the token: %v\n%s", err, out)
	}
}

// A layer added while the run is starting is refused under the lock.
func TestOrderRefusesALayerAddedBeforeTheRebase(t *testing.T) {
	t.Parallel()
	skipShort(t)
	o := newOrdered(t)
	o.mark(t, o.bump, "Before", o.first)
	before := o.refs(t)
	opts := synccmdtest.NoAgents()
	opts.Stack = &synccmd.StackOptions{Autosquash: true}
	opts.Hooks.BeforeRebase = func() {
		testkit.GitIn(t, o.ctx.Repo.MainRoot, "branch", "layer-new", o.second)
	}
	_, out, err := o.run(t, opts)
	if err == nil || !strings.Contains(err.Error()+out, "changed since the reorder was read") {
		t.Fatalf("err %v, want a refusal\n%s", err, out)
	}
	if got := o.refs(t); !mapsEqual(got, before) {
		t.Errorf("a refused run moved %v, want %v", got, before)
	}
}

// The look and the run refuse the same lines in the same words.
func TestOrderLookAndRunRefuseAlike(t *testing.T) {
	t.Parallel()
	skipShort(t)
	for _, tc := range []struct {
		name, onto, why string
		setup           func(t *testing.T, o *ordered)
	}{
		{name: "onto", onto: "main", why: "a reorder folds in place: run without --onto",
			setup: func(t *testing.T, o *ordered) { o.mark(t, o.bump, "Before", o.first) }},
		{name: "a side branch in the span", why: "among the commits the reorder rewrites",
			setup: func(t *testing.T, o *ordered) {
				main := o.ctx.Repo.MainRoot
				testkit.GitIn(t, main, "checkout", "-q", "-b", "side", o.second)
				testkit.GitIn(t, main, "commit", "-q", "--no-verify", "--allow-empty", "-m", "feat: aside")
				testkit.GitIn(t, main, "checkout", "-q", "main")
				o.mark(t, o.bump, "Before", o.first)
			}},
		{name: "a revision for a commit", why: "names no commit",
			setup: func(t *testing.T, o *ordered) { o.mark(t, "layer-b", "Before", o.first) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			o := newOrdered(t)
			tc.setup(t, o)
			before := o.refs(t)

			sopts := synccmd.SyncOptions{NoFetch: true, Onto: tc.onto, Work: ordBranch, Stack: ordLook()}
			j := synccmdtest.OverviewJSONWith(t, o.ctx, sopts)
			if j.Fold == nil || j.Fold.Refusal == nil || !strings.Contains(*j.Fold.Refusal, tc.why) || len(j.Fold.Reorders) != 0 {
				t.Errorf("json fold %+v, want a refusal saying %q", j.Fold, tc.why)
			}
			human, err := o.human(t, synccmd.SyncOptions{Onto: tc.onto})
			if err != nil || !strings.Contains(human, tc.why) || strings.Contains(human, "--expect") {
				t.Errorf("look: err %v, want a refusal saying %q and no run command\n%s", err, tc.why, human)
			}
			opts := synccmdtest.NoAgents()
			opts.Onto = tc.onto
			_, out, err := o.run(t, opts)
			if err == nil || !strings.Contains(err.Error()+out, tc.why) {
				t.Errorf("run: err %v, want a refusal saying %q\n%s", err, tc.why, out)
			}
			if got := o.refs(t); !mapsEqual(got, before) {
				t.Errorf("a refused run moved %v, want %v", got, before)
			}
		})
	}
}

// A list that is not the planned one, here a commit dropped by a step of the
// run, is not proved: nothing is pushed.
func TestOrderPushesNothingItCouldNotProve(t *testing.T) {
	t.Parallel()
	skipShort(t)
	for _, alone := range []bool{false, true} {
		name := "stack"
		if alone {
			name = "alone"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			o := newOrdered(t)
			main := o.ctx.Repo.MainRoot
			bare := filepath.Join(t.TempDir(), "origin.git")
			testkit.GitIn(t, main, "init", "-q", "--bare", bare)
			testkit.GitIn(t, main, "push", "-q", bare, "refs/heads/*:refs/heads/*")
			testkit.GitIn(t, main, "remote", "set-url", "origin", bare)
			testkit.GitIn(t, main, "fetch", "-q", "origin")
			o.mark(t, o.bump, "Before", o.first)
			remote := bareRefs(t, bare)
			// The last check of the run rewrites the line under it.
			hook := filepath.Join(main, ".git", "hooks", "post-rewrite")
			gittest.WriteExecutable(t, hook, "#!/bin/sh\n[ \"$1\" = rebase ] || exit 0\n"+
				"git commit -q --no-verify --allow-empty -m 'feat: slipped in'\n")
			t.Cleanup(func() { _ = os.Remove(hook) })

			opts := synccmdtest.NoAgents()
			opts.Push = syncrun.PushAlways
			opts.Alone = alone
			_, out, err := o.run(t, opts)
			if err == nil || !strings.Contains(err.Error()+out, "does not have the planned order") {
				t.Fatalf("err %v, want the order refused\n%s", err, out)
			}
			if got := bareRefs(t, bare); got != remote {
				t.Errorf("an unproved line was pushed: %s\n%s", got, out)
			}
		})
	}
}

// The case the reorder is for: a fixup folded and not pushed, then a commit
// moved down a layer, then one push of both.
func TestOrderAfterAnUnpushedFoldPushesLater(t *testing.T) {
	t.Parallel()
	skipShort(t)
	o := newOrdered(t)
	main := o.ctx.Repo.MainRoot
	bare := filepath.Join(t.TempDir(), "origin.git")
	testkit.GitIn(t, main, "init", "-q", "--bare", bare)
	testkit.GitIn(t, main, "push", "-q", bare, "refs/heads/*:refs/heads/*")
	testkit.GitIn(t, main, "remote", "set-url", "origin", bare)
	testkit.GitIn(t, main, "fetch", "-q", "origin")
	opts := synccmdtest.NoAgents()
	opts.Push = syncrun.PushNever

	fixup(t, o.path, "b.txt", ordSecond)
	if _, out, err := o.run(t, opts); err != nil {
		t.Fatalf("fold: %v\n%s", err, out)
	}
	bump := testkit.GitOut(t, main, "rev-parse", "layer-b")
	first := testkit.GitOut(t, main, "rev-parse", "layer-a")
	o.mark(t, bump, "Before", first)
	opts.Now = func() time.Time { return time.Unix(0, 200) }
	if _, out, err := o.run(t, opts); err != nil {
		t.Fatalf("reorder: %v\n%s", err, out)
	}
	var human bytes.Buffer
	push := syncfix.PushLaterOptions{}
	push.Push = syncrun.PushAlways
	if err := syncfix.SyncPushLater(o.ctx, ordBranch, push, &human); err != nil {
		t.Fatalf("push: %v\n%s", err, human.String())
	}
	for _, b := range []string{"layer-a", "layer-b", ordBranch} {
		if got, want := refIn(t, bare, b), testkit.GitOut(t, main, "rev-parse", b); got != want {
			t.Errorf("remote %s is at %s, want %s\n%s", b, got, want, human.String())
		}
	}
	if got := o.subjects(t, "layer-a"); !slices.Equal(got, []string{ordBump, ordFirst}) {
		t.Errorf("layer-a is %q", got)
	}
}

// The printed command runs on a line a replay onto trunk would be refused
// for: the reorder is on the line's own base and never meets trunk.
func TestOrderExpectRunsOnALineDivergentFromTrunk(t *testing.T) {
	t.Parallel()
	skipShort(t)
	var first, extra, path string
	ctx, _ := synccmdtest.OpenLine(t, func(main, wtDir string) {
		write := func(rel, content string) { gittest.WriteFile(t, filepath.Join(main, rel), content) }
		commit := func(msg string) string {
			testkit.GitIn(t, main, "add", "-A")
			testkit.GitIn(t, main, "commit", "-q", "--no-verify", "-m", msg)
			return testkit.GitOut(t, main, "rev-parse", "HEAD")
		}
		spec := func(version, paths string) {
			write("spec.json", `{"openapi":"3.1.0","info":{"title":"T","version":"`+version+`"},"tags":[],"paths":`+paths+`,"components":{"schemas":{}}}`)
		}
		spec("1.0.0", `{"/a":{"get":{}}}`)
		write(".wt-sync.yaml", "conflicts:\n  - paths: [spec.json]\n    strategy: openapi\n")
		commit("base")
		testkit.GitIn(t, main, "checkout", "-q", "-b", ordBranch)
		write("b.txt", "b\n")
		first = commit(ordFirst)
		testkit.GitIn(t, main, "branch", "layer-a")
		spec("1.0.2", `{"/a":{"get":{"x":2}}}`)
		commit(ordSecond)
		write("c.txt", "c\n")
		extra = commit(ordBump)
		testkit.GitIn(t, main, "commit", "-q", "--no-verify", "--allow-empty",
			"-m", "order! "+extra, "-m", "Before: "+first)
		testkit.GitIn(t, main, "checkout", "-q", "main")
		spec("1.0.5", `{"/a":{"get":{"x":1}}}`)
		commit("feat: trunk's own")
		testkit.GitIn(t, main, "remote", "add", "origin", main)
		testkit.GitIn(t, main, "fetch", "-q", "origin")
		path = filepath.Join(wtDir, "tmp_order")
		testkit.GitIn(t, main, "worktree", "add", "-q", path, ordBranch)
	})
	var look bytes.Buffer
	if err := synccmd.SyncWorktree(ctx, ordBranch, synccmd.SyncOptions{NoFetch: true, Stack: ordLook()}, &look); err != nil {
		t.Fatalf("look: %v\n%s", err, look.String())
	}
	opts := synccmdtest.NoAgents()
	opts.Stack = &synccmd.StackOptions{Autosquash: true}
	opts.Expect = printedToken(t, look.String())
	if _, out, err := synccmdtest.StackRun(t, ctx, ordBranch, opts); err != nil {
		t.Fatalf("run: %v\n%s", err, out)
	}
	if got := testkit.GitOut(t, ctx.Repo.MainRoot, "log", "-1", "--format=%s", "layer-a"); got != ordFirst {
		t.Errorf("layer-a ends at %q", got)
	}
	if got := testkit.GitOut(t, ctx.Repo.MainRoot, "log", "-1", "--format=%s", "layer-a~1"); got != ordBump {
		t.Errorf("below it is %q, want the moved commit", got)
	}
}

// The commits per-layer steps make between the reordered ones are the run's
// own: the order is proved around them, one per layer.
func TestOrderIsProvedAroundTheCommitsOfLayerSteps(t *testing.T) {
	t.Parallel()
	skipShort(t)
	o := newOrderedWith(t, "defer:\n  - run: git log -1 --format=%s > gen.txt\n"+
		"    paths: ['*.txt']\n    each: layer\n    commit: \"chore: regenerate\"\n")
	o.mark(t, o.bump, "Before", o.first)
	res, human, err := o.run(t, synccmdtest.NoAgents())
	if err != nil {
		t.Fatalf("run: %v\n%s", err, human)
	}
	p := synccmdtest.Participant(t, res, ordBranch)
	if p.Stack == nil || p.Stack.Refusal != nil || !strings.Contains(human, "the line has the planned order") {
		t.Fatalf("the order was not proved\n%s", human)
	}
	got := o.subjects(t, ordBranch)
	var made int
	picks := slices.DeleteFunc(slices.Clone(got), func(s string) bool {
		if s != "chore: regenerate" {
			return false
		}
		made++
		return true
	})
	if want := []string{ordBump, ordFirst, ordSecond, ordTop}; !slices.Equal(picks, want) || made < 2 {
		t.Errorf("the line is %q, want %q with the steps' commits among them\n%s", got, want, human)
	}
}

// A reorder's run with the look's token is assessed in place: a line with no
// layer that a replay onto trunk finds divergent is reordered.
func TestOrderTokenRunOfALayerlessLineDivergentFromTrunk(t *testing.T) {
	t.Parallel()
	skipShort(t)
	ctx := collidingLine(t)
	main := ctx.Repo.MainRoot
	wt, err := kit.LocateBranch(ctx, "tmp/low")
	if err != nil {
		t.Fatal(err)
	}
	testkit.GitIn(t, main, "branch", "-D", "low1")
	testkit.GitIn(t, wt.Path, "reset", "-q", "--hard", "HEAD~1")
	gittest.WriteFile(t, filepath.Join(wt.Path, "c.txt"), "c\n")
	testkit.GitIn(t, wt.Path, "add", "c.txt")
	testkit.GitIn(t, wt.Path, "commit", "-q", "--no-verify", "-m", "feat: c")
	testkit.GitIn(t, wt.Path, "commit", "-q", "--no-verify", "--allow-empty", "-m", "order! feat: c", "-m", "Before: feat: b")

	look := synccmdtest.OverviewJSONWith(t, ctx, synccmd.SyncOptions{NoFetch: true, Work: "tmp/low",
		Stack: &synccmd.StackLook{Work: "tmp/low", Autosquash: true}})
	if look.Token == nil || look.Fold == nil || look.Fold.Refusal != nil {
		t.Fatalf("token %s, fold %+v", jsonString(look.Token), look.Fold)
	}
	opts := synccmdtest.NoAgents()
	opts.Stack = &synccmd.StackOptions{Autosquash: true}
	opts.Expect = *look.Token
	if _, out, err := synccmdtest.StackRun(t, ctx, "tmp/low", opts); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if got := testkit.GitOut(t, main, "log", "--reverse", "--format=%s", "-3", "tmp/low"); got != "feat: c\nfeat: b\nfeat: a" {
		t.Errorf("the line is %q", got)
	}
}
