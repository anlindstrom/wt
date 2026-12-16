package wtsync

import (
	"path/filepath"
	"testing"

	"github.com/anlindstrom/wt/internal/gittest"
)

// A file in a records directory that wt did not name, here one escaping a
// letter, is no record: taking a run out of the push records passes over it.
func TestForgettingARunPassesOverAFileWtDidNotName(t *testing.T) {
	t.Parallel()
	dir := gittest.NewRepo(t, t.TempDir(), "r")
	path, err := pushRecordPath(dir, "x")
	if err != nil {
		t.Fatal(err)
	}
	placeRecord(t, filepath.Join(filepath.Dir(path), "tmp%41line.json"), []byte(`{"format":1,"branch":"tmpAline","epoch":1}`+"\n"))
	if err := ForgetPushRecordOfRun(dir, 1); err != nil {
		t.Fatal(err)
	}
}
