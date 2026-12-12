package wtsync

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/anlindstrom/wt/internal/git"
)

// StagedConflicts reads a stopped rebase's unmerged paths from the
// worktree's index. Stage 1 is the base, stage 2 is trunk (HEAD while a
// rebase replays), stage 3 is the replayed commit. A path missing a stage or
// carrying a non-regular mode is Incomplete, exactly as the simulation marks
// it, so no strategy ever sees it.
func StagedConflicts(wtPath string) ([]Conflict, error) {
	out, err := gitEnv(wtPath, nil, nil, "ls-files", "-u", "-z")
	if err != nil {
		return nil, fmt.Errorf("ls-files -u: %w", err)
	}
	entries, _ := parseStages(strings.Split(out, "\x00"))
	cs := conflictsFrom(entries)
	if err := readBlobs(wtPath, cs); err != nil {
		return nil, err
	}
	return cs, nil
}

// Apply writes a strategy's answer over the conflicted working file, leaving
// the mode git merged, and stages it, which clears the unmerged entries.
func Apply(wtPath string, c Conflict, content []byte) error {
	full := filepath.Join(wtPath, filepath.FromSlash(c.Path))
	// WriteFile's permission argument applies only when it creates the file.
	if err := git.UnlessInterrupted(func() error { return os.WriteFile(full, content, 0o644) }); err != nil {
		return err
	}
	_, err := gitEnv(wtPath, nil, nil, "--literal-pathspecs", "add", "--", c.Path)
	return err
}
