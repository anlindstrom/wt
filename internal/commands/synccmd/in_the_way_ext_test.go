package synccmd_test

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/anlindstrom/wt/internal/commands/kit"
	"github.com/anlindstrom/wt/internal/commands/provision/provisiontest"
	"github.com/anlindstrom/wt/internal/commands/synccmd"
	"github.com/anlindstrom/wt/internal/commands/synccmd/synccmdtest"
	"github.com/anlindstrom/wt/internal/commands/syncfix"
	"github.com/anlindstrom/wt/internal/commands/syncrun"
	"github.com/anlindstrom/wt/internal/commands/testkit"
	"github.com/anlindstrom/wt/internal/gittest"
	"github.com/anlindstrom/wt/internal/wtsync"
)

// stoppedInTheWay is a run whose rebase cannot go on, once something has made
// a file git does not track where the old tip has one.
type stoppedInTheWay struct {
	ctx *kit.Context
	// work is the worktree at path whose rebase it is, on branch, and file
	// the one in the way.
	work, branch, path, file string
	run                      func() (syncrun.RunResult, string, error)
}

// strategyFor declares script as the strategy for v.txt on trunk. A look only
// asks whether it could resolve the file, which it says yes to.
func strategyFor(t *testing.T, ctx *kit.Context, script string) {
	t.Helper()
	main := ctx.Repo.MainRoot
	gittest.WriteExecutable(t, filepath.Join(main, "bin", "strategy"), "#!/bin/sh\n[ \"$1\" = --check ] && exit 0\n"+script+"\n")
	gittest.WriteFile(t, filepath.Join(main, wtsync.ConfigFile), "conflicts:\n  - paths: [v.txt]\n    strategy: script\n    run: bin/strategy\n")
	testkit.GitIn(t, main, "add", "-A")
	testkit.GitIn(t, main, "commit", "-q", "-m", "declare a script")
	testkit.GitIn(t, main, "fetch", "-q", "origin")
}

// dropOnTrunk takes gen.txt out of trunk, which bump still has.
func dropOnTrunk(t *testing.T, ctx *kit.Context) {
	t.Helper()
	testkit.GitIn(t, ctx.Repo.MainRoot, "rm", "-q", "gen.txt")
	testkit.GitIn(t, ctx.Repo.MainRoot, "commit", "-q", "-m", "drop gen.txt")
}

func plainInTheWay(t *testing.T, script string) stoppedInTheWay {
	t.Helper()
	ctx, bump := provisiontest.RunFixture(t, false)
	dropOnTrunk(t, ctx)
	strategyFor(t, ctx, "echo mine > gen.txt; "+script)
	return stoppedInTheWay{ctx: ctx, work: "bump", branch: "feat_wt/bump", path: bump, file: "gen.txt", run: func() (syncrun.RunResult, string, error) {
		var human bytes.Buffer
		res, err := runJSONAndHuman(t, ctx, "bump", &human)
		return res, human.String(), err
	}}
}

func parentInTheWay(t *testing.T) stoppedInTheWay {
	t.Helper()
	ctx, bump := provisiontest.RunFixture(t, false)
	provisiontest.StackFixture(t, ctx)
	dropOnTrunk(t, ctx)
	synccmdtest.DeclareSteps(t, ctx, "each_commit:\n  - run: \"echo mine > gen.txt; exit 1\"\n    paths: [v.txt]\n")
	return stoppedInTheWay{ctx: ctx, work: "bump", branch: "feat_wt/bump", path: bump, file: "gen.txt", run: func() (syncrun.RunResult, string, error) {
		var human bytes.Buffer
		res, err := runJSONAndHuman(t, ctx, "child", &human)
		return res, human.String(), err
	}}
}

// lineInTheWay is a --stack run that stops at s3's bump of v.txt, below the
// commit that adds e1.txt.
func lineInTheWay(t *testing.T, script string) stoppedInTheWay {
	t.Helper()
	ctx, s := synccmdtest.StackLine(t, "")
	strategyFor(t, ctx, "echo mine > e1.txt; "+script)
	return stoppedInTheWay{ctx: ctx, work: gittest.StackTmp, branch: gittest.StackTmp, path: s.Paths[gittest.StackTmp], file: "e1.txt", run: func() (syncrun.RunResult, string, error) {
		return synccmdtest.StackRun(t, ctx, gittest.StackTmp, synccmdtest.NoAgents())
	}}
}

func runJSONAndHuman(t *testing.T, ctx *kit.Context, work string, human *bytes.Buffer) (syncrun.RunResult, error) {
	t.Helper()
	var out bytes.Buffer
	opts := synccmdtest.NoAgents()
	opts.Journal = syncrun.NewSyncRunJournal(&out, "sync rebase")
	err := synccmd.SyncRebase(ctx, []string{work}, opts, human)
	return synccmdtest.DecodeSyncRun(t, out.Bytes()), err
}

