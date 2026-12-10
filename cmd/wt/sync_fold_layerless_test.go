package main

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/anlindstrom/wt/internal/commands/synccmd"
	"github.com/anlindstrom/wt/internal/commands/synccmd/synccmdtest"
	"github.com/anlindstrom/wt/internal/commands/testkit"
	"github.com/anlindstrom/wt/internal/gittest"
	"github.com/anlindstrom/wt/internal/wtsync"
)

const work = synccmdtest.LayerlessWork

func layerless(t *testing.T, yaml string, fixups bool) *synccmdtest.Layerless {
	t.Helper()
	if testing.Short() {
		t.Skip("integration: real repositories and worktrees")
	}
	builtWt(t) // built from the package directory, before leaving it
	l := synccmdtest.LayerlessLine(t, yaml, fixups)
	t.Chdir(l.Main)
	return l
}

// runPrinted runs the command of the look's run line in a shell, with flags.
func runPrinted(t *testing.T, dir, look, flags string) (string, int) {
	t.Helper()
	m := printedCommand.FindStringSubmatch(look)
	if m == nil {
		t.Fatalf("the look prints no fold command on its own line:\n%s", look)
	}
	cmd := exec.Command("sh", "-c", `"$0" `+m[1]+" "+flags, builtWt(t))
	cmd.Dir = dir
	cmd.Env = childEnv(t.TempDir())
	out, _ := cmd.CombinedOutput()
	return string(out), cmd.ProcessState.ExitCode()
}

func wtRun(args ...string) (string, error) {
	out, err := runStreams(args...)
	if err != nil {
		out += err.Error()
	}
	return out, err
}

var printedCommand = regexp.MustCompile(`(?m)^  run     wt (sync rebase .*)$`)

// snapshot is every ref, the worktrees, the line's status and every tracked
// file of the line with what is in it.
func snapshot(t *testing.T, l *synccmdtest.Layerless) string {
	t.Helper()
	s := testkit.GitOut(t, l.Main, "for-each-ref") + testkit.GitOut(t, l.Main, "worktree", "list", "--porcelain") +
		testkit.GitOut(t, l.Path, "--no-optional-locks", "status", "--porcelain")
	for _, entry := range strings.Split(testkit.GitOut(t, l.Path, "ls-files", "-s"), "\n") {
		_, file, _ := strings.Cut(entry, "\t")
		data, err := os.ReadFile(filepath.Join(l.Path, file))
		if err != nil {
			t.Fatal(err)
		}
		s += fmt.Sprintf("\n%s %x", entry, sha256.Sum256(data))
	}
	return s
}

func tip(t *testing.T, l *synccmdtest.Layerless, rev string) string {
	t.Helper()
	return testkit.GitOut(t, l.Main, "rev-parse", rev)
}

