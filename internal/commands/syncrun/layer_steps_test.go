package syncrun

import (
	"io"
	"path/filepath"
	"slices"
	"testing"

	"github.com/anlindstrom/wt/internal/gittest"
	"github.com/anlindstrom/wt/internal/wtsync"
)

// wt sync steps refuses a record an older wt left unfinished without --all, so
// the run names it.
func TestOwedStepsCommandNamesAllForAnUnfinishedRecord(t *testing.T) {
	t.Parallel()
	parent, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dir := gittest.NewRepo(t, parent, "repo")
	owed := &wtsync.Owed{Branch: "b", Epoch: 1, Steps: []wtsync.OwedStep{{Step: "exit 3"}}, Unfinished: true}
	if err := wtsync.WriteOwed(dir, owed); err != nil {
		t.Fatal(err)
	}
	got := owedStepsCommand(io.Discard, dir, FinishInput{Branch: "b", StepsCommand: StepsCommand("w")})
	if !slices.Equal(got, []string{"wt", "sync", "steps", "w", "--all"}) {
		t.Errorf("the command is %q", got)
	}
}
