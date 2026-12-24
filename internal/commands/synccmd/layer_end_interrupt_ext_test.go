package synccmd_test

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/anlindstrom/wt/internal/commands/kit"
	"github.com/anlindstrom/wt/internal/commands/synccmd"
	"github.com/anlindstrom/wt/internal/commands/synccmd/synccmdtest"
	"github.com/anlindstrom/wt/internal/commands/syncfix"
	"github.com/anlindstrom/wt/internal/commands/testkit"
	"github.com/anlindstrom/wt/internal/gittest"
	"github.com/anlindstrom/wt/internal/wtsync"
)

const (
	stepRegenerate = "echo regenerated > gen.txt"
	interruptRun   = "kill -INT $PPID; sleep 30"
	// interruptChild is interruptRun for a check or a step of the repository,
	// which the parent's resume runs too.
	interruptChild = "[ -z \"$" + testkit.InterruptChild + "\" ] || { " + interruptRun + "; }"
)

// stepLine is a line whose layer low1 is feat: a1, under feat: c, and the run
// that rewrites it.
type stepLine struct {
	top, trunk lineStep
	run        func() synccmd.RunOptions
}

func trunkMoves(g gitLine) { g.commit("trunk moves", "trunk.txt") }

var (
	fixupLine = stepLine{top: fixupOfC, run: foldRun}
	// movingFixupLine's finished line is held to what a person fixed at a stop.
	movingFixupLine = stepLine{top: fixupOfC, trunk: trunkMoves, run: func() synccmd.RunOptions {
		opts := foldRun()
		opts.Onto = "main"
		return opts
	}}
	noFixupLine = stepLine{
		top:   func(gitLine) {},
		trunk: trunkMoves,
		run: func() synccmd.RunOptions {
			opts := synccmdtest.NoAgents()
			opts.Stack = &synccmd.StackOptions{}
			return opts
		},
	}
)

// interruptPoint is where the child's resume is cut short: in the check, in a
// step after the rebase, or at a git call.
type interruptPoint struct {
	check, after string
	git          func(t *testing.T, wt string)
}

func atCheckOf(subject string) interruptPoint {
	return interruptPoint{check: "      if [ \"$s\" = '" + subject + "' ]; then " + interruptChild + "; fi\n"}
}

func afterTheRebase() interruptPoint {
	return interruptPoint{after: "  - run: '" + interruptChild + "'\n"}
}

func atContinueFrom(subject string) interruptPoint {
	return interruptPoint{git: func(t *testing.T, _ string) {
		shimGit(t, "*' rebase --continue '*", headIs(subject), interruptRun)
	}}
}

// onceCommitted is after git made the step's commit and before wt knows its id.
func onceCommitted() interruptPoint {
	return interruptPoint{git: func(t *testing.T, _ string) {
		shimGit(t, "*' commit --no-gpg-sign '*", "true", "\"$real\" \"$@\"; "+interruptRun)
	}}
}

// betweenTheRecords is the first git call after the layer end is noted or the
// record of its steps is gone, whichever comes first.
func betweenTheRecords() interruptPoint {
	return interruptPoint{git: func(t *testing.T, wt string) {
		dir := testkit.GitOut(t, wt, "rev-parse", "--path-format=absolute", "--git-path", "rebase-merge")
		shimGit(t, "*", "[ \"$(\"$real\" -C '"+wt+"' log -1 --format=%s)\" = 'chore: gen' ] && { [ ! -f '"+dir+"/wt-sync-folding' ] || [ -f '"+dir+"/wt-sync-layer-end' ]; }", interruptRun)
	}}
}

