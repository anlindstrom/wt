package syncfix

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/anlindstrom/wt/internal/agents"
	"github.com/anlindstrom/wt/internal/commands/kit"
	"github.com/anlindstrom/wt/internal/commands/synccmd"
	"github.com/anlindstrom/wt/internal/commands/synccmd/synccmdtest"
	"github.com/anlindstrom/wt/internal/commands/syncrun"
	"github.com/anlindstrom/wt/internal/commands/testkit"
	"github.com/anlindstrom/wt/internal/git"
	"github.com/anlindstrom/wt/internal/gittest"
	"github.com/anlindstrom/wt/internal/wtsync"
)

// closingLine is a fold in place whose fixups the analysis cannot place: a
// per-layer step that may change t.txt, which every fixup of t.txt is then
// not analysed behind.
type closingLine struct {
	ctx      *kit.Context
	tmp, log string
	commit   map[string]string // a line commit's id by message, a repeated one as "<message> (2)"
	passWhen string            // a check written with it passes once this file exists
	t        *testing.T
}

// noopStep is the per-layer step that leaves the fixups of t.txt unanalysed
// and changes nothing.
const noopStep = "defer:\n  - run: \"true\"\n    paths: [t.txt]\n    commit: \"chore: gen\"\n    each: layer\n"

// newClosingLine is branch tmp/rev in its own worktree on trunk's tip, with
// layer low1 at the first step and each step as subject, file, content.
// declared is added to StackYAML; every $LOG in it is the file a check logs
// the commit it ran at to, and $PASS the file that lets a check pass.
func newClosingLine(t *testing.T, declared string, steps ...[3]string) *closingLine {
	t.Helper()
	dir := t.TempDir()
	l := &closingLine{t: t, log: filepath.Join(dir, "checked.log"), passWhen: filepath.Join(dir, "pass"), commit: map[string]string{}}
	declared = strings.NewReplacer("$LOG", l.log, "$PASS", l.passWhen).Replace(declared)
	l.ctx, _ = synccmdtest.OpenLine(t, func(main, wtDir string) {
		commit := func(msg, rel, content string) {
			gittest.WriteFile(t, filepath.Join(main, rel), content)
			gittest.Git(t, main, "add", "-A")
			gittest.Git(t, main, "commit", "-q", "--no-verify", "--date=2026-01-02T03:04:05Z", "-m", msg)
			key := msg
			for n := 2; l.commit[key] != ""; n++ {
				key = fmt.Sprintf("%s (%d)", msg, n)
			}
			l.commit[key] = testkit.GitOut(t, main, "rev-parse", "HEAD")
		}
		commit("base", ".wt-sync.yaml", synccmdtest.StackYAML+declared)
		gittest.Git(t, main, "checkout", "-q", "-b", "tmp/rev")
		for i, s := range steps {
			commit(s[0], s[1], s[2])
			if i == 0 {
				gittest.Git(t, main, "branch", "low1")
			}
		}
		gittest.Git(t, main, "checkout", "-q", "main")
		gittest.Git(t, main, "remote", "add", "origin", main)
		gittest.Git(t, main, "fetch", "-q", "origin")
		l.tmp = filepath.Join(wtDir, "tmp_rev")
		gittest.Git(t, main, "worktree", "add", "-q", l.tmp, "tmp/rev")
	})
	return l
}

// twoTargets is a line with a fixup of the layer's tip and one of a commit
// above it.
var twoTargets = [][3]string{
	{"feat: a", "a.txt", "a\n"},
	{"feat: b", "b.txt", "b\n"},
	{"fixup! feat: a", "t.txt", "one\n"},
	{"fixup! feat: b", "t.txt", "one\ntwo\n"},
}

// record is the stack record of the run the worktree is handed over by.
func (l *closingLine) record() *wtsync.StackRecord {
	l.t.Helper()
	gitDir, err := wtsync.GitDir(l.tmp)
	if err != nil {
		l.t.Fatal(err)
	}
	st, ok, err := wtsync.ReadState(gitDir)
	if err != nil || !ok {
		l.t.Fatalf("state %v %v", ok, err)
	}
	rec, ok, err := wtsync.ReadStackRecord(l.ctx.Repo.MainRoot, st.Epoch)
	if err != nil || !ok {
		l.t.Fatalf("record %v %v", ok, err)
	}
	return rec
}

func (l *closingLine) id(subject string) string { return git.ShortID(l.commit[subject], 7) }

func (l *closingLine) run(mode string, change func(*synccmd.RunOptions)) (string, error) {
	l.t.Helper()
	opts := runAt(700, &synccmd.StackOptions{Autosquash: true})
	opts.EachCommit = mode
	if change != nil {
		change(&opts)
	}
	_, human, err := synccmdtest.StackRun(l.t, l.ctx, "tmp/rev", opts)
	return human, err
}

func (l *closingLine) resume() (string, error) {
	l.t.Helper()
	opts := noResumeAgents()
	opts.Push = syncrun.PushNever
	var out bytes.Buffer
	err := SyncResume(l.ctx, "tmp/rev", opts, &out)
	return out.String(), err
}

