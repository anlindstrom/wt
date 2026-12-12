package wtsync

import (
	"os"
	"path/filepath"
	"testing"
)

// resumingDriver resumes a rebase of three commits in a worktree
// with a sequencer's directory, and that directory.
func resumingDriver(t *testing.T) (d *driver, sequencer string) {
	t.Helper()
	dir, wt, cfg := runRepo(t, nil, []map[string]string{{"a.txt": "a2\n"}, {"b.txt": "b2\n"}, {"a.txt": "a3\n"}})
	sequencer, err := rebaseDir(wt)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(sequencer, 0o755); err != nil {
		t.Fatal(err)
	}
	return &driver{mainRoot: dir, cfg: cfg, req: trunkReq(wt, 1), keep: true}, sequencer
}

// A layer above the first starts where the layer below ended, and keeps its
// start once its own end is noted, for that end run again. With no note it is
// an error: read as "onto", a fold could pick an owner in a layer below.
func TestLayerStartAboveTheFirstLayerNeedsItsNote(t *testing.T) {
	t.Parallel()
	d, _ := resumingDriver(t)
	first, second := gitIn(t, d.req.Path, "rev-parse", "HEAD~2"), gitIn(t, d.req.Path, "rev-parse", "HEAD~1")
	wantStart := func(n int, want string) {
		t.Helper()
		if got, err := d.layerStart(n); err != nil || got != want {
			t.Errorf("layer %d starts at %s, %v; want %s", n, got, err, want)
		}
	}
	wantStart(1, gitIn(t, d.req.Path, "rev-parse", "origin/main"))
	if got, err := d.layerStart(2); err == nil {
		t.Fatalf("layer 2 starts at %s with no note of it", got)
	}
	if err := d.noteLayerEnd(layerEndNote{Layer: 1, Tip: first}); err != nil {
		t.Fatal(err)
	}
	wantStart(2, first)
	if err := d.noteLayerEnd(layerEndNote{Layer: 2, Start: first, Tip: second}); err != nil {
		t.Fatal(err)
	}
	wantStart(2, first)
	wantStart(3, second)
	if got, err := d.layerStart(4); err == nil {
		t.Errorf("layer 4 starts at %s with no note of it", got)
	}
}

func TestLayerStartReadsTheNoteOfAnOlderWt(t *testing.T) {
	t.Parallel()
	d, sequencer := resumingDriver(t)
	if err := os.WriteFile(filepath.Join(sequencer, "wt-sync-layer-start"), []byte("2 aaa\n3 bbb\n"), 0o644); err != nil { //nolint:gosec // the sequencer directory of a test repository, from git rev-parse
		t.Fatal(err)
	}
	for n, want := range map[int]string{2: "aaa", 3: "bbb"} {
		if got, err := d.layerStart(n); err != nil || got != want {
			t.Errorf("layer %d starts at %s, %v; want %s", n, got, err, want)
		}
	}
}

// A resume cut short between the note and the stack record leaves the record
// to the next one, which may be cut short after git took the note away.
func TestAResumeSavesANotedLayerStateTheStackRecordMissed(t *testing.T) {
	t.Parallel()
	d, _ := resumingDriver(t)
	d.req.ForceSteps = true // a rebase with no step to run keeps no layer state
	if err := d.noteLayerEnd(layerEndNote{Layer: 1, Tip: gitIn(t, d.req.Path, "rev-parse", "HEAD")}); err != nil {
		t.Fatal(err)
	}
	if err := WriteStackRecord(d.mainRoot, &StackRecord{Epoch: d.req.Epoch}); err != nil {
		t.Fatal(err)
	}
	if err := d.resumeLayersInRebase(); err != nil {
		t.Fatal(err)
	}
	if rec, _, err := ReadStackRecord(d.mainRoot, d.req.Epoch); err != nil || rec.Layers == nil || rec.Layers.Seq != 1 {
		t.Errorf("the stack record has no state of the noted layer end: %+v %v", rec, err)
	}
}