// cutShortResume is the child's part. A check of the .txt files fails once at
// feat: a1, where the run hands over, and a per-layer step owed at low1
// commits gen.txt there as chore: gen; the resume is cut short at point.
func cutShortResume(t *testing.T, line stepLine, point interruptPoint) {
	t.Helper()
	flags := t.TempDir()
	log, fail := filepath.Join(flags, "checks.log"), filepath.Join(flags, "fail")
	yaml := "conflicts: []\neach_commit:\n  - run: |\n" +
		"      s=$(git log -1 --format=%s)\n      echo \"$s\" >> '" + log + "'\n" +
		"      if [ \"$s\" = 'feat: a1' ] && [ -f '" + fail + "' ]; then rm '" + fail + "'; exit 1; fi\n" +
		point.check + "    paths: ['*.txt']\n" +
		"defer:\n  - run: " + stepRegenerate + "\n    each: layer\n    paths: [gen.txt]\n    commit: 'chore: gen'\n" + point.after
	ctx := builtLine(t, yaml, func(g gitLine) {
		g.commit("feat: a1", "a1.txt")
		g.git("branch", "low1")
		g.commit("feat: c", "c.txt")
		line.top(g)
	}, line.trunk)
	oweAt(t, ctx, stepRegenerate, "low1")
	testkit.WriteFile(t, flags, "fail", "")
	fmt.Printf("MAIN=%s\nLOG=%s\n", ctx.Repo.MainRoot, log)
	_, _, _ = synccmdtest.StackRun(t, ctx, "tmp/low", line.run())
	if point.git != nil {
		point.git(t, lineWorktree(t, ctx))
	}
	t.Fatalf("the resume returned instead of being interrupted:\n%s", resume(t, ctx))
}

func lineWorktree(t *testing.T, ctx *kit.Context) string {
	t.Helper()
	list := strings.Split(testkit.GitOut(t, ctx.Repo.MainRoot, "worktree", "list", "--porcelain"), "\nworktree ")
	if len(list) != 2 {
		t.Fatalf("want main and the line's worktree, got %q", list)
	}
	path, _, _ := strings.Cut(list[1], "\n")
	return path
}

// resumedAgain runs the child, then the resume after the one it cut short, and
// holds low1 to ending at the step's commit under feat: c. It returns what
// that resume printed and the subjects it checked.
func resumedAgain(t *testing.T) (human string, checked []string) {
	t.Helper()
	out, status := testkit.InterruptedChild(t)
	ctx, log := interrupted(t, out, status)
	subjects(t, log)
	human = resume(t, ctx)
	wantStepCommit(t, ctx, human+"\n"+out)
	return human, subjects(t, log)
}

// settledAndStepped is resumedAgain for a run cut short in its steps: the resume
// settles the layers and leaves the steps owed, and wt sync steps runs them.
func settledAndStepped(t *testing.T) {
	t.Helper()
	out, status := testkit.InterruptedChild(t)
	ctx, _ := interrupted(t, out, status)
	var settled bytes.Buffer
	err := syncfix.SyncResume(ctx, "tmp/low", syncfix.ResumeOptions{VerbOptions: synccmdtest.NoAgents().VerbOptions}, &settled)
	if err == nil || !strings.Contains(err.Error(), "owed") {
		t.Fatalf("the resume: %v, want the steps owed\n%s\n%s", err, settled.String(), out)
	}
	wantStepCommit(t, ctx, settled.String()+"\n"+out)
	opts := synccmdtest.NoAgents()
	opts.Now = func() time.Time { return time.Unix(0, 500) } // the run was at 99
	opts.Steps = &synccmd.StepsOptions{}
	_, human, err := synccmdtest.StackRun(t, ctx, "tmp/low", opts)
	if err != nil {
		t.Fatalf("steps: %v\n%s", err, human)
	}
	wantStepCommit(t, ctx, human)
	if o, err := wtsync.ReadOwed(ctx.Repo.MainRoot, "tmp/low"); err != nil || o != nil {
		t.Errorf("owed %+v, %v; want nothing\n%s", o, err, human)
	}
}

func wantStepCommit(t *testing.T, ctx *kit.Context, said string) {
	t.Helper()
	main := ctx.Repo.MainRoot
	if got, want := testkit.GitOut(t, main, "log", "--format=%s", "main..tmp/low"), "feat: c\nchore: gen\nfeat: a1"; got != want {
		t.Errorf("the line is\n%s\nwant\n%s\n%s", got, want, said)
	}
	if got := testkit.GitOut(t, main, "log", "-1", "--format=%s", "low1"); got != "chore: gen" {
		t.Errorf("low1 ends at %q, not the step's commit\n%s", got, said)
	}
}

