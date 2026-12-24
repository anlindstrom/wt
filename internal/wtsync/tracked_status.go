package wtsync

import "strings"

// trackedStatus is git status --porcelain of the tracked files at path: ""
// when none differs from HEAD. It is the one place wtsync reads a worktree's
// status for a precondition (the dirty check of a rebase, of a recheck, and,
// through statusPaths, of a deferred step), so they cannot drift apart.
// --no-optional-locks, because a plain status may refresh and rewrite the index,
// and a check must not touch the worktree it is checking; --untracked-files=no,
// because an untracked file never blocks a rebase and a script may have left one.
// A status that cannot be read is an error, never a clean status.
func trackedStatus(path string) (string, error) {
	return gitEnv(path, nil, nil, "--no-optional-locks", "status", "--porcelain", "--untracked-files=no")
}

// statusPath is a tracked path that differs from the index, or, staged, whose
// entry there differs from HEAD's.
type statusPath struct {
	path   string
	staged bool
}

// statusPaths is trackedStatus as paths. A submodule is one of them when its
// checkout is at another commit, not for changes inside it.
func statusPaths(path string) ([]statusPath, error) {
	out, err := gitEnv(path, nil, nil, "--no-optional-locks", "status", "--porcelain", "-z", "--untracked-files=no", "--no-renames", "--ignore-submodules=dirty")
	if err != nil {
		return nil, err
	}
	var changes []statusPath
	for _, e := range strings.Split(out, "\x00") {
		if len(e) > 3 {
			changes = append(changes, statusPath{path: e[3:], staged: e[0] != ' '})
		}
	}
	return changes, nil
}
