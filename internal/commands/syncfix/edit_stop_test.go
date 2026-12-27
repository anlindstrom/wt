package syncfix

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/anlindstrom/wt/internal/commands/kit"
	"github.com/anlindstrom/wt/internal/commands/synccmd"
	"github.com/anlindstrom/wt/internal/commands/synccmd/synccmdtest"
	"github.com/anlindstrom/wt/internal/commands/syncrun"
	"github.com/anlindstrom/wt/internal/commands/testkit"
	"github.com/anlindstrom/wt/internal/gittest"
	"github.com/anlindstrom/wt/internal/wtsync"
)

// editCase is anlindstrom/wt#130: a stack held on one line, a defect in a
// low commit A, a commit B two layers up that already fixes it, and an
// each_commit step that logs every commit it checks. The line's worktree
// has an untracked file and the repository a stash entry, which nothing may
// touch.
type editCase struct {
	ctx      *kit.Context
	s        *gittest.EditLine
	main     string
	tmp      string
	gitDir   string
	logPath  string
	branches []string
	// What the run must leave exactly as it was, or put back.
	tips    map[string]string
	stash   string
	tree    string
	status  string
	commits []string // the line's commits from its base, oldest first
}

// logStep is the each_commit step the cases declare by default: it logs
// the subject of every commit it checks to %LOG%.
const logStep = "each_commit:\n  - run: git log -1 --format=%s >> '%LOG%'\n"

func newEditCase(t *testing.T, emptied bool) *editCase {
	t.Helper()
	return newEditCaseWith(t, emptied, logStep)
}

// newEditCaseWith declares steps on trunk after conflicts: [], with %LOG%
// the path of the check log; "" declares no step at all.
func newEditCaseWith(t *testing.T, emptied bool, steps string) *editCase {
	t.Helper()
	logPath := filepath.Join(t.TempDir(), "checks.log")
	yaml := "conflicts: []\n" + strings.ReplaceAll(steps, "%LOG%", logPath)
	var s *gittest.EditLine
	ctx, main := synccmdtest.OpenLine(t, func(main, wtDir string) { s = gittest.NewEditLine(t, main, wtDir, yaml, emptied) })
	testkit.WriteFile(t, s.Path, "untracked.txt", "mine\n")
	testkit.WriteFile(t, main, "readme.txt", "stashed work\n")
	testkit.GitIn(t, main, "stash", "push", "-q", "-m", "keep")
	gitDir, err := wtsync.GitDir(s.Path)
	if err != nil {
		t.Fatal(err)
	}
	c := &editCase{ctx: ctx, s: s, main: main, tmp: s.Path, gitDir: gitDir, logPath: logPath,
		branches: append([]string{gittest.EditTmp}, s.Layers...), tips: map[string]string{}}
	for _, b := range c.branches {
		c.tips[b] = testkit.GitOut(t, main, "rev-parse", b)
	}
	c.stash = testkit.GitOut(t, main, "stash", "list", "--format=%H %gs")
	c.tree = testkit.GitOut(t, s.Path, "rev-parse", "HEAD^{tree}")
	c.status = testkit.GitOut(t, s.Path, "status", "--porcelain", "--untracked-files=all")
	c.commits = strings.Fields(testkit.GitOut(t, main, "rev-list", "--reverse", s.Base+".."+gittest.EditTmp))
	return c
}

// run starts wt sync rebase tmp/edit --stack --edit <rev>.
func (c *editCase) run(t *testing.T, rev string) (syncrun.RunResult, string, error) {
	t.Helper()
	opts := synccmdtest.NoAgents()
	opts.Stack = &synccmd.StackOptions{Edit: rev}
	return synccmdtest.StackRun(t, c.ctx, gittest.EditTmp, opts)
}

func (c *editCase) resume(t *testing.T) (syncrun.RunResult, string, error) {
	t.Helper()
	var out, human bytes.Buffer
	opts := noResumeAgents()
	opts.Push = syncrun.PushNever
	opts.Journal = syncrun.NewSyncRunJournal(&out, "sync resume")
	err := SyncResume(c.ctx, gittest.EditTmp, opts, &human)
	return synccmdtest.DecodeSyncRun(t, out.Bytes()), human.String(), err
}

func (c *editCase) undo(t *testing.T) string {
	t.Helper()
	var out bytes.Buffer
	if err := SyncUndo(c.ctx, gittest.EditTmp, noAgentsUndo(), &out); err != nil {
		t.Fatalf("undo: %v\n%s", err, out.String())
	}
	return out.String()
}

func (c *editCase) state(t *testing.T) wtsync.State {
	t.Helper()
	st, ok, err := wtsync.ReadState(c.gitDir)
	if err != nil || !ok {
		t.Fatalf("state: ok %v err %v", ok, err)
	}
	return st
}

// amendA amends A, at the edit stop, with lib.txt fixed and extra files.
func (c *editCase) amendA(t *testing.T, extra map[string]string) string {
	t.Helper()
	testkit.WriteFile(t, c.tmp, "lib.txt", "value = 2\nname = old\n")
	for f, content := range extra {
		testkit.WriteFile(t, c.tmp, f, content)
	}
	testkit.GitIn(t, c.tmp, "add", "-A", "--", ".", ":!untracked.txt")
	testkit.GitIn(t, c.tmp, "commit", "-q", "--amend", "--no-edit", "--no-verify")
	return testkit.GitOut(t, c.tmp, "rev-parse", "HEAD")
}

// back checks that every branch, the stash, the line's tree, its status and
// the untracked file are exactly as the fixture left them, and that no
// rebase, handover or marker is left.
func (c *editCase) back(t *testing.T) {
	t.Helper()
	for _, b := range c.branches {
		if got := testkit.GitOut(t, c.main, "rev-parse", b); got != c.tips[b] {
			t.Errorf("%s is at %s, want %s", b, got, c.tips[b])
		}
	}
	if got := testkit.GitOut(t, c.main, "stash", "list", "--format=%H %gs"); got != c.stash {
		t.Errorf("stash %q, want %q", got, c.stash)
	}
	if got := testkit.GitOut(t, c.tmp, "rev-parse", "HEAD^{tree}"); got != c.tree {
		t.Errorf("tree %s, want %s", got, c.tree)
	}
	if got := testkit.GitOut(t, c.tmp, "status", "--porcelain", "--untracked-files=all"); got != c.status {
		t.Errorf("status %q, want %q", got, c.status)
	}
	if b, err := os.ReadFile(filepath.Join(c.tmp, "untracked.txt")); err != nil || string(b) != "mine\n" {
		t.Errorf("untracked.txt: %q %v", b, err)
	}
	if busy, _ := wtsync.RebaseInProgress(c.tmp); busy {
		t.Error("a rebase is still in progress")
	}
	if _, ok, _ := wtsync.ReadState(c.gitDir); ok {
		t.Error("the handover is still there")
	}
	if refs := testkit.GitOut(t, c.main, "for-each-ref", wtsync.StackMapPrefix); refs != "" {
		t.Errorf("markers left: %s", refs)
	}
}

// keptRef is the ref a line of out says a commit is kept under, and the
// commit it names there.
func keptRef(t *testing.T, out string) (ref, short string) {
	t.Helper()
	m := regexp.MustCompile(`([0-9a-f]{7}) kept under (refs/\S+?),`).FindStringSubmatch(out)
	if m == nil {
		t.Fatalf("nothing is said to be kept:\n%s", out)
	}
	return m[2], m[1]
}

// lineOf is the subjects and patch ids of base..tip, oldest first.
func lineOf(t *testing.T, dir, base, tip string) (subjects, patches []string) {
	t.Helper()
	for _, sha := range strings.Fields(testkit.GitOut(t, dir, "rev-list", "--reverse", base+".."+tip)) {
		subjects = append(subjects, testkit.GitOut(t, dir, "log", "-1", "--format=%s", sha))
		patches = append(patches, patchID(t, dir, sha))
	}
	return subjects, patches
}

func patchID(t *testing.T, dir, sha string) string {
	t.Helper()
	cmd := exec.Command("sh", "-c", "git diff-tree -p --no-color "+sha+" | git patch-id --stable")
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	id, _, _ := strings.Cut(string(out), " ")
	return id
}

