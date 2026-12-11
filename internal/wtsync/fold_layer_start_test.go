package wtsync

import (
	"os"
	"testing"
)

// Only the first layer starts at what the rebase is onto. A layer above it
// with no note of where it starts is an error: read as "onto", its range is
// every commit replayed so far, and a fold could pick an owner in a layer
// below. A layer's note outlives the next one's, for a layer end run again.
func TestLayerStartAboveTheFirstLayerNeedsItsNote(t *testing.T) {
	t.Parallel()
	dir, wt, cfg := runRepo(t, nil, []map[string]string{{"a.txt": "a2\n"}, {"b.txt": "b2\n"}, {"a.txt": "a3\n"}})
	d := &driver{mainRoot: dir, cfg: cfg, req: trunkReq(wt, 1)}
	sequencer, err := rebaseDir(wt)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(sequencer, 0o755); err != nil {
		t.Fatal(err)
	}
	onto := gitIn(t, wt, "rev-parse", "origin/main")
	if got, err := d.layerStart(1); err != nil || got != onto {
		t.Fatalf("layer 1 starts at %s, %v; want %s", got, err, onto)
	}
	if got, err := d.layerStart(2); err == nil {
		t.Fatalf("layer 2 starts at %s with no note of it", got)
	}
	second, third := gitIn(t, wt, "rev-parse", "HEAD~2"), gitIn(t, wt, "rev-parse", "HEAD~1")
	if err := d.noteLayerStart(2, second); err != nil {
		t.Fatal(err)
	}
	if err := d.noteLayerStart(3, third); err != nil {
		t.Fatal(err)
	}
	for n, want := range map[int]string{2: second, 3: third} {
		if got, err := d.layerStart(n); err != nil || got != want {
			t.Errorf("layer %d starts at %s, %v; want %s", n, got, err, want)
		}
	}
	if got, err := d.layerStart(4); err == nil {
		t.Errorf("layer 4 starts at %s with no note of it", got)
	}
}
