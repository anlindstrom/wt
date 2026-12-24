package wtsync

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/anlindstrom/wt/internal/gittest"
	"github.com/anlindstrom/wt/internal/repo"
)

// inTheWay is a file of a person's own at a path the old tip of feature
// tracks and the run's new one does not.
type inTheWay struct {
	name string
	// put makes it in the worktree at wt, and at names it there.
	put func(t *testing.T, wt string)
	at  string
	// waiting says only a rebase still stopped lets it get that far: a
	// finished run's worktree has tracked changes then.
	waiting bool
}

var filesInTheWay = []inTheWay{
	{name: "untracked", at: "gone.txt", put: func(t *testing.T, wt string) {
		gittest.WriteFile(t, filepath.Join(wt, "gone.txt"), "mine\n")
	}},
	{name: "ignored", at: "gone.log", put: func(t *testing.T, wt string) {
		gittest.WriteFile(t, filepath.Join(wt, "gone.log"), "mine\n")
	}},
	{name: "file where a folder must go", at: "sub", put: func(t *testing.T, wt string) {
		gittest.WriteFile(t, filepath.Join(wt, "sub"), "mine\n")
	}},
	{name: "folder where a file must go", at: "gone.txt/", put: func(t *testing.T, wt string) {
		gittest.WriteFile(t, filepath.Join(wt, "gone.txt", "deep", "mine.txt"), "mine\n")
	}},
	{name: "symlink where a file must go", at: "gone.txt", put: func(t *testing.T, wt string) {
		symlink(t, "elsewhere", filepath.Join(wt, "gone.txt"))
	}},
	{name: "symlink where a folder must go", at: "sub", put: func(t *testing.T, wt string) {
		symlink(t, t.TempDir(), filepath.Join(wt, "sub"))
	}},
	{name: "taken out of the index and made again", at: "b.txt", waiting: true, put: func(t *testing.T, wt string) {
		gitIn(t, wt, "rm", "-q", "--cached", "b.txt")
		gittest.WriteFile(t, filepath.Join(wt, "b.txt"), "mine\n")
	}},
}

func symlink(t *testing.T, to, at string) {
	t.Helper()
	if err := os.Symlink(to, at); err != nil {
		t.Fatal(err)
	}
}

// goneRepo is a repository whose trunk dropped, since feature was cut, the
// files filesInTheWay puts its own at. The rebase of feature stops at a.txt
// when conflicts is set, and finishes otherwise.
func goneRepo(t *testing.T, conflicts bool) (dir, wt string, cfg *Config) {
	t.Helper()
	trunk := map[string]string{"t.txt": "trunk\n", ".gitignore": "*.log\n"}
	if conflicts {
		trunk["a.txt"] = "trunk\n"
	}
	dir = repoWith(t, map[string]string{"a.txt": "a\n", "b.txt": "b\n", "gone.txt": "old\n", "gone.log": "old\n", "sub/gone.txt": "old\n"},
		[]map[string]string{trunk}, []map[string]string{{"a.txt": "branch\n"}})
	gitIn(t, dir, "rm", "-q", "gone.txt", "gone.log", "sub/gone.txt")
	gitIn(t, dir, "commit", "-q", "-m", "drop")
	gitIn(t, dir, "remote", "add", "origin", dir)
	gitIn(t, dir, "fetch", "-q", "origin")
	gitIn(t, dir, "config", "core.hooksPath", filepath.Join(dir, ".git", "hooks"))
	return dir, featureWorktree(t, dir).Path, &Config{}
}

// finishedRun rebases feature at wt to its end, as a run of epoch.
func finishedRun(t *testing.T, dir, wt string, cfg *Config, epoch int64) {
	t.Helper()
	if res, err := Rebase(dir, cfg, trunkReq(wt, epoch), nil); err != nil || res.Left != nil {
		t.Fatalf("Rebase = %+v, %v; want it finished", res, err)
	}
	completed(t, dir, wt, "feature", epoch)
}

