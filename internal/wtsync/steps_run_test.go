package wtsync

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/anlindstrom/wt/internal/gittest"
)

// regenRepo is deferRepo with gen/out.txt, which the step regen brings up to date,
// and other.txt, which it does not touch, both tracked.
func regenRepo(t *testing.T) (wt, tip string) {
	t.Helper()
	wt, _, _ = deferRepo(t)
	gittest.WriteFile(t, filepath.Join(wt, "gen", "out.txt"), "stale\n")
	gittest.WriteFile(t, filepath.Join(wt, "other.txt"), "other\n")
	gitIn(t, wt, "add", "-A")
	gitIn(t, wt, "commit", "-q", "-m", "track out")
	gitIn(t, wt, "config", "core.hooksPath", filepath.Join(wt, ".git-hooks-none"))
	return wt, gitIn(t, wt, "rev-parse", "HEAD")
}

const regen = "cp gen/in.txt gen/out.txt"

// runRegen runs a step, commit declared, and one after it that notes that it ran.
func runRegen(t *testing.T, wt, tip, step string) (end StepsEnd, later bool) {
	t.Helper()
	ran := filepath.Join(t.TempDir(), "later")
	after := []AfterStep{{Step: Deferred{Run: step, Commit: "chore: regenerate"}, Due: true}, {Step: Deferred{Run: "touch " + ran}, Due: true}}
	end, err := RunAfterSteps(wt, "feature", tip, after, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	_, err = os.Stat(ran)
	return end, err == nil
}

func hook(t *testing.T, wt, name, script string) {
	t.Helper()
	dir := t.TempDir()
	gittest.WriteExecutable(t, filepath.Join(dir, name), "#!/bin/sh\n"+script+"\n")
	gitIn(t, wt, "config", "core.hooksPath", dir)
}

// What somebody commits while a step runs is not the step's, and nothing wt left:
// the steps stop there, whoever made it, and nothing of the step is committed.
func TestAStepStopsAtACommitThatIsNotWts(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ name, step, want, status string }{
		{"beside its output", "git commit -q --allow-empty -m mine; " + regen, "left uncommitted", " M gen/out.txt"},
		{"its own", regen + "; git commit -qam mine", "has to declare commit:", ""},
		{"two", "git commit -q --allow-empty -m mine; git commit -q --allow-empty -m mine", "2 commits that are not wt's", ""},
		{"an amend", "git commit -q --amend -m mine", "feature was moved to ", ""},
		{"on another branch", "git checkout -q -b elsewhere", "is no longer on feature", ""},
	} {
		t.Run(strings.ReplaceAll(c.name, " ", "_"), func(t *testing.T) {
			t.Parallel()
			wt, tip := regenRepo(t)
			end, later := runRegen(t, wt, tip, c.step)
			r := end.Ran[0]
			if r.Err == nil || !strings.Contains(r.Err.Error(), c.want) || r.Commit != "" || later {
				t.Errorf("the step: %+v, the next one ran: %v; want it owed for %q", r, later, c.want)
			}
			if end.Tip != tip || end.Moved == "" || c.name == "its own" && !strings.Contains(end.Moved, " mine") {
				t.Errorf("at %s, %q; want %s and the commit named", end.Tip, end.Moved, tip)
			}
			if got := gitIn(t, wt, "status", "--porcelain", "-uno"); strings.TrimSpace(got) != strings.TrimSpace(c.status) {
				t.Errorf("the worktree is %q, want %q", got, c.status)
			}
		})
	}
}

// A commit on top of the one a step's output became leaves that one wt's.
func TestACommitOnTopOfAStepsIsNotItsTip(t *testing.T) {
	t.Parallel()
	wt, tip := regenRepo(t)
	hook(t, wt, "post-commit", `test "$(git log -1 --format=%s)" = mine || git commit -q --allow-empty -m mine`)
	end, later := runRegen(t, wt, tip, regen)
	if r := end.Ran[0]; r.Err != nil || !slices.Equal(r.Files, []string{"gen/out.txt"}) || later {
		t.Errorf("the step: %+v, the next one ran: %v", r, later)
	}
	if got := gitIn(t, wt, "log", "-1", "--format=%s", end.Tip); got != "chore: regenerate" || !strings.Contains(end.Moved, " mine") {
		t.Errorf("the tip is %q and %q, want the step's commit and mine named", got, end.Moved)
	}
}