// The looks and the run of the printed command check the same commits holding
// the same patches, and the fold stays on the line's own base.
func TestLayerlessFoldLookAndRunVisitTheSameCommits(t *testing.T) {
	// In its own process: runs wt in this process, from a directory it changes to.
	if gittest.OwnProcess(t) {
		return
	}
	log := filepath.Join(t.TempDir(), "visits")
	l := layerless(t, "each_commit:\n  - run: |\n      { git log -1 --format='== %s'; git diff HEAD~1 HEAD; } >> "+log+"\n", true)
	base := tip(t, l, work+"~13")
	tree := tip(t, l, work+"^{tree}")
	visits := func() string {
		data, err := os.ReadFile(log)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(log); err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	before := snapshot(t, l)
	human, err := wtRun("sync", work, "--stack", "--autosquash", "--each-commit=targets")
	if err != nil {
		t.Fatal(human)
	}
	looked := visits()
	out, err := wtRun("sync", work, "--stack", "--autosquash", "--each-commit=targets", "--json")
	if err != nil {
		t.Fatal(out)
	}
	if got := visits(); got != looked {
		t.Errorf("the JSON look visited\n%s\nthe human look\n%s", got, looked)
	}
	if got := snapshot(t, l); got != before {
		t.Errorf("a look wrote:\n%s\nwas\n%s", got, before)
	}
	for subject, patch := range map[string]string{"feat: parse": "+p1\n+p2", "feat: retry": "+r1\n+r2"} {
		_, after, ok := strings.Cut(looked, "== "+subject+"\n")
		visit, _, _ := strings.Cut(after, "\n== ")
		if !ok || !strings.Contains(visit, patch) {
			t.Errorf("the visit at %s lacks %q:\n%s", subject, patch, looked)
		}
	}
	if !strings.Contains(looked, "== feat: filler 9\n") {
		t.Errorf("the tip was not visited:\n%s", looked)
	}
	if run, code := runPrinted(t, l.Main, human, "--no-push --yes"); code != 0 {
		t.Fatal(run)
	}
	if got := visits(); got != looked {
		t.Errorf("the run visited\n%s\nthe look\n%s", got, looked)
	}
	if got := tip(t, l, work+"~11"); got != base {
		t.Errorf("the line left its base: %s, was %s", got, base)
	}
	if got := tip(t, l, work+"^{tree}"); got != tree {
		t.Errorf("the line's tree changed")
	}
}

// A fold with no check, lift or layer step has no other reason to edit git's
// list; the targets look still folds.
func TestLayerlessTargetsLookWithNoVisit(t *testing.T) {
	// In its own process: runs wt in this process, from a directory it changes to.
	if gittest.OwnProcess(t) {
		return
	}
	l := layerless(t, "", true)
	old := tip(t, l, work)
	out, err := wtRun("sync", work, "--stack", "--autosquash", "--each-commit=targets")
	if err != nil || strings.Contains(out, "refused") {
		t.Fatalf("%v\n%s", err, out)
	}
	if out, err = wtRun("sync", work, "--stack", "--autosquash", "--each-commit=targets", "--json"); err != nil {
		t.Fatal(out)
	}
	if out, err = wtRun("sync", "rebase", work, "--stack", "--autosquash", "--each-commit=targets", "--no-push", "--yes"); err != nil {
		t.Fatal(out)
	}
	if tip(t, l, work) == old {
		t.Errorf("nothing folded:\n%s", out)
	}
}

func TestLayerlessFoldSelection(t *testing.T) {
	// In its own process: runs wt in this process, from a directory it changes to.
	if gittest.OwnProcess(t) {
		return
	}
	l := layerless(t, "", true)
	for args, want := range map[string]string{
		"--autosquash": "--autosquash needs --stack: wt sync rebase <work> --stack --autosquash folds the line in place, layers or none",
	} {
		if out, err := wtRun("sync", "rebase", work, args, "--yes"); err == nil || !strings.Contains(out, want) {
			t.Errorf("%s: %v\n%s", args, err, out)
		}
	}
	testkit.GitIn(t, l.Main, "worktree", "add", "-q", "-b", "tmp/other", filepath.Join(filepath.Dir(l.Path), "tmp_other"), "main~1")
	other := tip(t, l, "tmp/other")
	for _, works := range [][]string{{}, {work, "tmp/other"}} {
		args := append(append([]string{"sync", "rebase"}, works...), "--stack", "--autosquash", "--yes")
		if out, err := wtRun(args...); err == nil {
			t.Errorf("%v was taken:\n%s", works, out)
		}
	}
	// With a layer, the named line folds and its layer moves; the worktree
	// beside it stays.
	testkit.GitIn(t, l.Main, "branch", "layer-a", work+"~2")
	layer := tip(t, l, "layer-a")
	if out, err := wtRun("sync", "rebase", work, "--stack", "--autosquash", "--no-push", "--yes"); err != nil {
		t.Fatal(out)
	}
	if tip(t, l, "layer-a") == layer || tip(t, l, "tmp/other") != other {
		t.Errorf("layer-a %s, tmp/other %s", tip(t, l, "layer-a"), tip(t, l, "tmp/other"))
	}
}

type lookJSON struct {
	Error *string `json:"error"`
	Needs []struct {
		Need   string `json:"need"`
		Probed bool   `json:"probed"`
	} `json:"needs"`
	Fold *struct {
		Refusal *string `json:"refusal"`
	} `json:"fold"`
}

// refusedAlike holds the human look, the JSON look and the run to one refusal,
// which writes nothing, local trunk behind its remote included.
func refusedAlike(t *testing.T, l *synccmdtest.Layerless, why string, flags ...string) {
	t.Helper()
	testkit.GitIn(t, l.Main, "update-ref", "refs/heads/main", "origin/main")
	remote := filepath.Join(t.TempDir(), "origin.git")
	testkit.GitIn(t, l.Main, "init", "-q", "--bare", remote)
	testkit.GitIn(t, l.Main, "push", "-q", remote, "main")
	testkit.GitIn(t, l.Main, "remote", "set-url", "origin", remote)
	testkit.GitIn(t, l.Main, "checkout", "-q", "--detach")
	testkit.GitIn(t, l.Main, "update-ref", "refs/heads/main", "origin/main~1")
	before := snapshot(t, l)
	stack := append([]string{"--stack", "--autosquash"}, flags...)
	human, err := wtRun(append([]string{"sync", work}, stack...)...)
	if !strings.Contains(human, why) || strings.Contains(human, "folds the line") {
		t.Errorf("the look: %v\n%s", err, human)
	}
	out, err := runStreams(append(append([]string{"sync", work}, stack...), "--json")...)
	var o lookJSON
	if uerr := json.Unmarshal([]byte(out), &o); uerr != nil {
		t.Fatalf("%v %v\n%s", err, uerr, out)
	}
	testkit.ValidateJSON(t, "sync", []byte(out))
	switch {
	case o.Fold != nil && o.Fold.Refusal != nil && strings.Contains(*o.Fold.Refusal, why):
		if err != nil {
			t.Errorf("a refusal in fold ends %v", err)
		}
	case o.Fold == nil && o.Error != nil && strings.Contains(*o.Error, why):
		if err == nil {
			t.Errorf("a refusal in error ends well")
		}
	default:
		t.Errorf("the JSON look: %v\n%s", err, out)
	}
	for _, n := range o.Needs {
		if n.Probed {
			t.Errorf("a refused look probed %s", n.Need)
		}
	}
	run, err := wtRun(append(append([]string{"sync", "rebase", work}, stack...), "--no-push", "--yes")...)
	if err == nil || !strings.Contains(run, why) || !strings.Contains(run, "nothing is rebased") {
		t.Errorf("the run: %v\n%s", err, run)
	}
	// The run fetched; nothing else may differ.
	if got := snapshot(t, l); got != before {
		t.Errorf("a refused run wrote:\n%s\nwas\n%s", got, before)
	}
	if records, _ := filepath.Glob(filepath.Join(l.Main, ".git", "wt-sync-stack", "*")); len(records) > 0 {
		t.Errorf("a record was written: %v", records)
	}
}

func TestLayerlessFoldRefusals(t *testing.T) {
	// In its own process: runs wt in this process, from a directory it changes to.
	if gittest.OwnProcess(t) {
		return
	}
	const need = "defer:\n  - run: 'true'\n    needs: [docker]\n"
	for name, c := range map[string]struct {
		yaml, subject, why string
		fixups             bool
		flags              []string
	}{
		"no marker":              {yaml: need, why: "nothing to fold on tmp/line"},
		"move":                   {yaml: need, subject: "move! feat: x", fixups: true, why: "a move! commit on a line with no layer branch"},
		"onto":                   {yaml: need, fixups: true, why: "does not take --onto", flags: []string{"--onto", "main"}},
		"onto with a move":       {yaml: need, subject: "move! feat: x", fixups: true, why: "does not take --onto", flags: []string{"--onto", "main"}},
		"onto, nothing to fold ": {yaml: need, why: "does not take --onto", flags: []string{"--onto", "main"}},
	} {
		t.Run(name, func(t *testing.T) {
			l := layerless(t, c.yaml, c.fixups)
			if c.subject != "" {
				testkit.GitIn(t, l.Path, "commit", "-q", "--no-verify", "--allow-empty", "-m", c.subject)
			}
			refusedAlike(t, l, c.why, c.flags...)
		})
	}
}

// The targets look of a refused --onto: its exit status, and where the JSON
// says why. With no move! commit there is no fold to hold it.
func TestLayerlessTargetsLookOntoRefusals(t *testing.T) {
	// In its own process: runs wt in this process, from a directory it changes to.
	if gittest.OwnProcess(t) {
		return
	}
	for name, c := range map[string]struct {
		subject, why string
		code         int
		inFold       bool
	}{
		"fixups only": {why: wtsync.TargetsRefusal(false), code: 2},
		"move":        {subject: "move! feat: x", why: "does not take --onto", code: 1, inFold: true},
		"order":       {subject: "order! x", why: "does not take --onto", code: 1, inFold: true},
	} {
		t.Run(name, func(t *testing.T) {
			l := layerless(t, "", true)
			if c.subject != "" {
				testkit.GitIn(t, l.Path, "commit", "-q", "--no-verify", "--allow-empty", "-m", c.subject)
			}
			args := []string{"sync", work, "--stack", "--autosquash", "--onto", "main", "--each-commit=targets"}
			stdout, stderr, code := split(t, l.Main, t.TempDir(), args...)
			if code != c.code || !strings.Contains(stdout+stderr, c.why) {
				t.Errorf("exit %d\n%s%s", code, stdout, stderr)
			}
			stdout, stderr, code = split(t, l.Main, t.TempDir(), append(args, "--json")...)
			var o lookJSON
			if err := json.Unmarshal([]byte(stdout), &o); err != nil {
				t.Fatalf("%v\n%s%s", err, stdout, stderr)
			}
			testkit.ValidateJSON(t, "sync", []byte(stdout))
			inFold := o.Fold != nil && o.Fold.Refusal != nil && strings.Contains(*o.Fold.Refusal, c.why) && o.Error == nil
			inError := o.Fold == nil && o.Error != nil && strings.Contains(*o.Error, c.why)
			if code != c.code || inFold != c.inFold || inError == c.inFold {
				t.Errorf("--json exit %d\n%s", code, stdout)
			}
		})
	}
}

// A refusal of what is on a line with no layer is what both looks and the run
// say, tracked changes or not.
func TestLayerlessFoldRefusalComesBeforeADirtyWorktree(t *testing.T) {
	// In its own process: runs wt in this process, from a directory it changes to.
	if gittest.OwnProcess(t) {
		return
	}
	l := layerless(t, "", false)
	testkit.WriteFile(t, l.Path, "parse.txt", "dirty\n")
	human, _ := wtRun("sync", work, "--stack", "--autosquash")
	out, _ := runStreams("sync", work, "--stack", "--autosquash", "--json")
	var o lookJSON
	if err := json.Unmarshal([]byte(out), &o); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	run, _ := wtRun("sync", "rebase", work, "--stack", "--autosquash", "--yes")
	const why = "nothing to fold on tmp/line"
	if !strings.Contains(human, why) || strings.Contains(human, "tracked changes") || !strings.Contains(run, why) ||
		o.Fold == nil || o.Fold.Refusal == nil || !strings.Contains(*o.Fold.Refusal, why) {
		t.Errorf("look:\n%s\njson:\n%s\nrun:\n%s", human, out, run)
	}
}

// A fold the run refuses for its lock has its needs listed, none probed.
func TestLayerlessFoldHeldLockProbesNothing(t *testing.T) {
	// In its own process: runs wt in this process, from a directory it changes to.
	if gittest.OwnProcess(t) {
		return
	}
	l := layerless(t, "each_commit:\n  - run: 'true'\n    needs: [docker]\n", true)
	gitDir, err := wtsync.GitDir(l.Path)
	if err != nil {
		t.Fatal(err)
	}
	lock, err := wtsync.Acquire(gitDir, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = lock.Release() })
	out, _ := runStreams("sync", work, "--stack", "--autosquash", "--json")
	var o lookJSON
	if err := json.Unmarshal([]byte(out), &o); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if len(o.Needs) != 1 || o.Needs[0].Probed {
		t.Errorf("needs %+v\n%s", o.Needs, out)
	}
}