// closingLines is every closing line printed, in order.
func closingLines(out string) []string {
	var got []string
	for _, line := range strings.Split(out, "\n") {
		rest, ok := strings.CutPrefix(line, "  ")
		id, said, cut := strings.Cut(rest, ": ")
		if ok && cut && len(id) == 7 && strings.Trim(id, "0123456789abcdef") == "" &&
			(strings.HasPrefix(said, "folded") || strings.HasPrefix(said, "still unverified")) {
			got = append(got, rest)
		}
	}
	return got
}

func wantClosing(t *testing.T, out string, want ...string) {
	t.Helper()
	got := closingLines(out)
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("closing lines:\n%s\nwant:\n%s\nthe output:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"), out)
	}
}

// checkedAt reports how many times a check logged that it ran at commit.
func (l *closingLine) checkedAt(rev string) int {
	l.t.Helper()
	id := testkit.GitOut(l.t, l.ctx.Repo.MainRoot, "rev-parse", rev)
	raw, err := os.ReadFile(l.log)
	if err != nil && !os.IsNotExist(err) {
		l.t.Fatal(err)
	}
	return strings.Count(string(raw), id)
}

// wantCheckedAt fails unless a check logged that it ran at rev, which a
// closing line claiming a pass there rests on.
func (l *closingLine) wantCheckedAt(rev string) {
	l.t.Helper()
	if l.checkedAt(rev) == 0 {
		l.t.Errorf("no check logged a run at %s, which a closing line says passed", rev)
	}
}

func (l *closingLine) short(rev string) string {
	l.t.Helper()
	return testkit.GitOut(l.t, l.ctx.Repo.MainRoot, "rev-parse", "--short=7", rev)
}

const loggedCheck = "each_commit:\n  - run: git rev-parse HEAD >> '$LOG'\n"

func skipClosing(t *testing.T) {
	t.Helper()
	if testing.Short() {
		t.Skip("integration: a fold over real repositories and worktrees")
	}
}

// Each fixup not analysed is closed with its target once the check ran there.
func TestAFinishedFoldClosesEachNotAnalysedFixup(t *testing.T) {
	t.Parallel()
	skipClosing(t)
	l := newClosingLine(t, noopStep+loggedCheck, twoTargets...)
	out, err := l.run("", nil)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	wantClosing(t, out,
		l.id("fixup! feat: a")+": folded at "+l.id("feat: a")+"; checks passed there",
		l.id("fixup! feat: b")+": folded at "+l.id("feat: b")+"; checks passed there")
	if l.checkedAt("tmp/rev~1") != 1 || l.checkedAt("tmp/rev") != 1 {
		t.Errorf("the check did not run at both targets:\n%s", out)
	}
}

// Fixups folded into one target are named with each other, and a target no
// check covers says so.
func TestAClosingLineNamesTheOtherFixupsAndATargetNoCheckCovers(t *testing.T) {
	t.Parallel()
	skipClosing(t)
	l := newClosingLine(t, noopStep+loggedCheck+"    paths: [b.txt]\n",
		[3]string{"feat: a", "a.txt", "a\n"},
		[3]string{"feat: b", "b.txt", "b\n"},
		[3]string{"fixup! feat: a", "t.txt", "one\n"},
		[3]string{"fixup! feat: b", "t.txt", "one\ntwo\n"},
		[3]string{"squash! feat: b", "t.txt", "one\ntwo\nthree\n"})
	out, err := l.run("", nil)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	b := l.id("feat: b")
	wantClosing(t, out,
		l.id("fixup! feat: a")+": folded at "+l.id("feat: a")+"; no check ran there",
		l.id("fixup! feat: b")+": folded at "+b+" with "+l.id("squash! feat: b")+"; checks passed there",
		l.id("squash! feat: b")+": folded at "+b+" with "+l.id("fixup! feat: b")+"; checks passed there")
	l.wantCheckedAt("tmp/rev")
}

