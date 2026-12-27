package synccmd_test

import (
	"bytes"
	"cmp"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/anlindstrom/wt/internal/commands/kit"
	"github.com/anlindstrom/wt/internal/commands/synccmd"
	"github.com/anlindstrom/wt/internal/commands/synccmd/synccmdtest"
	"github.com/anlindstrom/wt/internal/commands/syncfix"
	"github.com/anlindstrom/wt/internal/commands/syncrun"
	"github.com/anlindstrom/wt/internal/commands/testkit"
	"github.com/anlindstrom/wt/internal/gittest"
	"github.com/anlindstrom/wt/internal/wtsync"
)

const settledTop = "tmp/low"

var settledLine = []string{"low1", "low2", settledTop}

// settleLine is a line of two layers on a pushable remote, with the steps of
// stepsRepo due at its top: regen, which commits its output, and after.
type settleLine struct {
	*pushedLine
	wt, ran, block string
	// fail is a file that fails regen.
	fail string
	// check is a file that fails the check of every commit, and checked gets the
	// subject of each commit it runs at. made is checked's of the check of
	// trunk.txt, which regen alone changes.
	check, checked, made string
	// hold is a file that keeps regen from ending, and fails it once it is gone.
	hold string
	// during is a script regen runs before it writes its output, when it is there.
	during string
	before string
}

func newSettleLine(t *testing.T, steps bool) *settleLine {
	t.Helper()
	yaml := "conflicts: []\neach_commit:\n" +
		"  - run: " + inInfo("git log -1 --format=%s >> $d/checked; test ! -e $d/check") + "\n" +
		"  - run: " + inInfo("git log -1 --format=%s >> $d/made") + "\n    paths: [trunk.txt]\n"
	if steps {
		yaml += "defer:\n  - run: \"" + inInfo("echo regen >> $d/ran; if test -e $d/hold; then while test -e $d/hold; do sleep 0.1; done; exit 1; fi; "+
			"test ! -e $d/fail || exit 1; test ! -e $d/during || . $d/during; cat *.txt | wc -l > gen.txt; echo regen >> trunk.txt") +
			"\"\n    paths: ['*.txt']\n    commit: \"chore: regen\"\n" +
			"  - run: \"" + inInfo("echo after >> $d/ran; test ! -e $d/block") + "\"\n    paths: ['*.txt']\n"
	}
	return newSettleLineWith(t, yaml)
}

// inInfo is cmd as a run line of a settle line's declaration, with d the git
// dir's info folder, where the files the steps read and write are: the
// declaration names no path of the test, so the line is a template.
func inInfo(cmd string) string {
	return "d=$(git rev-parse --path-format=absolute --git-path info); " + cmd
}

// named is how the declaration spells path, one of the settle line's files,
// as an error that quotes a run line holds it.
func named(path string) string { return "$d/" + filepath.Base(path) }

// newSettleLineWith is newSettleLine with the declaration its own.
func newSettleLineWith(t *testing.T, yaml string) *settleLine {
	t.Helper()
	type built struct{ bare string }
	ctx, b, move := synccmdtest.LineTemplate(t, "settleLine "+yaml, 1, func(main, wtDir string, more []string) built {
		buildLine(t, main, wtDir, yaml, func(g gitLine) {
			g.commit("feat: a", "a.txt", "gen.txt")
			g.git("branch", "low1")
			g.commit("feat: b", "b.txt")
			g.git("branch", "low2")
			g.commit("feat: c", "c.txt")
		}, trunkMoves)
		return built{addRemoteIn(t, main, more[0], "origin", "origin.git")}
	})
	dir := filepath.Join(ctx.Repo.MainRoot, ".git", "info")
	l := &settleLine{ran: filepath.Join(dir, "ran"), block: filepath.Join(dir, "block"), check: filepath.Join(dir, "check"), hold: filepath.Join(dir, "hold"), fail: filepath.Join(dir, "fail"), during: filepath.Join(dir, "during"),
		checked: filepath.Join(dir, "checked"), made: filepath.Join(dir, "made")}
	l.pushedLine = &pushedLine{ctx: ctx, origin: "origin.git", bare: move(b.bare)}
	l.wt, l.before = lineWorktree(t, ctx), l.refs(t)
	return l
}

func (l *settleLine) refs(t *testing.T) string {
	t.Helper()
	return testkit.GitOut(t, l.ctx.Repo.MainRoot, "for-each-ref", "--format=%(refname) %(objectname)", "refs/heads")
}

func (l *settleLine) options(epoch int64) synccmd.RunOptions {
	opts := synccmdtest.NoAgents()
	opts.Now = func() time.Time { return time.Unix(0, epoch) }
	opts.Push = syncrun.PushNever
	return opts
}

// rebase is wt sync rebase --stack of the line at epoch, stopped where stop says,
// with the lock released as by the death of its process.
func (l *settleLine) rebase(t *testing.T, epoch int64, stop func(*synccmd.RunOptions)) {
	t.Helper()
	opts := l.options(epoch)
	stop(&opts)
	opts.Stack = &synccmd.StackOptions{}
	var human bytes.Buffer
	defer wantStopped(t, &human)
	err := synccmd.SyncRebase(l.ctx, []string{settledTop}, opts, &human)
	t.Logf("the run ended: %v", err)
}

// wantStopped is deferred by what a stopAt is to stop.
func wantStopped(t *testing.T, human *bytes.Buffer) {
	t.Helper()
	if r := recover(); r == nil {
		t.Fatalf("the run was not stopped\n%s", human.String())
	} else if _, ok := r.(stopped); !ok {
		panic(r)
	}
}

func resumeNow(epoch int64) syncfix.ResumeOptions {
	opts := syncfix.ResumeOptions{VerbOptions: synccmdtest.NoAgents().VerbOptions}
	opts.Now = func() time.Time { return time.Unix(0, epoch) }
	opts.Push = syncrun.PushNever
	return opts
}

func (l *settleLine) resume(t *testing.T) (string, error) {
	t.Helper()
	return l.resumeWith(resumeNow(1000))
}

func (l *settleLine) resumeWith(opts syncfix.ResumeOptions) (string, error) {
	var human bytes.Buffer
	err := syncfix.SyncResume(l.ctx, settledTop, opts, &human)
	return human.String(), err
}

func (l *settleLine) steps(t *testing.T, epoch int64) (string, error) {
	t.Helper()
	opts := l.options(epoch)
	opts.Steps = &synccmd.StepsOptions{}
	_, human, err := synccmdtest.StackRun(t, l.ctx, settledTop, opts)
	return human, err
}