// Fixup advice on a line with a move! commit and no layer does not offer a
// flag that cannot fold it.
func TestLayerlessMoveOwnershipAdvice(t *testing.T) {
	// In its own process: runs wt in this process, from a directory it changes to.
	if gittest.OwnProcess(t) {
		return
	}
	l := layerless(t, "", false)
	testkit.GitIn(t, l.Path, "commit", "-q", "--no-verify", "--allow-empty", "-m", "move! feat: x")
	t.Chdir(l.Path)
	testkit.WriteFile(t, l.Path, "retry.txt", "r1\nr2\n")
	out, _ := wtRun("sync", "owner", "retry.txt:1-1", "--into", "HEAD~10")
	if strings.Contains(out, "--each-commit=targets") || !strings.Contains(out, "a move! commit on a line with no layer branch") {
		t.Errorf("%s", out)
	}
}

func TestLayerlessFoldBehindAndDivergedFromItsRemote(t *testing.T) {
	// In its own process: runs wt in this process, from a directory it changes to.
	if gittest.OwnProcess(t) {
		return
	}
	for name, diverged := range map[string]bool{"behind": false, "diverged": true} {
		t.Run(name, func(t *testing.T) {
			l := layerless(t, "", true)
			l.BareOrigin(t, true)
			// Made without the branch ever holding it, so no reflog does.
			theirs := testkit.GitOut(t, l.Main, "commit-tree", work+"^{tree}", "-p", work, "-m", "fixup! feat: parse")
			testkit.GitIn(t, l.Path, "push", "-q", "origin", theirs+":refs/heads/"+work)
			why, way := "behind its own remote", "merge --ff-only origin/tmp/line"
			if diverged {
				l.Commit(t, "fixup! feat: retry", "mine.txt", "mine\n")
				why, way = "this branch never had", "--allow-diverged"
			}
			old := tip(t, l, work)
			look, _ := wtRun("sync", work, "--stack", "--autosquash")
			out, _ := runStreams("sync", work, "--stack", "--autosquash", "--json")
			run, err := wtRun("sync", "rebase", work, "--stack", "--autosquash", "--no-push", "--yes")
			for what, said := range map[string]string{"look": look, "json": out, "run": run} {
				if !strings.Contains(said, why) || !strings.Contains(said, way) {
					t.Errorf("the %s:\n%s", what, said)
				}
			}
			if err == nil || tip(t, l, work) != old {
				t.Errorf("the run: %v", err)
			}
			if !diverged {
				return
			}
			if out, err := wtRun("sync", "rebase", work, "--stack", "--autosquash", "--allow-diverged", "--no-push", "--yes"); err != nil || tip(t, l, work) == old {
				t.Errorf("--allow-diverged: %v\n%s", err, out)
			}
		})
	}
}