// A run stopped at one target closes nothing, again where the resume stops at
// the next, and the resume that finishes closes both with the evidence from
// before the handovers.
func TestAStoppedFoldIsClosedByTheResumeThatFinishesIt(t *testing.T) {
	t.Parallel()
	skipClosing(t)
	check := "each_commit:\n  - run: |\n      git rev-parse HEAD >> '$LOG'\n" +
		"      if [ -e b.txt ]; then test -e '$PASS.b'; else test -e '$PASS.a'; fi\n"
	l := newClosingLine(t, noopStep+check, twoTargets...)
	out, err := l.run("", nil)
	if err == nil || !strings.Contains(err.Error(), "needs you") {
		t.Fatalf("run: err %v, want the check handed over\n%s", err, out)
	}
	unverified := func(failed string) []string {
		why := ": still unverified: the run stopped at a check that failed at " + failed + "; wt sync resume tmp/rev goes on"
		return []string{l.id("fixup! feat: a") + why, l.id("fixup! feat: b") + why}
	}
	atA := testkit.GitOut(t, l.tmp, "rev-parse", "HEAD")
	wantClosing(t, out, unverified(atA[:7])...)
	passedAtA := func(c wtsync.FoldCheck) bool { return c.At == atA && c.Result == wtsync.CheckPassed }
	if got := l.record().Replay.Checks; slices.ContainsFunc(got, passedAtA) {
		t.Fatalf("the record passes feat: a before any resume: %+v", got)
	}
	gittest.WriteFile(t, l.passWhen+".a", "")
	out, err = l.resume()
	if err == nil || !strings.Contains(err.Error(), "needs you") {
		t.Fatalf("resume: err %v, want the next check handed over\n%s", err, out)
	}
	atB := testkit.GitOut(t, l.tmp, "rev-parse", "HEAD")
	wantClosing(t, out, unverified(atB[:7])...)
	got := l.record().Replay.Checks
	if !slices.ContainsFunc(got, passedAtA) || !slices.ContainsFunc(got, func(c wtsync.FoldCheck) bool { return c.At == atB && c.Result == wtsync.CheckFailed }) {
		t.Errorf("the record after the second handover holds %+v, want the pass at %s and the failure at %s", got, atA, atB)
	}
	ran := l.checkedAt(atA)
	gittest.WriteFile(t, l.passWhen+".b", "")
	out, err = l.resume()
	if err != nil {
		t.Fatalf("resume: %v\n%s", err, out)
	}
	wantClosing(t, out,
		l.id("fixup! feat: a")+": folded at "+l.id("feat: a")+"; checks passed there",
		l.id("fixup! feat: b")+": folded at "+l.id("feat: b")+"; checks passed there")
	if got := l.checkedAt(atA); got != ran {
		t.Errorf("the finishing resume ran the check at feat: a again: %d runs, %d before it", got, ran)
	}
}

// Under tips a target below its layer's tip was not checked itself, and its
// line says where the check ran; under targets it was.
func TestAClosingLineSaysWhereTheCheckRan(t *testing.T) {
	t.Parallel()
	skipClosing(t)
	steps := [][3]string{
		{"feat: a", "a.txt", "a\n"},
		{"feat: b", "b.txt", "b\n"},
		{"feat: c", "c.txt", "c\n"},
		{"fixup! feat: a", "t.txt", "one\n"},
		{"fixup! feat: b", "t.txt", "one\ntwo\n"},
	}
	for _, mode := range []string{wtsync.EachTips, wtsync.EachTargets} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			l := newClosingLine(t, noopStep+loggedCheck, steps...)
			out, err := l.run(mode, nil)
			if err != nil {
				t.Fatalf("%v\n%s", err, out)
			}
			atB, ran := "checks passed there", 1
			if mode == wtsync.EachTips {
				atB, ran = "checks passed at the layer tip "+l.short("tmp/rev")+", not at the target", 0
			}
			l.wantCheckedAt("low1")
			l.wantCheckedAt("tmp/rev")
			wantClosing(t, out,
				l.id("fixup! feat: a")+": folded at "+l.id("feat: a")+"; checks passed there",
				l.id("fixup! feat: b")+": folded at "+l.id("feat: b")+"; "+atB)
			if got := l.checkedAt("tmp/rev~1"); got != ran {
				t.Errorf("the check ran %d times at the interior target, want %d", got, ran)
			}
		})
	}
}

// A target git drops as empty leaves its fixup in the commit below, which
// the line does not name as the target.
func TestAClosingLineDoesNotNameATargetGitEmptied(t *testing.T) {
	t.Parallel()
	skipClosing(t)
	l := newClosingLine(t, "defer:\n  - run: \"true\"\n    paths: [c.txt]\n    commit: \"chore: gen\"\n    each: layer\n"+loggedCheck,
		[3]string{"feat: a", "a.txt", "a\n"},
		[3]string{"feat: m", "m.txt", "m\n"},
		[3]string{"feat: x", "x.txt", "x\n"},
		[3]string{"fixup! feat: x", "c.txt", "c\n"})
	// Trunk gains x's change in a commit of its own, so git empties x when the
	// line is replayed onto it.
	main := l.ctx.Repo.MainRoot
	gittest.WriteFile(t, filepath.Join(main, "x.txt"), "x\n")
	gittest.WriteFile(t, filepath.Join(main, "y.txt"), "y\n")
	gittest.Git(t, main, "add", "-A")
	gittest.Git(t, main, "commit", "-q", "--no-verify", "-m", "trunk: x")
	gittest.Git(t, main, "fetch", "-q", "origin")
	out, err := l.run("", func(o *synccmd.RunOptions) { o.Onto = "origin/main" })
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	wantClosing(t, out, l.id("fixup! feat: x")+": folded; where it landed is not certain")
}

