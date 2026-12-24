package syncfix

import (
	"bytes"
	"io"
	"slices"
	"strings"
	"testing"

	"github.com/anlindstrom/wt/internal/commands/kit"
	"github.com/anlindstrom/wt/internal/commands/provision/provisiontest"
	"github.com/anlindstrom/wt/internal/commands/synccmd"
	"github.com/anlindstrom/wt/internal/commands/synccmd/synccmdtest"
	"github.com/anlindstrom/wt/internal/commands/syncrun"
	"github.com/anlindstrom/wt/internal/commands/testkit"
	"github.com/anlindstrom/wt/internal/jsonout"
	"github.com/anlindstrom/wt/internal/wtsync"
)

func syncResumeJSON(t *testing.T, ctx *kit.Context, work string, opts ResumeOptions) (syncrun.RunResult, error) {
	t.Helper()
	var out, human bytes.Buffer
	opts.Journal = syncrun.NewSyncRunJournal(&out, "sync resume")
	err := SyncResume(ctx, work, opts, &human)
	return synccmdtest.DecodeSyncRun(t, out.Bytes()), err
}

func syncUndoJSON(t *testing.T, ctx *kit.Context, work string, opts UndoOptions) (syncrun.RunResult, error) {
	t.Helper()
	var out, human bytes.Buffer
	opts.Journal = syncrun.NewSyncRunJournal(&out, "sync undo")
	err := SyncUndo(ctx, work, opts, &human)
	return synccmdtest.DecodeSyncRun(t, out.Bytes()), err
}

// Resume finishes the handover: rebased, with the run's safety ref.
func TestSyncResumeJSONReportsTheFinishedRebase(t *testing.T) {
	t.Parallel()
	ctx, bump, _, st := synccmdtest.HandedOver(t)
	testkit.WriteFile(t, bump, "a.txt", "merged by hand\n")
	testkit.GitOut(t, bump, "add", "--", "a.txt")
	r, err := syncResumeJSON(t, ctx, "bump", noResumeAgents())
	if err != nil || r.Outcome != jsonout.OutcomeDone || r.Command != "sync resume" || len(r.Worktrees) != 1 {
		t.Fatalf("%v %+v", err, r)
	}
	p := r.Worktrees[0]
	if p.Result != syncrun.ResultRebased || p.Work != "bump" || p.SafetyRef == nil || *p.SafetyRef != st.Safety ||
		p.Before == nil || *p.Before != st.OldTip || p.After == nil || *p.After == st.OldTip ||
		!slices.Equal(p.UndoCommand, []string{"wt", "sync", "undo", "bump"}) {
		t.Errorf("participant %+v", p)
	}
}

func TestSyncResumeJSONReportsTheTipItLeftNotOneMovedWhileItAskedToPush(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration: real repositories with an origin to push to")
	}
	ctx, bump, _, _ := synccmdtest.HandedOver(t)
	testkit.PushOrigin(t, ctx)
	testkit.WriteFile(t, bump, "a.txt", "merged by hand\n")
	testkit.GitOut(t, bump, "add", "--", "a.txt")
	var left string
	opts := noResumeAgents()
	opts.ConfirmPush = func([]string) bool {
		left = testkit.GitOut(t, bump, "rev-parse", "HEAD")
		testkit.GitOut(t, bump, "commit", "-q", "--allow-empty", "-m", "made while the question waited")
		return false
	}
	r, err := syncResumeJSON(t, ctx, "bump", opts)
	if err != nil || left == "" {
		t.Fatalf("err %v, asked at %q", err, left)
	}
	if p := r.Worktrees[0]; p.After == nil || *p.After != left {
		t.Errorf("after is not %s, the tip the resume left: %+v", left, p)
	} else if p.PushCommand != nil || p.NoPushReason == nil || !strings.Contains(*p.NoPushReason, "it moved since the rebase") {
		t.Errorf("push %q, not for %v; want no command that sends what is there now, and why", p.PushCommand, p.NoPushReason)
	}
}

// A resume refused leaves the handover as it was, and says so.
func TestSyncResumeJSONReportsARefusal(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration: a sync run over real repositories and worktrees")
	}
	ctx, bump, gitDir, st := synccmdtest.HandedOver(t)
	r, err := syncResumeJSON(t, ctx, "bump", noResumeAgents())
	if err == nil || r.Outcome != jsonout.OutcomeRefused || len(r.Worktrees) != 1 ||
		r.Worktrees[0].Result != syncrun.ResultRefused || r.Worktrees[0].Reason == nil {
		t.Fatalf("%v %+v", err, r)
	}
	assertUntouched(t, bump, gitDir, st)

	r, err = syncResumeJSON(t, ctx, "other", noResumeAgents())
	if err == nil || r.Outcome != jsonout.OutcomeRefused || r.Error == nil || len(r.Worktrees) != 0 {
		t.Fatalf("nothing to resume: %v %+v", err, r)
	}
}

// Undo reports each branch it put back, and a second undo finds it there.
func TestSyncUndoJSONReportsWhatItPutBack(t *testing.T) {
	t.Parallel()
	ctx, bump := provisiontest.RunFixture(t, true)
	old := testkit.GitOut(t, bump, "rev-parse", "HEAD")
	var human bytes.Buffer
	if err := synccmd.SyncRebase(ctx, []string{"bump"}, synccmdtest.NoAgents(), &human); err != nil {
		t.Fatalf("%v\n%s", err, human.String())
	}
	rebased := testkit.GitOut(t, bump, "rev-parse", "HEAD")
	r, err := syncUndoJSON(t, ctx, "bump", noAgentsUndo())
	if err != nil || r.Outcome != jsonout.OutcomeDone || r.Command != "sync undo" || len(r.Worktrees) != 1 {
		t.Fatalf("%v %+v", err, r)
	}
	p := r.Worktrees[0]
	if p.Result != syncrun.ResultUndone || *p.Before != rebased || *p.After != old || p.SafetyRef == nil || p.UndoCommand != nil {
		t.Errorf("participant %+v", p)
	}

	r, err = syncUndoJSON(t, ctx, "bump", noAgentsUndo())
	if err != nil || r.Outcome != jsonout.OutcomeDone || len(r.Worktrees) != 1 || r.Worktrees[0].Result != syncrun.ResultSkipped {
		t.Fatalf("second undo: %v %+v", err, r)
	}
}