func (l *settleLine) undo(t *testing.T, epoch int64) {
	t.Helper()
	if human, err := l.tryUndo(t, epoch); err != nil {
		t.Fatalf("undo: %v\n%s", err, human)
	}
}

func (l *settleLine) tryUndo(t *testing.T, epoch int64) (string, error) {
	t.Helper()
	opts := syncfix.UndoOptions{VerbOptions: synccmdtest.NoAgents().VerbOptions}
	opts.Now = func() time.Time { return time.Unix(0, epoch) }
	var human bytes.Buffer
	err := syncfix.SyncUndo(l.ctx, settledTop, opts, &human)
	return human.String(), err
}

// discardOutput discards what a step the run was stopped in left uncommitted, when
// it did, once verb has refused it: wt does not guess whose changes they are.
func (l *settleLine) discardOutput(t *testing.T, verb func() (string, error)) {
	t.Helper()
	if testkit.GitOut(t, l.wt, "status", "--porcelain") == "" {
		return
	}
	before := l.refs(t)
	if human, err := verb(); err == nil || !strings.Contains(human+err.Error(), "was stopped while it ran") || l.refs(t) != before {
		t.Fatalf("%v, want the uncommitted output refused\n%s", err, human)
	}
	testkit.GitIn(t, l.wt, "reset", "-q", "--hard")
}

func (l *settleLine) ranSteps(t *testing.T) string {
	t.Helper()
	return strings.Join(strings.Fields(strings.Join(taken(t, l.ran), " ")), " ")
}

// taken is the lines of path, which is removed; none when it is not there.
func taken(t *testing.T, path string) []string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	_ = os.Remove(path)
	return strings.FieldsFunc(string(b), func(r rune) bool { return r == '\n' })
}

func (l *settleLine) owed(t *testing.T) *wtsync.Owed {
	t.Helper()
	o, err := wtsync.ReadOwed(l.ctx.Repo.MainRoot, settledTop)
	if err != nil {
		t.Fatal(err)
	}
	return o
}

// noRun fails while a handover or a stack's record of epoch is there.
func (l *settleLine) noRun(t *testing.T, epoch int64) {
	t.Helper()
	gitDir, err := wtsync.GitDir(l.wt)
	if err != nil {
		t.Fatal(err)
	}
	if held, err := wtsync.HasPlan(gitDir); err != nil || held {
		t.Errorf("a handover is there: %v, %v", held, err)
	}
	if _, ok, err := wtsync.ReadStackRecord(l.ctx.Repo.MainRoot, epoch); err != nil || ok {
		t.Errorf("the stack's record of %d is there: %v, %v", epoch, ok, err)
	}
}

// finished fails unless the line is ended, and pushes it with the push the run left
// for later.
func (l *settleLine) finished(t *testing.T, top ...string) {
	t.Helper()
	l.ended(t, top...)
	if human, err := l.push(false); err != nil {
		t.Fatalf("push: %v\n%s", err, human)
	}
	l.pushed(t)
}

// ended fails unless the line, its layers and what is left are as a run nobody
// stopped leaves them. top is the line's own commits, newest first.
func (l *settleLine) ended(t *testing.T, top ...string) {
	t.Helper()
	main := l.ctx.Repo.MainRoot
	for branch, want := range map[string][]string{"low1": {"feat: a"}, "low2": {"feat: b", "feat: a"}, settledTop: append(top, "feat: b", "feat: a")} {
		if got := strings.Split(testkit.GitOut(t, main, "log", "--format=%s", "origin/main.."+branch), "\n"); !slices.Equal(got, want) {
			t.Errorf("%s holds %q, want %q", branch, got, want)
		}
	}
	if below := testkit.GitOut(t, main, "merge-base", "--octopus", "low1", "low2", settledTop); below != testkit.GitOut(t, main, "rev-parse", "low1") {
		t.Error("the layers are not on one line")
	}
	if dirty := testkit.GitOut(t, l.wt, "status", "--porcelain"); dirty != "" {
		t.Errorf("the worktree has changes: %s", dirty)
	}
	if o := l.owed(t); o != nil {
		t.Errorf("still owed: %+v", o)
	}
}

func (l *settleLine) pushed(t *testing.T) {
	t.Helper()
	for _, b := range settledLine {
		if got, want := refIn(t, l.bare, b), testkit.GitOut(t, l.ctx.Repo.MainRoot, "rev-parse", "refs/heads/"+b); got != want {
			t.Errorf("origin has %s at %s, want %s", b, got, want)
		}
	}
}

// settleStops is where a stack run with steps due is stopped, in order, and what
// wt sync steps has left to run after the resume.
var settleStops = []struct {
	at   stopAt
	left string
}{
	{stopAt{wtsync.WroteHandover, 1}, "regen after"},
	{stopAt{wtsync.WroteOwed, 1}, "regen after"},
	{stopAt{wtsync.WroteResult, 1}, "regen after"},
	// The commit is written down and not made: the step's output is there.
	{stopAt{wtsync.WroteHandover, 2}, "regen after"},
	{stopAt{wtsync.WroteCommitting, 1}, "regen after"},
	{stopAt{wtsync.WroteCommit, 1}, "after"},
	{stopAt{wtsync.WroteHandover, 3}, "after"},
	{stopAt{wtsync.WroteMoved, 1}, "after"},
	{stopAt{wtsync.WroteDone, 1}, "after"},
	{stopAt{wtsync.WroteHandover, 4}, ""}, // the last step is done, and the owed record there
	{stopAt{wtsync.WroteDone, 2}, ""},
	{stopAt{syncrun.StackSettled, 1}, ""},
	{stopAt{syncrun.StackKept, 1}, ""},
	{stopAt{syncrun.StackMarked, 1}, ""},
}

// Whichever write a stack run is stopped after, undo puts the line and every
// layer back, and a resume settles the layers and leaves the steps not run owed:
// with wt sync steps the line ends as a run nobody stopped leaves it.
func TestAStackRunStoppedAfterAnyWriteIsUndoneOrFinished(t *testing.T) {
	t.Parallel()
	skipShort(t)
	for _, c := range settleStops {
		t.Run(c.at.String(), func(t *testing.T) {
			t.Parallel()
			l := newSettleLine(t, true)
			stop := func(opts *synccmd.RunOptions) { opts.Hooks.Wrote = c.at.hook() }
			l.rebase(t, 400, stop)
			l.discardOutput(t, func() (string, error) { return l.tryUndo(t, 450) })
			l.undo(t, 450)
			if got := l.refs(t); got != l.before {
				t.Fatalf("undo left\n%s\nwant\n%s", got, l.before)
			}
			if o := l.owed(t); o != nil {
				t.Errorf("owed after undo: %+v", o)
			}
			l.noRun(t, 400)
			l.rebase(t, 500, stop)
			l.ranSteps(t)
			l.settle(t, 500, c.left)
			l.finished(t, "chore: regen", "feat: c")
		})
	}
}

