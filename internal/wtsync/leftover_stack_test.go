package wtsync

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/anlindstrom/wt/internal/gittest"
	"github.com/anlindstrom/wt/internal/repo"
)

// Undo takes a run back whole and passes no later run of any branch of it, so an
// older stack's record names undo only there, by the line or a layer checked out.
func TestAnOlderStackRecordIsLeftByUndoOnlyWhereUndoReachesItsRun(t *testing.T) {
	t.Parallel()
	const leftOver = "it is left over, for no wt sync undo takes back its run: rm "
	for _, c := range []struct {
		name       string
		safeties   map[string][]int64
		checkedOut []string
		gone       string
		damaged    bool
		want       string
	}{
		{"its run is the last", map[string][]int64{"line": {7}, "a": {7}}, []string{"a", "line"}, "", false, "wt sync undo line puts the line back"},
		{"only a layer is checked out", map[string][]int64{"line": {7}, "a": {7}}, []string{"a"}, "", false, "wt sync undo a puts the line back"},
		{"a later run of the line", map[string][]int64{"line": {7, 9}, "a": {7}}, []string{"a", "line"}, "", false, leftOver},
		{"a later run of a layer", map[string][]int64{"line": {7}, "a": {7, 9}}, []string{"a", "line"}, "", false, leftOver},
		{"no safety ref left", nil, []string{"line"}, "", false, leftOver},
		{"only an earlier run of the line", map[string][]int64{"line": {5}}, []string{"line"}, "", false, leftOver},
		{"a layer is gone", map[string][]int64{"line": {7}, "a": {7}}, []string{"line"}, "a", false, leftOver},
		{"no worktree has a branch of it", map[string][]int64{"line": {7}}, nil, "", false, leftOver},
		{"a worktree's handover is damaged", map[string][]int64{"line": {7, 9}}, []string{"line"}, "", true, "so keep it until they are"},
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
		all, err := (&repo.Repo{MainRoot: dir}).Worktrees()
		if err != nil {
			t.Fatal(err)
		}
		dirs, damaged := WorktreeDirs(all), 0
		if c.damaged {
			damaged = 1
			placeRecord(t, StatePath(dirs[1].GitDir), []byte("{"))
		}
		lines, err := OlderRecords(dir, dirs)
		if err != nil {
			t.Fatal(err)
		}
		want := c.want
		if want == leftOver {
			want += ShellArg(path) + " drops it"
		}
		if len(lines) != 1+damaged || !strings.HasSuffix(lines[damaged], want) {
			t.Errorf("%s: %q, want %q", c.name, lines, want)
		}
	}
}
