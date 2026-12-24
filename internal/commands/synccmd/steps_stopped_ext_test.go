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

	"github.com/anlindstrom/wt/internal/commands/kit"
	"github.com/anlindstrom/wt/internal/commands/provision/provisiontest"
	"github.com/anlindstrom/wt/internal/commands/synccmd"
	"github.com/anlindstrom/wt/internal/commands/synccmd/synccmdtest"
	"github.com/anlindstrom/wt/internal/commands/syncfix"
	"github.com/anlindstrom/wt/internal/commands/syncrun"
	"github.com/anlindstrom/wt/internal/commands/testkit"
	"github.com/anlindstrom/wt/internal/gittest"
	"github.com/anlindstrom/wt/internal/repo"
	"github.com/anlindstrom/wt/internal/wtsync"
)

const bumpBranch = "feat_wt/bump"

// stepsRepo is RunFixture with two deferred steps: regen, which commits its
// output, and after, which only notes that it ran and fails while block exists.
type stepsRepo struct {
	ctx          *kit.Context
	main, bump   string
	block, ran   string
	regen, after string
	found        string
	// during is a script regen runs before it writes its output, when it is there.
	during string
}

func newStepsRepo(t *testing.T) *stepsRepo {
	t.Helper()
	dir := t.TempDir()
	s := &stepsRepo{block: filepath.Join(dir, "block"), ran: filepath.Join(dir, "ran"), during: filepath.Join(dir, "during")}
	s.ctx, s.bump = provisiontest.RunFixture(t, false)
	s.main = s.ctx.Repo.MainRoot
	s.regen = "echo regen >> " + s.ran + "; test ! -e " + s.during + " || . " + s.during + "; cp v.txt gen.txt"
	s.after = "echo after >> " + s.ran + "; test ! -e " + s.block
	yaml, err := os.ReadFile(filepath.Join(s.main, ".wt-sync.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	testkit.WriteFile(t, s.main, ".wt-sync.yaml", string(yaml)+
		"defer:\n  - run: \""+s.regen+"\"\n    paths: [v.txt]\n    commit: \"chore: regen\"\n  - run: \""+s.after+"\"\n    paths: [v.txt]\n")
	testkit.GitIn(t, s.main, "commit", "-q", "-am", "declare two steps")
	testkit.GitIn(t, s.main, "fetch", "-q", "origin")
	s.found = s.tip(t)
	return s
}

func (s *stepsRepo) tip(t *testing.T) string {
	t.Helper()
	return testkit.GitOut(t, s.main, "rev-parse", "refs/heads/"+bumpBranch)
}

// moveTrunk gives a later run something to rebase onto.
func (s *stepsRepo) moveTrunk(t *testing.T) {
	t.Helper()
	testkit.WriteFile(t, s.main, "v.txt", "1.0.9\n")
	testkit.GitIn(t, s.main, "commit", "-q", "-am", "trunk moves again")
	testkit.GitIn(t, s.main, "fetch", "-q", "origin")
}

// stopAt is a Wrote hook that stops the run at the nth call for stage, as a
// kill there would: nothing after it runs but what a panic unwinds, the lock's
// release.
type stopAt struct {
	stage string
	n     int
}

type stopped struct{ stopAt }

func (s stopAt) hook() func(string) {
	left := s.n
	return func(stage string) {
		if stage != s.stage {
			return
		}
		if left--; left == 0 {
			panic(stopped{s})
		}
	}
}

func (s stopAt) String() string { return s.stage + strings.Repeat("+", s.n-1) }

// run is wt sync rebase, or wt sync steps, of bump, at epoch. at stops it, nil
// for a run to the end.
func (s *stepsRepo) run(t *testing.T, epoch int64, at *stopAt, steps *synccmd.StepsOptions) (human string, err error) {
	t.Helper()
	opts := synccmdtest.NoAgents()
	opts.Now = func() time.Time { return time.Unix(0, epoch) }
	opts.Push = syncrun.PushNever
	opts.Steps = steps
	var out bytes.Buffer
	if at != nil {
		opts.Hooks.Wrote = at.hook()
		defer func() {
			if _, ok := recover().(stopped); !ok {
				t.Fatalf("the run was not stopped at %s: %v\n%s", at, err, out.String())
			}
			human = out.String()
		}()
	}
	err = synccmd.SyncRebase(s.ctx, []string{"bump"}, opts, &out)
	return out.String(), err
}

func (s *stepsRepo) undo(t *testing.T, force bool) (string, error) {
	t.Helper()
	opts := syncfix.UndoOptions{Force: force, VerbOptions: synccmdtest.NoAgents().VerbOptions}
	// After the first run, at 400, and before what a test runs next.
	opts.Now = func() time.Time { return time.Unix(0, 450) }
	var out bytes.Buffer
	err := syncfix.SyncUndo(s.ctx, "bump", opts, &out)
	return out.String(), err
}

// look is what wt sync prints.
func (s *stepsRepo) look() string {
	var out bytes.Buffer
	err := synccmd.Sync(s.ctx, synccmd.SyncOptions{NoFetch: true}, &out)
	return out.String() + errText(err)
}

// ranSteps is the steps that ran since the last call, in order.
func (s *stepsRepo) ranSteps(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile(s.ran)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	_ = os.Remove(s.ran)
	return strings.Join(strings.Fields(string(b)), " ")
}

func (s *stepsRepo) doctor(t *testing.T) string {
	t.Helper()
	var out bytes.Buffer
	if err := synccmd.SyncDoctor(s.ctx, synccmd.DoctorOptions{}, &out); err != nil {
		t.Fatal(err)
	}
	return out.String()
}

func (s *stepsRepo) owed(t *testing.T) *wtsync.Owed {
	t.Helper()
	o, err := wtsync.ReadOwed(s.main, bumpBranch)
	if err != nil {
		t.Fatal(err)
	}
	return o
}

// finished fails unless bump and the records are as a run nobody stopped leaves
// them: both commits on trunk, the output committed once, nothing owed.
func (s *stepsRepo) finished(t *testing.T, human string) {
	t.Helper()
	if got := testkit.GitOut(t, s.bump, "log", "--format=%s", "origin/main..HEAD"); got != "chore: regen\nbump" {
		t.Errorf("bump holds %q\n%s", got, human)
	}
	if gen := testkit.GitOut(t, s.bump, "show", "HEAD:gen.txt"); gen != testkit.GitOut(t, s.bump, "show", "HEAD:v.txt") {
		t.Errorf("gen.txt is %q\n%s", gen, human)
	}
	if dirty := testkit.GitOut(t, s.bump, "status", "--porcelain"); dirty != "" {
		t.Errorf("the worktree has changes: %s", dirty)
	}
	if o := s.owed(t); o != nil {
		t.Errorf("still owed: %+v\n%s", o, human)
	}
}

// The stops of a run of bump, in order, and what is left to run after each.
var stops = []struct {
	at   stopAt
	left string
}{
	{stopAt{wtsync.WroteOwed, 1}, "regen after"},
	{stopAt{wtsync.WroteResult, 1}, "regen after"},
	{stopAt{wtsync.WroteCommit, 1}, "after"},
	{stopAt{wtsync.WroteMoved, 1}, "after"},
	{stopAt{wtsync.WroteDone, 1}, "after"},
	{stopAt{wtsync.WroteDone, 2}, ""},
}

// Whichever write a run is stopped after, wt sync steps ends it as if it had not
// been, running no step again whose output is committed.
func TestStepsFinishARunStoppedAfterAnyWrite(t *testing.T) {
	t.Parallel()
	skipShort(t)
	for _, c := range stops {
		t.Run(c.at.String(), func(t *testing.T) {
			t.Parallel()
			s := newStepsRepo(t)
			_, _ = s.run(t, 400, &c.at, nil)
			s.ranSteps(t)
			human, err := s.run(t, 500, nil, &synccmd.StepsOptions{})
			if c.left == "" {
				if err == nil || !strings.Contains(err.Error(), "nothing is owed") {
					t.Errorf("err %v, want nothing owed\n%s", err, human)
				}
			} else if err != nil {
				t.Fatalf("steps: %v\n%s", err, human)
			}
			if ran := s.ranSteps(t); ran != c.left {
				t.Errorf("steps ran %q, want %q\n%s", ran, c.left, human)
			}
			s.finished(t, human)
		})
	}
}

// Whichever write a run is stopped after, a plain undo knows the tip for the
// run's own, puts the branch back and leaves nothing owed.
func TestUndoTakesBackARunStoppedAfterAnyWrite(t *testing.T) {
	t.Parallel()
	skipShort(t)
	for _, c := range stops {
		t.Run(c.at.String(), func(t *testing.T) {
			t.Parallel()
			s := newStepsRepo(t)
			_, _ = s.run(t, 400, &c.at, nil)
			if human, err := s.undo(t, false); err != nil {
				t.Fatalf("undo: %v\n%s", err, human)
			}
			if got := s.tip(t); got != s.found {
				t.Errorf("bump is at %s, want %s", got, s.found)
			}
			if o := s.owed(t); o != nil {
				t.Errorf("still owed: %+v", o)
			}
		})
	}
}

// A run stopped before its first write: nothing says which steps were due, so wt
// sync steps and doctor say so and name --all, and a plain undo names --force.
func TestARunStoppedBeforeItWroteAnythingIsNamedAsCutShort(t *testing.T) {
	t.Parallel()
	skipShort(t)
	at := stopAt{wtsync.WroteNothing, 1}
	s := newStepsRepo(t)
	_, _ = s.run(t, 400, &at, nil)
	stoppedAt := s.tip(t)
	human, err := s.run(t, 500, nil, &synccmd.StepsOptions{})
	if err == nil || !strings.Contains(err.Error(), "stopped after its rebase") || !strings.Contains(err.Error(), "wt sync steps bump --all") {
		t.Errorf("steps: err %v, want the stopped run and --all named\n%s", err, human)
	}
	if out := s.doctor(t); !strings.Contains(out, "stopped after its rebase") || !strings.Contains(out, "--all") {
		t.Errorf("doctor does not name the stopped run:\n%s", out)
	}
	if human, err := s.undo(t, false); err == nil || !strings.Contains(err.Error(), "--force") || s.tip(t) != stoppedAt {
		t.Errorf("a plain undo: err %v, want it refused and --force named\n%s", err, human)
	}
	if human, err = s.run(t, 600, nil, &synccmd.StepsOptions{All: true}); err != nil {
		t.Fatalf("steps --all: %v\n%s", err, human)
	}
	s.finished(t, human)

	forced := newStepsRepo(t)
	_, _ = forced.run(t, 400, &at, nil)
	if human, err := forced.undo(t, true); err != nil || forced.tip(t) != forced.found {
		t.Errorf("undo --force: %v, at %s, want %s\n%s", err, forced.tip(t), forced.found, human)
	}
}

// A run stopped between writing down a step's commit and making it leaves
// changes that may be anybody's: steps and undo keep every one, name the step,
// and what they advise works.
func TestARunStoppedBeforeItsCommitKeepsTheOutput(t *testing.T) {
	t.Parallel()
	skipShort(t)
	at := stopAt{wtsync.WroteCommitting, 1}
	s := newStepsRepo(t)
	_, _ = s.run(t, 400, &at, nil)
	output := func() string {
		return testkit.GitOut(t, s.bump, "status", "--porcelain") + "\n" + testkit.GitOut(t, s.bump, "diff", "HEAD")
	}
	tip, left := s.tip(t), output()
	if !strings.Contains(left, "+++ ") {
		t.Fatalf("the output is gone: %q", left)
	}
	stepsOut, stepsErr := s.run(t, 500, nil, &synccmd.StepsOptions{})
	undoOut, undoErr := s.undo(t, false)
	for verb, said := range map[string]string{"steps": stepsOut + errText(stepsErr), "undo": undoOut + errText(undoErr)} {
		if !strings.Contains(said, s.regen) || !strings.Contains(said, "wt sync steps bump") && !strings.Contains(said, "wt sync steps "+bumpBranch) {
			t.Errorf("%s does not name the step and the way on:\n%s", verb, said)
		}
	}
	if stepsErr == nil || undoErr == nil || s.tip(t) != tip || output() != left {
		t.Fatalf("steps %v, undo %v; want both refused and the output as it was", stepsErr, undoErr)
	}
	testkit.GitIn(t, s.bump, "reset", "-q", "--hard")
	human, err := s.run(t, 600, nil, &synccmd.StepsOptions{})
	if err != nil {
		t.Fatalf("steps once the output is discarded: %v\n%s", err, human)
	}
	s.finished(t, human)
}

func errText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// A commit a hook changed is not the one the run wrote down: undo does not take
// it for wt's, and says so.
func TestUndoRefusesACommitAHookChangedOnceTheRunWasStopped(t *testing.T) {
	t.Parallel()
	skipShort(t)
	s := newStepsRepo(t)
	gittest.WriteExecutable(t, filepath.Join(s.main, ".git", "hooks", "commit-msg"), "#!/bin/sh\necho 'Change-Id: 1' >> \"$1\"\n")
	at := stopAt{wtsync.WroteCommit, 1}
	_, _ = s.run(t, 400, &at, nil)
	tip := s.tip(t)
	human, err := s.undo(t, false)
	if err == nil || !strings.Contains(err.Error(), "a hook changed it") || !strings.Contains(err.Error(), s.regen) || s.tip(t) != tip {
		t.Errorf("err %v, want the hook's commit refused\n%s", err, human)
	}
}

// Undo of a wt sync steps run stopped after any write takes back that run alone:
// the branch is where the owing run left it, whose steps are owed as before.
func TestUndoOfAStoppedStepsRunTakesBackThatRunAlone(t *testing.T) {
	t.Parallel()
	skipShort(t)
	for _, at := range []*stopAt{{wtsync.WroteBefore, 1}, {wtsync.WroteOwed, 1}, {wtsync.WroteResult, 1}, {wtsync.WroteCommit, 1},
		{wtsync.WroteMoved, 1}, {wtsync.WroteMarked, 1}, {wtsync.WroteDone, 1}, {wtsync.WroteDone, 2}, nil} {
		name := "at the end"
		if at != nil {
			name = at.String()
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newStepsRepo(t)
			// The owing run stops at once, so that both steps are owed.
			_, _ = s.run(t, 400, &stopAt{wtsync.WroteResult, 1}, nil)
			left := s.tip(t)
			if human, err := s.run(t, 500, at, &synccmd.StepsOptions{}); err != nil {
				t.Fatalf("steps: %v\n%s", err, human)
			}
			if human, err := s.undo(t, false); err != nil || s.tip(t) != left {
				t.Fatalf("undo: %v, bump at %s, want %s\n%s", err, s.tip(t), left, human)
			}
			o := s.owed(t)
			if o == nil || o.Epoch != 400 || len(o.Steps) != 2 {
				t.Fatalf("owed %+v, want both steps under the owing run", o)
			}
			s.ranSteps(t)
			human, err := s.run(t, 600, nil, &synccmd.StepsOptions{})
			if err != nil {
				t.Fatalf("steps after the undo: %v\n%s", err, human)
			}
			if ran := s.ranSteps(t); ran != "regen after" {
				t.Errorf("steps ran %q", ran)
			}
			s.finished(t, human)
		})
	}
}

