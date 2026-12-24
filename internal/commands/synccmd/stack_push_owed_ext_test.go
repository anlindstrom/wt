package synccmd_test

import (
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/anlindstrom/wt/internal/agents"
	"github.com/anlindstrom/wt/internal/commands/synccmd"
	"github.com/anlindstrom/wt/internal/commands/synccmd/synccmdtest"
	"github.com/anlindstrom/wt/internal/commands/syncfix"
	"github.com/anlindstrom/wt/internal/commands/syncrun"
	"github.com/anlindstrom/wt/internal/commands/testkit"
	"github.com/anlindstrom/wt/internal/gittest"
	"github.com/anlindstrom/wt/internal/wtsync"
)

// owedLine is a FoldLine with a bare origin, whose per-layer step fails while
// the file block exists. fold says its generator really writes; otherwise the
// step changes nothing, so wt sync steps moves no branch.
type owedLine struct {
	*pushedLine
	block, tmp string
}

func newOwedLine(t *testing.T, fold bool, extra ...string) *owedLine {
	t.Helper()
	return newOwedLineWith(t, func(block string) string {
		var yaml string
		if fold {
			yaml = strings.Replace(gittest.FoldYAML("max-plus-patch"), "run: ./gen.sh", "run: test ! -e "+block+" && ./gen.sh", 1)
		} else {
			yaml = strings.Split(gittest.FoldYAML("max-plus-patch"), "defer:")[0] + "defer:\n  - run: test ! -e " + block + "\n    each: layer\n"
		}
		return yaml + strings.Join(extra, "")
	})
}

