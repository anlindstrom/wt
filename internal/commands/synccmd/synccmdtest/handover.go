package synccmdtest

import (
	"os"
	"testing"

	"github.com/anlindstrom/wt/internal/wtsync"
)

// KeepHandover sets hook, a resume's AfterKeepStop, to copy the handover in the
// worktree at path. The func it returns puts the copy back and clears hook: a
// stack whose layer moves were cut short then has the handover for a retry.
func KeepHandover(t *testing.T, path string, hook *func() error) (putBack func()) {
	t.Helper()
	kept := map[string][]byte{}
	*hook = func() error {
		gitDir, err := wtsync.GitDir(path)
		if err != nil {
			return err
		}
		for _, file := range []string{wtsync.PlanPath(gitDir), wtsync.StatePath(gitDir)} {
			if kept[file], err = os.ReadFile(file); err != nil {
				return err
			}
		}
		return nil
	}
	return func() {
		t.Helper()
		*hook = nil
		if len(kept) == 0 {
			t.Fatal("the resume did not reach its rebase")
		}
		for file, body := range kept {
			if err := os.WriteFile(file, body, 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
}