func TestLayerlessFoldLooksReportAHeldLock(t *testing.T) {
	// In its own process: runs wt in this process, from a directory it changes to.
	if gittest.OwnProcess(t) {
		return
	}
	l := layerless(t, "", true)
	gitDir, err := wtsync.GitDir(l.Path)
	if err != nil {
		t.Fatal(err)
	}
	lock, err := wtsync.Acquire(gitDir, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = lock.Release() })
	human, _ := wtRun("sync", work, "--stack", "--autosquash")
	out, _ := runStreams("sync", work, "--stack", "--autosquash", "--json")
	var o synccmd.SyncOverview
	if err := json.Unmarshal([]byte(out), &o); err != nil {
		t.Fatal(err)
	}
	run, err := wtRun("sync", "rebase", work, "--stack", "--autosquash", "--yes")
	if !strings.Contains(human, "locked: ") || strings.Contains(human, "folds the line") {
		t.Errorf("the look:\n%s", human)
	}
	if o.Fold == nil || o.Fold.Refusal == nil || !strings.HasPrefix(*o.Fold.Refusal, "locked: ") {
		t.Errorf("--json: %s", out)
	}
	if err == nil || !strings.Contains(run, "locked: ") {
		t.Errorf("the run: %v\n%s", err, run)
	}
}

func TestLayerlessFoldPush(t *testing.T) {
	// In its own process: runs wt in this process, from a directory it changes to.
	if gittest.OwnProcess(t) {
		return
	}
	fold := func(t *testing.T) {
		out, err := wtRun("sync", "rebase", work, "--stack", "--autosquash", "--no-push", "--yes")
		if err != nil {
			t.Fatal(out)
		}
	}
	t.Run("the branch exists", func(t *testing.T) {
		l := layerless(t, "", true)
		bare := l.BareOrigin(t, true)
		fold(t)
		if out, err := wtRun("sync", "push", work, "--stack", "--yes"); err != nil {
			t.Fatal(out)
		}
		if got := testkit.GitOut(t, bare, "rev-parse", work); got != tip(t, l, work) {
			t.Errorf("origin is at %s", got)
		}
	})
	t.Run("stale lease", func(t *testing.T) {
		l := layerless(t, "", true)
		bare := l.BareOrigin(t, true)
		fold(t)
		testkit.GitIn(t, bare, "update-ref", "refs/heads/"+work, "refs/heads/main")
		theirs := testkit.GitOut(t, bare, "rev-parse", work)
		out, err := wtRun("sync", "push", work, "--stack", "--yes")
		if err == nil || testkit.GitOut(t, bare, "rev-parse", work) != theirs {
			t.Errorf("%v\n%s", err, out)
		}
		if _, ok, _ := wtsync.ReadPushRecord(l.Main, work); !ok {
			t.Errorf("the record is gone\n%s", out)
		}
	})
	t.Run("no remote branch", func(t *testing.T) {
		l := layerless(t, "", true)
		bare := l.BareOrigin(t, false)
		fold(t)
		out, err := wtRun("sync", "push", work, "--stack", "--yes")
		if got := testkit.GitOut(t, bare, "for-each-ref", "--format=%(refname)"); got != "refs/heads/main" {
			t.Fatalf("created without --push-line: %s %v\n%s", got, err, out)
		}
		if out, err = wtRun("sync", "push", work, "--stack", "--push-line", "--yes"); err != nil {
			t.Fatal(out)
		}
		if got := testkit.GitOut(t, bare, "rev-parse", work); got != tip(t, l, work) {
			t.Errorf("origin is at %s\n%s", got, out)
		}
	})
}

