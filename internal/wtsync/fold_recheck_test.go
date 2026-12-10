package wtsync

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"
)

// The recheck visits each rewritten commit and puts HEAD back at the tip. A
// reset back that fails is the recheck's failure: the caller must not go on
// with HEAD wherever the last visit left it.
func TestRecheckFoldFailsWhenHeadCannotBePutBackAtTheTip(t *testing.T) {
	t.Parallel()
	dir, wt, cfg := runRepo(t, nil, []map[string]string{{"a.txt": "a2\n"}, {"b.txt": "b2\n"}})
	gitDir, err := GitDir(wt)
	if err != nil {
		t.Fatal(err)
	}
	tip := gitIn(t, wt, "rev-parse", "HEAD")
	below := gitIn(t, wt, "rev-parse", "HEAD~1")
	// The check passes everywhere, and at the tip leaves git's index lock
	// behind, as a check killed mid-write does.
	lock := filepath.Join(gitDir, "index.lock")
	cfg.EachCommit = []EachCommit{{Run: fmt.Sprintf(`test "$(git rev-parse HEAD)" != %s || : > '%s'`, tip, lock)}}
	d := &driver{mainRoot: dir, cfg: cfg, req: trunkReq(wt, 1)}
	_, failed, err := d.recheckFold([]string{below, tip}, []string{"b.txt"}, nil)
	if failed != nil {
		t.Fatalf("the check failed: %+v", failed)
	}
	if err == nil || !strings.Contains(err.Error(), "index.lock") {
		t.Fatalf("recheckFold = %v, want the failed reset to the tip", err)
	}
}
