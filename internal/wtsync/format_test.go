package wtsync

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/anlindstrom/wt/internal/gittest"
)

// recordFiles is where each of the four durable records of the run in repo
// dir, epoch 1700000000 on the line tmp/line, is kept; state's is in gitDir.
func recordFiles(t *testing.T, dir, gitDir string) map[string]string {
	t.Helper()
	owed, err := owedPath(dir, "tmp/line")
	if err != nil {
		t.Fatal(err)
	}
	stack, err := stackRecordPath(dir, 1700000000)
	if err != nil {
		t.Fatal(err)
	}
	push, err := pushRecordPath(dir, "tmp/line")
	if err != nil {
		t.Fatal(err)
	}
	return map[string]string{"state": StatePath(gitDir), "owed": owed, "stack": stack, "push": push}
}

func placeRecord(t *testing.T, path string, b []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, b, 0o644); err != nil { //nolint:gosec // a record's path in a test repository, from git rev-parse
		t.Fatal(err)
	}
}

// readRecord reads the record kind through its production reader.
func readRecord(dir, gitDir, kind string) (Format, error) {
	switch kind {
	case "state":
		s, _, err := ReadState(gitDir)
		return s.Format, err
	case "owed":
		o, err := ReadOwed(dir, "tmp/line")
		if o == nil {
			return 0, err
		}
		return o.Format, err
	case "stack":
		r, _, err := ReadStackRecord(dir, 1700000000)
		if r == nil {
			return 0, err
		}
		return r.Format, err
	default:
		r, _, err := ReadPushRecord(dir, "tmp/line")
		if r == nil {
			return 0, err
		}
		return r.Format, err
	}
}

func TestEveryRecordIsWrittenWithItsFormat(t *testing.T) {
	t.Parallel()
	dir := gittest.NewRepo(t, t.TempDir(), "r")
	gitDir := t.TempDir()
	if err := WriteState(gitDir, State{Branch: "tmp/line"}); err != nil {
		t.Fatal(err)
	}
	if err := WriteOwed(dir, &Owed{Branch: "tmp/line", Steps: []OwedStep{{Step: "./gen.sh"}}}); err != nil {
		t.Fatal(err)
	}
	if err := WriteStackRecord(dir, &StackRecord{Epoch: 1700000000, Branch: "tmp/line"}); err != nil {
		t.Fatal(err)
	}
	if _, err := AddPushRun(dir, &PushRecord{Branch: "tmp/line", Epoch: 1700000000}); err != nil {
		t.Fatal(err)
	}
	want := map[string]Format{"state": stateFormat, "owed": owedFormat, "stack": stackFormat, "push": pushFormat}
	for kind, path := range recordFiles(t, dir, gitDir) {
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var on struct {
			Format *Format `json:"format"`
		}
		if err := json.Unmarshal(b, &on); err != nil {
			t.Fatal(err)
		}
		if on.Format == nil || *on.Format != want[kind] {
			t.Errorf("%s was written with no format %d:\n%s", kind, want[kind], b)
		}
	}
}

// A record a newer wt wrote is refused by every read, the file named, and no
// write of this build replaces it with its own, older, shape.
func TestARecordOfANewerFormatIsRefusedByName(t *testing.T) {
	t.Parallel()
	dir := gittest.NewRepo(t, t.TempDir(), "r")
	gitDir := t.TempDir()
	newer := []byte(`{"format":99,"branch":"tmp/line","epoch":1700000000,"items":[],"steps":[{"step":"./gen.sh"}]}` + "\n")
	files := recordFiles(t, dir, gitDir)
	for _, path := range files {
		placeRecord(t, path, newer)
	}
	refused := func(what string, err error, path string) {
		t.Helper()
		var ne *NewerError
		if !errors.As(err, &ne) || ne.File != path || ne.Format != 99 || ne.Reads != 1 {
			t.Errorf("%s: %v, want the newer record %s refused", what, err, path)
		}
	}
	for kind, path := range files {
		_, err := readRecord(dir, gitDir, kind)
		refused(kind, err, path)
	}
	_, unreadable, err := InspectPushRecord(dir, "tmp/line")
	if err != nil {
		t.Fatal(err)
	}
	refused("inspect", unreadable, files["push"])
	if err := MarkOwedCleared(dir, "tmp/line", 1700000000, 1700000001); err == nil {
		t.Error("MarkOwedCleared rewrote a newer record")
	}
	if _, err := AddPushRun(dir, &PushRecord{Branch: "tmp/line", Epoch: 1700000002}); err == nil {
		t.Error("AddPushRun wrote over a newer record")
	}
	if err := ForgetPushRecordOfRun(dir, 1700000000); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(files["push"]); err != nil || !bytes.Equal(b, newer) {
		t.Errorf("the newer push record was changed: %s %v", b, err)
	}
}

// A record written before formats were kept, as that build wrote it, reads.
func TestARecordOfFormat0StillReads(t *testing.T) {
	t.Parallel()
	dir := gittest.NewRepo(t, t.TempDir(), "r")
	gitDir := t.TempDir()
	for kind, path := range recordFiles(t, dir, gitDir) {
		b, err := os.ReadFile(filepath.Join("testdata", "format0-"+kind+".json"))
		if err != nil {
			t.Fatal(err)
		}
		placeRecord(t, path, b)
		if f, err := readRecord(dir, gitDir, kind); err != nil || f != 0 {
			t.Errorf("%s: format %d, %v", kind, f, err)
		}
	}
	s, _, _ := ReadState(gitDir)
	o, _ := ReadOwed(dir, "tmp/line")
	r, _, _ := ReadStackRecord(dir, 1700000000)
	p, _, _ := ReadPushRecord(dir, "tmp/line")
	if s.Branch != "feature-a" || o == nil || o.Tip == "" || r == nil || len(r.Plans) != 1 || p == nil || len(p.Items) != 2 {
		t.Errorf("a fixture read short: state %+v owed %+v stack %+v push %+v", s, o, r, p)
	}
}