// A layer an earlier unpushed run moved, now off the line, goes with the push
// of the fold, and the fold's undo leaves the earlier record.
func TestLayerlessFoldKeepsAnEarlierPendingPush(t *testing.T) {
	// In its own process: runs wt in this process, from a directory it changes to.
	if gittest.OwnProcess(t) {
		return
	}
	for name, deleted := range map[string]bool{"layer stands": false, "layer deleted": true} {
		t.Run(name, func(t *testing.T) {
			l := layerless(t, "", true)
			testkit.GitIn(t, l.Main, "branch", "layer-a", work+"~2")
			l.BareOrigin(t, true)
			testkit.GitIn(t, l.Main, "push", "-q", "origin", "layer-a")
			if out, err := wtRun("sync", "rebase", work, "--stack", "--autosquash", "--no-push", "--yes"); err != nil {
				t.Fatal(out)
			}
			// Rebuilt without layer-a's tip on it, with a fixup to fold.
			testkit.GitIn(t, l.Path, "reset", "-q", "--hard", "layer-a~1")
			l.Commit(t, "feat: again", "again.txt", "a\n")
			l.Commit(t, "fixup! feat: parse", "parse.txt", "p1\np2\np3\n")
			old := tip(t, l, work)
			// --no-side-branches: layer-a now forks off the line, and stays.
			if out, err := wtRun("sync", "rebase", work, "--stack", "--autosquash", "--no-side-branches", "--no-push", "--yes"); err != nil {
				t.Fatal(out)
			}
			if deleted {
				testkit.GitIn(t, l.Main, "branch", "-D", "layer-a")
				out, err := wtRun("sync", "push", work, "--stack", "--dry-run")
				if err == nil || !strings.Contains(out, "layer-a is gone") {
					t.Errorf("%v\n%s", err, out)
				}
				return
			}
			out, err := wtRun("sync", "push", work, "--stack", "--dry-run")
			if err != nil || !strings.Contains(out, "layer-a") || !strings.Contains(out, work) {
				t.Errorf("%v\n%s", err, out)
			}
			if out, err = wtRun("sync", "undo", work); err != nil || tip(t, l, work) != old {
				t.Fatalf("%v\n%s", err, out)
			}
			if rec, ok, err := wtsync.ReadPushRecord(l.Main, work); err != nil || !ok {
				t.Errorf("the earlier record is gone: %+v %v", rec, err)
			}
		})
	}
}

// stopping is a layerless line whose second fixup conflicts when folded.
func stopping(t *testing.T, yaml string) *synccmdtest.Layerless {
	t.Helper()
	l := layerless(t, yaml, false)
	l.Commit(t, "feat: top", "retry.txt", "r1\ntop\n")
	l.Commit(t, "fixup! feat: retry", "retry.txt", "r1\ntop\nfixed\n")
	return l
}

func resolve(t *testing.T, l *synccmdtest.Layerless) {
	t.Helper()
	for i := 0; i < 4; i++ {
		if busy, _ := wtsync.RebaseInProgress(l.Path); !busy {
			return
		}
		testkit.WriteFile(t, l.Path, "retry.txt", "r1\ntop\nfixed\n")
		testkit.GitIn(t, l.Path, "add", "retry.txt")
		// A later stop is git's exit status 1.
		cmd := exec.Command("git", "-c", "core.editor=true", "rebase", "--continue")
		cmd.Dir = l.Path
		_ = cmd.Run()
	}
}

func handedOver(t *testing.T, l *synccmdtest.Layerless, flags ...string) (old, out string) {
	t.Helper()
	old = tip(t, l, work)
	out, err := wtRun(append([]string{"sync", "rebase", work, "--stack", "--autosquash", "--yes"}, flags...)...)
	if busy, _ := wtsync.RebaseInProgress(l.Path); err == nil || !busy {
		t.Fatalf("want a stop: %v\n%s", err, out)
	}
	return old, out
}

// resumeAlone finishes the line's handover in a process of its own, which has
// to succeed with the tree guard passed.
func resumeAlone(t *testing.T, l *synccmdtest.Layerless) string {
	t.Helper()
	stdout, stderr, code := split(t, l.Main, t.TempDir(), "sync", "resume", work)
	if code != 0 || !strings.Contains(stdout+stderr, "tip tree equal") {
		t.Fatalf("resume: exit %d\n%s%s", code, stdout, stderr)
	}
	return stdout + stderr
}

