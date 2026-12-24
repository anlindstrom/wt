package synckeep

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"github.com/anlindstrom/wt/internal/commands/kit"
	"github.com/anlindstrom/wt/internal/commands/provision/provisiontest"
	"github.com/anlindstrom/wt/internal/commands/synckeep/keepstate"
	"github.com/anlindstrom/wt/internal/commands/syncrun"
	"github.com/anlindstrom/wt/internal/commands/testkit"
	"github.com/anlindstrom/wt/internal/gittest"
)

// ownCommit gives feat_wt/other, which is current, a commit origin does not have.
func ownCommit(t *testing.T, ctx *kit.Context) (path, tip string) {
	t.Helper()
	other, err := kit.Locate(ctx, "other")
	if err != nil {
		t.Fatal(err)
	}
	path = other.Path
	testkit.WriteFile(t, path, "other.txt", "other\n")
	testkit.GitIn(t, path, "add", "-A")
	testkit.GitIn(t, path, "commit", "-q", "-m", "other")
	return path, testkit.GitOut(t, path, "rev-parse", "HEAD")
}

// onTrunk adds a worktree on branch with one commit on top of trunk.
func onTrunk(t *testing.T, main, branch string) (path, tip string) {
	t.Helper()
	path = filepath.Join(main+"_wt", filepath.FromSlash(branch))
	testkit.GitIn(t, main, "worktree", "add", "-q", "-b", branch, path)
	testkit.WriteFile(t, path, "own.txt", branch+"\n")
	testkit.GitIn(t, path, "add", "-A")
	testkit.GitIn(t, path, "commit", "-q", "-m", "own")
	return path, testkit.GitOut(t, path, "rev-parse", "HEAD")
}

func status(t *testing.T, ctx *kit.Context) string {
	t.Helper()
	var out bytes.Buffer
	if err := Status(ctx, keepDay, &out); err != nil {
		t.Fatal(err)
	}
	return out.String()
}

// originAt fails the test unless origin has branch at the commit it is at here.
func originAt(t *testing.T, ctx *kit.Context, branch string) {
	t.Helper()
	origin, here := testkit.GitOut(t, ctx.Repo.MainRoot, "ls-remote", "origin", "refs/heads/"+branch), testkit.GitOut(t, ctx.Repo.MainRoot, "rev-parse", "refs/heads/"+branch)
	if !strings.HasPrefix(origin, here) {
		t.Errorf("origin has %q, want %s at %s", origin, branch, here)
	}
}

// A pass that ends before it has read the branches again knows no more of what is
// unpushed than the pass before it: the list stays, and the push goes out once a
// pass gets that far.
func TestAPassThatEndsEarlyKeepsWhatIsUnpushed(t *testing.T) {
	t.Parallel()
	for name, stop := range map[string]func(t *testing.T, ctx *kit.Context) (mend func()){
		"no fetch": func(t *testing.T, ctx *kit.Context) func() {
			url := testkit.GitOut(t, ctx.Repo.MainRoot, "remote", "get-url", "origin")
			testkit.GitIn(t, ctx.Repo.MainRoot, "remote", "set-url", "origin", filepath.Join(t.TempDir(), "nowhere"))
			return func() { testkit.GitIn(t, ctx.Repo.MainRoot, "remote", "set-url", "origin", url) }
		},
		"no log": func(t *testing.T, ctx *kit.Context) func() {
			log, _ := keepFiles(t, ctx)
			if err := os.Remove(log); err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(log, 0o755); err != nil {
				t.Fatal(err)
			}
			return func() { _ = os.Remove(log) }
		},
	} {
		t.Run(strings.ReplaceAll(name, " ", "_"), func(t *testing.T) {
			t.Parallel()
			ctx, _ := provisiontest.RunFixture(t, false)
			testkit.BareOrigin(t, ctx)
			onMachine(t, ctx, "darwin")
			testkit.GitIn(t, ctx.Repo.MainRoot, "remote", "set-url", "--push", "origin", filepath.Join(t.TempDir(), "nowhere"))
			opts := keepOpts(syncrun.PushAlways)
			if err := Run(ctx, opts, io.Discard); err == nil {
				t.Fatal("a push to nowhere came off")
			}
			testkit.GitIn(t, ctx.Repo.MainRoot, "config", "--unset", "remote.origin.pushurl")
			mend := stop(t, ctx)
			if err := Run(ctx, opts, io.Discard); err == nil {
				t.Fatal("the pass did not end early")
			}
			if s := status(t, ctx); !strings.Contains(s, "\nunpushed bump\n") {
				t.Errorf("status after the pass that ended early:\n%s", s)
			}
			mend()
			var out bytes.Buffer
			if err := Run(ctx, opts, &out); err != nil {
				t.Fatalf("%v\n%s", err, out.String())
			}
			originAt(t, ctx, "feat_wt/bump")
			if st := readKeep(t, ctx); len(st.Unpushed) != 0 {
				t.Errorf("pushed, and still on record: %+v", st.Unpushed)
			}
		})
	}
}

