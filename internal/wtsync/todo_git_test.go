package wtsync

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/anlindstrom/wt/internal/gittest"
)

// checkedRepo is a worktree on feature whose rebase has a list to edit, as
// every commit is checked, and the way to its pre-rebase hook.
func checkedRepo(t *testing.T) (dir, wt string, cfg *Config, hook string) {
	t.Helper()
	dir, wt, cfg = runRepo(t, []map[string]string{{"a.txt": "trunk\n"}}, []map[string]string{{"b.txt": "b1\n"}, {"b.txt": "b2\n"}})
	cfg.EachCommit = []EachCommit{{Run: "true", Paths: []string{"*.txt"}}}
	return dir, wt, cfg, filepath.Join(dir, ".git", "hooks", "pre-rebase")
}

func TestARebaseWhoseListIsEditedRunsThePreRebaseHookOnce(t *testing.T) {
	t.Parallel()
	dir, wt, cfg, hook := checkedRepo(t)
	ran := filepath.Join(t.TempDir(), "ran")
	gittest.WriteExecutable(t, hook, "#!/bin/sh\necho ran >> '"+ran+"'\n")
	res, err := Rebase(dir, cfg, trunkReq(wt, 1), nil)
	if err != nil || res.Checked != 2 {
		t.Fatalf("Rebase = %+v, %v; want 2 commits checked", res, err)
	}
	if got := readWT(t, filepath.Dir(ran), "ran"); got != "ran\n" {
		t.Errorf("the hook ran:\n%s", got)
	}
}

func TestARebaseThatCannotStartIsPutBack(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct{ hook, why string }{
		"a hook that refuses is reported as git reports it": {"echo not today >&2; exit 1", "not today"},
		// git has read its trunk when it runs the hook, so only the second
		// start goes by the one the hook leaves.
		"trunk moves between wt's two starts": {"git update-ref refs/remotes/origin/main origin/main~1", "run it again"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir, wt, cfg, hook := checkedRepo(t)
			gittest.WriteExecutable(t, hook, "#!/bin/sh\n"+c.hook+"\n")
			tip := gitIn(t, wt, "rev-parse", "HEAD")
			res, err := Rebase(dir, cfg, trunkReq(wt, 1), nil)
			if err == nil || !strings.Contains(err.Error(), c.why) || !res.Restored {
				t.Fatalf("restored %v, err %v; want %q", res.Restored, err, c.why)
			}
			if busy, err := RebaseInProgress(wt); err != nil || busy {
				t.Errorf("a rebase is in progress: %v, %v", busy, err)
			}
			if got := gitIn(t, wt, "rev-parse", "HEAD"); got != tip || gitIn(t, wt, "branch", "--show-current") != "feature" {
				t.Errorf("HEAD is %s, want feature at %s", got, tip)
			}
		})
	}
}

// A start runs git's pre-rebase hook, and for a list to edit the first of the
// two does: what the hook does comes before the rebase begins.
func TestWhatIsCheckedOutBeforeARebaseBeginsStays(t *testing.T) {
	t.Parallel()
	const commit, other = "git commit -q --no-verify --allow-empty -m mine", "git checkout -q -b other"
	for name, c := range map[string]struct {
		hook, branch string
		oneStart     bool
		fastForward  bool
	}{
		"a commit on the branch":                                 {hook: commit, branch: "feature"},
		"a commit on the branch, and git then refuses":           {hook: commit + "; exit 1", branch: "feature"},
		"another branch at the same commit":                      {hook: other, branch: "other"},
		"another branch with a commit":                           {hook: other + "; " + commit, branch: "other"},
		"a commit in the one start of a list that stays":         {hook: commit + "; exit 1", branch: "feature", oneStart: true},
		"another branch in the one start":                        {hook: other + "; " + commit + "; exit 1", branch: "other", oneStart: true},
		"a commit on a branch the run fast-forwarded":            {hook: commit, branch: "feature", fastForward: true},
		"a commit in the one start after the run fast-forwarded": {hook: commit + "; exit 1", branch: "feature", oneStart: true, fastForward: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir, wt, cfg, hook := checkedRepo(t)
			if c.oneStart {
				cfg.EachCommit = nil
			}
			req, says := trunkReq(wt, 1), "nothing is rebased: run it again"
			if c.fastForward {
				safety, err := WriteSafety(dir, "feature", gitIn(t, wt, "rev-parse", "HEAD~1"), 1)
				if err != nil {
					t.Fatal(err)
				}
				req.Safety = safety
				says += "; the tip before the fast-forward is " + safety.Ref
			}
			left := filepath.Join(t.TempDir(), "left")
			gittest.WriteExecutable(t, hook, "#!/bin/sh\ntrap 'git for-each-ref refs/heads > \""+left+"\"' EXIT\n"+c.hook+"\n")
			res, err := Rebase(dir, cfg, req, nil)
			if err == nil || !strings.HasSuffix(err.Error(), says) || res.Restored {
				t.Errorf("restored %v, err %v", res.Restored, err)
			}
			want := strings.TrimSpace(readWT(t, filepath.Dir(left), "left"))
			if got := gitIn(t, wt, "for-each-ref", "refs/heads"); got != want {
				t.Errorf("the branches are\n%s\nthe hook left\n%s", got, want)
			}
			if got := gitIn(t, wt, "branch", "--show-current"); got != c.branch {
				t.Errorf("on %q, want %s", got, c.branch)
			}
			// Only what the run fast-forwarded first is left to recover.
			if refs := gitIn(t, dir, "for-each-ref", "--format=%(refname)", SafetyPrefix); res.Safety != req.Safety || refs != req.Safety.Ref {
				t.Errorf("safety %+v, refs %q; want %+v", res.Safety, refs, req.Safety)
			}
		})
	}
}

