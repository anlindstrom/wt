package git

import "testing"

// Every read wt list and wt status make, and the helpers they ask, get no
// reaper and go on after an interrupt.
func TestWritesTellsReadsFromWrites(t *testing.T) {
	for _, args := range [][]string{
		{"git", "rev-parse", "--verify", "HEAD"},
		{"git", "-C", "/x", "for-each-ref", "--format=%(refname)"},
		{"git", "--no-optional-locks", "status", "--porcelain"},
		{"git", "--git-dir=/x/.git", "for-each-ref"},
		{"git", "worktree", "list", "--porcelain", "-z"},
		{"git", "config", "--get-regexp", `^remote\..*\.(url|gh-resolved)$`},
		{"git", "config", "--get", "checkout.defaultRemote"},
		{"git", "symbolic-ref", "--quiet", "refs/remotes/origin/HEAD"},
		{"git", "remote"},
		{"git", "remote", "get-url", "origin"},
		{"git", "rev-list", "--count", "a..b"},
		{"git", "cat-file", "-e", "abc"},
		{"git", "ls-files", "-z"},
		{"git", "log", "--format=%H"},
		{"git", "cherry", "main", "topic"},
		{"git", "merge-base", "--is-ancestor", "a", "b"},
		{"git", "branch", "--show-current"},
		{"git", "reflog", "show", "topic"},
		{"/opt/bin/gh", "pr", "list", "--state", "open"},
		{"gh", "auth", "status", "--hostname", "github.com"},
		{"/usr/local/bin/claude", "agents", "--json"},
		{"ps", "-A", "-o", "pid="},
		{"lsof", "-a", "-d", "cwd", "-Fpn", "-p", "1"},
		{"docker", "info"},
		// What wt status simulates a rebase with: objects, never a ref or
		// a worktree.
		{"git", "merge-tree", "--write-tree", "-z", "a", "b"},
		{"git", "commit-tree", "abc", "-p", "def", "-m", "sim"},
		{"git", "hash-object", "-w", "--stdin"},
		{"git", "write-tree"},
	} {
		if Writes(args, nil) {
			t.Errorf("%q counts as writing", args)
		}
	}
	for _, args := range [][]string{
		{"git", "worktree", "add", "/x", "topic"},
		{"git", "update-ref", "refs/heads/x", "abc", ""},
		{"git", "branch", "--set-upstream-to=origin/x", "x"},
		{"git", "branch", "--unset-upstream"},
		{"git", "config", "user.name", "T"},
		{"git", "symbolic-ref", "HEAD", "refs/heads/x"},
		{"git", "rebase", "main"},
		{"git", "merge", "--ff-only", "x"},
		{"git", "fetch", "origin"},
		{"git", "submodule", "update", "--init"},
		{"git", "remote", "add", "origin", "u"},
		{"git", "reflog", "expire", "--all"},
		{"git", "-c", "alias.x=!rm -rf y", "x"},
		{"gh", "pr", "checkout", "12"},
		{"claude", "stop", "abc"},
		{"sh", "-c", "make build"},
		{"/repo/bin/worktree/provision.sh"},
		{"tar", "-x", "-f", "a.tar"},
		{"superset", "workspaces", "delete"},
		{"git", "read-tree", "abc"},
	} {
		if !Writes(args, nil) {
			t.Errorf("%q counts as read-only", args)
		}
	}
	// read-tree into a temporary index is a simulation.
	if Writes([]string{"git", "read-tree", "abc"}, []string{"GIT_INDEX_FILE=/tmp/sim/index"}) {
		t.Error("read-tree into a temporary index counts as writing")
	}
}