// The case end to end: the run stops at A for a person, who amends the fix
// into it; the resume meets B's conflict with the moved fix, which the
// person resolves to B's own part; the second resume finishes and moves
// every layer. Only A and B differ from before, subject for subject and
// patch for patch, the line's content is what it was, every commit from A
// on is checked once, and the stash and the untracked file are untouched.
func TestSyncRebaseStackEditMovesAFixDownToAnEarlierCommit(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration: a stack over real repositories and worktrees")
	}
	for name, steps := range map[string]string{"checked": logStep, "no steps": ""} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			editMovesAFixDown(t, newEditCaseWith(t, false, steps), steps != "")
		})
	}
}

func editMovesAFixDown(t *testing.T, c *editCase, checked bool) {
	subjectsBefore, patchesBefore := lineOf(t, c.main, c.s.Base, gittest.EditTmp)
	layerSubjects := map[string]string{}
	for _, l := range c.s.Layers {
		layerSubjects[l] = testkit.GitOut(t, c.main, "log", "-1", "--format=%s", l)
	}

	res, human, err := c.run(t, git7(c.s.A))
	if err == nil || !strings.Contains(err.Error(), "needs you") {
		t.Fatalf("run: %v\n%s", err, human)
	}
	stop := synccmdtest.Participant(t, res, gittest.EditTmp)
	if stop.Result != syncrun.ResultHandedOver {
		t.Fatalf("line %+v\n%s", stop, human)
	}
	if stop.Stack == nil || stop.Stack.Edit == nil || stop.Stack.Edit.Commit != c.s.A || stop.Stack.Edit.Amended != "" ||
		stop.Stack.Edit.Subject != "feat(e2): add the lib" {
		t.Errorf("at the stop, stack.edit is %+v, want A with nothing amended yet", stop.Stack)
	}
	if head := testkit.GitOut(t, c.tmp, "rev-parse", "HEAD"); head != c.s.A {
		t.Fatalf("the run stopped at %s, want A %s\n%s", head, c.s.A, human)
	}
	plan := readFile(t, wtsync.PlanPath(c.gitDir))
	for _, want := range []string{git7(c.s.A), "git commit --amend", "wt sync resume " + gittest.EditTmp} {
		if !strings.Contains(plan, want) {
			t.Errorf("the plan does not say %q:\n%s", want, plan)
		}
	}
	if b, _ := os.ReadFile(c.logPath); len(b) != 0 {
		t.Errorf("a commit below the edit was checked:\n%s", b)
	}
	for _, b := range c.branches {
		if got := testkit.GitOut(t, c.main, "rev-parse", b); got != c.tips[b] {
			t.Errorf("%s moved to %s at the edit stop", b, got)
		}
	}

	amended := c.amendA(t, nil)
	_, human, err = c.resume(t)
	if err == nil || !strings.Contains(err.Error(), "needs you") {
		t.Fatalf("resume at the edit: %v\n%s", err, human)
	}
	if st := c.state(t); !slices.Contains(st.Left, "lib.txt") {
		t.Fatalf("handed over %v, want B's lib.txt\n%s", st.Left, human)
	}
	testkit.WriteFile(t, c.tmp, "lib.txt", "value = 2\nname = new\n")
	testkit.GitIn(t, c.tmp, "add", "lib.txt")
	done, human, err := c.resume(t)
	if err != nil {
		t.Fatalf("resume at B: %v\n%s", err, human)
	}

	if got := testkit.GitOut(t, c.tmp, "rev-parse", "HEAD^{tree}"); got != c.tree {
		t.Errorf("the line's tree is %s, want the old %s: B already carried the fix", got, c.tree)
	}
	subjects, patches := lineOf(t, c.main, c.s.Base, gittest.EditTmp)
	if !slices.Equal(subjects, subjectsBefore) {
		t.Fatalf("subjects %q, want %q", subjects, subjectsBefore)
	}
	posA, posB := slices.Index(c.commits, c.s.A), slices.Index(c.commits, c.s.B)
	for i := range patches {
		changed := patches[i] != patchesBefore[i]
		if want := i == posA || i == posB; changed != want {
			t.Errorf("%q changed %v, want %v", subjects[i], changed, want)
		}
	}
	newA := testkit.GitOut(t, c.main, "rev-list", "--reverse", c.s.Base+".."+gittest.EditTmp)
	if strings.Fields(newA)[posA] != amended {
		t.Errorf("A on the line is %s, want the amended %s", strings.Fields(newA)[posA], amended)
	}
	for _, l := range c.s.Layers {
		tip := testkit.GitOut(t, c.main, "rev-parse", l)
		if l != "e1" && tip == c.tips[l] {
			t.Errorf("%s was not moved", l)
		}
		if got := testkit.GitOut(t, c.main, "log", "-1", "--format=%s", l); got != layerSubjects[l] {
			t.Errorf("%s's tip is %q, want %q", l, got, layerSubjects[l])
		}
		if testkit.GitOut(t, c.main, "merge-base", "--is-ancestor", tip, gittest.EditTmp) != "" {
			t.Errorf("%s is not on the line", l)
		}
		if l != "e1" {
			if got := testkit.GitOut(t, c.main, "show", tip+":lib.txt"); !strings.HasPrefix(got, "value = 2") {
				t.Errorf("%s carries lib.txt %q, want the fix", l, got)
			}
		}
	}
	if testkit.GitOut(t, c.main, "rev-parse", "e1") != c.tips["e1"] {
		t.Error("e1, below the edit, moved")
	}
	if checked {
		got := strings.Split(strings.TrimSpace(readFile(t, c.logPath)), "\n")
		if want := subjectsBefore[posA:]; !slices.Equal(got, want) {
			t.Errorf("checked %q, want every commit from A on once: %q", got, want)
		}
	}
	p := synccmdtest.Participant(t, done, gittest.EditTmp)
	if p.Stack == nil || p.Stack.Edit == nil {
		t.Fatalf("stack %+v", p.Stack)
	}
	e := p.Stack.Edit
	if e.Commit != c.s.A || e.Amended != amended || !slices.Equal(e.Paths, []string{"lib.txt"}) || len(e.Emptied) != 0 {
		t.Errorf("edit %+v, want A amended to %s changing lib.txt", e, amended)
	}
	if !strings.Contains(human, "lib.txt") || !strings.Contains(human, git7(c.s.A)) {
		t.Errorf("the end does not name the edited commit and its paths:\n%s", human)
	}
	if got := testkit.GitOut(t, c.main, "stash", "list", "--format=%H %gs"); got != c.stash {
		t.Errorf("stash %q, want %q", got, c.stash)
	}
	if b, err := os.ReadFile(filepath.Join(c.tmp, "untracked.txt")); err != nil || string(b) != "mine\n" {
		t.Errorf("untracked.txt: %q %v", b, err)
	}
}

func git7(sha string) string { return sha[:7] }

// Undo from the edit stop, after the amend, puts back the line, every layer,
// the stash and the untracked file, and keeps the amended commit under a
// safety ref it names.
func TestSyncUndoFromTheEditStopKeepsTheAmend(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration: a stack over real repositories and worktrees")
	}
	c := newEditCase(t, false)
	if _, human, err := c.run(t, c.s.A); err == nil {
		t.Fatalf("the run did not stop:\n%s", human)
	}
	amended := c.amendA(t, nil)
	out := c.undo(t)
	c.back(t)
	ref, short := keptRef(t, out)
	if got := testkit.GitOut(t, c.main, "rev-parse", ref); got != amended || !strings.HasPrefix(amended, short) {
		t.Errorf("%s holds %s (said %s), want the amended %s", ref, got, short, amended)
	}
}

// Undo from B's conflict stop, past the edit, puts everything back too, and
// the amended commit stays reachable from the ref it names.
func TestSyncUndoFromAStopAfterTheEditKeepsTheAmend(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration: a stack over real repositories and worktrees")
	}
	c := newEditCase(t, false)
	if _, human, err := c.run(t, c.s.A); err == nil {
		t.Fatalf("the run did not stop:\n%s", human)
	}
	amended := c.amendA(t, nil)
	if _, human, err := c.resume(t); err == nil || !strings.Contains(err.Error(), "needs you") {
		t.Fatalf("resume: %v\n%s", err, human)
	}
	out := c.undo(t)
	c.back(t)
	ref, _ := keptRef(t, out)
	if testkit.GitOut(t, c.main, "merge-base", "--is-ancestor", amended, ref) != "" {
		t.Errorf("the amended %s is not reachable from %s", amended, ref)
	}
}

