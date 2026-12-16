package main

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/anlindstrom/wt/internal/commands/testkit"
	"github.com/anlindstrom/wt/internal/devports/devportstest"
	"github.com/anlindstrom/wt/internal/gittest"
)

// wt status takes one worktree at most: the whole table, or one in full.
func TestStatusTakesAtMostOneWorktree(t *testing.T) {
	_, err := runCmd(t, "status", "login-crash", "api-tidy")
	if err == nil || !strings.Contains(err.Error(), "at most 1 arg") {
		t.Errorf("want an argument-count error for two worktrees, got %v", err)
	}
}

// --sort has one order besides git's, and any other is a usage error.
func TestListSortTakesChangedOnly(t *testing.T) {
	_, err := runCmd(t, "list", "--sort", "name")
	if err == nil || !strings.Contains(err.Error(), `--sort takes changed, not "name"`) || errorStatus(err) != 2 {
		t.Errorf("want a usage error naming changed, got %v", err)
	}
}

// claudeOnPath puts a claude first on the PATH that answers `agents --json`
// with listing, and counts how many times it was asked in the file returned.
// Nothing here reaches the machine's own claude.
func claudeOnPath(t *testing.T, listing string) (calls string) {
	t.Helper()
	dir := t.TempDir()
	calls = filepath.Join(dir, "calls")
	answer := filepath.Join(dir, "agents.json")
	if err := os.WriteFile(answer, []byte(listing), 0o644); err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\necho asked >> '" + calls + "'\ncat '" + answer + "'\n"
	gittest.WriteExecutable(t, filepath.Join(dir, "claude"), script)
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return calls
}

func timesAsked(t *testing.T, calls string) int {
	t.Helper()
	data, err := os.ReadFile(calls)
	if os.IsNotExist(err) {
		return 0
	}
	if err != nil {
		t.Fatal(err)
	}
	return strings.Count(string(data), "asked")
}

// sessionIn is one background session, as claude lists it, in the
// login-crash worktree of the repository the test stands in.
func sessionIn(t *testing.T, id string) string {
	t.Helper()
	main, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	main, err = filepath.EvalSymlinks(main)
	if err != nil {
		t.Fatal(err)
	}
	cwd := filepath.Join(filepath.Dir(main), "demo_wt", "fix_wt", "login-crash")
	return `[{"id":"` + id + `","sessionId":"` + id + `-1111-4222-8333-444455556666","name":"fix the crash",` +
		`"kind":"background","state":"blocked","cwd":"` + cwd + `"}]`
}

// --all, --roots and --profile ask claude once for every repository, and
// with --no-sessions not at all.
func TestListAcrossRepositoriesAsksClaudeOnceOrNotAtAll(t *testing.T) {
	repoWithWorktrees(t)
	main, _ := os.Getwd()
	t.Setenv("WT_ROOTS", filepath.Dir(main))
	calls := claudeOnPath(t, sessionIn(t, "dddd4444"))

	out, err := runCmd(t, "list", "--all", "--no-sessions")
	if err != nil {
		t.Fatalf("list --all --no-sessions: %v\n%s", err, out)
	}
	if strings.Contains(out, "SESSION") || timesAsked(t, calls) != 0 {
		t.Errorf("--no-sessions asked claude %d time(s):\n%s", timesAsked(t, calls), out)
	}

	out, err = runCmd(t, "list", "--all")
	if err != nil {
		t.Fatalf("list --all: %v\n%s", err, out)
	}
	if !strings.Contains(out, "== demo") || !strings.Contains(out, "fix the crash · needs input") {
		t.Errorf("want the repository's section with its session:\n%s", out)
	}
	if n := timesAsked(t, calls); n != 1 {
		t.Errorf("claude was asked %d times for one listing", n)
	}
}

// A claude that cannot be read is said once, under every section.
func TestListAcrossRepositoriesSaysOnceWhenSessionsCouldNotBeRead(t *testing.T) {
	repoWithWorktrees(t)
	main, _ := os.Getwd()
	t.Setenv("WT_ROOTS", filepath.Dir(main))
	claudeOnPath(t, `{"not":"a list"}`)

	out, err := runCmd(t, "list", "--all")
	if err != nil {
		t.Fatalf("list --all: %v\n%s", err, out)
	}
	if strings.Count(out, "sessions not shown") != 1 || !strings.HasSuffix(out,
		"\n   sessions not shown: claude agents --json printed something wt cannot read as a list of sessions\n") {
		t.Errorf("want one line, in words, at the end:\n%s", out)
	}
}

