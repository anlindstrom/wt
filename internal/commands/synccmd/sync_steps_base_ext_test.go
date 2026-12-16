package synccmd_test

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/anlindstrom/wt/internal/agents"
	"github.com/anlindstrom/wt/internal/commands/kit"
	"github.com/anlindstrom/wt/internal/commands/synccmd"
	"github.com/anlindstrom/wt/internal/commands/synccmd/synccmdtest"
	"github.com/anlindstrom/wt/internal/commands/syncrun"
	"github.com/anlindstrom/wt/internal/commands/testkit"
	"github.com/anlindstrom/wt/internal/gittest"
	"github.com/anlindstrom/wt/internal/wtsync"
)

const stepsBaseGen = `#!/bin/sh
set -e
mkdir -p generated
{ for f in src/*; do printf '%s\n' "$f"; done; } > generated/y.json
`

// stepsBase is a branch layer-b cut from layer-a, whose top commit changes
// generated/x.json, and a generator that writes generated/y.json from the
// sources of layer-b's commits. layer-a is then rewritten, so a rebase of
// layer-b onto it runs the step.
type stepsBase struct {
	ctx           *kit.Context
	main          string
	aPath, bPath  string
	oldA, newA    string
	block         string
	oldB          string
	step, subject string
}

func newStepsBase(t *testing.T, aWorktree bool, extraYAML string) *stepsBase {
	t.Helper()
	return newStepsBaseWith(t, aWorktree, "    each: layer\n    fold: owner\n", extraYAML)
}