// An amend that changes a file B did not carry is the allowed difference:
// the line ends with the old content plus that change, and the end names
// every path the amend changed.
func TestSyncRebaseStackEditReportsWhatTheAmendAddedAsAllowed(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration: a stack over real repositories and worktrees")
	}
	c := newEditCase(t, false)
	if _, human, err := c.run(t, c.s.A); err == nil {
		t.Fatalf("the run did not stop:\n%s", human)
	}
	c.amendA(t, map[string]string{"extra.txt": "extra\n"})
	if _, human, err := c.resume(t); err == nil {
		t.Fatalf("resume did not stop at B:\n%s", human)
	}
	testkit.WriteFile(t, c.tmp, "lib.txt", "value = 2\nname = new\n")
	testkit.GitIn(t, c.tmp, "add", "lib.txt")
	done, human, err := c.resume(t)
	if err != nil {
		t.Fatalf("resume at B: %v\n%s", err, human)
	}
	if got := testkit.GitOut(t, c.main, "diff", "--name-only", c.tips[gittest.EditTmp], gittest.EditTmp); got != "extra.txt" {
		t.Errorf("the line differs from before in %q, want extra.txt alone", got)
	}
	e := synccmdtest.Participant(t, done, gittest.EditTmp).Stack.Edit
	if e == nil || !slices.Equal(e.Paths, []string{"extra.txt", "lib.txt"}) {
		t.Errorf("edit %+v, want the paths extra.txt and lib.txt", e)
	}
	for _, l := range []string{"e2", "e3", "e4"} {
		if got := testkit.GitOut(t, c.main, "show", l+":extra.txt"); got != "extra" {
			t.Errorf("%s has extra.txt %q", l, got)
		}
	}
}

// A change outside the amend, here one made while resolving B, is refused
// before the line or any layer moves: the rebase is put back, everything is
// where it was, and what was rebased is kept under a ref the refusal names.
func TestSyncRebaseStackEditRefusesAStrayChangeBeforeAnythingMoves(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration: a stack over real repositories and worktrees")
	}
	for name, steps := range map[string]string{"checked": logStep, "no steps": ""} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			editRefusesAStrayChange(t, newEditCaseWith(t, false, steps))
		})
	}
}

func editRefusesAStrayChange(t *testing.T, c *editCase) {
	if _, human, err := c.run(t, c.s.A); err == nil {
		t.Fatalf("the run did not stop:\n%s", human)
	}
	c.amendA(t, nil)
	if _, human, err := c.resume(t); err == nil {
		t.Fatalf("resume did not stop at B:\n%s", human)
	}
	testkit.WriteFile(t, c.tmp, "lib.txt", "value = 2\nname = new\n")
	testkit.WriteFile(t, c.tmp, "one.txt", "stray\n")
	testkit.GitIn(t, c.tmp, "add", "lib.txt", "one.txt")
	res, human, err := c.resume(t)
	if err == nil || !strings.Contains(human, "one.txt") {
		t.Fatalf("resume: %v, want a refusal naming one.txt\n%s", err, human)
	}
	c.back(t)
	ref, _ := keptRef(t, human)
	if got := testkit.GitOut(t, c.main, "show", ref+":one.txt"); got != "stray" {
		t.Errorf("%s holds one.txt %q, want the stray change kept", ref, got)
	}
	if p := synccmdtest.Participant(t, res, gittest.EditTmp); p.Result != syncrun.ResultRestored {
		t.Errorf("result %s, want restored", p.Result)
	}
}

// Where putting the rebase back would lose a file git does not track, the
// refused edit stays where it stopped, for undo once the file is gone.
func TestSyncRebaseStackEditRefusedLeavesTheRebaseOverAFileInTheWay(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration: a stack over real repositories and worktrees")
	}
	c := newEditCaseWith(t, false, "")
	if _, human, err := c.run(t, c.s.A); err == nil {
		t.Fatalf("the run did not stop:\n%s", human)
	}
	c.amendA(t, nil)
	if _, human, err := c.resume(t); err == nil {
		t.Fatalf("resume did not stop at B:\n%s", human)
	}
	// The stray change: one.txt leaves the line and stays on disk.
	testkit.WriteFile(t, c.tmp, "lib.txt", "value = 2\nname = new\n")
	testkit.GitIn(t, c.tmp, "add", "lib.txt")
	testkit.GitIn(t, c.tmp, "rm", "-q", "--cached", "one.txt")
	testkit.WriteFile(t, c.tmp, "one.txt", "mine\n")
	_, human, err := c.resume(t)
	if err == nil || !strings.Contains(err.Error(), `would be lost in `+c.tmp+`: "one.txt"`) || !strings.Contains(err.Error(), "wt sync undo") {
		t.Fatalf("resume: %v, want one.txt named and undo offered\n%s", err, human)
	}
	if busy, err := wtsync.RebaseInProgress(c.tmp); err != nil || !busy {
		t.Fatalf("RebaseInProgress = %v, %v; want the rebase left", busy, err)
	}
	undo := func() error { return SyncUndo(c.ctx, gittest.EditTmp, noAgentsUndo(), &bytes.Buffer{}) }
	if err := undo(); err == nil || !strings.Contains(err.Error(), "one.txt") {
		t.Errorf("undo with the file there: %v", err)
	}
	if data, err := os.ReadFile(filepath.Join(c.tmp, "one.txt")); err != nil || string(data) != "mine\n" {
		t.Errorf("one.txt is %q, %v", data, err)
	}
	if err := os.Remove(filepath.Join(c.tmp, "one.txt")); err != nil {
		t.Fatal(err)
	}
	if err := undo(); err != nil {
		t.Fatalf("undo with the file gone: %v", err)
	}
	c.back(t)
}

// A commit the amend empties is dropped and reported; a layer whose commits
// all empty ends where the layer below does.
func TestSyncRebaseStackEditDropsACommitTheAmendEmpties(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration: a stack over real repositories and worktrees")
	}
	c := newEditCase(t, true)
	if _, human, err := c.run(t, c.s.A); err == nil {
		t.Fatalf("the run did not stop:\n%s", human)
	}
	c.amendA(t, nil)
	done, human, err := c.resume(t)
	if err != nil {
		t.Fatalf("resume: %v\n%s", err, human)
	}
	if got := testkit.GitOut(t, c.tmp, "rev-parse", "HEAD^{tree}"); got != c.tree {
		t.Errorf("the line's tree changed")
	}
	if testkit.GitOut(t, c.main, "rev-parse", "e3") != testkit.GitOut(t, c.main, "rev-parse", "e2") {
		t.Error("e3, emptied, does not end where e2 does")
	}
	if n := testkit.GitOut(t, c.main, "rev-list", "--count", c.s.Base+".."+gittest.EditTmp); n != "6" {
		t.Errorf("the line has %s commits, want 6: e3's one dropped", n)
	}
	p := synccmdtest.Participant(t, done, gittest.EditTmp)
	layers := stackLayers(p.Stack)
	if deref(layers["e3"].Mapped) != wtsync.MappedEmptied {
		t.Errorf("e3 mapped %q, want emptied", deref(layers["e3"].Mapped))
	}
	if e := p.Stack.Edit; e == nil || len(e.Emptied) != 1 || e.Emptied[0].Subject != "fix(e3): set the value" {
		t.Errorf("edit %+v, want e3's commit emptied", p.Stack.Edit)
	}
	if !strings.Contains(human, "fix(e3): set the value") {
		t.Errorf("the emptied commit is not named:\n%s", human)
	}
	// The edit reports it, so it is not named a second time as a drop.
	if !strings.Contains(human, "emptied and dropped: ") {
		t.Fatalf("the edit does not name the emptied commit:\n%s", human)
	}
	if strings.Contains(human, "dropped as empty") || strings.Contains(human, "not found after") {
		t.Errorf("the emptied commit is named twice:\n%s", human)
	}
	if len(p.Emptied) != 0 || len(p.TestsOnly) != 0 {
		t.Errorf("emptied %+v testsOnly %+v", p.Emptied, p.TestsOnly)
	}
}

