package synccmd_test

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/anlindstrom/wt/internal/commands/synccmd"
	"github.com/anlindstrom/wt/internal/commands/synccmd/synccmdtest"
	"github.com/anlindstrom/wt/internal/commands/syncfix"
	"github.com/anlindstrom/wt/internal/commands/syncrun"
	"github.com/anlindstrom/wt/internal/commands/testkit"
	"github.com/anlindstrom/wt/internal/gittest"
	"github.com/anlindstrom/wt/internal/wtsync"
)

// Where a commit called mine lands in a run with the steps regen and after.
var mineLands = []struct {
	name string
	// during is what regen's script does, or at the write mine follows.
	during string
	at     stopAt
	// tip is the commit wt left the branch at, and owed the steps not done.
	tip, owed string
}{
	{name: "before the first step", at: stopAt{wtsync.WroteResult, 1}, owed: "regen after"},
	{name: "while a step runs", during: "git commit -q --allow-empty -m mine", owed: "regen after"},
	{name: "between two steps", at: stopAt{wtsync.WroteDone, 1}, tip: "chore: regen", owed: "after"},
	{name: "after the last step", at: stopAt{wtsync.WroteDone, 2}, tip: "chore: regen"},
}

// makesMine is a Wrote hook that commits mine in the worktree wt at the nth write of
// a stage, as a person would beside the run.
func (s stopAt) makesMine(t *testing.T, wt string) func(string) {
	left := s.n
	return func(stage string) {
		if stage != s.stage {
			return
		}
		if left--; left == 0 {
			testkit.GitIn(t, wt, "commit", "-q", "--allow-empty", "-m", "mine")
		}
	}
}

// owedAre is the steps of o by name.
func owedAre(o *wtsync.Owed, regen string) string {
	var names []string
	for _, s := range owedSteps(o) {
		if s == regen {
			names = append(names, "regen")
		} else {
			names = append(names, "after")
		}
	}
	return strings.Join(names, " ")
}

func owedSteps(o *wtsync.Owed) []string {
	if o == nil {
		return nil
	}
	var steps []string
	for _, s := range o.Steps {
		steps = append(steps, s.Step)
	}
	return steps
}

// A commit made while a run is at its steps stays on the branch: wt does not take it
// for its own, runs no step over it, pushes nothing, and a plain undo refuses.
func TestACommitMadeDuringTheStepsIsNeitherPushedNorUndone(t *testing.T) {
	t.Parallel()
	skipShort(t)
	for _, c := range mineLands {
		t.Run(strings.ReplaceAll(c.name, " ", "_"), func(t *testing.T) {
			t.Parallel()
			s := newStepsRepo(t)
			bare := testkit.PushOrigin(t, s.ctx)
			before := bareRefs(t, bare)
			opts := synccmdtest.NoAgents()
			opts.Now, opts.Push = func() time.Time { return time.Unix(0, 400) }, syncrun.PushAlways
			if c.during != "" {
				gittest.WriteFile(t, s.during, c.during)
			} else {
				opts.Hooks.Wrote = c.at.makesMine(t, s.bump)
			}
			var human bytes.Buffer
			err := synccmd.SyncRebase(s.ctx, []string{"bump"}, opts, &human)
			if err == nil || !strings.Contains(err.Error(), "bump (moved)") || !strings.Contains(human.String(), "a commit that is not wt's: ") {
				t.Errorf("%v, want mine named\n%s", err, human.String())
			}
			if got := bareRefs(t, bare); got != before {
				t.Errorf("origin is\n%s\nwas\n%s", got, before)
			}
			if got := testkit.GitOut(t, s.bump, "log", "-1", "--format=%s"); got != "mine" {
				t.Errorf("the branch ends with %q", got)
			}
			want := c.tip
			if want == "" {
				want = "bump"
			}
			tip, ok, err := wtsync.ResultTip(s.main, bumpBranch, 400)
			if err != nil || !ok || testkit.GitOut(t, s.main, "log", "-1", "--format=%s", tip) != want {
				t.Errorf("the run's result is %s, %v %v; want the commit %q", tip, ok, err, want)
			}
			if got := owedAre(s.owed(t), s.regen); got != c.owed {
				t.Errorf("owed %q, want %q", got, c.owed)
			}
			testkit.GitIn(t, s.bump, "reset", "-q", "--hard")
			mine := s.tip(t)
			if human, err := s.undo(t, false); err == nil || !strings.Contains(err.Error(), "--force") || s.tip(t) != mine {
				t.Errorf("a plain undo: %v, want it refused\n%s", err, human)
			}
			if human, err := s.undo(t, true); err != nil || s.tip(t) != s.found {
				t.Errorf("undo --force: %v, want bump back\n%s", err, human)
			}
		})
	}
}

