package retire

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/anlindstrom/wt/internal/commands/kit"
	"github.com/anlindstrom/wt/internal/repo"
)

// idleness is whether a worktree has been left alone for as long as
// wt sweep --idle-for asks. The zero value asks nothing.
type idleness struct {
	// For is the age asked for, 0 for none.
	For time.Duration
	// LastUsed is when it was last used, and Ago how long before the reading.
	LastUsed time.Time
	Ago      time.Duration
	// Error is why that could not be read, "" when it was.
	Error string
}

// readIdle reads how long the worktree at path has been idle, when age asks.
func readIdle(path string, age time.Duration) idleness {
	if age == 0 {
		return idleness{}
	}
	at, err := lastUse(path)
	if err != nil {
		return idleness{For: age, Error: kit.OneLine(gitSaid(err))}
	}
	return idleness{For: age, LastUsed: at, Ago: time.Since(at)}
}

// kept is why the worktree is not idle yet, with its code; "" when it is, or
// nobody asked.
func (i idleness) kept() (code, why string) {
	switch {
	case i.Error != "":
		return KeptLastUseUnknown, "cannot tell when it was last used (" + i.Error + ")"
	case i.Ago < i.For:
		return KeptRecentlyUsed, i.countdown()
	}
	return "", ""
}

// countdown is the wording of a use too recent, which changes as time passes.
func (i idleness) countdown() string {
	return fmt.Sprintf("used %s, %s left of --idle-for %s", kit.Ago(i.Ago), kit.Span(i.For-i.Ago), kit.Span(i.For))
}

// lastUse is the newest trace of work in the linked worktree at path: the newest
// entry of its HEAD's reflog, which a commit, a checkout, a reset and a rebase
// there each write (not always the last: a commit can carry an older date), and the time its index was written. A change that is still
// there makes the worktree dirty, which keeps it whatever its age. wt's own
// looks leave the index alone (--no-optional-locks).
func lastUse(path string) (time.Time, error) {
	admin, err := repo.AdminDir(path)
	if err != nil {
		return time.Time{}, err
	}
	moves, err := refMoves(path, "HEAD")
	if err != nil {
		return time.Time{}, err
	}
	var last time.Time
	for _, m := range moves {
		if at := time.Unix(m.at, 0); at.After(last) {
			last = at
		}
	}
	index, err := os.Stat(filepath.Join(admin, "index"))
	switch {
	case err == nil && index.ModTime().After(last):
		last = index.ModTime()
	case err != nil && !errors.Is(err, fs.ErrNotExist):
		return time.Time{}, err
	}
	if last.IsZero() {
		return time.Time{}, errors.New("it has no index and no reflog")
	}
	return last, nil
}

// tracesOf is the state of the files in a worktree's admin dir that a branch
// switch, a move of HEAD and a T3 Code thread setting it up write, and with
// index a git add: two that differ are a use between them.
func tracesOf(admin string, index bool) string {
	names := []string{"HEAD", "logs/HEAD", "reftable/tables.list", kit.ThreadsFile}
	if index {
		names = append(names, "index")
	}
	var b strings.Builder
	for _, name := range names {
		info, err := os.Stat(filepath.Join(admin, filepath.FromSlash(name)))
		if err != nil {
			fmt.Fprintf(&b, "%s: %v\n", name, err)
			continue
		}
		fmt.Fprintf(&b, "%s: %d bytes at %d\n", name, info.Size(), info.ModTime().UnixNano())
	}
	return b.String()
}
