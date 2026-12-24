package wtsync

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
)

// InTheWayError refuses a checkout that would replace or delete files git has
// no copy of.
type InTheWayError struct {
	// Dir is the worktree, Files the paths in it, sorted; one that ends in a
	// slash is a folder with such files.
	Dir   string
	Files []string
}

func (e *InTheWayError) Error() string { return e.naming(5) }

// All is Error with every file named, for a way back that git takes alone:
// a file left out would be lost.
func (e *InTheWayError) All() string { return e.naming(len(e.Files)) }

func (e *InTheWayError) naming(shown int) string {
	var names []string
	for _, file := range e.Files[:min(shown, len(e.Files))] {
		names = append(names, fmt.Sprintf("%q", file))
	}
	list := strings.Join(names, ", ")
	if more := len(e.Files) - shown; more > 0 {
		list += fmt.Sprintf(" and %d more", more)
	}
	return fmt.Sprintf("files git does not track would be lost in %s: %s; move them away first", e.Dir, list)
}

// AskInTheWay is an *InTheWayError when a checkout of one of commits in the
// worktree at dir would replace or delete an untracked file, ignored ones
// included. Tracked is what the index holds now, conflicts included: a path
// taken out of it and made again is untracked, whatever HEAD has there. In a
// sparse checkout it also names files outside the patterns, which git would
// leave alone.
func AskInTheWay(dir string, commits ...string) error {
	if len(commits) == 0 {
		return nil
	}
	c, err := newCheckout(dir)
	if err != nil {
		return err
	}
	for _, commit := range commits {
		tree, err := gitEnv(dir, nil, nil, "ls-tree", "-r", "-z", "--full-tree", commit)
		if err != nil {
			return err
		}
		for entry := range strings.SplitSeq(tree, "\x00") {
			meta, name, ok := strings.Cut(entry, "\t")
			if !ok {
				continue
			}
			if err := c.write(name, strings.HasPrefix(meta, "160000 ")); err != nil {
				return err
			}
		}
	}
	if len(c.lost) == 0 {
		return nil
	}
	return &InTheWayError{Dir: dir, Files: slices.Sorted(maps.Keys(c.lost))}
}

// checkout is what is on disk and in the index of a worktree, against which a
// checkout writes.
type checkout struct {
	dir string
	// tracked is the index's paths by their lower case.
	tracked map[string][]string
	folders map[string]kind
	lost    map[string]bool
}

type kind int

const (
	absent kind = iota
	folder
	file // or a symlink, wherever it leads
)

func newCheckout(dir string) (*checkout, error) {
	c := &checkout{dir: dir, tracked: map[string][]string{}, folders: map[string]kind{}, lost: map[string]bool{}}
	index, err := gitEnv(dir, nil, nil, "ls-files", "-z", "--full-name", "--", ":/")
	if err != nil {
		return nil, err
	}
	for name := range strings.SplitSeq(index, "\x00") {
		c.tracked[strings.ToLower(name)] = append(c.tracked[strings.ToLower(name)], name)
	}
	return c, nil
}

// isTracked is whether the file at name is one the index holds, by that name or
// by one the file system takes for it.
func (c *checkout) isTracked(name string) bool {
	return slices.ContainsFunc(c.tracked[strings.ToLower(name)], func(is string) bool {
		if is == name {
			return true
		}
		a, aerr := os.Lstat(filepath.Join(c.dir, filepath.FromSlash(is)))
		b, berr := os.Lstat(filepath.Join(c.dir, filepath.FromSlash(name)))
		return aerr == nil && berr == nil && os.SameFile(a, b)
	})
}

// write notes what is lost when the checkout writes name, a submodule's
// folder or a file.
func (c *checkout) write(name string, submodule bool) error {
	for i := range name {
		if name[i] != '/' {
			continue
		}
		parent := name[:i]
		at, known := c.folders[parent]
		if !known {
			var err error
			if at, err = c.look(parent); err != nil {
				return err
			}
			c.folders[parent] = at
		}
		switch at {
		case absent:
			return nil
		case file:
			c.lose(parent)
			return nil
		}
	}
	at, err := c.look(name)
	switch {
	case err != nil:
		return err
	case at == file:
		c.lose(name)
	case at == folder && !submodule:
		return c.loseFolder(name)
	}
	return nil
}

func (c *checkout) lose(name string) {
	if !c.isTracked(name) {
		c.lost[name] = true
	}
}

// loseFolder notes the folder name when it holds an untracked file.
func (c *checkout) loseFolder(name string) error {
	return filepath.WalkDir(filepath.Join(c.dir, filepath.FromSlash(name)), func(at string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		rel, err := filepath.Rel(c.dir, at)
		if err != nil {
			return err
		}
		if c.isTracked(filepath.ToSlash(rel)) {
			return nil
		}
		c.lost[name+"/"] = true
		return filepath.SkipAll
	})
}

func (c *checkout) look(name string) (kind, error) {
	at, err := os.Lstat(filepath.Join(c.dir, filepath.FromSlash(name)))
	switch {
	case errors.Is(err, fs.ErrNotExist), errors.Is(err, syscall.ENOTDIR):
		return absent, nil
	case err != nil:
		return absent, err
	case at.IsDir():
		return folder, nil
	}
	return file, nil
}

// resetKeeping puts the branch checked out at dir on commit, with its files,
// and refuses instead of losing any: a file git does not track where commit
// has one, or a change to a tracked file.
func resetKeeping(dir, commit string) error {
	if err := AskInTheWay(dir, commit); err != nil {
		return err
	}
	// --keep takes a file whose time changed for one whose text did.
	if _, _, err := gitEnvAllow(dir, rebaseEnv, nil, 1, "update-index", "--refresh"); err != nil {
		return err
	}
	_, err := gitEnv(dir, rebaseEnv, nil, "reset", "--quiet", "--keep", commit)
	return err
}