// --edit names exactly one commit of the line, or the run refuses before
// anything moves.
func TestSyncRebaseStackEditRefusesARevisionNotOnTheLine(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration: a stack over real repositories and worktrees")
	}
	c := newEditCase(t, false)
	for rev, want := range map[string]string{
		c.s.Base:   "not on the line",
		"main":     "not on the line",
		"nonesuch": "not a commit",
	} {
		_, human, err := c.run(t, rev)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("--edit %s: %v, want %q\n%s", rev, err, want, human)
		}
		c.back(t)
	}
}

// A rebase a person finished by hand past the edit, with a stray change,
// never met the check inside the rebase: the resume holds the content
// before any layer moves.
func TestSyncResumeOfAnEditFinishedByHandHoldsItsContentBeforeTheLayersMove(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration: a stack over real repositories and worktrees")
	}
	c := newEditCase(t, false)
	if _, human, err := c.run(t, c.s.A); err == nil {
		t.Fatalf("the run did not stop:\n%s", human)
	}
	c.amendA(t, nil)
	if _, human, err := c.resume(t); err == nil {
		t.Fatalf("resume did not stop at B:\n%s", human)
	}
	testkit.WriteFile(t, c.tmp, "lib.txt", "value = 2\nname = new\n")
	testkit.WriteFile(t, c.tmp, "one.txt", "stray\n")
	testkit.GitIn(t, c.tmp, "add", "lib.txt", "one.txt")
	testkit.GitIn(t, c.tmp, "-c", "core.editor=true", "rebase", "--continue")
	res, human, err := c.resume(t)
	if err == nil || !strings.Contains(err.Error(), "no layer moved") || !strings.Contains(human, "one.txt") {
		t.Fatalf("resume: %v, want no layer moved over one.txt\n%s", err, human)
	}
	for _, l := range c.s.Layers {
		if got := testkit.GitOut(t, c.main, "rev-parse", l); got != c.tips[l] {
			t.Errorf("%s moved to %s", l, got)
		}
	}
	if s := synccmdtest.Participant(t, res, gittest.EditTmp).Stack; s == nil || s.Refusal == nil {
		t.Errorf("stack %+v, want a refusal", s)
	}
}

// A resume interrupted just after it went on from the edit stop, before the
// next handover recorded the amend, left its note in the sequencer: the next
// resume still knows what the commit was amended to and finishes.
func TestSyncResumeInterruptedPastTheEditStillKnowsTheAmend(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration: a stack over real repositories and worktrees")
	}
	c := newEditCase(t, false)
	if _, human, err := c.run(t, c.s.A); err == nil {
		t.Fatalf("the run did not stop:\n%s", human)
	}
	amended := c.amendA(t, nil)
	// What the interrupted resume did: the note, then the continue, which
	// stops at B's conflict with the handover still the edit stop's.
	dir := filepath.Join(c.gitDir, "rebase-merge")
	if err := os.WriteFile(filepath.Join(dir, "wt-sync-amended"), []byte(amended+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := gittest.Try(t, c.tmp, "-c", "core.editor=true", "rebase", "--continue"); err == nil {
		t.Fatal("the continue did not stop at B")
	}
	testkit.WriteFile(t, c.tmp, "lib.txt", "value = 2\nname = new\n")
	testkit.GitIn(t, c.tmp, "add", "lib.txt")
	done, human, err := c.resume(t)
	if err != nil {
		t.Fatalf("resume: %v\n%s", err, human)
	}
	if e := synccmdtest.Participant(t, done, gittest.EditTmp).Stack.Edit; e == nil || e.Amended != amended {
		t.Errorf("edit %+v, want amended %s", e, amended)
	}
	if got := testkit.GitOut(t, c.main, "rev-parse", "e4"); got == c.tips["e4"] {
		t.Error("e4 did not move")
	}
}

// A file the old line and the amend both changed does not merge as one
// three-way merge, though the replay merges it commit by commit; a hunk lost
// there while a person resolves another file is refused, not let through as
// if that file had been a stop of theirs.
func TestSyncRebaseStackEditRefusesAHunkLostInAFileTheReplayMergedCleanly(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration: a stack over real repositories and worktrees")
	}
	c := newEditCase(t, true)
	if _, human, err := c.run(t, c.s.A); err == nil {
		t.Fatalf("the run did not stop:\n%s", human)
	}
	c.amendA(t, map[string]string{"four.txt": "mine\n"})
	if _, human, err := c.resume(t); err == nil || !slices.Contains(c.state(t).Left, "four.txt") {
		t.Fatalf("resume did not stop at four.txt: %v\n%s", err, human)
	}
	testkit.WriteFile(t, c.tmp, "four.txt", "four\n")
	testkit.WriteFile(t, c.tmp, "lib.txt", "value = 2\n")
	testkit.GitIn(t, c.tmp, "add", "four.txt", "lib.txt")
	_, human, err := c.resume(t)
	if err == nil || !strings.Contains(human, "lib.txt") {
		t.Fatalf("resume: %v, want a refusal naming lib.txt\n%s", err, human)
	}
	c.back(t)
	keptRef(t, human)
}

// Commits added at the edit stop, with nothing emptied, go into the edited
// commit's layer: it and every layer above gain them, and the run finishes.
func TestSyncRebaseStackEditTakesCommitsAddedAtTheStop(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration: a stack over real repositories and worktrees")
	}
	c := newEditCase(t, false)
	if _, human, err := c.run(t, c.s.A); err == nil {
		t.Fatalf("the run did not stop:\n%s", human)
	}
	c.amendA(t, nil)
	testkit.WriteFile(t, c.tmp, "note.txt", "note\n")
	testkit.GitIn(t, c.tmp, "add", "note.txt")
	testkit.GitIn(t, c.tmp, "commit", "-q", "--no-verify", "-m", "feat(e2): note")
	if _, human, err := c.resume(t); err == nil {
		t.Fatalf("resume did not stop at B:\n%s", human)
	}
	testkit.WriteFile(t, c.tmp, "lib.txt", "value = 2\nname = new\n")
	testkit.GitIn(t, c.tmp, "add", "lib.txt")
	_, human, err := c.resume(t)
	if err != nil {
		t.Fatalf("resume at B: %v\n%s", err, human)
	}
	for l, n := range map[string]string{"e1": "1", "e2": "4", "e3": "5", "e4": "7"} {
		if got := testkit.GitOut(t, c.main, "rev-list", "--count", c.s.Base+".."+l); got != n {
			t.Errorf("%s has %s commits, want %s", l, got, n)
		}
	}
	if got := testkit.GitOut(t, c.main, "log", "-1", "--format=%s", "e2"); got != "feat(e2): two" {
		t.Errorf("e2's tip is %q", got)
	}
}

// Commits cherry-picked onto the stopped commit in one command, which drops
// git's note of the commit it stopped at, are the edit too: the resumes go on
// through a conflict and end with both in the stopped commit's layer, every
// layer above on top of them, and the run names them.
func TestSyncRebaseStackEditCarriesCommitsPickedAtTheStop(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration: a stack over real repositories and worktrees")
	}
	c := newEditCase(t, false)
	picks := c.extra(t, map[string]string{"note.txt": "note\n"}, map[string]string{"four.txt": "mine\n"})
	_, stopped, err := c.run(t, c.s.A)
	if err == nil {
		t.Fatalf("the run did not stop:\n%s", stopped)
	}
	testkit.GitIn(t, c.tmp, append([]string{"cherry-pick", "--no-gpg-sign"}, picks...)...)
	if _, human, err := c.resume(t); err == nil || !slices.Contains(c.state(t).Left, "four.txt") {
		t.Fatalf("resume did not stop at four.txt: %v\n%s", err, human)
	}
	testkit.WriteFile(t, c.tmp, "four.txt", "four\n")
	testkit.GitIn(t, c.tmp, "add", "four.txt")
	_, human, err := c.resume(t)
	if err != nil {
		t.Fatalf("resume at four.txt: %v\n%s", err, human)
	}
	if !strings.Contains(stopped, "amend it (git commit --amend) or commit on top of it") {
		t.Errorf("the stop does not say commits can be added:\n%s", stopped)
	}
	for i, back := range []string{"e2~2", "e2~1"} {
		line := fmt.Sprintf("added at the edit stop, in e2: %s %q", testkit.GitOut(t, c.main, "rev-parse", "--short=7", back), fmt.Sprintf("extra: %d", i+1))
		if !strings.Contains(human, line) {
			t.Errorf("the run does not say %s:\n%s", line, human)
		}
	}
	if got := testkit.GitOut(t, c.main, "rev-parse", "e1"); got != c.tips["e1"] {
		t.Errorf("e1 moved to %s", got)
	}
	want := []string{"feat(e1): one", "feat(e2): add the lib", "extra: 1", "extra: 2", "feat(e2): two"}
	if got, _ := lineOf(t, c.main, c.s.Base, "e2"); !slices.Equal(got, want) {
		t.Errorf("e2 holds %q, want %q", got, want)
	}
	for _, pair := range [][2]string{{"e2", "e3"}, {"e3", "e4"}, {"e4", gittest.EditTmp}} {
		testkit.GitIn(t, c.main, "merge-base", "--is-ancestor", pair[0], pair[1])
	}
	for l, n := range map[string]string{"e3": "6", "e4": "8", gittest.EditTmp: "9"} {
		if got := testkit.GitOut(t, c.main, "rev-list", "--count", c.s.Base+".."+l); got != n {
			t.Errorf("%s has %s commits, want %s", l, got, n)
		}
	}
}

