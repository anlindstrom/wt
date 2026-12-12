package testkit

import (
	"crypto/sha256"
	"encoding/hex"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/anlindstrom/wt/internal/git"
)

// RepoState is everything a command that changes nothing must leave as it
// was in the repository of main, one line per thing: every ref, each
// worktree's index entries and every file in it, and every file of the git
// directories (HEAD, config, the reflogs, a lock, the wt-* state, a rebase in
// progress), by content. An object is listed by name. The index is compared
// by its entries, since git rewrites the file's stat data on a read.
func RepoState(t *testing.T, main string) string {
	t.Helper()
	var lines []string
	for _, ref := range nonEmptyLines(GitOut(t, main, "for-each-ref", "--format=%(refname) %(objectname) %(symref)")) {
		lines = append(lines, "ref "+strings.TrimSpace(ref))
	}
	common := commonDir(t, main)
	for _, line := range nonEmptyLines(GitOut(t, main, "worktree", "list", "--porcelain")) {
		dir, ok := strings.CutPrefix(line, "worktree ")
		if !ok || dir == common {
			continue
		}
		if _, err := os.Stat(dir); err != nil {
			lines = append(lines, "worktree "+dir+" missing")
			continue
		}
		for _, entry := range nonEmptyLines(GitOut(t, dir, "ls-files", "--stage")) {
			lines = append(lines, "index "+dir+" "+entry)
		}
		lines = append(lines, stateOfFiles(t, "file", dir, func(rel string) (skip, nameOnly bool) {
			return rel == ".git" && dir == filepath.Dir(common), false
		})...)
	}
	lines = append(lines, stateOfFiles(t, "git", common, func(rel string) (skip, nameOnly bool) {
		parts := strings.Split(rel, string(filepath.Separator))
		ownIndex := rel == "index" || len(parts) == 3 && parts[0] == "worktrees" && parts[2] == "index"
		return rel == "refs" || rel == "packed-refs" || ownIndex, parts[0] == "objects"
	})...)
	slices.Sort(lines)
	return strings.Join(lines, "\n")
}

// SyncState is RepoState less what a wt sync look, or a run that refuses,
// may leave behind: the objects of the rebase it replayed in the object
// store, and FETCH_HEAD, git's note of what it fetched.
func SyncState(t *testing.T, main string) string {
	t.Helper()
	common := commonDir(t, main)
	return strings.Join(slices.DeleteFunc(strings.Split(RepoState(t, main), "\n"), func(line string) bool {
		return strings.HasPrefix(line, "git "+filepath.Join(common, "objects")+string(filepath.Separator)) ||
			strings.HasPrefix(line, "git "+filepath.Join(common, "FETCH_HEAD")+" ")
	}), "\n")
}

func commonDir(t *testing.T, dir string) string {
	t.Helper()
	common, err := git.CommonDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	return common
}

// StateDiff is the lines of two RepoStates that differ, those only in before
// marked - and those only in after +; empty when the states are the same.
func StateDiff(before, after string) string {
	was, is := strings.Split(before, "\n"), strings.Split(after, "\n")
	var diff []string
	for _, line := range was {
		if !slices.Contains(is, line) {
			diff = append(diff, "- "+line)
		}
	}
	for _, line := range is {
		if !slices.Contains(was, line) {
			diff = append(diff, "+ "+line)
		}
	}
	return strings.Join(diff, "\n")
}

// stateOfFiles is one line for every file and symlink under root: its path
// and a hash of its content, or the path alone where how says nameOnly. how
// is asked with the path relative to root, and a directory it skips is not
// entered.
func stateOfFiles(t *testing.T, kind, root string, how func(rel string) (skip, nameOnly bool)) []string {
	t.Helper()
	var lines []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, path)
		skip, nameOnly := how(rel)
		switch {
		case skip && d.IsDir():
			return filepath.SkipDir
		case skip || d.IsDir():
			return nil
		case nameOnly:
			lines = append(lines, kind+" "+path)
		case d.Type()&fs.ModeSymlink != 0:
			target, err := os.Readlink(path)
			if err != nil {
				return err
			}
			lines = append(lines, kind+" "+path+" -> "+target)
		default:
			raw, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			sum := sha256.Sum256(raw)
			lines = append(lines, kind+" "+path+" "+hex.EncodeToString(sum[:8]))
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return lines
}

func nonEmptyLines(s string) []string {
	var out []string
	for _, line := range strings.Split(s, "\n") {
		if strings.TrimSpace(line) != "" {
			out = append(out, line)
		}
	}
	return out
}
