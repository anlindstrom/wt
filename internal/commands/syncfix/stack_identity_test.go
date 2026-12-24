package syncfix

import (
	"bytes"
	"strings"
	"testing"

	"github.com/anlindstrom/wt/internal/agents"
	"github.com/anlindstrom/wt/internal/commands/synccmd/synccmdtest"
	"github.com/anlindstrom/wt/internal/commands/syncrun"
	"github.com/anlindstrom/wt/internal/commands/testkit"
	"github.com/anlindstrom/wt/internal/gittest"
	"github.com/anlindstrom/wt/internal/wtsync"
)

// A commit amended at a check stop is one a plain undo would discard, so the
// refusal of a resume without the record names the forced one, which keeps it.
func TestResumeWithoutTheRecordKeepsAnAmendedCheckStop(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration: a stack over real repositories and worktrees")
	}
	ctx, s, epoch := amendedCheckStop(t)
	if err := wtsync.ForgetStack(ctx.Repo.MainRoot, epoch); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	err := SyncResume(ctx, gittest.StackTmp, noResumeAgents(), &out)
	if err == nil || !strings.HasSuffix(err.Error(), "wt sync undo --force "+gittest.StackTmp) {
		t.Fatalf("err %v, want the forced undo named\n%s", err, out.String())
	}
	opts := noAgentsUndo()
	opts.Force = true
	if err := SyncUndo(ctx, gittest.StackTmp, opts, &out); err != nil {
		t.Fatalf("undo: %v\n%s", err, out.String())
	}
	if got := testkit.GitOut(t, ctx.Repo.MainRoot, "rev-parse", gittest.StackTmp); got != s.Tips[gittest.StackTmp] {
		t.Errorf("the line is at %s after the undo", got)
	}
}

// A resume that only settles the layers checks the record too.
func TestSettlingResumeWithoutTheRecordRefuses(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration: a stack over real repositories and worktrees")
	}
	c := newEditCaseWith(t, false, "")
	if _, human, err := c.run(t, git7(c.s.A)); err == nil {
		t.Fatalf("want the edit stop\n%s", human)
	}
	c.amendA(t, nil)
	if _, human, err := c.resume(t); err == nil {
		t.Fatalf("want B's conflict\n%s", human)
	}
	testkit.WriteFile(t, c.tmp, "lib.txt", "value = 2\nname = new\n")
	testkit.GitIn(t, c.tmp, "add", "lib.txt")
	cut := noResumeAgents()
	cut.Relist = func() ([]agents.Agent, error) {
		if c.state(t).Settle != nil {
			panic("cut short")
		}
		return []agents.Agent{}, nil
	}
	func() {
		defer func() {
			if recover() == nil {
				t.Fatal("the resume was not cut short")
			}
		}()
		var out bytes.Buffer
		_ = SyncResume(c.ctx, gittest.EditTmp, cut, &out)
	}()
	opts := noResumeAgents()
	opts.Hooks.BeforeLock = func() {
		if err := wtsync.ForgetStack(c.main, c.state(t).Epoch); err != nil {
			t.Fatal(err)
		}
	}
	var out bytes.Buffer
	err := SyncResume(c.ctx, gittest.EditTmp, opts, &out)
	if err == nil || !strings.Contains(err.Error(), "the stack's record is gone") || !strings.Contains(err.Error(), "wt sync undo") {
		t.Fatalf("err %v, want the refusal\n%s", err, out.String())
	}
	c.state(t)
}

// A handover from before it said it is a stack run's still does by its edit.
func TestResumeOfAnOlderEditHandoverNeedsTheRecord(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration: a stack over real repositories and worktrees")
	}
	c := newEditCaseWith(t, false, "")
	if _, human, err := c.run(t, git7(c.s.A)); err == nil {
		t.Fatalf("want the edit stop\n%s", human)
	}
	st := c.state(t)
	testkit.OlderRecord(t, wtsync.StatePath(c.gitDir), "stack")
	if err := wtsync.ForgetStack(c.main, st.Epoch); err != nil {
		t.Fatal(err)
	}
	c.amendA(t, nil)
	_, human, err := c.resume(t)
	if err == nil || !strings.Contains(err.Error(), "the stack's record is gone") {
		t.Fatalf("err %v, want the refusal\n%s", err, human)
	}
}

// A layer the run already moved, with tracked changes since, is one undo will
// not take: the refusal says so and names no command.
func TestResumeWithoutTheRecordChecksTheMovedLayersToo(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration: a stack over real repositories and worktrees")
	}
	ctx, s, epoch := amendedCheckStop(t)
	ropts := noResumeAgents()
	ropts.Push = syncrun.PushNever
	putBack := synccmdtest.KeepHandover(t, s.Paths[gittest.StackTmp], &ropts.Hooks.AfterKeepStop)
	var first bytes.Buffer
	if err := SyncResume(ctx, gittest.StackTmp, ropts, &first); err == nil {
		t.Fatalf("the finish with held layers reported success\n%s", first.String())
	}
	putBack()
	if testkit.GitOut(t, ctx.Repo.MainRoot, "rev-parse", "s1") == s.Tips["s1"] {
		t.Fatalf("s1 did not move\n%s", first.String())
	}
	testkit.WriteFile(t, s.Paths["s1"], "a1.txt", "work in progress\n")
	if err := wtsync.ForgetStack(ctx.Repo.MainRoot, epoch); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	err := SyncResume(ctx, gittest.StackTmp, ropts, &out)
	if err == nil || !strings.Contains(err.Error(), "wt sync undo will not take it either: s1 has tracked changes") {
		t.Fatalf("err %v\n%s", err, out.String())
	}
}
