package wtsync

import (
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/anlindstrom/wt/internal/gittest"
)

// orderRepo is a stack held on one line: A1 (layer-a), B (layer-b) and F on
// feature-a, over a base on main.
type orderRepo struct {
	t        *testing.T
	dir      string
	A, B, F  string
	subjects map[string]string
}

const (
	orderBump    = "chore: bump version"
	orderFeature = "feat: add endpoint"
)

func newOrderRepo(t *testing.T) *orderRepo {
	t.Helper()
	parent, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	r := &orderRepo{t: t, dir: gittest.NewRepo(t, parent, "repo")}
	gitIn(t, r.dir, "checkout", "-q", "-b", "feature-a")
	r.A = r.commit("feat: first", "a.txt", "a\n")
	gitIn(t, r.dir, "branch", "layer-a")
	r.B = r.commit(orderBump, "v.txt", "2\n")
	gitIn(t, r.dir, "branch", "layer-b")
	r.F = r.commit(orderFeature, "f.txt", "f\n")
	return r
}

func (r *orderRepo) commit(subject, file, content string) string {
	r.t.Helper()
	gittest.WriteFile(r.t, filepath.Join(r.dir, file), content)
	gitIn(r.t, r.dir, "add", "-A")
	gitIn(r.t, r.dir, "commit", "-q", "--no-verify", "-m", subject)
	return gitIn(r.t, r.dir, "rev-parse", "HEAD")
}

func (r *orderRepo) marker(subject, body string) string {
	r.t.Helper()
	gitIn(r.t, r.dir, "commit", "-q", "--no-verify", "--allow-empty", "-m", subject, "-m", body)
	return gitIn(r.t, r.dir, "rev-parse", "HEAD")
}

func (r *orderRepo) move(moved, place, anchor string) string {
	r.t.Helper()
	return r.marker("order! "+moved, place+": "+anchor)
}

func (r *orderRepo) line() Line {
	r.t.Helper()
	line, err := ReadLine(r.dir, "feature-a", "main", nil, nil)
	if err != nil {
		r.t.Fatal(err)
	}
	return line
}

// check reads and checks the line's markers: the result, or why it is
// refused.
func (r *orderRepo) check(ctx ReorderContext) (*Reordered, string) {
	r.t.Helper()
	line := r.line()
	rs, why, err := ReadReorders(r.dir, line)
	if err != nil {
		r.t.Fatal(err)
	}
	if why != "" {
		return nil, why
	}
	got, why, err := CheckReorders(r.dir, line, rs, ctx)
	if err != nil {
		r.t.Fatal(err)
	}
	return got, why
}

func subjectsOf(t *testing.T, dir string, commits []string) []string {
	t.Helper()
	var out []string
	for _, c := range commits {
		out = append(out, gitIn(t, dir, "log", "-1", "--format=%s", c))
	}
	return out
}

func layerCounts(l Line) []int {
	var out []int
	for _, ly := range l.Layers {
		out = append(out, ly.Count)
	}
	return out
}

func TestReorderMovesACommitIntoItsAnchorsLayer(t *testing.T) {
	t.Parallel()
	r := newOrderRepo(t)
	m := r.move(r.F+" "+orderFeature, "Before", orderBump)
	got, why := r.check(ReorderContext{})
	if why != "" {
		t.Fatal(why)
	}
	want := []string{"feat: first", orderFeature, orderBump}
	if s := subjectsOf(t, r.dir, got.Line.Commits); !slices.Equal(s, want) {
		t.Errorf("order %q, want %q", s, want)
	}
	if c := layerCounts(got.Line); !slices.Equal(c, []int{1, 3}) {
		t.Errorf("counts %v, want [1 3]", c)
	}
	if got.Line.Layers[1].Tip != r.B || got.Line.Head != m {
		t.Errorf("old tips not kept: %+v", got.Line)
	}
	if !slices.Equal(got.Span, []string{r.F, r.B}) || got.Prefix != 1 || !slices.Equal(got.Markers, []string{m}) {
		t.Errorf("span %v prefix %d markers %v", got.Span, got.Prefix, got.Markers)
	}
	mv := got.Moves[0]
	if mv.Commit != m || mv.Moved != r.F || mv.Anchor != r.B || mv.Place != PlaceBefore ||
		mv.MovedSubject != orderFeature || mv.AnchorSubject != orderBump || mv.FromLayer != "feature-a" || mv.Layer != "layer-b" {
		t.Errorf("move %+v", mv)
	}
}

