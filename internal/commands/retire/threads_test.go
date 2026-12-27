package retire

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/anlindstrom/wt/internal/agents"
	"github.com/anlindstrom/wt/internal/commands/kit"
	"github.com/anlindstrom/wt/internal/commands/provision"
	"github.com/anlindstrom/wt/internal/commands/provision/provisiontest"
	"github.com/anlindstrom/wt/internal/commands/testkit"
)

// setUpBy runs wt setup in the worktree at path from each of the threads.
func setUpBy(t *testing.T, ctx *kit.Context, path string, threads ...string) {
	t.Helper()
	for _, id := range threads {
		t.Setenv("T3CODE_THREAD_ID", id)
		if err := provision.Setup(ctx, path, provision.SetupOptions{SkipBuild: true, NoCache: true}, io.Discard); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("T3CODE_THREAD_ID", "")
}

// recordThreads notes threads on the worktree at path, as wt setup run from
// each of them does.
func recordThreads(t *testing.T, path string, threads ...string) {
	t.Helper()
	testkit.WriteFile(t, testkit.GitDirFor(t, path), "wt-t3-threads", strings.Join(threads, "\n")+"\n")
}

// t3Has has ctx's T3 Code know threads, each by its id, and counts the questions.
func t3Has(ctx *kit.Context, threads map[string]agents.T3Thread) *atomic.Int32 {
	asked := new(atomic.Int32)
	testkit.AgentsOf(ctx).Thread = func(id string) (agents.T3Thread, error) {
		asked.Add(1)
		return threads[id], nil
	}
	return asked
}

func removeErr(ctx *kit.Context, path string, opts RemoveOptions) error {
	opts.Agents = []agents.Agent{}
	return RemoveAt(ctx, path, opts, io.Discard)
}

// T3 Code stops the agent of a quiet thread, and then no session is listed in
// its worktree. The thread is asked about, and an open one is an idle session.
func TestRemoveRefusesAWorktreeWithAnOpenThread(t *testing.T) {
	// Not parallel: sets T3CODE_THREAD_ID.
	ctx, path := provisiontest.SafetyWorktree(t, "feat/quiet")
	setUpBy(t, ctx, path, "t-open", "t-settled", "t-open")
	if got := kit.RecordedThreads(path); !slices.Equal(got, []string{"t-open", "t-settled"}) {
		t.Fatalf("recorded = %q", got)
	}
	t3Has(ctx, map[string]agents.T3Thread{
		"t-open":    {Title: "Quiet work", Worktree: path, Open: true},
		"t-settled": {Title: "Done work", Worktree: path},
	})
	err := removeErr(ctx, path, RemoveOptions{})
	if err == nil || !strings.Contains(err.Error(), "open T3 Code thread Quiet work (idle) in it") || !testkit.Exists(path) {
		t.Fatalf("want the open thread to refuse the removal, got %v", err)
	}
	if err := removeErr(ctx, path, RemoveOptions{Force: kit.ForceIdleSessions}); err != nil || testkit.Exists(path) {
		t.Errorf("--force=idle-sessions goes past it, got %v", err)
	}
}

func TestRemoveGoesPastThreadsThatAreNotThere(t *testing.T) {
	t.Parallel()
	for name, thread := range map[string]agents.T3Thread{
		"settled":         {Worktree: "HERE"},
		"moved elsewhere": {Worktree: "/somewhere/else", Open: true},
		"in the main one": {Open: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx, path := provisiontest.SafetyWorktree(t, "feat/quiet")
			recordThreads(t, path, "t-1")
			if thread.Worktree == "HERE" {
				thread.Worktree = path
			}
			t3Has(ctx, map[string]agents.T3Thread{"t-1": thread})
			if err := removeErr(ctx, path, RemoveOptions{}); err != nil || testkit.Exists(path) {
				t.Errorf("want it removed, got %v", err)
			}
		})
	}
}

// The thread wt runs in does not hold its own worktree.
func TestRemoveGoesPastTheCallersOwnThread(t *testing.T) {
	// Not parallel: sets T3CODE_THREAD_ID.
	ctx, path := provisiontest.SafetyWorktree(t, "feat/quiet")
	recordThreads(t, path, "t-1")
	t.Setenv("T3CODE_THREAD_ID", "t-1")
	t3Has(ctx, map[string]agents.T3Thread{"t-1": {Worktree: path, Open: true}})
	if err := removeErr(ctx, path, RemoveOptions{}); err != nil || testkit.Exists(path) {
		t.Errorf("want it removed, got %v", err)
	}
}

