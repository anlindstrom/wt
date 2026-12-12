package quarantine

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"

	"github.com/anlindstrom/wt/internal/git"
)

// Identity is what a rename keeps of a directory: its device and inode.
type Identity struct {
	Device uint64
	Inode  uint64
}

// Identify reads path's device and inode, without following a final
// symlink.
func Identify(path string) (Identity, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return Identity{}, err
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return Identity{}, fmt.Errorf("cannot read the device of %s", path)
	}
	// Dev is an int32 on darwin and a uint64 on linux; a device number is
	// never negative.
	return Identity{Device: uint64(st.Dev), Inode: st.Ino}, nil //nolint:gosec,unconvert,nolintlint
}

// DeviceOf is the device path leads to, following symlinks: a folder
// that is a symlink onto another volume is on that volume. Hooks.DeviceOf
// stands in for it.
func DeviceOf(path string) (uint64, error) {
	info, err := os.Stat(path)
	if err != nil {
		return 0, err
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, fmt.Errorf("cannot read the device of %s", path)
	}
	return uint64(st.Dev), nil //nolint:gosec,unconvert,nolintlint // as in Identify
}

// Check is everything that refuses a quarantine into dir before anything
// changes: dir must be new, its parent there, and every path to be moved on
// the parent's volume, because a rename across volumes is a copy and a
// delete. h is nil but in tests.
func Check(dir string, h *Hooks, paths ...string) error {
	if _, err := os.Lstat(dir); err == nil {
		return fmt.Errorf("%s is there already: a worktree is moved only into a new folder", dir)
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if q := InsideQuarantine(dir); q != "" {
		return fmt.Errorf("%s is inside %s, a folder a worktree was moved to: a purge of that one would delete it", dir, q)
	}
	parent := filepath.Dir(dir)
	info, err := os.Stat(parent)
	if err != nil {
		return fmt.Errorf("the folder %s would go in is not there: %w", dir, err)
	}
	if !info.IsDir() {
		return fmt.Errorf("%s is not a folder", parent)
	}
	want, err := h.deviceOf(parent)
	if err != nil {
		return err
	}
	for _, p := range paths {
		dev, err := h.deviceOf(p)
		if err != nil {
			return err
		}
		if dev != want {
			return fmt.Errorf("%s is on another volume than %s: the move only renames, never copies", p, parent)
		}
	}
	return nil
}

// Move renames from to to, and refuses when anything is at to: a plain
// rename(2) would replace an empty directory there. An error after the
// rename — the fsync that makes it durable — does not undo it. h is nil but
// in tests.
func Move(from, to string, h *Hooks) error { return MoveThen(from, to, nil, h) }

// MoveThen is Move, and calls moved, unless it is nil, once the rename is done:
// no signal ends wt between the two.
func MoveThen(from, to string, moved func(), h *Hooks) error {
	if _, err := os.Lstat(to); err == nil {
		return fmt.Errorf("%s is there already", to)
	}
	var afterMove error // what failed once the directory had moved
	if err := git.UnlessInterrupted(func() error {
		if err := renameNoReplace(from, to); err != nil {
			return err
		}
		afterMove = h.afterRename(to)
		if moved != nil {
			moved()
		}
		return nil
	}); err != nil {
		return fmt.Errorf("move %s to %s: %w", from, to, err)
	}
	// From here the directory has moved, whatever is returned: a caller
	// reads where it is with Locate rather than from the error.
	if afterMove == nil {
		afterMove = syncDir(filepath.Dir(to))
	}
	if afterMove != nil {
		return fmt.Errorf("moved %s to %s, but: %w", from, to, afterMove)
	}
	return nil
}