func (s stoppedInTheWay) undo() error {
	opts := syncfix.UndoOptions{VerbOptions: synccmdtest.NoAgents().VerbOptions}
	return syncfix.SyncUndo(s.ctx, s.work, opts, &bytes.Buffer{})
}

// A run that cannot put its own rebase back, for a file in the way, leaves it
// for wt sync undo to take once the file is moved.
func TestAFailedRunLeavesItsRebaseToUndoWhenAFileIsInTheWay(t *testing.T) {
	skipShort(t)
	t.Parallel()
	for name, build := range map[string]func(t *testing.T) stoppedInTheWay{
		"a plain run":             func(t *testing.T) stoppedInTheWay { return plainInTheWay(t, "exit 3") },
		"the parent of a stack":   parentInTheWay,
		"a run of a --stack line": func(t *testing.T) stoppedInTheWay { return lineInTheWay(t, "exit 3") },
		"a --stack run whose record cannot take its plan": func(t *testing.T) stoppedInTheWay {
			s := lineInTheWay(t, `chmod 555 "$(git rev-parse --path-format=absolute --git-path info)/../wt-sync-stack"; exit 2`)
			run := s.run
			s.run = func() (syncrun.RunResult, string, error) {
				res, human, err := run()
				if cerr := os.Chmod(filepath.Join(s.ctx.Repo.MainRoot, ".git", "wt-sync-stack"), 0o755); cerr != nil {
					t.Fatal(cerr)
				}
				return res, human, err
			}
			return s
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := build(t)
			old := testkit.GitOut(t, s.path, "rev-parse", "HEAD")
			res, human, err := s.run()
			if err == nil {
				t.Fatalf("the run went through:\n%s", human)
			}
			undo := "wt sync undo " + s.work
			if !strings.Contains(human, `"`+s.file+`"`) || !strings.Contains(human, undo) {
				t.Errorf("the run does not name %s and %s:\n%s", s.file, undo, human)
			}
			row := synccmdtest.Participant(t, res, s.branch)
			if row.Result != syncrun.ResultNeedsRecovery || row.Reason == nil || !strings.Contains(*row.Reason, s.file) ||
				row.Recovery == nil || !strings.Contains(*row.Recovery, undo) || row.UndoCommand == nil {
				t.Errorf("row %+v", row)
			}
			gitDir, err := wtsync.GitDir(s.path)
			if err != nil {
				t.Fatal(err)
			}
			brief := read(t, wtsync.PlanPath(gitDir))
			if !strings.Contains(brief, s.file) || !strings.Contains(brief, undo) || strings.Contains(brief, "wt sync resume") {
				t.Errorf("the brief does not name %s and %s alone:\n%s", s.file, undo, brief)
			}
			if err := s.undo(); err == nil || !strings.Contains(err.Error(), s.file) || !strings.Contains(err.Error(), "nothing undone") {
				t.Errorf("undo with the file there: %v", err)
			}
			mine := filepath.Join(s.path, s.file)
			if got := read(t, mine); got != "mine\n" {
				t.Fatalf("%s is %q", s.file, got)
			}
			if err := os.Remove(mine); err != nil {
				t.Fatal(err)
			}
			if err := s.undo(); err != nil {
				t.Fatalf("undo with the file gone: %v", err)
			}
			if head, status := testkit.GitOut(t, s.path, "rev-parse", "HEAD"), testkit.GitOut(t, s.path, "status", "--porcelain"); head != old || status != "" {
				t.Errorf("HEAD %s with %q, want %s and nothing", head, status, old)
			}
			if busy, err := wtsync.RebaseInProgress(s.path); err != nil || busy {
				t.Errorf("RebaseInProgress = %v, %v", busy, err)
			}
			if left, _ := filepath.Glob(filepath.Join(s.ctx.Repo.MainRoot, ".git", "wt-sync-stack", "*")); len(left) != 0 {
				t.Errorf("the undone run left %q", left)
			}
		})
	}
}

