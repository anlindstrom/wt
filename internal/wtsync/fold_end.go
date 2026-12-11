package wtsync

import (
	"slices"
	"strings"
)

// foldEndSubject is the subject of the commit foldEnd writes, which tells its
// line in a sequencer's list from the line's own commands.
const foldEndSubject = "wt sync: end of a fold"

// foldEndRef holds that commit against gc while a rebase's list names it. It
// is the worktree's own, so a rebase in another worktree keeps its own hold.
const foldEndRef = "refs/worktree/wt-sync/fold-end"

// releaseFoldEnd drops foldEndRef once no rebase is in progress in wtPath. A
// ref left behind holds one empty commit, so a failure is not reported.
func releaseFoldEnd(wtPath string) {
	if busy, err := RebaseInProgress(wtPath); err == nil && !busy {
		_, _ = gitEnv(wtPath, nil, nil, "update-ref", "-d", foldEndRef)
	}
}

// isFoldEnd says a list command, as fields, is the fixup of that commit.
func isFoldEnd(f []string) bool { return strings.HasSuffix(strings.Join(f, " "), " "+foldEndSubject) }

// foldEnd writes the commit a run lists as one more fixup after a group of two
// or more folds, and returns its id. git makes a group's message only at its
// last command, which --empty=drop can drop, leaving the message of the fold
// before it, git's squash template. This one changes nothing and starts out
// empty, so git does not drop it. Anything but a fixup there would instead
// make git record the group's commits as rewritten to the one made so far.
// Its tree, parents, people and date are fixed, so writing it again for a
// stopped run's list gives the same id. git records it as rewritten like any
// fixup, so a post-rewrite hook gets one more pair per group, from this id.
// foldEndRef is written here, before any list names the commit.
func foldEnd(dir string) (string, error) {
	tree, err := gitEnv(dir, nil, strings.NewReader(""), "mktree")
	if err != nil {
		return "", err
	}
	const who, when = "wt", "946684800 +0000"
	env := []string{
		"GIT_AUTHOR_NAME=" + who, "GIT_AUTHOR_EMAIL=" + who + "@localhost", "GIT_AUTHOR_DATE=" + when,
		"GIT_COMMITTER_NAME=" + who, "GIT_COMMITTER_EMAIL=" + who + "@localhost", "GIT_COMMITTER_DATE=" + when,
	}
	id, err := gitEnv(dir, env, nil, "commit-tree", "-m", foldEndSubject, tree)
	if err != nil {
		return "", err
	}
	_, err = gitEnv(dir, nil, nil, "update-ref", foldEndRef, id)
	return id, err
}

// openFolds is how many fixup and squash lines of a group still open the
// sequencer has run: those done ends in, none once the one closing the group
// is among them.
func openFolds(done [][]string) int {
	n := 0
	for _, c := range slices.Backward(done) {
		if !isFoldCommand(c) {
			break
		}
		if isFoldEnd(c) {
			return 0
		}
		n++
	}
	return n
}

// isFoldCommand says a list command, as fields, folds a commit into the one before.
func isFoldCommand(f []string) bool { return f[0] == "fixup" || f[0] == "squash" }

// foldID is the id a fold command names, past its -C or -c.
func foldID(f []string) string {
	if len(f) >= 3 && strings.HasPrefix(f[1], "-") {
		return f[2]
	}
	return f[1]
}