// settle resumes the run of epoch and runs the steps it leaves owed, left.
func (l *settleLine) settle(t *testing.T, epoch int64, left string) {
	t.Helper()
	human, err := l.resume(t)
	if left == "" && err != nil || left != "" && (err == nil || !strings.Contains(err.Error(), "owed")) {
		t.Fatalf("the resume: %v, want %q left owed\n%s", err, left, human)
	}
	if ran := l.ranSteps(t); ran != "" {
		t.Errorf("the resume ran %q", ran)
	}
	l.noRun(t, epoch)
	l.stepsOf(t, epoch, left)
}

// stepsOf is the wt sync steps after the run of epoch, which runs left.
func (l *settleLine) stepsOf(t *testing.T, epoch int64, left string) {
	t.Helper()
	if left == "" {
		return
	}
	// The resume leaves them alone: only the layers move.
	l.discardOutput(t, func() (string, error) { return l.steps(t, epoch+40) })
	if human, err := l.steps(t, epoch+50); err != nil {
		t.Fatalf("steps: %v\n%s", err, human)
	}
	if ran := l.ranSteps(t); ran != left {
		t.Errorf("steps ran %q, want %q", ran, left)
	}
}

// Once its handover is gone a run is done, whatever it still had to clear away: the
// other verbs take it for ended.
func TestAStackRunStoppedOnceItsHandoverIsGoneIsDone(t *testing.T) {
	t.Parallel()
	skipShort(t)
	l := newSettleLine(t, true)
	stop := func(opts *synccmd.RunOptions) { opts.Hooks.Wrote = stopAt{syncrun.StackClosed, 1}.hook() }
	l.rebase(t, 400, stop)
	l.ended(t, "chore: regen", "feat: c")
	if human, err := l.steps(t, 420); err == nil || !strings.Contains(err.Error(), "nothing is owed") {
		t.Errorf("steps: %v, want nothing owed\n%s", err, human)
	}
	if human, err := l.resume(t); err == nil || !strings.Contains(err.Error(), "nothing to resume") {
		t.Errorf("resume: %v, want nothing to resume\n%s", err, human)
	}
	l.undo(t, 450)
	if got := l.refs(t); got != l.before {
		t.Fatalf("undo left\n%s\nwant\n%s", got, l.before)
	}
	l.noRun(t, 400)
	l.rebase(t, 500, stop)
	l.finished(t, "chore: regen", "feat: c")
	main := l.ctx.Repo.MainRoot
	gitLine{t, main}.commit("trunk moves again", "again.txt")
	testkit.GitIn(t, main, "push", "-q", "origin", "main")
	if _, human, err := synccmdtest.StackRun(t, l.ctx, settledTop, l.options(600)); err != nil {
		t.Fatalf("the next run: %v\n%s", err, human)
	}
	l.finished(t, "chore: regen", "chore: regen", "feat: c")
}

// With no step due, and with an earlier run's record to write over, the writes
// before the first step are others.
func TestAStackRunStoppedWithNoStepDueIsUndoneOrFinished(t *testing.T) {
	t.Parallel()
	skipShort(t)
	for _, at := range []stopAt{{wtsync.WroteHandover, 1}, {wtsync.WroteResult, 1}, {syncrun.StackKept, 1}} {
		t.Run(at.String(), func(t *testing.T) {
			t.Parallel()
			l := newSettleLine(t, false)
			stop := func(opts *synccmd.RunOptions) { opts.Hooks.Wrote = at.hook() }
			l.rebase(t, 400, stop)
			l.undo(t, 450)
			if got := l.refs(t); got != l.before {
				t.Fatalf("undo left\n%s\nwant\n%s", got, l.before)
			}
			l.rebase(t, 500, stop)
			l.settle(t, 500, "")
			l.finished(t, "feat: c")
		})
	}
}

func TestAStackRunStoppedOverAnEarlierRunsRecordIsUndoneOrFinished(t *testing.T) {
	t.Parallel()
	skipShort(t)
	for _, at := range []stopAt{{wtsync.WroteHandover, 1}, {wtsync.WroteCleared, 1}, {wtsync.WroteBefore, 1}, {wtsync.WroteOwed, 1}, {wtsync.WroteResult, 1}} {
		t.Run(at.String(), func(t *testing.T) {
			t.Parallel()
			l := newSettleLine(t, true)
			main := l.ctx.Repo.MainRoot
			gittest.WriteFile(t, l.block, "")
			if _, human, err := synccmdtest.StackRun(t, l.ctx, settledTop, l.options(300)); err == nil || !strings.Contains(err.Error(), "owed") {
				t.Fatalf("the earlier run: %v, want a step owed\n%s", err, human)
			}
			was, before := l.owed(t), l.refs(t)
			gitLine{t, main}.commit("trunk moves again", "again.txt")
			testkit.GitIn(t, main, "push", "-q", "origin", "main")
			before = strings.Replace(before, "refs/heads/main "+testkit.GitOut(t, main, "rev-parse", "main~1"), "refs/heads/main "+testkit.GitOut(t, main, "rev-parse", "main"), 1)
			stop := func(opts *synccmd.RunOptions) { opts.Hooks.Wrote = at.hook() }
			l.rebase(t, 400, stop)
			l.undo(t, 450)
			if got := l.refs(t); got != before {
				t.Fatalf("undo left\n%s\nwant\n%s", got, before)
			}
			if got := l.owed(t); !reflect.DeepEqual(got, was) {
				t.Errorf("owed after undo: %+v, want %+v", got, was)
			}
			l.rebase(t, 500, stop)
			if err := os.Remove(l.block); err != nil {
				t.Fatal(err)
			}
			l.ranSteps(t)
			l.settle(t, 500, "regen after")
			l.finished(t, "chore: regen", "chore: regen", "feat: c")
		})
	}
}

