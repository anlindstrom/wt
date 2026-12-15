package admin

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/anlindstrom/wt/internal/agents"
	"github.com/anlindstrom/wt/internal/commands/kit"
	"github.com/anlindstrom/wt/internal/commands/provision"
	"github.com/anlindstrom/wt/internal/commands/testkit"
	"github.com/anlindstrom/wt/internal/gittest"
	"github.com/anlindstrom/wt/internal/wtsync"
)

// noSessions is the option set every test here starts from: no agent session
// lives in a temporary repository, and asking `claude agents` about it would
// make the test depend on the machine running it.
func noSessions() MigrateOptions { return MigrateOptions{Agents: []agents.Agent{}} }

// The case that started this: a worktree Superset made at a uuid path, on a
// branch outside the convention, that has to end up under another type and
// another name.
func TestMigrateRetypesRenamesAndMovesInOneGo(t *testing.T) {
	t.Parallel()
	main := testkit.CommittedRepo(t, testkit.MinimalConf)
	ctx, _ := kit.Open(main, io.Discard)
	from := testkit.WorktreeAt(t, main, "fix/flaky-test", filepath.Join(ctx.Repo.Parent,
		"demo_wt", "feat_wt", "5f2c8e10-7d3a-4b6e-9c01-2a4f6b8d0e13", "local-cache"))
	testkit.MustWrite(t, filepath.Join(from, "precious.txt"), "real work")

	var buf bytes.Buffer
	got, err := Migrate(ctx, from, "fix/local-cache", noSessions(), &buf)
	if err != nil {
		t.Fatalf("Migrate: %v\n%s", err, buf.String())
	}
	want := filepath.Join(ctx.Repo.Parent, "demo_wt", "fix_wt", "local-cache")
	if got != want {
		t.Errorf("got %q, want %q", got, want)
	}
	if branch := ctx.Repo.BranchAt(want); branch != "fix_wt/local-cache" {
		t.Errorf("branch = %q, want fix_wt/local-cache", branch)
	}
	if body := testkit.MustRead(t, filepath.Join(want, "precious.txt")); body != "real work" {
		t.Errorf("the work did not travel: %q", body)
	}
}

// A branch with no type at all — Superset mints these — is fitted to the
// convention without the user having to say anything twice.
func TestMigrateFitsATypelessBranchToTheConvention(t *testing.T) {
	t.Parallel()
	main := testkit.CommittedRepo(t, testkit.MinimalConf)
	ctx, _ := kit.Open(main, io.Discard)
	testkit.WorktreeAt(t, main, "api_tidy", filepath.Join(ctx.Repo.Parent,
		"demo_wt", "demo", "feat_wt", "new_parser"))

	var buf bytes.Buffer
	got, err := Migrate(ctx, "api_tidy", "", noSessions(), &buf)
	if err != nil {
		t.Fatalf("Migrate: %v\n%s", err, buf.String())
	}
	want := filepath.Join(ctx.Repo.Parent, "demo_wt", "feat_wt", "api_tidy")
	if got != want {
		t.Errorf("got %q, want %q", got, want)
	}
	if branch := ctx.Repo.BranchAt(want); branch != "feat_wt/api_tidy" {
		t.Errorf("branch = %q, want feat_wt/api_tidy", branch)
	}
}