// resumeLeaves runs the child, has a person commit in the stopped rebase, and
// wants the next resume to refuse with that commit still at HEAD, and the one
// after the reset it advises to finish.
func resumeLeaves(t *testing.T, commit func(wt string)) {
	t.Helper()
	out, status := testkit.InterruptedChild(t)
	ctx, _ := interrupted(t, out, status)
	wt := lineWorktree(t, ctx)
	commit(wt)
	theirs := testkit.GitOut(t, wt, "rev-parse", "HEAD")
	var human bytes.Buffer
	err := syncfix.SyncResume(ctx, "tmp/low", syncfix.ResumeOptions{VerbOptions: synccmdtest.NoAgents().VerbOptions}, &human)
	if err == nil {
		t.Fatalf("the resume did not refuse the person's commit\n%s\n%s", human.String(), out)
	}
	if got := testkit.GitOut(t, wt, "rev-parse", "HEAD"); got != theirs {
		t.Errorf("HEAD is %s, not the person's commit %s\n%s", got, theirs, human.String())
	}
	_, advice, _ := strings.Cut(err.Error(), "git reset --hard ")
	back, _, found := strings.Cut(advice, ",")
	if !found {
		t.Fatalf("the refusal names no commit to go back to: %v", err)
	}
	gittest.Git(t, wt, "reset", "-q", "--hard", back)
	wantStepCommit(t, ctx, resume(t, ctx))
}

// The step commits again, once, and the check cut short runs at its commit.
func TestAnInterruptedStepCommitIsMadeAgainFromTheStart(t *testing.T) {
	skipShort(t)
	if os.Getenv(testkit.InterruptChild) != "" {
		cutShortResume(t, fixupLine, atCheckOf("chore: gen"))
	}
	t.Parallel()
	human, checked := resumedAgain(t)
	wantAll(t, human, "committed")
	if !slices.Contains(checked, "chore: gen") {
		t.Errorf("checked %q, not the step's commit\n%s", checked, human)
	}
}

func TestAStepCommitInterruptedBeforeItsIdIsKnownIsMadeAgain(t *testing.T) {
	skipShort(t)
	if os.Getenv(testkit.InterruptChild) != "" {
		cutShortResume(t, fixupLine, onceCommitted())
	}
	t.Parallel()
	human, _ := resumedAgain(t)
	wantAll(t, human, "committed")
}

func TestAResumeLeavesAPersonsAmendOfAnInterruptedStepCommit(t *testing.T) {
	skipShort(t)
	if os.Getenv(testkit.InterruptChild) != "" {
		cutShortResume(t, movingFixupLine, atCheckOf("chore: gen"))
	}
	t.Parallel()
	resumeLeaves(t, func(wt string) { amendStepCommit(t, wt) })
}

func amendStepCommit(t *testing.T, wt string) {
	t.Helper()
	testkit.WriteFile(t, wt, "gen.txt", "by hand\n")
	gittest.Git(t, wt, "commit", "-q", "-a", "--amend", "--no-edit")
}

func TestAResumeLeavesAPersonsAmendOfANotedLayerEnd(t *testing.T) {
	skipShort(t)
	if os.Getenv(testkit.InterruptChild) != "" {
		cutShortResume(t, movingFixupLine, atContinueFrom("chore: gen"))
	}
	t.Parallel()
	resumeLeaves(t, func(wt string) { amendStepCommit(t, wt) })
}

func TestAResumeLeavesAPersonsCommitInPlaceOfAnInterruptedStepCommit(t *testing.T) {
	skipShort(t)
	if os.Getenv(testkit.InterruptChild) != "" {
		cutShortResume(t, movingFixupLine, onceCommitted())
	}
	t.Parallel()
	resumeLeaves(t, func(wt string) {
		gittest.Git(t, wt, "reset", "-q", "--hard", "HEAD^")
		testkit.WriteFile(t, wt, "mine.txt", "by hand\n")
		gittest.Git(t, wt, "add", "mine.txt")
		gittest.Git(t, wt, "commit", "-q", "-m", "feat: mine")
	})
}