func TestReorderMovesOwnershipOnly(t *testing.T) {
	t.Parallel()
	r := newOrderRepo(t)
	// B, layer-b's only commit but one, moves into layer-a without moving.
	gitIn(t, r.dir, "branch", "-f", "layer-b", r.F)
	r.move(r.B, "After", r.A)
	got, why := r.check(ReorderContext{})
	if why != "" {
		t.Fatal(why)
	}
	if c := layerCounts(got.Line); !slices.Equal(c, []int{2, 3}) {
		t.Errorf("counts %v, want [2 3]", c)
	}
	if len(got.Span) != 0 || got.Prefix != 3 {
		t.Errorf("span %v prefix %d, want no commit changed", got.Span, got.Prefix)
	}
}

func TestReorderRefuses(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name  string
		setup func(r *orderRepo)
		ctx   ReorderContext
		want  string
	}{
		{"onto", func(r *orderRepo) { r.move(r.F, "Before", r.B) }, ReorderContext{Onto: true}, "folds in place: run without --onto"},
		{"edit", func(r *orderRepo) { r.move(r.F, "Before", r.B) }, ReorderContext{Edit: true}, "without --edit"},
		{"a fixup on the line", func(r *orderRepo) {
			r.commit("fixup! "+orderBump, "v.txt", "3\n")
			r.move(r.F, "Before", r.B)
		}, ReorderContext{}, "fold the line's fixups and moves first"},
		{"a move! on the line", func(r *orderRepo) {
			r.marker("move! "+orderBump, "Move-From: x")
			r.move(r.F, "Before", r.B)
		}, ReorderContext{}, "fold the line's fixups and moves first"},
		{"a marker with changes", func(r *orderRepo) {
			r.commit("order! "+r.F, "g.txt", "g\n")
		}, ReorderContext{}, "changes nothing itself"},
		{"a marker inside a layer", func(r *orderRepo) {
			r.move(r.B, "After", r.A)
			gitIn(r.t, r.dir, "branch", "-f", "layer-b", "HEAD")
		}, ReorderContext{}, "sits above every layer"},
		{"no place", func(r *orderRepo) { r.marker("order! "+r.F, "no place") }, ReorderContext{}, "needs one Before: or After:"},
		{"a tag", func(r *orderRepo) {
			gitIn(r.t, r.dir, "tag", "v1", r.B)
			r.move(r.F, "Before", "v1")
		}, ReorderContext{}, "names no commit below it"},
		{"a revision", func(r *orderRepo) { r.move(r.F, "Before", "HEAD~1") }, ReorderContext{}, "names no commit below it"},
		{"a short id", func(r *orderRepo) { r.move(r.F[:8], "Before", r.B) }, ReorderContext{}, "names no commit below it"},
		{"a subject's first word", func(r *orderRepo) { r.move("feat:", "Before", r.B) }, ReorderContext{}, "names no commit below it"},
		{"a subject of two commits", func(r *orderRepo) {
			r.commit(orderFeature, "g.txt", "g\n")
			r.move(orderFeature, "Before", r.B)
		}, ReorderContext{}, "names 2 commits"},
		{"a marker as anchor", func(r *orderRepo) {
			m := r.move(r.F, "Before", r.B)
			r.move(r.B, "After", m)
		}, ReorderContext{}, "is an order! commit"},
		{"twice", func(r *orderRepo) {
			r.move(r.F, "Before", r.B)
			r.move(r.F, "After", r.A)
		}, ReorderContext{}, "overlap"},
		{"a no-op", func(r *orderRepo) {
			g := r.commit("feat: more", "g.txt", "g\n")
			r.move(g, "After", r.F)
		}, ReorderContext{}, "changes nothing: it is already there"},
		{"itself", func(r *orderRepo) { r.move(r.F, "After", r.F) }, ReorderContext{}, "its own anchor"},
		{"an emptied source layer", func(r *orderRepo) { r.move(r.B, "Before", r.A) }, ReorderContext{}, "leaves layer-b with no commit of its own"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			r := newOrderRepo(t)
			c.setup(r)
			_, why := r.check(c.ctx)
			if !strings.Contains(why, c.want) {
				t.Errorf("why %q, want it to say %q", why, c.want)
			}
		})
	}
}

