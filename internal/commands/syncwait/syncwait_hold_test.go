package syncwait

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/anlindstrom/wt/internal/runlog"
)

// With no --timeout a wait still ends when no run comes: it holds on for
// Options.Hold and then refuses, in a worktree with an ended run and in one
// that has seen none.
func TestAWaitWithNoTimeoutEndsWhenNoRunTakesALock(t *testing.T) {
	old := logFile(t, "yesterday's run\n")
	if err := os.WriteFile(runlog.EndPath(old), []byte("0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	ended := time.Now().Add(-time.Hour)
	if err := os.Chtimes(runlog.EndPath(old), ended, ended); err != nil {
		t.Fatal(err)
	}
	opts := Options{Hold: 200 * time.Millisecond, Poll: 10 * time.Millisecond, Running: func(int, time.Time) bool { return false }}
	for name, c := range map[string]struct{ gitDir, line, want string }{
		"an ended run": {run(t, 4242, ended.Add(-time.Minute), old), "… the last run in w ended at ", "no run took a lock in w in the 200ms this wait waited"},
		"no run seen":  {t.TempDir(), "… no run has been seen in w: ", "no run has been seen in w, and none took a lock there in the 200ms this wait waited"},
	} {
		var out strings.Builder
		err := follows(t, 3*time.Second, c.gitDir, opts, &out)
		if err == nil || is124(err) || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: got %v, want %q", name, err, c.want)
		}
		if got := out.String(); !strings.HasPrefix(got, c.line) || !strings.Contains(got, "up to 200ms") || strings.Count(got, "\n") != 1 {
			t.Errorf("%s: want one line saying how long the wait holds on:\n%s", name, got)
		}
	}
}
