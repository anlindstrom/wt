package syncfix

import (
	"bytes"
	"io"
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

// The way out of a stop at a moved hunk makes a fixup the next look folds into
// the commit named, though another commit of the line has that commit's
// subject.
func TestTheRetargetRemedyNamesACommitThatSharesItsSubject(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration: a stack over real repositories and worktrees")
	}
	var tmp string
	ctx, _ := synccmdtest.OpenLine(t, func(main, wtDir string) {
		commit := func(msg, rel, content string) {
			gittest.WriteFile(t, filepath.Join(main, rel), content)
			gittest.Git(t, main, "add", "-A")
			gittest.Git(t, main, "commit", "-q", "--no-verify", "-m", msg)
		}
		commit("base", ".wt-sync.yaml", synccmdtest.StackYAML)
		gittest.Git(t, main, "checkout", "-q", "-b", "tmp/twin")
		commit("feat: a", "a.txt", "a\n")
		gittest.Git(t, main, "branch", "low1")
		commit("feat: c", "t.txt", "one\n")
		commit("feat: c", "c.txt", "c\n")
		commit("fixup! feat: a", "t.txt", "one\ntwo\n")
		gittest.Git(t, main, "checkout", "-q", "main")
		gittest.Git(t, main, "remote", "add", "origin", main)
		gittest.Git(t, main, "fetch", "-q", "origin")
		tmp = filepath.Join(wtDir, "tmp_twin")
		gittest.Git(t, main, "worktree", "add", "-q", tmp, "tmp/twin")
	})
	main := ctx.Repo.MainRoot
	needs := testkit.GitOut(t, main, "rev-parse", "tmp/twin~2")
	_, out, err := synccmdtest.StackRun(t, ctx, "tmp/twin", runAt(605, &synccmd.StackOptions{Autosquash: true}))
	if err == nil || !strings.Contains(err.Error(), "needs you") {
		t.Fatalf("run: err %v, want the fixup handed over\n%s", err, out)
	}
	remedy := regexp.MustCompile(`(wt sync fixup|git commit --fixup=)\s*([0-9a-f]{7,})`).FindStringSubmatch(out)
	if remedy == nil {
		t.Fatalf("the stop prints no command:\n%s", out)
	}
	opts := noResumeAgents()
	if _, err := syncUndoJSON(t, ctx, "tmp/twin", UndoOptions{VerbOptions: opts.VerbOptions}); err != nil {
		t.Fatal(err)
	}
	// The hunk taken out of the fixup it was in, and staged.
	testkit.GitIn(t, tmp, "reset", "-q", "HEAD~1")
	testkit.GitIn(t, tmp, "add", "t.txt")
	if remedy[1] == "wt sync fixup" {
		var made bytes.Buffer
		if err := synccmd.SyncFixup(openLineAt(t, tmp), synccmd.FixupOptions{Rev: remedy[2]}, &made); err != nil {
			t.Fatalf("%s %s: %v\n%s", remedy[1], remedy[2], err, made.String())
		}
	} else {
		testkit.GitIn(t, tmp, "commit", "-q", "--no-verify", "--fixup="+remedy[2])
	}

	look := synccmdtest.OverviewJSONWith(t, ctx, synccmd.SyncOptions{NoFetch: true, Stack: &synccmd.StackLook{Work: "tmp/twin", Autosquash: true}})
	if f := look.Fold; f != nil && f.Refusal != nil {
		t.Fatalf("the look after the remedy refuses the fold: %s", *f.Refusal)
	}
	if f := look.Fold; f == nil || len(f.Folds) != 1 || f.Folds[0].Target != needs {
		t.Fatalf("the look after the remedy: fold %+v, want one fixup into %s", f, needs)
	}
	if _, out, err := synccmdtest.StackRun(t, ctx, "tmp/twin", runAt(606, &synccmd.StackOptions{Autosquash: true})); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if got := testkit.GitOut(t, tmp, "show", "HEAD~1:t.txt"); got != "one\ntwo" {
		t.Errorf("t.txt in the commit named is %q", got)
	}
	if got := testkit.GitOut(t, tmp, "log", "--format=%s", "-3"); got != "feat: c\nfeat: c\nfeat: a" {
		t.Errorf("the folded line ends %q", got)
	}
}