// Undo of a forced undo brings back what the branch owed with the tip it had.
func TestUndoOfAForcedUndoBringsBackWhatWasOwed(t *testing.T) {
	t.Parallel()
	skipShort(t)
	s := newStepsRepo(t)
	_, _ = s.run(t, 400, &stopAt{wtsync.WroteResult, 1}, nil)
	testkit.GitIn(t, s.bump, "commit", "-q", "--allow-empty", "-m", "mine")
	left, owed := s.tip(t), s.owed(t)
	if human, err := s.undo(t, true); err != nil || s.tip(t) != s.found || s.owed(t) != nil {
		t.Fatalf("undo --force: %v, bump at %s, owed %+v\n%s", err, s.tip(t), s.owed(t), human)
	}
	if human, err := s.undo(t, false); err != nil || s.tip(t) != left {
		t.Fatalf("undo of it: %v, bump at %s, want %s\n%s", err, s.tip(t), left, human)
	}
	if got := s.owed(t); !reflect.DeepEqual(got, owed) || len(got.Steps) != 2 {
		t.Errorf("owed %+v, want %+v", got, owed)
	}
}

// A run over a branch an earlier run left owing is a run of its own: undo of it
// has the branch owe the earlier run's steps again.
func TestUndoOfARunBringsBackWhatTheEarlierOneLeftOwed(t *testing.T) {
	t.Parallel()
	skipShort(t)
	s := newStepsRepo(t)
	_, _ = s.run(t, 400, &stopAt{wtsync.WroteResult, 1}, nil)
	left := s.tip(t)
	s.moveTrunk(t)
	if human, err := s.run(t, 500, nil, nil); err != nil || s.owed(t) != nil {
		t.Fatalf("the second run: %v, owed %+v\n%s", err, s.owed(t), human)
	}
	if human, err := s.undo(t, false); err != nil || s.tip(t) != left {
		t.Fatalf("undo: %v, bump at %s, want %s\n%s", err, s.tip(t), left, human)
	}
	if o := s.owed(t); o == nil || o.Epoch != 400 || len(o.Steps) != 2 {
		t.Fatalf("owed %+v, want both steps of the first run", o)
	}
}