// --all reads devports' routes once for every repository, and each section
// shows the addresses of its own worktrees.
func TestListAcrossRepositoriesAsksDevportsOnce(t *testing.T) {
	// In its own process: runs wt in this process, from a directory it changes to.
	if gittest.OwnProcess(t) {
		return
	}
	repoWithWorktrees(t)
	main, _ := os.Getwd()
	root := filepath.Dir(main)
	beta := testkit.ManagedRepo(t, root, "beta")
	betaWT := filepath.Join(root, "beta_wt", "feat_wt", "other")
	gittest.Git(t, beta, "worktree", "add", "-q", "-b", "feat_wt/other", betaWT)
	t.Setenv("WT_ROOTS", root)
	demoWT := filepath.Join(root, "demo_wt", "fix_wt", "login-crash")
	f := &devportstest.Fake{Routes: devportstest.RouteDoc(
		[4]string{"https://login-crash.web.example.localhost", "login-crash", demoWT, strconv.Itoa(os.Getpid())},
		[4]string{"https://other.web.example.localhost", "other", betaWT, strconv.Itoa(os.Getpid())})}
	f.Install(t)

	out, err := runCmd(t, "list", "--all", "--no-sessions", "--wide")
	if err != nil {
		t.Fatalf("list --all: %v\n%s", err, out)
	}
	for _, want := range []string{"https://login-crash.web.example.localhost", "https://other.web.example.localhost"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %s:\n%s", want, out)
		}
	}
	if calls := f.Calls(); len(calls) != 1 {
		t.Errorf("devports was called %d times: %v", len(calls), calls)
	}
}

// --sort changed with --all sorts each repository's section on its own.
func TestListSortChangedSortsEachRepositoryOnItsOwn(t *testing.T) {
	// In its own process: runs wt in this process, from a directory it changes to.
	if gittest.OwnProcess(t) {
		return
	}
	repoWithWorktrees(t)
	main, _ := os.Getwd()
	root := filepath.Dir(main)
	beta := testkit.ManagedRepo(t, root, "beta")
	now := time.Now()
	for dir, ago := range map[string]time.Duration{
		filepath.Join(root, "demo_wt", "fix_wt", "login-crash"): time.Hour,
		filepath.Join(root, "demo_wt", "feat_wt", "api-tidy"):   5 * 24 * time.Hour,
		addWorktree(t, beta, "feat_wt/aaa-old"):                 8 * 24 * time.Hour,
		addWorktree(t, beta, "feat_wt/zzz-new"):                 2 * time.Hour,
	} {
		testkit.GitAt(t, dir, now.Add(-ago), "commit", "-q", "--allow-empty", "-m", "work")
	}
	t.Setenv("WT_ROOTS", root)

	out, err := runCmd(t, "list", "--all", "--sort", "changed", "--no-pr", "--no-sessions")
	if err != nil {
		t.Fatalf("list --all --sort changed: %v\n%s", err, out)
	}
	for header, order := range map[string][]string{
		"== demo": {"fix_wt/login-crash", "feat_wt/api-tidy"},
		"== beta": {"feat_wt/zzz-new", "feat_wt/aaa-old"},
	} {
		section := out[strings.Index(out, header):]
		if end := strings.Index(section, "\n\n"); end >= 0 {
			section = section[:end]
		}
		if first, second := strings.Index(section, order[0]), strings.Index(section, order[1]); first < 0 || second < first {
			t.Errorf("want %s then %s under %s:\n%s", order[0], order[1], header, out)
		}
	}
}

// addWorktree adds a worktree on a new branch at the canonical path beside
// main, and returns its path.
func addWorktree(t *testing.T, main, branch string) string {
	t.Helper()
	path := filepath.Join(filepath.Dir(main), filepath.Base(main)+"_wt", branch)
	gittest.Git(t, main, "worktree", "add", "-q", "-b", branch, path)
	return path
}