// The same of a stack, in a run and in the resume that finishes its rebase: the
// layers, all below that commit, are settled, and no branch is pushed.
func TestACommitMadeDuringTheStepsOfAStackIsNeitherPushedNorUndone(t *testing.T) {
	t.Parallel()
	skipShort(t)
	for _, c := range mineLands {
		for _, resumed := range []bool{false, true} {
			name := strings.ReplaceAll(c.name, " ", "_")
			if resumed {
				name += "_of_a_resume"
			}
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				l := newSettleLine(t, true)
				if resumed {
					l.stopAtCheck(t, false)
				}
				if c.during != "" {
					gittest.WriteFile(t, l.during, c.during)
				}
				remote := bareRefs(t, l.bare)
				var human string
				var err error
				if resumed {
					opts := resumeNow(420)
					opts.Push = syncrun.PushAlways
					if c.during == "" {
						opts.Hooks.Wrote = c.at.makesMine(t, l.wt)
					}
					human, err = l.resumeWith(opts)
				} else {
					opts := l.options(400)
					opts.Push = syncrun.PushAlways
					if c.during == "" {
						opts.Hooks.Wrote = c.at.makesMine(t, l.wt)
					}
					_, human, err = synccmdtest.StackRun(t, l.ctx, settledTop, opts)
				}
				if err == nil || !strings.Contains(err.Error(), settledTop+" (moved)") || !strings.Contains(human, "a commit that is not wt's: ") {
					t.Errorf("%v, want mine named\n%s", err, human)
				}
				if got := bareRefs(t, l.bare); got != remote {
					t.Errorf("origin is\n%s\nwas\n%s\n%s", got, remote, human)
				}
				l.noRun(t, 400)
				testkit.GitIn(t, l.wt, "reset", "-q", "--hard")
				if left := testkit.GitOut(t, l.wt, "log", "-2", "--format=%s"); left != "mine\nfeat: c" && left != "mine\n"+c.tip {
					t.Errorf("the line ends with %q", left)
				}
				for branch, want := range map[string]string{"low1": "feat: a", "low2": "feat: b\nfeat: a"} {
					if got := testkit.GitOut(t, l.ctx.Repo.MainRoot, "log", "--format=%s", "origin/main.."+branch); got != want {
						t.Errorf("%s holds %q, want %q\n%s", branch, got, want, human)
					}
				}
				at := l.refs(t)
				if human, err := l.tryUndo(t, 450); err == nil || !strings.Contains(err.Error(), "--force") || l.refs(t) != at {
					t.Errorf("a plain undo: %v, want it refused\n%s", err, human)
				}
				opts := syncfix.UndoOptions{Force: true, VerbOptions: synccmdtest.NoAgents().VerbOptions}
				opts.Now = func() time.Time { return time.Unix(0, 460) }
				var undone bytes.Buffer
				if err := syncfix.SyncUndo(l.ctx, settledTop, opts, &undone); err != nil || l.refs(t) != l.before {
					t.Errorf("undo --force: %v, at\n%s\nwant\n%s\n%s", err, l.refs(t), l.before, undone.String())
				}
			})
		}
	}
}

// A commit made once the steps are done, before the push, is in no push either.
func TestACommitMadeBeforeThePushOfAStackIsNotPushed(t *testing.T) {
	t.Parallel()
	skipShort(t)
	l := newSettleLine(t, true)
	remote := bareRefs(t, l.bare)
	opts := l.options(400)
	opts.Push, opts.Hooks.Wrote = syncrun.PushAlways, stopAt{syncrun.StackKept, 1}.makesMine(t, l.wt)
	if _, human, err := synccmdtest.StackRun(t, l.ctx, settledTop, opts); err == nil || bareRefs(t, l.bare) != remote || !strings.Contains(human, "moved since the run left it") {
		t.Errorf("%v, want nothing pushed\n%s", err, human)
	}
}