// A run stopped before it had moved the branches below is not for wt sync steps or
// the next rebase, which move none of them: these, the look and doctor name them and
// undo. Once they are moved, by the run or by hand, steps ends the run.
func TestARunStoppedAroundTheMoveOfTheBranchesBelow(t *testing.T) {
	t.Parallel()
	skipShort(t)
	const below = "tmp/below"
	for _, c := range []struct {
		stage string
		moved bool
	}{{wtsync.WroteOwed, false}, {wtsync.WroteResult, false}, {wtsync.WroteBelow, true}} {
		t.Run(c.stage, func(t *testing.T) {
			t.Parallel()
			s := newStepsRepo(t)
			testkit.GitIn(t, s.main, "branch", below, bumpBranch)
			at := func() string { return testkit.GitOut(t, s.main, "rev-parse", "refs/heads/"+below) }
			_, _ = s.run(t, 400, &stopAt{c.stage, 1}, nil)
			rebased := s.tip(t)
			if moved := at() == rebased; moved != c.moved {
				t.Fatalf("%s is at %s, moved %v, want %v", below, at(), moved, c.moved)
			}
			if !c.moved {
				for _, all := range []bool{false, true} {
					human, err := s.run(t, 500, nil, &synccmd.StepsOptions{All: all})
					if err == nil || !strings.Contains(err.Error(), below) || !strings.Contains(err.Error(), "wt sync undo bump") || s.ranSteps(t) != "" {
						t.Fatalf("steps, --all %v: %v, want %s and undo named\n%s", all, err, below, human)
					}
				}
				if row := s.doctor(t); !strings.Contains(row, below) || !strings.Contains(row, "wt sync undo "+bumpBranch) {
					t.Errorf("doctor does not name the branch left:\n%s", row)
				}
				for _, trunk := range []string{"where it was", "moved on"} {
					if trunk == "moved on" {
						s.moveTrunk(t)
					}
					human, err := s.run(t, 550, nil, nil)
					for verb, said := range map[string]string{"look": s.look(), "rebase": human} {
						if !strings.Contains(said, below) || !strings.Contains(said, "wt sync undo "+bumpBranch) {
							t.Errorf("trunk %s: %s does not name the branch left and undo:\n%s", trunk, verb, said)
						}
					}
					if err == nil || s.tip(t) != rebased {
						t.Fatalf("trunk %s: the next rebase: %v, bump at %s, want it refused at %s\n%s", trunk, err, s.tip(t), rebased, human)
					}
				}
				if human, err := s.undo(t, false); err != nil || at() != s.found || s.tip(t) != s.found || s.owed(t) != nil {
					t.Fatalf("undo: %v, %s at %s, owed %+v\n%s", err, below, at(), s.owed(t), human)
				}
				human, err := s.run(t, 600, nil, nil)
				if err != nil || at() != testkit.GitOut(t, s.main, "rev-parse", bumpBranch+"^") {
					t.Fatalf("the rebase again: %v, %s at %s\n%s", err, below, at(), human)
				}
				s.finished(t, human)
				return
			}
			human, err := s.run(t, 500, nil, &synccmd.StepsOptions{})
			if err != nil || at() != rebased {
				t.Fatalf("steps: %v, %s at %s\n%s", err, below, at(), human)
			}
			s.finished(t, human)
		})
	}
}