// A held layer takes away only the evidence of the targets on it.
func TestAHeldLayerLeavesTheOtherTargetsClosed(t *testing.T) {
	t.Parallel()
	skipClosing(t)
	l := newClosingLine(t, noopStep+loggedCheck, twoTargets...)
	low := filepath.Join(t.TempDir(), "low1")
	gittest.Git(t, l.ctx.Repo.MainRoot, "worktree", "add", "-q", low, "low1")
	gittest.WriteFile(t, filepath.Join(low, "a.txt"), "dirty\n")
	out, err := l.run("", nil)
	if err == nil || !strings.Contains(err.Error(), "1 layer held") {
		t.Fatalf("err %v, want low1 held\n%s", err, out)
	}
	got := closingLines(out)
	if len(got) != 2 ||
		!strings.HasPrefix(got[0], l.id("fixup! feat: a")+": still unverified: layer low1, which holds "+l.id("feat: a")+", is held: ") ||
		got[1] != l.id("fixup! feat: b")+": folded at "+l.id("feat: b")+"; checks passed there" {
		t.Errorf("closing lines %q\n%s", got, out)
	}
}

// A step folded into a target recommits it: what was checked before is not
// said of the new commit.
func TestAClosingLineClaimsNoPassAtATargetAStepRecommits(t *testing.T) {
	t.Parallel()
	skipClosing(t)
	step := "defer:\n  - run: cat t.txt > gen.txt 2>/dev/null || true\n    paths: [t.txt, gen.txt]\n    fold: owner\n    each: layer\n"
	onA := "each_commit:\n  - run: git rev-parse HEAD >> '$LOG'\n    paths: [a.txt]\n"
	onGen := "  - run: git rev-parse HEAD >> '$LOG' && true\n    paths: [gen.txt]\n"
	for name, c := range map[string]struct{ declared, atA, atB string }{
		"not rechecked": {onA, "folded at %s; no check ran there", "folded at %s; no check ran there"},
		"rechecked":     {loggedCheck, "folded at %s; checks passed there", "folded at %s; checks passed there"},
		"one of two rechecked": {onA + onGen,
			"still unverified: check %q was not run again there: a step recommitted the commit after it passed",
			"folded at %s; checks passed there"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			l := newClosingLine(t, step+c.declared, twoTargets...)
			out, err := l.run("", nil)
			if err != nil {
				t.Fatalf("%v\n%s", err, out)
			}
			if got := testkit.GitOut(t, l.ctx.Repo.MainRoot, "show", "low1:gen.txt"); got != "one" {
				t.Fatalf("the step folded nothing into feat: a: %q\n%s", got, out)
			}
			fill := func(said, subject string) string {
				if strings.Contains(said, "%q") {
					return fmt.Sprintf(said, "git rev-parse HEAD >> '"+l.log+"'")
				}
				return fmt.Sprintf(said, l.id(subject))
			}
			wantClosing(t, out,
				l.id("fixup! feat: a")+": "+fill(c.atA, "feat: a"),
				l.id("fixup! feat: b")+": "+fill(c.atB, "feat: b"))
			for rev, said := range map[string]string{"low1": c.atA, "tmp/rev": c.atB} {
				if strings.Contains(said, "checks passed") {
					l.wantCheckedAt(rev)
				}
			}
		})
	}
}

// A check first called for by what a step folded in ran at the layer's tip,
// which covers the targets below it.
func TestAClosingLineSeesTheTipCheckOfAStepsOutput(t *testing.T) {
	t.Parallel()
	skipClosing(t)
	step := "defer:\n  - run: cat t.txt > gen.txt 2>/dev/null || true\n    paths: [t.txt, gen.txt]\n    fold: owner\n    each: layer\n"
	l := newClosingLine(t, step+loggedCheck+"    paths: [gen.txt]\n",
		[3]string{"feat: a", "a.txt", "a\n"},
		[3]string{"feat: b", "b.txt", "b\n"},
		[3]string{"feat: c", "c.txt", "c\n"},
		[3]string{"fixup! feat: b", "t.txt", "one\n"})
	out, err := l.run(wtsync.EachTips, nil)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	wantClosing(t, out, l.id("fixup! feat: b")+": folded at "+l.id("feat: b")+
		"; checks passed at the layer tip "+l.short("tmp/rev")+", not at the target")
	l.wantCheckedAt("tmp/rev")
}

// A repair added above a layer tip whose check failed is the tip the layer is
// judged at, and the one named.
func TestAClosingLineNamesTheRepairedLayerTip(t *testing.T) {
	t.Parallel()
	skipClosing(t)
	check := "each_commit:\n  - run: |\n      git rev-parse HEAD >> '$LOG'\n      test ! -e c.txt || git log -1 --format=%s | grep -q repair\n"
	l := newClosingLine(t, noopStep+check,
		[3]string{"feat: a", "a.txt", "a\n"},
		[3]string{"feat: b", "b.txt", "b\n"},
		[3]string{"feat: c", "c.txt", "c\n"},
		[3]string{"fixup! feat: b", "t.txt", "one\n"})
	if out, err := l.run(wtsync.EachTips, nil); err == nil || !strings.Contains(err.Error(), "needs you") {
		t.Fatalf("run: err %v, want the tip's check handed over\n%s", err, out)
	}
	gittest.Git(t, l.tmp, "commit", "-q", "--no-verify", "--allow-empty", "-m", "fix: repair")
	out, err := l.resume()
	if err != nil {
		t.Fatalf("resume: %v\n%s", err, out)
	}
	wantClosing(t, out, l.id("fixup! feat: b")+": folded at "+l.id("feat: b")+
		"; checks passed at the layer tip "+l.short("tmp/rev")+", not at the target")
	l.wantCheckedAt("tmp/rev")
}

