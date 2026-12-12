package wtsync

import (
	"os"
	"path/filepath"
	"testing"
)

// A resume probes the needs of the checks DueAtStop leaves: a commit it cannot
// read may call for any of them.
func TestDueAtStopKeepsEveryCheckWhenACommitLeftCannotBeRead(t *testing.T) {
	t.Parallel()
	_, wt, _ := runRepo(t, nil, []map[string]string{{"a.txt": "a2\n"}})
	sequencer, err := rebaseDir(wt)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(sequencer, 0o755); err != nil {
		t.Fatal(err)
	}
	head := gitIn(t, wt, "rev-parse", "HEAD")
	gittestWrite(t, filepath.Join(sequencer, doneList), "pick "+head[:12]+" branch 1\nbreak\n")
	todo := filepath.Join(sequencer, todoList)
	gittestWrite(t, todo, "")
	cfg := &Config{EachCommit: []EachCommit{{Run: "check a", Paths: []string{"a.txt"}}, {Run: "check b", Paths: []string{"b.txt"}}}}
	due := Due{Checks: cfg.EachCommit}
	if got := DueAtStop(wt, cfg, due).Checks; len(got) != 1 || got[0].Run != "check a" {
		t.Fatalf("checks %+v, want the one of a.txt", got)
	}
	gittestWrite(t, todo, "pick 1111111111111111111111111111111111111111 # gone\n")
	if got := DueAtStop(wt, cfg, due).Checks; len(got) != 2 {
		t.Fatalf("checks %+v with a commit that cannot be read, want both", got)
	}
}