// A restart keeps what said which refs may move.
func TestLayerlessFoldRestartKeepsTheRefFlags(t *testing.T) {
	// In its own process: runs wt in this process, from a directory it changes to.
	if gittest.OwnProcess(t) {
		return
	}
	const again = "wt sync rebase tmp/line --stack --autosquash --no-push --no-fetch --no-ff-trunk --allow-diverged"
	l := stopping(t, "")
	l.BareOrigin(t, true)
	theirs := testkit.GitOut(t, l.Main, "commit-tree", work+"^{tree}", "-p", work+"~1", "-m", "feat: theirs")
	testkit.GitIn(t, l.Path, "push", "-q", "--force", "origin", theirs+":refs/heads/"+work)
	testkit.GitIn(t, l.Main, "checkout", "-q", "--detach")
	testkit.GitIn(t, l.Main, "update-ref", "refs/heads/main", "origin/main~1")
	trunk := tip(t, l, "main")
	handedOver(t, l, "--no-push", "--no-fetch", "--no-ff-trunk", "--allow-diverged")
	testkit.GitIn(t, l.Path, "rebase", "--abort")
	said, _ := wtRun("sync", "resume", work)
	if !strings.Contains(said, again+" starts again") {
		t.Fatalf("resume lacks the command:\n%s", said)
	}
	if out, err := wtRun("sync", "undo", work); err != nil {
		t.Fatal(out)
	}
	_, _, _ = split(t, l.Main, t.TempDir(), append(strings.Fields(again)[1:], "--yes")...)
	resolve(t, l)
	resumeAlone(t, l)
	if got := tip(t, l, "main"); got != trunk {
		t.Errorf("local main moved to %s", got)
	}
}

// undoAlone undoes the line's fold in a process of its own, back to old.
func undoAlone(t *testing.T, l *synccmdtest.Layerless, old string) string {
	t.Helper()
	stdout, stderr, code := split(t, l.Main, t.TempDir(), "sync", "undo", work)
	if code != 0 || tip(t, l, work) != old {
		t.Fatalf("undo: exit %d\n%s%s", code, stdout, stderr)
	}
	return stdout + stderr
}

func TestLayerlessFoldResumeAndUndo(t *testing.T) {
	// In its own process: runs wt in this process, from a directory it changes to.
	if gittest.OwnProcess(t) {
		return
	}
	// The stop is the fixup's own: retry gets the conflicting lines.
	t.Run("wt resumes, then undo", func(t *testing.T) {
		l := stopping(t, "")
		old, _ := handedOver(t, l)
		var out string
		var code int
		for i := 0; i < 4; i++ {
			testkit.WriteFile(t, l.Path, "retry.txt", "r1\ntop\nfixed\n")
			testkit.GitIn(t, l.Path, "add", "retry.txt")
			stdout, stderr, c := split(t, l.Main, t.TempDir(), "sync", "resume", work)
			out, code = stdout+stderr, c
			if busy, _ := wtsync.RebaseInProgress(l.Path); !busy {
				break
			}
		}
		if code != 0 || !strings.Contains(out, "tip tree equal") {
			t.Fatalf("exit %d\n%s", code, out)
		}
		undoAlone(t, l, old)
	})
	t.Run("finished by hand, then resume", func(t *testing.T) {
		l := stopping(t, "")
		handedOver(t, l)
		resolve(t, l)
		resumeAlone(t, l)
	})
	t.Run("finished by hand, then undo", func(t *testing.T) {
		l := stopping(t, "")
		old, _ := handedOver(t, l)
		resolve(t, l)
		if out := undoAlone(t, l, old); !strings.Contains(out, "kept under") {
			t.Fatalf("%s", out)
		}
	})
}

// Every sentence that says how to start a handed-over fold over repeats its
// command and scope, and following it leaves the side branch and the remote.
func TestLayerlessFoldRecoveryKeepsTheCommandAndScope(t *testing.T) {
	// In its own process: runs wt in this process, from a directory it changes to.
	if gittest.OwnProcess(t) {
		return
	}
	for _, scope := range []string{"--no-side-branches", "--alone"} {
		t.Run(scope, func(t *testing.T) { recoveryKeepsScope(t, scope) })
	}
}

func recoveryKeepsScope(t *testing.T, scope string) {
	again := "wt sync rebase tmp/line --stack --autosquash " + scope + " --each-commit=targets --no-push"
	l := stopping(t, "")
	bare := l.BareOrigin(t, true)
	fork := tip(t, l, work+"~3")
	testkit.GitIn(t, l.Main, "branch", "side", testkit.GitOut(t, l.Main, "commit-tree", fork+"^{tree}", "-p", fork, "-m", "feat: side"))
	side, remote := tip(t, l, "side"), testkit.GitOut(t, bare, "rev-parse", work)
	handedOver(t, l, scope, "--each-commit=targets", "--no-push")
	testkit.GitIn(t, l.Path, "rebase", "--abort")
	resumed, _ := wtRun("sync", "resume", work)
	doctor, _ := wtRun("sync", "doctor")
	for what, said := range map[string]string{"resume": resumed, "doctor": doctor} {
		if !strings.Contains(said, again+" starts again") {
			t.Errorf("%s lacks the command:\n%s", what, said)
		}
	}
	if out, err := wtRun("sync", "undo", work); err != nil {
		t.Fatal(out)
	}
	out, err := wtRun(append(strings.Fields(again)[1:], "--yes")...)
	if busy, _ := wtsync.RebaseInProgress(l.Path); !busy {
		t.Fatalf("%v\n%s", err, out)
	}
	resolve(t, l)
	out = resumeAlone(t, l)
	if tip(t, l, "side") != side || testkit.GitOut(t, bare, "rev-parse", work) != remote {
		t.Errorf("the side branch or the remote moved:\n%s", out)
	}
}