func TestAResumeCutShortBetweenTheRecordsOfALayerEndDoesNotRunItAgain(t *testing.T) {
	skipShort(t)
	if os.Getenv(testkit.InterruptChild) != "" {
		cutShortResume(t, fixupLine, betweenTheRecords())
	}
	t.Parallel()
	human, _ := resumedAgain(t)
	wantLayerEndKept(t, human)
}

func TestAResumeCutShortAtALayerEndDoesNotRunItAgain(t *testing.T) {
	skipShort(t)
	if os.Getenv(testkit.InterruptChild) != "" {
		cutShortResume(t, fixupLine, atContinueFrom("chore: gen"))
	}
	t.Parallel()
	human, _ := resumedAgain(t)
	wantLayerEndKept(t, human)
}

func wantLayerEndKept(t *testing.T, human string) {
	t.Helper()
	if strings.Contains(human, "step "+stepRegenerate+" layer 1/2") {
		t.Errorf("the layer end ran again:\n%s", human)
	}
}

func TestAResumeCutShortAfterALayerEndKeepsWhatItDid(t *testing.T) {
	skipShort(t)
	if os.Getenv(testkit.InterruptChild) != "" {
		cutShortResume(t, fixupLine, atCheckOf("feat: c"))
	}
	t.Parallel()
	resumedAgain(t)
}

func TestAResumeCutShortAfterTheRebaseKeepsWhatTheLayerEndsDid(t *testing.T) {
	skipShort(t)
	if os.Getenv(testkit.InterruptChild) != "" {
		cutShortResume(t, fixupLine, afterTheRebase())
	}
	t.Parallel()
	settledAndStepped(t)
}

// With no fixup folded away, the line has one commit more than its picks.
func TestAResumeCutShortAfterARebaseThatFoldedNothingCountsTheStepsCommit(t *testing.T) {
	skipShort(t)
	if os.Getenv(testkit.InterruptChild) != "" {
		cutShortResume(t, noFixupLine, afterTheRebase())
	}
	t.Parallel()
	settledAndStepped(t)
}

// A later step's fold into a step's commit gives that commit a new id.
func TestAResumeCutShortAfterTheRebaseCountsAStepsCommitAFoldRewrote(t *testing.T) {
	skipShort(t)
	if os.Getenv(testkit.InterruptChild) != "" {
		point := afterTheRebase()
		point.after = "  - run: echo folded > a1.txt\n    each: layer\n    fold: owner\n    paths: [a1.txt, gen.txt]\n" + point.after
		cutShortResume(t, noFixupLine, point)
	}
	t.Parallel()
	settledAndStepped(t)
}

// Past the layer end, going back to it would lose the commits replayed since.
func TestAResumeSendsAPersonWhoReplacedALayerBelowToUndo(t *testing.T) {
	skipShort(t)
	if os.Getenv(testkit.InterruptChild) != "" {
		cutShortResume(t, movingFixupLine, atCheckOf("feat: c"))
	}
	t.Parallel()
	out, status := testkit.InterruptedChild(t)
	ctx, _ := interrupted(t, out, status)
	wt := lineWorktree(t, ctx)
	gittest.Git(t, wt, "reset", "-q", "--hard", "HEAD~1")
	amendStepCommit(t, wt)
	err := syncfix.SyncResume(ctx, "tmp/low", syncfix.ResumeOptions{VerbOptions: synccmdtest.NoAgents().VerbOptions}, &bytes.Buffer{})
	if err == nil || strings.Contains(err.Error(), "git reset") || !strings.Contains(err.Error(), "wt sync undo --force tmp/low") {
		t.Errorf("the resume answered %v; want the forced undo", err)
	}
}