// An index that is not as the step found it holds work wt cannot tell from the
// step's: nothing is committed, and nothing unstaged.
func TestAStepLeavesWhatIsStagedWhileItRuns(t *testing.T) {
	t.Parallel()
	for name, step := range map[string]string{
		"a change":          "echo mine > other.txt; git add other.txt; " + regen,
		"an untracked file": "git add new.txt; " + regen,
		"an ignored file":   "git add -f new.txt",
		"a repository":      "git add new.txt 2>/dev/null",
		"no output":         "echo mine > other.txt; git add other.txt",
	} {
		t.Run(strings.ReplaceAll(name, " ", "_"), func(t *testing.T) {
			t.Parallel()
			wt, tip := regenRepo(t)
			file, way := "other.txt", "git add -N"
			if name != "a change" && name != "no output" {
				file, way = "new.txt", "an earlier try"
			}
			switch name {
			case "an ignored file":
				gittest.WriteFile(t, gitIn(t, wt, "rev-parse", "--path-format=absolute", "--git-path", "info/exclude"), "new.txt\n")
				fallthrough
			case "an untracked file":
				gittest.WriteFile(t, filepath.Join(wt, file), "mine\n")
			case "a repository":
				gitIn(t, wt, "init", "-q", file)
				gitIn(t, filepath.Join(wt, file), "commit", "-q", "--allow-empty", "-m", "mine")
			}
			end, later := runRegen(t, wt, tip, step)
			if r := end.Ran[0]; r.Err == nil || !strings.Contains(r.Err.Error(), file+" was staged while it ran") || !strings.Contains(r.Err.Error(), way) || later {
				t.Errorf("the step: %+v, the next one ran: %v; want %s named", r, later, file)
			}
			if staged := gitIn(t, wt, "diff", "--cached", "--name-only"); staged != file || gitIn(t, wt, "rev-parse", "HEAD") != tip || end.Moved != "" {
				t.Errorf("staged %q, %q; want %s alone, and no commit", staged, end.Moved, file)
			}
		})
	}
}

// A file that was not there before the step is in its commit once the step stages it,
// as nothing else tells wt of it; when git refuses the commit, it stays staged.
func TestAStepsNewFileIsCommittedWhenItIsStaged(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name, step string
		files      []string
	}{
		{"alone", "echo gen > new.txt; git add new.txt", []string{"new.txt"}},
		{"by name only", "echo gen > new.txt; git add -N new.txt", []string{"new.txt"}},
		{"beside a tracked one", "echo gen > new.txt; git add new.txt; echo more >> new.txt; " + regen, []string{"gen/out.txt", "new.txt"}},
	} {
		t.Run(strings.ReplaceAll(c.name, " ", "_"), func(t *testing.T) {
			t.Parallel()
			wt, tip := regenRepo(t)
			hook(t, wt, "pre-commit", "exit 1")
			if end, _ := runRegen(t, wt, tip, c.step); end.Ran[0].Err == nil || gitIn(t, wt, "ls-files", "new.txt") != "new.txt" {
				t.Errorf("the step whose commit a hook refused: %+v, want its new file still staged", end.Ran[0])
			}
			gitIn(t, wt, "reset", "-q", "--hard")
			gitIn(t, wt, "config", "core.hooksPath", filepath.Join(wt, ".git-hooks-none"))
			end, later := runRegen(t, wt, tip, c.step)
			if r := end.Ran[0]; r.Err != nil || !slices.Equal(r.Files, c.files) || !later || end.Moved != "" {
				t.Errorf("the step: %+v, moved %q; want %q committed", r, end.Moved, c.files)
			}
			if left := gitIn(t, wt, "status", "--porcelain"); left != "" {
				t.Errorf("left:\n%s", left)
			}
		})
	}
}

// The line that adds a file is right again once the file is tracked.
func TestAStepThatAddsByNameRunsAgain(t *testing.T) {
	t.Parallel()
	wt, tip := regenRepo(t)
	for _, content := range []string{"one", "two"} {
		end, _ := runRegen(t, wt, tip, "echo "+content+" > new.txt; git add -N new.txt")
		if r := end.Ran[0]; r.Err != nil || !slices.Equal(r.Files, []string{"new.txt"}) {
			t.Fatalf("the step that writes %s: %+v", content, r)
		}
		tip = end.Tip
	}
	if end, _ := runRegen(t, wt, tip, "echo three > new.txt; git add new.txt"); !strings.Contains(fmt.Sprint(end.Ran[0].Err), "git add -N") {
		t.Errorf("the step that stages a tracked file: %v, want it told how", end.Ran[0].Err)
	}
}