// A wt sync steps --stack run leaves the same handover, over the record of the run
// that owes the steps.
func TestAStoppedStepsRunOfAStackIsUndoneOrFinished(t *testing.T) {
	t.Parallel()
	skipShort(t)
	for _, c := range []struct {
		at   stopAt
		left string
	}{
		{stopAt{wtsync.WroteHandover, 1}, "regen after"},
		{stopAt{wtsync.WroteResult, 1}, "regen after"},
		{stopAt{wtsync.WroteCommit, 1}, "after"},
		{stopAt{wtsync.WroteHandover, 3}, "after"},
		{stopAt{syncrun.StackSettled, 1}, ""},
		{stopAt{syncrun.StackMarked, 1}, ""},
	} {
		t.Run(c.at.String(), func(t *testing.T) {
			t.Parallel()
			l := newSettleLine(t, true)
			gittest.WriteFile(t, l.fail, "")
			gittest.WriteFile(t, l.block, "")
			if _, human, err := synccmdtest.StackRun(t, l.ctx, settledTop, l.options(300)); err == nil || !strings.Contains(err.Error(), "owed") {
				t.Fatalf("the owing run: %v, want its steps owed\n%s", err, human)
			}
			for _, f := range []string{l.fail, l.block} {
				if err := os.Remove(f); err != nil {
					t.Fatal(err)
				}
			}
			was, before := l.owed(t), l.refs(t)
			stop := func(opts *synccmd.RunOptions) {
				opts.Hooks.Wrote, opts.Steps = c.at.hook(), &synccmd.StepsOptions{}
			}
			l.rebase(t, 400, stop)
			l.undo(t, 450)
			if got := l.refs(t); got != before {
				t.Fatalf("undo left\n%s\nwant\n%s", got, before)
			}
			if got := l.owed(t); !reflect.DeepEqual(got, was) {
				t.Errorf("owed after undo: %+v, want %+v", got, was)
			}
			l.rebase(t, 500, stop)
			l.ranSteps(t)
			l.settle(t, 500, c.left)
			l.ended(t, "chore: regen", "feat: c")
		})
	}
}

// Undo of a steps run taken up brings back tips that lack what its steps made, so the
// push the owing run left for later goes with it, wherever the run was stopped.
func TestUndoOfASettledStepsRunDropsThePushOfTheOwingRun(t *testing.T) {
	t.Parallel()
	skipShort(t)
	for _, at := range []stopAt{{wtsync.WroteCommit, 1}, {wtsync.WroteHandover, 3}, {wtsync.WroteMoved, 1}, {wtsync.WroteMarked, 1}} {
		t.Run(at.String(), func(t *testing.T) {
			t.Parallel()
			l := newSettleLine(t, true)
			gittest.WriteFile(t, l.fail, "")
			if _, human, err := synccmdtest.StackRun(t, l.ctx, settledTop, l.options(300)); err == nil || !strings.Contains(err.Error(), "owed") {
				t.Fatalf("the owing run: %v, want its step owed\n%s", err, human)
			}
			if err := os.Remove(l.fail); err != nil {
				t.Fatal(err)
			}
			before := l.refs(t)
			l.rebase(t, 400, func(opts *synccmd.RunOptions) { opts.Hooks.Wrote, opts.Steps = at.hook(), &synccmd.StepsOptions{} })
			if human, err := l.resume(t); err == nil || !strings.Contains(err.Error(), "owed") {
				t.Fatalf("the resume: %v, want the other step owed\n%s", err, human)
			}
			l.undo(t, 450)
			if got := l.refs(t); got != before {
				t.Fatalf("undo left\n%s\nwant\n%s", got, before)
			}
			if rec, ok, err := wtsync.ReadPushRecord(l.ctx.Repo.MainRoot, settledTop); err != nil || ok {
				t.Errorf("the push record is still there: %+v, %v", rec, err)
			}
		})
	}
}

// What the end of a run cannot write down leaves its handover and its record, with
// nothing pushed: a resume finishes it once it can.
func TestAStackRunThatCannotWriteDownItsEndIsFinishedByAResume(t *testing.T) {
	t.Parallel()
	skipShort(t)
	common := func(t *testing.T, l *settleLine, name string) string {
		t.Helper()
		return filepath.Join(testkit.GitOut(t, l.ctx.Repo.MainRoot, "rev-parse", "--path-format=absolute", "--git-common-dir"), name)
	}
	readOnly := func(t *testing.T, dir string) (mend func()) {
		t.Helper()
		chmod := func(mode os.FileMode) {
			if err := os.Chmod(dir, mode); err != nil {
				t.Error(err)
			}
		}
		chmod(0o555)
		t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })
		return func() { chmod(0o755) }
	}
	// inTheWay puts a folder at path, which is neither written nor removed.
	inTheWay := func(t *testing.T, path string) (mend func()) {
		t.Helper()
		was, err := os.ReadFile(path)
		if err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		_ = os.Remove(path)
		testkit.WriteFile(t, path, "in-the-way", "")
		return func() {
			if err := os.RemoveAll(path); err != nil {
				t.Error(err)
			}
			if was != nil {
				gittest.WriteFile(t, path, string(was))
			}
		}
	}
	for _, c := range []struct {
		name  string
		adopt bool   // the run is the resume of an adopted line
		at    stopAt // none for once the last layer has moved
		// stop makes the next write fail, until mend.
		stop func(t *testing.T, l *settleLine, gitDir string) (mend func())
		want string
		owes bool // the resume leaves the check owed
	}{
		{name: "the checks that have run", adopt: true, want: "which checks have run could not be written down",
			stop: func(t *testing.T, _ *settleLine, gitDir string) func() {
				return inTheWay(t, wtsync.StatePath(gitDir)+".tmp")
			}, owes: true},
		{name: "the push", at: stopAt{syncrun.StackSettled, 1}, want: "the push left for later could not be written down",
			stop: func(t *testing.T, l *settleLine, _ string) func() {
				path := common(t, l, "wt-sync-push")
				mend := inTheWay(t, path)
				_ = os.RemoveAll(path)
				gittest.WriteFile(t, path, "")
				return mend
			}},
		{name: "the checks owed", adopt: true, at: stopAt{syncrun.StackSettled, 1}, want: "the checks still owed could not be written down",
			stop: func(t *testing.T, l *settleLine, _ string) func() { return readOnly(t, common(t, l, "wt-sync-owed")) }, owes: true},
		{name: "the settled record", at: stopAt{syncrun.StackKept, 1}, want: "the stack's record: ",
			stop: func(t *testing.T, l *settleLine, _ string) func() { return readOnly(t, common(t, l, "wt-sync-stack")) }},
		{name: "the handover's removal", at: stopAt{syncrun.StackMarked, 1}, want: "the handover could not be removed",
			stop: func(t *testing.T, _ *settleLine, gitDir string) func() { return inTheWay(t, wtsync.StatePath(gitDir)) }},
	} {
		t.Run(strings.ReplaceAll(c.name, " ", "_"), func(t *testing.T) {
			t.Parallel()
			l := newSettleLine(t, true)
			top := []string{"chore: regen", "feat: c"}
			if c.adopt {
				top = l.stopAtCheck(t, true)
			}
			gitDir, err := wtsync.GitDir(l.wt)
			if err != nil {
				t.Fatal(err)
			}
			mend, left := func() {}, c.at.n
			wrote := func(stage string) {
				if stage == c.at.stage {
					if left--; left == 0 {
						mend = c.stop(t, l, gitDir)
					}
				}
				if c.adopt && c.at.stage == syncrun.StackSettled && stage == wtsync.WroteResult {
					gittest.WriteFile(t, l.check, "") // it fails at the adopted tips
				}
			}
			remote := bareRefs(t, l.bare)
			var human string
			if c.adopt {
				opts := resumeNow(420)
				opts.Adopt, opts.Push, opts.Hooks.Wrote = true, syncrun.PushAlways, wrote
				opts.Hooks.AfterMove = func(m wtsync.LayerMove) error {
					if c.at.stage == "" && m.Branch == "low2" {
						mend = c.stop(t, l, gitDir)
					}
					return nil
				}
				human, err = l.resumeWith(opts)
			} else {
				opts := l.options(400)
				opts.Push, opts.Hooks.Wrote = syncrun.PushAlways, wrote
				_, human, err = synccmdtest.StackRun(t, l.ctx, settledTop, opts)
			}
			mend()
			_ = os.Remove(l.check)
			if err == nil || !strings.Contains(err.Error()+human, c.want) || !strings.Contains(err.Error()+human, "wt sync resume "+settledTop) {
				t.Fatalf("%v, want %q and the resume named\n%s", err, c.want, human)
			}
			if got := bareRefs(t, l.bare); got != remote {
				t.Fatalf("origin is\n%s\nwas\n%s\n%s", got, remote, human)
			}
			if held, err := wtsync.HasPlan(gitDir); err != nil || !held {
				t.Errorf("the handover: %v, %v; want it left", held, err)
			}
			if _, ok, err := wtsync.ReadStackRecord(l.ctx.Repo.MainRoot, 400); err != nil || !ok {
				t.Errorf("the stack's record: %v, %v; want it left", ok, err)
			}
			human, err = l.resume(t)
			if c.owes != (err != nil) || c.owes && !strings.Contains(err.Error(), named(l.checked)) {
				t.Fatalf("the resume: %v, want the check owed: %v\n%s", err, c.owes, human)
			}
			l.noRun(t, 400)
			if !c.owes {
				l.finished(t, top...)
				return
			}
			if human, err := l.steps(t, 450); err != nil {
				t.Fatalf("steps: %v\n%s", err, human)
			}
			l.ended(t, top...)
		})
	}
}