// The tip a stack's run wrote down before its steps is its own, so undo needs no
// --force.
func TestUndoTakesBackAStackStoppedInItsSteps(t *testing.T) {
	skipShort(t)
	if os.Getenv(testkit.InterruptChild) != "" {
		cutShortResume(t, noFixupLine, afterTheRebase())
	}
	t.Parallel()
	out, status := testkit.InterruptedChild(t)
	ctx, _ := interrupted(t, out, status)
	wt := lineWorktree(t, ctx)
	gitDir, err := wtsync.GitDir(wt)
	if err != nil {
		t.Fatal(err)
	}
	st, ok, err := wtsync.ReadState(gitDir)
	if err != nil || !ok {
		t.Fatalf("no handover: %v", err)
	}
	var human bytes.Buffer
	if err := syncfix.SyncUndo(ctx, "tmp/low", syncfix.UndoOptions{VerbOptions: synccmdtest.NoAgents().VerbOptions}, &human); err != nil {
		t.Fatalf("undo: %v\n%s", err, human.String())
	}
	if tip := gittest.Git(t, wt, "rev-parse", st.Branch); tip != st.OldTip {
		t.Errorf("%s is at %s, want the old tip %s", st.Branch, tip, st.OldTip)
	}
	if held, err := wtsync.HasPlan(gitDir); err != nil || held {
		t.Errorf("the handover is still there: %v %v", held, err)
	}
	if o, err := wtsync.ReadOwed(ctx.Repo.MainRoot, st.Branch); err != nil || o == nil || o.Epoch != 1 {
		t.Errorf("owed %+v %v, want what the run of epoch 1 left owed before it", o, err)
	}
}

// Undo and the overview say of a finished rebase what resume would do.
func TestARebaseFinishedWithAStepsCommitIsNotSaidToHaveMoved(t *testing.T) {
	skipShort(t)
	if os.Getenv(testkit.InterruptChild) != "" {
		cutShortResume(t, noFixupLine, afterTheRebase())
	}
	t.Parallel()
	out, status := testkit.InterruptedChild(t)
	ctx, _ := interrupted(t, out, status)
	wt := lineWorktree(t, ctx)
	gitDir, err := wtsync.GitDir(wt)
	if err != nil {
		t.Fatal(err)
	}
	st, _, err := wtsync.ReadState(gitDir)
	if err != nil {
		t.Fatal(err)
	}
	// A stop whose rebase a person finished has none of what the run writes down
	// after its own.
	st.Settle, st.Format = nil, wtsync.StateFormat
	if err := wtsync.WriteState(gitDir, st); err != nil {
		t.Fatal(err)
	}
	if err := wtsync.WriteOwed(ctx.Repo.MainRoot, &wtsync.Owed{Branch: st.Branch}); err != nil {
		t.Fatal(err)
	}
	gittest.Git(t, wt, "update-ref", "-d", fmt.Sprintf("%s%s/%d", wtsync.ResultPrefix, st.Branch, st.Epoch))
	if way, err := wtsync.HandoverWay(wt, st); err != nil || !way.Finished || way.Moved {
		t.Errorf("the handover reads as %+v, %v; want finished", way, err)
	}
	undo := func() error {
		opts := syncfix.UndoOptions{VerbOptions: synccmdtest.NoAgents().VerbOptions}
		opts.Now = nil // an epoch of its own for the ref it keeps
		return syncfix.SyncUndo(ctx, "tmp/low", opts, &bytes.Buffer{})
	}
	if err := undo(); err == nil || !strings.Contains(err.Error(), "was finished by hand") {
		t.Errorf("undo does not say the rebase finished: %v", err)
	}
	// With no plan of its layers resume refuses the run, and undo takes it.
	rec, _, err := wtsync.ReadStackRecord(ctx.Repo.MainRoot, st.Epoch)
	if err != nil {
		t.Fatal(err)
	}
	rec.Plans = nil
	if err := wtsync.WriteStackRecord(ctx.Repo.MainRoot, rec); err != nil {
		t.Fatal(err)
	}
	if err := undo(); err != nil {
		t.Errorf("undo of a run with no plan: %v", err)
	}
}