// standing is everything an undo could change of the repository at dir and
// of each worktree: its refs, every file, and where each HEAD, index, rebase
// and handover is.
func standing(t *testing.T, dir string, worktrees ...string) string {
	t.Helper()
	all := []string{gitIn(t, dir, "for-each-ref")}
	for _, wt := range worktrees {
		busy, err := RebaseInProgress(wt)
		if err != nil {
			t.Fatal(err)
		}
		gitDir, err := GitDir(wt)
		if err != nil {
			t.Fatal(err)
		}
		all = append(all, gitIn(t, wt, "rev-parse", "HEAD"), gitIn(t, wt, "ls-files", "--stage"),
			gitIn(t, wt, "status", "--porcelain", "--ignored"), fmt.Sprintf("rebasing %v", busy),
			contents(t, wt), contents(t, filepath.Join(gitDir, "wt-sync-*")))
	}
	return strings.Join(all, "\n")
}

// contents is what the files at glob hold, those in its folders included.
func contents(t *testing.T, glob string) string {
	t.Helper()
	roots, err := filepath.Glob(glob)
	if err != nil {
		t.Fatal(err)
	}
	var all strings.Builder
	for _, root := range roots {
		err := filepath.WalkDir(root, func(at string, entry fs.DirEntry, err error) error {
			if err != nil || !entry.Type().IsRegular() {
				return err
			}
			data, err := os.ReadFile(at)
			fmt.Fprintf(&all, "%s: %q\n", at, data)
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	return all.String()
}

// refusedFor fails the test unless err names exactly files in the worktree at
// wt as in the way.
func refusedFor(t *testing.T, err error, wt string, files ...string) {
	t.Helper()
	var way *InTheWayError
	if !errors.As(err, &way) {
		t.Fatalf("err %v, want the files in the way", err)
	}
	if way.Dir != wt || !slices.Equal(way.Files, files) {
		t.Fatalf("in the way: %q in %s, want %q in %s", way.Files, way.Dir, files, wt)
	}
}

func TestUndoRefusesToOverwriteAFileGitDoesNotTrack(t *testing.T) {
	t.Parallel()
	for _, waiting := range []bool{false, true} {
		for _, c := range filesInTheWay {
			if c.waiting && !waiting {
				continue
			}
			name := c.name + "/finished run"
			if waiting {
				name = c.name + "/waiting rebase"
			}
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				dir, wt, cfg := goneRepo(t, waiting)
				old := gitIn(t, wt, "rev-parse", "HEAD")
				if waiting {
					handOver(t, dir, wt, cfg, 5, false)
				} else {
					finishedRun(t, dir, wt, cfg, 5)
				}
				c.put(t, wt)
				undo := func() ([]Restored, error) {
					return Undo(dir, listing([]repo.Worktree{{Path: wt, Branch: "feature", Rebasing: waiting}}), nil, "feature", time.Now(), false)
				}
				before := standing(t, dir, wt)
				_, err := undo()
				refusedFor(t, err, wt, c.at)
				if !strings.Contains(err.Error(), "nothing undone") {
					t.Errorf("err %v does not say that nothing is undone", err)
				}
				if now := standing(t, dir, wt); now != before {
					t.Fatalf("the refused undo changed something:\n%s\nwas\n%s", now, before)
				}
				if err := os.Rename(filepath.Join(wt, c.at), filepath.Join(t.TempDir(), "mine")); err != nil {
					t.Fatal(err)
				}
				if _, err := undo(); err != nil {
					t.Fatalf("with the file moved away: %v", err)
				}
				if head, status := gitIn(t, wt, "rev-parse", "HEAD"), gitIn(t, wt, "status", "--porcelain"); head != old || status != "" {
					t.Fatalf("HEAD is %s with %q, want %s and nothing", head, status, old)
				}
			})
		}
	}
}

// Gone.txt, which the run's tip tracks, is the old tip's gone.txt where the file
// system says so, whatever git's setting for it is.
func TestUndoTellsFilesThatDifferInCaseApartByTheFileSystem(t *testing.T) {
	t.Parallel()
	dir, wt, cfg := goneRepo(t, false)
	gittest.WriteFile(t, filepath.Join(dir, "Gone.txt"), "trunk\n")
	gitIn(t, dir, "add", "-A")
	gitIn(t, dir, "commit", "-q", "-m", "add Gone.txt")
	gitIn(t, dir, "fetch", "-q", "origin")
	finishedRun(t, dir, wt, cfg, 5)
	mine, tracked := filepath.Join(wt, "gone.txt"), filepath.Join(wt, "Gone.txt")
	_, err := os.Lstat(mine)
	apart := errors.Is(err, fs.ErrNotExist)
	if apart {
		gittest.WriteFile(t, mine, "mine\n")
	}
	gitIn(t, dir, "config", "core.ignorecase", "true")
	_, err = Undo(dir, listing([]repo.Worktree{{Path: wt, Branch: "feature"}}), nil, "feature", time.Now(), false)
	if apart {
		refusedFor(t, err, wt, "gone.txt")
	} else if err != nil {
		t.Errorf("gone.txt is %s, which git tracks: %v", tracked, err)
	}
}

// The files of every worktree are looked at before any of them changes.
func TestUndoRefusesTheWholeRunForAFileInItsSecondWorktree(t *testing.T) {
	t.Parallel()
	dir, wt, cfg := goneRepo(t, true)
	gitIn(t, dir, "branch", "second", "feature")
	second := dir + "-second"
	gitIn(t, dir, "worktree", "add", "-q", second, "second")
	if _, err := WriteSafety(dir, "second", gitIn(t, dir, "rev-parse", "second"), 5); err != nil {
		t.Fatal(err)
	}
	gitIn(t, second, "reset", "-q", "--hard", "origin/main")
	if err := WriteResult(dir, "second", gitIn(t, dir, "rev-parse", "second"), 5); err != nil {
		t.Fatal(err)
	}
	handOver(t, dir, wt, cfg, 5, false)
	gittest.WriteFile(t, filepath.Join(second, "gone.txt"), "mine\n")

	for _, force := range []bool{false, true} {
		before := standing(t, dir, wt, second)
		_, err := Undo(dir, listing([]repo.Worktree{{Path: wt, Branch: "feature", Rebasing: true}, {Path: second, Branch: "second"}}), nil, "feature", time.Now(), force)
		refusedFor(t, err, second, "gone.txt")
		if now := standing(t, dir, wt, second); now != before {
			t.Fatalf("force %v: the refused undo changed something:\n%s\nwas\n%s", force, now, before)
		}
	}
}

// A file git tracks is not in the way, whatever the two tips hold of it, nor
// is an untracked one the old tip has nothing at.
func TestUndoIsNotStoppedByAFileItDoesNotReplace(t *testing.T) {
	t.Parallel()
	for _, waiting := range []bool{false, true} {
		dir, wt, cfg := goneRepo(t, waiting)
		old := gitIn(t, wt, "rev-parse", "HEAD")
		if waiting {
			handOver(t, dir, wt, cfg, 5, false)
		} else {
			finishedRun(t, dir, wt, cfg, 5)
		}
		gittest.WriteFile(t, filepath.Join(wt, "mine.txt"), "mine\n")
		gittest.WriteFile(t, filepath.Join(wt, "sub", "mine.txt"), "mine\n")
		gittest.WriteFile(t, filepath.Join(wt, "mine.log"), "mine\n")
		// The same text with another time: git's index calls it changed until
		// it reads it again.
		if err := os.Chtimes(filepath.Join(wt, "t.txt"), time.Now(), time.Unix(1, 0)); err != nil {
			t.Fatal(err)
		}
		if _, err := Undo(dir, listing([]repo.Worktree{{Path: wt, Branch: "feature", Rebasing: waiting}}), nil, "feature", time.Now(), false); err != nil {
			t.Fatalf("waiting %v: %v", waiting, err)
		}
		if head := gitIn(t, wt, "rev-parse", "HEAD"); head != old {
			t.Errorf("waiting %v: HEAD is %s, want %s", waiting, head, old)
		}
		if got := gitIn(t, wt, "status", "--porcelain"); got != "?? mine.log\n?? mine.txt\n?? sub/mine.txt" {
			t.Errorf("waiting %v: status %q", waiting, got)
		}
	}
}

// A run that cannot go on puts nothing back over such a file: the rebase stays
// where it stopped, with what a handover of it needs.
func TestARebaseThatFailsIsNotPutBackOverAFileInTheWay(t *testing.T) {
	t.Parallel()
	refuses := "echo mine > gone.txt; echo mine > gone.log; exit 2"
	fails := "echo mine > gone.txt; echo mine > gone.log; echo sabotage >&2; exit 3"
	for name, c := range map[string]struct {
		script  string
		check   bool
		stacked bool
	}{
		"a strategy that failed":                 {script: fails},
		"a parent's stop nobody resolves":        {script: refuses, stacked: true},
		"a parent's check":                       {script: fails, check: true, stacked: true},
		"a rebase whose abort cannot work":       {script: "rm -f \"$(git rev-parse --absolute-git-dir)/rebase-merge/orig-head\"; " + fails},
		"a strategy that failed beside a parent": {script: fails, stacked: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir, wt, cfg := goneRepo(t, !c.check)
			if c.check {
				cfg.EachCommit = []EachCommit{{Run: c.script, Paths: []string{"**"}}}
				gittest.WriteFile(t, filepath.Join(wt, "b.txt"), "branch\n")
				gitIn(t, wt, "commit", "-q", "-am", "branch: more")
			} else {
				gittest.WriteExecutable(t, filepath.Join(dir, "bin", "break"), "#!/bin/sh\n"+c.script+"\n")
				gittest.WriteFile(t, filepath.Join(dir, ConfigFile), "conflicts:\n  - paths: [a.txt]\n    strategy: script\n    run: bin/break\n")
				gitIn(t, dir, "add", "-A")
				gitIn(t, dir, "commit", "-q", "-m", "declare")
				gitIn(t, dir, "fetch", "-q", "origin")
				var err error
				if cfg, err = LoadFromTrunk(dir, "main"); err != nil {
					t.Fatal(err)
				}
			}
			req := trunkReq(wt, 11)
			req.Stacked = c.stacked
			res, err := Rebase(dir, cfg, req, nil)
			refusedFor(t, err, wt, "gone.log", "gone.txt")
			if !strings.Contains(err.Error(), SafetyRef("feature", 11)) {
				t.Errorf("err %v does not name the old tip", err)
			}
			for _, file := range []string{"gone.txt", "gone.log"} {
				if data, err := os.ReadFile(filepath.Join(wt, file)); err != nil || string(data) != "mine\n" {
					t.Errorf("%s is %q, %v", file, data, err)
				}
			}
			if busy, err := RebaseInProgress(wt); err != nil || !busy {
				t.Fatalf("RebaseInProgress = %v, %v; want the rebase left", busy, err)
			}
			if res.Restored || res.Left == nil {
				t.Fatalf("restored %v, left %+v; want the stop it was left at", res.Restored, res.Left)
			}
			if c.check != (res.Left.Check != nil) {
				t.Errorf("check %+v", res.Left.Check)
			}
			if c.check {
				dir, err := rebaseDir(wt)
				if err != nil {
					t.Fatal(err)
				}
				todo, err := readCommandsWithFoldEnd(dir, todoList)
				if err != nil || len(todo) != 1 || todo[0].name != "pick" {
					t.Errorf("the rest of the rebase is %+v, %v; want the pick alone, with no stop of the run's", todo, err)
				}
			}
			if want := []string{"a.txt"}; !c.check && !slices.Equal(res.Left.Left, want) {
				t.Errorf("left to resolve: %q, want %q", res.Left.Left, want)
			}
		})
	}
}