// The branches a stopped run left are the person's to move too: moved by hand, they
// keep neither steps nor the next rebase off, and where undo no longer reaches the
// run, that is the way named.
func TestTheBranchesAStoppedRunLeftCanBeMovedByHand(t *testing.T) {
	t.Parallel()
	skipShort(t)
	const below = "tmp/below"
	s := newStepsRepo(t)
	testkit.GitIn(t, s.main, "branch", below, bumpBranch)
	_, _ = s.run(t, 400, &stopAt{wtsync.WroteResult, 1}, nil)
	testkit.GitIn(t, s.bump, "commit", "-q", "--allow-empty", "-m", "mine")
	left := s.tip(t)
	for _, force := range []bool{true, false} {
		if human, err := s.undo(t, force); err != nil {
			t.Fatalf("undo, --force %v: %v\n%s", force, err, human)
		}
	}
	if s.tip(t) != left {
		t.Fatalf("bump at %s, want %s", s.tip(t), left)
	}
	human, err := s.run(t, 500, nil, &synccmd.StepsOptions{})
	if err == nil || !strings.Contains(err.Error(), below) || !strings.Contains(err.Error(), "by hand") || strings.Contains(err.Error(), "undo") {
		t.Fatalf("steps: %v, want %s to be moved by hand\n%s", err, below, human)
	}
	testkit.GitIn(t, s.main, "branch", "-f", below, left+"^")
	if human, err := s.run(t, 600, nil, &synccmd.StepsOptions{}); err != nil || s.owed(t) != nil {
		t.Errorf("steps once it is moved: %v, owed %+v\n%s", err, s.owed(t), human)
	}
}