// A strategy's file unmerged again cannot be finished by hand: resume says to
// start over, with the run's own command.
func TestLayerlessFoldRestartAdviceKeepsTheCommand(t *testing.T) {
	// In its own process: runs wt in this process, from a directory it changes to.
	if gittest.OwnProcess(t) {
		return
	}
	l := layerless(t, "", false)
	l.Commit(t, "feat: version", "v.txt", "1.0.1\n")
	l.Commit(t, "feat: top", "v.txt", "1.0.3\n")
	testkit.WriteFile(t, l.Path, "retry.txt", "r1\ntop\n")
	testkit.GitIn(t, l.Path, "commit", "-q", "--no-verify", "-am", "feat: top retry")
	testkit.WriteFile(t, l.Path, "retry.txt", "r1\ntop\nfixed\n")
	testkit.WriteFile(t, l.Path, "v.txt", "1.0.4\n")
	testkit.GitIn(t, l.Path, "commit", "-q", "--no-verify", "-am", "fixup! feat: version")
	handedOver(t, l, "--no-side-branches")
	testkit.GitIn(t, l.Path, "checkout", "-m", "v.txt")
	out, err := wtRun("sync", "resume", work)
	want := "then wt sync rebase tmp/line --stack --autosquash --no-side-branches starts again"
	if err == nil || !strings.Contains(out, want) {
		t.Errorf("%v\n%s", err, out)
	}
}

func TestLayerlessFoldHints(t *testing.T) {
	// In its own process: runs wt in this process, from a directory it changes to.
	if gittest.OwnProcess(t) {
		return
	}
	const command = "wt sync rebase tmp/line --stack --autosquash"
	l := layerless(t, "", false)
	t.Chdir(l.Path)
	testkit.WriteFile(t, l.Path, "parse.txt", "p1\np2\n")
	testkit.GitIn(t, l.Path, "add", "parse.txt")
	out, err := wtRun("sync", "fixup", "HEAD~10")
	if err != nil || !strings.Contains(out, "nothing is folded yet: "+command) {
		t.Errorf("fixup: %v\n%s", err, out)
	}
	testkit.WriteFile(t, l.Path, "retry.txt", "r1\nr2\n")
	out, err = wtRun("sync", "fixup", "--by-owner")
	if err != nil || !strings.Contains(out, "  folds\n") || !strings.Contains(out, "nothing is folded yet: "+command) {
		t.Errorf("by owner: %v\n%s", err, out)
	}
	testkit.GitIn(t, l.Path, "commit", "-q", "--no-verify", "--allow-empty", "-m", "move! feat: x")
	testkit.WriteFile(t, l.Path, "f1.txt", "y\n")
	testkit.GitIn(t, l.Path, "add", "f1.txt")
	if out, err = wtRun("sync", "fixup", "HEAD~10"); err != nil || strings.Contains(out, "nothing is folded yet") {
		t.Errorf("with a move!: %v\n%s", err, out)
	}
}

// A fixup cannot be folded beside an order! commit, so none is offered.
func TestLayerlessFixupHintOnAReorderedLine(t *testing.T) {
	// In its own process: runs wt in this process, from a directory it changes to.
	if gittest.OwnProcess(t) {
		return
	}
	l := layerless(t, "", false)
	markOrder(t, l)
	t.Chdir(l.Path)
	testkit.WriteFile(t, l.Path, "f1.txt", "y\n")
	testkit.GitIn(t, l.Path, "add", "f1.txt")
	out, err := wtRun("sync", "fixup", "HEAD~10")
	if err != nil || strings.Contains(out, "nothing is folded yet") {
		t.Errorf("%v\n%s", err, out)
	}
}

func TestLayerlessFoldRefusesTheMainCheckout(t *testing.T) {
	// In its own process: runs wt in this process, from a directory it changes to.
	if gittest.OwnProcess(t) {
		return
	}
	l := layerless(t, "", true)
	old := tip(t, l, "main")
	if out, err := wtRun("sync", "rebase", "main", "--stack", "--autosquash", "--yes"); err == nil || tip(t, l, "main") != old {
		t.Errorf("%v\n%s", err, out)
	}
}

// A fold named on a line that cannot be read probes nothing, whatever another
// worktree's rows need.
func TestLayerlessFoldUnreadableLineProbesNothing(t *testing.T) {
	// In its own process: runs wt in this process, from a directory it changes to.
	if gittest.OwnProcess(t) {
		return
	}
	l := layerless(t, "each_commit:\n  - run: 'true'\n    needs: [docker]\n", true)
	other := filepath.Join(filepath.Dir(l.Path), "tmp_other")
	testkit.GitIn(t, l.Main, "worktree", "add", "-q", "-b", "tmp/other", other, "main~1")
	testkit.WriteFile(t, other, "other.txt", "other\n")
	testkit.GitIn(t, other, "add", "-A")
	testkit.GitIn(t, other, "commit", "-q", "--no-verify", "-m", "feat: other")
	side := testkit.GitOut(t, l.Main, "commit-tree", work+"^{tree}", "-p", work+"~3", "-m", "feat: side")
	testkit.GitIn(t, l.Path, "merge", "-q", "--no-ff", "--no-verify", "-s", "ours", "-m", "feat: merge", side)
	out, _ := runStreams("sync", work, "--stack", "--autosquash", "--json")
	var o lookJSON
	if err := json.Unmarshal([]byte(out), &o); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if len(o.Needs) != 1 || o.Needs[0].Probed {
		t.Errorf("needs %+v\n%s", o.Needs, out)
	}
}

