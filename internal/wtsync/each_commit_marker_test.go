package wtsync

import (
	"bytes"
	"os"
	"testing"
)

// Only a run that can pass a commit over notes where its check started: a
// rebase of one branch writes nothing of it.
func TestARebaseOfOneBranchNotesNoStartedCheck(t *testing.T) {
	t.Parallel()
	dir := repoWith(t, map[string]string{"a.txt": "a\n"}, []map[string]string{{"trunk.txt": "t\n"}},
		[]map[string]string{{"x.txt": "x\n"}})
	gitIn(t, dir, "remote", "add", "origin", dir)
	gitIn(t, dir, "fetch", "-q", "origin")
	wt := featureWorktree(t, dir).Path
	cfg := &Config{EachCommit: []EachCommit{{Run: "false"}}}
	var log bytes.Buffer
	res, err := Rebase(dir, cfg, trunkReq(wt, 71), &log)
	if err != nil || res.Left == nil {
		t.Fatalf("not handed over: %v %+v\n%s", err, res, log.String())
	}
	path, err := startedPath(wt)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("%s was written: %v", path, err)
	}
}