// extra commits each set of files on a branch off the line, one commit per
// set, and returns the commits, oldest first.
func (c *editCase) extra(t *testing.T, sets ...map[string]string) []string {
	t.Helper()
	testkit.GitIn(t, c.main, "checkout", "-q", "-b", "extra", c.s.Base)
	var out []string
	for i, files := range sets {
		for f, content := range files {
			testkit.WriteFile(t, c.main, f, content)
			testkit.GitIn(t, c.main, "add", f)
		}
		testkit.GitIn(t, c.main, "commit", "-q", "--no-verify", "-m", fmt.Sprintf("extra: %d", i+1))
		out = append(out, testkit.GitOut(t, c.main, "rev-parse", "HEAD"))
	}
	testkit.GitIn(t, c.main, "checkout", "-q", "main")
	return out
}

// Commits added at a stop above every named layer are the line's branch's:
// every layer stays where it is.
func TestSyncRebaseStackEditAddsCommitsAboveEveryLayerToTheLine(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration: a stack over real repositories and worktrees")
	}
	c := newEditCase(t, false)
	picks := c.extra(t, map[string]string{"note.txt": "note\n"}, map[string]string{"more.txt": "more\n"})
	top := c.commits[len(c.commits)-1]
	if _, human, err := c.run(t, top); err == nil {
		t.Fatalf("the run did not stop:\n%s", human)
	}
	testkit.GitIn(t, c.tmp, append([]string{"cherry-pick", "--no-gpg-sign"}, picks...)...)
	_, human, err := c.resume(t)
	if err != nil {
		t.Fatalf("resume: %v\n%s", err, human)
	}
	for _, l := range c.s.Layers {
		if got := testkit.GitOut(t, c.main, "rev-parse", l); got != c.tips[l] {
			t.Errorf("%s moved to %s", l, got)
		}
	}
	if got := testkit.GitOut(t, c.main, "rev-parse", gittest.EditTmp+"~2"); got != top {
		t.Errorf("the line holds %s below the added commits, want %s", got, top)
	}
	if !strings.Contains(human, "added at the edit stop, in "+gittest.EditTmp+": ") {
		t.Errorf("the run does not name the line:\n%s", human)
	}
}

// A reset below the stopped commit is refused with the rebased line kept and
// nothing moved. The refusal prints, for every branch, its old tip and where
// it ends on the kept line, keeps those ends beside the line's ref, and prints
// the command that removes what was kept.
func TestSyncRebaseStackEditRefusedPrintsEachLayersEndOnTheKeptLine(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration: a stack over real repositories and worktrees")
	}
	c := newEditCase(t, false)
	if _, human, err := c.run(t, c.s.A); err == nil {
		t.Fatalf("the run did not stop:\n%s", human)
	}
	testkit.GitIn(t, c.tmp, "reset", "-q", "--keep", "HEAD~1")
	if _, human, err := c.resume(t); err == nil {
		t.Fatalf("resume did not stop at B:\n%s", human)
	}
	testkit.WriteFile(t, c.tmp, "lib.txt", "value = 2\nname = new\n")
	testkit.GitIn(t, c.tmp, "add", "lib.txt")
	_, human, err := c.resume(t)
	if err == nil || !strings.Contains(human, "nothing is left on top of") && !strings.Contains(human, "is not on top of") {
		t.Fatalf("resume: %v, want the reset refused\n%s", err, human)
	}
	c.back(t)
	ref, short := keptRef(t, human)
	kept := testkit.GitOut(t, c.main, "rev-parse", ref)
	if !strings.HasPrefix(kept, short) {
		t.Fatalf("%s holds %s, want %s", ref, kept, short)
	}
	// e1 sits below the stop, so it ends where it did; the others where the
	// kept line has their last commits.
	want := map[string]string{"e1": c.tips["e1"], gittest.EditTmp: kept}
	for l, back := range map[string]string{"e2": "~4", "e3": "~3", "e4": "~1"} {
		want[l] = testkit.GitOut(t, c.main, "rev-parse", kept+back)
		if got := testkit.GitOut(t, c.main, "rev-parse", ref+"-layers/"+l); got != want[l] {
			t.Errorf("the map holds %s for %s, want %s", got, l, want[l])
		}
	}
	for b, end := range want {
		if line := fmt.Sprintf("%s: %s → %s", b, c.tips[b], end); !strings.Contains(human, line) {
			t.Errorf("the refusal does not say %s:\n%s", line, human)
		}
	}
	if strings.Contains(human, "reset --keep") || strings.Contains(human, "update-ref 'refs/heads/") {
		t.Errorf("the refusal prints a command that moves a branch:\n%s", human)
	}
	_, remove, ok := strings.Cut(human, "remove the snapshot and its layer map:\n")
	if !ok {
		t.Fatalf("nothing says how to remove what was kept:\n%s", human)
	}
	command, _, _ := strings.Cut(remove, "\n")
	runPrinted(t, t.TempDir(), strings.TrimSpace(command))
	if refs := testkit.GitOut(t, c.main, "for-each-ref", wtsync.EditKeptPrefix); refs != "" {
		t.Errorf("kept refs left: %s", refs)
	}
}

// A commit taken over at the stop from a higher layer, with another added
// after it, joins the stopped commit's layer, and the layer it came from
// ends on what is left of it.
func TestSyncRebaseStackEditTakesACommitPickedFromAHigherLayer(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration: a stack over real repositories and worktrees")
	}
	c := newEditCase(t, false)
	picks := c.extra(t, map[string]string{"note.txt": "note\n"})
	four := testkit.GitOut(t, c.main, "rev-parse", "e4")
	if _, human, err := c.run(t, c.s.A); err == nil {
		t.Fatalf("the run did not stop:\n%s", human)
	}
	testkit.GitIn(t, c.tmp, "cherry-pick", "--no-gpg-sign", four, picks[0])
	res, human, err := c.resume(t)
	if err != nil {
		t.Fatalf("resume: %v\n%s", err, human)
	}
	// The original of the commit taken over is dropped, and said so.
	if line := fmt.Sprintf("emptied and dropped: %s %q", git7(four), "feat(e4): four"); !strings.Contains(human, line) {
		t.Errorf("the run does not say %s:\n%s", line, human)
	}
	if e := synccmdtest.Participant(t, res, gittest.EditTmp).Stack.Edit; e == nil || len(e.Emptied) != 1 || e.Emptied[0].SHA != four {
		t.Errorf("edit %+v, want %s emptied", e, four)
	}
	want := []string{"feat(e1): one", "feat(e2): add the lib", "feat(e4): four", "extra: 1", "feat(e2): two"}
	if got, _ := lineOf(t, c.main, c.s.Base, "e2"); !slices.Equal(got, want) {
		t.Errorf("e2 holds %q, want %q", got, want)
	}
	if got := testkit.GitOut(t, c.main, "log", "-1", "--format=%s", "e4"); got != "feat(e4): rename and fix" {
		t.Errorf("e4 ends at %q", got)
	}
	testkit.GitIn(t, c.main, "merge-base", "--is-ancestor", "e4", gittest.EditTmp)
}

