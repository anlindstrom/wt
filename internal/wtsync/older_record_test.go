package wtsync

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/anlindstrom/wt/internal/gittest"
)

// A push run is an older wt's when a field v0.21.0 added is missing, and only
// where one is written: a held layer has no Own, and a creation no Seen.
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
		if got := run.older(); got != c.older {
			t.Errorf("%s: older() = %v, want %v", c.name, got, c.older)
		}
	}
}

// Every reader refuses a record as a wt from before formats were kept wrote it,
// names the file, the last release that reads it and what that does with it, and
// no write of this build touches it.
func TestARecordOfAnOlderWtIsRefusedByNameAndKept(t *testing.T) {
	t.Parallel()
	dir := gittest.NewRepo(t, t.TempDir(), "r")
	gitDir := t.TempDir()
	files, old := recordFiles(t, dir, gitDir), map[string][]byte{}
	// The stack's run is the last of its line, so undo reaches it.
	gitIn(t, dir, "worktree", "add", "-q", "-b", "tmp/line", filepath.Join(t.TempDir(), "line"))
	gitIn(t, dir, "update-ref", SafetyRef("tmp/line", 1700000000), "HEAD")
	for kind, path := range files {
		b, err := os.ReadFile(filepath.Join("testdata", "format0-"+kind+".json"))
		if err != nil {
			t.Fatal(err)
		}
		if kind == "push" {
			// Its one run is whole but for the field.
			b = bytes.Replace(b, []byte(`"layersRead": true,`), nil, 1)
		}
		placeRecord(t, path, b)
		old[kind] = b
	}
	refused := func(kind string, err error, way string) {
		t.Helper()
		var oe *OlderError
		if !errors.As(err, &oe) || oe.File != files[kind] {
			t.Fatalf("%s: %v, want %s refused", kind, err, files[kind])
		}
		for _, want := range []string{files[kind], "with wt v0.26.0", way} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("%s: %q lacks %q", kind, err, want)
			}
		}
	}
	for kind, way := range map[string]string{"state": "wt sync undo --force ", "stack": "wt sync undo ", "owed": "wt sync steps tmp/line", "push": "--stack --forget"} {
		_, err := readRecord(dir, gitDir, kind)
		refused(kind, err, way)
	}
	if err := MarkOwedCleared(dir, "tmp/line", 1700000000, 1700000001); err == nil {
		t.Error("MarkOwedCleared rewrote an older record")
	}
	if _, err := AddPushRun(dir, &PushRecord{Branch: "tmp/line", Epoch: 1700000002, LayersRead: true}); err == nil {
		t.Error("AddPushRun wrote over an older record")
	}
	if err := ForgetPushRecordOfRun(dir, 1700000000); err != nil {
		t.Fatal(err)
	}
	if err := ForgetStack(dir, 1700000000); err == nil {
		t.Error("ForgetStack dropped an older record")
	}
	for kind, path := range files {
		if b, err := os.ReadFile(path); err != nil || !bytes.Equal(b, old[kind]) {
			t.Errorf("the older %s record was changed: %s %v", kind, b, err)
		}
	}
}

// A record of today's format may hold a run an older wt wrote: a wt up to v0.26.0
// added its own run to one. A record from before formats that lacks nothing reads.
func TestAPushRecordIsReadByItsRunsNotItsFormat(t *testing.T) {
	t.Parallel()
	dir := gittest.NewRepo(t, t.TempDir(), "r")
	path := recordFiles(t, dir, "")["push"]
	whole := `"epoch":2,"items":[{"branch":"tmp/line","new":"b2"}],"layersRead":true`
	for record, refused := range map[string]bool{
		`{"format":1,"branch":"tmp/line",` + whole + `}`: false,
		`{"branch":"tmp/line",` + whole + `}`:            false,
		`{"format":1,"branch":"tmp/line",` + whole + `,"earlier":[{"epoch":1,"items":[{"branch":"tmp/line","new":"b1"}]}]}`:     true,
		`{"format":1,"branch":"tmp/line",` + whole + `,"earlier":[{"layersRead":true,"epoch":1,"items":[{"lease":"c0ffee"}]}]}`: true,
	} {
		placeRecord(t, path, []byte(record))
		var oe *OlderError
		if _, _, err := ReadPushRecord(dir, "tmp/line"); errors.As(err, &oe) != refused || !refused && err != nil {
			t.Errorf("%s: %v, want refused %v", record, err, refused)
		}
	}
}