// Where two hunks of a fixup need different commits, a dropped line is sent to
// the commit its own hunk needs.
func TestResumeSendsADroppedLineToTheCommitItsHunkNeeds(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration: a stack over real repositories and worktrees")
	}
	ctx, tmp := remedyLine(t, "main",
		[]string{"feat: a", "a.txt", "a\n"},
		[]string{"feat: t", "t.txt", "one\n"},
		[]string{"feat: u", "u.txt", "u\n"},
		[]string{"fixup! feat: a", "t.txt", "one\ntwo\n", "u.txt", "u\nu2\n"})
	main := ctx.Repo.MainRoot
	first := testkit.GitOut(t, main, "rev-parse", "tmp/fix~2")
	second := testkit.GitOut(t, main, "rev-parse", "tmp/fix~1")
	if _, out, err := synccmdtest.StackRun(t, ctx, "tmp/fix", runAt(607, &synccmd.StackOptions{Autosquash: true})); err == nil || !strings.Contains(err.Error(), "needs you") {
		t.Fatalf("run: err %v, want the fixup handed over\n%s", err, out)
	}
	resolve, _ := stopTools(t, tmp)
	resolve("t.txt", "one\ntwo\n")
	resolve("u.txt", "u\n")
	opts := noResumeAgents()
	opts.Push = syncrun.PushNever
	_, err := syncResumeJSON(t, ctx, "tmp/fix", opts)
	if err == nil || !strings.Contains(err.Error(), "the resolution drops 1 line of") {
		t.Fatalf("resume: err %v, want the dropped line refused", err)
	}
	if !strings.Contains(err.Error(), "wt sync fixup "+second) || strings.Contains(err.Error(), first) {
		t.Errorf("resume: %v, want the command for %s alone, not %s", err, second, first)
	}
}

// In a fold --onto an older branch the commit a hunk needs may be one trunk
// has, which wt sync fixup does not take: the command printed makes the fixup
// the same fold takes.
func TestTheRetargetRemedyTakesACommitTrunkAlreadyHas(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration: a stack over real repositories and worktrees")
	}
	retargetOntoRelease(t, 608, "feat: t",
		[]string{"feat: a", "a.txt", "a\n"},
		[]string{"feat: t", "t.txt", "one\n"},
		[]string{"feat: b", "b.txt", "b\n"},
		[]string{"fixup! feat: a", "t.txt", "one\ntwo\n"})
}

// retargetOntoRelease folds remedyLine's steps onto release, where the last,
// a fixup of a hunk to t.txt, stops ahead of the step that adds that file. It
// follows the stop's command and folds again: the hunk lands in that step.
func retargetOntoRelease(t *testing.T, nanos int64, trunkTip string, steps ...[]string) {
	t.Helper()
	ctx, tmp := remedyLine(t, trunkTip, steps...)
	main := ctx.Repo.MainRoot
	run := func(nanos int64) (string, error) {
		opts := runAt(nanos, &synccmd.StackOptions{Autosquash: true})
		opts.Onto = "release"
		_, out, err := synccmdtest.StackRun(t, ctx, "tmp/fix", opts)
		return out, err
	}
	out, err := run(nanos)
	if err == nil || !strings.Contains(err.Error(), "needs you") {
		t.Fatalf("run: err %v, want the fixup handed over\n%s", err, out)
	}
	remedy := regexp.MustCompile(`\(stage it, then (.*)\) and run again`).FindStringSubmatch(out)
	if remedy == nil {
		t.Fatalf("the stop prints no command:\n%s", out)
	}
	if _, err := syncUndoJSON(t, ctx, "tmp/fix", UndoOptions{VerbOptions: noResumeAgents().VerbOptions}); err != nil {
		t.Fatal(err)
	}
	testkit.GitIn(t, tmp, "reset", "-q", "HEAD~1")
	testkit.GitIn(t, tmp, "add", "t.txt")
	if rev, ok := strings.CutPrefix(remedy[1], "wt sync fixup "); ok {
		var made bytes.Buffer
		if err := synccmd.SyncFixup(openLineAt(t, tmp), synccmd.FixupOptions{Rev: rev}, &made); err != nil {
			t.Fatalf("%s: %v\n%s", remedy[1], err, made.String())
		}
	} else {
		cmd := exec.Command("sh", "-c", remedy[1]+" --no-verify -q")
		cmd.Dir = tmp
		if got, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%s: %v\n%s", remedy[1], err, got)
		}
	}
	if out, err := run(nanos + 100); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	var want []string
	for _, step := range slices.Backward(steps[:len(steps)-1]) {
		want = append(want, step[0])
	}
	if got := testkit.GitOut(t, main, "log", "--format=%s", "release..tmp/fix"); got != strings.Join(want, "\n") {
		t.Errorf("the folded line is %q", got)
	}
	adds := testkit.GitOut(t, tmp, "log", "--format=%H", "--diff-filter=A", "release..HEAD", "--", "t.txt")
	if got := testkit.GitOut(t, tmp, "show", adds+":t.txt"); got != "one\ntwo" {
		t.Errorf("t.txt in the commit that adds it is %q", got)
	}
}