// Before a run has written which branches it moves, one on the old line may be one
// it leaves, a backup or any under --alone: each verb names it, and none is
// refused for it.
func TestARunStoppedBeforeItWroteWhichBranchesItMovesRefusesNone(t *testing.T) {
	t.Parallel()
	skipShort(t)
	const below = "tmp/below"
	stop := func(t *testing.T) *stepsRepo {
		s := newStepsRepo(t)
		testkit.GitIn(t, s.main, "branch", below, bumpBranch)
		_, _ = s.run(t, 400, &stopAt{wtsync.WroteNothing, 1}, nil)
		return s
	}
	names := func(t *testing.T, verb, said string) {
		t.Helper()
		if !strings.Contains(said, below) || !strings.Contains(said, "wt sync undo --force bump") && !strings.Contains(said, "wt sync undo --force "+bumpBranch) {
			t.Errorf("%s does not name the branch left and undo:\n%s", verb, said)
		}
	}
	// A run that goes on is the newest one: undo no longer reaches the stopped one.
	byHand := func(t *testing.T, verb, said string) {
		t.Helper()
		if !strings.Contains(said, below) || !strings.Contains(said, "move them by hand") || strings.Contains(said, "wt sync undo --force") {
			t.Errorf("%s does not say to move the branch by hand:\n%s", verb, said)
		}
	}
	t.Run("steps", func(t *testing.T) {
		t.Parallel()
		s := stop(t)
		human, err := s.run(t, 500, nil, &synccmd.StepsOptions{})
		if err == nil || !strings.Contains(err.Error(), "--all") {
			t.Fatalf("steps: %v, want --all asked for\n%s", err, human)
		}
		names(t, "steps", err.Error())
		names(t, "doctor", s.doctor(t))
		// With the time as it is: the run holds the lock while it says it.
		human, err = s.run(t, time.Now().UnixNano(), nil, &synccmd.StepsOptions{All: true})
		if err != nil {
			t.Fatalf("steps --all: %v\n%s", err, human)
		}
		byHand(t, "steps --all", human)
		s.finished(t, human)
	})
	t.Run("rebase", func(t *testing.T) {
		t.Parallel()
		s := stop(t)
		names(t, "look at a branch on trunk", s.look())
		every := synccmdtest.NoAgents()
		every.IfReady = true
		var out bytes.Buffer
		if err := synccmd.SyncRebase(s.ctx, nil, every, &out); err != nil {
			t.Errorf("rebase --if-ready of every worktree, with none to rebase: %v\n%s", err, out.String())
		}
		human, err := s.run(t, 500, nil, nil)
		if err != nil {
			t.Fatalf("the rebase of a branch on trunk: %v\n%s", err, human)
		}
		names(t, "rebase of a branch on trunk", human)
		s.moveTrunk(t)
		names(t, "look", s.look())
		if human, err = s.run(t, time.Now().UnixNano(), nil, nil); err != nil {
			t.Fatalf("the next rebase: %v\n%s", err, human)
		}
		byHand(t, "rebase", human)
	})
	t.Run("undo", func(t *testing.T) {
		t.Parallel()
		s := stop(t)
		if human, err := s.undo(t, true); err != nil || s.tip(t) != s.found {
			t.Fatalf("undo --force: %v, bump at %s\n%s", err, s.tip(t), human)
		}
		human, err := s.run(t, 500, nil, nil)
		if at := testkit.GitOut(t, s.main, "rev-parse", "refs/heads/"+below); err != nil || at == s.found {
			t.Fatalf("the rebase again: %v, %s at %s\n%s", err, below, at, human)
		}
		s.finished(t, human)
	})
}

// A stack stopped before its layers were moved is not taken for a branch alone:
// steps refuses it, plain and with --stack, and undo takes it back.
func TestStepsRefusesAStackStoppedBeforeItsLayersMoved(t *testing.T) {
	t.Parallel()
	skipShort(t)
	for _, c := range []struct {
		name, stage string
		owes        bool
	}{{"with a step owed", wtsync.WroteResult, true}, {"with none", wtsync.WroteResult, false}, {"before its first write", wtsync.WroteNothing, true}} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			testStepsRefusesAStoppedStack(t, c.stage, c.owes)
		})
	}
}