// A later conflict finished with git rebase --continue: the resume counts the
// commits added at the edit stop and finishes.
func TestSyncResumeCountsAddedCommitsOfARebaseFinishedByHand(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration: a stack over real repositories and worktrees")
	}
	c := newEditCase(t, false)
	picks := c.extra(t, map[string]string{"note.txt": "note\n"}, map[string]string{"four.txt": "mine\n"})
	if _, human, err := c.run(t, c.s.A); err == nil {
		t.Fatalf("the run did not stop:\n%s", human)
	}
	testkit.GitIn(t, c.tmp, append([]string{"cherry-pick", "--no-gpg-sign"}, picks...)...)
	if _, human, err := c.resume(t); err == nil {
		t.Fatalf("resume did not stop at four.txt:\n%s", human)
	}
	testkit.WriteFile(t, c.tmp, "four.txt", "four\n")
	testkit.GitIn(t, c.tmp, "add", "four.txt")
	testkit.GitIn(t, c.tmp, "-c", "core.editor=true", "rebase", "--continue")
	if _, human, err := c.resume(t); err != nil {
		t.Fatalf("resume of the finished rebase: %v\n%s", err, human)
	}
	if got := testkit.GitOut(t, c.main, "rev-list", "--count", c.s.Base+"..e2"); got != "5" {
		t.Errorf("e2 has %s commits, want 5", got)
	}
}

// A step's fold at the layer's end rewrites the commits added at the stop: the
// run names them as the finished layer has them.
func TestSyncRebaseStackEditNamesAddedCommitsAsAFoldLeftThem(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration: a stack over real repositories and worktrees")
	}
	c := newEditCaseWith(t, false, "defer:\n  - run: 'test ! -f gen/a.txt || ls gen/a.txt > gen/list.txt'\n    paths: [gen/**]\n    each: layer\n    fold: owner\n    commit: \"chore: regenerate\"\n")
	picks := c.extra(t, map[string]string{"gen/a.txt": "a\n"}, map[string]string{"note.txt": "note\n"})
	if _, human, err := c.run(t, c.s.A); err == nil {
		t.Fatalf("the run did not stop:\n%s", human)
	}
	testkit.GitIn(t, c.tmp, append([]string{"cherry-pick", "--no-gpg-sign"}, picks...)...)
	made := strings.Fields(testkit.GitOut(t, c.tmp, "rev-list", "--reverse", "HEAD~2..HEAD"))
	_, human, err := c.resume(t)
	if err != nil {
		t.Fatalf("resume: %v\n%s", err, human)
	}
	for i, back := range []string{"e2~2", "e2~1"} {
		now := testkit.GitOut(t, c.main, "rev-parse", "--short=7", back)
		line := fmt.Sprintf("added at the edit stop, in e2: %s %q (committed as %s)", now, fmt.Sprintf("extra: %d", i+1), git7(made[i]))
		if !strings.Contains(human, line) {
			t.Errorf("the run does not say %s:\n%s", line, human)
		}
	}
}

// The handover is still there while the layer map is being written, with what
// a resume cut short there needs to go on from.
func TestSyncResumeOfAnEditKeepsItsHandoverWhileTheMapIsWritten(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration: a stack over real repositories and worktrees")
	}
	c := newEditCase(t, false)
	c.toResolvedB(t)
	epoch := c.state(t).Epoch
	testkit.GitIn(t, c.tmp, "-c", "core.editor=true", "rebase", "--continue")
	testkit.GitIn(t, c.main, "update-ref", wtsync.StackMapRef(epoch, 2), c.tips["e1"])
	saved := c.saveStateAt(t, "-layers/")
	if _, human, err := c.resume(t); err == nil || !strings.Contains(human, "the line is put back") {
		t.Fatalf("resume: %v, want a refusal\n%s", err, human)
	}
	if b, err := os.ReadFile(saved); err != nil || !strings.Contains(string(b), `"settle"`) {
		t.Errorf("the handover while the map was written: %s %v", b, err)
	}
	if _, ok, _ := wtsync.ReadState(c.gitDir); ok {
		t.Error("the handover stayed after the line was put back")
	}
}

// What the run went on from at the edit stop is in the handover by the time
// the rebase moves the branch, so a resume cut short there still counts it.
func TestSyncResumeRecordsTheEditBeforeTheBranchMoves(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration: a stack over real repositories and worktrees")
	}
	c := newEditCase(t, false)
	picks := c.extra(t, map[string]string{"note.txt": "note\n"})
	if _, human, err := c.run(t, c.s.A); err == nil {
		t.Fatalf("the run did not stop:\n%s", human)
	}
	testkit.GitIn(t, c.tmp, "cherry-pick", "--no-gpg-sign", picks[0])
	head := testkit.GitOut(t, c.tmp, "rev-parse", "HEAD")
	saved := c.saveStateAt(t, "refs/heads/"+gittest.EditTmp+"$")
	if _, human, err := c.resume(t); err != nil {
		t.Fatalf("resume: %v\n%s", err, human)
	}
	if b, err := os.ReadFile(saved); err != nil || !strings.Contains(strings.ReplaceAll(string(b), " ", ""), `"amended":"`+head+`"`) {
		t.Errorf("the handover as the branch moved: %s %v", b, err)
	}
}