// A pass killed at any point of its pushes has written them down before the first:
// the next pass, which finds nothing left to rebase, sends those that did not go
// and leaves those that did. What an earlier pass left stays beside them.
func TestAPassKilledDuringItsPushesLeavesThemToTheNext(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name   string
		pushed []string
	}{
		{"at the first", nil},
		{"at the second", []string{"bump"}},
		{"after the last", []string{"bump", "other"}},
	} {
		t.Run(strings.ReplaceAll(c.name, " ", "_"), func(t *testing.T) {
			t.Parallel()
			if os.Getenv(testkit.InterruptChild) != "" {
				killedPass(t, len(c.pushed)+1)
				return
			}
			printed, _ := testkit.InterruptedChild(t)
			_, rest, _ := strings.Cut(printed, "MAIN=")
			main, _, ok := strings.Cut(rest, "\n")
			if !ok || strings.Contains(printed, "kept: ") {
				t.Fatalf("the pass was not killed:\n%s", printed)
			}
			ctx, err := kit.Open(main, io.Discard)
			if err != nil {
				t.Fatal(err)
			}
			onMachine(t, ctx, "darwin")
			if s := status(t, ctx); !strings.Contains(s, "\nunpushed bump, other, earlier\n") {
				t.Errorf("status after the kill:\n%s", s)
			}
			testkit.GitIn(t, main, "config", "--unset", "core.hooksPath")
			opts := keepOpts(syncrun.PushAlways)
			var out bytes.Buffer
			if err := Run(ctx, opts, &out); err != nil {
				t.Fatalf("%v\n%s", err, out.String())
			}
			for _, work := range []string{"bump", "other", "earlier"} {
				originAt(t, ctx, "feat_wt/"+work)
				if again := strings.Contains(out.String(), "✓ pushed feat_wt/"+work); again == slices.Contains(c.pushed, work) {
					t.Errorf("%s was pushed by the next pass: %v\n%s", work, again, out.String())
				}
			}
			if st := readKeep(t, ctx); len(st.Unpushed) != 0 || st.Problem != "" {
				t.Errorf("all is pushed, and the state is %+v", st)
			}
		})
	}
}

// killedPass is a pass over two branches behind trunk, with a third left unpushed
// by an earlier pass, that is killed in its nth push, before anything of it is
// sent, or once the second is through.
func killedPass(t *testing.T, n int) {
	ctx, _ := provisiontest.RunFixture(t, false)
	testkit.BareOrigin(t, ctx)
	main := ctx.Repo.MainRoot
	ownCommit(t, ctx)
	testkit.WriteFile(t, main, "trunk.txt", "more\n")
	testkit.GitIn(t, main, "add", "-A")
	testkit.GitIn(t, main, "commit", "-q", "-m", "trunk moves on")
	testkit.GitIn(t, main, "push", "-q", "origin", "main")
	earlier, tip := onTrunk(t, main, "feat_wt/earlier")
	_, statePath := keepFiles(t, ctx)
	if err := writeKeepState(statePath, keepstate.KeepState{Unpushed: []keepstate.UnpushedTarget{{Work: "earlier", Branch: "feat_wt/earlier", Path: earlier, Tip: tip}}}); err != nil {
		t.Fatal(err)
	}
	hooks := t.TempDir()
	count := filepath.Join(hooks, "count")
	// The keeper goes first, so that it never sees its push fail.
	gittest.WriteExecutable(t, filepath.Join(hooks, "pre-push"), fmt.Sprintf(
		"#!/bin/sh\necho x >> '%s'\n[ $(wc -l < '%s') -ne %d ] || kill -9 %s $PPID\n", count, count, n, strconv.Itoa(os.Getpid())))
	testkit.GitIn(t, main, "config", "core.hooksPath", hooks)
	fmt.Println("MAIN=" + main)
	out := &onOutput{mark: "✓ pushed feat_wt/other", then: func() { _ = syscall.Kill(os.Getpid(), syscall.SIGKILL) }}
	err := Run(ctx, keepOpts(syncrun.PushAlways), out)
	fmt.Printf("kept: %v\n%s", err, out.String())
}