// A handover whose marker is gone is no handover: what is left of it is said, and the
// run is done.
func TestAStackRunThatLeavesAFileOfItsHandoverIsDone(t *testing.T) {
	t.Parallel()
	skipShort(t)
	l := newSettleLine(t, true)
	gitDir, err := wtsync.GitDir(l.wt)
	if err != nil {
		t.Fatal(err)
	}
	opts := l.options(400)
	opts.Hooks.Wrote = func(stage string) {
		if stage == syncrun.StackMarked {
			if err := os.Remove(wtsync.PlanPath(gitDir)); err != nil {
				t.Error(err)
			}
			testkit.WriteFile(t, wtsync.PlanPath(gitDir), "in-the-way", "")
		}
	}
	_, human, err := synccmdtest.StackRun(t, l.ctx, settledTop, opts)
	if err != nil || !strings.Contains(human, "a file of the handover could not be removed") || strings.Contains(human, "wt sync resume") {
		t.Fatalf("%v, want the file named and no resume\n%s", err, human)
	}
	l.noRun(t, 400)
	l.finished(t, "chore: regen", "feat: c")
}

// A check a run does not run is in the record wt sync steps clears, and is no
// person's to run.
func TestACheckLeftOwedIsForStepsToRun(t *testing.T) {
	t.Parallel()
	skipShort(t)
	l := newSettleLineWith(t, "conflicts: []\neach_commit:\n  - run: "+inInfo("git log -1 --format=%s >> $d/checked")+"\n    needs: [docker]\n")
	opts := l.options(400)
	opts.Probes, opts.AllowOwed = synccmdtest.DockerDown().Probes(), true
	_, human, err := synccmdtest.StackRun(t, l.ctx, settledTop, opts)
	if err == nil || !strings.Contains(human, "owed checks: wt sync steps "+settledTop+" --stack runs them") {
		t.Fatalf("%v, want steps named for the check\n%s", err, human)
	}
	taken(t, l.checked)
	if human, err := l.steps(t, 450); err != nil {
		t.Fatalf("steps: %v\n%s", err, human)
	}
	if ran, want := taken(t, l.checked), []string{"feat: a", "feat: b", "feat: c"}; !slices.Equal(ran, want) {
		t.Errorf("steps ran the check at %q, want %q", ran, want)
	}
	l.ended(t, "feat: c")
}

// A handover of an older wt does not name the run at work on it: a resume leaves its
// own lock out of it, so that no other verb takes that lock for one left behind. What
// cannot be removed is still a handover, and no advice names checks nothing holds.
func TestAResumeOfAnOlderHandoverLeavesItAsItIs(t *testing.T) {
	t.Parallel()
	skipShort(t)
	if os.Geteuid() == 0 {
		t.Skip("root writes into a folder that is read-only") //skip-ok: root ignores the mode of a folder
	}
	l := newSettleLine(t, true)
	l.rebase(t, 400, func(opts *synccmd.RunOptions) { opts.Hooks.Wrote = stopAt{wtsync.WroteDone, 2}.hook() })
	gitDir, err := wtsync.GitDir(l.wt)
	if err != nil {
		t.Fatal(err)
	}
	was, _, err := wtsync.ReadState(gitDir)
	if err != nil {
		t.Fatal(err)
	}
	was.Lock = wtsync.LeftLock{PID: 1 << 30, Started: 1}
	was.Format, was.Settle.Record, was.Settle.Owed = 1, nil, []string{"a check by hand"}
	if err := wtsync.WriteState(gitDir, was); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(gitDir, 0o755) })
	opts := resumeNow(1000)
	opts.Hooks.Wrote = func(stage string) {
		switch stage {
		case syncrun.StackSettled:
			if st, _, err := wtsync.ReadState(gitDir); err != nil || st.Lock != was.Lock {
				t.Errorf("the handover names the lock %+v, %v; want %+v", st.Lock, err, was.Lock)
			}
		case syncrun.StackMarked:
			if err := os.Chmod(gitDir, 0o555); err != nil {
				t.Error(err)
			}
		}
	}
	human, err := l.resumeWith(opts)
	if err == nil || !strings.Contains(err.Error(), "the handover could not be removed") || strings.Contains(human, "wt sync steps") {
		t.Fatalf("%v, want the handover left, and no steps named\n%s", err, human)
	}
	if err := os.Chmod(gitDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(gitDir, wtsync.LockName)); err != nil {
		t.Fatal(err)
	}
	if human, err := l.resume(t); err == nil || !strings.Contains(err.Error(), "a check by hand") {
		t.Fatalf("the resume again: %v, want the check named\n%s", err, human)
	}
	l.noRun(t, 400)
}