// saveStateAt copies the handover aside whenever a ref matching pattern is
// about to be written, and returns where.
func (c *editCase) saveStateAt(t *testing.T, pattern string) string {
	t.Helper()
	saved := filepath.Join(t.TempDir(), "state.json")
	script := "#!/bin/sh\nif [ \"$1\" = prepared ] && grep -q -- '" + pattern + "'; then cp '" + filepath.Join(c.gitDir, "wt-sync-state.json") + "' '" + saved + "' 2>/dev/null; fi\nexit 0\n"
	if err := os.WriteFile(filepath.Join(c.main, ".git", "hooks", "reference-transaction"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return saved
}

// A layer map that cannot be written keeps the run's record and marks, and the
// next resume writes it and puts the line back.
func TestSyncResumeOfAnEditKeepsTheMarksUntilTheLayerMapIsWritten(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration: a stack over real repositories and worktrees")
	}
	ran := filepath.Join(t.TempDir(), "ran.log")
	c := newEditCaseWith(t, false, "defer:\n  - run: echo ran >> '"+ran+"' && echo gen > gen.txt && git add gen.txt\n    commit: 'chore: gen'\n")
	c.toResolvedB(t)
	epoch := c.state(t).Epoch
	testkit.GitIn(t, c.tmp, "-c", "core.editor=true", "rebase", "--continue")
	testkit.GitIn(t, c.main, "update-ref", wtsync.StackMapRef(epoch, 2), c.tips["e1"])
	rebased := testkit.GitOut(t, c.tmp, "rev-parse", "HEAD")
	kept := wtsync.EditKeptRef(gittest.EditTmp, epoch)
	testkit.GitIn(t, c.main, "update-ref", kept+"-layers/e3", c.tips["e1"])
	if _, human, err := c.resume(t); err == nil || !strings.Contains(human, "could not be kept") {
		t.Fatalf("resume: %v, want the layer map refused\n%s", err, human)
	}
	if _, ok, err := wtsync.ReadStackRecord(c.main, epoch); err != nil || !ok {
		t.Fatalf("the record is gone: %v", err)
	}
	if testkit.GitOut(t, c.main, "for-each-ref", wtsync.StackMapRef(epoch, 3)) == "" {
		t.Error("the marks are gone")
	}
	left := testkit.GitOut(t, c.tmp, "rev-parse", "HEAD")
	if got := testkit.GitOut(t, c.tmp, "rev-parse", "HEAD~1"); got != rebased {
		t.Errorf("the line is on %s, want the step's commit on %s", got, rebased)
	}
	// What status and doctor say is to resume, though a step moved the line.
	if way, err := wtsync.HandoverWay(c.tmp, c.state(t)); err != nil || !way.Settling || way.Moved {
		t.Errorf("the handover reads as %+v, %v, want its layers to settle", way, err)
	}
	testkit.GitIn(t, c.main, "update-ref", "-d", kept+"-layers/e3")
	_, human, err := c.resume(t)
	if err == nil || !strings.Contains(human, "the line is put back") {
		t.Fatalf("the second resume: %v\n%s", err, human)
	}
	for _, l := range []string{"e1", "e3", "e4"} {
		testkit.GitIn(t, c.main, "rev-parse", "--verify", kept+"-layers/"+l)
	}
	if got := testkit.GitOut(t, c.main, "rev-parse", kept); got != left {
		t.Errorf("%s holds %s, want what the steps left, %s", kept, got, left)
	}
	if b, err := os.ReadFile(ran); err != nil || string(b) != "ran\n" {
		t.Errorf("the step ran %q, want once: %v", b, err)
	}
	c.back(t)
}

// A rebase that cannot be put back after the refusal still says where the
// layer map is and how to remove it.
func TestSyncRebaseStackEditPrintsTheMapWhenTheRebaseCannotBePutBack(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration: a stack over real repositories and worktrees")
	}
	c := newEditCase(t, false)
	if _, human, err := c.run(t, c.s.A); err == nil {
		t.Fatalf("the run did not stop:\n%s", human)
	}
	testkit.GitIn(t, c.tmp, "reset", "-q", "--keep", "HEAD~1")
	if _, human, err := c.resume(t); err == nil {
		t.Fatalf("resume did not stop at B:\n%s", human)
	}
	testkit.WriteFile(t, c.tmp, "lib.txt", "value = 2\nname = new\n")
	testkit.GitIn(t, c.tmp, "add", "lib.txt")
	// The index is locked once the map's first ref is written, so the abort
	// that follows fails.
	hook := filepath.Join(c.main, ".git", "hooks", "reference-transaction")
	script := "#!/bin/sh\nif grep -q -- -layers/; then : > '" + filepath.Join(c.gitDir, "index.lock") + "'; fi\n"
	if err := os.WriteFile(hook, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	_, human, err := c.resume(t)
	if err == nil || !strings.Contains(err.Error(), "could not be put back") {
		t.Fatalf("resume: %v, want an abort that fails\n%s", err, human)
	}
	said := err.Error()
	if !strings.Contains(said, "e2: "+c.tips["e2"]+" → ") || !strings.Contains(said, "update-ref --stdin") {
		t.Errorf("the map and its removal are not printed:\n%s", said)
	}

}

// A stop whose commit cannot be read is an error, not a stop that is not the
// edit's.
func TestSyncResumeReportsAnEditStopItCannotRead(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration: a stack over real repositories and worktrees")
	}
	c := newEditCase(t, false)
	if _, human, err := c.run(t, c.s.A); err == nil {
		t.Fatalf("the run did not stop:\n%s", human)
	}
	path := filepath.Join(c.gitDir, "rebase-merge", "done")
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	lines[len(lines)-1] = "edit 0123456789012345678901234567890123456789 # gone"
	testkit.WriteFile(t, c.gitDir, "rebase-merge/done", strings.Join(lines, "\n")+"\n")
	_, human, err := c.resume(t)
	if err == nil || !strings.Contains(err.Error()+human, "could not be read") {
		t.Fatalf("resume: %v\n%s", err, human)
	}
	if busy, _ := wtsync.RebaseInProgress(c.tmp); !busy {
		t.Error("the rebase went on")
	}
}

// A check that fails at the edited commit is fixed by amending it again: the
// content is then held to that amend, not to the first.
func TestSyncRebaseStackEditFollowsTheAmendThatFixesItsCheck(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration: a stack over real repositories and worktrees")
	}
	c := newEditCaseWith(t, false, "each_commit:\n  - run: test ! -f lib.txt || test -f lib.ok\n")
	// lib.ok on every commit from A up, so the old line passes the check.
	if _, human, err := c.run(t, c.s.A); err == nil {
		t.Fatalf("the run did not stop:\n%s", human)
	}
	c.amendA(t, nil)
	if _, human, err := c.resume(t); err == nil || !c.handedOverAtCheck(t) {
		t.Fatalf("resume did not stop at A's check: %v\n%s", err, human)
	}
	testkit.WriteFile(t, c.tmp, "lib.ok", "ok\n")
	testkit.GitIn(t, c.tmp, "add", "lib.ok")
	testkit.GitIn(t, c.tmp, "commit", "-q", "--amend", "--no-edit", "--no-verify")
	again := testkit.GitOut(t, c.tmp, "rev-parse", "HEAD")
	for n := 0; ; n++ {
		res, human, err := c.resume(t)
		if err == nil {
			if e := synccmdtest.Participant(t, res, gittest.EditTmp).Stack.Edit; e == nil || e.Amended != again {
				t.Errorf("edit %+v, want amended %s", e, again)
			}
			break
		}
		st, ok, _ := wtsync.ReadState(c.gitDir)
		if n > 3 || !ok || !slices.Contains(st.Left, "lib.txt") {
			t.Fatalf("resume: %v\n%s", err, human)
		}
		testkit.WriteFile(t, c.tmp, "lib.txt", "value = 2\nname = new\n")
		testkit.GitIn(t, c.tmp, "add", "lib.txt")
	}
	if got := testkit.GitOut(t, c.main, "show", "e4:lib.ok"); got != "ok" {
		t.Errorf("e4 has lib.ok %q", got)
	}
}

// A layer check that refuses after a rebase finished by hand puts the line
// back where the run found it, and keeps what it came to.
func TestSyncResumeOfAnEditPutsTheLineBackWhenItsLayersAreRefused(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration: a stack over real repositories and worktrees")
	}
	c := newEditCase(t, false)
	if _, human, err := c.run(t, c.s.A); err == nil {
		t.Fatalf("the run did not stop:\n%s", human)
	}
	c.amendA(t, nil)
	if _, human, err := c.resume(t); err == nil {
		t.Fatalf("resume did not stop at B:\n%s", human)
	}
	epoch := c.state(t).Epoch
	testkit.WriteFile(t, c.tmp, "lib.txt", "value = 2\nname = new\n")
	testkit.GitIn(t, c.tmp, "add", "lib.txt")
	testkit.GitIn(t, c.tmp, "-c", "core.editor=true", "rebase", "--continue")
	// A marker that is not what the plan expects: the layer check refuses.
	testkit.GitIn(t, c.main, "update-ref", wtsync.StackMapRef(epoch, 2), c.tips["e1"])
	rebased := testkit.GitOut(t, c.tmp, "rev-parse", "HEAD")
	res, human, err := c.resume(t)
	if err == nil || !strings.Contains(err.Error(), "no layer moved") {
		t.Fatalf("resume: %v, want no layer moved\n%s", err, human)
	}
	if p := synccmdtest.Participant(t, res, gittest.EditTmp); p.Result != syncrun.ResultRestored || deref(p.After) != c.tips[gittest.EditTmp] {
		t.Errorf("result %s after %s, want restored at the old tip", p.Result, deref(p.After))
	}
	for _, b := range c.branches {
		if got := testkit.GitOut(t, c.main, "rev-parse", b); got != c.tips[b] {
			t.Errorf("%s is at %s, want %s", b, got, c.tips[b])
		}
	}
	if got := testkit.GitOut(t, c.tmp, "status", "--porcelain", "--untracked-files=all"); got != c.status {
		t.Errorf("status %q, want %q", got, c.status)
	}
	ref, _ := keptRef(t, human)
	if got := testkit.GitOut(t, c.main, "rev-parse", ref); got != rebased {
		t.Errorf("%s holds %s, want the rebased line %s", ref, got, rebased)
	}
	// The wrong mark gets no command and no entry in the map; the others do.
	if !strings.Contains(human, "e2: "+c.tips["e2"]+" → unresolved: ") {
		t.Errorf("e2 is not left unresolved:\n%s", human)
	}
	var mapped []string
	for _, r := range strings.Fields(testkit.GitOut(t, c.main, "for-each-ref", "--format=%(refname)", ref+"-layers")) {
		mapped = append(mapped, strings.TrimPrefix(r, ref+"-layers/"))
	}
	if want := []string{"e1", "e3", "e4"}; !slices.Equal(mapped, want) {
		t.Errorf("the map holds %q, want %q", mapped, want)
	}
}

