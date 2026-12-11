package wtsync

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/anlindstrom/wt/internal/gittest"
)

// What a run left owed is kept on disk per branch, read back by the next
// wt sync steps, replaced by each run that finishes, and gone once nothing
// is owed.
func TestOwedStepsAreKeptPerBranchUntilSettled(t *testing.T) {
	t.Parallel()
	parent, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dir := gittest.NewRepo(t, parent, "repo")
	if got, err := ReadOwed(dir, "tmp/fold"); err != nil || got != nil {
		t.Fatalf("nothing written: %+v %v", got, err)
	}
	owed := &Owed{Branch: "tmp/fold", Epoch: 7, Steps: []OwedStep{{Step: "./gen.sh", Layer: "f3", Why: "exit 1"}, {Step: "./gen.sh", Layer: "f4", Why: "not run"}}}
	if err := WriteOwed(dir, owed); err != nil {
		t.Fatal(err)
	}
	if err := WriteOwed(dir, &Owed{Branch: "other", Epoch: 7, Steps: []OwedStep{{Step: "./x.sh"}}}); err != nil {
		t.Fatal(err)
	}
	got, err := ReadOwed(dir, "tmp/fold")
	if err != nil || !reflect.DeepEqual(got, owed) {
		t.Fatalf("read %+v %v, want %+v", got, err, owed)
	}
	if !reflect.DeepEqual(got.StepSet(), map[string]bool{"./gen.sh": true}) {
		t.Errorf("step set %v", got.StepSet())
	}
	if err := WriteOwed(dir, &Owed{Branch: "tmp/fold", Epoch: 8}); err != nil {
		t.Fatal(err)
	}
	if got, err := ReadOwed(dir, "tmp/fold"); err != nil || got != nil {
		t.Fatalf("settled, yet read %+v %v", got, err)
	}
	if got, _ := ReadOwed(dir, "other"); got == nil {
		t.Error("another branch's record went with it")
	}
}

// An owed step can move a layer only where a per-layer step commits or folds,
// and only at the layer a declared step is owed at; a record that cannot be
// read counts for every layer.
func TestMayCommitOwedNamesTheLayersAStepCanMove(t *testing.T) {
	t.Parallel()
	parent, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dir := gittest.NewRepo(t, parent, "repo")
	commits := &Config{Defer: []Deferred{{Run: "./gen.sh", Each: EachLayer, Commit: "chore: gen"}}}
	plain := &Config{Defer: []Deferred{{Run: "./gen.sh", Each: EachLayer}}}
	owed := &Owed{Branch: "tmp/fold", Epoch: 7, Steps: []OwedStep{{Step: "./gen.sh", Layer: "f3"}, {Step: "./gone.sh", Layer: "f4"}}}
	if err := WriteOwed(dir, owed); err != nil {
		t.Fatal(err)
	}
	if may := MayCommitOwed(dir, commits, "tmp/fold"); !may("f3") || may("f4") || may("f5") {
		t.Errorf("f3 %v, f4 %v, f5 %v, want only f3", may("f3"), may("f4"), may("f5"))
	}
	if MayCommitOwed(dir, plain, "tmp/fold")("f3") {
		t.Error("a step that neither commits nor folds is said to move f3")
	}
	path, err := owedPath(dir, "tmp/fold")
	if err != nil {
		t.Fatal(err)
	}
	gittest.WriteFile(t, path, "{")
	if !MayCommitOwed(dir, commits, "tmp/fold")("f5") {
		t.Error("an unreadable record is taken as owing nothing")
	}
}

// A record that cannot be read is not known to be empty. The run then runs
// every per-layer step, so every one is due: its needs are probed before the
// run and wt sync steps lists it.
func TestWithOwedCountsEveryLayerStepWhenTheRecordCannotBeRead(t *testing.T) {
	t.Parallel()
	parent, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dir := gittest.NewRepo(t, parent, "repo")
	cfg, err := Parse([]byte("defer:\n  - run: ./gen.sh\n    paths: [gen/**]\n    each: layer\n  - run: ./after.sh\n"))
	if err != nil {
		t.Fatal(err)
	}
	if got := (Due{}).WithOwed(dir, cfg, "tmp/fold"); len(got.Deferred) != 0 {
		t.Fatalf("with no record: %+v", got.Deferred)
	}
	if err := WriteOwed(dir, &Owed{Branch: "tmp/fold", Epoch: 7, Steps: []OwedStep{{Step: "./other.sh", Layer: "f3"}}}); err != nil {
		t.Fatal(err)
	}
	path, err := owedPath(dir, "tmp/fold")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("{"), 0o644); err != nil {
		t.Fatal(err)
	}
	got := (Due{}).WithOwed(dir, cfg, "tmp/fold")
	if len(got.Deferred) != 1 || got.Deferred[0].Run != "./gen.sh" {
		t.Fatalf("with a record that cannot be read: %+v, want the per-layer step ./gen.sh", got.Deferred)
	}
}