// A steps run over a line that moved since its steps were left owed leaves the record
// of them, and so do the undo and the resume of one that was stopped.
func TestAStoppedStepsRunOverAMovedLineLeavesWhatIsOwed(t *testing.T) {
	t.Parallel()
	skipShort(t)
	for _, at := range []stopAt{{wtsync.WroteHandover, 1}, {wtsync.WroteCommit, 1}, {wtsync.WroteHandover, 3}} {
		t.Run(at.String(), func(t *testing.T) {
			t.Parallel()
			l := newSettleLine(t, true)
			gittest.WriteFile(t, l.fail, "")
			if _, human, err := synccmdtest.StackRun(t, l.ctx, settledTop, l.options(300)); err == nil || !strings.Contains(err.Error(), "owed") {
				t.Fatalf("the owing run: %v, want its step owed\n%s", err, human)
			}
			if err := os.Remove(l.fail); err != nil {
				t.Fatal(err)
			}
			testkit.GitIn(t, l.wt, "commit", "-q", "--allow-empty", "-m", "feat: later")
			was, before := l.owed(t), l.refs(t)
			stop := func(opts *synccmd.RunOptions) { opts.Hooks.Wrote, opts.Steps = at.hook(), &synccmd.StepsOptions{} }
			l.rebase(t, 400, stop)
			l.undo(t, 450)
			if got := l.refs(t); got != before {
				t.Fatalf("undo left\n%s\nwant\n%s", got, before)
			}
			if got := l.owed(t); !reflect.DeepEqual(got, was) {
				t.Errorf("owed after undo: %+v, want %+v", got, was)
			}
			l.rebase(t, 500, stop)
			if human, err := l.resume(t); err == nil || !strings.Contains(err.Error(), "owed") {
				t.Fatalf("the resume: %v, want a step owed\n%s", err, human)
			}
			l.noRun(t, 500)
			remote := bareRefs(t, l.bare)
			for unrecorded, want := range map[bool]string{false: "2 steps still owed", true: "has a push record"} {
				if human, err := l.push(unrecorded); err == nil || !strings.Contains(err.Error(), want) || bareRefs(t, l.bare) != remote {
					t.Errorf("push, --unrecorded %v: %v, want %q\n%s", unrecorded, err, want, human)
				}
			}
			if got := l.owed(t); !reflect.DeepEqual(got, was) {
				t.Errorf("owed after the resume: %+v, want %+v", got, was)
			}
		})
	}
}

// The commits a reorder's layer steps made are the run's, and not taken for ones the
// planned order lacks, when a layer step is owed beside them.
func TestAStoppedReorderWithALayerStepOwedIsFinished(t *testing.T) {
	t.Parallel()
	skipShort(t)
	block := filepath.Join(t.TempDir(), "block")
	gittest.WriteFile(t, block, "")
	o := newOrderedWith(t, "defer:\n  - run: git log -1 --format=%s > gen.txt\n    paths: ['*.txt']\n    each: layer\n    commit: \"chore: regenerate\"\n"+
		"  - run: test ! -e "+block+"\n    each: layer\n")
	o.mark(t, o.bump, "Before", o.first)
	before := o.refs(t)
	opts := synccmdtest.NoAgents()
	opts.Now, opts.Push = func() time.Time { return time.Unix(0, 400) }, syncrun.PushNever
	opts.Hooks.Wrote = stopAt{wtsync.WroteResult, 1}.hook()
	func() {
		var human bytes.Buffer
		defer wantStopped(t, &human)
		_, _, err := o.run(t, opts)
		t.Logf("the run ended: %v", err)
	}()
	var human bytes.Buffer
	err := syncfix.SyncResume(o.ctx, ordBranch, resumeNow(420), &human)
	if err == nil || !strings.Contains(err.Error(), "owed") || !strings.Contains(err.Error(), "layer 3/3") {
		t.Fatalf("the resume: %v, want the layer steps owed\n%s", err, human.String())
	}
	after := o.refs(t)
	for _, b := range []string{"layer-a", "layer-b", ordBranch} {
		if after[b] == before[b] {
			t.Errorf("%s was not moved\n%s", b, human.String())
		}
	}
	if got := o.subjects(t, "layer-a"); !slices.Contains(got, ordBump) {
		t.Errorf("layer-a is %q, want the bump in it", got)
	}
}

// low1Moved stops a run once its first layer is moved, and not the second.
func low1Moved(m wtsync.LayerMove) error {
	if m.Branch == "low1" {
		panic(stopped{})
	}
	return nil
}

func TestAStackRunStoppedBetweenTwoLayerMovesIsUndoneOrFinished(t *testing.T) {
	t.Parallel()
	skipShort(t)
	l := newSettleLine(t, true)
	stop := func(opts *synccmd.RunOptions) { opts.Hooks.AfterMove = low1Moved }
	l.rebase(t, 400, stop)
	l.undo(t, 450)
	if got := l.refs(t); got != l.before {
		t.Fatalf("undo left\n%s\nwant\n%s", got, l.before)
	}
	l.rebase(t, 500, stop)
	l.ranSteps(t)
	l.settle(t, 500, "")
	l.finished(t, "chore: regen", "feat: c")
}

// A resume is itself stopped after its rebase, and taken up by the next one. With
// adopt, the rebase was finished by hand with a commit on top.
func TestAResumeStoppedAfterItsRebaseIsFinishedByTheNext(t *testing.T) {
	t.Parallel()
	skipShort(t)
	for _, c := range []struct {
		at      stopAt // none for between two layer moves
		left    string
		checked bool // the adopted commits, which are checked once the layers have moved
	}{
		{at: stopAt{wtsync.WroteHandover, 1}, left: "regen after"},
		{at: stopAt{wtsync.WroteCommit, 1}, left: "after"},
		{},
		{at: stopAt{syncrun.StackSettled, 1}, checked: true},
		{at: stopAt{syncrun.StackMarked, 1}, checked: true},
	} {
		for _, adopt := range []bool{false, true} {
			name := cmp.Or(c.at.stage, "moves")
			if adopt {
				name += "_adopt"
			}
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				testStoppedResume(t, c.at, c.left, adopt, c.checked)
			})
		}
	}
}

