package retire

import (
	"bytes"
	"encoding/json"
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
	if got, _ := kit.RecordedThreads(path); !slices.Equal(got, []string{"t-open", "t-settled"}) {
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

// t3Fails has ctx's T3 Code answer every question with err.
func t3Fails(ctx *kit.Context, err error) {
	testkit.AgentsOf(ctx).Thread = func(string) (agents.T3Thread, error) { return agents.T3Thread{}, err }
}

var errT3Slow = errors.New("t3 did not answer in 5s")

// Not knowing whether a thread is open is not knowing whether a session is
// there: it refuses, and only sessions-unknown goes past it.
func TestRemoveRefusesWhenT3CannotBeAsked(t *testing.T) {
	t.Parallel()
	ctx, path := provisiontest.SafetyWorktree(t, "feat/quiet")
	recordThreads(t, path, "t-1", "t-2")
	t3Fails(ctx, errT3Slow)
	err := removeErr(ctx, path, RemoveOptions{Force: kit.ForceAll &^ kit.ForceSessionsUnknown})
	if err == nil || !testkit.Exists(path) || strings.Count(err.Error(), "cannot ask T3 Code") != 1 ||
		!strings.Contains(err.Error(), errT3Slow.Error()) {
		t.Fatalf("want the unanswered question to refuse the removal, got %v", err)
	}
	if err := removeErr(ctx, path, RemoveOptions{}); err == nil || !strings.Contains(err.Error(), "--force=sessions-unknown") {
		t.Errorf("want the refusal to name what goes past it, got %v", err)
	}
	if err := removeErr(ctx, path, RemoveOptions{Force: kit.ForceSessionsUnknown}); err != nil || testkit.Exists(path) {
		t.Errorf("--force=sessions-unknown goes past it, got %v", err)
	}
}

// T3 answering the plan and not the last look is not an answer.
func TestRemoveRefusesWhenT3CannotBeAskedAtTheLastLook(t *testing.T) {
	t.Parallel()
	ctx, path := provisiontest.SafetyWorktree(t, "feat/quiet")
	recordThreads(t, path, "t-1")
	t3Has(ctx, nil)
	err := removeErr(ctx, path, RemoveOptions{Relist: func() ([]agents.Agent, error) {
		t3Fails(ctx, errT3Slow)
		return nil, nil
	}})
	if err == nil || !strings.Contains(err.Error(), "cannot ask T3 Code") || !testkit.Exists(path) {
		t.Errorf("want the unanswered question to refuse the removal, got %v", err)
	}
}

// A thread that is gone, or a machine T3 is not on, holds no worktree for
// ever: a warning says it could not be told. A T3 that is here, with no t3 on
// the PATH, as under launchd, was not asked.
func TestRemoveAndT3sThatCannotHoldAThread(t *testing.T) {
	// Not parallel: sets T3CODE_HOME.
	for name, c := range map[string]struct {
		err       error
		installed bool
		refuses   bool
	}{
		"no such thread":             {agents.ErrThreadUnknown, true, false},
		"no T3 here":                 {agents.ErrNoT3, false, false},
		"T3 here, but not on a PATH": {agents.ErrNoT3, true, true},
	} {
		t.Run(name, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("T3CODE_HOME", home)
			if c.installed {
				if err := os.Mkdir(filepath.Join(home, "userdata"), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			ctx, path := provisiontest.SafetyWorktree(t, "feat/quiet")
			recordThreads(t, path, "t-1")
			t3Fails(ctx, c.err)
			var warned bytes.Buffer
			ctx.Warn = &warned
			err := removeErr(ctx, path, RemoveOptions{})
			if (err != nil) != c.refuses || testkit.Exists(path) != c.refuses {
				t.Errorf("refuses = %v, want %v", err, c.refuses)
			}
			if !c.refuses && strings.Count(warned.String(), c.err.Error()) != 1 {
				t.Errorf("warned %q", warned.String())
			}
		})
	}
}

// Whatever way the question fails, it is not an answer: an error with no
// words, a record that cannot be read, a data folder that cannot be looked in.
func TestRemoveRefusesWhateverKeepsT3FromAnswering(t *testing.T) {
	// Not parallel: sets T3CODE_HOME.
	for name, breakIt := range map[string]func(t *testing.T, ctx *kit.Context, path string){
		"an error with no words": func(_ *testing.T, ctx *kit.Context, _ string) { t3Fails(ctx, errors.New("")) },
		"an unreadable record": func(t *testing.T, _ *kit.Context, path string) {
			record := filepath.Join(testkit.GitDirFor(t, path), "wt-t3-threads")
			// A folder in its place: a mode would not stop root.
			if err := errors.Join(os.Remove(record), os.Mkdir(record, 0o755)); err != nil {
				t.Fatal(err)
			}
		},
		"a data folder it cannot look in": func(t *testing.T, ctx *kit.Context, _ string) {
			file := filepath.Join(t.TempDir(), "file")
			testkit.MustWrite(t, file, "")
			t.Setenv("T3CODE_HOME", file)
			t3Fails(ctx, agents.ErrNoT3)
		},
	} {
		t.Run(name, func(t *testing.T) {
			ctx, path := provisiontest.SafetyWorktree(t, "feat/quiet")
			recordThreads(t, path, "t-1")
			t3Has(ctx, nil)
			breakIt(t, ctx, path)
			err := removeErr(ctx, path, RemoveOptions{})
			if err == nil || !strings.Contains(err.Error(), "cannot ask T3 Code") || !testkit.Exists(path) {
				t.Errorf("want it refused, got %v", err)
			}
		})
	}
}

// The plan's --json has it where a failed session listing is.
func TestRemovePlanJSONSaysWhenT3CannotBeAsked(t *testing.T) {
	t.Parallel()
	ctx, path := provisiontest.SafetyWorktree(t, "feat/quiet")
	recordThreads(t, path, "t-1")
	t3Fails(ctx, errT3Slow)
	var out bytes.Buffer
	err := RemovePlanJSON(ctx, RemoveTarget{Path: path}, RemoveOptions{Agents: []agents.Agent{}}, &out, io.Discard)
	testkit.ValidateJSON(t, "remove-plan", out.Bytes())
	var p RemovePlanOutput
	if jerr := json.Unmarshal(out.Bytes(), &p); jerr != nil {
		t.Fatal(jerr)
	}
	if err == nil || p.Token != nil || p.SessionsError == nil || !strings.Contains(*p.SessionsError, errT3Slow.Error()) ||
		len(p.Problems) != 1 || p.Problems[0].Code != KeptSessionsUnknown || *p.Problems[0].ForceWith != "sessions-unknown" {
		t.Errorf("%v\n%s", err, out.String())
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

// A sweep keeps each worktree T3 could not be asked about, and its row says
// what to do; the others go.
func TestSweepKeepsAWorktreeT3CannotBeAskedAbout(t *testing.T) {
	t.Parallel()
	ctx, _, _ := testkit.SweepRepo(t)
	one, two := provisiontest.MergedWorktree(t, ctx, "feat/one"), provisiontest.MergedWorktree(t, ctx, "feat/two")
	plain := provisiontest.MergedWorktree(t, ctx, "feat/plain")
	recordThreads(t, one, "t-1")
	recordThreads(t, two, "t-2")
	t3Fails(ctx, errT3Slow)
	var out bytes.Buffer
	if err := Sweep(ctx, SweepOptions{Yes: true, Agents: []agents.Agent{}}, &out); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if !testkit.Exists(one) || !testkit.Exists(two) || testkit.Exists(plain) {
		t.Errorf("want the two T3 was not asked about kept, and the other gone:\n%s", out.String())
	}
	for _, work := range []string{"one", "two"} {
		if want := "cannot ask T3 Code whether a thread is still open in it (" + errT3Slow.Error() +
			"); sweep again, or wt remove " + work + " --force=sessions-unknown"; !strings.Contains(out.String(), want) {
			t.Errorf("want %q in:\n%s", want, out.String())
		}
	}
}

// T3 answering the plan and going quiet at any later look keeps what is left.
func TestSweepKeepsAWorktreeT3StopsAnsweringAbout(t *testing.T) {
	t.Parallel()
	// The plan and the fresh plan ask about both threads; then come the
	// first worktree's last look, the second's re-read and its last look.
	for name, answers := range map[string]int32{"the fresh plan": 2, "the first's last look": 4, "the second's re-read": 5, "the second's last look": 6} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx, _, _ := testkit.SweepRepo(t)
			paths := []string{provisiontest.MergedWorktree(t, ctx, "feat/one"), provisiontest.MergedWorktree(t, ctx, "feat/two")}
			recordThreads(t, paths[0], "t-1")
			recordThreads(t, paths[1], "t-2")
			var asked atomic.Int32
			testkit.AgentsOf(ctx).Thread = func(string) (agents.T3Thread, error) {
				if asked.Add(1) > answers {
					return agents.T3Thread{}, errT3Slow
				}
				return agents.T3Thread{}, nil
			}
			var out bytes.Buffer
			err := Sweep(ctx, SweepOptions{Yes: true, Agents: []agents.Agent{}}, &out)
			if err == nil || testkit.Exists(paths[0]) != (answers < 5) || !testkit.Exists(paths[1]) ||
				!strings.Contains(out.String(), "cannot ask T3 Code") {
				t.Errorf("%v\n%s", err, out.String())
			}
		})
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

// Going past an idle session does not go past a thread nobody could ask
// about, which need not be that session's.
func TestRemovePastASessionStillNeedsAnAnswerAboutTheThreads(t *testing.T) {
	t.Parallel()
	ctx, path := provisiontest.SafetyWorktree(t, "feat/quiet")
	recordThreads(t, path, "t-1")
	t3Fails(ctx, errT3Slow)
	opts := RemoveOptions{Agents: []agents.Agent{AgentIn(t, path, "here", true)}, Force: kit.ForceIdleSessions}
	err := RemoveAt(ctx, path, opts, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "cannot ask T3 Code") || !testkit.Exists(path) {
		t.Fatalf("want the unanswered question to refuse the removal, got %v", err)
	}
	opts.Force |= kit.ForceSessionsUnknown
	if err := RemoveAt(ctx, path, opts, io.Discard); err != nil || testkit.Exists(path) {
		t.Errorf("both named go past both, got %v", err)
	}
}

// Nor past a thread with a turn under way, which is busy whatever the listed
// session is doing.
func TestRemovePastAnIdleSessionIsNotPastABusyThread(t *testing.T) {
	t.Parallel()
	ctx, path := provisiontest.SafetyWorktree(t, "feat/quiet")
	recordThreads(t, path, "t-1")
	threads := map[string]agents.T3Thread{"t-1": {Title: "At work", Worktree: path, Open: true, Running: true}}
	t3Has(ctx, threads)
	opts := RemoveOptions{Agents: []agents.Agent{AgentIn(t, path, "here", true)}}
	for _, force := range []kit.ForceSet{kit.ForceIdleSessions | kit.ForceSessionsUnknown, kit.ForceIdleSessions} {
		opts.Force = force
		err := RemoveAt(ctx, path, opts, io.Discard)
		if err == nil || !strings.Contains(err.Error(), "At work") || !testkit.Exists(path) {
			t.Fatalf("%s: want the busy thread to refuse the removal, got %v", force.Flag(), err)
		}
	}
	threads["t-1"] = agents.T3Thread{Title: "At work", Worktree: path, Open: true}
	if err := RemoveAt(ctx, path, opts, io.Discard); err != nil || testkit.Exists(path) {
		t.Errorf("an idle one is gone past with the session, got %v", err)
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