// A step runs over a worktree with nothing of anybody's in it.
func TestAStepDoesNotRunOverChangesThatAreNotWts(t *testing.T) {
	t.Parallel()
	wt, tip := regenRepo(t)
	gittest.WriteFile(t, filepath.Join(wt, "other.txt"), "mine\n")
	end, later := runRegen(t, wt, tip, regen)
	if r := end.Ran[0]; r.Ran || r.Err == nil || later || gitIn(t, wt, "diff", "--name-only", "HEAD") != "other.txt" {
		t.Errorf("the step: %+v, the next one ran: %v", r, later)
	}
}

// When git does not make a step's commit, the index is as before the step, unless a
// hook or a person staged something since: then it is left, and that is said.
func TestAFailedCommitOfAStepPutsTheIndexBack(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ name, hook, staged, says string }{
		{"refused", "exit 1", "", ""},
		{"with a file staged", "echo mine > other.txt; git add other.txt; exit 1", "gen/out.txt\nother.txt", "other.txt was staged meanwhile"},
	} {
		t.Run(strings.ReplaceAll(c.name, " ", "_"), func(t *testing.T) {
			t.Parallel()
			wt, tip := regenRepo(t)
			gitIn(t, wt, "update-index", "--assume-unchanged", "b.txt")
			hook(t, wt, "pre-commit", c.hook)
			end, _ := runRegen(t, wt, tip, regen)
			if r := end.Ran[0]; r.Err == nil || !strings.Contains(r.Err.Error(), "commit failed") || !strings.Contains(r.Err.Error(), c.says) || c.says == "" && strings.Contains(r.Err.Error(), "the index") {
				t.Errorf("the step: %v, want %q", r.Err, c.says)
			}
			if staged := gitIn(t, wt, "diff", "--cached", "--name-only"); staged != c.staged {
				t.Errorf("staged %q, want %q", staged, c.staged)
			}
			if got := gitIn(t, wt, "diff", "--name-only", "HEAD", "--", "gen"); got != "gen/out.txt" {
				t.Errorf("the output is gone: %q", got)
			}
			if marked := gitIn(t, wt, "ls-files", "-v", "b.txt"); marked != "h b.txt" {
				t.Errorf("b.txt is %q, want its mark kept", marked)
			}
			if _, err := os.Stat(gitIn(t, wt, "rev-parse", "--path-format=absolute", "--git-path", "index.lock")); !os.IsNotExist(err) {
				t.Errorf("the index is still locked: %v", err)
			}
		})
	}
}

// A commit made while wt's own is under way takes what wt had staged with it, so the
// index from before the step would undo it.
func TestAFailedCommitOfAStepLeavesTheIndexOfACommitInBetween(t *testing.T) {
	t.Parallel()
	wt, tip := regenRepo(t)
	hook(t, wt, "pre-commit", `test -z "$MINE" || exit 0; MINE=1 git commit -q -m mine; exit 1`)
	end, _ := runRegen(t, wt, tip, regen)
	if r := end.Ran[0]; r.Err == nil || end.Tip != tip || !strings.Contains(end.Moved, " mine") {
		t.Errorf("the step: %+v, at %s with %q; want %s and mine named", r, end.Tip, end.Moved, tip)
	}
	if got := gitIn(t, wt, "status", "--porcelain", "-uno"); got != "" {
		t.Errorf("the worktree is %q after mine", got)
	}
}