// stopAtCheck leaves the rebase of a run at 400 to wt sync resume, stopped at a check
// that no longer fails, or with adopt finished by hand with a commit on top. top is
// what the line's own commits are to be.
func (l *settleLine) stopAtCheck(t *testing.T, adopt bool) (top []string) {
	t.Helper()
	gittest.WriteFile(t, l.check, "")
	if _, human, err := synccmdtest.StackRun(t, l.ctx, settledTop, l.options(400)); err == nil || !strings.Contains(err.Error(), "needs you") {
		t.Fatalf("the run: %v, want a stop at the check\n%s", err, human)
	}
	if err := os.Remove(l.check); err != nil {
		t.Fatal(err)
	}
	if !adopt {
		return []string{"chore: regen", "feat: c"}
	}
	testkit.GitTry(t, l.wt, "rebase", "--continue")
	gitLine{t, l.wt}.commit("feat: d", "d.txt")
	return []string{"chore: regen", "feat: d", "feat: c"}
}

// The handover a resume leaves once it has finished a rebase names that resume, not the
// run whose rebase it took over: killed, its lock is known for one left behind.
func TestAResumeThatFinishesARebaseIsTheOneItsHandoverNames(t *testing.T) {
	t.Parallel()
	skipShort(t)
	for _, adopt := range []bool{false, true} {
		t.Run(fmt.Sprintf("adopt_%v", adopt), func(t *testing.T) {
			t.Parallel()
			l := newSettleLine(t, true)
			l.stopAtCheck(t, adopt)
			opts := resumeNow(5 * int64(time.Second))
			opts.Adopt = adopt
			handoverNamesResume(t, l.ctx, settledTop, l.wt, opts)
		})
	}
	t.Run("drop", func(t *testing.T) {
		t.Parallel()
		ctx, s, lifted, trunk, _ := liftedLine(t, false)
		runToLiftedStop(t, ctx, s, lifted, trunk)
		handoverNamesResume(t, ctx, gittest.StackTmp, s.Paths[gittest.StackTmp], dropResume(lifted))
	})
}

// handoverNamesResume runs the resume of the line work in wt, whose clock says 5
// seconds, and fails unless the handover names it before its first step.
func handoverNamesResume(t *testing.T, ctx *kit.Context, work, wt string, opts syncfix.ResumeOptions) {
	t.Helper()
	gitDir, err := wtsync.GitDir(wt)
	if err != nil {
		t.Fatal(err)
	}
	host, err := os.Hostname()
	if err != nil {
		t.Fatal(err)
	}
	var got wtsync.LeftLock
	opts.Hooks.Wrote = func(stage string) {
		if stage == wtsync.WroteOwed {
			st, _, err := wtsync.ReadState(gitDir)
			if err != nil {
				t.Error(err)
			}
			got = st.Lock
		}
	}
	var human bytes.Buffer
	err = syncfix.SyncResume(ctx, work, opts, &human)
	if want := (wtsync.LeftLock{PID: os.Getpid(), Started: 5, Host: host}); got != want {
		t.Errorf("the handover names %+v, want %+v; the resume: %v\n%s", got, want, err, human.String())
	}
}

func testStoppedResume(t *testing.T, at stopAt, left string, adopt, checked bool) {
	t.Helper()
	l := newSettleLine(t, true)
	top := l.stopAtCheck(t, adopt)
	opts := resumeNow(420)
	opts.Adopt = adopt
	if at.stage == "" {
		opts.Hooks.AfterMove = low1Moved
	} else {
		opts.Hooks.Wrote = at.hook()
	}
	func() {
		var human bytes.Buffer
		defer wantStopped(t, &human)
		err := syncfix.SyncResume(l.ctx, settledTop, opts, &human)
		t.Logf("the resume ended: %v", err)
	}()
	l.ranSteps(t)
	if !adopt || checked {
		l.settle(t, 400, left)
		l.finished(t, top...)
		return
	}
	// The checks of the adopted commits have not run: they are owed too, and keep
	// the line off its remote until they have.
	check, owes := "test ! -e "+named(l.check), "1 check"
	regenIn := !strings.Contains(left, "regen")
	if regenIn {
		// What regen committed is due a check no adopted commit is.
		owes = "2 checks"
	}
	taken(t, l.checked)
	taken(t, l.made)
	if human, err := l.resume(t); err == nil || !strings.Contains(err.Error(), check) || strings.Contains(err.Error(), named(l.made)) != regenIn {
		t.Fatalf("the resume: %v, want %s left owed\n%s", err, owes, human)
	}
	if ran := taken(t, l.checked); len(ran) > 0 {
		t.Errorf("the resume ran the check at %q", ran)
	}
	l.noRun(t, 400)
	before := bareRefs(t, l.bare)
	for unrecorded, want := range map[bool]string{false: "nothing recorded to push", true: owes + ": wt sync steps " + settledTop + " --stack runs"} {
		if human, err := l.push(unrecorded); err == nil || !strings.Contains(err.Error(), want) || bareRefs(t, l.bare) != before {
			t.Errorf("push, --unrecorded %v: %v, want %q\n%s", unrecorded, err, want, human)
		}
	}
	if human, err := l.steps(t, 450); err != nil {
		t.Fatalf("steps: %v\n%s", err, human)
	}
	if ran := l.ranSteps(t); ran != left {
		t.Errorf("steps ran %q, want %q", ran, left)
	}
	want, wantMade := []string{"feat: a", "feat: b", "feat: c", "feat: d"}, []string(nil)
	if regenIn {
		want, wantMade = append(want, "chore: regen"), []string{"chore: regen"}
	}
	if ran, made := taken(t, l.checked), taken(t, l.made); !slices.Equal(ran, want) || !slices.Equal(made, wantMade) {
		t.Errorf("steps ran the checks at %q and %q, want %q and %q", ran, made, want, wantMade)
	}
	l.ended(t, top...)
	if strings.Contains(left, "regen") {
		// The steps run recorded the push of the commit it made, without the layers.
		if human, err := l.pushWith(syncfix.PushLaterOptions{Forget: true}); err != nil {
			t.Fatalf("push --forget: %v\n%s", err, human)
		}
	}
	if human, err := l.push(true); err != nil {
		t.Fatalf("push: %v\n%s", err, human)
	}
	l.pushed(t)
}