// A run that fast-forwarded the branch first has two tips behind it: the
// abort goes back to the remote's, and the reset to the one the run found.
func TestUndoLooksAtTheTipTheAbortGoesThrough(t *testing.T) {
	t.Parallel()
	dir, wt, cfg := goneRepo(t, true)
	found := gitIn(t, wt, "rev-parse", "HEAD")
	gittest.WriteFile(t, filepath.Join(wt, "theirs.txt"), "theirs\n")
	gitIn(t, wt, "add", "-A")
	gitIn(t, wt, "commit", "-q", "-m", "theirs")
	forwarded := gitIn(t, wt, "rev-parse", "HEAD")
	handOver(t, dir, wt, cfg, 5, false)
	gitIn(t, dir, "update-ref", SafetyRef("feature", 5), found)
	gitIn(t, dir, "update-ref", forwardRef("feature", 5), forwarded)
	gittest.WriteFile(t, filepath.Join(wt, "theirs.txt"), "mine\n")
	before := standing(t, dir, wt)
	undo := func() error {
		_, err := Undo(dir, listing([]repo.Worktree{{Path: wt, Branch: "feature", Rebasing: true}}), nil, "feature", time.Now(), false)
		return err
	}
	refusedFor(t, undo(), wt, "theirs.txt")
	if now := standing(t, dir, wt); now != before {
		t.Fatalf("the refused undo changed something:\n%s\nwas\n%s", now, before)
	}
	if err := os.Remove(filepath.Join(wt, "theirs.txt")); err != nil {
		t.Fatal(err)
	}
	if err := undo(); err != nil {
		t.Fatal(err)
	}
	if head := gitIn(t, wt, "rev-parse", "HEAD"); head != found {
		t.Errorf("HEAD is %s, want %s", head, found)
	}
}