func TestReorderRefusesPicksItCannotTellApart(t *testing.T) {
	t.Parallel()
	r := newOrderRepo(t)
	for _, f := range []string{"g.txt", "h.txt"} {
		gittest.WriteFile(t, filepath.Join(r.dir, f), f)
		gitIn(t, r.dir, "add", "-A")
		gitIn(t, r.dir, "commit", "-q", "--no-verify", "--date=2001-01-01T00:00:00Z", "-m", "chore: twin")
	}
	r.move(r.F, "Before", r.B)
	if _, why := r.check(ReorderContext{}); !strings.Contains(why, "share author, date and subject") {
		t.Errorf("why %q", why)
	}
}

func TestReorderTellsAuthorsNamesApart(t *testing.T) {
	t.Parallel()
	r := newOrderRepo(t)
	for _, name := range []string{"One", "Two"} {
		gittest.WriteFile(t, filepath.Join(r.dir, name), name)
		gitIn(t, r.dir, "add", "-A")
		gitIn(t, r.dir, "commit", "-q", "--no-verify", "--date=2001-01-01T00:00:00Z", "--author="+name+" <t@example.com>", "-m", "chore: twin")
	}
	r.move(r.F, "Before", r.B)
	if _, why := r.check(ReorderContext{}); why != "" {
		t.Errorf("refused: %q", why)
	}
}

func TestReorderProvesTheReplay(t *testing.T) {
	t.Parallel()
	t.Run("conflict", func(t *testing.T) {
		t.Parallel()
		r := newOrderRepo(t)
		g := r.commit("feat: bump again", "v.txt", "3\n")
		r.move(g, "Before", r.B)
		if _, why := r.check(ReorderContext{}); !strings.Contains(why, "conflicts in v.txt") {
			t.Errorf("why %q", why)
		}
	})
	t.Run("emptied", func(t *testing.T) {
		t.Parallel()
		r := newOrderRepo(t)
		// F: x a→b, G: b→a, H: a→b. H before G is already there.
		r.commit("x: a", "x.txt", "a\n")
		r.commit("x: b", "x.txt", "b\n")
		g := r.commit("x: back", "x.txt", "a\n")
		h := r.commit("x: again", "x.txt", "b\n")
		r.move(h, "Before", g)
		if _, why := r.check(ReorderContext{}); !strings.Contains(why, "empty") {
			t.Errorf("why %q", why)
		}
	})
}

func TestReorderSpanRefusesForksInBothDirections(t *testing.T) {
	t.Parallel()
	// Line A1 B F G, positions 1 to 4; layer-a at 1.
	for _, c := range []struct {
		name          string
		moved         int
		place         string
		anchor        int
		lo, hi, extra int
	}{
		{"before, down", 4, "Before", 2, 2, 4, 0},
		{"after, down", 4, "After", 2, 3, 4, 0},
		{"before, up", 2, "Before", 4, 2, 3, 0},
		{"after, up", 2, "After", 3, 2, 3, 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			r := newOrderRepo(t)
			gitIn(t, r.dir, "branch", "-D", "layer-b")
			g := r.commit("feat: more", "g.txt", "g\n")
			h := r.commit("feat: last", "h.txt", "h\n")
			commits := []string{r.A, r.B, r.F, g, h}
			m := r.move(commits[c.moved-1], c.place, commits[c.anchor-1])
			commits = append(commits, m)
			for at := 1; at <= len(commits); at++ {
				_, why := r.check(ReorderContext{Sides: []SideBranch{{Branch: "side", Kind: SideForked, Fork: commits[at-1], Count: at}}})
				refused := at >= c.lo && at <= c.hi || at >= 6
				if refused != (why != "") {
					t.Errorf("fork at %d: why %q, refused want %v", at, why, refused)
				}
			}
		})
	}
}

