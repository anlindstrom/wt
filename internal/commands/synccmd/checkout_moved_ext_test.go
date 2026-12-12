package synccmd_test

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/anlindstrom/wt/internal/agents"
	"github.com/anlindstrom/wt/internal/commands/provision/provisiontest"
	"github.com/anlindstrom/wt/internal/commands/synccmd"
	"github.com/anlindstrom/wt/internal/commands/synccmd/synccmdtest"
	"github.com/anlindstrom/wt/internal/commands/syncrun"
	"github.com/anlindstrom/wt/internal/commands/testkit"
	"github.com/anlindstrom/wt/internal/gittest"
	"github.com/anlindstrom/wt/internal/wtsync"
)

// allRefs is every ref of the repository with the commit it names.
func allRefs(t *testing.T, main string) string {
	t.Helper()
	return testkit.GitOut(t, main, "for-each-ref", "--format=%(refname) %(objectname)")
}

// The worktree is switched to another branch between triage and the lock. A
// rebase moves whatever the worktree has checked out, so the run moves no
// ref: not the branch it selected, and not the one checked out now. Its row
// names no recovery, as nothing moved.
func TestSyncRunMovesNoRefWhenTheWorktreeSwitchedBranchBeforeTheLock(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration: a sync run over real repositories and worktrees")
	}
	for name, at := range map[string]string{"at the same commit": "HEAD", "at another commit": "HEAD~1"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx, bump := provisiontest.RunFixture(t, false)
			main := ctx.Repo.MainRoot
			var before string
			opts := synccmdtest.NoAgents()
			// The second listing is the last thing before the lock.
			opts.Relist = func() ([]agents.Agent, error) {
				testkit.GitOut(t, bump, "checkout", "-q", "-b", "elsewhere", at)
				before = allRefs(t, main)
				return []agents.Agent{}, nil
			}
			run, err := synccmdtest.SyncRunJSON(t, ctx, []string{"bump"}, opts)
			row := run.Worktrees[0]
			if err == nil || !strings.Contains(str(row.Reason), "no longer on feat_wt/bump") {
				t.Errorf("err %v, reason %q", err, str(row.Reason))
			}
			if row.Result != syncrun.ResultRestored || row.Recovery != nil || row.SafetyRef != nil {
				t.Errorf("result %s, recovery %q, safety ref %q", row.Result, str(row.Recovery), str(row.SafetyRef))
			}
			if after := allRefs(t, main); after != before {
				t.Fatalf("refs moved:\nbefore:\n%s\nafter:\n%s", before, after)
			}
		})
	}
}

// The worktree moves once the run has started git, in its pre-rebase hook, and
// no rebase begins. The run moves no ref and its row names no recovery.
func TestSyncRunMovesNoRefWhenTheWorktreeMovedBeforeTheRebaseBegan(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration: a sync run over real repositories and worktrees")
	}
	const commit = "git commit -q --no-verify --allow-empty -m mine"
	for name, hook := range map[string]string{
		"a commit on the branch":       commit + "; exit 1",
		"another branch with a commit": "git checkout -q -b elsewhere; " + commit + "; exit 1",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx, _ := provisiontest.RunFixture(t, false)
			main := ctx.Repo.MainRoot
			before := filepath.Join(t.TempDir(), "before")
			gittest.WriteExecutable(t, filepath.Join(main, ".git", "hooks", "pre-rebase"),
				"#!/bin/sh\ntrap 'git for-each-ref --format=\"%(refname) %(objectname)\" refs/heads > \""+before+"\"' EXIT\n"+hook+"\n")
			run, err := synccmdtest.SyncRunJSON(t, ctx, []string{"bump"}, synccmdtest.NoAgents())
			row := run.Worktrees[0]
			if err == nil || !strings.Contains(str(row.Reason), "nothing is rebased: run it again") {
				t.Errorf("err %v, reason %q", err, str(row.Reason))
			}
			if row.Result != syncrun.ResultRestored || row.Recovery != nil || row.SafetyRef != nil {
				t.Errorf("result %s, recovery %q, safety ref %q", row.Result, str(row.Recovery), str(row.SafetyRef))
			}
			want, err := os.ReadFile(before)
			if err != nil {
				t.Fatal(err)
			}
			if after := testkit.GitOut(t, main, "for-each-ref", "--format=%(refname) %(objectname)", "refs/heads", wtsync.SafetyPrefix); after != strings.TrimSpace(string(want)) {
				t.Errorf("refs:\n%s\nwant those the hook left:\n%s", after, want)
			}
		})
	}
}

// A commit lands on the branch between triage and the lock: the row the run
// printed, and the verdict it reached, describe the commit before it, so the
// run refuses and moves no ref.
func TestSyncRunRefusesABranchThatMovedSinceTriage(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration: a sync run over real repositories and worktrees")
	}
	ctx, bump := provisiontest.RunFixture(t, false)
	main := ctx.Repo.MainRoot
	var before string
	opts := synccmdtest.NoAgents()
	// The second listing is the last thing before the lock.
	opts.Relist = func() ([]agents.Agent, error) {
		testkit.GitOut(t, bump, "commit", "-q", "--allow-empty", "-m", "landed since triage")
		before = allRefs(t, main)
		return []agents.Agent{}, nil
	}
	var out bytes.Buffer
	err := synccmd.SyncRebase(ctx, []string{"bump"}, opts, &out)
	if err == nil || !strings.Contains(out.String(), "refused: bump: changed since triage: feat_wt/bump moved") {
		t.Errorf("err %v\n%s", err, out.String())
	}
	if after := allRefs(t, main); after != before {
		t.Fatalf("refs moved:\nbefore:\n%s\nafter:\n%s", before, after)
	}
}