// The line of an edit whose layers were refused stays rebased rather than
// take the place of a file git ignores.
func TestPutBackLineLeavesTheLineWhereAFileIsInTheWay(t *testing.T) {
	t.Parallel()
	dir, wt, cfg := goneRepo(t, false)
	old := gitIn(t, wt, "rev-parse", "HEAD")
	finishedRun(t, dir, wt, cfg, 5)
	tip := gitIn(t, wt, "rev-parse", "HEAD")
	gittest.WriteFile(t, filepath.Join(wt, "gone.log"), "mine\n")
	rec := &StackRecord{Format: StackFormat, Epoch: 5, Work: "feature", Branch: "feature", Path: wt, Onto: gitIn(t, dir, "rev-parse", "main"),
		Line: Line{Base: gitIn(t, dir, "merge-base", "main", old), Head: old}, Edit: &EditStop{Commit: old, Amended: tip}}
	why, restored, _ := PutBackLine(dir, rec, tip, "refused")
	if restored || !strings.Contains(why, `"gone.log"`) || !strings.Contains(why, "wt sync undo feature") {
		t.Errorf("restored %v: %s", restored, why)
	}
	if head := gitIn(t, wt, "rev-parse", "HEAD"); head != tip {
		t.Errorf("HEAD is %s, want %s", head, tip)
	}
	if data, err := os.ReadFile(filepath.Join(wt, "gone.log")); err != nil || string(data) != "mine\n" {
		t.Errorf("gone.log is %q, %v", data, err)
	}
	if err := os.Remove(filepath.Join(wt, "gone.log")); err != nil {
		t.Fatal(err)
	}
	if why, restored, _ := PutBackLine(dir, rec, tip, "refused"); !restored || gitIn(t, wt, "rev-parse", "HEAD") != old {
		t.Errorf("with the file gone: restored %v: %s", restored, why)
	}
}