// A branch that is <known type>/<name> already says which type it is; the
// slash is just missing the suffix.
func TestMigrateReadsTheTypeOutOfANonConventionBranch(t *testing.T) {
	t.Parallel()
	main := testkit.CommittedRepo(t, testkit.MinimalConf)
	ctx, _ := kit.Open(main, io.Discard)
	testkit.WorktreeAt(t, main, "fix/flaky-test", filepath.Join(ctx.Repo.Parent, "demo-idiot"))

	var buf bytes.Buffer
	got, err := Migrate(ctx, "fix/flaky-test", "", noSessions(), &buf)
	if err != nil {
		t.Fatalf("Migrate: %v\n%s", err, buf.String())
	}
	want := filepath.Join(ctx.Repo.Parent, "demo_wt", "fix_wt", "flaky-test")
	if got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

// The work name, the branch and the path are the three columns `wt list`
// prints; all three must name the same worktree.
func TestMigrateAcceptsEveryWayAWorktreeIsPrinted(t *testing.T) {
	t.Parallel()
	for _, how := range []string{"work", "branch", "path"} {
		t.Run(how, func(t *testing.T) {
			main := testkit.CommittedRepo(t, testkit.MinimalConf)
			ctx, _ := kit.Open(main, io.Discard)
			path := testkit.WorktreeAt(t, main, "feat_wt/cache_stats",
				filepath.Join(ctx.Repo.Parent, "demo-cache_stats"))
			arg := map[string]string{
				"work": "cache_stats", "branch": "feat_wt/cache_stats", "path": path,
			}[how]

			var buf bytes.Buffer
			got, err := Migrate(ctx, arg, "", noSessions(), &buf)
			if err != nil {
				t.Fatalf("Migrate: %v\n%s", err, buf.String())
			}
			want := filepath.Join(ctx.Repo.Parent, "demo_wt", "feat_wt", "cache_stats")
			if got != want {
				t.Errorf("got %q, want %q", got, want)
			}
		})
	}
}

// A destination with no type keeps the type the worktree already has: renaming
// is not retyping.
func TestMigrateKeepsTheTypeWhenOnlyTheNameChanges(t *testing.T) {
	t.Parallel()
	main := testkit.CommittedRepo(t, testkit.MinimalConf)
	ctx, _ := kit.Open(main, io.Discard)
	testkit.WorktreeAt(t, main, "perf_wt/prefetch", filepath.Join(ctx.Repo.Parent, "demo-prefetch"))

	var buf bytes.Buffer
	got, err := Migrate(ctx, "prefetch", "prefilter", noSessions(), &buf)
	if err != nil {
		t.Fatalf("Migrate: %v\n%s", err, buf.String())
	}
	want := filepath.Join(ctx.Repo.Parent, "demo_wt", "perf_wt", "prefilter")
	if got != want {
		t.Errorf("got %q, want %q", got, want)
	}
	if branch := ctx.Repo.BranchAt(want); branch != "perf_wt/prefilter" {
		t.Errorf("branch = %q, want perf_wt/prefilter", branch)
	}
}

// The branch form of a destination is the same answer typed differently.
func TestMigrateAcceptsADestinationWrittenAsABranch(t *testing.T) {
	t.Parallel()
	main := testkit.CommittedRepo(t, testkit.MinimalConf)
	ctx, _ := kit.Open(main, io.Discard)
	testkit.WorktreeAt(t, main, "feat_wt/login", filepath.Join(ctx.Repo.Parent, "demo-login"))

	var buf bytes.Buffer
	got, err := Migrate(ctx, "login", "chore_wt/login", noSessions(), &buf)
	if err != nil {
		t.Fatalf("Migrate: %v\n%s", err, buf.String())
	}
	want := filepath.Join(ctx.Repo.Parent, "demo_wt", "chore_wt", "login")
	if got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

// The plan comes before the move, so a user can read what is about to happen
// to a worktree carrying work.
func TestMigratePrintsWhatItWillDoBeforeDoingIt(t *testing.T) {
	t.Parallel()
	main := testkit.CommittedRepo(t, testkit.MinimalConf)
	ctx, _ := kit.Open(main, io.Discard)
	from := testkit.WorktreeAt(t, main, "fix/flaky-test", filepath.Join(ctx.Repo.Parent, "demo-idiot"))

	var buf bytes.Buffer
	if _, err := Migrate(ctx, from, "fix/local-cache", noSessions(), &buf); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	out := buf.String()
	for _, want := range []string{from, "fix/flaky-test", "fix_wt/local-cache",
		filepath.Join(ctx.Repo.Parent, "demo_wt", "fix_wt", "local-cache")} {
		if !strings.Contains(out, want) {
			t.Errorf("the plan never mentions %q:\n%s", want, out)
		}
	}
}

// Uncommitted work is not a reason to refuse: git's own move carries it.
func TestMigrateMovesADirtyWorktreeAndSaysSo(t *testing.T) {
	t.Parallel()
	main := testkit.CommittedRepo(t, testkit.MinimalConf)
	ctx, _ := kit.Open(main, io.Discard)
	from := testkit.WorktreeAt(t, main, "feat_wt/dirty", filepath.Join(ctx.Repo.Parent, "demo-dirty"))
	testkit.MustWrite(t, filepath.Join(from, "tracked.txt"), "committed")
	testkit.GitIn(t, from, "add", "tracked.txt")
	testkit.GitIn(t, from, "commit", "-q", "-m", "add tracked")
	testkit.MustWrite(t, filepath.Join(from, "tracked.txt"), "edited, not committed")

	var buf bytes.Buffer
	got, err := Migrate(ctx, "dirty", "", noSessions(), &buf)
	if err != nil {
		t.Fatalf("Migrate: %v\n%s", err, buf.String())
	}
	if body := testkit.MustRead(t, filepath.Join(got, "tracked.txt")); body != "edited, not committed" {
		t.Errorf("the edit did not travel: %q", body)
	}
	if !strings.Contains(buf.String(), "uncommitted changes") {
		t.Errorf("the plan should say the checkout is dirty:\n%s", buf.String())
	}
}

// The message a user gets for an argument that names nothing has to say what
// was looked for and where to look.
func TestMigrateSaysWhatItLookedForWhenNothingMatches(t *testing.T) {
	t.Parallel()
	ctx, _ := kit.Open(testkit.CommittedRepo(t, testkit.MinimalConf), io.Discard)
	var buf bytes.Buffer
	_, err := Migrate(ctx, "nosuchthing", "", noSessions(), &buf)
	if err == nil {
		t.Fatal("want an error")
	}
	if !strings.Contains(err.Error(), "nosuchthing") || !strings.Contains(err.Error(), "wt list") {
		t.Errorf("unhelpful message: %q", err)
	}
}

// The old command computed a path from the argument and then read the branch
// of a directory that did not exist, which is where `is on ""` came from.
func TestMigrateNeverBlamesAnEmptyBranch(t *testing.T) {
	t.Parallel()
	main := testkit.CommittedRepo(t, testkit.MinimalConf)
	ctx, _ := kit.Open(main, io.Discard)
	testkit.WorktreeAt(t, main, "fix/flaky-test", filepath.Join(ctx.Repo.Parent, "demo-idiot"))

	for _, arg := range []string{"local-cache", "fix/flaky-test",
		filepath.Join(ctx.Repo.Parent, "demo_wt", "feat_wt", "5f2c8e10", "local-cache")} {
		var buf bytes.Buffer
		_, err := Migrate(ctx, arg, "", noSessions(), &buf)
		msg := buf.String()
		if err != nil {
			msg += err.Error()
		}
		if strings.Contains(msg, `is on ""`) || strings.Contains(msg, "too many slashes") {
			t.Errorf("%s: %s", arg, msg)
		}
	}
}

// A detached checkout has no branch to rename and nothing to name a path
// from. Say that, and say what to do about it.
func TestMigrateExplainsADetachedWorktree(t *testing.T) {
	t.Parallel()
	main := testkit.CommittedRepo(t, testkit.MinimalConf)
	ctx, _ := kit.Open(main, io.Discard)
	loose := filepath.Join(ctx.Repo.Parent, "demo-loose")
	testkit.GitIn(t, main, "worktree", "add", "-q", "--detach", loose)

	var buf bytes.Buffer
	_, err := Migrate(ctx, loose, "fix/whatever", noSessions(), &buf)
	if err == nil {
		t.Fatal("want an error")
	}
	if !strings.Contains(err.Error(), "detached") || !strings.Contains(err.Error(), "switch") {
		t.Errorf("unhelpful message: %q", err)
	}
}

func TestMigrateRefusesWhenTheTargetBranchIsTaken(t *testing.T) {
	t.Parallel()
	main := testkit.CommittedRepo(t, testkit.MinimalConf)
	ctx, _ := kit.Open(main, io.Discard)
	from := testkit.WorktreeAt(t, main, "feat_wt/login", filepath.Join(ctx.Repo.Parent, "demo-login"))
	testkit.WorktreeAt(t, main, "fix_wt/login", filepath.Join(ctx.Repo.Parent, "demo-other"))

	var buf bytes.Buffer
	_, err := Migrate(ctx, "feat/login", "fix/login", noSessions(), &buf)
	if err == nil {
		t.Fatal("want a refusal")
	}
	if !strings.Contains(err.Error(), "fix_wt/login") {
		t.Errorf("the refusal must name the branch in the way: %q", err)
	}
	if branch := ctx.Repo.BranchAt(from); branch != "feat_wt/login" {
		t.Errorf("the branch was renamed anyway: %q", branch)
	}
}

func TestMigrateRefusesWhenTheTargetBranchIsBroken(t *testing.T) {
	t.Parallel()
	main := testkit.CommittedRepo(t, testkit.MinimalConf)
	ctx, _ := kit.Open(main, io.Discard)
	from := testkit.WorktreeAt(t, main, "feat_wt/login", filepath.Join(ctx.Repo.Parent, "demo-login"))
	testkit.MustWrite(t, filepath.Join(main, ".git", "refs", "heads", "fix_wt", "login"), "not an id\n")

	var buf bytes.Buffer
	_, err := Migrate(ctx, "feat/login", "fix/login", noSessions(), &buf)
	if err == nil || !strings.Contains(err.Error(), "refs/heads/fix_wt/login is broken") {
		t.Errorf("err %v, want the broken ref named", err)
	}
	if branch := ctx.Repo.BranchAt(from); branch != "feat_wt/login" {
		t.Errorf("the branch was renamed anyway: %q", branch)
	}
}

func TestMigrateRefusesWhenAnotherWorktreeIsAtTheTarget(t *testing.T) {
	t.Parallel()
	main := testkit.CommittedRepo(t, testkit.MinimalConf)
	ctx, _ := kit.Open(main, io.Discard)
	testkit.WorktreeAt(t, main, "fix/flaky-test", filepath.Join(ctx.Repo.Parent, "demo-idiot"))
	occupied := testkit.WorktreeAt(t, main, "fix_wt/taken",
		filepath.Join(ctx.Repo.Parent, "demo_wt", "fix_wt", "taken"))

	var buf bytes.Buffer
	_, err := Migrate(ctx, "fix/flaky-test", "fix/taken", noSessions(), &buf)
	if err == nil {
		t.Fatal("want a refusal")
	}
	if !strings.Contains(err.Error(), occupied) {
		t.Errorf("the refusal must name what is already there: %q", err)
	}
}

// Moving a directory out from under a running session breaks it, so say whose
// session it is rather than doing it.
func TestMigrateRefusesWhenAnAgentSessionLivesThere(t *testing.T) {
	t.Parallel()
	main := testkit.CommittedRepo(t, testkit.MinimalConf)
	ctx, _ := kit.Open(main, io.Discard)
	from := testkit.WorktreeAt(t, main, "fix/flaky-test", filepath.Join(ctx.Repo.Parent, "demo-idiot"))
	resolved, _ := filepath.EvalSymlinks(from)
	opts := MigrateOptions{Agents: []agents.Agent{{Name: "gecko-1", Cwd: resolved}}}

	var buf bytes.Buffer
	_, err := Migrate(ctx, from, "", opts, &buf)
	if err == nil {
		t.Fatal("want a refusal")
	}
	if !strings.Contains(err.Error(), "gecko-1") {
		t.Errorf("the refusal must name the session: %q", err)
	}
	if _, err := os.Stat(from); err != nil {
		t.Error("the worktree must be left where it is")
	}
}

func TestMigrateForceMovesPastAnAgentSession(t *testing.T) {
	t.Parallel()
	main := testkit.CommittedRepo(t, testkit.MinimalConf)
	ctx, _ := kit.Open(main, io.Discard)
	from := testkit.WorktreeAt(t, main, "fix/flaky-test", filepath.Join(ctx.Repo.Parent, "demo-idiot"))
	resolved, _ := filepath.EvalSymlinks(from)
	opts := MigrateOptions{Force: true, Agents: []agents.Agent{{Name: "gecko-1", Cwd: resolved}}}

	var buf bytes.Buffer
	got, err := Migrate(ctx, from, "", opts, &buf)
	if err != nil {
		t.Fatalf("Migrate: %v\n%s", err, buf.String())
	}
	if got != filepath.Join(ctx.Repo.Parent, "demo_wt", "fix_wt", "flaky-test") {
		t.Errorf("got %q", got)
	}
	if !strings.Contains(buf.String(), "gecko-1") {
		t.Errorf("--force should still say whose session is in it:\n%s", buf.String())
	}
}

// A move that fails must leave the branch name alone: half a migration is
// worse than none, because nothing names the worktree any more.
func TestMigratePutsTheBranchNameBackWhenTheMoveFails(t *testing.T) {
	t.Parallel()
	main := testkit.CommittedRepo(t, testkit.MinimalConf)
	ctx, _ := kit.Open(main, io.Discard)
	from := testkit.WorktreeAt(t, main, "fix/flaky-test", filepath.Join(ctx.Repo.Parent, "demo-idiot"))
	// A file where the type directory has to be: mkdir cannot make the
	// destination, so the move fails after the rename.
	testkit.MustWrite(t, filepath.Join(ctx.Repo.Parent, "demo_wt", "fix_wt"), "not a directory")

	var buf bytes.Buffer
	if _, err := Migrate(ctx, from, "", noSessions(), &buf); err == nil {
		t.Fatal("want an error")
	}
	if branch := ctx.Repo.BranchAt(from); branch != "fix/flaky-test" {
		t.Errorf("branch = %q, want the original fix/flaky-test back", branch)
	}
}

func TestMigrateIsANoOpWhenAlreadyWhereItBelongs(t *testing.T) {
	t.Parallel()
	ctx, _ := kit.Open(testkit.CommittedRepo(t, testkit.MinimalConf), io.Discard)
	var buf bytes.Buffer
	path, err := provision.New(ctx, "fix/already", provision.NewOptions{NoSetup: true}, &buf)
	if err != nil {
		t.Fatal(err)
	}
	got, err := Migrate(ctx, "fix/already", "", noSessions(), &buf)
	if err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	if got != path {
		t.Errorf("got %q, want unchanged %q", got, path)
	}
}

// A branch outside the convention at a path that is already canonical for its
// new name still needs the rename.
func TestMigrateRenamesTheBranchWhenOnlyTheNameIsWrong(t *testing.T) {
	t.Parallel()
	main := testkit.CommittedRepo(t, testkit.MinimalConf)
	ctx, _ := kit.Open(main, io.Discard)
	at := filepath.Join(ctx.Repo.Parent, "demo_wt", "feat_wt", "api_tidy")
	testkit.WorktreeAt(t, main, "api_tidy", at)

	var buf bytes.Buffer
	got, err := Migrate(ctx, "api_tidy", "", noSessions(), &buf)
	if err != nil {
		t.Fatalf("Migrate: %v\n%s", err, buf.String())
	}
	if got != at {
		t.Errorf("got %q, want unchanged %q", got, at)
	}
	if branch := ctx.Repo.BranchAt(at); branch != "feat_wt/api_tidy" {
		t.Errorf("branch = %q, want feat_wt/api_tidy", branch)
	}
}

// Superset stores the absolute path of every workspace it makes, so a migrate
// silently breaks the workspace. The warning has to arrive before the move —
// and therefore during a dry run, which is where it is read.
func TestMigrateWarnsBeforeMovingASupersetWorktree(t *testing.T) {
	t.Parallel()
	main := testkit.CommittedRepo(t, testkit.MinimalConf)
	ctx, _ := kit.Open(main, io.Discard)
	testkit.WorktreeAt(t, main, "fix_wt/legacy",
		filepath.Join(ctx.Repo.Parent, "demo_wt", "demo", "fix_wt", "legacy"))

	var buf bytes.Buffer
	opts := noSessions()
	opts.DryRun = true
	if _, err := Migrate(ctx, "fix/legacy", "", opts, &buf); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	out := buf.String()
	if !strings.Contains(out, "Superset") {
		t.Errorf("want the workspace warning:\n%s", out)
	}
	if strings.Index(out, "Superset") > strings.Index(out, "would move") {
		t.Errorf("the warning must come before what it warns about:\n%s", out)
	}
}

// Orca stores the path of every worktree it makes, and removes the worktree
// and its branch itself, so moving one leaves its workspace pointing at
// nothing: said before the move, in a dry run too.
func TestMigrateWarnsBeforeMovingAnOrcaWorktree(t *testing.T) {
	// Not parallel: testkit.Orca sets HOME.
	main := testkit.CommittedRepo(t, testkit.MinimalConf)
	home := testkit.Orca(t, "", "")
	testkit.WorktreeAt(t, main, "fix_wt/legacy", filepath.Join(home, "orca", "workspaces", "demo", "legacy"))
	ctx, _ := kit.Open(main, io.Discard)

	var buf bytes.Buffer
	opts := noSessions()
	opts.DryRun = true
	if _, err := Migrate(ctx, "fix/legacy", "", opts, &buf); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	out := buf.String()
	warning := strings.Index(out, "! this is Orca's layout")
	if warning < 0 {
		t.Fatalf("want the workspace warning:\n%s", out)
	}
	if warning > strings.Index(out, "would move") {
		t.Errorf("the warning must come before what it warns about:\n%s", out)
	}
}

// --dry-run must show exactly what would happen and change nothing. This is the
// safety valve for worktrees carrying real work: you look before you leap.
func TestMigrateDryRunChangesNothing(t *testing.T) {
	t.Parallel()
	main := testkit.CommittedRepo(t, testkit.MinimalConf)
	ctx, _ := kit.Open(main, io.Discard)
	legacy := testkit.WorktreeAt(t, main, "fix/legacy", filepath.Join(ctx.Repo.Parent, "demo-legacy"))
	testkit.MustWrite(t, filepath.Join(legacy, "precious.txt"), "real work")

	var buf bytes.Buffer
	opts := noSessions()
	opts.DryRun = true
	got, err := Migrate(ctx, "fix/legacy", "fix/renamed", opts, &buf)
	if err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	want := filepath.Join(ctx.Repo.Parent, "demo_wt", "fix_wt", "renamed")
	if got != want {
		t.Errorf("dry run should still report the destination: %q", got)
	}
	if _, err := os.Stat(filepath.Join(legacy, "precious.txt")); err != nil {
		t.Error("dry run moved the worktree")
	}
	if _, err := os.Stat(want); err == nil {
		t.Error("dry run created the destination")
	}
	if ctx.Repo.BranchAt(legacy) != "fix/legacy" {
		t.Error("dry run renamed the branch")
	}
	if !strings.Contains(buf.String(), "would move") {
		t.Errorf("dry run should say what it would do:\n%s", buf.String())
	}
}

// A move must be verified against git afterwards, not assumed from the argument.
func TestMigrateReportsWhereTheWorktreeActuallyWent(t *testing.T) {
	t.Parallel()
	main := testkit.CommittedRepo(t, testkit.MinimalConf)
	ctx, _ := kit.Open(main, io.Discard)
	testkit.WorktreeAt(t, main, "fix_wt/legacy", filepath.Join(ctx.Repo.Parent, "demo-legacy"))

	var buf bytes.Buffer
	got, err := Migrate(ctx, "fix/legacy", "", noSessions(), &buf)
	if err != nil {
		t.Fatal(err)
	}
	worktrees, err := ctx.Repo.Worktrees()
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, wt := range worktrees {
		if wt.Branch == "fix_wt/legacy" {
			found = true
			if wt.Path != got {
				t.Errorf("reported %q but git says %q", got, wt.Path)
			}
		}
	}
	if !found {
		t.Error("git lost track of the worktree")
	}
}

func TestMigrateRefusesWhenDestinationOccupied(t *testing.T) {
	t.Parallel()
	main := testkit.CommittedRepo(t, testkit.MinimalConf)
	ctx, _ := kit.Open(main, io.Discard)
	legacy := testkit.WorktreeAt(t, main, "fix_wt/legacy", filepath.Join(ctx.Repo.Parent, "demo-legacy"))
	testkit.MustWrite(t, filepath.Join(legacy, "precious.txt"), "real work")
	occupied := filepath.Join(ctx.Repo.Parent, "demo_wt", "fix_wt", "legacy")
	testkit.MustWrite(t, filepath.Join(occupied, "someone-elses.txt"), "do not clobber")

	var buf bytes.Buffer
	if _, err := Migrate(ctx, "fix/legacy", "", noSessions(), &buf); err == nil {
		t.Fatal("want a refusal")
	}
	if _, err := os.Stat(filepath.Join(legacy, "precious.txt")); err != nil {
		t.Error("the worktree must be left alone on refusal")
	}
	if got := testkit.MustRead(t, filepath.Join(occupied, "someone-elses.txt")); got != "do not clobber" {
		t.Error("the destination must be left alone on refusal")
	}
}

// An unknown type is a typo, not a new type: name what this repository has.
func TestMigrateRefusesAnUnknownType(t *testing.T) {
	t.Parallel()
	main := testkit.CommittedRepo(t, testkit.MinimalConf)
	ctx, _ := kit.Open(main, io.Discard)
	testkit.WorktreeAt(t, main, "feat_wt/login", filepath.Join(ctx.Repo.Parent, "demo-login"))

	var buf bytes.Buffer
	_, err := Migrate(ctx, "login", "wibble/login", noSessions(), &buf)
	if err == nil {
		t.Fatal("want an error")
	}
	if !strings.Contains(err.Error(), "wibble") || !strings.Contains(err.Error(), "feat") {
		t.Errorf("the message must name the types this repo has: %q", err)
	}
}

// A dry run is a preview, so an agent session is something it reports rather
// than something it fails on.
func TestMigrateDryRunReportsTheSessionItWouldRefuseFor(t *testing.T) {
	t.Parallel()
	main := testkit.CommittedRepo(t, testkit.MinimalConf)
	ctx, _ := kit.Open(main, io.Discard)
	from := testkit.WorktreeAt(t, main, "fix/flaky-test", filepath.Join(ctx.Repo.Parent, "demo-idiot"))
	resolved, _ := filepath.EvalSymlinks(from)
	opts := MigrateOptions{DryRun: true, Agents: []agents.Agent{{Name: "gecko-1", Cwd: resolved}}}

	var buf bytes.Buffer
	if _, err := Migrate(ctx, from, "", opts, &buf); err != nil {
		t.Fatalf("a dry run must not fail: %v", err)
	}
	if !strings.Contains(buf.String(), "would refuse") || !strings.Contains(buf.String(), "gecko-1") {
		t.Errorf("the dry run should say a real run would refuse:\n%s", buf.String())
	}
}

// The shell that ran the command is left in a directory that no longer exists.
func TestMigrateSaysWhenYouAreStandingInIt(t *testing.T) {
	// Not parallel: changes the working directory of the test binary.
	main := testkit.CommittedRepo(t, testkit.MinimalConf)
	ctx, _ := kit.Open(main, io.Discard)
	from := testkit.WorktreeAt(t, main, "fix/flaky-test", filepath.Join(ctx.Repo.Parent, "demo-idiot"))
	t.Chdir(from)
	// Opened from where you stand, as wt does.
	ctx, _ = kit.Open(from, io.Discard)

	var buf bytes.Buffer
	if _, err := Migrate(ctx, from, "", noSessions(), &buf); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	if !strings.Contains(buf.String(), "wt cd flaky-test") {
		t.Errorf("no way back is offered:\n%s", buf.String())
	}
}

// The uuid directory a worktree was nested in is left behind empty by git's
// move, and a husk in the tree is what "not a layout wt recognises" looked
// like in the first place.
func TestMigrateClearsTheEmptyDirectoriesItLeavesBehind(t *testing.T) {
	t.Parallel()
	main := testkit.CommittedRepo(t, testkit.MinimalConf)
	ctx, _ := kit.Open(main, io.Discard)
	nest := filepath.Join(ctx.Repo.Parent, "demo_wt", "feat_wt", "5f2c8e10-7d3a")
	testkit.WorktreeAt(t, main, "fix/flaky-test", filepath.Join(nest, "local-cache"))

	var buf bytes.Buffer
	if _, err := Migrate(ctx, "fix/flaky-test", "fix/local-cache", noSessions(), &buf); err != nil {
		t.Fatalf("Migrate: %v\n%s", err, buf.String())
	}
	if _, err := os.Stat(nest); !os.IsNotExist(err) {
		t.Errorf("%s is still there", nest)
	}
	if _, err := os.Stat(filepath.Join(ctx.Repo.Parent, "demo_wt")); err != nil {
		t.Errorf("the layout root must survive: %v", err)
	}
}

// Only empty ones, and never anything above the repository's own tree.
func TestMigrateLeavesADirectoryThatStillHoldsSomething(t *testing.T) {
	t.Parallel()
	main := testkit.CommittedRepo(t, testkit.MinimalConf)
	ctx, _ := kit.Open(main, io.Discard)
	nest := filepath.Join(ctx.Repo.Parent, "demo_wt", "demo", "feat_wt")
	testkit.WorktreeAt(t, main, "api_tidy", filepath.Join(nest, "new_parser"))
	keep := filepath.Join(nest, "notes.txt")
	testkit.MustWrite(t, keep, "somebody else's")

	var buf bytes.Buffer
	if _, err := Migrate(ctx, "api_tidy", "", noSessions(), &buf); err != nil {
		t.Fatalf("Migrate: %v\n%s", err, buf.String())
	}
	if _, err := os.Stat(keep); err != nil {
		t.Errorf("a directory holding something must be left alone: %v", err)
	}
}

// A worktree a wt sync run holds is not moved or renamed under the run.
func TestMigrateRefusesAWorktreeASyncRunHolds(t *testing.T) {
	t.Parallel()
	main := testkit.CommittedRepo(t, testkit.MinimalConf)
	ctx, _ := kit.Open(main, io.Discard)
	from := testkit.WorktreeAt(t, main, "fix/flaky-test", filepath.Join(ctx.Repo.Parent, "elsewhere", "local-cache"))
	gitDir, err := wtsync.GitDir(from)
	if err != nil {
		t.Fatal(err)
	}
	lock, err := wtsync.Acquire(gitDir, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = lock.Release() })

	var buf bytes.Buffer
	_, err = Migrate(ctx, from, "fix/local-cache", noSessions(), &buf)
	if err == nil || !strings.Contains(err.Error(), "wt sync run") {
		t.Errorf("Migrate = %v, want a refusal naming the run\n%s", err, buf.String())
	}
	if !testkit.Exists(from) || ctx.Repo.BranchAt(from) != "fix/flaky-test" {
		t.Errorf("the worktree was moved or renamed under the run:\n%s", buf.String())
	}
}

// wt migrate holds the worktree's wt-sync.lock, as itself, while it renames
// the branch and moves the checkout a run would name it by, and lets it go
// once done. A git hook reads the lock as the branch is renamed.
func TestMigrateHoldsTheSyncLockWhileItRenamesAndMoves(t *testing.T) {
	t.Parallel()
	main := testkit.CommittedRepo(t, testkit.MinimalConf)
	ctx, _ := kit.Open(main, io.Discard)
	from := testkit.WorktreeAt(t, main, "fix/flaky-test", filepath.Join(ctx.Repo.Parent, "elsewhere", "local-cache"))
	gitDir, err := wtsync.GitDir(from)
	if err != nil {
		t.Fatal(err)
	}
	hooks, seen := t.TempDir(), filepath.Join(t.TempDir(), "seen")
	gittest.WriteExecutable(t, filepath.Join(hooks, "reference-transaction"),
		"#!/bin/sh\ncat '"+filepath.Join(gitDir, wtsync.LockName)+"' >> '"+seen+"' 2>/dev/null\nexit 0\n")
	testkit.GitIn(t, main, "config", "core.hooksPath", hooks)

	var buf bytes.Buffer
	if _, err := Migrate(ctx, from, "fix/local-cache", noSessions(), &buf); err != nil {
		t.Fatalf("Migrate: %v\n%s", err, buf.String())
	}
	if got, _ := os.ReadFile(seen); !strings.Contains(string(got), "by="+string(wtsync.LockByMigrate)) {
		t.Errorf("the branch was renamed without wt migrate's lock; the hook read %q", got)
	}
	if testkit.Exists(filepath.Join(gitDir, wtsync.LockName)) {
		t.Error("wt migrate left its lock behind")
	}
}

// Interrupted while it renames the branch, wt migrate lets the lock go.
func TestAnInterruptedMigrateLetsTheSyncLockGo(t *testing.T) {
	t.Parallel()
	testkit.AssertInterruptFreesSyncLock(t, func() (string, func()) {
		main := testkit.CommittedRepo(t, testkit.MinimalConf)
		ctx, _ := kit.Open(main, io.Discard)
		from := testkit.WorktreeAt(t, main, "fix/flaky-test", filepath.Join(ctx.Repo.Parent, "elsewhere", "local-cache"))
		hooks := t.TempDir()
		gittest.WriteExecutable(t, filepath.Join(hooks, "reference-transaction"), "#!/bin/sh\nexec sleep 60\n")
		testkit.GitIn(t, main, "config", "core.hooksPath", hooks)
		return from, func() { _, _ = Migrate(ctx, from, "fix/local-cache", noSessions(), os.Stderr) }
	})
}

// onFirstWrite runs do when something is first written to it.
type onFirstWrite struct {
	bytes.Buffer
	do func()
}

func (w *onFirstWrite) Write(b []byte) (int, error) {
	if do := w.do; do != nil {
		w.do = nil
		do()
	}
	return w.Buffer.Write(b)
}

// What a migration does is decided again under the lock: a worktree that
// changed since the plan was printed is left as it is.
func TestMigrateRefusesAWorktreeThatChangedSinceThePlan(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		change func(t *testing.T, ctx *kit.Context, from string)
		why    string
	}{
		"another branch": {func(t *testing.T, _ *kit.Context, from string) {
			testkit.GitIn(t, from, "switch", "-q", "-c", "fix/other")
		}, "changed"},
		"the new branch name is taken": {func(t *testing.T, ctx *kit.Context, _ string) {
			testkit.GitIn(t, ctx.Repo.MainRoot, "branch", "fix_wt/local-cache")
		}, "fix_wt/local-cache"},
		"a session started in it": {func(_ *testing.T, ctx *kit.Context, from string) {
			ctx.Agents.List = func() ([]agents.Agent, error) { return []agents.Agent{{Name: "late", Cwd: from}}, nil }
		}, "session"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			main := testkit.CommittedRepo(t, testkit.MinimalConf)
			ctx, _ := kit.Open(main, io.Discard)
			from := testkit.WorktreeAt(t, main, "fix/flaky-test", filepath.Join(ctx.Repo.Parent, "elsewhere", "local-cache"))
			ctx.Agents = &kit.Agents{List: func() ([]agents.Agent, error) { return nil, nil }}
			w := &onFirstWrite{do: func() { tc.change(t, ctx, from) }}
			_, err := Migrate(ctx, from, "fix/local-cache", MigrateOptions{}, w)
			if err == nil || !strings.Contains(err.Error(), tc.why) {
				t.Errorf("Migrate = %v, want a refusal naming %q\n%s", err, tc.why, w.String())
			}
			if _, ok, _ := ctx.Repo.ResolveRef("refs/heads/fix/flaky-test"); !ok || !testkit.Exists(from) {
				t.Errorf("the worktree was renamed or moved\n%s", w.String())
			}
		})
	}
}