// Two branches of one work name are two branches: the push of one does not settle
// the other's, which failed.
func TestAPushLeavesTheOtherBranchOfItsWorkNameUnpushed(t *testing.T) {
	t.Parallel()
	ctx, _ := provisiontest.RunFixture(t, false)
	testkit.BareOrigin(t, ctx)
	onMachine(t, ctx, "darwin")
	main := ctx.Repo.MainRoot
	var owed []keepstate.UnpushedTarget
	for _, branch := range []string{"feat_wt/twin", "fix_wt/twin"} {
		path, tip := onTrunk(t, main, branch)
		owed = append(owed, keepstate.UnpushedTarget{Work: "twin", Branch: branch, Path: path, Tip: tip})
	}
	_, statePath := keepFiles(t, ctx)
	if err := writeKeepState(statePath, keepstate.KeepState{Unpushed: owed}); err != nil {
		t.Fatal(err)
	}
	hooks := t.TempDir()
	gittest.WriteExecutable(t, filepath.Join(hooks, "pre-push"), "#!/bin/sh\n! grep -q refs/heads/feat_wt/twin\n")
	testkit.GitIn(t, main, "config", "core.hooksPath", hooks)
	var out bytes.Buffer
	if err := Run(ctx, keepOpts(syncrun.PushAlways), &out); err == nil {
		t.Errorf("a push that failed is no failure:\n%s", out.String())
	}
	originAt(t, ctx, "fix_wt/twin")
	if st := readKeep(t, ctx); len(st.Unpushed) != 1 || st.Unpushed[0] != owed[0] {
		t.Errorf("on record as unpushed: %+v, want %+v\n%s", st.Unpushed, owed[0], out.String())
	}
}

// A branch an earlier pass left, which the run itself moves on to what somebody pushed
// on top of it, is no longer the keeper's: the pass is clean.
func TestABranchTheRunFastForwardsIsNoLongerOwed(t *testing.T) {
	t.Parallel()
	ctx, _ := provisiontest.RunFixture(t, false)
	testkit.BareOrigin(t, ctx)
	onMachine(t, ctx, "darwin")
	path, tip := onTrunk(t, ctx.Repo.MainRoot, "feat_wt/earlier")
	testkit.GitIn(t, path, "commit", "-q", "--allow-empty", "-m", "theirs")
	testkit.GitIn(t, path, "push", "-q", "-u", "origin", "feat_wt/earlier")
	testkit.GitIn(t, path, "reset", "-q", "--hard", tip)
	_, statePath := keepFiles(t, ctx)
	if err := writeKeepState(statePath, keepstate.KeepState{Unpushed: []keepstate.UnpushedTarget{{Work: "earlier", Branch: "feat_wt/earlier", Path: path, Tip: tip}}}); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := Run(ctx, keepOpts(syncrun.PushAlways), &out); err != nil || !strings.Contains(out.String(), "fast-forwarded") {
		t.Errorf("%v, want the branch fast-forwarded and nothing owed\n%s", err, out.String())
	}
	if st := readKeep(t, ctx); len(st.Unpushed) != 0 || st.Problem != "" {
		t.Errorf("the state is %+v", st)
	}
}

// owedEarlier is a repository whose bump is behind trunk, and whose feat_wt/earlier an
// earlier pass left unpushed.
func owedEarlier(t *testing.T) (ctx *kit.Context, earlier keepstate.UnpushedTarget) {
	t.Helper()
	ctx, _ = provisiontest.RunFixture(t, false)
	testkit.BareOrigin(t, ctx)
	path, tip := onTrunk(t, ctx.Repo.MainRoot, "feat_wt/earlier")
	earlier = keepstate.UnpushedTarget{Work: "earlier", Branch: "feat_wt/earlier", Path: path, Tip: tip}
	_, statePath := keepFiles(t, ctx)
	if err := writeKeepState(statePath, keepstate.KeepState{Unpushed: []keepstate.UnpushedTarget{earlier}}); err != nil {
		t.Fatal(err)
	}
	return ctx, earlier
}

// When the branches cannot be read again after the run, what earlier passes left is
// not pushed on what was read before it: it stays on record and the pass fails.
func TestAPassThatCannotLookAgainPushesNoneOfAnEarlierOne(t *testing.T) {
	// Not parallel: puts a fake git on the process-wide PATH.
	ctx, earlier := owedEarlier(t)
	armed := failGitWhen(t, "worktree list")
	out := &onOutput{mark: "✓ pushed feat_wt/bump", then: func() {
		if err := os.WriteFile(armed, nil, 0o644); err != nil {
			t.Error(err)
		}
	}}
	err := Run(ctx, keepOpts(syncrun.PushAlways), out)
	if err == nil || !strings.Contains(err.Error(), "what earlier passes left (not pushed: ") || strings.Contains(out.String(), "✓ pushed feat_wt/earlier") {
		t.Errorf("%v, want the earlier push named and not made\n%s", err, out.String())
	}
	if strings.Contains(out.String(), "push: ") || !strings.Contains(out.String(), "feat_wt/earlier not pushed: ") {
		t.Errorf("want why, and no command\n%s", out.String())
	}
	if st := readKeep(t, ctx); len(st.Unpushed) != 1 || st.Unpushed[0] != earlier {
		t.Errorf("on record as unpushed: %+v, want %+v", st.Unpushed, earlier)
	}
}