// With tracked changes and a fixup that names two commits, the looks and the
// run say the same of the fixup, once each.
func TestLayerlessFoldDirtyAndAmbiguous(t *testing.T) {
	// In its own process: runs wt in this process, from a directory it changes to.
	if gittest.OwnProcess(t) {
		return
	}
	l := layerless(t, "", false)
	l.Commit(t, "feat: parse", "again.txt", "a\n")
	l.Commit(t, "fixup! feat: parse", "again.txt", "b\n")
	testkit.WriteFile(t, l.Path, "parse.txt", "dirty\n")
	human, _ := wtRun("sync", work, "--stack", "--autosquash")
	run, _ := wtRun("sync", "rebase", work, "--stack", "--autosquash", "--yes")
	const why = "names more than one commit"
	if !strings.Contains(human, "refused: the fold: ") || !strings.Contains(human, why) || strings.Contains(human, "refused: tracked changes") {
		t.Errorf("look:\n%s", human)
	}
	if !strings.Contains(run, why) || strings.Count(run, "nothing is rebased") != 1 {
		t.Errorf("run:\n%s", run)
	}
}

func printedFold(t *testing.T, look string) []string {
	t.Helper()
	m := printedCommand.FindStringSubmatch(look)
	if m == nil {
		t.Fatalf("the look prints no fold command:\n%s", look)
	}
	return strings.Fields(m[1])
}

// The printed command carries no token and assesses in place, so a line
// divergent from trunk folds; with a survey token added it is assessed against
// trunk and refused, as a stack is.
func TestLayerlessFoldPrintedCommandAssessesInPlace(t *testing.T) {
	// In its own process: runs wt in this process, from a directory it changes to.
	if gittest.OwnProcess(t) {
		return
	}
	if testing.Short() {
		t.Skip("integration: real repositories and worktrees")
	}
	var main string
	synccmdtest.OpenLine(t, func(root, wtDir string) {
		main = root
		write := func(file, content string) { gittest.WriteFile(t, filepath.Join(root, file), content) }
		commit := func(subject string) {
			gittest.Git(t, root, "add", "-A")
			gittest.Git(t, root, "commit", "-q", "--no-verify", "-m", subject)
		}
		// Both sides change the path /a, which openapi refuses.
		spec := func(version, x string) {
			write("spec.json", `{"openapi":"3.1.0","info":{"title":"T","version":"`+version+`"},"tags":[],"paths":{"/a":{"get":{"x":`+x+`}}},"components":{"schemas":{}}}`)
		}
		spec("1.0.0", "0")
		write(".wt-sync.yaml", "conflicts:\n  - paths: [spec.json]\n    strategy: openapi\n")
		commit("base")
		gittest.Git(t, root, "checkout", "-q", "-b", work)
		spec("1.0.1", "2")
		commit("feat: spec")
		write("b.txt", "b\n")
		commit("feat: b")
		write("b.txt", "b fixed\n")
		commit("fixup! feat: b")
		// A worktree a run would take, so the overview has a token.
		gittest.Git(t, root, "checkout", "-q", "-b", "tmp/other", "main")
		write("other.txt", "other\n")
		commit("feat: other")
		gittest.Git(t, root, "checkout", "-q", "main")
		spec("1.0.5", "1")
		commit("feat: trunk's spec")
		gittest.Git(t, root, "remote", "add", "origin", root)
		gittest.Git(t, root, "fetch", "-q", "origin")
		for _, b := range []string{work, "tmp/other"} {
			gittest.Git(t, root, "worktree", "add", "-q", filepath.Join(wtDir, strings.ReplaceAll(b, "/", "_")), b)
		}
	})
	builtWt(t)
	t.Chdir(main)

	look, err := wtRun("sync", work, "--stack", "--autosquash")
	if err != nil {
		t.Fatal(look)
	}
	command := printedFold(t, look)
	for _, arg := range command {
		if arg == "--expect" {
			t.Errorf("the printed command carries a token: %v", command)
		}
	}
	var overview struct{ Token string }
	out, err := runStreams("sync", "--json")
	if err == nil {
		err = json.Unmarshal([]byte(out), &overview)
	}
	if err != nil || overview.Token == "" {
		t.Fatalf("no token: %v\n%s", err, out)
	}
	command = append(command, "--no-push", "--yes")
	before := testkit.GitOut(t, main, "rev-parse", work)
	run, err := wtRun(append(command, "--expect", overview.Token)...)
	if err == nil || !strings.Contains(run, "refused: "+work+": divergent") {
		t.Errorf("the run with a token: %v\n%s", err, run)
	}
	if got := testkit.GitOut(t, main, "rev-parse", work); got != before {
		t.Fatalf("a refused run moved the line")
	}
	if run, err := wtRun(command...); err != nil {
		t.Fatal(run)
	}
	if got := testkit.GitOut(t, main, "rev-parse", work); got == before {
		t.Errorf("the printed command did not fold")
	}
}