// newOwedLineWith is newOwedLine with the declaration its own, given the file
// that blocks its step.
func newOwedLineWith(t *testing.T, declare func(block string) string) *owedLine {
	t.Helper()
	block := filepath.Join(t.TempDir(), "block")
	if err := os.WriteFile(block, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	ctx, s := synccmdtest.FoldLine(t, declare(block))
	testkit.GitIn(t, s.Paths["f3"], "checkout", "--", ".")
	p := &pushedLine{ctx: ctx, origin: "origin.git"}
	p.bare = p.addRemote(t, "origin")
	return &owedLine{pushedLine: p, block: block, tmp: s.Paths[gittest.FoldTmp]}
}

// owedRun is the run that ends with the step owed.
func (l *owedLine) owedRun(t *testing.T, push syncrun.PushMode) (syncrun.RunResult, string) {
	t.Helper()
	opts := synccmdtest.NoAgents()
	opts.Now = func() time.Time { return time.Unix(0, 400) }
	opts.Push = push
	res, human, err := synccmdtest.StackRun(t, l.ctx, gittest.FoldTmp, opts)
	if err == nil || !strings.Contains(err.Error(), "owed") {
		t.Fatalf("err %v, want the step owed\n%s", err, human)
	}
	return res, human
}

func (l *owedLine) steps(t *testing.T, push syncrun.PushMode, epoch int64) (string, error) {
	t.Helper()
	opts := synccmdtest.NoAgents()
	opts.Now = func() time.Time { return time.Unix(0, epoch) }
	opts.Push = push
	opts.Steps = &synccmd.StepsOptions{}
	_, human, err := synccmdtest.StackRun(t, l.ctx, gittest.FoldTmp, opts)
	return human, err
}

func (l *owedLine) push(t *testing.T, dryRun bool) (string, error) {
	t.Helper()
	var human bytes.Buffer
	opts := syncfix.PushLaterOptions{DryRun: dryRun}
	opts.Push = syncrun.PushAlways
	err := syncfix.SyncPushLater(l.ctx, gittest.FoldTmp, opts, &human)
	return human.String(), err
}

func (l *owedLine) unblock(t *testing.T) {
	t.Helper()
	if err := os.Remove(l.block); err != nil {
		t.Fatal(err)
	}
}

// pushed fails unless every branch of the line is on origin at its local tip.
func (l *owedLine) pushed(t *testing.T, human string) {
	t.Helper()
	main := l.ctx.Repo.MainRoot
	for _, b := range []string{"f1", "f2", "f3", "f4", "f5", gittest.FoldTmp} {
		if got, want := refIn(t, l.bare, b), testkit.GitOut(t, main, "rev-parse", "refs/heads/"+b); got != want {
			t.Errorf("origin %s is at %s, want the local tip %s\n%s", b, got, want, human)
		}
	}
}

// refused fails unless a push and its dry run both refuse, naming the owed
// step and the command that runs it, and origin stays as it was.
func (l *owedLine) refused(t *testing.T) {
	t.Helper()
	before := bareRefs(t, l.bare)
	for _, dry := range []bool{true, false} {
		human, err := l.push(t, dry)
		if err == nil || !strings.Contains(err.Error(), "at f1") || !strings.Contains(err.Error(), "wt sync steps tmp/fold --stack") {
			t.Errorf("dry run %v: err %v, want a refusal naming the owed step and wt sync steps\n%s", dry, err, human)
		}
	}
	if bareRefs(t, l.bare) != before {
		t.Error("the refused push moved the remote")
	}
}

// wt#284: a run that ends with steps owed keeps its push record, which no push
// takes until wt sync steps has run them; the steps run folds output into the
// layers, and the push then sends its tips over the owing run's leases.
func TestStepsRunMakesTheOwingRunsRecordPushable(t *testing.T) {
	t.Parallel()
	skipShort(t)
	l := newOwedLine(t, true)
	res, human := l.owedRun(t, syncrun.PushNever)
	owing, ok, err := wtsync.ReadPushRecord(l.ctx.Repo.MainRoot, gittest.FoldTmp)
	if err != nil || !ok {
		t.Fatalf("no push record for the owing run: %v\n%s", err, human)
	}
	want := []string{"wt", "sync", "steps", gittest.FoldTmp, "--stack"}
	if st := synccmdtest.Participant(t, res, gittest.FoldTmp).Stack; st.PushLaterCommand != nil || !slices.Equal(st.StepsCommand, want) {
		t.Errorf("pushLaterCommand %q and stepsCommand %q, want none and %q\n%s", st.PushLaterCommand, st.StepsCommand, want, human)
	}
	if strings.Contains(human, "push: wt sync push") {
		t.Errorf("the run offers a push that refuses:\n%s", human)
	}
	l.refused(t)

	l.unblock(t)
	if human, err = l.steps(t, syncrun.PushNever, 500); err != nil {
		t.Fatalf("steps: %v\n%s", err, human)
	}
	rec, _, err := wtsync.ReadPushRecord(l.ctx.Repo.MainRoot, gittest.FoldTmp)
	if err != nil {
		t.Fatal(err)
	}
	was, _ := owing.Merged()
	now, _ := rec.Merged()
	if was[0].New == now[0].New || was[0].Lease != now[0].Lease {
		t.Errorf("f1: tip %s → %s, lease %s → %s; want the steps run's tip over the owing run's lease", was[0].New, now[0].New, was[0].Lease, now[0].Lease)
	}
	if human, err = l.push(t, true); err != nil || !strings.Contains(human, "would push f1") {
		t.Fatalf("dry run: %v\n%s", err, human)
	}
	if human, err = l.push(t, false); err != nil {
		t.Fatalf("push: %v\n%s", err, human)
	}
	l.pushed(t, human)
}

// A steps run that moves nothing pushes the owing run's record at its end, as
// any run does.
func TestStepsRunThatMovesNothingPushesTheOwingRunsRecord(t *testing.T) {
	t.Parallel()
	skipShort(t)
	l := newOwedLine(t, false)
	l.owedRun(t, syncrun.PushNever)
	l.unblock(t)
	human, err := l.steps(t, syncrun.PushAlways, 500)
	if err != nil {
		t.Fatalf("steps: %v\n%s", err, human)
	}
	l.pushed(t, human)
	if _, ok, _ := wtsync.ReadPushRecord(l.ctx.Repo.MainRoot, gittest.FoldTmp); ok {
		t.Errorf("everything was pushed and the record is kept\n%s", human)
	}
}

// A steps run that fails again leaves the push blocked, though it is a run of
// its own that added nothing to the record.
func TestStepsRunThatFailsAgainKeepsThePushBlocked(t *testing.T) {
	t.Parallel()
	skipShort(t)
	l := newOwedLine(t, false)
	l.owedRun(t, syncrun.PushNever)
	if human, err := l.steps(t, syncrun.PushAlways, 500); err == nil {
		t.Fatalf("steps succeeded with the step still failing\n%s", human)
	}
	l.refused(t)
}

// The line moved by hand between the owing run and wt sync steps: the steps
// run does not clear what is owed, says so, and nothing is pushed.
func TestStepsRunDoesNotClearTheOwedStepsOfAMovedLine(t *testing.T) {
	t.Parallel()
	skipShort(t)
	l := newOwedLine(t, false)
	l.owedRun(t, syncrun.PushNever)
	main := l.ctx.Repo.MainRoot
	path := l.tmp
	testkit.WriteFile(t, path, "by-hand.txt", "x\n")
	testkit.GitIn(t, path, "add", "by-hand.txt")
	testkit.GitIn(t, path, "commit", "-q", "--no-verify", "-m", "feat: by hand")
	before := bareRefs(t, l.bare)
	was, err := wtsync.ReadOwed(main, gittest.FoldTmp)
	if err != nil || was == nil {
		t.Fatalf("owed %+v %v", was, err)
	}
	// With the step still failing, the record is not rewritten either.
	failed, _ := l.steps(t, syncrun.PushAlways, 450)
	if now, err := wtsync.ReadOwed(main, gittest.FoldTmp); err != nil || !reflect.DeepEqual(now, was) {
		t.Errorf("a failing steps run rewrote what is owed: %+v, was %+v (%v)\n%s", now, was, err, failed)
	}
	l.unblock(t)
	human, _ := l.steps(t, syncrun.PushAlways, 500)
	if !strings.Contains(human, "tmp/fold moved since the run of ") || !strings.Contains(human, "wt sync undo tmp/fold") {
		t.Errorf("steps does not say the line moved:\n%s", human)
	}
	if owed, err := wtsync.ReadOwed(main, gittest.FoldTmp); err != nil || owed == nil {
		t.Errorf("the owed steps were cleared: %+v %v\n%s", owed, err, human)
	}
	if human, err := l.push(t, false); err == nil || !strings.Contains(err.Error(), "still owed") {
		t.Errorf("push: err %v, want it blocked\n%s", err, human)
	}
	if bareRefs(t, l.bare) != before {
		t.Error("the remote moved")
	}
}

// Undoing the steps run takes its output away again: the owing run's record,
// whose steps it ran, goes with it.
func TestUndoOfTheStepsRunDropsTheRecordItMadePushable(t *testing.T) {
	t.Parallel()
	skipShort(t)
	l := newOwedLine(t, true)
	l.owedRun(t, syncrun.PushNever)
	l.unblock(t)
	if human, err := l.steps(t, syncrun.PushNever, 500); err != nil {
		t.Fatalf("steps: %v\n%s", err, human)
	}
	var undone bytes.Buffer
	if err := syncfix.SyncUndo(l.ctx, gittest.FoldTmp, syncfix.UndoOptions{VerbOptions: synccmdtest.NoAgents().VerbOptions}, &undone); err != nil {
		t.Fatalf("undo: %v\n%s", err, undone.String())
	}
	if human, err := l.push(t, false); err == nil || !strings.Contains(err.Error(), "nothing recorded to push") {
		t.Errorf("err %v, want nothing recorded\n%s", err, human)
	}
}

// A steps run that passes one step, whose output it folds, and fails another
// leaves a smaller owed set. Undone, the owing run's tips are back without that
// output: nothing of them is left to push, and the next steps run makes the output
// again before its own tips are.
func TestUndoOfAStepsRunThatShrankTheOwedSetOwesEveryStepAgain(t *testing.T) {
	t.Parallel()
	skipShort(t)
	second := filepath.Join(t.TempDir(), "block-second")
	if err := os.WriteFile(second, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	l := newOwedLineWith(t, func(first string) string {
		return strings.Replace(strings.Replace(gittest.FoldYAML("max-plus-patch"), "run: ./gen.sh", "run: test ! -e "+first+" && ./gen.sh", 1),
			"each_commit:", "  - run: test ! -e "+second+"\n    each: layer\neach_commit:", 1)
	})
	l.owedRun(t, syncrun.PushNever)
	main := l.ctx.Repo.MainRoot
	was, err := wtsync.ReadOwed(main, gittest.FoldTmp)
	if err != nil || was == nil {
		t.Fatalf("owed %+v %v", was, err)
	}
	l.unblock(t)
	tip := testkit.GitOut(t, main, "rev-parse", "refs/heads/f1")
	human, _ := l.steps(t, syncrun.PushNever, 500)
	now, err := wtsync.ReadOwed(main, gittest.FoldTmp)
	if err != nil || now == nil || len(now.Steps) >= len(was.Steps) || testkit.GitOut(t, main, "rev-parse", "refs/heads/f1") == tip {
		t.Fatalf("want the first step folded and the second still owed: %+v, was %+v (%v)\n%s", now, was, err, human)
	}
	withOutput := testkit.GitOut(t, main, "rev-parse", "refs/heads/f1^{tree}")
	var undone bytes.Buffer
	if err := syncfix.SyncUndo(l.ctx, gittest.FoldTmp, syncfix.UndoOptions{VerbOptions: synccmdtest.NoAgents().VerbOptions}, &undone); err != nil {
		t.Fatalf("undo: %v\n%s", err, undone.String())
	}
	if o, err := wtsync.ReadOwed(main, gittest.FoldTmp); err != nil || !reflect.DeepEqual(o, was) {
		t.Fatalf("owed %+v %v, want it as the owing run left it: %+v", o, err, was)
	}
	before := bareRefs(t, l.bare)
	if human, err := l.push(t, false); err == nil || !strings.Contains(err.Error(), "nothing recorded to push") {
		t.Errorf("err %v, want nothing recorded\n%s", err, human)
	}
	if bareRefs(t, l.bare) != before {
		t.Error("the remote moved")
	}
	if err := os.Remove(second); err != nil {
		t.Fatal(err)
	}
	if human, err := l.steps(t, syncrun.PushNever, 700); err != nil {
		t.Fatalf("steps after the undo: %v\n%s", err, human)
	}
	if got := testkit.GitOut(t, main, "rev-parse", "refs/heads/f1^{tree}"); got != withOutput {
		t.Errorf("f1 holds tree %s, want the one with the first step's output, %s", got, withOutput)
	}
	if human, err := l.push(t, false); err != nil {
		t.Errorf("push: %v\n%s", err, human)
	} else {
		l.pushed(t, human)
	}
}

// With only the line's own branch left, which a plain push would not create,
// the run names no command for the owed steps either, and says why the line is
// left out.
func TestAnOwingRunWithOnlyAnUncreatedLineNamesNoStepsCommand(t *testing.T) {
	t.Parallel()
	skipShort(t)
	l := newOwedLine(t, false)
	for _, b := range []string{"f1", "f2", "f3", "f4", "f5", gittest.FoldTmp} {
		testkit.GitIn(t, l.bare, "update-ref", "-d", "refs/heads/"+b)
	}
	testkit.GitIn(t, l.ctx.Repo.MainRoot, "fetch", "-q", "--prune", "origin")
	res, human := l.owedRun(t, syncrun.PushNever)
	st := synccmdtest.Participant(t, res, gittest.FoldTmp).Stack
	if st.StepsCommand != nil || st.PushLaterCommand != nil || st.Push == nil || st.Push.LineLeftOut == nil {
		t.Errorf("stepsCommand %q, pushLaterCommand %q, push %+v; want no command and why the line is left out\n%s", st.StepsCommand, st.PushLaterCommand, st.Push, human)
	}
}

// A later run that clears what is owed and keeps no push entry of its own, a
// plain one here: undone, it leaves no record to push the owing run's tips.
func TestUndoOfAPlainRunThatClearedTheOwedStepsDropsTheOwingRecord(t *testing.T) {
	t.Parallel()
	skipShort(t)
	l := newOwedLine(t, false)
	l.owedRun(t, syncrun.PushNever)
	l.unblock(t)
	main := l.ctx.Repo.MainRoot
	testkit.WriteFile(t, main, "later.txt", "x\n")
	testkit.GitIn(t, main, "add", "later.txt")
	testkit.GitIn(t, main, "commit", "-q", "--no-verify", "-m", "feat: later on trunk")
	testkit.GitIn(t, main, "push", "-q", "origin", "main")
	opts := synccmdtest.NoAgents()
	opts.Now = func() time.Time { return time.Unix(0, 600) }
	opts.Push = syncrun.PushNever
	var human bytes.Buffer
	if err := synccmd.SyncRebase(l.ctx, []string{gittest.FoldTmp}, opts, &human); err != nil {
		t.Fatalf("plain run: %v\n%s", err, human.String())
	}
	if owed, err := wtsync.ReadOwed(main, gittest.FoldTmp); err != nil || owed != nil {
		t.Fatalf("the plain run left %+v owed (%v)\n%s", owed, err, human.String())
	}
	var undone bytes.Buffer
	if err := syncfix.SyncUndo(l.ctx, gittest.FoldTmp, syncfix.UndoOptions{VerbOptions: synccmdtest.NoAgents().VerbOptions}, &undone); err != nil {
		t.Fatalf("undo: %v\n%s", err, undone.String())
	}
	before := bareRefs(t, l.bare)
	if human, err := l.push(t, false); err == nil || !strings.Contains(err.Error(), "nothing recorded to push") {
		t.Errorf("err %v, want nothing recorded\n%s", err, human)
	}
	if bareRefs(t, l.bare) != before {
		t.Error("the remote moved")
	}
}

// A run that owes a check it could not run keeps no record: wt sync steps
// cannot clear that.
func TestARunOwingAnUncheckedCommitKeepsNoPushRecord(t *testing.T) {
	t.Parallel()
	skipShort(t)
	l := newOwedLine(t, false, "each_commit:\n  - run: \"true\"\n    needs: [docker]\n")
	opts := synccmdtest.NoAgents()
	opts.Probes = synccmdtest.DockerDown().Probes()
	opts.AllowOwed = true
	_, human, err := synccmdtest.StackRun(t, l.ctx, gittest.FoldTmp, opts)
	if err == nil || !strings.Contains(err.Error(), "owed") {
		t.Fatalf("err %v, want the step owed\n%s", err, human)
	}
	if rec, ok, err := wtsync.ReadPushRecord(l.ctx.Repo.MainRoot, gittest.FoldTmp); err != nil || ok {
		t.Errorf("a record was kept: %+v %v\n%s", rec, err, human)
	}
}

// A resume that ends with a step owed keeps the record as a run does.
func TestResumeThatEndsOwingKeepsThePushRecord(t *testing.T) {
	t.Parallel()
	skipShort(t)
	p := newPushedLineWith(t, "conflicts: []\ndefer:\n  - run: \"false\"\n    each: layer\n")
	opts := synccmdtest.NoAgents()
	opts.Push = syncrun.PushNever
	if _, human, err := synccmdtest.StackRun(t, p.ctx, gittest.StackTmp, opts); err == nil || !strings.Contains(err.Error(), "needs you") {
		t.Fatalf("err %v, want a handover at the conflict\n%s", err, human)
	}
	tmp := p.s.Paths[gittest.StackTmp]
	testkit.WriteFile(t, tmp, "v.txt", "1.0.6\n")
	testkit.GitIn(t, tmp, "add", "v.txt")
	ropts := syncfix.ResumeOptions{VerbOptions: syncrun.VerbOptions{
		Agents: []agents.Agent{}, Now: func() time.Time { return time.Unix(5, 0) },
	}, StepOptions: syncrun.StepOptions{Probes: synccmdtest.DockerUp()}}
	ropts.Push = syncrun.PushNever
	var resumed bytes.Buffer
	if err := syncfix.SyncResume(p.ctx, gittest.StackTmp, ropts, &resumed); err == nil || !strings.Contains(err.Error(), "owed") {
		t.Fatalf("resume: err %v, want the step owed\n%s", err, resumed.String())
	}
	if _, ok, err := wtsync.ReadPushRecord(p.ctx.Repo.MainRoot, gittest.StackTmp); err != nil || !ok {
		t.Fatalf("no push record after the resume: %v\n%s", err, resumed.String())
	}
	if !strings.Contains(resumed.String(), "wt sync steps tmp/stack --stack") {
		t.Errorf("the resume does not name wt sync steps:\n%s", resumed.String())
	}
	if human, err := p.pushLater(t, false); err == nil || !strings.Contains(err.Error(), "still owed") {
		t.Errorf("push: err %v, want it blocked\n%s", err, human)
	}
}