// The journal says where wt left the branch, and gives no command that would push
// what is there now.
func TestTheReportOfABranchThatMovedDuringTheStepsHasNoPush(t *testing.T) {
	t.Parallel()
	skipShort(t)
	s := newStepsRepo(t)
	testkit.PushOrigin(t, s.ctx)
	opts := synccmdtest.NoAgents()
	opts.Now, opts.Push = func() time.Time { return time.Unix(0, 400) }, syncrun.PushNever
	opts.Hooks.Wrote = stopAt{wtsync.WroteDone, 2}.makesMine(t, s.bump)
	var js, human bytes.Buffer
	opts.Journal = syncrun.NewSyncRunJournal(&js, "sync rebase")
	err := synccmd.SyncRebase(s.ctx, []string{"bump"}, opts, &human)
	if err == nil || strings.Contains(human.String(), "push: ") {
		t.Errorf("%v, want no push command\n%s", err, human.String())
	}
	p := synccmdtest.Participant(t, synccmdtest.DecodeSyncRun(t, js.Bytes()), bumpBranch)
	if p.Result != syncrun.ResultRebasedStepFailed || p.After == nil || *p.After != testkit.GitOut(t, s.bump, "rev-parse", "HEAD~1") {
		t.Errorf("%s at %v, want the step's commit", p.Result, p.After)
	}
	if p.PushCommand != nil || p.NoPushReason != nil || !strings.Contains(strings.Join(p.FailedSteps, "\n"), " mine") {
		t.Errorf("push %q, not for %v, failed %q; want mine named and no command", p.PushCommand, p.NoPushReason, p.FailedSteps)
	}
}

// A commit made once a branch's own steps are done, while the run is at its question,
// is offered no push either: the command would send it.
func TestABranchThatMovedAfterItsStepsIsOfferedNoPush(t *testing.T) {
	t.Parallel()
	skipShort(t)
	for name, yes := range map[string]bool{"declined": false, "accepted": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newStepsRepo(t)
			bare := testkit.PushOrigin(t, s.ctx)
			before := bareRefs(t, bare)
			opts := synccmdtest.NoAgents()
			opts.ConfirmPush = func([]string) bool {
				testkit.GitIn(t, s.bump, "commit", "-q", "--allow-empty", "-m", "mine")
				return yes
			}
			var js, human bytes.Buffer
			opts.Journal = syncrun.NewSyncRunJournal(&js, "sync rebase")
			err := synccmd.SyncRebase(s.ctx, []string{"bump"}, opts, &human)
			if (err != nil) != yes || strings.Contains(human.String(), "push: ") || !strings.Contains(human.String(), "not pushed: it moved since the rebase") {
				t.Errorf("%v, want the move said and no push command\n%s", err, human.String())
			}
			p := synccmdtest.Participant(t, synccmdtest.DecodeSyncRun(t, js.Bytes()), bumpBranch)
			if p.PushCommand != nil || p.Pushed || p.NoPushReason == nil || !strings.Contains(*p.NoPushReason, "it moved since the rebase") {
				t.Errorf("push %q, pushed %v, not for %v; want no command, and why", p.PushCommand, p.Pushed, p.NoPushReason)
			}
			if got := bareRefs(t, bare); got != before {
				t.Errorf("origin is\n%s\nwas\n%s", got, before)
			}
		})
	}
}

// A worktree that is on another branch after a step is found again by its name only
// once it is back, and then what the line says to run works.
func TestAWorktreeOnAnotherBranchAfterAStepIsToGoBackFirst(t *testing.T) {
	t.Parallel()
	skipShort(t)
	s := newStepsRepo(t)
	gittest.WriteFile(t, s.during, "git checkout -q -b elsewhere")
	opts := synccmdtest.NoAgents()
	opts.Now = func() time.Time { return time.Unix(0, 400) }
	var human bytes.Buffer
	err := synccmd.SyncRebase(s.ctx, []string{"bump"}, opts, &human)
	if err == nil || !strings.Contains(human.String(), "is no longer on "+bumpBranch+"; "+bumpBranch+" is not pushed; check it out there again with nothing uncommitted, and ") || strings.Contains(human.String(), "--force") {
		t.Errorf("%v, want the way back said\n%s", err, human.String())
	}
	testkit.GitIn(t, s.bump, "reset", "-q", "--hard")
	testkit.GitIn(t, s.bump, "checkout", "-q", bumpBranch)
	if human, err := s.undo(t, false); err != nil || s.tip(t) != s.found {
		t.Errorf("a plain undo then: %v\n%s", err, human)
	}
}