func TestReorderRefusesForksAtOrAboveAMarker(t *testing.T) {
	t.Parallel()
	r := newOrderRepo(t)
	first := r.move(r.F, "Before", r.B)
	tail := r.commit("feat: tail", "g.txt", "g\n")
	top := r.commit("feat: tail two", "h.txt", "h\n")
	second := r.move(top, "Before", tail)
	line := r.line()
	for name, side := range map[string]SideBranch{
		"at a marker":               {Branch: "side", Kind: SideForked, Fork: first, Count: 4},
		"above an interior marker":  {Branch: "side", Kind: SideForked, Fork: tail, Count: 5},
		"child of a marker at HEAD": {Branch: "side", Kind: SideAbove, Fork: second, Count: len(line.Commits)},
	} {
		_, why := r.check(ReorderContext{Sides: []SideBranch{side}})
		if !strings.Contains(why, "side") || !strings.Contains(why, "--no-side-branches") {
			t.Errorf("%s: why %q", name, why)
		}
	}
}

func TestVerifyOrderHoldsTheRebasedLineToThePlan(t *testing.T) {
	t.Parallel()
	r := newOrderRepo(t)
	base := gitIn(t, r.dir, "rev-parse", "main")
	r.move(r.F, "Before", r.B)
	got, why := r.check(ReorderContext{})
	if why != "" {
		t.Fatal(why)
	}
	// rebuilt commits picks onto the base, cherry-picked in order.
	rebuilt := func(picks ...string) string {
		t.Helper()
		gitIn(t, r.dir, "checkout", "-q", "--detach", base)
		for _, p := range picks {
			gitIn(t, r.dir, "cherry-pick", "--allow-empty", p)
		}
		return gitIn(t, r.dir, "rev-parse", "HEAD")
	}
	step := func(subject, file string) string {
		t.Helper()
		gitIn(t, r.dir, "checkout", "-q", "--detach", base)
		return r.commit(subject, file, subject)
	}
	one, two := step("chore: regen", "one.txt"), step("chore: regen two", "two.txt")
	for name, c := range map[string]struct {
		picks []string
		made  []string
		holds bool
	}{
		"as planned":          {[]string{r.A, r.F, r.B}, nil, true},
		"two step commits":    {[]string{r.A, one, r.F, r.B, two}, []string{one, two}, true},
		"swapped":             {[]string{r.A, r.B, r.F}, nil, false},
		"missing tail":        {[]string{r.A, r.F}, nil, false},
		"a commit of no step": {[]string{r.A, r.F, r.B, one}, nil, false},
	} {
		why, err := VerifyOrder(r.dir, base, rebuilt(c.picks...), got.Line, c.made)
		if err != nil {
			t.Fatal(err)
		}
		if (why == "") != c.holds {
			t.Errorf("%s: why %q, holds want %v", name, why, c.holds)
		}
	}
}