// A status git cannot read is said to be unknown, never shown as clean.
func TestMigrateSaysWhenTheStatusCannotBeRead(t *testing.T) {
	t.Parallel()
	main := testkit.CommittedRepo(t, testkit.MinimalConf)
	ctx, _ := kit.Open(main, io.Discard)
	from := testkit.WorktreeAt(t, main, "fix/flaky-test", filepath.Join(ctx.Repo.Parent, "elsewhere", "local-cache"))
	gitDir, err := wtsync.GitDir(from)
	if err != nil {
		t.Fatal(err)
	}
	testkit.MustWrite(t, filepath.Join(gitDir, "index"), "not an index")

	var buf bytes.Buffer
	opts := noSessions()
	opts.DryRun = true
	if _, err := Migrate(ctx, from, "fix/local-cache", opts, &buf); err != nil {
		t.Fatal(err)
	}
	if out := buf.String(); strings.Contains(out, "clean") || !strings.Contains(out, "could not be read") {
		t.Errorf("the plan must say the status is unknown:\n%s", out)
	}
}

// A worktree whose git dir cannot be found is refused for that, not for a
// run that does not exist.
func TestMigrateDoesNotBlameASyncRunForAGitDirItCannotFind(t *testing.T) {
	t.Parallel()
	_, err := syncGitDir(filepath.Join(t.TempDir(), "gone"))
	if err == nil || strings.Contains(err.Error(), "run holds") || !strings.Contains(err.Error(), "git dir") {
		t.Errorf("syncGitDir = %v, want a refusal about the git dir", err)
	}
}