// Two declarations of one command are two checks: the one that passes does
// not stand for the one owed.
func TestAnOwedCheckIsNotErasedByAnotherOfTheSameCommand(t *testing.T) {
	t.Parallel()
	skipClosing(t)
	both := loggedCheck + "    needs: [docker]\n  - run: git rev-parse HEAD >> '$LOG'\n"
	l := newClosingLine(t, noopStep+both, twoTargets...)
	out, _ := l.run("", func(o *synccmd.RunOptions) { o.Probes, o.AllowOwed = synccmdtest.DockerDown().Probes(), true })
	got := closingLines(out)
	owed := `: still unverified: check "git rev-parse HEAD >> '` + l.log + `'" is owed there: `
	if len(got) != 2 || !strings.Contains(got[0], owed) || !strings.Contains(got[1], owed) {
		t.Errorf("closing lines %q, want both owed\n%s", got, out)
	}
}

// A target git empties is not found again in a commit an amend! gave its
// subject, though the two share author and date.
func TestAClosingLineDoesNotTakeAnAmendedCommitForAnEmptiedTarget(t *testing.T) {
	t.Parallel()
	skipClosing(t)
	l := newClosingLine(t, "defer:\n  - run: \"true\"\n    paths: [c.txt]\n    commit: \"chore: gen\"\n    each: layer\n"+loggedCheck,
		[3]string{"feat: a", "a.txt", "a\n"},
		[3]string{"feat: m", "m.txt", "m\n"},
		[3]string{"feat: x", "x.txt", "x\n"},
		[3]string{"feat: y", "y.txt", "y\n"},
		[3]string{"amend! feat: y\n\nfeat: x", "y.txt", "y2\n"},
		[3]string{"fixup! feat: x", "c.txt", "c\n"})
	main := l.ctx.Repo.MainRoot
	gittest.WriteFile(t, filepath.Join(main, "x.txt"), "x\n")
	gittest.WriteFile(t, filepath.Join(main, "z.txt"), "z\n")
	gittest.Git(t, main, "add", "-A")
	gittest.Git(t, main, "commit", "-q", "--no-verify", "-m", "trunk: x")
	gittest.Git(t, main, "fetch", "-q", "origin")
	out, err := l.run("", func(o *synccmd.RunOptions) { o.Onto = "origin/main" })
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	want := l.id("fixup! feat: x") + ": folded; where it landed is not certain"
	if got := closingLines(out); !slices.Contains(got, want) {
		t.Errorf("closing lines %q lack %q\n%s", got, want, out)
	}
}

// A run refused because a fixup names another commit by the lock closes the
// fixups it noted as unverified, and moves nothing.
func TestAFixupThatNamesAnotherCommitByTheLockRefusesTheRun(t *testing.T) {
	t.Parallel()
	skipClosing(t)
	l := newClosingLine(t, noopStep+loggedCheck,
		[3]string{"feat: a", "a.txt", "a\n"},
		[3]string{"feat: b", "b.txt", "b\n"},
		[3]string{"fixup! mark", "t.txt", "one\n"},
		[3]string{"fixup! feat: a", "t.txt", "one\ntwo\n"})
	main := l.ctx.Repo.MainRoot
	gittest.Git(t, main, "tag", "mark", l.commit["feat: b"])
	tips := func() string {
		return testkit.GitOut(t, main, "for-each-ref", "--format=%(refname) %(objectname)", "refs/heads")
	}
	before := tips()
	out, err := l.run("", func(o *synccmd.RunOptions) {
		o.Agents = []agents.Agent{{Name: "s", Cwd: l.tmp, Status: "idle"}}
		o.Confirm = func([]string) bool {
			gittest.Git(t, main, "tag", "-f", "mark", l.commit["feat: a"])
			return true
		}
	})
	if err == nil {
		t.Fatalf("run: want it refused\n%s", out)
	}
	want := "was analysed naming " + git.ShortID(l.commit["feat: b"], 7) + " and now names " + git.ShortID(l.commit["feat: a"], 7)
	if !strings.Contains(out, want) {
		t.Errorf("the refusal lacks %q:\n%s", want, out)
	}
	if got := tips(); got != before {
		t.Errorf("branches moved:\n%s\nwere\n%s", got, before)
	}
	gitDir, err := wtsync.GitDir(l.tmp)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok, err := wtsync.ReadState(gitDir); err != nil || ok {
		t.Errorf("handover %v %v, want none", ok, err)
	}
	if left, err := filepath.Glob(filepath.Join(main, ".git", "wt-sync-stack", "*.json")); err != nil || len(left) > 0 {
		t.Errorf("stack records left %v %v", left, err)
	}
	why := ": still unverified: the run was refused: tmp/rev: " + l.id("fixup! mark") + ` "fixup! mark" ` + want +
		"; nothing is rebased: run the look again: wt sync tmp/rev --stack --autosquash"
	wantClosing(t, out, l.id("fixup! mark")+why, l.id("fixup! feat: a")+why)
}