// A repository's hooks may change the message and the files of a step's commit; one
// with another file in it is not told from somebody staging that file, nor one a hook
// amended from one a person did.
func TestAStepsCommitAsAHookLeavesIt(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name, on, script string
		// why and moved are what is said of a commit that is not taken.
		why, moved string
	}{
		{"the message", "commit-msg", `echo "Change-Id: 1" >> "$1"`, "", ""},
		{"its file", "pre-commit", "echo formatted >> gen/out.txt; git add gen/out.txt", "", ""},
		{"another file", "pre-commit", "echo hook > other.txt; git add other.txt", "holds more than it changed", "chore: regenerate"},
		{"the commit, amended", "post-commit", `test -z "$MINE" || exit 0; MINE=1 git commit -q --amend -m stamped`, "is not on feature", " stamped"},
	} {
		t.Run(strings.ReplaceAll(c.name, " ", "_"), func(t *testing.T) {
			t.Parallel()
			wt, tip := regenRepo(t)
			hook(t, wt, c.on, c.script)
			end, later := runRegen(t, wt, tip, regen)
			head := gitIn(t, wt, "rev-parse", "HEAD")
			made := c.why == ""
			if r := end.Ran[0]; made != (r.Err == nil) || later != made || made && end.Tip != head || !made && end.Tip != tip {
				t.Errorf("the step: %+v, at %s; want it made: %v", r, end.Tip, made)
			}
			if r := end.Ran[0]; !made && (!strings.Contains(fmt.Sprint(r.Err), c.why) || !strings.Contains(end.Moved, c.moved)) {
				t.Errorf("%v, %q; want the commit named", r.Err, end.Moved)
			}
		})
	}
}

// A worktree somebody puts on another branch while wt's commit is under way gets that
// commit there: the step's branch is where it was, and the step is owed.
func TestAStepsCommitThatLandsOnAnotherBranchIsNotItsTip(t *testing.T) {
	t.Parallel()
	wt, tip := regenRepo(t)
	hook(t, wt, "pre-commit", "git checkout -q -b elsewhere")
	end, later := runRegen(t, wt, tip, regen)
	if r := end.Ran[0]; r.Err == nil || !strings.Contains(r.Err.Error(), "is not on feature") || later || end.Tip != tip || !end.Elsewhere {
		t.Errorf("the step: %+v, at %s; want it owed at %s", r, end.Tip, tip)
	}
	if at := gitIn(t, wt, "rev-parse", "refs/heads/feature"); at != tip {
		t.Errorf("feature is at %s, want %s", at, tip)
	}
}

// Nothing tells an edit made while a step runs from the step's own, so its file is in
// the commit, and named with it.
func TestAStepsCommitNamesEveryFileInIt(t *testing.T) {
	t.Parallel()
	wt, tip := regenRepo(t)
	end, _ := runRegen(t, wt, tip, "echo mine > other.txt; "+regen)
	if r := end.Ran[0]; r.Err != nil || !slices.Equal(r.Files, []string{"gen/out.txt", "other.txt"}) {
		t.Errorf("the step: %+v, want both files named", r)
	}
}

// A rebase that moves a submodule leaves its checkout where it was. That is no change
// of anybody's: the steps run, and the commit of one holds the submodule only when the
// step moved it.
func TestASubmoduleTheRebaseMovedIsNoChange(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name, step, commit string
		holds              []string
	}{
		{"left alone", regen, "chore: regenerate", []string{"gen/out.txt"}},
		{"updated", "git -C sub checkout -q new", "", nil},
		{"moved on", "git -C sub checkout -q newer; " + regen, "chore: regenerate", []string{"gen/out.txt", "sub"}},
	} {
		t.Run(strings.ReplaceAll(c.name, " ", "_"), func(t *testing.T) {
			t.Parallel()
			wt, _ := regenRepo(t)
			sub := filepath.Join(wt, "sub")
			gitIn(t, wt, "init", "-q", "sub")
			for _, name := range []string{"old", "new", "newer"} {
				gitIn(t, sub, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "--allow-empty", "-m", name)
				gitIn(t, sub, "tag", name)
			}
			gitIn(t, sub, "checkout", "-q", "new")
			gitIn(t, wt, "add", "sub")
			gitIn(t, wt, "commit", "-q", "-m", "move sub")
			gitIn(t, sub, "checkout", "-q", "old")
			tip := gitIn(t, wt, "rev-parse", "HEAD")
			after := []AfterStep{{Step: Deferred{Run: c.step, Commit: c.commit}, Due: true}, {Step: Deferred{Run: "true"}, Due: true}}
			end, err := RunAfterSteps(wt, "feature", tip, after, nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			if r := end.Ran[0]; r.Err != nil || !slices.Equal(r.Files, c.holds) || !end.Ran[1].Ran || end.Moved != "" {
				t.Errorf("the steps: %+v, want %q committed and the next one run", end.Ran, c.holds)
			}
		})
	}
}

