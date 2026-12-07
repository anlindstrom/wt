package wtsync

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/anlindstrom/wt/internal/git"
	"github.com/anlindstrom/wt/internal/gittest"
)

// signatureLine is the case of #279: "feat: extra arg" changes make(x) to
// make(x, extra); the later "test: setup two" edits setup's call, the line
// above one test's make(x), and, with three, adds a test that calls
// make(x); the fixup of the first, written at the top, updates every call.
func signatureLine(t *testing.T, three bool) (string, []string, map[string]string) {
	t.Helper()
	return foldPreviewLine(t, [][]string{
		{"base", "Foo.java", gittest.Foo(false), "FooTest.java", gittest.FooTest("1", "make(x)", false)},
		{"feat: extra arg", "Foo.java", gittest.Foo(true)},
		{"test: setup two", "FooTest.java", gittest.FooTest("1, 2", "make(x)", three)},
		{"fixup! feat: extra arg", "FooTest.java", gittest.FooTest("1, 2", "make(x, extra)", three)},
	})
}

// gapAt is the gap of path:lines among gaps.
func gapAt(t *testing.T, gaps []ContextGap, lines string) ContextGap {
	t.Helper()
	for _, g := range gaps {
		if g.Lines == lines {
			return g
		}
	}
	t.Fatalf("no gap at %s in %+v", lines, gaps)
	return ContextGap{}
}

// One fixup, two hunks that lack their context behind the commit they fix:
// one() changes a call the target has, below a line only the later commit
// edits (context only), and three() a call only the later commit adds,
// though the same call is elsewhere in the target's file (needs the later
// commit). Each says so, with its way out, and the plan's section holds for
// both.
func TestContextGapsTellContextOnlyFromAChangeTheLaterCommitAdds(t *testing.T) {
	t.Parallel()
	dir, commits, sha := signatureLine(t, true)
	gaps, _, err := ContextGaps(dir, commits, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(gaps) != 2 {
		t.Fatalf("gaps %+v, want one() and three()", gaps)
	}
	target, later := git.ShortID(sha["feat: extra arg"], 7), git.ShortID(sha["test: setup two"], 7)
	fixup := git.ShortID(sha["fixup! feat: extra arg"], 7)
	only, needs := gapAt(t, gaps, "4"), gapAt(t, gaps, "28")
	if only.Change != GapContextOnly || needs.Change != GapNeedsLater {
		t.Errorf("one() %q, three() %q; want context-only and needs-later", only.Change, needs.Change)
	}
	for _, g := range gaps {
		if g.Needs != sha["test: setup two"] {
			t.Errorf("gap %s needs %s, want test: setup two", g.Lines, g.NeedsSubject)
		}
	}
	wantOnly := `fixup moved ahead of its context: FooTest.java:4 takes only its context from ` + later +
		` "test: setup two", which comes later on the line; the lines it changes are at ` + target + ` as the line stands`
	if got := only.Line(); got != wantOnly {
		t.Errorf("context-only line %q, want %q", got, wantOnly)
	}
	wantOnlyWay := "a resolution holds: keep the fixup's lines on " + target + "'s context (the lines around them as " + target +
		" has them), git add it, then wt sync resume tmp/line; or wt sync undo tmp/line, then move that hunk of " + fixup +
		" into a fixup of " + later + " (stage it, then wt sync fixup " + sha["test: setup two"] + ") and run again, which leaves " +
		target + " without it"
	if got := only.Retarget("tmp/line"); got != wantOnlyWay {
		t.Errorf("context-only way out %q, want %q", got, wantOnlyWay)
	}
	wantNeeds := `fixup moved ahead of its context: FooTest.java:28 needs ` + later + ` "test: setup two", which comes later on the line`
	wantNeedsWay := "not a resolution: wt sync undo tmp/line, then move that hunk of " + fixup + " into a fixup of " + later +
		" (stage it, then wt sync fixup " + sha["test: setup two"] + ") and run again"
	if got := needs.Line(); got != wantNeeds {
		t.Errorf("needs-later line %q, want %q", got, wantNeeds)
	}
	if got := needs.Retarget("tmp/line"); got != wantNeedsWay {
		t.Errorf("needs-later way out %q, want %q", got, wantNeedsWay)
	}

	plan, err := RenderPlan(PlanInput{MainRoot: dir, Work: "tmp/line", Base: commits[0], Trunk: "HEAD",
		Handover: Handover{Index: 1, Total: 1, Commit: only.Fixup, Context: gaps}})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"## a fixup moved ahead of its context — see each hunk\n",
		"Each hunk below says whether a resolution here can keep it.", wantOnly + "\n    " + wantOnlyWay, wantNeeds + "\n    " + wantNeedsWay} {
		if !strings.Contains(plan, want) {
			t.Errorf("plan lacks %q:\n%s", want, plan)
		}
	}
	for _, not := range []string{"has nowhere to put those hunks", "context — undo and retarget, not a resolution"} {
		if strings.Contains(plan, not) {
			t.Errorf("plan says %q of a stop with a hunk a resolution keeps:\n%s", not, plan)
		}
	}
}