// unwritable is shell that makes every later write of a stack record fail,
// whoever runs the test: a directory sits where its temporary file goes.
const unwritable = `for f in "$(git rev-parse --path-format=absolute --git-common-dir)"/wt-sync-stack/*.json; do mkdir -p "$f.tmp"; done`

func (l *closingLine) writable() {
	l.t.Helper()
	dirs, err := filepath.Glob(filepath.Join(l.ctx.Repo.MainRoot, ".git", "wt-sync-stack", "*.json.tmp"))
	if err != nil || len(dirs) == 0 {
		l.t.Fatalf("no write was made to fail: %v %v", dirs, err)
	}
	for _, d := range dirs {
		if err := os.Remove(d); err != nil {
			l.t.Fatal(err)
		}
	}
	if err := os.Remove(l.passWhen + ".unwritable"); err != nil {
		l.t.Fatal(err)
	}
}

// A resume that cannot save what a check came to goes no further.
func TestAResumeThatCannotRecordACheckStops(t *testing.T) {
	t.Parallel()
	skipClosing(t)
	check := "each_commit:\n  - run: |\n" +
		"      if [ -e '$PASS.unwritable' ]; then " + unwritable + "; fi\n" +
		"      test ! -e b.txt || test -e '$PASS'\n"
	l := newClosingLine(t, noopStep+check, twoTargets...)
	if out, err := l.run("", nil); err == nil {
		t.Fatalf("run: want the check handed over\n%s", out)
	}
	gittest.WriteFile(t, l.passWhen, "")
	gittest.WriteFile(t, l.passWhen+".unwritable", "")
	out, err := l.resume()
	if err == nil || !strings.Contains(err.Error(), "the record of the checks could not be saved") {
		t.Fatalf("resume: err %v, want it stopped at the record\n%s", err, out)
	}
	if busy, err := wtsync.RebaseInProgress(l.tmp); err != nil || !busy {
		t.Errorf("the rebase went on: %v %v\n%s", busy, err, out)
	}
	why := ": still unverified: the resume did not finish the run"
	wantClosing(t, out, l.id("fixup! feat: a")+why, l.id("fixup! feat: b")+why)
	l.writable()
	out, err = l.resume()
	if err != nil {
		t.Fatalf("resume: %v\n%s", err, out)
	}
	wantClosing(t, out,
		l.id("fixup! feat: a")+": folded at "+l.id("feat: a")+"; checks passed there",
		l.id("fixup! feat: b")+": folded at "+l.id("feat: b")+"; checks passed there")
}

// A step's rewrite whose checks cannot be saved is taken back, so the next
// resume makes it, and checks it, again.
func TestAStepsRewriteThatCannotBeRecordedIsMadeAgain(t *testing.T) {
	t.Parallel()
	skipClosing(t)
	step := "defer:\n  - run: |\n      cat t.txt > gen.txt 2>/dev/null || true\n" +
		"      if [ -e '$PASS.unwritable' ]; then " + unwritable + "; fi\n" +
		"    paths: [t.txt, gen.txt]\n    fold: owner\n    each: layer\n"
	check := "each_commit:\n  - run: |\n      git rev-parse HEAD >> '$LOG'\n      test ! -e b.txt || test -e '$PASS'\n"
	l := newClosingLine(t, step+check,
		[3]string{"feat: a", "a.txt", "a\n"},
		[3]string{"feat: b", "b.txt", "b\n"},
		[3]string{"feat: c", "c.txt", "c\n"},
		[3]string{"fixup! feat: b", "t.txt", "one\n"})
	if out, err := l.run("", nil); err == nil {
		t.Fatalf("run: want the check handed over\n%s", out)
	}
	gittest.WriteFile(t, l.passWhen, "")
	gittest.WriteFile(t, l.passWhen+".unwritable", "")
	if out, err := l.resume(); err == nil || !strings.Contains(err.Error(), "the record of the checks could not be saved") {
		t.Fatalf("resume: err %v, want it stopped at the record\n%s", err, out)
	}
	l.writable()
	out, err := l.resume()
	if err != nil {
		t.Fatalf("resume: %v\n%s", err, out)
	}
	wantClosing(t, out, l.id("fixup! feat: b")+": folded at "+l.id("feat: b")+"; checks passed there")
	l.wantCheckedAt("tmp/rev~1")
}