func (c *editCase) handedOverAtCheck(t *testing.T) bool {
	t.Helper()
	st, ok, err := wtsync.ReadState(c.gitDir)
	return err == nil && ok && st.Check != nil
}

// editStopAtB runs the case to B's conflict and resolves it, so the next
// step is a person's own continue.
func (c *editCase) toResolvedB(t *testing.T) {
	t.Helper()
	if _, human, err := c.run(t, c.s.A); err == nil {
		t.Fatalf("the run did not stop:\n%s", human)
	}
	c.amendA(t, nil)
	if _, human, err := c.resume(t); err == nil {
		t.Fatalf("resume did not stop at B:\n%s", human)
	}
	testkit.WriteFile(t, c.tmp, "lib.txt", "value = 2\nname = new\n")
	testkit.GitIn(t, c.tmp, "add", "lib.txt")
}

// The line is not put back over tracked changes: a staged version and a
// different working one, left by a deferred step that failed, stay exactly
// as they are, the line stays rebased with what it came to pinned, and undo
// is named.
func TestSyncResumeOfAnEditDoesNotPutTheLineBackOverTrackedChanges(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration: a stack over real repositories and worktrees")
	}
	c := newEditCaseWith(t, false, "defer:\n  - run: printf staged > readme.txt && git add readme.txt && printf work > readme.txt && exit 1\n")
	c.toResolvedB(t)
	epoch := c.state(t).Epoch
	testkit.GitIn(t, c.tmp, "-c", "core.editor=true", "rebase", "--continue")
	testkit.GitIn(t, c.main, "update-ref", wtsync.StackMapRef(epoch, 2), c.tips["e1"])
	rebased := testkit.GitOut(t, c.tmp, "rev-parse", "HEAD")
	_, human, err := c.resume(t)
	if err == nil || !strings.Contains(err.Error(), "no layer moved") {
		t.Fatalf("resume: %v, want no layer moved\n%s", err, human)
	}
	if got := testkit.GitOut(t, c.tmp, "rev-parse", "HEAD"); got != rebased {
		t.Errorf("the line is at %s, want it left rebased at %s", got, rebased)
	}
	if got := testkit.GitOut(t, c.tmp, "show", ":readme.txt"); got != "staged" {
		t.Errorf("the staged readme.txt is %q, want staged", got)
	}
	if b, _ := os.ReadFile(filepath.Join(c.tmp, "readme.txt")); string(b) != "work" {
		t.Errorf("the working readme.txt is %q, want work", b)
	}
	ref, _ := keptRef(t, human)
	if got := testkit.GitOut(t, c.main, "rev-parse", ref); got != rebased {
		t.Errorf("%s holds %s, want %s", ref, got, rebased)
	}
	if !strings.Contains(human, "wt sync undo "+gittest.EditTmp) {
		t.Errorf("undo is not named:\n%s", human)
	}
}

// Codex's case through a stop no handover recorded: the person goes on by
// hand from the handover at two.txt to four.txt, resolves it and also
// truncates lib.txt. Only the files that pick really conflicted on are the
// person's; lib.txt is held to the replay and refused.
func TestSyncRebaseStackEditHoldsFilesStagedAtAStopReachedByHand(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration: a stack over real repositories and worktrees")
	}
	c := newEditCase(t, true)
	if _, human, err := c.run(t, c.s.A); err == nil {
		t.Fatalf("the run did not stop:\n%s", human)
	}
	c.amendA(t, map[string]string{"two.txt": "mine\n", "four.txt": "mine\n"})
	if _, human, err := c.resume(t); err == nil || !slices.Contains(c.state(t).Left, "two.txt") {
		t.Fatalf("resume did not stop at two.txt: %v\n%s", err, human)
	}
	testkit.WriteFile(t, c.tmp, "two.txt", "two\n")
	testkit.GitIn(t, c.tmp, "add", "two.txt")
	if _, err := gittest.Try(t, c.tmp, "-c", "core.editor=true", "rebase", "--continue"); err == nil {
		t.Fatal("the continue did not stop at four.txt")
	}
	testkit.WriteFile(t, c.tmp, "four.txt", "four\n")
	testkit.WriteFile(t, c.tmp, "lib.txt", "value = 2\n")
	testkit.GitIn(t, c.tmp, "add", "four.txt", "lib.txt")
	_, human, err := c.resume(t)
	if err == nil || !strings.Contains(human, "lib.txt") {
		t.Fatalf("resume: %v, want a refusal naming lib.txt\n%s", err, human)
	}
	c.back(t)
}

// A resume cut short after it took the amend that fixed the edited
// commit's check, before any handover recorded it: the next resume reads
// that amend from the sequencer, not the first one the handover names.
func TestSyncResumeCutShortAfterTheCheckFixStillKnowsTheLatestAmend(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration: a stack over real repositories and worktrees")
	}
	c := newEditCaseWith(t, false, "each_commit:\n  - run: test ! -f lib.txt || test -f lib.ok\n")
	if _, human, err := c.run(t, c.s.A); err == nil {
		t.Fatalf("the run did not stop:\n%s", human)
	}
	c.amendA(t, nil)
	if _, human, err := c.resume(t); err == nil || !c.handedOverAtCheck(t) {
		t.Fatalf("resume did not stop at A's check: %v\n%s", err, human)
	}
	testkit.WriteFile(t, c.tmp, "lib.ok", "ok\n")
	testkit.GitIn(t, c.tmp, "add", "lib.ok")
	testkit.GitIn(t, c.tmp, "commit", "-q", "--amend", "--no-edit", "--no-verify")
	again := testkit.GitOut(t, c.tmp, "rev-parse", "HEAD")
	// What the cut-short resume did: the note, then on past the check to B.
	if err := os.WriteFile(filepath.Join(c.gitDir, "rebase-merge", "wt-sync-amended"), []byte(again+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := gittest.Try(t, c.tmp, "-c", "core.editor=true", "rebase", "--continue"); err == nil {
		t.Fatal("the continue did not stop at B")
	}
	testkit.WriteFile(t, c.tmp, "lib.txt", "value = 2\nname = new\n")
	testkit.GitIn(t, c.tmp, "add", "lib.txt")
	done, human, err := c.resume(t)
	if err != nil {
		t.Fatalf("resume: %v\n%s", err, human)
	}
	if e := synccmdtest.Participant(t, done, gittest.EditTmp).Stack.Edit; e == nil || e.Amended != again {
		t.Errorf("edit %+v, want amended %s", e, again)
	}
}

// A file the one reference merge cannot merge is held to the replay entry
// for entry: an executable bit, or a symlink with the same bytes, is not
// the file the replay gives.
func TestSyncRebaseStackEditHoldsTheModeAndTypeOfAReplayedFile(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration: a stack over real repositories and worktrees")
	}
	for name, change := range map[string]func(t *testing.T, dir string){
		"executable": func(t *testing.T, dir string) {
			testkit.GitIn(t, dir, "update-index", "--chmod=+x", "lib.txt")
			if err := os.Chmod(filepath.Join(dir, "lib.txt"), 0o755); err != nil {
				t.Fatal(err)
			}
		},
		"symlink": func(t *testing.T, dir string) {
			path := filepath.Join(dir, "lib.txt")
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink("value = 2\nname = new\n", path); err != nil {
				t.Fatal(err)
			}
			testkit.GitIn(t, dir, "add", "lib.txt")
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c := newEditCase(t, true)
			if _, human, err := c.run(t, c.s.A); err == nil {
				t.Fatalf("the run did not stop:\n%s", human)
			}
			c.amendA(t, map[string]string{"four.txt": "mine\n"})
			if _, human, err := c.resume(t); err == nil || !slices.Contains(c.state(t).Left, "four.txt") {
				t.Fatalf("resume did not stop at four.txt: %v\n%s", err, human)
			}
			testkit.WriteFile(t, c.tmp, "four.txt", "four\n")
			testkit.GitIn(t, c.tmp, "add", "four.txt")
			change(t, c.tmp)
			_, human, err := c.resume(t)
			if err == nil || !strings.Contains(human, "lib.txt") {
				t.Fatalf("resume: %v, want a refusal naming lib.txt\n%s", err, human)
			}
			c.back(t)
		})
	}
}