// remedyLine is branch tmp/fix in its own worktree, one commit for each step,
// a subject and then pairs of file and content. The commits up to the first
// named trunkTip are trunk's too, none when it names main; release is the
// base under them all, and the layer low1 is below the last step.
func remedyLine(t *testing.T, trunkTip string, steps ...[]string) (ctx *kit.Context, tmp string) {
	t.Helper()
	ctx, _ = synccmdtest.OpenLine(t, func(main, wtDir string) {
		commit := func(msg string, files ...string) {
			for i := 0; i < len(files); i += 2 {
				gittest.WriteFile(t, filepath.Join(main, files[i]), files[i+1])
			}
			gittest.Git(t, main, "add", "-A")
			gittest.Git(t, main, "commit", "-q", "--no-verify", "-m", msg)
		}
		commit("base", ".wt-sync.yaml", synccmdtest.StackYAML)
		gittest.Git(t, main, "branch", "release")
		gittest.Git(t, main, "checkout", "-q", "-b", "tmp/fix")
		onTrunk := false
		for i, s := range steps {
			if i == len(steps)-1 {
				gittest.Git(t, main, "branch", "low1")
			}
			commit(s[0], s[1:]...)
			if s[0] == trunkTip && !onTrunk {
				onTrunk = true
				gittest.Git(t, main, "branch", "-f", "main", "HEAD")
			}
		}
		gittest.Git(t, main, "checkout", "-q", "main")
		gittest.Git(t, main, "remote", "add", "origin", main)
		gittest.Git(t, main, "fetch", "-q", "origin")
		tmp = filepath.Join(wtDir, "tmp_fix")
		gittest.Git(t, main, "worktree", "add", "-q", tmp, "tmp/fix")
	})
	return ctx, tmp
}

// Two dropped hunks that need one commit are both named, over one command.
func TestResumeNamesEveryDroppedHunkOfACommit(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration: a stack over real repositories and worktrees")
	}
	ctx, tmp := remedyLine(t, "main",
		[]string{"feat: a", "a.txt", "a\n"},
		[]string{"feat: t", "t.txt", "one\n", "u.txt", "u\n"},
		[]string{"fixup! feat: a", "t.txt", "one\ntwo\n", "u.txt", "u\nu2\n"})
	needs := testkit.GitOut(t, ctx.Repo.MainRoot, "rev-parse", "tmp/fix~1")
	if _, out, err := synccmdtest.StackRun(t, ctx, "tmp/fix", runAt(610, &synccmd.StackOptions{Autosquash: true})); err == nil || !strings.Contains(err.Error(), "needs you") {
		t.Fatalf("run: err %v, want the fixup handed over\n%s", err, out)
	}
	resolve, _ := stopTools(t, tmp)
	resolve("t.txt", "one\n")
	resolve("u.txt", "u\n")
	opts := noResumeAgents()
	opts.Push = syncrun.PushNever
	_, err := syncResumeJSON(t, ctx, "tmp/fix", opts)
	want := "move the hunks at t.txt:2, u.txt:2 into a fixup of " + needs[:7]
	if err == nil || !strings.Contains(err.Error(), want) || strings.Count(err.Error(), "wt sync fixup "+needs) != 1 {
		t.Errorf("resume: err %v, want %q and one command", err, want)
	}
}

