package synckeep

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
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
// and leaves those that did.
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
			if s := status(t, ctx); !strings.Contains(s, "\nunpushed bump, other\n") {
				t.Errorf("status after the kill:\n%s", s)
			}
			opts := keepOpts(syncrun.PushAlways)
			var out bytes.Buffer
			if err := Run(ctx, opts, &out); err != nil {
				t.Fatalf("%v\n%s", err, out.String())
			}
			for _, work := range []string{"bump", "other"} {
				originAt(t, ctx, "feat_wt/"+work)
				if again := strings.Contains(out.String(), "✓ pushed feat_wt/"+work); again == contains(c.pushed, work) {
					t.Errorf("%s was pushed by the next pass: %v\n%s", work, again, out.String())
				}
			}
			if st := readKeep(t, ctx); len(st.Unpushed) != 0 || st.Problem != "" {
				t.Errorf("all is pushed, and the state is %+v", st)
			}
		})
	}
}

// killedPass is a pass over two branches behind trunk that is killed in its nth
// push, before anything of it is sent, or once the last is through.
func killedPass(t *testing.T, n int) {
	ctx, _ := provisiontest.RunFixture(t, false)
	testkit.BareOrigin(t, ctx)
	main := ctx.Repo.MainRoot
	ownCommit(t, ctx)
	testkit.WriteFile(t, main, "trunk.txt", "more\n")
	testkit.GitIn(t, main, "add", "-A")
	testkit.GitIn(t, main, "commit", "-q", "-m", "trunk moves on")
	testkit.GitIn(t, main, "push", "-q", "origin", "main")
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

// What cannot be written down is not pushed: neither the branch the pass rebased
// nor one an earlier pass left.
func TestAPassThatCannotRecordItsPushesMakesNone(t *testing.T) {
	t.Parallel()
	ctx, bump := provisiontest.RunFixture(t, false)
	testkit.BareOrigin(t, ctx)
	path, tip := ownCommit(t, ctx)
	_, statePath := keepFiles(t, ctx)
	if err := writeKeepState(statePath, keepstate.KeepState{Unpushed: []keepstate.UnpushedTarget{{Work: "other", Branch: "feat_wt/other", Path: path, Tip: tip}}}); err != nil {
		t.Fatal(err)
	}
	out := &onOutput{mark: "✓ rebased", then: func() {
		if err := os.Remove(statePath); err != nil {
			t.Error(err)
		}
		testkit.WriteFile(t, statePath, "in-the-way", "")
	}}
	err := Run(ctx, keepOpts(syncrun.PushAlways), out)
	if err == nil || !strings.Contains(err.Error(), "nothing is pushed") {
		t.Errorf("%v, want it to say that nothing is pushed\n%s", err, out.String())
	}
	for _, branch := range []string{"feat_wt/bump", "feat_wt/other"} {
		if got := testkit.GitOut(t, ctx.Repo.MainRoot, "ls-remote", "origin", "refs/heads/"+branch); got != "" {
			t.Errorf("%s was pushed: %s\n%s", branch, got, out.String())
		}
	}
	if want := "push: git -C " + bump; !strings.Contains(out.String(), want) {
		t.Errorf("the output lacks %q:\n%s", want, out.String())
	}
}