func testStepsRefusesAStoppedStack(t *testing.T, stage string, owes bool) {
	t.Helper()
	l := newOwedLine(t, false)
	if !owes {
		l.unblock(t)
	}
	main := l.ctx.Repo.MainRoot
	line := func() string { return testkit.GitOut(t, main, "for-each-ref", "refs/heads") }
	before := line()
	l.stop(t, 400, stopAt{stage, 1}, false)
	left := line()
	if left == before {
		t.Fatal("the line was not rebased")
	}
	// Before its handover is written only undo --force takes the run up.
	force, why, undo := stage == wtsync.WroteNothing, "its layers are not settled: wt sync resume "+gittest.FoldTmp, "wt sync undo "+gittest.FoldTmp
	if force {
		why, undo = "the layers of its stack", "wt sync undo --force "+gittest.FoldTmp
	}
	plain := synccmdtest.NoAgents()
	plain.Steps, plain.Push = &synccmd.StepsOptions{}, syncrun.PushAlways
	var human bytes.Buffer
	plainErr := synccmd.SyncRebase(l.ctx, []string{gittest.FoldTmp}, plain, &human)
	stackOut, stackErr := l.steps(t, syncrun.PushNever, 500)
	refusals := map[string]error{"steps": plainErr, "steps --stack": stackErr}
	if !force {
		again := synccmdtest.NoAgents()
		again.Now, again.Push = func() time.Time { return time.Unix(0, 550) }, syncrun.PushNever
		_, _, refusals["rebase --stack"] = synccmdtest.StackRun(t, l.ctx, gittest.FoldTmp, again)
	}
	for verb, err := range refusals {
		if err == nil || !strings.Contains(err.Error(), why) || !strings.Contains(err.Error(), undo) {
			t.Errorf("%s: %v, want %q and %q\n%s%s", verb, err, why, undo, human.String(), stackOut)
		}
	}
	if line() != left {
		t.Error("a refused steps moved a branch")
	}
	l.undo(t, 600, force)
	if line() != before {
		t.Fatal("undo did not put the line back")
	}
	if !force {
		return
	}
	// Undo of that has the line rebased again, and its layers where they were.
	l.undo(t, 700, false)
	if line() != left {
		t.Fatal("undo of the forced undo did not bring the rebased line back")
	}
	plain.Steps = &synccmd.StepsOptions{All: true}
	human.Reset()
	if err := synccmd.SyncRebase(l.ctx, []string{gittest.FoldTmp}, plain, &human); err == nil || !strings.Contains(err.Error(), "f1") || !strings.Contains(err.Error(), "by hand") || line() != left {
		t.Errorf("steps --all after both: %v, want the layers named as left\n%s", err, human.String())
	}
}

// A forced undo of a stack run stopped before its first write leaves what an
// earlier run owes, and undo of that says those steps have no range to run over.
func TestAForcedUndoOfAStoppedStackKeepsWhatAnEarlierRunOwes(t *testing.T) {
	t.Parallel()
	skipShort(t)
	l := newOwedLine(t, false)
	main := l.ctx.Repo.MainRoot
	l.owedRun(t, syncrun.PushNever)
	was, err := wtsync.ReadOwed(main, gittest.FoldTmp)
	if err != nil || was == nil {
		t.Fatalf("owed %+v, %v; want a step", was, err)
	}
	testkit.WriteFile(t, main, "later.txt", "trunk moves on\n")
	testkit.GitIn(t, main, "add", "later.txt")
	testkit.GitIn(t, main, "commit", "-q", "-m", "trunk moves on")
	testkit.GitIn(t, main, "push", "-q", "origin", "main")
	l.stop(t, 500, stopAt{wtsync.WroteNothing, 1}, false)
	l.undo(t, 600, true)
	if got, err := wtsync.ReadOwed(main, gittest.FoldTmp); err != nil || !reflect.DeepEqual(got, was) {
		t.Errorf("after undo --force: owed %+v, %v; want %+v", got, err, was)
	}
	l.undo(t, 700, false)
	if got, err := wtsync.ReadOwed(main, gittest.FoldTmp); err != nil || got == nil || !got.Unfinished || len(got.Unmoved) == 0 || !reflect.DeepEqual(got.Steps, was.Steps) {
		t.Fatalf("after undo of that: owed %+v, %v; want the same steps, no range and the layers", got, err)
	}
	worktrees, err := l.ctx.Repo.Worktrees()
	if err != nil {
		t.Fatal(err)
	}
	for _, layer := range []string{"f1", "f2", "f3", "f4", "f5"} {
		to := gittest.FoldTmp + "~" + testkit.GitOut(t, main, "rev-list", "--count", layer+".."+wtsync.SafetyRef(gittest.FoldTmp, 500))
		if i := slices.IndexFunc(worktrees, func(wt repo.Worktree) bool { return wt.Branch == layer }); i >= 0 {
			testkit.GitIn(t, worktrees[i].Path, "reset", "-q", "--hard", to)
		} else {
			testkit.GitIn(t, main, "branch", "-f", layer, to)
		}
	}
	if human, err := l.steps(t, syncrun.PushNever, 800); err == nil || !strings.Contains(err.Error(), "--all") {
		t.Errorf("steps --stack once the layers are moved: %v, want --all asked for\n%s", err, human)
	}
}

// The layers an --alone run leaves are not ones it was stopped before moving.
func TestAStoppedAloneRunOfAStackDoesNotAskForItsLayers(t *testing.T) {
	t.Parallel()
	skipShort(t)
	l := newOwedLine(t, false)
	l.unblock(t)
	l.stop(t, 400, stopAt{wtsync.WroteNothing, 1}, true)
	var human bytes.Buffer
	if err := synccmd.Sync(l.ctx, synccmd.SyncOptions{NoFetch: true}, &human); err != nil || strings.Contains(human.String(), "undo --force") {
		t.Errorf("the look: %v, want no undo asked for\n%s", err, human.String())
	}
	human.Reset()
	l.undo(t, 500, true)
	l.undo(t, 600, false)
	opts := synccmdtest.NoAgents()
	opts.Now = func() time.Time { return time.Unix(0, 700) }
	opts.Push, opts.Steps = syncrun.PushNever, &synccmd.StepsOptions{All: true}
	if err := synccmd.SyncRebase(l.ctx, []string{gittest.FoldTmp}, opts, &human); err != nil {
		t.Errorf("steps --all: %v\n%s", err, human.String())
	}
}