// A submodule's folder is no file in the way, whatever is in it: a reset
// leaves it as it is.
func TestUndoIsNotStoppedByASubmodule(t *testing.T) {
	t.Parallel()
	dir, wt, _ := goneRepo(t, false)
	head := gitIn(t, dir, "rev-parse", "HEAD")
	gitIn(t, wt, "update-index", "--add", "--cacheinfo", "160000,"+head+",module")
	gitIn(t, wt, "commit", "-q", "-m", "a submodule")
	gittest.WriteFile(t, filepath.Join(wt, "module", ".git"), "gitdir: elsewhere\n")
	if err := AskInTheWay(wt, "feature"); err != nil {
		t.Fatal(err)
	}
}

// A tracked change made after the questions are asked stops the reset.
func TestResetKeepingKeepsATrackedChange(t *testing.T) {
	t.Parallel()
	dir, wt, cfg := goneRepo(t, false)
	old := gitIn(t, wt, "rev-parse", "HEAD")
	finishedRun(t, dir, wt, cfg, 5)
	gittest.WriteFile(t, filepath.Join(wt, "t.txt"), "mine\n")
	before := standing(t, dir, wt)
	if err := resetKeeping(wt, old); err == nil {
		t.Error("the reset went through over a change to t.txt")
	}
	if now := standing(t, dir, wt); now != before {
		t.Errorf("the refused reset changed something:\n%s\nwas\n%s", now, before)
	}
}