// The stop an edit run was asked for is a person's: it is not taken out of the
// list with the run's own at a conflict before it.
func TestAConflictBeforeTheEditStopLeavesTheEditInTheList(t *testing.T) {
	t.Parallel()
	dir, wt, cfg := runRepo(t, []map[string]string{{"a.txt": "trunk\n"}},
		[]map[string]string{{"a.txt": "branch\n"}, {"b.txt": "b1\n"}, {"b.txt": "b2\n"}})
	edit, last := gitIn(t, wt, "rev-parse", "HEAD~1"), gitIn(t, wt, "rev-parse", "HEAD")
	req := trunkReq(wt, 1)
	req.Edit, req.Content = &EditStop{Commit: edit}, func(string, EditStop, []string) string { return "" }
	res, err := Rebase(dir, cfg, req, nil)
	if err != nil || res.Left == nil || res.Left.Index != 1 {
		t.Fatalf("Rebase = %+v, %v; want a handover at the first commit", res, err)
	}
	if got, want := listLeft(t, wt), "edit "+edit+"\npick "+last; got != want {
		t.Errorf("list:\n%s\nwant:\n%s", got, want)
	}
}

// listLeft is the commands a stopped rebase has left, by name and commit.
func listLeft(t *testing.T, wt string) string {
	t.Helper()
	dir, err := rebaseDir(wt)
	if err != nil {
		t.Fatal(err)
	}
	cmds, err := readCommandsWithFoldEnd(dir, todoList)
	if err != nil {
		t.Fatal(err)
	}
	var lines []string
	for _, c := range cmds {
		lines = append(lines, c.name+" "+c.id)
	}
	return strings.Join(lines, "\n")
}

// What git wrote to disk goes back through --edit-todo, with full ids and the
// letters of a person's own edit.
func TestStripMarksLeavesTheListOfAPlainRebase(t *testing.T) {
	t.Parallel()
	_, wt, _, _ := checkedRepo(t)
	one, two := gitIn(t, wt, "rev-parse", "HEAD~1"), gitIn(t, wt, "rev-parse", "HEAD")
	closing := gitIn(t, wt, "commit-tree", "-m", foldEndSubject, "HEAD^{tree}")
	env, err := sequenceEditor(t.TempDir(), `printf '%s\n' break 'edit `+one+`' 'fixup `+two+`' 'fixup `+closing+` # `+foldEndSubject+`' break > "$1"`)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := gitEnv(wt, env, nil, "rebase", "-i", "origin/main"); err != nil {
		t.Fatal(err)
	}
	if _, err := gitEnv(wt, rebaseEnv, nil, "-c", "rebase.abbreviateCommands=true", "rebase", "--edit-todo"); err != nil {
		t.Fatal(err)
	}
	dir, err := rebaseDir(wt)
	if err != nil {
		t.Fatal(err)
	}
	letters, err := os.ReadFile(filepath.Join(dir, todoList))
	if err != nil {
		t.Fatal(err)
	}
	if got := string(letters); !strings.HasPrefix(got, "e "+one) || !strings.HasSuffix(got, "\nb\n") {
		t.Fatalf("the list to strip is\n%s", got)
	}
	if err := StripMarks(wt); err != nil {
		t.Fatal(err)
	}
	if got, want := listLeft(t, wt), "pick "+one+"\nfixup "+two+"\nfixup "+closing; got != want {
		t.Errorf("list:\n%s\nwant:\n%s", got, want)
	}
}