// stop is wt sync rebase --stack of the line, stopped at at.
func (l *owedLine) stop(t *testing.T, epoch int64, at stopAt, alone bool) {
	t.Helper()
	opts := synccmdtest.NoAgents()
	opts.Now = func() time.Time { return time.Unix(0, epoch) }
	opts.Hooks.Wrote, opts.Alone = at.hook(), alone
	defer func() {
		if _, ok := recover().(stopped); !ok {
			t.Fatalf("the run was not stopped at %s", at)
		}
	}()
	_, human, err := synccmdtest.StackRun(t, l.ctx, gittest.FoldTmp, opts)
	t.Logf("err %v\n%s", err, human)
}

func (l *owedLine) undo(t *testing.T, epoch int64, force bool) {
	t.Helper()
	opts := syncfix.UndoOptions{Force: force, VerbOptions: synccmdtest.NoAgents().VerbOptions}
	opts.Now = func() time.Time { return time.Unix(0, epoch) }
	var human bytes.Buffer
	if err := syncfix.SyncUndo(l.ctx, gittest.FoldTmp, opts, &human); err != nil {
		t.Fatalf("undo, --force %v: %v\n%s", force, err, human.String())
	}
}

// Doctor and steps say nothing of a stopped run while its process is at work.
func TestARunAtWorkIsNotSaidToBeStopped(t *testing.T) {
	t.Parallel()
	skipShort(t)
	s := newStepsRepo(t)
	_, _ = s.run(t, 400, &stopAt{wtsync.WroteNothing, 1}, nil)
	gitDir, err := wtsync.GitDir(s.bump)
	if err != nil {
		t.Fatal(err)
	}
	lock, err := wtsync.Acquire(gitDir, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if out := s.doctor(t); strings.Contains(out, "stopped after its rebase") {
		t.Errorf("doctor names a run at work as stopped:\n%s", out)
	}
	if err := lock.Release(); err != nil {
		t.Fatal(err)
	}
	if out := s.doctor(t); !strings.Contains(out, "stopped after its rebase") {
		t.Errorf("doctor does not name the stopped run:\n%s", out)
	}
}

// A record of what is owed that cannot be read stops the look and the run alike,
// and what they advise works.
func TestAnOwedRecordThatCannotBeReadSaysTheWayOut(t *testing.T) {
	t.Parallel()
	skipShort(t)
	for name, earlier := range map[string]bool{"the record": false, "the one kept for undo": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			testAnUnreadableOwedRecord(t, earlier)
		})
	}
}

func testAnUnreadableOwedRecord(t *testing.T, earlier bool) {
	t.Helper()
	s := newStepsRepo(t)
	_, _ = s.run(t, 300, &stopAt{wtsync.WroteResult, 1}, nil)
	rebased := s.tip(t)
	path := testkit.OwedRecordPath(s.main, bumpBranch)
	if earlier {
		path = filepath.Join(s.main, ".git", "wt-sync-owed-before", filepath.Base(path))
	}
	testkit.WriteFile(t, filepath.Dir(path), filepath.Base(path), "{")
	human, runErr := s.run(t, 400, nil, nil)
	stepsOut, stepsErr := s.run(t, 500, nil, &synccmd.StepsOptions{All: true})
	for verb, said := range map[string]string{"look": s.look(), "run": human + errText(runErr), "steps": stepsOut + errText(stepsErr)} {
		if !strings.Contains(said, path) || !strings.Contains(said, "move that file away") || !strings.Contains(said, "--all") {
			t.Errorf("%s does not name the file and the way out:\n%s", verb, said)
		}
	}
	undoOut, undoErr := s.undo(t, false)
	if undoErr == nil || !strings.Contains(undoErr.Error(), path) || !strings.Contains(undoErr.Error(), "move that file away") {
		t.Errorf("undo: %v, want the file named\n%s", undoErr, undoOut)
	}
	if b, err := os.ReadFile(path); err != nil || string(b) != "{" {
		t.Errorf("the file is %q, %v; want it left alone", b, err)
	}
	if runErr == nil || stepsErr == nil || s.tip(t) != rebased {
		t.Fatalf("run %v, steps %v, bump at %s; want all refused at %s", runErr, stepsErr, s.tip(t), rebased)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	human, err := s.run(t, 700, nil, &synccmd.StepsOptions{All: true})
	if err != nil {
		t.Fatalf("steps --all: %v\n%s", err, human)
	}
	s.finished(t, human)
}

// A run over a branch an earlier run left owing replaces that record. Stopped
// around it, wt sync steps does not take the earlier run's steps for its own.
func TestARunStoppedWhileItReplacesAnEarlierRunsRecord(t *testing.T) {
	t.Parallel()
	skipShort(t)
	for _, c := range []struct {
		stage string
		cut   bool
	}{{wtsync.WroteNothing, true}, {wtsync.WroteCleared, true}, {wtsync.WroteBefore, true}, {wtsync.WroteOwed, false}} {
		t.Run(c.stage, func(t *testing.T) {
			t.Parallel()
			s := newStepsRepo(t)
			testkit.WriteFile(t, filepath.Dir(s.block), "block", "")
			if human, err := s.run(t, 400, nil, nil); err == nil || !strings.Contains(err.Error(), "owed") {
				t.Fatalf("err %v, want the second step owed\n%s", err, human)
			}
			if err := os.Remove(s.block); err != nil {
				t.Fatal(err)
			}
			s.moveTrunk(t)
			_, _ = s.run(t, 500, &stopAt{c.stage, 1}, nil)
			s.ranSteps(t)
			human, err := s.run(t, 600, nil, &synccmd.StepsOptions{})
			if cut := err != nil && strings.Contains(err.Error(), "--all"); cut != c.cut {
				t.Fatalf("err %v, want --all asked for: %v\n%s", err, c.cut, human)
			}
			if c.cut {
				if human, err = s.run(t, 700, nil, &synccmd.StepsOptions{All: true}); err != nil {
					t.Fatalf("steps --all: %v\n%s", err, human)
				}
			}
			if ran := s.ranSteps(t); ran != "regen after" {
				t.Errorf("steps ran %q\n%s", ran, human)
			}
			if o := s.owed(t); o != nil {
				t.Errorf("still owed: %+v", o)
			}
		})
	}
}

// What is left to do cannot be written down: no step runs, and the run fails.
func TestARunThatCannotWriteDownItsStepsRunsNone(t *testing.T) {
	t.Parallel()
	skipShort(t)
	for _, c := range []struct{ name, stage, path string }{
		{"the owed record", wtsync.WroteNothing, "wt-sync-owed"},
		{"the result ref", wtsync.WroteOwed, "refs/wt-sync-result"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			s := newStepsRepo(t)
			testkit.GitIn(t, s.main, "branch", "tmp/below", bumpBranch)
			opts := synccmdtest.NoAgents()
			opts.Now = func() time.Time { return time.Unix(0, 400) }
			opts.Push = syncrun.PushAlways
			opts.Hooks.Wrote = func(stage string) {
				if stage == c.stage {
					testkit.WriteFile(t, filepath.Join(s.main, ".git"), c.path, "in the way\n")
				}
			}
			remote := testkit.GitOut(t, s.main, "for-each-ref", "refs/remotes")
			var out bytes.Buffer
			err := synccmd.SyncRebase(s.ctx, []string{"bump"}, opts, &out)
			if err == nil || !strings.Contains(out.String(), "could not be written down") || !strings.Contains(out.String(), "wt sync undo --force bump") {
				t.Errorf("err %v, want the failure and the way back\n%s", err, out.String())
			}
			if ran := s.ranSteps(t); ran != "" {
				t.Errorf("ran %q", ran)
			}
			if testkit.GitOut(t, s.main, "for-each-ref", "refs/remotes") != remote {
				t.Error("something was pushed")
			}
			if at := testkit.GitOut(t, s.main, "rev-parse", "refs/heads/tmp/below"); at != s.found || !strings.Contains(out.String(), "left tmp/below") {
				t.Errorf("tmp/below is at %s, want it left at %s and said so\n%s", at, s.found, out.String())
			}
		})
	}
}