func newStepsBaseWith(t *testing.T, aWorktree bool, perLayer, extraYAML string) *stepsBase {
	t.Helper()
	s := &stepsBase{block: filepath.Join(t.TempDir(), "down"), subject: "chore: regenerate after rebase"}
	s.step = "test ! -e " + s.block + " && ./gen.sh"
	if err := os.WriteFile(s.block, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	yaml := "defer:\n  - run: " + s.step + "\n    paths: [generated/**]\n" + perLayer +
		"    commit: \"" + s.subject + "\"\n" + extraYAML
	s.ctx, s.main = synccmdtest.OpenLine(t, func(main, dir string) {
		write := func(rel, content string) { gittest.WriteFile(t, filepath.Join(main, rel), content) }
		commit := func(msg string) {
			gittest.Git(t, main, "add", "-A")
			gittest.Git(t, main, "commit", "-q", "--no-verify", "-m", msg)
		}
		write("gen.sh", stepsBaseGen)
		if err := os.Chmod(filepath.Join(main, "gen.sh"), 0o755); err != nil {
			t.Fatal(err)
		}
		write("src/core.txt", "core\n")
		write("generated/x.json", "1\n")
		write(".wt-sync.yaml", yaml)
		commit("base")
		gittest.Git(t, main, "remote", "add", "origin", main)
		gittest.Git(t, main, "checkout", "-q", "-b", "layer-a")
		write("src/a.txt", "a\n")
		commit("feat(a): one")
		write("generated/x.json", "2\n")
		commit("feat(a): two")
		s.oldA = gittest.Git(t, main, "rev-parse", "HEAD")
		gittest.Git(t, main, "checkout", "-q", "-b", "layer-b")
		for _, n := range []string{"b1", "b2", "b3"} {
			write("src/"+n+".txt", n+"\n")
			commit("feat(b): " + n)
		}
		s.oldB = gittest.Git(t, main, "rev-parse", "HEAD")
		gittest.Git(t, main, "checkout", "-q", "layer-a")
		write("generated/x.json", "3\n")
		gittest.Git(t, main, "commit", "-q", "--no-verify", "--amend", "-a", "--no-edit")
		s.newA = gittest.Git(t, main, "rev-parse", "HEAD")
		gittest.Git(t, main, "checkout", "-q", "main")
		gittest.Git(t, main, "fetch", "-q", "origin")
		s.bPath = filepath.Join(dir, "layer-b")
		gittest.Git(t, main, "worktree", "add", "-q", s.bPath, "layer-b")
		if aWorktree {
			s.aPath = filepath.Join(dir, "layer-a")
			gittest.Git(t, main, "worktree", "add", "-q", s.aPath, "layer-a")
		}
	})
	return s
}

func (s *stepsBase) rebaseOwed(t *testing.T) *wtsync.Owed {
	t.Helper()
	opts := synccmdtest.Onto(s.newA, s.oldA)
	opts.Now = func() time.Time { return time.Unix(0, 400) }
	var human strings.Builder
	err := synccmd.SyncRebase(s.ctx, []string{"layer-b"}, opts, &human)
	if err == nil || !strings.Contains(err.Error(), "owed") {
		t.Fatalf("rebase: err %v, want the step owed\n%s", err, human.String())
	}
	owed, rerr := wtsync.ReadOwed(s.main, "layer-b")
	if rerr != nil || owed == nil || !owed.StepSet()[s.step] {
		t.Fatalf("owed on disk %+v %v", owed, rerr)
	}
	return owed
}

func (s *stepsBase) steps(t *testing.T, opts synccmd.RunOptions) (string, error) {
	t.Helper()
	if err := os.Remove(s.block); err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	opts.Now = func() time.Time { return time.Unix(0, 500) }
	if opts.Steps == nil {
		opts.Steps = &synccmd.StepsOptions{}
	}
	var human strings.Builder
	err := synccmd.SyncRebase(s.ctx, []string{"layer-b"}, opts, &human)
	return human.String(), err
}

// assertInside is what wt sync steps must leave: layer-b still on layer-a's
// tip, layer-a's commits untouched, the output a new commit on top.
func (s *stepsBase) assertInside(t *testing.T, human string) {
	t.Helper()
	main := s.main
	if _, err := gittest.Try(t, main, "merge-base", "--is-ancestor", s.newA, "layer-b"); err != nil {
		t.Fatalf("layer-b no longer sits on layer-a's tip %s\n%s", s.newA[:7], human)
	}
	if got := gittest.Git(t, main, "rev-parse", "layer-a"); got != s.newA {
		t.Errorf("layer-a moved to %s", got)
	}
	if got := gittest.Git(t, main, "log", "-1", "--format=%s", "layer-b"); got != s.subject {
		t.Errorf("layer-b's top commit is %q, want %q\n%s", got, s.subject, human)
	}
	if got := gittest.Git(t, main, "diff", "--name-only", "layer-b~1", "layer-b"); got != "generated/y.json" {
		t.Errorf("the output commit changes %q, want generated/y.json", got)
	}
}

// wt sync steps replays only what the owing run replayed: a branch cut from
// another branch keeps that branch's commits as they are, and the output of
// a step goes on top.
func TestSyncStepsKeepsTheOutputAboveTheBaseTheLastRunUsed(t *testing.T) {
	t.Parallel()
	skipShort(t)
	s := newStepsBase(t, false, "")
	owed := s.rebaseOwed(t)
	if owed.Base != s.newA {
		t.Fatalf("owed base %q, want layer-a's new tip %s", owed.Base, s.newA)
	}
	if tip := gittest.Git(t, s.main, "rev-parse", "layer-b"); owed.Tip != tip {
		t.Fatalf("owed tip %q, want %s", owed.Tip, tip)
	}
	human, err := s.steps(t, synccmdtest.NoAgents())
	if err != nil {
		t.Fatalf("steps: %v\n%s", err, human)
	}
	s.assertInside(t, human)
	if !strings.Contains(human, "the base the last run rebased onto "+s.newA[:7]) {
		t.Errorf("the run does not name its base:\n%s", human)
	}
}

// The record names a base the branch no longer has under it (it was reset to
// before the rebase): wt sync steps falls back to the stack parent's
// merge-base, and says so.
func TestSyncStepsSaysWhenTheRecordedBaseIsGone(t *testing.T) {
	t.Parallel()
	skipShort(t)
	s := newStepsBase(t, true, "")
	s.rebaseOwed(t)
	gittest.Git(t, s.bPath, "reset", "-q", "--hard", s.oldB)
	human, err := s.steps(t, synccmdtest.NoAgents())
	if err != nil {
		t.Fatalf("steps: %v\n%s", err, human)
	}
	// layer-b is no longer on layer-a, so no stack parent is known: trunk's.
	for _, want := range []string{"the branch no longer extends what the last run left", "replaying from its own base on trunk"} {
		if !strings.Contains(human, want) {
			t.Errorf("output lacks %q:\n%s", want, human)
		}
	}
}

// A record an older build wrote has no base: a branch with a stack parent
// replays from its merge-base with it.
func TestSyncStepsTakesTheParentMergeBaseWhenNoBaseWasRecorded(t *testing.T) {
	t.Parallel()
	skipShort(t)
	s := newStepsBase(t, true, "")
	s.rebaseOwed(t)
	testkit.OlderRecord(t, testkit.OwedRecordPath(s.main, "layer-b"), "base", "tip")
	human, err := s.steps(t, synccmdtest.NoAgents())
	if err != nil {
		t.Fatalf("steps: %v\n%s", err, human)
	}
	s.assertInside(t, human)
	if !strings.Contains(human, "its merge-base with layer-a "+s.newA[:7]) {
		t.Errorf("the run does not name the parent's merge-base:\n%s", human)
	}
}

// layer-a gains a commit after the rebase and layer-b is restacked onto it by
// hand: the recorded base is still under layer-b, but the commits above it are
// not the ones the run replayed, so the output must not go into layer-a's new
// commit.
func TestSyncStepsDoesNotFoldIntoAParentCommitAddedBeforeARestack(t *testing.T) {
	t.Parallel()
	skipShort(t)
	s := newStepsBase(t, true, "")
	owed := s.rebaseOwed(t)
	gittest.WriteFile(t, filepath.Join(s.aPath, "generated/x.json"), "4\n")
	gittest.Git(t, s.aPath, "commit", "-q", "--no-verify", "-a", "-m", "feat(a): three")
	a3 := gittest.Git(t, s.aPath, "rev-parse", "HEAD")
	gittest.Git(t, s.bPath, "rebase", "-q", "--onto", "layer-a", owed.Base, "layer-b")
	s.newA = a3
	human, err := s.steps(t, synccmdtest.NoAgents())
	if err != nil {
		t.Fatalf("steps: %v\n%s", err, human)
	}
	s.assertInside(t, human)
	if !strings.Contains(human, "the branch no longer extends what the last run left") {
		t.Errorf("the run does not say the record was not trusted:\n%s", human)
	}
}

// A need that only a parent's commit would trigger is asked of nobody: the
// preflight (dueOf feeds the need probe) and the run replay the same commits,
// layer-b's own.
func TestSyncStepsNeedsNothingOnlyTheParentsCommitsWouldTrigger(t *testing.T) {
	t.Parallel()
	skipShort(t)
	s := newStepsBaseWith(t, false, "", "each_commit:\n  - run: 'true'\n    paths: [src/a.txt]\n    needs: [docker]\n")
	s.rebaseOwed(t)
	docker := synccmdtest.DockerDown()
	opts := synccmdtest.NoAgents()
	opts.Probes = docker.Probes()
	human, err := s.steps(t, opts)
	if err != nil {
		t.Fatalf("steps: %v\n%s", err, human)
	}
	if n := docker.Calls(); n != 0 {
		t.Errorf("docker was asked %d times, for a commit layer-a made\n%s", n, human)
	}
	if !strings.Contains(human, "rebased 3 commits") {
		t.Errorf("the run did not replay layer-b's three commits:\n%s", human)
	}
}

func (s *stepsBase) tipOf(t *testing.T, branch string) string {
	t.Helper()
	return gittest.Git(t, s.main, "rev-parse", branch)
}

// refused runs wt sync steps with before run between triage and the lock
// (the second listing of sessions), and returns what it printed once it has
// checked that it refused and moved nothing.
func (s *stepsBase) refused(t *testing.T, before func()) string {
	t.Helper()
	tip := s.tipOf(t, "layer-b")
	opts := synccmdtest.NoAgents()
	opts.Relist = func() ([]agents.Agent, error) {
		if before != nil {
			before()
		}
		return []agents.Agent{}, nil
	}
	human, err := s.steps(t, opts)
	if err == nil {
		t.Fatalf("steps went ahead\n%s", human)
	}
	if got := s.tipOf(t, "layer-b"); got != tip {
		t.Errorf("a refused run moved layer-b from %s to %s\n%s", tip, got, human)
	}
	return human + "\n" + err.Error()
}

// The worktree is switched to another branch between triage and the lock:
// the run acts on whatever HEAD is on, so it refuses.
func TestSyncStepsRefusesWhenTheCheckoutSwitchesBeforeTheLock(t *testing.T) {
	t.Parallel()
	skipShort(t)
	s := newStepsBase(t, false, "")
	s.rebaseOwed(t)
	out := s.refused(t, func() { gittest.Git(t, s.bPath, "checkout", "-q", "-b", "elsewhere") })
	if !strings.Contains(out, "run wt sync steps again") {
		t.Errorf("no way out in:\n%s", out)
	}
}

// The worktree is already on another branch when the run first reads it, which
// happens between choosing the branch and reading what is owed: the run would
// rebase that branch, so it refuses and moves neither.
func TestSyncStepsRefusesAWorktreeThatSwitchedBeforeTheFirstRead(t *testing.T) {
	t.Parallel()
	skipShort(t)
	s := newStepsBase(t, false, "")
	s.rebaseOwed(t)
	tip := s.tipOf(t, "layer-b")
	opts := synccmdtest.NoAgents()
	opts.Steps = &synccmd.StepsOptions{}
	opts.Hooks.AfterSelect = func() {
		gittest.Git(t, s.bPath, "checkout", "-q", "-b", "elsewhere")
	}
	human, err := s.steps(t, opts)
	if err == nil || !strings.Contains(human+err.Error(), "run wt sync steps again") {
		t.Fatalf("steps went ahead on the replacement branch: %v\n%s", err, human)
	}
	for _, b := range []string{"layer-b", "elsewhere"} {
		if got := s.tipOf(t, b); got != tip {
			t.Errorf("%s moved from %s to %s", b, tip, got)
		}
	}
}

// A run that could not read the branch it left records no range: wt sync steps
// refuses to guess one, and --all, which asks for every step, goes on from the
// fallback and says why.
func TestSyncStepsRefusesAnUnfinishedRecord(t *testing.T) {
	t.Parallel()
	skipShort(t)
	s := newStepsBase(t, true, "")
	s.rebaseOwed(t)
	failed := []wtsync.DeferredResult{{Step: wtsync.Deferred{Run: s.step}, Err: errors.New("exit 1")}}
	if err := syncrun.RecordOwed(s.main, "layer-b", 1, s.newA, "", wtsync.Result{}, failed); err != nil {
		t.Fatal(err)
	}
	const unfinished = "the run that owed these steps did not finish reading the branch"
	if out := s.refused(t, nil); !strings.Contains(out, unfinished) || !strings.Contains(out, "--all") {
		t.Errorf("no reason or no way out in:\n%s", out)
	}
	opts := synccmdtest.NoAgents()
	opts.Steps = &synccmd.StepsOptions{All: true}
	human, err := s.steps(t, opts)
	if err != nil {
		t.Fatalf("steps --all: %v\n%s", err, human)
	}
	if want := unfinished + ": replaying from its merge-base with layer-a "; !strings.Contains(human, want) {
		t.Errorf("steps --all lacks %q:\n%s", want, human)
	}
}

// layer-b merged trunk after the owing run: the range from the recorded base
// holds a merge, which a replay would flatten, so the run refuses.
func TestSyncStepsRefusesAMergeAboveTheRecordedBase(t *testing.T) {
	t.Parallel()
	skipShort(t)
	s := newStepsBase(t, false, "")
	s.rebaseOwed(t)
	gittest.WriteFile(t, filepath.Join(s.main, "trunk.txt"), "trunk\n")
	gittest.Git(t, s.main, "add", "-A")
	gittest.Git(t, s.main, "commit", "-q", "--no-verify", "-m", "feat: trunk's own")
	gittest.Git(t, s.bPath, "merge", "-q", "--no-edit", "main")
	out := s.refused(t, nil)
	if !strings.Contains(out, "merge commit") || !strings.Contains(out, "rebase the branch first") {
		t.Errorf("no merge refusal with a way out in:\n%s", out)
	}
}

// With no base recorded the parent is found again under the lock: a nearer
// ancestor checked out in another worktree since triage is a different base.
func TestSyncStepsRefusesWhenTheFallbackParentChangedBeforeTheLock(t *testing.T) {
	t.Parallel()
	skipShort(t)
	s := newStepsBase(t, true, "")
	s.rebaseOwed(t)
	testkit.OlderRecord(t, testkit.OwedRecordPath(s.main, "layer-b"), "base", "tip")
	out := s.refused(t, func() {
		gittest.Git(t, s.main, "branch", "mid", "layer-b~2")
		gittest.Git(t, s.main, "worktree", "add", "-q", filepath.Join(filepath.Dir(s.bPath), "mid"), "mid")
	})
	if !strings.Contains(out, "run wt sync steps again") {
		t.Errorf("no way out in:\n%s", out)
	}
}

// A plain steps run is assessed in place: trunk's conflicting change to a file
// layer-b adds is not a stop the run reaches, so it neither refuses nor
// announces one.
func TestSyncStepsIsAssessedOnItsOwnBaseNotTrunk(t *testing.T) {
	t.Parallel()
	skipShort(t)
	s := newStepsBase(t, false, "")
	s.rebaseOwed(t)
	gittest.WriteFile(t, filepath.Join(s.main, "src/b1.txt"), "trunk's b1\n")
	gittest.Git(t, s.main, "add", "-A")
	gittest.Git(t, s.main, "commit", "-q", "--no-verify", "-m", "feat: trunk's b1")
	gittest.Git(t, s.main, "fetch", "-q", "origin")
	human, err := s.steps(t, synccmdtest.NoAgents())
	if err != nil {
		t.Fatalf("steps: %v\n%s", err, human)
	}
	if strings.Contains(human, "contested") {
		t.Errorf("the run announces a stop trunk would make:\n%s", human)
	}
	s.assertInside(t, human)
}

// An owed record an older wt wrote is named with the wt sync steps that runs
// what it owes, and that run takes it away.
func TestDoctorNamesAnOwedRecordAnOlderWtWrote(t *testing.T) {
	t.Parallel()
	skipShort(t)
	s := newStepsBase(t, false, "")
	s.rebaseOwed(t)
	if got := synccmdtest.OlderRecords(t, s.ctx); got != "" {
		t.Fatalf("a current owed record is named:\n%s", got)
	}
	testkit.OlderRecord(t, testkit.OwedRecordPath(s.main, "layer-b"))
	want := "layer-b.json: the steps layer-b owes, from an older wt; a wt after v0.26.0 refuses it: wt sync steps layer-b runs them"
	if got := synccmdtest.OlderRecords(t, s.ctx); !strings.Contains(got, want) {
		t.Fatalf("doctor lacks %q:\n%s", want, got)
	}
	if human, err := s.steps(t, synccmdtest.NoAgents()); err != nil {
		t.Fatalf("steps: %v\n%s", err, human)
	}
	if got := synccmdtest.OlderRecords(t, s.ctx); got != "" {
		t.Errorf("named after wt sync steps:\n%s", got)
	}
}

// No command reaches a record whose branch no worktree has checked out: the
// line names the file to delete, and deleting it is the end of it.
func TestDoctorNamesTheFileOfAnOlderRecordNoWorktreeReaches(t *testing.T) {
	t.Parallel()
	skipShort(t)
	s := newStepsBase(t, false, "")
	s.rebaseOwed(t)
	path := testkit.OwedRecordPath(s.main, "layer-b")
	testkit.OlderRecord(t, path)
	gittest.Git(t, s.main, "worktree", "remove", "--force", s.bPath)
	got := synccmdtest.OlderRecords(t, s.ctx)
	if want := "the steps layer-b owes, from an older wt; a wt after v0.26.0 refuses it: no worktree has layer-b checked out for a command to reach it: rm "; !strings.Contains(got, want) || !strings.Contains(got, "layer-b.json drops it") {
		t.Fatalf("doctor lacks %q, the file and its rm:\n%s", want, got)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if got := synccmdtest.OlderRecords(t, s.ctx); got != "" {
		t.Errorf("named after the file is gone:\n%s", got)
	}
}

// A worktree whose directory is gone is a line of its own, and the records
// of the rest are still read.
func TestDoctorReadsTheOtherRecordsWhenAWorktreeIsGone(t *testing.T) {
	t.Parallel()
	skipShort(t)
	s := newStepsBase(t, true, "")
	s.rebaseOwed(t)
	testkit.OlderRecord(t, testkit.OwedRecordPath(s.main, "layer-b"))
	if err := os.RemoveAll(s.aPath); err != nil {
		t.Fatal(err)
	}
	got := synccmdtest.OlderRecords(t, s.ctx)
	for _, want := range []string{"layer-a: ", "; its records are not read", "the steps layer-b owes, from an older wt"} {
		if !strings.Contains(got, want) {
			t.Errorf("doctor lacks %q:\n%s", want, got)
		}
	}
}