// A run that closes no fixup hands over a second time as it did, whatever
// becomes of its record.
func TestAStackWithNothingToCloseHandsOverAgainWithoutItsRecord(t *testing.T) {
	t.Parallel()
	skipClosing(t)
	l := newClosingLine(t, "",
		[3]string{"feat: a", "a.txt", "a\n"},
		[3]string{"feat: b", "x.txt", "b\n"},
		[3]string{"feat: c", "y.txt", "c\n"})
	main := l.ctx.Repo.MainRoot
	gittest.WriteFile(t, filepath.Join(main, "x.txt"), "trunk\n")
	gittest.WriteFile(t, filepath.Join(main, "y.txt"), "trunk\n")
	gittest.Git(t, main, "add", "-A")
	gittest.Git(t, main, "commit", "-q", "--no-verify", "-m", "trunk: x and y")
	gittest.Git(t, main, "fetch", "-q", "origin")
	if out, err := l.run("", func(o *synccmd.RunOptions) { o.Onto = "origin/main" }); err == nil || !strings.Contains(err.Error(), "needs you") {
		t.Fatalf("run: err %v, want x.txt handed over\n%s", err, out)
	}
	gittest.WriteFile(t, filepath.Join(l.tmp, "x.txt"), "both\n")
	gittest.Git(t, l.tmp, "add", "x.txt")
	records, err := filepath.Glob(filepath.Join(main, ".git", "wt-sync-stack", "*.json"))
	if err != nil || len(records) != 1 {
		t.Fatalf("records %v %v", records, err)
	}
	if err := os.Mkdir(records[0]+".tmp", 0o755); err != nil {
		t.Fatal(err)
	}
	out, err := l.resume()
	if err == nil || !strings.Contains(err.Error(), "needs you") {
		t.Fatalf("resume: err %v, want y.txt handed over\n%s", err, out)
	}
	wantClosing(t, out)
}

// An amend! of a target git empties gives its subject to the commit below,
// which is not taken for it.
func TestAClosingLineDoesNotTakeThePredecessorForAnEmptiedTarget(t *testing.T) {
	t.Parallel()
	skipClosing(t)
	l := newClosingLine(t, "defer:\n  - run: \"true\"\n    paths: [c.txt]\n    commit: \"chore: gen\"\n    each: layer\n"+loggedCheck,
		[3]string{"feat: a", "a.txt", "a\n"},
		[3]string{"feat: m", "m.txt", "m\n"},
		[3]string{"feat: x", "x.txt", "x\n"},
		[3]string{"amend! feat: x\n\nfeat: x, again", "n.txt", "n\n"},
		[3]string{"fixup! feat: x", "c.txt", "c\n"})
	main := l.ctx.Repo.MainRoot
	gittest.WriteFile(t, filepath.Join(main, "x.txt"), "x\n")
	gittest.WriteFile(t, filepath.Join(main, "z.txt"), "z\n")
	gittest.Git(t, main, "add", "-A")
	gittest.Git(t, main, "commit", "-q", "--no-verify", "-m", "trunk: x")
	gittest.Git(t, main, "fetch", "-q", "origin")
	out, err := l.run("", func(o *synccmd.RunOptions) { o.Onto = "origin/main" })
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if got := testkit.GitOut(t, main, "log", "-1", "--format=%s", "tmp/rev"); got != "feat: x, again" {
		t.Fatalf("the commit below took no subject: %q\n%s", got, out)
	}
	want := l.id("fixup! feat: x") + ": folded; where it landed is not certain"
	if got := closingLines(out); !slices.Contains(got, want) {
		t.Errorf("closing lines %q lack %q\n%s", got, want, out)
	}
}

// A command put between a target's pick and its fixup, which git then folds
// into what the command left, leaves the destination uncertain.
func TestAClosingLineDoesNotNameATargetACommandWasPutBehind(t *testing.T) {
	t.Parallel()
	skipClosing(t)
	check := "each_commit:\n  - run: test ! -e a.txt || test -e b.txt || test -e '$PASS'\n"
	l := newClosingLine(t, noopStep+check, twoTargets...)
	if out, err := l.run("", nil); err == nil {
		t.Fatalf("run: want the check handed over\n%s", out)
	}
	gitDir, err := wtsync.GitDir(l.tmp)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(gitDir, "rebase-merge", "git-rebase-todo")
	todo, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var edited []string
	for _, line := range strings.Split(string(todo), "\n") {
		edited = append(edited, line)
		if f := strings.Fields(line); len(f) > 1 && f[0] == "pick" && strings.HasPrefix(l.commit["feat: b"], f[1]) {
			edited = append(edited, "exec git commit -q --allow-empty --no-verify -m 'feat: between'")
		}
	}
	gittest.WriteFile(t, path, strings.Join(edited, "\n"))
	gittest.WriteFile(t, l.passWhen, "")
	out, err := l.resume()
	if got := testkit.GitOut(t, l.tmp, "log", "--format=%s", "-2", "HEAD"); got != "feat: between\nfeat: b" {
		t.Fatalf("the command did not run behind feat: b: %q %v\n%s", got, err, out)
	}
	want := l.id("fixup! feat: b") + ": folded; where it landed is not certain"
	if got := closingLines(out); !slices.Contains(got, want) {
		t.Errorf("closing lines %q lack %q: %v\n%s", got, want, err, out)
	}
}