func (l *settleLine) push(unrecorded bool) (string, error) {
	return l.pushWith(syncfix.PushLaterOptions{Unrecorded: unrecorded})
}

func (l *settleLine) pushWith(opts syncfix.PushLaterOptions) (string, error) {
	opts.Push = syncrun.PushAlways
	var human bytes.Buffer
	err := syncfix.SyncPushLater(l.ctx, settledTop, opts, &human)
	return human.String(), err
}

// A commit made on the line since is a person's: neither verb takes it for the
// run's, and nothing moves.
func TestAStoppedStackRunWhoseLineMovedIsRefused(t *testing.T) {
	t.Parallel()
	skipShort(t)
	l := newSettleLine(t, true)
	l.rebase(t, 400, func(opts *synccmd.RunOptions) { opts.Hooks.Wrote = stopAt{wtsync.WroteResult, 1}.hook() })
	gitLine{t, l.wt}.commit("feat: mine", "mine.txt")
	before := l.refs(t)
	for verb, run := range map[string]func() (string, error){
		"resume": func() (string, error) { return l.resume(t) },
		"undo":   func() (string, error) { return l.tryUndo(t, 450) },
	} {
		if human, err := run(); err == nil || !strings.Contains(err.Error(), "moved since") || l.refs(t) != before {
			t.Errorf("%s: %v, want the moved line refused\n%s", verb, err, human)
		}
	}
}

// lineOfChild names the repository to the child process of
// TestAStackRunAtWorkIsLeftToItUntilItIsKilled.
const lineOfChild = "WT_TEST_STACK_LINE"

// A run inside a step holds its line: another process neither resumes nor undoes
// it. Once that run is killed, its lock and its handover left behind, both do.
func TestAStackRunAtWorkIsLeftToItUntilItIsKilled(t *testing.T) {
	skipShort(t)
	if main := os.Getenv(lineOfChild); main != "" {
		ctx, err := kit.Open(main, &bytes.Buffer{})
		if err != nil {
			t.Fatal(err)
		}
		opts := synccmdtest.NoAgents()
		opts.Now, opts.Push = nil, syncrun.PushNever
		_, human, err := synccmdtest.StackRun(t, ctx, settledTop, opts)
		t.Fatalf("the run ended: %v\n%s", err, human)
	}
	t.Parallel()
	l := newSettleLine(t, true)
	resume := func() (string, error) {
		opts := resumeNow(0)
		opts.Now = nil
		return l.resumeWith(opts)
	}
	undo := func() (string, error) {
		var human bytes.Buffer
		opts := syncfix.UndoOptions{VerbOptions: synccmdtest.NoAgents().VerbOptions}
		opts.Now = nil
		err := syncfix.SyncUndo(l.ctx, settledTop, opts, &human)
		return human.String(), err
	}
	for _, finish := range []bool{false, true} {
		kill := l.runInStep(t)
		rebased := l.refs(t)
		if human, err := resume(); err == nil || !strings.Contains(err.Error(), "still at work") {
			t.Fatalf("resume of a run at work: %v, want it refused\n%s", err, human)
		}
		if human, err := undo(); err == nil || !strings.Contains(err.Error(), "process is still running") {
			t.Fatalf("undo of a run at work: %v, want it refused\n%s", err, human)
		}
		if l.refs(t) != rebased {
			t.Fatal("a refused verb moved a branch")
		}
		l.named(t, true)
		kill()
		l.named(t, false)
		if !finish {
			if human, err := undo(); err != nil || l.refs(t) != l.before {
				t.Fatalf("undo of the killed run: %v\n%s", err, human)
			}
			continue
		}
		human, err := resume()
		if err == nil || !strings.Contains(err.Error(), "owed") {
			t.Fatalf("resume of the killed run: %v, want its steps owed\n%s", err, human)
		}
		opts := synccmdtest.NoAgents()
		opts.Now, opts.Push, opts.Steps = nil, syncrun.PushNever, &synccmd.StepsOptions{}
		if _, human, err := synccmdtest.StackRun(t, l.ctx, settledTop, opts); err != nil {
			t.Fatalf("steps: %v\n%s", err, human)
		}
		l.finished(t, "chore: regen", "feat: c")
	}
}

// named fails unless the overview says of the line that its run is at work, or
// waits to be settled, and doctor names the second alone.
func (l *settleLine) named(t *testing.T, atWork bool) {
	t.Helper()
	want := "its layers are not settled"
	if atWork {
		want = "still at work"
	}
	var look, doctor bytes.Buffer
	if err := synccmd.Sync(l.ctx, synccmd.SyncOptions{NoFetch: true}, &look); err != nil || !strings.Contains(look.String(), want) {
		t.Errorf("the overview: %v, want %q\n%s", err, want, look.String())
	}
	if err := synccmd.SyncDoctor(l.ctx, synccmd.DoctorOptions{}, &doctor); err != nil || strings.Contains(doctor.String(), "wt sync resume "+settledTop) == atWork {
		t.Errorf("doctor: %v, of a run at work: %v\n%s", err, atWork, doctor.String())
	}
}

// runInStep starts a run of the line in a process of its own and returns once it is
// inside its first step. kill ends the process there, the step with it.
func (l *settleLine) runInStep(t *testing.T) (kill func()) {
	t.Helper()
	l.ranSteps(t)
	gittest.WriteFile(t, l.hold, "")
	cmd := exec.Command(os.Args[0], "-test.run=^"+t.Name()+"$", "-test.count=1") //nolint:gosec // G702: re-runs this test binary with its own test name
	cmd.Env = append(os.Environ(), lineOfChild+"="+l.ctx.Repo.MainRoot, "TMPDIR="+t.TempDir())
	var out testkit.LockedBuffer
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	ended := make(chan struct{})
	go func() { _ = cmd.Wait(); close(ended) }()
	kill = func() {
		_ = cmd.Process.Kill()
		<-ended
		_ = os.Remove(l.hold)
	}
	t.Cleanup(kill)
	for deadline := time.Now().Add(2 * time.Minute); !testkit.Exists(l.ran); time.Sleep(20 * time.Millisecond) {
		select {
		case <-ended:
			t.Fatalf("the run ended before its step:\n%s", out.String())
		default:
		}
		if time.Now().After(deadline) {
			t.Fatalf("the run did not reach its step:\n%s", out.String())
		}
	}
	return kill
}
