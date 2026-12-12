package wtsync

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
)

// snapped is one entry of the checkout git does not track, as it was before a
// step.
type snapped struct {
	path string
	mode fs.FileMode
	link string
	mod  time.Time
	// sameAs is the path of an earlier entry this one is a hard link to.
	sameAs string
}

// snapshot is the checkout as it was before the step run: HEAD at head, and
// what git does not track kept under dir.
type snapshot struct {
	head, run string
	// headOnly says the checkout said nothing already, so only head was kept.
	headOnly bool
	dir      string
	entries  []snapped
	// err is why what git does not track could not be kept.
	err error
}

// snapshotCheckout keeps the checkout, with HEAD at head, ahead of the step
// run, for putBackCheckout should the step fail. A snapshot that cannot be
// taken matters only then.
func (l *checkLook) snapshotCheckout(d *driver, head, run string) *snapshot {
	if l == nil {
		return nil
	}
	s := &snapshot{head: head, run: run, headOnly: l.dirty != ""}
	if s.headOnly {
		return s
	}
	l.snapshots++
	s.dir = filepath.Join(l.root, fmt.Sprintf("snapshot-%d", l.snapshots))
	s.err = l.copyUntracked(s, d.req.Path)
	// An interrupt that removed the scratch under it stops here.
	_ = whileTempDir(l.made, func() error { return nil })
	return s
}

// putBackCheckout puts the checkout back as s has it, and drops s. Where it
// cannot, every later result is indeterminate.
func (l *checkLook) putBackCheckout(d *driver, s *snapshot) {
	if l == nil {
		return
	}
	if s.headOnly {
		_, _ = d.git("reset", "-q", "--hard", s.head)
		return
	}
	defer l.dropSnapshot(s)
	why := s.err
	if err := l.restoreFrom(d, s); err != nil && why == nil {
		why = err
	}
	if why != nil {
		l.dirty = fmt.Sprintf("the checkout could not be put back after %q failed: %s", s.run, kitOneLine(why.Error()))
	}
}

// dropSnapshot forgets a snapshot nothing more is put back from.
func (l *checkLook) dropSnapshot(s *snapshot) {
	if l != nil && !s.headOnly {
		_ = removeTree(s.dir)
	}
}

// copyUntracked keeps in s what git does not track in checkout.
func (l *checkLook) copyUntracked(s *snapshot, checkout string) error {
	out, err := gitEnv(checkout, nil, nil, "ls-files", "-z")
	if err != nil {
		return err
	}
	tracked := map[string]bool{}
	for _, p := range strings.Split(out, "\x00") {
		tracked[filepath.FromSlash(p)] = true
	}
	// The files with more than one name, and how many of the names are
	// untracked ones of the checkout.
	type linked struct {
		first       string
		seen, names uint64
	}
	links := map[string]*linked{}
	if err := filepath.WalkDir(checkout, func(path string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(checkout, path)
		if err != nil || rel == "." {
			return err
		}
		if rel == ".git" {
			return filepath.SkipDir
		}
		if tracked[rel] {
			return nil
		}
		info, err := e.Info()
		if err != nil {
			return err
		}
		entry := snapped{path: rel, mode: info.Mode(), mod: info.ModTime()}
		switch {
		case entry.mode.IsDir():
		case entry.mode&fs.ModeSymlink != 0:
			if entry.link, err = os.Readlink(path); err != nil {
				return err
			}
		case entry.mode.IsRegular():
			if st, ok := info.Sys().(*syscall.Stat_t); ok && st.Nlink > 1 {
				id := fmt.Sprint(st.Dev, ":", st.Ino)
				if group := links[id]; group != nil {
					group.seen++
					entry.sameAs = group.first
					s.entries = append(s.entries, entry)
					return nil
				}
				links[id] = &linked{first: rel, seen: 1, names: uint64(st.Nlink)}
			}
			if err := whileTempDir(l.made, func() error { return copyFile(path, filepath.Join(s.dir, rel), 0o600) }); err != nil {
				return err
			}
		default:
			return fmt.Errorf("%s is neither a file, a directory nor a link", rel)
		}
		s.entries = append(s.entries, entry)
		return nil
	}); err != nil {
		return err
	}
	for _, group := range links {
		if group.seen != group.names {
			return fmt.Errorf("%s has a hard link the snapshot cannot keep, to a tracked file or one outside the checkout", group.first)
		}
	}
	return nil
}

func (l *checkLook) restoreFrom(d *driver, s *snapshot) error {
	if err := whileTempDir(l.made, func() error { makeWritable(d.req.Path); return nil }); err != nil {
		return err
	}
	for _, args := range [][]string{{"update-ref", "--no-deref", "HEAD", s.head}, {"reset", "-q", "--hard", s.head}} {
		if _, err := d.git(args...); err != nil {
			return err
		}
	}
	// What cannot be snapshotted is not removed either: it is still what a
	// later step would read.
	if s.err != nil {
		return nil
	}
	if _, err := d.git("clean", "-ffdxq"); err != nil {
		return err
	}
	for _, e := range s.entries {
		to := filepath.Join(d.req.Path, e.path)
		err := whileTempDir(l.made, func() error {
			switch {
			case e.mode.IsDir():
				return os.MkdirAll(to, 0o755)
			case e.mode&fs.ModeSymlink != 0:
				if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
					return err
				}
				return os.Symlink(e.link, to)
			}
			if e.sameAs != "" {
				return os.Link(filepath.Join(d.req.Path, e.sameAs), to)
			}
			if err := copyFile(filepath.Join(s.dir, e.path), to, 0o600); err != nil {
				return err
			}
			return errors.Join(os.Chmod(to, e.mode.Perm()), os.Chtimes(to, e.mod, e.mod))
		})
		if err != nil {
			return err
		}
	}
	// Directories last: a read-only one takes nothing more.
	for _, e := range slices.Backward(s.entries) {
		if e.mode.IsDir() {
			if err := os.Chmod(filepath.Join(d.req.Path, e.path), e.mode.Perm()); err != nil {
				return err
			}
		}
	}
	return nil
}

func copyFile(from, to string, mode fs.FileMode) (err error) {
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()
	if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
		return err
	}
	out, err := os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, out.Close()) }()
	_, err = io.Copy(out, in)
	return err
}