// A branch of the run that was deleted since does not stop undo: it stays gone,
// and the person is told what brings it back.
func TestSyncUndoTellsOfABranchOfTheRunThatIsGone(t *testing.T) {
	t.Parallel()
	ctx, bump := provisiontest.RunFixture(t, true)
	main, old := ctx.Repo.MainRoot, testkit.GitOut(t, bump, "rev-parse", "HEAD")
	if err := synccmd.SyncRebase(ctx, []string{"bump"}, synccmdtest.NoAgents(), io.Discard); err != nil {
		t.Fatal(err)
	}
	branch := testkit.GitOut(t, bump, "branch", "--show-current")
	run, ok, err := wtsync.LatestSafety(main, branch)
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	if _, err := wtsync.WriteSafety(main, "tmp/gone", old, run.Epoch); err != nil {
		t.Fatal(err)
	}
	bring := "git branch tmp/gone " + wtsync.SafetyRef("tmp/gone", run.Epoch)
	r, err := syncUndoJSON(t, ctx, "bump", noAgentsUndo())
	if err != nil || r.Outcome != jsonout.OutcomeDone || len(r.Worktrees) != 2 {
		t.Fatalf("%v %+v", err, r)
	}
	for _, p := range r.Worktrees {
		switch p.Branch {
		case branch:
			if p.Result != syncrun.ResultUndone || *p.After != old {
				t.Errorf("%+v, want it back at %s", p, old)
			}
		case "tmp/gone":
			if p.Result != syncrun.ResultSkipped || p.Before != nil || p.After != nil || !strings.Contains(testkit.Str(p.Reason), bring) {
				t.Errorf("%+v, want it skipped, with %q", p, bring)
			}
		}
	}
	var out bytes.Buffer
	if err := SyncUndo(ctx, "bump", noAgentsUndo(), &out); err != nil || !strings.Contains(out.String(), "tmp/gone  was deleted since the run and stays so; "+bring) {
		t.Errorf("%v\n%s", err, out.String())
	}
	if testkit.GitOut(t, main, "for-each-ref", "refs/heads/tmp/gone") != "" {
		t.Error("undo made the gone branch again")
	}
}

// A rebase the person finished by hand is where resume starts: before is the
// branch as resume found it, not the tip the run started from.
func TestSyncResumeJSONStartsFromTheBranchAsFound(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration: a sync run over real repositories and worktrees")
	}
	ctx, bump, _, st := synccmdtest.HandedOver(t)
	testkit.WriteFile(t, bump, "a.txt", "merged by hand\n")
	testkit.GitOut(t, bump, "add", "--", "a.txt")
	testkit.GitTry(t, bump, "-c", "core.editor=true", "rebase", "--continue")
	found := testkit.GitOut(t, ctx.Repo.MainRoot, "rev-parse", st.Branch)
	if found == st.OldTip {
		t.Fatal("the fixture did not finish the rebase")
	}
	r, _ := syncResumeJSON(t, ctx, "bump", noResumeAgents())
	if len(r.Worktrees) != 1 || r.Worktrees[0].Before == nil || *r.Worktrees[0].Before != found {
		t.Fatalf("%+v", r)
	}
}

// A question answered no: nothing resumed, and the object says why.
func TestSyncResumeJSONSaysWhenNobodyConfirmed(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration: a sync run over real repositories and worktrees")
	}
	ctx, bump, _, _ := synccmdtest.HandedOver(t)
	testkit.WriteFile(t, bump, "a.txt", "merged by hand\n")
	testkit.GitOut(t, bump, "add", "--", "a.txt")
	opts := noResumeAgents()
	opts.Agents = testkit.IdleIn(t, bump, "parked")
	opts.Confirm = func([]string) bool { return false }
	r, _ := syncResumeJSON(t, ctx, "bump", opts)
	if r.Outcome != jsonout.OutcomeRefused || r.Error == nil {
		t.Fatalf("%+v", r)
	}
}

// A forced undo keeps what it discarded as a run of its own: undo takes that
// back too, and the object says how.
func TestSyncUndoJSONForcedNamesTheWayBackToWhatItKept(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration: a sync run over real repositories and worktrees")
	}
	ctx, bump, _, _ := synccmdtest.HandedOver(t)
	testkit.WriteFile(t, bump, "a.txt", "merged by hand\n")
	testkit.GitOut(t, bump, "add", "--", "a.txt")
	testkit.GitOut(t, bump, "commit", "-q", "-m", "resolved by hand")
	forced := noAgentsUndo()
	forced.Force = true
	r, err := syncUndoJSON(t, ctx, "bump", forced)
	if err != nil || len(r.Worktrees) != 1 {
		t.Fatalf("%v %+v", err, r)
	}
	if p := r.Worktrees[0]; p.Result != syncrun.ResultUndone || !slices.Equal(p.UndoCommand, []string{"wt", "sync", "undo", "bump"}) || p.Reason == nil {
		t.Errorf("participant %+v", p)
	}
}