// In a fold onto an older branch the commit needed may share its subject with
// a trunk commit the fold replays too, which wt sync fixup does not see.
func TestTheRetargetRemedyTakesASubjectSharedWithATrunkCommit(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration: a stack over real repositories and worktrees")
	}
	retargetOntoRelease(t, 611, "feat: t",
		[]string{"feat: a", "a.txt", "a\n"},
		[]string{"feat: t", "c.txt", "c\n"},
		[]string{"feat: t", "t.txt", "one\n"},
		[]string{"fixup! feat: a", "t.txt", "one\ntwo\n"})
}

// A handover an older wt saved names no git command for a commit trunk has:
// resume works it out for the stop at hand and for the stops after it.
func TestResumeOffersTheGitCommandForSavedGapsWithout(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration: a stack over real repositories and worktrees")
	}
	ctx, tmp := remedyLine(t, "feat: u",
		[]string{"feat: a", "a.txt", "a\n"},
		[]string{"feat: t", "t.txt", "one\n"},
		[]string{"feat: u", "u.txt", "u\n"},
		[]string{"fixup! feat: a", "u.txt", "u\nu2\n"},
		[]string{"fixup! feat: a", "t.txt", "one\ntwo\n"})
	run := runAt(612, &synccmd.StackOptions{Autosquash: true})
	run.Onto = "release"
	if _, out, err := synccmdtest.StackRun(t, ctx, "tmp/fix", run); err == nil || !strings.Contains(err.Error(), "needs you") {
		t.Fatalf("run: err %v, want the first fixup handed over\n%s", err, out)
	}
	resolve, state := stopTools(t, tmp)
	gitDir, err := wtsync.GitDir(tmp)
	if err != nil {
		t.Fatal(err)
	}
	dropByGit(t, wtsync.StatePath(gitDir))
	dropByGit(t, filepath.Join(ctx.Repo.MainRoot, ".git", "wt-sync-stack", "612.json"))
	opts := noResumeAgents()
	opts.Push = syncrun.PushNever
	resolve("u.txt", "u\n")
	_, err = syncResumeJSON(t, ctx, "tmp/fix", opts)
	if want := "(stage it, then git commit -m 'fixup! feat: u')"; err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("resume: err %v, want the drop refused with %q", err, want)
	}
	resolve("u.txt", "u\nu2\n")
	var out bytes.Buffer
	if err := SyncResume(ctx, "tmp/fix", opts, &out); err == nil || !strings.Contains(err.Error(), "needs you") {
		t.Fatalf("resume: err %v, want the second fixup handed over\n%s", err, out.String())
	}
	if want := "(stage it, then git commit -m 'fixup! feat: t') and run again"; !strings.Contains(out.String(), want) {
		t.Errorf("resume lacks %q:\n%s", want, out.String())
	}
	if st := state(); len(st.Context) != 1 || st.Context[0].ByGit == "" {
		t.Errorf("the second stop keeps %+v", st.Context)
	}
}

// dropByGit rewrites the JSON file at path without the git command of any gap,
// as a wt before it wrote the file.
func dropByGit(t *testing.T, path string) {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	without := regexp.MustCompile(`,\s*"byGit":\s*"(\\.|[^"\\])*"`).ReplaceAll(b, nil)
	if bytes.Equal(without, b) {
		t.Fatalf("%s holds no git command to take out", path)
	}
	gittest.WriteFile(t, path, string(without))
	asAnOlderWtWroteIt(t, path)
}

func openLineAt(t *testing.T, dir string) *kit.Context {
	t.Helper()
	ctx, err := kit.Open(dir, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	return ctx
}
