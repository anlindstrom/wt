package kit

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/anlindstrom/wt/internal/agents"
	"github.com/anlindstrom/wt/internal/git"
	"github.com/anlindstrom/wt/internal/repo"
)

// ThreadsFile is the file in a worktree's own git dir that lists the T3 Code threads that
// have run `wt setup` there, one id a line. Several threads can share a worktree.
const ThreadsFile = "wt-t3-threads"

// callerThread is the T3 Code thread this process runs in, "" outside one.
func callerThread() string { return strings.TrimSpace(os.Getenv("T3CODE_THREAD_ID")) }

// RecordThread notes the thread wt runs in on the linked worktree at path.
func RecordThread(path string) error {
	id := callerThread()
	if id == "" {
		return nil
	}
	// A record that cannot be read fails the write below, which says why.
	if recorded, _ := RecordedThreads(path); slices.Contains(recorded, id) {
		return nil
	}
	admin, err := repo.AdminDir(path)
	if err != nil {
		return nil //nolint:nilerr // the main checkout, which nothing removes
	}
	return git.UnlessInterrupted(func() error {
		f, err := os.OpenFile(filepath.Join(admin, ThreadsFile), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644) //nolint:gosec // in the worktree's git dir
		if err != nil {
			return err
		}
		_, err = f.WriteString(id + "\n")
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		return err
	})
}

// RecordedThreads is the threads noted on the worktree at path, in the order
// they came; none noted is no error.
func RecordedThreads(path string) ([]string, error) {
	admin, err := repo.AdminDir(path)
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(filepath.Join(admin, ThreadsFile)) //nolint:gosec // in the worktree's git dir
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	return strings.Fields(string(data)), err
}

// Threads is what T3 Code says of the threads noted on one worktree.
type Threads struct {
	// Open are those still open and still at work there, as sessions.
	Open agents.Sessions
	// Err is why T3 could not be asked about one of them, or which they are
	// could not be read; nil when it answered for all.
	Err error
}

// OpenThreads is, for each of paths, what T3 Code says of the threads noted
// there. The thread wt runs in is left out, as the session wt runs under is.
// All of them are asked about at once. A thread T3 does not know, and a
// machine without T3, hold no worktree and are a warning; any other failure is
// the worktree's Err.
func (c *Context) OpenThreads(paths ...string) map[string]Threads {
	type answer struct {
		path, id string
		thread   agents.T3Thread
		err      error
	}
	found := map[string]Threads{}
	var asked []*answer
	for _, path := range paths {
		recorded, err := RecordedThreads(path)
		if err != nil {
			found[path] = Threads{Err: err}
		}
		for _, id := range recorded {
			if id != callerThread() {
				asked = append(asked, &answer{path: path, id: id})
			}
		}
	}
	read := c.agents().Thread
	var wg sync.WaitGroup
	slots := make(chan struct{}, 8)
	for _, a := range asked {
		wg.Add(1)
		go func() {
			defer wg.Done()
			slots <- struct{}{}
			a.thread, a.err = read(a.id)
			<-slots
		}()
	}
	wg.Wait()
	for _, a := range asked {
		on := found[a.path]
		switch {
		case a.err != nil && !holdsNothing(a.err):
			on.Err = a.err
		case a.err != nil:
			c.Warnf(WarnT3+" "+a.path, "could not ask T3 Code whether a thread is still open in %s: %v", a.path, a.err)
		case a.thread.Open && a.thread.Worktree != "" && repo.SamePath(a.thread.Worktree, a.path):
			on.Open = append(on.Open, a.thread.Session(a.id))
		}
		found[a.path] = on
	}
	return found
}

// holdsNothing reports a failed question about a thread that would fail for
// ever: T3 has no such thread, or was never on this machine. A T3 that is here
// with no t3 on the PATH, as in a launchd job, is one that was not asked.
func holdsNothing(err error) bool {
	return errors.Is(err, agents.ErrThreadUnknown) || errors.Is(err, agents.ErrNoT3) && t3NeverHere()
}
