package main

import (
	"encoding/json"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/anlindstrom/wt/internal/gittest"

	"github.com/anlindstrom/wt/internal/commands/synccmd"
	"github.com/anlindstrom/wt/internal/commands/synccmd/synccmdtest"
	"github.com/anlindstrom/wt/internal/commands/testkit"
	"github.com/anlindstrom/wt/internal/wtsync"
)

// subjectsAbove is the subjects of the n top commits of the line, oldest first.
func subjectsAbove(t *testing.T, l *synccmdtest.Layerless, n string) []string {
	t.Helper()
	return strings.Split(testkit.GitOut(t, l.Main, "log", "--reverse", "--format=%s", "-"+n, work), "\n")
}

// plannedLine is the line of an unfixed Layerless with "feat: filler 9" moved
// before "feat: parse".
var plannedLine = []string{"feat: filler 9", "feat: parse", "feat: retry", "feat: filler 1", "feat: filler 2",
	"feat: filler 3", "feat: filler 4", "feat: filler 5", "feat: filler 6", "feat: filler 7", "feat: filler 8"}

// markOrder writes the marker of plannedLine by hand.
func markOrder(t *testing.T, l *synccmdtest.Layerless) {
	t.Helper()
	testkit.GitIn(t, l.Path, "commit", "-q", "--no-verify", "--allow-empty",
		"-m", "order! feat: filler 9", "-m", "Before: feat: parse")
}

func TestLayerlessOrderWritesTheMarker(t *testing.T) {
	// In its own process: runs wt in this process, from a directory it changes to.
	if gittest.OwnProcess(t) {
		return
	}
	l := layerless(t, "", false)
	old := tip(t, l, work)
	out, err := wtRun("sync", "order", work, "feat: filler 9", "--before", "feat: parse")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	subject := testkit.GitOut(t, l.Main, "log", "-1", "--format=%s", work)
	if !strings.HasPrefix(subject, "order! ") || tip(t, l, work+"~1") != old {
		t.Errorf("the top is %q\n%s", subject, out)
	}
}

// The writer writes no marker the run of a line with no layer would refuse,
// the line as it is once the marker is on it.
func TestLayerlessOrderWritesNoMarkerTheRunRefuses(t *testing.T) {
	// In its own process: runs wt in this process, from a directory it changes to.
	if gittest.OwnProcess(t) {
		return
	}
	const owner = "defer:\n  - run: 'true'\n    fold: owner\n    paths: [parse.txt]\n"
	for name, c := range map[string]struct {
		yaml, subject, layer, why string
		fixups                    bool
	}{
		// The branch at the old tip is a layer once the marker is on top.
		"a layer at the tip": {yaml: owner, layer: work, why: "has fold: owner without each: layer"},
		"fixups":             {fixups: true, why: "fold the line's fixups and moves first"},
		"a move":             {subject: "move! feat: x", why: "a move! commit is on the line of " + work + ", and an order! commit is not folded beside it"},
	} {
		t.Run(name, func(t *testing.T) {
			l := layerless(t, c.yaml, c.fixups)
			if c.subject != "" {
				testkit.GitIn(t, l.Path, "commit", "-q", "--no-verify", "--allow-empty", "-m", c.subject)
			}
			if c.layer != "" {
				testkit.GitIn(t, l.Main, "branch", "layer-a", c.layer)
			}
			before := snapshot(t, l)
			out, err := wtRun("sync", "order", work, "feat: filler 9", "--before", "feat: parse")
			if err == nil || !strings.Contains(out, c.why) {
				t.Errorf("%v\n%s", err, out)
			}
			if got := snapshot(t, l); got != before {
				t.Errorf("a refused order wrote:\n%s\nwas\n%s", got, before)
			}
		})
	}
}