// With no handover on disk undo refuses the rebase, so the run gives git's own
// way back, the files to move first, and the old tip.
func TestAFailedRunThatCannotLeaveAHandoverSaysHowGitPutsItBack(t *testing.T) {
	skipShort(t)
	t.Parallel()
	abort := func(s stoppedInTheWay, safety string) []string {
		return []string{"git -C " + s.path + " rebase --abort", safety}
	}
	quit := func(s stoppedInTheWay, safety string) []string {
		return []string{"git -C " + s.path + " rebase --quit", "git -C " + s.path + " checkout --force -B " + s.branch + " " + safety}
	}
	const noPlan, noOrigHead, emptyOrigHead = `mkdir -p "$(git rev-parse --absolute-git-dir)/wt-sync-plan.md/held"; `,
		`rm "$(git rev-parse --absolute-git-dir)/rebase-merge/orig-head"; `, `: > "$(git rev-parse --absolute-git-dir)/rebase-merge/orig-head"; `
	// A strategy that exits 2 leaves the file to a person: a stop, not a failure.
	for name, c := range map[string]struct {
		script string
		want   func(s stoppedInTheWay, safety string) []string
	}{
		"its plan cannot be written":                    {noPlan + "exit 3", abort},
		"git cannot abort the rebase":                   {noOrigHead + "exit 3", quit},
		"the tip it started from is empty":              {emptyOrigHead + "exit 3", quit},
		"a stop whose plan cannot be written":           {noPlan + "exit 2", abort},
		"a stop of a rebase git cannot abort":           {noOrigHead + "exit 2", quit},
		"a stop whose rebase says nothing of its start": {emptyOrigHead + "exit 2", quit},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := plainInTheWay(t, c.script)
			old := testkit.GitOut(t, s.path, "rev-parse", "HEAD")
			res, human, err := s.run()
			if err == nil {
				t.Fatalf("the run went through:\n%s", human)
			}
			row := synccmdtest.Participant(t, res, s.branch)
			if row.Result != syncrun.ResultNeedsRecovery || row.SafetyRef == nil || row.Recovery == nil || row.Reason == nil {
				t.Fatalf("row %+v", row)
			}
			if !strings.Contains(*row.Reason, `"`+s.file+`"`) {
				t.Errorf("reason %q does not name %s", *row.Reason, s.file)
			}
			commands := c.want(s, *row.SafetyRef)
			for _, want := range append(commands, "move the files away, then ") {
				if !strings.Contains(human, want) || !strings.Contains(*row.Recovery, want) {
					t.Errorf("recovery %q lacks %q, or the run does:\n%s", *row.Recovery, want, human)
				}
			}
			if strings.Contains(human, "wt sync undo") {
				t.Errorf("the run names an undo that would refuse:\n%s", human)
			}
			if err := os.Remove(filepath.Join(s.path, s.file)); err != nil {
				t.Fatal(err)
			}
			for _, command := range commands {
				if !strings.HasPrefix(command, "git ") {
					continue
				}
				if out, err := exec.Command("sh", "-c", command).CombinedOutput(); err != nil {
					t.Fatalf("%s: %v\n%s", command, err, out)
				}
			}
			branch, head, status := testkit.GitOut(t, s.path, "symbolic-ref", "--short", "HEAD"), testkit.GitOut(t, s.path, "rev-parse", "HEAD"), testkit.GitOut(t, s.path, "status", "--porcelain")
			if branch != s.branch || head != old || status != "" {
				t.Errorf("on %s at %s with %q, want %s at %s and nothing", branch, head, status, s.branch, old)
			}
		})
	}
}

// wt does not look again before git's own way back, so the run names every file
// it takes, and one it could not look for is to be looked for first.
func TestGitsWayBackNamesEveryFileOrSaysHowToFindThem(t *testing.T) {
	skipShort(t)
	t.Parallel()
	const noPlan = `mkdir -p "$(git rev-parse --absolute-git-dir)/wt-sync-plan.md/held"; `
	seven := []string{"gen.txt", "more1.txt", "more2.txt", "more3.txt", "more4.txt", "more5.txt", "more6.txt"}
	for name, c := range map[string]struct {
		script string
		want   []string
	}{
		"seven files": {"for i in 1 2 3 4 5 6; do echo mine > more$i.txt; done; " + noPlan + "exit 3", seven},
		"a folder that cannot be read": {"rm gen.txt; mkdir -p gen.txt/held; chmod 000 gen.txt/held; " + noPlan + "exit 3",
			[]string{"gen.txt/held", "could not be looked for", " ls-files --others"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := plainInTheWay(t, c.script)
			t.Cleanup(func() { _ = os.Chmod(filepath.Join(s.path, "gen.txt", "held"), 0o755) })
			for _, file := range seven[1:] {
				gittest.WriteFile(t, filepath.Join(s.path, file), "bump's\n")
			}
			testkit.GitIn(t, s.path, "add", "-A")
			testkit.GitIn(t, s.path, "commit", "-q", "-m", "add more files")
			res, human, err := s.run()
			row := synccmdtest.Participant(t, res, s.branch)
			if err == nil || row.Reason == nil || row.Recovery == nil {
				t.Fatalf("err %v, row %+v\n%s", err, row, human)
			}
			for _, want := range c.want {
				if !strings.Contains(human, want) || !strings.Contains(*row.Reason+*row.Recovery, want) {
					t.Errorf("reason %q, recovery %q: lacks %q, or the run does:\n%s", *row.Reason, *row.Recovery, want, human)
				}
			}
		})
	}
}