// The issue's case alone: one hunk, context only, read from the tree the
// fold stops on, which agrees with the line's.
func TestContextGapsCallTheIssuesHunkContextOnly(t *testing.T) {
	t.Parallel()
	dir, commits, sha := signatureLine(t, false)
	a, err := AnalyseFixups(dir, commits, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(a.Gaps) != 1 || a.Gaps[0].Change != GapContextOnly || a.Gaps[0].Lines != "4" {
		t.Fatalf("gaps %+v, want FooTest.java:4 context only", a.Gaps)
	}
	if stop := realFold(t, dir, commits); stop != sha["fixup! feat: extra arg"] {
		t.Errorf("the fold stopped at %q, want the fixup", stop)
	}
}

// A hunk whose lines the later commit's file has twice cannot be placed: wt
// does not say which of its kinds it is, and its way out says so without
// calling a resolution none.
func TestContextGapsAreUnsureOfAHunkTheyCannotPlace(t *testing.T) {
	t.Parallel()
	block := "p\nq\nr\nk\ns\nt\nu\n"
	dir, commits, sha := foldPreviewLine(t, [][]string{
		{"base", "y.txt", "a\n"},
		{"feat: a", "x.txt", "x\n"},
		{"feat: b", "y.txt", block + block},
		{"fixup! feat: a", "y.txt", block + strings.Replace(block, "k", "K", 1)},
	})
	gaps, _, err := ContextGaps(dir, commits, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(gaps) != 1 || gaps[0].Change != GapUnsure {
		t.Fatalf("gaps %+v, want y.txt unsure", gaps)
	}
	way := gaps[0].Retarget("tmp/line")
	target := git.ShortID(sha["feat: a"], 7)
	hedge := "wt cannot tell whether a resolution holds: one that keeps the fixup's lines on " + target + "'s context may; or wt sync undo tmp/line, then move"
	if !strings.HasPrefix(way, hedge) || strings.Contains(way, "not a resolution") {
		t.Errorf("unsure way out %q, want it to start %q", way, hedge)
	}
	plan, err := RenderPlan(PlanInput{MainRoot: dir, Work: "tmp/line", Base: commits[0], Trunk: "HEAD",
		Handover: Handover{Index: 1, Total: 1, Commit: gaps[0].Fixup, Context: gaps}})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(plan, hedge) || strings.Contains(plan, "not a resolution") {
		t.Errorf("plan lacks the hedge, or calls a resolution none:\n%s", plan)
	}
}

// A stop an older wt recorded has no change on its gaps: it reads as
// unsure, and the plan hedges.
func TestAGapAnOlderWtRecordedReadsAsUnsure(t *testing.T) {
	t.Parallel()
	var h Handover
	old := `{"index":1,"total":1,"commit":"f00","context":[{"fixup":"f00","fixupSubject":"fixup! feat: a","target":"a00","targetSubject":"feat: a",` +
		`"path":"y.txt","lines":"3","needs":"b00","needsSubject":"feat: b"}]}`
	if err := json.Unmarshal([]byte(old), &h); err != nil {
		t.Fatal(err)
	}
	if len(h.Context) != 1 || h.Context[0].Kind() != GapUnsure {
		t.Fatalf("context %+v, want one gap reading as unsure", h.Context)
	}
	if way := h.Context[0].Retarget("tmp/line"); !strings.HasPrefix(way, "wt cannot tell whether a resolution holds") {
		t.Errorf("way out %q, want the hedge", way)
	}
}

// A context-only hunk whose later commit is in doubt still offers the
// resolution; only the retarget is withheld.
func TestAContextOnlyGapOffersTheResolutionWithoutARetarget(t *testing.T) {
	t.Parallel()
	g := ContextGap{Fixup: "f00", Target: "a00", Needs: "b00", Path: "y.txt", Lines: "3", Change: GapContextOnly,
		Doubt: "the commit it needs is a fixup, which a retarget cannot name"}
	want := "a resolution holds: keep the fixup's lines on a00's context (the lines around them as a00 has them), git add it, " +
		"then wt sync resume tmp/line; or wt sync undo tmp/line puts everything back; no retarget is offered: " + g.Doubt
	if got := g.Retarget("tmp/line"); got != want {
		t.Errorf("way out %q, want %q", got, want)
	}
}

// A target whose copy of the file git diffs as binary shows no line of it as
// added or kept, so wt cannot tell what the later commit is needed for.
func TestContextGapsAreUnsureWhereTheTargetsFileIsBinary(t *testing.T) {
	t.Parallel()
	dir, commits, _ := foldPreviewLine(t, [][]string{
		{"base", "y.txt", "a\x00\n"},
		{"feat: a", "x.txt", "x\n"},
		{"feat: b", "y.txt", "p\nq\nr\nk\ns\nt\nu\n"},
		{"fixup! feat: a", "y.txt", "p\nq\nr\nK\ns\nt\nu\n"},
	})
	gaps, _, err := ContextGaps(dir, commits, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(gaps) != 1 || gaps[0].Change != GapUnsure {
		t.Fatalf("gaps %+v, want y.txt unsure", gaps)
	}
}