// The same of a stack: no layer moves.
func TestAStackThatCannotWriteDownItsStepsMovesNoLayer(t *testing.T) {
	t.Parallel()
	skipShort(t)
	l := newOwedLine(t, false)
	l.unblock(t)
	main, layers := l.ctx.Repo.MainRoot, []string{"f1", "f2", "f3", "f4", "f5"}
	var before []string
	for _, b := range layers {
		before = append(before, testkit.GitOut(t, main, "rev-parse", "refs/heads/"+b))
	}
	remote := bareRefs(t, l.bare)
	opts := synccmdtest.NoAgents()
	opts.Now = func() time.Time { return time.Unix(0, 400) }
	opts.Push = syncrun.PushAlways
	opts.Hooks.Wrote = func(stage string) {
		if stage == wtsync.WroteNothing {
			testkit.WriteFile(t, filepath.Join(main, ".git"), "refs/wt-sync-result", "in the way\n")
		}
	}
	_, human, err := synccmdtest.StackRun(t, l.ctx, gittest.FoldTmp, opts)
	if err == nil || !strings.Contains(human, "could not be written down") {
		t.Errorf("err %v, want the failure\n%s", err, human)
	}
	for i, b := range layers {
		if got := testkit.GitOut(t, main, "rev-parse", "refs/heads/"+b); got != before[i] {
			t.Errorf("%s moved to %s", b, got)
		}
	}
	if bareRefs(t, l.bare) != remote {
		t.Error("something was pushed")
	}
}

// A run that owes, over a line an earlier run's push record holds, pushes
// nothing with --push.
func TestPushDoesNotSendWhatIsOwedOverAnEarlierPushRecord(t *testing.T) {
	t.Parallel()
	skipShort(t)
	l := newOwedLine(t, false)
	l.owedRun(t, syncrun.PushNever)
	main := l.ctx.Repo.MainRoot
	testkit.WriteFile(t, main, "later.txt", "x\n")
	testkit.GitIn(t, main, "add", "later.txt")
	testkit.GitIn(t, main, "commit", "-q", "--no-verify", "-m", "feat: later on trunk")
	testkit.GitIn(t, main, "push", "-q", "origin", "main")
	before := bareRefs(t, l.bare)
	opts := synccmdtest.NoAgents()
	opts.Now = func() time.Time { return time.Unix(0, 600) }
	opts.Push = syncrun.PushAlways
	var human bytes.Buffer
	if err := synccmd.SyncRebase(l.ctx, []string{gittest.FoldTmp}, opts, &human); err == nil || !strings.Contains(err.Error(), "owed") {
		t.Errorf("err %v, want the step owed\n%s", err, human.String())
	}
	if out, err := l.push(t, false); err == nil {
		t.Errorf("the push went through\n%s", out)
	}
	if bareRefs(t, l.bare) != before {
		t.Errorf("the remote moved\n%s", human.String())
	}
}