// started is the run of a step on regenRepo whose command is done, with what it found
// and changed, for what happens between that and its commit.
func started(t *testing.T, rec *StepsRecord) (s *stepsRun, r *DeferredResult, found *stepStart, changed []string) {
	t.Helper()
	wt, tip := regenRepo(t)
	s = &stepsRun{path: wt, branch: "feature", tip: tip, rec: rec}
	found, why := s.ready()
	if why != "" {
		t.Fatal(why)
	}
	gitIn(t, wt, "config", "alias.regen", "!"+regen)
	gitIn(t, wt, "regen")
	changed, err := s.output(found)
	if err != nil || !slices.Equal(changed, []string{"gen/out.txt"}) {
		t.Fatalf("the step changed %q, %v", changed, err)
	}
	return s, &DeferredResult{Step: Deferred{Run: regen, Commit: "chore: regenerate"}, Ran: true}, found, changed
}

// A file staged between the step and its commit is in neither.
func TestAStepsCommitHoldsNothingStagedJustBeforeIt(t *testing.T) {
	t.Parallel()
	s, r, found, changed := started(t, nil)
	gittest.WriteFile(t, filepath.Join(s.path, "other.txt"), "mine\n")
	gitIn(t, s.path, "add", "other.txt")
	tip := s.tip
	if err := s.commit(r, found, changed); err != nil {
		t.Fatal(err)
	}
	if r.Err == nil || !strings.Contains(r.Err.Error(), "other.txt was staged meanwhile") || gitIn(t, s.path, "rev-parse", "HEAD") != tip {
		t.Errorf("the step: %v, want other.txt named and no commit", r.Err)
	}
	if staged := gitIn(t, s.path, "diff", "--cached", "--name-only"); staged != "other.txt" {
		t.Errorf("staged %q, want other.txt alone", staged)
	}
}

// Part of a step's file staged by somebody just before the commit stays what they
// staged.
func TestAStepsCommitLeavesPartOfItsFileStagedAsItIs(t *testing.T) {
	t.Parallel()
	s, r, found, changed := started(t, nil)
	blob := gitIn(t, s.path, "hash-object", "-w", "other.txt")
	gitIn(t, s.path, "update-index", "--cacheinfo", "100644,"+blob+",gen/out.txt")
	if err := s.commit(r, found, changed); err != nil {
		t.Fatal(err)
	}
	if r.Err == nil || !strings.Contains(r.Err.Error(), "gen/out.txt was staged meanwhile") || gitIn(t, s.path, "rev-parse", ":gen/out.txt") != blob {
		t.Errorf("the step: %v, want the index left with what was staged", r.Err)
	}
}

// What somebody does in the worktree just before wt's commit keeps it from being made,
// and so from another branch.
func TestAStepIsNotCommittedOverWhatHappensJustBefore(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name string
		git  []string
		want string
	}{
		{"a commit", []string{"commit", "-q", "--only", "--allow-empty", "-m", "mine", "--", "other.txt"}, " mine"},
		{"a checkout", []string{"checkout", "-q", "-b", "elsewhere"}, "is no longer on feature"},
	} {
		t.Run(strings.ReplaceAll(c.name, " ", "_"), func(t *testing.T) {
			t.Parallel()
			rec := &StepsRecord{}
			s, r, found, changed := started(t, rec)
			rec.MainRoot, rec.Owed = s.path, Owed{Branch: "feature", Epoch: 1, By: 1, Tip: s.tip}
			if err := rec.Begin([]OwedStep{{Step: regen, Why: NotRunYet}}); err != nil {
				t.Fatal(err)
			}
			var head string
			rec.Wrote = func(stage string) {
				if stage == WroteCommitting {
					gitIn(t, s.path, c.git...)
					head = gitIn(t, s.path, "rev-parse", "HEAD")
				}
			}
			tip := s.tip
			if err := s.commit(r, found, changed); err != nil {
				t.Fatal(err)
			}
			if r.Err == nil || !strings.Contains(r.Err.Error(), c.want) || s.tip != tip || gitIn(t, s.path, "rev-parse", "HEAD") != head {
				t.Errorf("the step: %v, at %s; want %q named and nothing committed", r.Err, s.tip, c.want)
			}
			if staged := gitIn(t, s.path, "diff", "--cached", "--name-only"); staged != "" {
				t.Errorf("%q is staged", staged)
			}
		})
	}
}

