package testkit

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/anlindstrom/wt/internal/commands/kit"
	"github.com/anlindstrom/wt/internal/quarantine"
	"github.com/anlindstrom/wt/internal/wtsync"
)

// quarantineDir is a new folder name next to the repository, on its volume.
func quarantineDir(t *testing.T, ctx *kit.Context) string {
	t.Helper()
	return filepath.Join(ctx.Repo.Parent, "trash", "q-"+strings.ReplaceAll(t.Name(), "/", "-"))
}

// TrashFor is the quarantine folder for the repository, made.
func TrashFor(t *testing.T, ctx *kit.Context) string {
	t.Helper()
	dir := quarantineDir(t, ctx)
	if err := os.MkdirAll(filepath.Dir(dir), 0o755); err != nil {
		t.Fatal(err)
	}
	return dir
}

// LoadRecord reads the quarantine record in dir.
func LoadRecord(t *testing.T, dir string) *quarantine.Record {
	t.Helper()
	r, err := quarantine.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// ErrCrash ends a run at a journal write, as a crash there would.
var ErrCrash = errors.New("crash")

// CrashAt is hooks that stop a run right after the journal write named
// point.
func CrashAt(point string) *quarantine.Hooks {
	return &quarantine.Hooks{AfterSave: func(_ *quarantine.Record, at string) error {
		if at == point {
			return ErrCrash
		}
		return nil
	}}
}

// WriteRemovalLock writes into gitDir the wt-sync.lock a removal running here
// as pid takes; gittest.DeadPID makes it one a killed removal left.
func WriteRemovalLock(t *testing.T, gitDir string, pid int) {
	t.Helper()
	host, err := os.Hostname()
	if err != nil {
		t.Fatal(err)
	}
	body := fmt.Sprintf("pid=%d\nstart=%d\nowner=x\nby=%s\nhost=%s\n",
		pid, time.Now().Unix(), wtsync.LockByRemoval, host)
	MustWrite(t, filepath.Join(gitDir, wtsync.LockName), body)
}