// The looks and the printed command agree on the reorder, in place on the
// line's own base where a replay onto trunk would conflict, and the token
// refuses a line that has gained a layer.
func TestLayerlessOrderLookAndRunHoldTheToken(t *testing.T) {
	// In its own process: runs wt in this process, from a directory it changes to.
	if gittest.OwnProcess(t) {
		return
	}
	l := layerless(t, "", false)
	markOrder(t, l)
	testkit.WriteFile(t, l.Main, "parse.txt", "trunk's own\n")
	testkit.GitIn(t, l.Main, "add", "parse.txt")
	testkit.GitIn(t, l.Main, "commit", "-q", "--no-verify", "-m", "feat: trunk takes parse.txt")
	testkit.GitIn(t, l.Main, "fetch", "-q", "origin")
	base := tip(t, l, work+"~12")
	old := tip(t, l, work)

	human, err := wtRun("sync", work, "--stack", "--autosquash")
	if err != nil || !strings.Contains(human, "1 reorder in place on the line's own base") {
		t.Fatalf("%v\n%s", err, human)
	}
	out, err := runStreams("sync", work, "--stack", "--autosquash", "--json")
	var o synccmd.SyncOverview
	if uerr := json.Unmarshal([]byte(out), &o); err != nil || uerr != nil {
		t.Fatalf("%v %v\n%s", err, uerr, out)
	}
	testkit.ValidateJSON(t, "sync", []byte(out))
	if o.Fold == nil || o.Fold.Refusal != nil || len(o.Fold.Reorders) != 1 || o.Token == nil ||
		!strings.Contains(human, "--expect "+*o.Token) {
		t.Fatalf("--json:\n%s\nthe look:\n%s", out, human)
	}
	moved, anchor := tip(t, l, work+"~1"), tip(t, l, work+"~11")
	if r := o.Fold.Reorders[0]; r.Moved != moved || r.Anchor != anchor || r.Place != wtsync.PlaceBefore ||
		r.FromLayer != work || r.Layer != work {
		t.Errorf("--json reorder %+v", r)
	}
	if promised := regexp.MustCompile(moved[:7] + ` feat: filler 9 +↓ before ` + anchor[:7] + ` feat: parse`); !promised.MatchString(human) {
		t.Errorf("the look does not promise the move:\n%s", human)
	}

	testkit.GitIn(t, l.Main, "branch", "layer-a", work+"~5")
	run, code := runPrinted(t, l.Main, human, "--no-push --yes")
	if code == 0 || !strings.Contains(run, "the look changed since it was read") ||
		tip(t, l, work) != old || tip(t, l, "layer-a") != tip(t, l, work+"~5") {
		t.Errorf("with a layer added: exit %d\n%s", code, run)
	}
	testkit.GitIn(t, l.Main, "branch", "-D", "layer-a")

	run, code = runPrinted(t, l.Main, human, "--no-push --yes")
	if code != 0 || !strings.Contains(run, "the line has the planned order") {
		t.Fatalf("exit %d\n%s", code, run)
	}
	if got := subjectsAbove(t, l, "11"); !slices.Equal(got, plannedLine) || tip(t, l, work+"~11") != base {
		t.Errorf("the line is %q on %s\n%s", got, tip(t, l, work+"~11"), run)
	}
}

// A line with an order! commit and a fixup or move! is refused for the same
// reason by the looks and the run, whatever else is wrong with the other.
func TestLayerlessOrderRefusesAMixedLine(t *testing.T) {
	// In its own process: runs wt in this process, from a directory it changes to.
	if gittest.OwnProcess(t) {
		return
	}
	const mixed = "fold the line's fixups and moves first"
	for name, c := range map[string]struct {
		subject, why string
		fixups       bool
	}{
		"fixups":                 {fixups: true, why: mixed},
		"a fixup naming nothing": {subject: "fixup! no such commit", why: mixed},
		"a move":                 {subject: "move! feat: x", why: "drop the move! commit to reorder"},
	} {
		t.Run(name, func(t *testing.T) {
			l := layerless(t, "", c.fixups)
			if c.subject != "" {
				testkit.GitIn(t, l.Path, "commit", "-q", "--no-verify", "--allow-empty", "-m", c.subject)
			}
			markOrder(t, l)
			refusedAlike(t, l, c.why)
		})
	}
}

// A reorder stopped at a check resumes to the planned order, and undo puts
// the line back.
func TestLayerlessOrderResumeAndUndo(t *testing.T) {
	// In its own process: runs wt in this process, from a directory it changes to.
	if gittest.OwnProcess(t) {
		return
	}
	fail := filepath.Join(t.TempDir(), "fail")
	l := layerless(t, "each_commit:\n  - run: |\n      if [ -f '"+fail+"' ] && [ \"$(git log -1 --format=%s)\" = 'feat: parse' ]; then rm '"+fail+"'; exit 1; fi\n", false)
	markOrder(t, l)
	testkit.WriteFile(t, filepath.Dir(fail), "fail", "once\n")
	old, _ := handedOver(t, l, "--no-push")
	stdout, stderr, code := split(t, l.Main, t.TempDir(), "sync", "resume", work)
	if code != 0 || !strings.Contains(stdout+stderr, "the line has the planned order") {
		t.Fatalf("resume: exit %d\n%s%s", code, stdout, stderr)
	}
	if got := subjectsAbove(t, l, "11"); !slices.Equal(got, plannedLine) {
		t.Errorf("the line is %q", got)
	}
	undoAlone(t, l, old)
}

func TestLayerlessOrderPush(t *testing.T) {
	// In its own process: runs wt in this process, from a directory it changes to.
	if gittest.OwnProcess(t) {
		return
	}
	l := layerless(t, "", false)
	bare := l.BareOrigin(t, true)
	markOrder(t, l)
	if out, err := wtRun("sync", "rebase", work, "--stack", "--autosquash", "--no-push", "--yes"); err != nil {
		t.Fatal(out)
	}
	if out, err := wtRun("sync", "push", work, "--stack", "--yes"); err != nil {
		t.Fatal(out)
	}
	if got := testkit.GitOut(t, bare, "rev-parse", work); got != tip(t, l, work) || !slices.Equal(subjectsAbove(t, l, "11"), plannedLine) {
		t.Errorf("origin is at %s", got)
	}
}
