package wtsync

import (
	"bytes"
	"errors"
	"maps"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/anlindstrom/wt/internal/git"
)

// indexCopy is the index of a worktree as it was read.
type indexCopy struct {
	wtPath      string
	index, lock string
	data        []byte
	written     time.Time
	// entries is what ls-files says of each path, marks included. The files' stat
	// data, which git refreshes as it goes, is not in it.
	entries map[string]string
}

func readIndex(wtPath string) (*indexCopy, error) {
	index, lock, why, err := indexFiles(wtPath)
	if err != nil {
		return nil, err
	}
	if why != "" {
		return nil, errors.New(why)
	}
	scratch, cleanup, err := scratchIndex()
	if err != nil {
		return nil, err
	}
	defer cleanup()
	if err := copyIndex(index, scratch); err != nil {
		return nil, err
	}
	c := &indexCopy{wtPath: wtPath, index: index, lock: lock}
	return c, c.load(scratch)
}

// load reads c from the file at scratch.
func (c *indexCopy) load(scratch string) (err error) {
	if c.data, err = os.ReadFile(scratch); err != nil {
		return err
	}
	info, err := os.Stat(scratch)
	if err != nil {
		return err
	}
	c.written = info.ModTime()
	out, err := gitEnv(c.wtPath, withIndex(scratch), nil, "ls-files", "-s", "-v", "-z")
	if err != nil {
		return err
	}
	c.entries = map[string]string{}
	for _, e := range strings.Split(out, "\x00") {
		if entry, path, ok := strings.Cut(e, "\t"); ok {
			// A path in conflict has an entry for each side.
			c.entries[path] += entry + "\n"
		}
	}
	return nil
}

func withIndex(path string) []string { return append(slices.Clone(rebaseEnv), "GIT_INDEX_FILE="+path) }

// scratch is c in a file of its own.
func (c *indexCopy) scratch() (path string, cleanup func(), err error) {
	path, cleanup, err = scratchIndex()
	if err != nil {
		return "", nil, err
	}
	if err := errors.Join(os.WriteFile(path, c.data, 0o600), os.Chtimes(path, c.written, c.written)); err != nil {
		cleanup()
		return "", nil, err
	}
	return path, cleanup, nil
}

// untracked is every file in the worktree that is not in c, ignored ones too, and
// every repository in it.
func (c *indexCopy) untracked() (map[string]bool, error) {
	scratch, cleanup, err := c.scratch()
	if err != nil {
		return nil, err
	}
	defer cleanup()
	out, err := gitEnv(c.wtPath, withIndex(scratch), nil, "ls-files", "--others", "-z")
	if err != nil {
		return nil, err
	}
	paths := map[string]bool{}
	for _, p := range strings.Split(out, "\x00") {
		paths[strings.TrimSuffix(p, "/")] = true
	}
	return paths, nil
}

// stage is c with paths staged as they are in the worktree, whose own index is not
// touched, and the tree of it.
func (c *indexCopy) stage(paths []string) (staged *indexCopy, tree string, err error) {
	scratch, cleanup, err := c.scratch()
	if err != nil {
		return nil, "", err
	}
	defer cleanup()
	if _, err := gitEnv(c.wtPath, withIndex(scratch), strings.NewReader(strings.Join(paths, "\x00")),
		"--literal-pathspecs", "add", "-u", "--pathspec-from-file=-", "--pathspec-file-nul"); err != nil {
		return nil, "", err
	}
	staged = &indexCopy{wtPath: c.wtPath, index: c.index, lock: c.lock}
	if err := staged.load(scratch); err != nil {
		return nil, "", err
	}
	tree, err = gitEnv(c.wtPath, withIndex(scratch), nil, "write-tree")
	return staged, tree, err
}

// isSubmodule is whether path is one, as ls-files -s gives its mode.
func (c *indexCopy) isSubmodule(path string) bool {
	return strings.Contains(c.entries[path], " 160000 ")
}

// differs is the paths whose entries are not the same in the two, sorted.
func (c *indexCopy) differs(other *indexCopy) []string {
	paths := map[string]bool{}
	for p, e := range c.entries {
		if other.entries[p] != e {
			paths[p] = true
		}
	}
	for p := range other.entries {
		if _, ok := c.entries[p]; !ok {
			paths[p] = true
		}
	}
	return slices.Sorted(maps.Keys(paths))
}

// errRewritten is an index with other bytes than those last read.
var errRewritten = errors.New("it was written meanwhile")

// putOver makes c the worktree's index in place of was, as long as the index still
// holds what was does; why it did not, "" when it did.
func (c *indexCopy) putOver(was *indexCopy) (why string) {
	const left = "the index is left as it is: "
	for try := 1; ; try++ {
		now, err := readIndex(c.wtPath)
		if err != nil {
			return left + err.Error()
		}
		if others := now.differs(was); len(others) > 0 {
			return left + pathsAre(others) + " staged meanwhile, by a hook or somebody else"
		}
		err = c.replace(now.data)
		if err == nil {
			return ""
		}
		// A git status beside this rewrites the files' stat data alone.
		if !errors.Is(err, errRewritten) || try == 3 {
			return left + err.Error()
		}
	}
}

// replace writes c over the index while that is still the bytes now, as git does:
// to its lock, which is then renamed over it. No command runs while the lock is
// there, so an interrupt leaves none behind.
func (c *indexCopy) replace(now []byte) error {
	return git.UnlessInterrupted(func() (err error) {
		info, err := os.Stat(c.index)
		if err != nil {
			return err
		}
		f, err := os.OpenFile(c.lock, os.O_CREATE|os.O_EXCL|os.O_WRONLY, info.Mode().Perm())
		if errors.Is(err, os.ErrExist) {
			return errors.New(indexLockedBy(c.lock))
		} else if err != nil {
			return err
		}
		defer func() {
			if err != nil {
				_ = os.Remove(c.lock)
			}
		}()
		_, err = f.Write(c.data)
		if err = errors.Join(err, f.Close()); err != nil {
			return err
		}
		if cur, err := os.ReadFile(c.index); err != nil {
			return err
		} else if !bytes.Equal(cur, now) {
			return errRewritten
		}
		// Its old time of writing too, by which git tells which files to look at.
		if err := os.Chtimes(c.lock, c.written, c.written); err != nil {
			return err
		}
		return os.Rename(c.lock, c.index)
	})
}