// The order stage permutes git's own picks, drops the order! picks and lets
// the layer markers fall at the new boundaries; a list with any other pick,
// or without one it moves, is refused.
func TestTodoEditorReordersPicksAndDropsOrderCommits(t *testing.T) {
	t.Parallel()
	list := "pick aaa1111 one\npick bbb2222 bump\npick ccc3333 feature\npick ddd4444 order! x # empty\n# Rebase\n"
	var b strings.Builder
	todoEditor(&b, todoPlan{order: []string{fullA, fullC, fullB}, markers: []string{fullD},
		stack: stackMarks{prefix: "refs/m/", top: 2, layerOf: map[string]int{fullA: 1, fullC: 2, fullB: 2}}})
	got := runEditor(t, b.String(), list)
	want := "pick aaa1111 one\nupdate-ref refs/m/1\npick ccc3333 feature\npick bbb2222 bump\n# Rebase\nupdate-ref refs/m/2\n"
	if got != want {
		t.Errorf("list:\n%s\nwant:\n%s", got, want)
	}
	for name, other := range map[string]string{
		"a pick of its own": list + "pick eee5555 more\n",
		"a pick gone":       "pick aaa1111 one\npick bbb2222 bump\n",
	} {
		path, cleanup, err := writeScript(b.String())
		if err != nil {
			t.Fatal(err)
		}
		defer cleanup()
		todo := filepath.Join(t.TempDir(), "todo")
		gittest.WriteFile(t, todo, other)
		if err := exec.Command("sh", path, todo).Run(); err == nil {
			t.Errorf("%s: the editor took the list", name)
		}
		if why, err := foldRefusal(t.TempDir(), foldsRefused(path)); err != nil || !strings.Contains(why, "list the reorder planned") {
			t.Errorf("%s: why %q, err %v", name, why, err)
		}
	}
}

func TestPlanLayersMapsASwappedTipAsReordered(t *testing.T) {
	t.Parallel()
	r := newOrderRepo(t)
	// layer-b holds B and F; swapping them leaves F its tip no longer.
	gitIn(t, r.dir, "branch", "-f", "layer-b", r.F)
	r.move(r.F, "Before", r.B)
	got, why := r.check(ReorderContext{})
	if why != "" {
		t.Fatal(why)
	}
	todo := "pick " + r.A + "\npick " + r.F + "\npick " + r.B + "\n"
	plans, err := planLayers(r.dir, 1, got.Line, todo)
	if err != nil {
		t.Fatal(err)
	}
	if p := plans[1]; p.Mapped != MappedReordered || p.After != r.B || p.Subject != orderBump || plans[0].Mapped != MappedTip {
		t.Errorf("plans %+v", plans)
	}
}

