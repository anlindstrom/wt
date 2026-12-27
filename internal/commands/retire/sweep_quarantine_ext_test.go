package retire_test

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/anlindstrom/wt/internal/agents"
	"github.com/anlindstrom/wt/internal/commands/provision/provisiontest"
	"github.com/anlindstrom/wt/internal/commands/retire"
	"github.com/anlindstrom/wt/internal/commands/retire/retiretest"
	"github.com/anlindstrom/wt/internal/commands/testkit"
	"github.com/anlindstrom/wt/internal/github"
	"github.com/anlindstrom/wt/internal/gittest"
	"github.com/anlindstrom/wt/internal/jsonout"
	"github.com/anlindstrom/wt/internal/quarantine"
)

// The folder that exists, or a worktree on another volume, refuses the
// sweep before anything is deleted.
func TestSweepQuarantineRefusesBeforeAnyChange(t *testing.T) {
	t.Parallel()
	for _, why := range []string{"exists", "volume"} {
		t.Run(why, func(t *testing.T) {
			t.Parallel()
			ctx, main, _ := testkit.SweepRepo(t)
			testkit.BranchWithWork(t, main, "done-work", 1)
			testkit.LandOnMain(t, main, "done-work")
			path := provisiontest.MergedWorktree(t, ctx, "fix/stay")
			dir := testkit.TrashFor(t, ctx)
			var h *quarantine.Hooks
			switch why {
			case "exists":
				if err := os.Mkdir(dir, 0o755); err != nil {
					t.Fatal(err)
				}
			case "volume":
				h = &quarantine.Hooks{DeviceOf: func(p string) (uint64, error) {
					if p == filepath.Dir(dir) {
						return 4242, nil
					}
					return quarantine.DeviceOf(p)
				}}
			}
			opts := retire.SweepOptions{NoFetch: true, Agents: []agents.Agent{}, PRs: map[string]github.PR{}, Quarantine: dir,
				QuarantineHooks: h}
			r, human, err := retiretest.SweepJSON(t, ctx, opts)
			if err == nil || r.Outcome != jsonout.OutcomeRefused || r.Error == nil {
				t.Fatalf("want a refusal: %v %+v\n%s", err, r, human)
			}
			if !testkit.Exists(path) || !ctx.Repo.BranchExists("done-work") {
				t.Error("nothing may be swept")
			}
		})
	}
}

// A quarantine folder that cannot be used refuses the sweep even when only
// branches would go.
func TestSweepQuarantineRefusesABranchOnlySweep(t *testing.T) {
	t.Parallel()
	ctx, main, _ := testkit.SweepRepo(t)
	testkit.BranchWithWork(t, main, "done-work", 1)
	testkit.LandOnMain(t, main, "done-work")
	dir := testkit.TrashFor(t, ctx)
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	opts := retire.SweepOptions{NoFetch: true, Agents: []agents.Agent{}, PRs: map[string]github.PR{}, Quarantine: dir}
	r, human, err := retiretest.SweepJSON(t, ctx, opts)
	if err == nil || r.Outcome != jsonout.OutcomeRefused || !ctx.Repo.BranchExists("done-work") {
		t.Fatalf("want a refusal: %v %+v\n%s", err, r, human)
	}
}

// The plan a tool reads says where the worktrees go, refuses a folder that
// cannot be used, and its token holds the run to the same folder: a token
// read for a quarantine does not let a run delete instead.
func TestSweepPlanJSONCarriesTheQuarantine(t *testing.T) {
	t.Parallel()
	ctx, _, _ := testkit.SweepRepo(t)
	provisiontest.MergedWorktree(t, ctx, "fix/planned")
	dir := testkit.TrashFor(t, ctx)
	opts := retire.SweepOptions{NoFetch: true, Agents: []agents.Agent{}, PRs: map[string]github.PR{}, Quarantine: dir}
	p, err := retiretest.SweepPlanJSON(t, ctx, opts)
	if err != nil || p.Token == nil || p.Quarantine == nil || *p.Quarantine != dir {
		t.Fatalf("%v %+v", err, p)
	}
	plain := opts
	plain.Quarantine = ""
	q, _ := retiretest.SweepPlanJSON(t, ctx, plain)
	if q.Token == nil || *q.Token == *p.Token {
		t.Error("the token must differ with and without a quarantine")
	}
	plain.Expect = *p.Token
	if r, _, err := retiretest.SweepJSON(t, ctx, plain); err == nil || r.Outcome != jsonout.OutcomeRefused {
		t.Errorf("a run without the quarantine must refuse the token: %v %+v", err, r)
	}

	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if p, err := retiretest.SweepPlanJSON(t, ctx, opts); err == nil || p.Error == nil || p.Token != nil {
		t.Errorf("a folder that is there already refuses the plan: %v %+v", err, p)
	}
}