// A pass that finds trunk where it was still says why it does not push what is on
// record, and pushes it once the branch is checked out again.
func TestAPassNamesWhatItHoldsBack(t *testing.T) {
	t.Parallel()
	ctx, earlier := owedEarlier(t)
	onMachine(t, ctx, "darwin")
	testkit.GitIn(t, earlier.Path, "checkout", "-q", "--detach")
	opts := keepOpts(syncrun.PushAlways)
	for _, trunk := range []string{"→", "unchanged"} {
		var out bytes.Buffer
		if err := Run(ctx, opts, &out); err != nil || !strings.Contains(out.String(), trunk) || !strings.Contains(out.String(), "feat_wt/earlier not pushed: its worktree, ") || strings.Contains(out.String(), "push: ") {
			t.Errorf("trunk %s: %v, want why it is not pushed\n%s", trunk, err, out.String())
		}
		if s := status(t, ctx); !strings.Contains(s, "\nunpushed earlier\n") {
			t.Errorf("status:\n%s", s)
		}
	}
	testkit.GitIn(t, earlier.Path, "checkout", "-q", earlier.Branch)
	if err := Run(ctx, opts, io.Discard); err != nil {
		t.Error(err)
	}
	originAt(t, ctx, earlier.Branch)
}

// A worktree moved while the pass runs is on record, and in the command that pushes
// its branch by hand, where it is now.
func TestAPushThatFailsIsOnRecordWhereItsWorktreeIsNow(t *testing.T) {
	t.Parallel()
	ctx, earlier := owedEarlier(t)
	main, moved := ctx.Repo.MainRoot, filepath.Join(filepath.Dir(earlier.Path), "moved")
	hooks := t.TempDir()
	gittest.WriteExecutable(t, filepath.Join(hooks, "pre-push"), "#!/bin/sh\n! grep -q refs/heads/feat_wt/earlier\n")
	testkit.GitIn(t, main, "config", "core.hooksPath", hooks)
	out := &onOutput{mark: "✓ pushed feat_wt/bump", then: func() { testkit.GitIn(t, main, "worktree", "move", earlier.Path, moved) }}
	if err := Run(ctx, keepOpts(syncrun.PushAlways), out); err == nil || !strings.Contains(out.String(), "push: git -C "+moved+" ") {
		t.Errorf("%v, want the push that failed given as a command in %s\n%s", err, moved, out.String())
	}
	earlier.Path = moved
	if st := readKeep(t, ctx); len(st.Unpushed) != 1 || st.Unpushed[0] != earlier {
		t.Errorf("on record as unpushed: %+v, want %+v", st.Unpushed, earlier)
	}
}

// What cannot be written down is not pushed: neither the branch the pass rebased
// nor one an earlier pass left. The commands that push them are given, also by a
// pass that pushes nothing itself.
func TestAPassThatCannotRecordItsPushesMakesNone(t *testing.T) {
	t.Parallel()
	for name, mode := range map[string]syncrun.PushMode{"push": syncrun.PushAlways, "no push": syncrun.PushNever} {
		t.Run(strings.ReplaceAll(name, " ", "_"), func(t *testing.T) {
			t.Parallel()
			ctx, bump := provisiontest.RunFixture(t, false)
			testkit.BareOrigin(t, ctx)
			path, tip := ownCommit(t, ctx)
			_, statePath := keepFiles(t, ctx)
			if err := writeKeepState(statePath, keepstate.KeepState{Unpushed: []keepstate.UnpushedTarget{{Work: "other", Branch: "feat_wt/other", Path: path, Tip: tip}}}); err != nil {
				t.Fatal(err)
			}
			before := testkit.GitOut(t, ctx.Repo.MainRoot, "ls-remote", "origin")
			out := &onOutput{mark: "✓ rebased", then: func() {
				if err := os.Remove(statePath); err != nil {
					t.Error(err)
				}
				testkit.WriteFile(t, statePath, "in-the-way", "")
			}}
			err := Run(ctx, keepOpts(mode), out)
			if err == nil || !strings.Contains(err.Error(), "nothing is pushed") {
				t.Errorf("%v, want it to say that nothing is pushed\n%s", err, out.String())
			}
			if after := testkit.GitOut(t, ctx.Repo.MainRoot, "ls-remote", "origin"); after != before {
				t.Errorf("origin has\n%s\nwas\n%s\n%s", after, before, out.String())
			}
			for _, wt := range []string{bump, path} {
				if want := "push: git -C " + wt + " "; strings.Count(out.String(), want) != 1 {
					t.Errorf("the output has %d of %q:\n%s", strings.Count(out.String(), want), want, out.String())
				}
			}
		})
	}
}