// A commit made by hand at a fixup's stop takes what the fixup brings, so its
// target is not named.
func TestAClosingLineDoesNotNameATargetACommitWasMadeBehind(t *testing.T) {
	t.Parallel()
	skipClosing(t)
	l := newClosingLine(t, "",
		[3]string{"feat: a", "a.txt", "a\n"},
		[3]string{"feat: m", "m.txt", "m\n"},
		[3]string{"feat: b", "t.txt", "one\n"},
		[3]string{"fixup! feat: m", "t.txt", "one\ntwo\n"})
	if out, err := l.run("", nil); err == nil || !strings.Contains(err.Error(), "needs you") {
		t.Fatalf("run: err %v, want the fixup handed over\n%s", err, out)
	}
	resolve := func() {
		gittest.WriteFile(t, filepath.Join(l.tmp, "t.txt"), "one\ntwo\n")
		gittest.Git(t, l.tmp, "add", "t.txt")
	}
	resolve()
	gittest.Git(t, l.tmp, "commit", "-q", "--no-verify", "-m", "mine")
	out, err := l.resume()
	if err != nil && strings.Contains(err.Error(), "needs you") {
		resolve()
		out, err = l.resume()
	}
	if err != nil {
		t.Fatalf("resume: %v\n%s", err, out)
	}
	wantClosing(t, out, l.id("fixup! feat: m")+": folded; where it landed is not certain")
}

// A failure at a commit a step then recommits is said of the commit it ran
// at, and the new one is unverified.
func TestAClosingLineKeepsWhereAnEarlierCheckFailed(t *testing.T) {
	t.Parallel()
	skipClosing(t)
	step := "defer:\n  - run: cat t.txt > gen.txt 2>/dev/null || true\n    paths: [t.txt, gen.txt]\n    fold: owner\n    each: layer\n"
	check := "each_commit:\n  - run: test ! -e c.txt || git log -1 --format=%s | grep -q repair\n"
	l := newClosingLine(t, step+check,
		[3]string{"feat: a", "a.txt", "a\n"},
		[3]string{"feat: b", "b.txt", "b\n"},
		[3]string{"feat: c", "c.txt", "c\n"},
		[3]string{"fixup! feat: c", "t.txt", "one\n"})
	if out, err := l.run(wtsync.EachTips, nil); err == nil || !strings.Contains(err.Error(), "needs you") {
		t.Fatalf("run: err %v, want the tip's check handed over\n%s", err, out)
	}
	failed := testkit.GitOut(t, l.tmp, "rev-parse", "--short=7", "HEAD")
	gittest.Git(t, l.tmp, "commit", "-q", "--no-verify", "--allow-empty", "-m", "fix: repair")
	out, err := l.resume()
	if err != nil {
		t.Fatalf("resume: %v\n%s", err, out)
	}
	wantClosing(t, out, l.id("fixup! feat: c")+`: still unverified: check "test ! -e c.txt || git log -1 --format=%s | grep -q repair" failed at `+
		failed+" before a step recommitted the commit, and was not run again there")
}

// --alone moves no layer, and a lower layer's checked tip still counts.
func TestAClosingLineSeesALowerLayersTipUnderAlone(t *testing.T) {
	t.Parallel()
	skipClosing(t)
	l := newClosingLine(t, noopStep+loggedCheck,
		[3]string{"feat: a", "a.txt", "a\n"},
		[3]string{"feat: b", "b.txt", "b\n"},
		[3]string{"feat: c", "c.txt", "c\n"},
		[3]string{"fixup! feat: a", "t.txt", "one\n"})
	gittest.Git(t, l.ctx.Repo.MainRoot, "branch", "-f", "low1", l.commit["feat: b"])
	out, err := l.run(wtsync.EachTips, func(o *synccmd.RunOptions) { o.Alone = true })
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	wantClosing(t, out, l.id("fixup! feat: a")+": folded at "+l.id("feat: a")+
		"; checks passed at the layer tip "+l.short("tmp/rev~1")+", not at the target")
	l.wantCheckedAt("tmp/rev~1")
}

// Under targets a target no check covers is not closed with the tip's.
func TestAClosingLineUnderTargetsTakesNoTipCheck(t *testing.T) {
	t.Parallel()
	skipClosing(t)
	l := newClosingLine(t, noopStep+loggedCheck+"    paths: [c.txt]\n",
		[3]string{"feat: a", "a.txt", "a\n"},
		[3]string{"feat: b", "b.txt", "b\n"},
		[3]string{"feat: c", "c.txt", "c\n"},
		[3]string{"fixup! feat: b", "t.txt", "one\n"})
	out, err := l.run(wtsync.EachTargets, nil)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	l.wantCheckedAt("tmp/rev")
	wantClosing(t, out, l.id("fixup! feat: b")+": folded at "+l.id("feat: b")+"; no check ran there")
}

// A run refused after its analysis says its fixups are still unverified.
func TestARefusedFoldLeavesItsFixupsUnverified(t *testing.T) {
	t.Parallel()
	skipClosing(t)
	l := newClosingLine(t, noopStep+loggedCheck, twoTargets...)
	out, err := l.run("", func(o *synccmd.RunOptions) {
		o.Hooks.BeforeRebase = func() { gittest.Git(t, l.ctx.Repo.MainRoot, "branch", "-f", "low1", "main") }
	})
	if err == nil {
		t.Fatalf("want the run refused\n%s", out)
	}
	got := closingLines(out)
	if len(got) != 2 || !strings.Contains(got[0], ": still unverified: the run was refused: ") || !strings.Contains(got[1], ": still unverified: the run was refused: ") {
		t.Errorf("closing lines %q\n%s", got, out)
	}
}