// A worktree that moved and whose run then failed is reported as what it
// is, not as kept.
func TestSweepSaysAPartialMoveIsPartial(t *testing.T) {
	t.Parallel()
	ctx, _, _ := testkit.SweepRepo(t)
	provisiontest.MergedWorktree(t, ctx, "fix/half")
	dir := testkit.TrashFor(t, ctx)
	h := &quarantine.Hooks{AfterRename: func(to string) error {
		if filepath.Base(to) == "admin" {
			return errors.New("fsync: input/output error")
		}
		return nil
	}}
	opts := retire.SweepOptions{NoFetch: true, Agents: []agents.Agent{}, PRs: map[string]github.PR{}, Quarantine: dir,
		QuarantineHooks: h}
	r, human, _ := retiretest.SweepJSON(t, ctx, opts)
	if strings.Contains(human, "- kept half") || !strings.Contains(human, "partly done") {
		t.Errorf("the output must say it is partly done, not kept:\n%s", human)
	}
	if r.Outcome != jsonout.OutcomePartial {
		t.Errorf("outcome %s", r.Outcome)
	}
}

func TestSweepQuarantineRefusesAFolderInsideTheRepository(t *testing.T) {
	t.Parallel()
	ctx, main, _ := testkit.SweepRepo(t)
	path := provisiontest.MergedWorktree(t, ctx, "fix/stays")
	opts := retire.SweepOptions{NoFetch: true, Agents: []agents.Agent{}, PRs: map[string]github.PR{},
		Quarantine: filepath.Join(main, "trash-q")}
	if r, _, err := retiretest.SweepJSON(t, ctx, opts); err == nil || r.Outcome != jsonout.OutcomeRefused || !testkit.Exists(path) {
		t.Errorf("want a refusal: %v %+v", err, r)
	}
}

// Where the git dir is decides whether the folder is in it: a git that does
// not say refuses the sweep, even one that only deletes branches.
func TestSweepQuarantineRefusesWhenTheGitDirCannotBeRead(t *testing.T) {
	// In its own process: sets PATH.
	if gittest.OwnProcess(t) {
		return
	}
	ctx, main, _ := testkit.SweepRepo(t)
	testkit.BranchWithWork(t, main, "done-work", 1)
	testkit.LandOnMain(t, main, "done-work")
	gittest.FakeGit(t, `case "$*" in *--git-common-dir) echo 'fatal: cannot read it' >&2; exit 128;; esac`)
	opts := retire.SweepOptions{NoFetch: true, Agents: []agents.Agent{}, PRs: map[string]github.PR{}, Quarantine: testkit.TrashFor(t, ctx)}
	r, human, err := retiretest.SweepJSON(t, ctx, opts)
	if err == nil || !strings.Contains(err.Error(), "cannot read it") || !ctx.Repo.BranchExists("done-work") {
		t.Fatalf("want a refusal with what git said: %v %+v\n%s", err, r, human)
	}
}

// A quarantine folder that is not at its recorded path may only have been
// moved, so a later sweep leaves its pins: they are all that holds the
// commits of the branch the first sweep deleted.
func TestSweepKeepsThePinsOfAQuarantineMovedElsewhere(t *testing.T) {
	t.Parallel()
	ctx, main, _ := testkit.SweepRepo(t)
	path := provisiontest.MergedWorktree(t, ctx, "fix/aside")
	dir := testkit.TrashFor(t, ctx)
	opts := retire.SweepOptions{NoFetch: true, Agents: []agents.Agent{}, PRs: map[string]github.PR{}}
	aside := opts
	aside.Quarantine = dir
	if _, human, err := retiretest.SweepJSON(t, ctx, aside); err != nil {
		t.Fatalf("%v\n%s", err, human)
	}
	folder := filepath.Join(dir, filepath.Base(path))
	before := testkit.GitOut(t, main, "for-each-ref", "--format=%(refname) %(objectname)", "refs/wt-quarantine/")
	if !testkit.Exists(folder) || !strings.Contains(before, "/tip ") {
		t.Fatalf("the first sweep should quarantine into %s and pin the tip:\n%s", folder, before)
	}
	if err := os.Rename(folder, filepath.Join(t.TempDir(), "elsewhere")); err != nil {
		t.Fatal(err)
	}
	testkit.BranchWithWork(t, main, "done-work", 1)
	testkit.LandOnMain(t, main, "done-work")
	if _, human, err := retiretest.SweepJSON(t, ctx, opts); err != nil {
		t.Fatalf("%v\n%s", err, human)
	}
	after := testkit.GitOut(t, main, "for-each-ref", "--format=%(refname) %(objectname)", "refs/wt-quarantine/")
	if after != before {
		t.Errorf("the second sweep changed the pins:\nbefore:\n%s\nafter:\n%s", before, after)
	}
}
