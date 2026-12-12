// Package atomicfile replaces a file through a temporary one beside it and a
// rename, so a reader sees the whole of the old content or the whole of the
// new. Its two writes differ in what a power loss leaves.
package atomicfile

import (
	"fmt"
	"os"

	"github.com/anlindstrom/wt/internal/git"
)

// WriteDurable is for a file a later command decides from. The temporary
// file is fsynced before the rename: without that the rename can reach the
// disk before the bytes do, and a power loss then leaves a zero-length file.
// The temporary file is path + ".tmp". The rename is a git.UnlessInterrupted.
func WriteDurable(path string, data []byte) error {
	return write(path+".tmp", path, data, true)
}

// WriteUnsynced is for a file that is made again when it is lost, such as a
// cache or a pointer to a log. Nothing is fsynced, so a power loss may leave
// it empty. The temporary file carries the pid, so two processes that write
// the file at once do not share one. A signal's handler may call it.
func WriteUnsynced(path string, data []byte) error {
	return write(fmt.Sprintf("%s.%d.tmp", path, os.Getpid()), path, data, false)
}

// Remove deletes a file WriteDurable wrote, where it is there.
func Remove(path string) error { return git.RemoveUnlessInterrupted(path) }

// write puts data at path through tmp. A write that fails takes its
// temporary file with it.
func write(tmp, path string, data []byte, durable bool) (err error) {
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			_ = os.Remove(tmp)
		}
	}()
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return err
	}
	if durable {
		if err := f.Sync(); err != nil {
			_ = f.Close()
			return err
		}
	}
	if err := f.Close(); err != nil {
		return err
	}
	if durable {
		return git.UnlessInterrupted(func() error { return os.Rename(tmp, path) })
	}
	return os.Rename(tmp, path)
}
