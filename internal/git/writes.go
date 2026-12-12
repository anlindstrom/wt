package git

import (
	"path/filepath"
	"strings"
)

// Writes is whether the command args (argv, args[0] the program), run with
// env, can change something or run long. RunBounded asks it twice: such a
// command goes on the reaper's list, and does not start after Interrupt. The
// answer is no only for what is known to read: git's reading subcommands, with
// those that only add objects, which is how wt status simulates a rebase, and
// the GitHub, Claude, ps, lsof and Docker queries wt makes. Anything else, a git
// that is not recognised, a script, a build, counts as writing.
func Writes(args, env []string) bool {
	if len(args) == 0 {
		return true
	}
	switch filepath.Base(args[0]) {
	case "git":
		return gitWrites(args[1:], env)
	case "gh":
		pos := positionals(args[1:])
		return len(pos) >= 2 && pos[0] == "pr" && pos[1] == "checkout"
	case "claude":
		return len(args) > 1 && args[1] == "stop"
	case "ps", "lsof", "docker":
		return false
	case "launchctl":
		// The one launchctl run here is `print`, a look at a job.
		return false
	}
	return true
}

// gitReads are git subcommands that never write the repository.
var gitReads = map[string]bool{
	"rev-parse": true, "for-each-ref": true, "rev-list": true, "show-ref": true, "cat-file": true,
	"show": true, "log": true, "merge-base": true, "ls-tree": true, "ls-files": true, "cherry": true,
	"check-ref-format": true, "check-ignore": true, "status": true, "diff": true, "name-rev": true,
	"describe": true, "var": true, "count-objects": true, "patch-id": true, "version": true,
	"diff-tree": true, "diff-index": true, "diff-files": true, "grep": true, "blame": true,
	"shortlog": true, "range-diff": true, "ls-remote": true,
	// Objects only: nothing a ref or a worktree sees.
	"merge-tree": true, "commit-tree": true, "hash-object": true, "write-tree": true,
}

func gitWrites(args, env []string) bool {
	i := 0
	for i < len(args) && strings.HasPrefix(args[i], "-") {
		switch args[i] {
		case "-C", "-c", "--git-dir", "--work-tree", "--namespace":
			i++
		}
		i++
	}
	if i >= len(args) {
		return false
	}
	sub, rest := args[i], args[i+1:]
	pos := positionals(rest)
	switch {
	case gitReads[sub]:
		return false
	case sub == "read-tree":
		// Into a temporary index it is a simulation; into a worktree's own
		// index it changes what that worktree stages.
		for _, kv := range env {
			if strings.HasPrefix(kv, "GIT_INDEX_FILE=") {
				return false
			}
		}
		return true
	case sub == "worktree":
		return len(pos) == 0 || pos[0] != "list"
	case sub == "config":
		for _, a := range rest {
			switch a {
			case "--get", "--get-all", "--get-regexp", "--list", "-l":
				return false
			}
		}
		return true
	case sub == "symbolic-ref":
		return len(pos) != 1
	case sub == "remote":
		return len(pos) != 0 && pos[0] != "get-url" && pos[0] != "show"
	case sub == "reflog":
		return len(pos) != 0 && pos[0] != "show"
	case sub == "stash":
		return len(pos) == 0 || (pos[0] != "list" && pos[0] != "show")
	case sub == "branch":
		for _, a := range rest {
			if a == "--unset-upstream" || a == "--edit-description" {
				return true
			}
		}
		return len(pos) != 0
	}
	return true
}

// positionals is args without its options.
func positionals(args []string) []string {
	var out []string
	for _, a := range args {
		if !strings.HasPrefix(a, "-") {
			out = append(out, a)
		}
	}
	return out
}
