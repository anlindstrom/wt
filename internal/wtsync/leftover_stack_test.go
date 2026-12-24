package wtsync

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/anlindstrom/wt/internal/gittest"
)

// Undo takes a run back whole and passes no later run of any branch of it, so an
// older stack's record names undo only there, by the line or a layer checked out.
func TestAnOlderStackRecordIsLeftByUndoOnlyWhereUndoReachesItsRun(t *testing.T) {
	t.Parallel()
	const leftOver = "and is left over, for no wt sync undo takes back its run: rm "
	for _, c := range []struct {
		name       string
		safeties   map[string][]int64
		checkedOut []string
		gone       string
		want       string
	}{
		{"its run is the last", map[string][]int64{"line": {7}, "a": {7}}, []string{"a", "line"}, "", "wt sync undo line puts everything back"},
		{"only a layer is checked out", map[string][]int64{"line": {7}, "a": {7}}, []string{"a"}, "", "wt sync undo a puts everything back"},
		{"a later run of the line", map[string][]int64{"line": {7, 9}, "a": {7}}, []string{"a", "line"}, "", leftOver},
		{"a later run of a layer", map[string][]int64{"line": {7}, "a": {7, 9}}, []string{"a", "line"}, "", leftOver},
		{"no safety ref left", nil, []string{"line"}, "", leftOver},
		{"only an earlier run of the line", map[string][]int64{"line": {5}}, []string{"line"}, "", leftOver},
		{"a layer is gone", map[string][]int64{"line": {7}, "a": {7}}, []string{"line"}, "a",
			"first bring back the run's deleted branches (git branch a refs/wt-sync/a/7), then wt sync undo line puts everything back"},
		{"a layer is gone, and had a later run", map[string][]int64{"line": {7}, "a": {7, 9}}, []string{"line"}, "a", leftOver},
		{"no worktree has a branch of it", map[string][]int64{"line": {7}}, nil, "", leftOver},
	} {
		dir := gittest.NewRepo(t, t.TempDir(), "r")
		path, err := stackRecordPath(dir, 7)
		if err != nil {
			t.Fatal(err)
		}
		placeRecord(t, path, []byte(`{"epoch":7,"branch":"line","work":"x"}`))
		for branch, epochs := range c.safeties {
			for _, epoch := range epochs {
				gitIn(t, dir, "update-ref", SafetyRef(branch, epoch), "HEAD")
			}
			if branch != c.gone {
				gitIn(t, dir, "branch", "--force", branch)
			}
		}
		worktrees := t.TempDir()
		for _, branch := range c.checkedOut {
			gitIn(t, dir, "worktree", "add", "-q", "-B", branch, filepath.Join(worktrees, branch))
		}
		want := c.want
		if want == leftOver {
			want += ShellArg(path) + " drops it"
		}
		_, _, direct := ReadStackRecord(dir, 7)
		if direct == nil || !strings.HasSuffix(direct.Error(), want) {
			t.Errorf("%s: %v, want %q", c.name, direct, want)
		}
		if lines, err := UnreadRecords(dir, nil); err != nil || len(lines) != 1 || lines[0] != direct.Error() {
			t.Errorf("%s: doctor says %q %v, the command %v", c.name, lines, err, direct)
		}
	}
}