// A rebase an older wt stopped keeps where its layers start in a file of its own,
// and is refused before any of it is read as today's.
func TestARebaseAnOlderWtStoppedIsRefused(t *testing.T) {
	t.Parallel()
	d, sequencer := resumingDriver(t)
	path := filepath.Join(sequencer, "wt-sync-layer-start")
	placeRecord(t, path, []byte("2 aaa\n3 bbb\n"))
	_, atStart := d.layerStart(2)
	for name, err := range map[string]error{"where a layer starts": atStart, "the layer state": d.resumeLayersInRebase()} {
		var oe *OlderError
		if !errors.As(err, &oe) || filepath.Base(oe.File) != filepath.Base(path) || !strings.Contains(err.Error(), "wt sync resume "+d.req.Path+" or wt sync undo "+d.req.Path+" takes its rebase, and git -C "+d.req.Path+" rebase --abort") {
			t.Errorf("%s: %v, want the rebase refused", name, err)
		}
	}
}

// Doctor names what no command takes: an older record with its way out, or its
// file where no worktree has its branch, and a damaged one. A newer wt's is not.
func TestUnreadRecordsNamesOlderAndDamagedRecords(t *testing.T) {
	t.Parallel()
	dir := gittest.NewRepo(t, t.TempDir(), "r")
	place := func(branch, record string) string {
		t.Helper()
		path, err := owedPath(dir, branch)
		if err != nil {
			t.Fatal(err)
		}
		placeRecord(t, path, []byte(record))
		return path
	}
	place("tmp/newer", `{"format":99,"branch":"tmp/newer"}`)
	place("tmp/current", `{"format":1,"branch":"tmp/current"}`)
	damaged, here, gone := place("tmp/damaged", "{"), place("tmp/here", `{"branch":"tmp/here"}`), place("tmp/gone", `{"branch":"tmp/gone"}`)
	wt := filepath.Join(t.TempDir(), "here")
	gitIn(t, dir, "worktree", "add", "-q", "-b", "tmp/here", wt)
	gitDir, err := GitDir(wt)
	if err != nil {
		t.Fatal(err)
	}
	dirs := make([]WorktreeDir, 2)
	dirs[0].Branch, dirs[0].Path, dirs[0].Err = "tmp/away", wt+"-away", errors.New("not there")
	dirs[1].Branch, dirs[1].Path, dirs[1].GitDir = "tmp/here", wt, gitDir
	lines, err := UnreadRecords(dir, dirs)
	if err != nil {
		t.Fatal(err)
	}
	all := strings.Join(lines, "\n")
	if len(lines) != 4 {
		t.Errorf("%d lines, want the worktree not read, the damaged and the two older records:\n%s", len(lines), all)
	}
	// A run that would move the branch says what doctor does.
	for _, branch := range []string{"tmp/here", "tmp/gone"} {
		layer := RefuseOlderBeside(dir, Line{Layers: []LineLayer{{Branch: branch}}}, nil)
		side := RefuseOlderBeside(dir, Line{}, []SideBranch{{Branch: branch}})
		for _, err := range []error{layer, side} {
			if err == nil || !strings.Contains("\n"+all+"\n", "\n"+strings.TrimPrefix(err.Error(), "the run would move "+branch+": ")+"\n") {
				t.Errorf("%s: %v, want a line of\n%s", branch, err, all)
			}
		}
		if err := RefuseOlderBeside(dir, Line{}, []SideBranch{{Branch: branch, Left: "held"}}); err != nil {
			t.Errorf("a side branch the run leaves: %v", err)
		}
	}
	for _, want := range []string{
		"tmp/away: not there; its records are not read",
		"which wt wrote it is not known", damaged,
		here + " is from a wt before v0.21.0, which this one does not read: with wt v0.26.0, the last one that does, wt sync steps tmp/here runs",
		"no worktree has tmp/gone checked out for a command to reach it: rm " + ShellArg(gone) + " drops it",
	} {
		if !strings.Contains(all, want) {
			t.Errorf("lacks %q:\n%s", want, all)
		}
	}
}

// A push record is offered for the push while every run of it kept the line's
// layers, and an owed one that knows no range for every step.
func TestAnOlderRecordsWayOutFitsWhatItHolds(t *testing.T) {
	t.Parallel()
	dir := gittest.NewRepo(t, t.TempDir(), "r")
	files := recordFiles(t, dir, t.TempDir())
	placeRecord(t, files["push"], []byte(`{"branch":"tmp/line","epoch":1,"layersRead":true,"items":[{"branch":"s1","lease":"c0ffee"}]}`))
	if _, _, err := ReadPushRecord(dir, "tmp/line"); err == nil || !strings.Contains(err.Error(), "wt sync push tmp/line --stack pushes it, or wt sync push tmp/line --stack --forget drops it") {
		t.Errorf("push: %v", err)
	}
	placeRecord(t, files["owed"], []byte(`{"branch":"tmp/line","epoch":1,"steps":[],"unfinished":true}`))
	if _, err := ReadOwed(dir, "tmp/line"); err == nil || !strings.Contains(err.Error(), "check the branch, then wt sync steps tmp/line --all") {
		t.Errorf("owed: %v", err)
	}
}