// Which commit is the step's is what git commit said of it, on its first line.
func TestTheCommitGitSaysItMadeIsTheStepsWhenItFits(t *testing.T) {
	t.Parallel()
	s, _, _, changed := started(t, nil)
	tip := s.tip
	gitIn(t, s.path, "commit", "-q", "-am", "step")
	step := gitIn(t, s.path, "rev-parse", "HEAD")
	gitIn(t, s.path, "commit", "-q", "--allow-empty", "-m", "later")
	later := gitIn(t, s.path, "rev-parse", "HEAD")
	gitIn(t, s.path, "checkout", "-q", "-b", "elsewhere", tip)
	gitIn(t, s.path, "commit", "-q", "--allow-empty", "-m", "elsewhere")
	other := gitIn(t, s.path, "rev-parse", "HEAD")
	for _, c := range []struct{ name, said, why string }{
		{"a hash in the subject", "[feature " + step + "] regen [source " + tip + "] files\n 1 file changed", ""},
		{"on another", "[feature " + later + "] later", "on top of one"},
		{"on another branch", "[elsewhere " + other + "] elsewhere", "not on feature"},
	} {
		id, why, err := s.made(c.said, changed)
		if err != nil || c.why == "" && (id != step || why != "") || c.why != "" && !strings.Contains(why, c.why) {
			t.Errorf("%s: %s %q %v, want %q", c.name, id, why, err, c.why)
		}
	}
}

// The index is put back under git's own lock: with one there it is left, and so is
// the lock.
func TestAFailedCommitOfAStepLeavesALockedIndex(t *testing.T) {
	t.Parallel()
	wt, tip := regenRepo(t)
	lock := gitIn(t, wt, "rev-parse", "--path-format=absolute", "--git-path", "index.lock")
	hook(t, wt, "pre-commit", "echo theirs > '"+lock+"'; exit 1")
	end, _ := runRegen(t, wt, tip, regen)
	if r := end.Ran[0]; r.Err == nil || !strings.Contains(r.Err.Error(), "the index is left as it is") || !strings.Contains(r.Err.Error(), "index.lock") {
		t.Errorf("the step: %v, want the lock named", r.Err)
	}
	if got, err := os.ReadFile(lock); err != nil || string(got) != "theirs\n" {
		t.Errorf("the lock holds %q, %v", got, err)
	}
	if staged := gitIn(t, wt, "diff", "--cached", "--name-only"); staged != "gen/out.txt" {
		t.Errorf("staged %q, want it as it was left", staged)
	}
}

// An index written since it was last read is left.
func TestAnIndexWrittenMeanwhileIsNotReplaced(t *testing.T) {
	t.Parallel()
	wt, _ := regenRepo(t)
	found, err := readIndex(wt)
	if err != nil {
		t.Fatal(err)
	}
	gittest.WriteFile(t, filepath.Join(wt, "other.txt"), "mine\n")
	gitIn(t, wt, "add", "other.txt")
	if err := found.replace(found.data); err == nil || !strings.Contains(err.Error(), "written meanwhile") {
		t.Errorf("%v, want it left", err)
	}
	if staged := gitIn(t, wt, "diff", "--cached", "--name-only"); staged != "other.txt" {
		t.Errorf("staged %q, want other.txt", staged)
	}
	if _, err := os.Stat(found.lock); !os.IsNotExist(err) {
		t.Errorf("the index is still locked: %v", err)
	}
}

// What was there is told against the index as it was read, so a file somebody stages
// just after that still counts as there.
func TestAFileStagedAfterTheIndexWasReadWasThere(t *testing.T) {
	t.Parallel()
	wt, _ := regenRepo(t)
	gittest.WriteFile(t, filepath.Join(wt, "mine.txt"), "mine\n")
	index, err := readIndex(wt)
	if err != nil {
		t.Fatal(err)
	}
	gitIn(t, wt, "add", "mine.txt")
	there, err := index.untracked()
	if err != nil || !there["mine.txt"] || there["other.txt"] {
		t.Errorf("there before: %v, %v; want mine.txt and no tracked file", there, err)
	}
}
