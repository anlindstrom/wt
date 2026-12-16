package wtsync

import (
	"strings"
	"testing"

	"github.com/anlindstrom/wt/internal/gittest"
)

// A push run is older when a field the fallbacks read in its place is
// missing, and only where they read it: a held layer has no Own, and a
// creation no Seen.
func TestAPushRunIsOlderWhenItLacksAFieldThisBuildWrites(t *testing.T) {
	t.Parallel()
	current := func() PushRun {
		lease := item("s1", "l1", "a1")
		lease.Seen = SeenBranch{Remote: "origin", Branch: "s1", Endpoint: "u"}
		return PushRun{LayersRead: true,
			Items:  []PushRecordItem{lease, item("line", "", "a3")},
			Layers: []PushLayer{{Branch: "s1", Result: MoveMoved, Tip: "a1"}, {Branch: "s2", Result: MoveMoved, Tip: "a2"}, {Branch: "s3", Result: MoveHeld, Tip: "c3"}},
			Left:   []PushLeft{{Branch: "s2", Tip: "a2", Why: NoSafePush + NoRemoteBranchYet, Own: OwnNone}, {Branch: "s3", Tip: "c3", Why: "held: dirty"}}}
	}
	for _, c := range []struct {
		name  string
		edit  func(*PushRun)
		older bool
	}{
		{"current", func(*PushRun) {}, false},
		{"no layers read", func(r *PushRun) { r.LayersRead = false }, true},
		{"a moved layer left out with no own state", func(r *PushRun) { r.Left[0].Own = "" }, true},
		{"a lease with no remote branch seen", func(r *PushRun) { r.Items[0].Seen = SeenBranch{} }, true},
	} {
		run := current()
		c.edit(&run)
		if got := run.Older(); got != c.older {
			t.Errorf("%s: Older() = %v, want %v", c.name, got, c.older)
		}
	}
}

// A record doctor cannot read is a line, not an error; one a newer wt wrote
// is no older wt's, and is not named.
func TestOlderRecordsNamesARecordItCannotRead(t *testing.T) {
	t.Parallel()
	dir := gittest.NewRepo(t, t.TempDir(), "r")
	newer := []byte(`{"format":99,"branch":"tmp/line","epoch":1700000000,"items":[],"steps":[{"step":"./gen.sh"}]}` + "\n")
	for kind, path := range recordFiles(t, dir, t.TempDir()) {
		if kind != "state" {
			placeRecord(t, path, newer)
		}
	}
	broken, err := owedPath(dir, "tmp/other")
	if err != nil {
		t.Fatal(err)
	}
	placeRecord(t, broken, []byte("{"))
	lines, err := OlderRecords(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(lines) != 1 || !strings.HasPrefix(lines[0], broken+": ") || !strings.HasSuffix(lines[0], "; which wt wrote it is not known") {
		t.Errorf("lines %q, want the unreadable %s alone", lines, broken)
	}
}
