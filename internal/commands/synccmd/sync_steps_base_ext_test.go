package synccmd_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/anlindstrom/wt/internal/commands/kit"
	"github.com/anlindstrom/wt/internal/commands/synccmd"
	"github.com/anlindstrom/wt/internal/commands/synccmd/synccmdtest"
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
	ctx            *kit.Context
	main, bPath    string
	oldA, newA     string
	block          string
	aCommits       []string
	oldB           string
	step, subject  string
	rewrittenOnTop func(string)
}

func newStepsBase(t *testing.T, aWorktree bool) *stepsBase {
	t.Helper()
	s := &stepsBase{block: filepath.Join(t.TempDir(), "down"), subject: "chore: regenerate after rebase"}
	s.step = "test ! -e " + s.block + " && ./gen.sh"
	if err := os.WriteFile(s.block, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	yaml := "defer:\n  - run: " + s.step + "\n    paths: [generated/**]\n    each: layer\n    fold: owner\n" +
		"    commit: \"" + s.subject + "\"\n"
	wtDir := ""
	s.ctx, s.main = synccmdtest.OpenLine(t, func(main, dir string) {
		wtDir = dir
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
			gittest.Git(t, main, "worktree", "add", "-q", filepath.Join(dir, "layer-a"), "layer-a")
		}
	})
	_ = wtDir
	s.aCommits = strings.Fields(gittest.Git(t, s.main, "rev-list", "main.."+s.newA))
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
	opts.Steps = &synccmd.StepsOptions{}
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
	s := newStepsBase(t, false)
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