func TestReadLineAtReadsTheLineAsTheHeadGivenWouldMakeIt(t *testing.T) {
	t.Parallel()
	r := newOrderRepo(t)
	head := gitIn(t, r.dir, "commit-tree", r.F+"^{tree}", "-p", r.F, "-m", "order! x")
	line, err := ReadLineAt(r.dir, "feature-a", head, "main", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if line.Head != head || line.Subject != "order! x" || len(line.Commits) != 4 || !slices.Equal(layerCounts(line), []int{1, 2}) {
		t.Errorf("line %+v", line)
	}
}

// reorderRequest declares yaml on trunk, reads and checks the line's order!
// commits, and returns the request a run makes of the result.
func (r *orderRepo) reorderRequest(yaml string) (*Config, Request, *Reordered) {
	r.t.Helper()
	gitIn(r.t, r.dir, "checkout", "-q", "main")
	r.commit("chore: declare", ".wt-sync.yaml", yaml)
	gitIn(r.t, r.dir, "checkout", "-q", "feature-a")
	got, why := r.check(ReorderContext{})
	if why != "" {
		r.t.Fatal(why)
	}
	cfg, err := LoadFromRef(r.dir, "main")
	if err != nil {
		r.t.Fatal(err)
	}
	return cfg, Request{Path: r.dir, Branch: "feature-a", Trunk: "main", Onto: got.Line.Base, Epoch: 5, EachCommit: EachTargets,
		Stack: &StackRequest{Line: got.Line, Autosquash: true, Reorder: got}}, got
}

const orderSteps = "each_commit:\n  - run: 'true'\n    paths: [f.txt, v.txt]\n" +
	"defer:\n  - run: 'true'\n    each: layer\n"

func TestReorderRunRebasesThePlannedLine(t *testing.T) {
	t.Parallel()
	r := newOrderRepo(t)
	m := r.move(r.F, "Before", r.B)
	cfg, req, got := r.reorderRequest(orderSteps)
	due, stops, err := RewriteDue(r.dir, cfg, req, nil)
	if err != nil {
		t.Fatal(err)
	}
	var checked []string
	for _, s := range stops {
		if !s.Unchanged {
			checked = append(checked, s.Commit.SHA)
		}
	}
	if !slices.Equal(checked, []string{r.F, r.B}) || len(due.Deferred) != 1 {
		t.Errorf("checks due %v, steps %v", checked, due.Deferred)
	}
	var log strings.Builder
	res, err := Rebase(r.dir, cfg, req, &log)
	if err != nil || res.Left != nil || res.Restored {
		t.Fatalf("%v %+v\n%s", err, res, log.String())
	}
	if s := subjectsOf(t, r.dir, strings.Fields(gitIn(t, r.dir, "rev-list", "--reverse", got.Line.Base+"..HEAD"))); !slices.Equal(s, []string{"feat: first", orderFeature, orderBump}) {
		t.Errorf("line %q", s)
	}
	tips, err := CheckLayers(r.dir, res.NewTip, got.Line.Base, res.Layers)
	if err != nil {
		t.Fatal(err)
	}
	if tips[0].New != r.A || tips[1].New != res.NewTip || tips[1].Mapped != MappedTip {
		t.Errorf("tips %+v", tips)
	}
	// Two layers and no tail: layer-b ends the line.
	if res.Checked != 2 || len(res.LayerSteps) != 2 {
		t.Errorf("checked %d, layer steps %+v", res.Checked, res.LayerSteps)
	}
	for _, d := range res.Emptied {
		if d.Commit == m {
			t.Errorf("the order! commit is reported as emptied")
		}
	}
	why, err := VerifyOrder(r.dir, got.Line.Base, res.NewTip, got.Line, nil)
	if err != nil || why != "" {
		t.Errorf("order proof: %q %v", why, err)
	}
}

func TestReorderOwnershipOnlyMoveOwesTheReceivingLayersStep(t *testing.T) {
	t.Parallel()
	r := newOrderRepo(t)
	gitIn(t, r.dir, "branch", "-f", "layer-b", r.F)
	r.move(r.B, "After", r.A)
	cfg, req, _ := r.reorderRequest("defer:\n  - run: 'true'\n    each: layer\n    paths: [v.txt]\n    needs: [docker]\n")
	due, _, err := RewriteDue(r.dir, cfg, req, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(due.Deferred) != 1 {
		t.Errorf("due %+v, want layer-a's step: it ends at another commit", due)
	}
}

func TestReorderKeepsAnInteriorCommitCheckedAfterAStepFolds(t *testing.T) {
	t.Parallel()
	r := newOrderRepo(t)
	gitIn(t, r.dir, "branch", "-D", "layer-b")
	g := r.commit("feat: more", "g.txt", "g\n")
	h := r.commit("feat: last", "h.txt", "h\n")
	gitIn(t, r.dir, "branch", "layer-b")
	r.move(h, "Before", g)
	// The check fails only on h's commit once the step's output is under it.
	cfg, req, _ := r.reorderRequest("each_commit:\n  - run: test ! -f h.txt || test -f g.txt || ! grep -q regen v.txt\n    paths: [h.txt, v.txt]\n" +
		"defer:\n  - run: echo regen >> v.txt\n    each: layer\n    paths: [v.txt]\n    fold: owner\n")
	var log strings.Builder
	res, err := Rebase(r.dir, cfg, req, &log)
	if err != nil {
		t.Fatalf("%v\n%s", err, log.String())
	}
	if !slices.ContainsFunc(res.LayerSteps, func(s LayerStep) bool { return strings.Contains(s.Why, "failed at the folded") }) {
		t.Errorf("layer steps %+v\n%s", res.LayerSteps, log.String())
	}
}
