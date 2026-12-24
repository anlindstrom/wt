package kit

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/anlindstrom/wt/internal/agents"
	"github.com/anlindstrom/wt/internal/git"
	"github.com/anlindstrom/wt/internal/repo"
)

// threadsFile, in a worktree's own git dir, lists the T3 Code threads that
// have run `wt setup` there, one id a line. Several threads can share a worktree.
const threadsFile = "wt-t3-threads"

// callerThread is the T3 Code thread this process runs in, "" outside one.
func callerThread() string { return strings.TrimSpace(os.Getenv("T3CODE_THREAD_ID")) }

// RecordThread notes the thread wt runs in on the linked worktree at path.
func RecordThread(path string) error {
	id := callerThread()
	if id == "" || slices.Contains(RecordedThreads(path), id) {
		return nil
	}
	admin, err := repo.AdminDir(path)
	if err != nil {
		return nil //nolint:nilerr // the main checkout, which nothing removes
	}
	return git.UnlessInterrupted(func() error {
		f, err := os.OpenFile(filepath.Join(admin, threadsFile), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644) //nolint:gosec // in the worktree's git dir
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
// they came.
func RecordedThreads(path string) []string {
	admin, err := repo.AdminDir(path)
	if err != nil {
		return nil
	}
	data, err := os.ReadFile(filepath.Join(admin, threadsFile)) //nolint:gosec // in the worktree's git dir
	if err != nil {
		return nil
	}
	return strings.Fields(string(data))
}

// OpenThreads is, for each of paths, the T3 Code threads noted there that are
// still open and still work there, as sessions. The thread wt runs in is left
// out, as the session wt runs under is. All of them are asked about at once,
// and a T3 that cannot be asked is a warning for each worktree: not knowing refuses nothing.
func (c *Context) OpenThreads(paths ...string) map[string]agents.Sessions {
	type answer struct {
		path, id string
		thread   agents.T3Thread
		err      error
	}
	var asked []*answer
	for _, path := range paths {
		for _, id := range RecordedThreads(path) {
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
	open := map[string]agents.Sessions{}
	for _, a := range asked {
		switch {
		case a.err != nil:
			c.Warnf(WarnT3+" "+a.path, "could not ask T3 Code whether a thread is still open in %s: %v", a.path, a.err)
		case a.thread.Open && a.thread.Worktree != "" && repo.SamePath(a.thread.Worktree, a.path):
			open[a.path] = append(open[a.path], a.thread.Session(a.id))
		}
	}
	return open
}
