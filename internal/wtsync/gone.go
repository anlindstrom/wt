package wtsync

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/anlindstrom/wt/internal/git"
	"github.com/anlindstrom/wt/internal/repo"
)

// SplitGone parts the worktrees git can be run in from those it still lists
// although their folder is gone, or is there with no .git in it.
func SplitGone(worktrees []repo.Worktree) (there, gone []repo.Worktree) {
	for _, wt := range worktrees {
		_, err := os.Stat(filepath.Join(wt.Path, ".git"))
		if !wt.IsMain && (wt.Prunable || errors.Is(err, os.ErrNotExist)) {
			gone = append(gone, wt)
			continue
		}
		there = append(there, wt)
	}
	return there, gone
}

// GoneWorktrees says what to do about the worktrees SplitGone finds gone.
// detail is "" when none needs anything; fix is the one command that settles
// it, "" when git's record of one holds something to look after first. locked
// names those git has a lock on: their disk may only be away, and git worktree
// prune leaves them.
func GoneWorktrees(mainRoot string, gone []repo.Worktree) (detail, fix, locked string) {
	const prune = "git worktree prune"
	var paths, away, first []string
	for _, wt := range gone {
		if wt.Locked {
			away = append(away, wt.Path)
			continue
		}
		paths = append(paths, wt.Path)
		keep, err := onlyInRecord(mainRoot, wt)
		if err != nil {
			keep = []string{fmt.Sprintf("git cannot say what only its record of %s has: %s", wt.Path, git.Reason(err))}
		}
		for _, k := range keep {
			if !slices.Contains(first, k) {
				first = append(first, k)
			}
		}
	}
	if len(away) > 0 {
		locked = "not there, and locked: " + strings.Join(away, ", ")
	}
	if len(paths) == 0 {
		return "", "", locked
	}
	detail = "gone: " + strings.Join(paths, ", ") + "; "
	if len(first) > 0 {
		return detail + strings.Join(first, "; ") + "; after that, " + prune + " drops git's record", "", locked
	}
	return detail + prune + " drops git's record", prune, locked
}

// onlyInRecord is what goes with git's record of a gone worktree and is
// nowhere else, each with what keeps or shows it: the commit it was on, those
// a stopped rebase or merge would go back to, those of its own refs, what was
// staged, and the repositories of its submodules.
func onlyInRecord(mainRoot string, wt repo.Worktree) ([]string, error) {
	admin, err := adminDir(mainRoot, wt.Path)
	if err != nil {
		return nil, err
	}
	var commits []string
	if wt.Head != "" {
		commits = append(commits, wt.Head)
	}
	for _, file := range []string{"rebase-merge/orig-head", "rebase-merge/autostash", "rebase-apply/orig-head", "rebase-apply/autostash", "MERGE_AUTOSTASH"} {
		b, err := os.ReadFile(filepath.Join(admin, file))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		commits = append(commits, strings.TrimSpace(string(b)))
	}
	record := "--git-dir=" + admin
	refs, err := gitEnv(mainRoot, nil, nil, record, "for-each-ref", "--format=%(objectname)", "refs/worktree/", "refs/rewritten/", "refs/bisect/")
	if err != nil {
		return nil, err
	}
	commits = append(commits, strings.Fields(refs)...)
	var out []string
	for _, commit := range commits {
		// Without --single-worktree --all counts the gone worktree's own HEAD.
		// With it, a commit only another linked worktree has is named too.
		n, err := gitEnv(mainRoot, nil, nil, "rev-list", "--count", "--single-worktree", commit, "--not", "--all")
		if err != nil {
			return nil, err
		}
		if strings.TrimSpace(n) != "0" {
			short := commit[:min(len(commit), 12)]
			out = append(out, fmt.Sprintf("no branch has the commit %s: git branch kept-%s %s keeps it", short, short, commit))
		}
	}
	// A worktree made with --no-checkout has no index, and nothing staged.
	index := filepath.Join(admin, "index")
	staged := ""
	if _, err := os.Stat(index); err == nil {
		if staged, err = gitEnv(mainRoot, []string{"GIT_INDEX_FILE=" + index}, nil, record, "diff", "--cached", "--name-only"); err != nil {
			return nil, err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	if staged != "" {
		out = append(out, "what was staged in "+wt.Path+" is only there: git --git-dir="+ShellArg(admin)+" diff --cached shows it")
	}
	modules := filepath.Join(admin, "modules")
	if _, err := os.Stat(modules); err == nil {
		out = append(out, "look for unpushed submodule commits in "+modules)
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	return out, nil
}

// adminDir is git's record of the worktree at path, which need not be there.
func adminDir(mainRoot, path string) (string, error) {
	common, err := commonDir(mainRoot)
	if err != nil {
		return "", err
	}
	entries, err := os.ReadDir(filepath.Join(common, "worktrees"))
	if err != nil {
		return "", err
	}
	for _, e := range entries {
		admin := filepath.Join(common, "worktrees", e.Name())
		b, err := os.ReadFile(filepath.Join(admin, "gitdir"))
		if err != nil {
			continue // another worktree's: this one's is missed below
		}
		to := strings.TrimSpace(string(b))
		if !filepath.IsAbs(to) { // worktree.useRelativePaths
			to = filepath.Join(admin, to)
		}
		if filepath.Clean(to) == filepath.Join(path, ".git") {
			return admin, nil
		}
	}
	return "", errors.New("its record in " + filepath.Join(common, "worktrees") + " was not found")
}
