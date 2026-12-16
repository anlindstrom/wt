package commands

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/anlindstrom/wt/internal/commands/kit"
	"github.com/anlindstrom/wt/internal/commands/testkit"
)

// changedRepo is a repository whose trunk ignores *.log, with a worktree for
// each of works at the canonical path, and the Context opened on it.
func changedRepo(t *testing.T, works ...string) (ctx *kit.Context, paths map[string]string) {
	t.Helper()
	main := testkit.CommittedRepo(t, testkit.MinimalConf)
	if err := os.WriteFile(filepath.Join(main, ".gitignore"), []byte("*.log\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	testkit.GitIn(t, main, "add", ".gitignore")
	testkit.GitIn(t, main, "commit", "-q", "-m", "ignore logs")
	paths = map[string]string{}
	for _, w := range works {
		paths[w] = filepath.Join(filepath.Dir(main), "demo_wt", "feat_wt", w)
		testkit.GitIn(t, main, "worktree", "add", "-q", "-b", "feat_wt/"+w, paths[w])
	}
	ctx, err := kit.Open(main, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	return ctx, paths
}

// commitWritten makes an empty commit in dir written at written and committed
// at committed, as a rebase leaves a commit: its author date kept, its
// committer date the rebase's.
func commitWritten(t *testing.T, dir string, written, committed time.Time) {
	t.Helper()
	cmd := exec.Command("git", "commit", "-q", "--allow-empty", "-m", "work")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		fmt.Sprintf("GIT_AUTHOR_DATE=%d +0000", written.Unix()),
		fmt.Sprintf("GIT_COMMITTER_DATE=%d +0000", committed.Unix()))
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git commit: %v: %s", err, out)
	}
}

// changedOf is the CHANGED cell of the row holding branch.
func changedOf(t *testing.T, out, branch string) string {
	t.Helper()
	at := strings.Index(lineContaining(t, out, "CHANGED"), "CHANGED")
	cell := lineContaining(t, out, branch)[at:]
	if end := strings.Index(cell, "  "); end >= 0 {
		cell = cell[:end]
	}
	return cell
}

func TestListMarksUncommittedWorkButNotIgnoredFiles(t *testing.T) {
	t.Parallel()
	ctx, paths := changedRepo(t, "clean", "tracked", "untracked", "ignored")
	write := func(path, body string) {
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(paths["tracked"], ".gitignore"), "*.log\n*.tmp\n")
	write(filepath.Join(paths["untracked"], "notes.txt"), "draft\n")
	write(filepath.Join(paths["ignored"], "build.log"), "noise\n")

	out := listing(t, ctx, ListOptions{NoPR: true, NoSessions: true, Now: time.Now()})
	for branch, want := range map[string]string{
		"feat_wt/clean":     "now",
		"feat_wt/tracked":   "now *",
		"feat_wt/untracked": "now *",
		"feat_wt/ignored":   "now",
	} {
		if got := changedOf(t, out, branch); got != want {
			t.Errorf("%s: CHANGED is %q, want %q:\n%s", branch, got, want, out)
		}
	}
	doc := listJSON(t, ctx, ListOptions{NoPR: true})
	for work, want := range map[string]checkout{
		"clean": checkoutClean, "tracked": checkoutDirty, "untracked": checkoutDirty, "ignored": checkoutClean,
	} {
		if got := worktreeAt(t, doc, paths[work]).Checkout; got != want {
			t.Errorf("%s: JSON checkout is %q, want %q", work, got, want)
		}
	}
}

// --sort changed puts the worktree whose last commit was written most
// recently first, under the main checkout, in the table and the JSON alike, by
// author date: a rebase, which gives every commit a new committer date, does
// not count as a change. Worktrees in every layout sort together, one whose
// directory is gone by its HEAD, and the SESSION column moves with its row.
func TestListSortChangedPutsTheNewestWrittenFirst(t *testing.T) {
	// Not parallel: Orca's and T3 Code's directories are found through HOME
	// and T3CODE_HOME.
	home := testkit.Orca(t, "", "")
	t3 := t.TempDir()
	t.Setenv("T3CODE_HOME", t3)
	ctx, paths := changedRepo(t, "alpha", "bravo", "gone")
	parent := filepath.Dir(ctx.Repo.MainRoot)
	for work, at := range map[string]string{
		"orca":     filepath.Join(home, "orca", "workspaces", "demo", "fix-login"),
		"t3":       filepath.Join(t3, "worktrees", "demo", "t3-0a1b2c3d"),
		"superset": filepath.Join(parent, "demo_wt", "demo", "feat_wt", "superset"),
		"foreign":  filepath.Join(parent, "plain"),
	} {
		paths[work] = at
		testkit.GitIn(t, ctx.Repo.MainRoot, "worktree", "add", "-q", "-b", "someone/"+work, at)
	}
	now := time.Now().Truncate(time.Second)
	day := 24 * time.Hour
	written := map[string]time.Duration{
		"bravo": time.Hour, "orca": 5 * time.Hour, "t3": 2 * day, "superset": 4 * day,
		"foreign": 9 * day, "gone": 21 * day, "alpha": 42 * day,
	}
	for work, ago := range written {
		commitWritten(t, paths[work], now.Add(-ago), now.Add(-50*day+ago))
	}
	if err := os.RemoveAll(paths["gone"]); err != nil {
		t.Fatal(err)
	}
	testkit.ClaudeLists(ctx, testkit.Background("fix the crash", "3f9a1c20", "working", paths["foreign"]))
	opts := ListOptions{NoPR: true, Now: now, SortByChange: true}

	order := []string{"bravo", "orca", "t3", "superset", "foreign", "gone", "alpha"}
	branch := func(work string) string {
		if strings.HasPrefix(paths[work], filepath.Join(parent, "demo_wt", "feat_wt")) {
			return "feat_wt/" + work
		}
		return "someone/" + work
	}
	out := listing(t, ctx, opts)
	last := strings.Index(out, "(main)")
	for _, work := range order {
		at := strings.Index(out, branch(work))
		if at < last {
			t.Fatalf("want (main) then %v:\n%s", order, out)
		}
		last = at
	}
	for work, want := range map[string]string{
		"bravo": "1h", "orca": "5h", "t3": "2d", "superset": "4d", "foreign": "9d", "gone": "3w", "alpha": "6w",
	} {
		if got := strings.TrimSuffix(changedOf(t, out, branch(work)), " unreadable"); got != want {
			t.Errorf("%s: CHANGED is %q, want %q:\n%s", work, got, want, out)
		}
	}
	if row := lineContaining(t, out, branch("foreign")); !strings.Contains(row, "fix the crash") {
		t.Errorf("the session stayed behind when its row moved: %q\n%s", row, out)
	}

	doc := listJSON(t, ctx, opts)
	if len(doc.Worktrees) != len(order)+1 || !doc.Worktrees[0].IsMain {
		t.Fatalf("want the main checkout and %d worktrees: %+v", len(order), doc.Worktrees)
	}
	for i, work := range order {
		w := doc.Worktrees[i+1]
		wantLayout := work
		if strings.HasPrefix(branch(work), "feat_wt/") {
			wantLayout = "wt"
		}
		wantAt := now.Add(-written[work]).UTC().Format(time.RFC3339)
		if orNull(w.Branch) != branch(work) || w.Layout != wantLayout || orNull(w.AuthoredAt) != wantAt {
			t.Errorf("worktree %d is %s in layout %s at %s; want %s in %s at %s", i+1,
				orNull(w.Branch), w.Layout, orNull(w.AuthoredAt), branch(work), wantLayout, wantAt)
		}
	}
}

// A worktree whose directory is gone says unreadable, never clean, and still
// has the age of its HEAD commit, in the table and the JSON.
func TestListMarksAWorktreeWhoseDirectoryIsGone(t *testing.T) {
	t.Parallel()
	ctx, paths := changedRepo(t, "gone")
	now := time.Now().Truncate(time.Second)
	commitWritten(t, paths["gone"], now.Add(-3*time.Hour), now)
	if err := os.RemoveAll(paths["gone"]); err != nil {
		t.Fatal(err)
	}
	opts := ListOptions{NoPR: true, NoSessions: true, Now: now}

	if got := changedOf(t, listing(t, ctx, opts), "feat_wt/gone"); got != "3h unreadable" {
		t.Errorf("CHANGED is %q, want %q", got, "3h unreadable")
	}
	for _, w := range listJSON(t, ctx, opts).Worktrees {
		if orNull(w.Branch) == "feat_wt/gone" && (w.Checkout != checkoutUnreadable || w.AuthoredAt == nil) {
			t.Errorf("JSON checkout %q, authoredAt %s; want unreadable and its date", w.Checkout, orNull(w.AuthoredAt))
		}
	}
}

// A worktree with no commit yet has no age, in the table or the JSON.
func TestListShowsNoAgeForAWorktreeWithNoCommit(t *testing.T) {
	t.Parallel()
	ctx, _ := changedRepo(t)
	fresh := filepath.Join(filepath.Dir(ctx.Repo.MainRoot), "demo_wt", "feat_wt", "fresh")
	testkit.GitIn(t, ctx.Repo.MainRoot, "worktree", "add", "-q", "--orphan", "-b", "feat_wt/fresh", fresh)

	opts := ListOptions{NoPR: true, NoSessions: true, Now: time.Now()}
	out := listing(t, ctx, opts)
	if got := changedOf(t, out, "feat_wt/fresh"); got != "-" {
		t.Errorf("a worktree with no commit: CHANGED is %q, want %q:\n%s", got, "-", out)
	}
	if w := worktreeAt(t, listJSON(t, ctx, opts), fresh); w.AuthoredAt != nil || w.Checkout != checkoutClean {
		t.Errorf("JSON: authoredAt %s, checkout %s; want null and clean", orNull(w.AuthoredAt), w.Checkout)
	}
}

// A git status that has not answered by the listing's deadline marks its
// row ? and costs the listing the deadline, not the status; the rest answer.
func TestListMarksACheckoutWhoseStatusIsSlow(t *testing.T) {
	// Not parallel: bounds the listing's wall time.
	if testing.Short() {
		t.Skip("waits out a real deadline")
	}
	ctx, paths := changedRepo(t, "slow", "quick")
	hook := filepath.Join(t.TempDir(), "fsmonitor")
	if err := os.WriteFile(hook, []byte("#!/bin/sh\nsleep 60\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	testkit.GitIn(t, ctx.Repo.MainRoot, "config", "extensions.worktreeConfig", "true")
	testkit.GitIn(t, paths["slow"], "config", "--worktree", "core.fsmonitor", hook)

	start := time.Now()
	out := listing(t, ctx, ListOptions{NoPR: true, NoSessions: true, Now: start})
	if took := time.Since(start); took > statusDeadline+5*time.Second {
		t.Errorf("the listing waited %s on a slow status", took)
	}
	if got := changedOf(t, out, "feat_wt/slow"); got != "now ?" {
		t.Errorf("the slow checkout: CHANGED is %q, want %q:\n%s", got, "now ?", out)
	}
	if got := changedOf(t, out, "feat_wt/quick"); got != "now" {
		t.Errorf("the quick checkout: CHANGED is %q, want %q:\n%s", got, "now", out)
	}
	if !strings.Contains(out, "?  git status did not answer") {
		t.Errorf("no line saying why:\n%s", out)
	}
}