// Not knowing whether a thread is open is said, and refuses nothing.
func TestRemoveSaysWhenT3CannotBeAsked(t *testing.T) {
	t.Parallel()
	ctx, path := provisiontest.SafetyWorktree(t, "feat/quiet")
	recordThreads(t, path, "t-1", "t-2")
	testkit.AgentsOf(ctx).Thread = func(string) (agents.T3Thread, error) { return agents.T3Thread{}, errors.New("no server") }
	var warned bytes.Buffer
	ctx.Warn = &warned
	if err := removeErr(ctx, path, RemoveOptions{}); err != nil {
		t.Fatal(err)
	}
	if got := warned.String(); strings.Count(got, "could not ask T3 Code") != 1 || !strings.Contains(got, "no server") {
		t.Errorf("warned %q", got)
	}
}

// Going past a failed session listing does not go past an open thread, which
// has a name of its own to go past it by.
func TestRemoveNamesAnOpenThreadWhenTheListingFailed(t *testing.T) {
	t.Parallel()
	ctx, path := provisiontest.SafetyWorktree(t, "feat/quiet")
	recordThreads(t, path, "t-1")
	t3Has(ctx, map[string]agents.T3Thread{"t-1": {Title: "Quiet work", Worktree: path, Open: true}})
	opts := RemoveOptions{AgentsErr: errors.New("claude did not answer"), Force: kit.ForceSessionsUnknown}
	err := RemoveAt(ctx, path, opts, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "Quiet work") || !testkit.Exists(path) {
		t.Fatalf("want the open thread to refuse the removal, got %v", err)
	}
}

// T3 may report the folder by another path than git does.
func TestRemoveKnowsAThreadsFolderThroughASymlink(t *testing.T) {
	t.Parallel()
	ctx, path := provisiontest.SafetyWorktree(t, "feat/quiet")
	recordThreads(t, path, "t-1")
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(path, link); err != nil {
		t.Fatal(err)
	}
	t3Has(ctx, map[string]agents.T3Thread{"t-1": {Title: "Quiet work", Worktree: link, Open: true}})
	if err := removeErr(ctx, path, RemoveOptions{}); err == nil || !testkit.Exists(path) {
		t.Errorf("want the open thread to refuse the removal, got %v", err)
	}
}

// Each worktree a sweep could not ask about is named, once.
func TestSweepSaysForEachWorktreeWhenT3CannotBeAsked(t *testing.T) {
	t.Parallel()
	ctx, _, _ := testkit.SweepRepo(t)
	paths := []string{provisiontest.MergedWorktree(t, ctx, "feat/one"), provisiontest.MergedWorktree(t, ctx, "feat/two")}
	for _, path := range paths {
		recordThreads(t, path, "t-1")
	}
	testkit.AgentsOf(ctx).Thread = func(string) (agents.T3Thread, error) { return agents.T3Thread{}, errors.New("no server") }
	var warned bytes.Buffer
	ctx.Warn = &warned
	if err := Sweep(ctx, SweepOptions{Yes: true, Agents: []agents.Agent{}}, io.Discard); err != nil {
		t.Fatal(err)
	}
	for _, path := range paths {
		if strings.Count(warned.String(), path) != 1 {
			t.Errorf("want %s named once:\n%s", path, warned.String())
		}
	}
}

// A thread reopened while the question stands, or after it, stops the removal.
func TestRemoveStopsForAThreadReopenedMeanwhile(t *testing.T) {
	t.Parallel()
	for name, during := range map[string]func(reopen func()) RemoveOptions{
		"the question": func(reopen func()) RemoveOptions {
			return RemoveOptions{Confirm: func(Plan) bool { reopen(); return true }}
		},
		"the last look": func(reopen func()) RemoveOptions {
			return RemoveOptions{Relist: func() ([]agents.Agent, error) { reopen(); return nil, nil }}
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx, path := provisiontest.SafetyWorktree(t, "feat/quiet")
			recordThreads(t, path, "t-1")
			threads := map[string]agents.T3Thread{}
			t3Has(ctx, threads)
			err := removeErr(ctx, path, during(func() {
				threads["t-1"] = agents.T3Thread{Title: "Back again", Worktree: path, Open: true}
			}))
			if err == nil || !testkit.Exists(path) {
				t.Errorf("want the reopened thread to stop it, got %v", err)
			}
		})
	}
}

// A session that is there may be the thread's own, so T3 is not asked and it
// is counted once.
func TestRemoveDoesNotAskAboutThreadsWhereASessionIs(t *testing.T) {
	t.Parallel()
	ctx, path := provisiontest.SafetyWorktree(t, "feat/quiet")
	recordThreads(t, path, "t-1")
	asked := t3Has(ctx, nil)
	err := RemoveAt(ctx, path, RemoveOptions{Agents: []agents.Agent{AgentIn(t, path, "here", true)}}, io.Discard)
	if err == nil || asked.Load() != 0 {
		t.Errorf("got %v after %d questions", err, asked.Load())
	}
}

func TestSweepKeepsAWorktreeWithAnOpenThread(t *testing.T) {
	t.Parallel()
	ctx, _, _ := testkit.SweepRepo(t)
	quiet, done := provisiontest.MergedWorktree(t, ctx, "feat/quiet"), provisiontest.MergedWorktree(t, ctx, "feat/done")
	recordThreads(t, quiet, "t-open")
	recordThreads(t, done, "t-settled")
	t3Has(ctx, map[string]agents.T3Thread{
		"t-open":    {Title: "Quiet work", Worktree: quiet, Open: true},
		"t-settled": {Title: "Done work", Worktree: done},
	})
	var out bytes.Buffer
	if err := Sweep(ctx, SweepOptions{Yes: true, Agents: []agents.Agent{}}, &out); err != nil {
		t.Fatalf("Sweep: %v\n%s", err, out.String())
	}
	if !testkit.Exists(quiet) || testkit.Exists(done) || !strings.Contains(out.String(), "open T3 Code thread Quiet work") {
		t.Errorf("want the open thread's worktree kept and the other gone:\n%s", out.String())
	}
}

// A thread opened after a sweep removed its first worktree keeps the next one,
// and is named.
func TestSweepKeepsAWorktreeWhoseThreadReopensMeanwhile(t *testing.T) {
	t.Parallel()
	ctx, _, _ := testkit.SweepRepo(t)
	paths := []string{provisiontest.MergedWorktree(t, ctx, "feat/one"), provisiontest.MergedWorktree(t, ctx, "feat/two")}
	recordThreads(t, paths[0], "0")
	recordThreads(t, paths[1], "1")
	testkit.AgentsOf(ctx).Thread = func(id string) (agents.T3Thread, error) {
		own, other := paths[0], paths[1]
		if id == "1" {
			own, other = other, own
		}
		return agents.T3Thread{Title: "Back again", Worktree: own, Open: !testkit.Exists(other)}, nil
	}
	var out bytes.Buffer
	_ = Sweep(ctx, SweepOptions{Yes: true, Agents: []agents.Agent{}}, &out)
	if testkit.Exists(paths[0]) == testkit.Exists(paths[1]) || !strings.Contains(out.String(), "open T3 Code thread Back again") {
		t.Errorf("want one removed and the other kept for its thread:\n%s", out.String())
	}
}

// A sweep's threads are asked about together: each question here waits for
// the other to have been put.
func TestSweepAsksAboutThreadsSideBySide(t *testing.T) {
	t.Parallel()
	ctx, _, _ := testkit.SweepRepo(t)
	recordThreads(t, provisiontest.MergedWorktree(t, ctx, "feat/one"), "t-1")
	recordThreads(t, provisiontest.MergedWorktree(t, ctx, "feat/two"), "t-2")
	var asked atomic.Int32
	both := make(chan struct{})
	testkit.AgentsOf(ctx).Thread = func(string) (agents.T3Thread, error) {
		if asked.Add(1) == 2 {
			close(both)
		}
		select {
		case <-both:
		case <-time.After(20 * time.Second):
			t.Error("the second question waited for the first answer")
		}
		return agents.T3Thread{}, nil
	}
	if err := Sweep(ctx, SweepOptions{DryRun: true, Agents: []agents.Agent{}}, io.Discard); err != nil {
		t.Fatal(err)
	}
}
