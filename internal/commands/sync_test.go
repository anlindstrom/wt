package commands

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/anders-lindstrom/wt/internal/commands/kit"
	"github.com/anders-lindstrom/wt/internal/gittest"
	"github.com/anders-lindstrom/wt/internal/wtsync"
)

// syncRepo builds a repository whose origin is itself, so origin/main
// exists, with a declaration on main and two feature worktrees: one that
// conflicts on the declared owned line, and one cut after trunk's last
// commit, so it is current.
// gitOut runs git and returns its stdout; the package's gitIn returns nothing.
func gitOut(t *testing.T, dir string, args ...string) string {
	t.Helper()
	return gittest.Git(t, dir, args...)
}

// syncBlock is a worktree's row in the wt sync overview and the lines under it.
func syncBlock(t *testing.T, out, work string) string {
	t.Helper()
	var block []string
	in := false
	for _, line := range strings.Split(out, "\n") {
		switch {
		case strings.HasPrefix(line, "  "+work+" "):
			in = true
		case in && !strings.HasPrefix(line, "    "):
			in = false
		}
		if in {
			block = append(block, line)
		}
	}
	if len(block) == 0 {
		t.Fatalf("no row for %s in:\n%s", work, out)
	}
	return strings.Join(block, "\n")
}

// A handed-over worktree's staged resolutions are what a person is
// finishing, not dirt: its row says it is waiting, and nothing else.
func TestSyncShowsAHandedOverWorktreeWithoutCallingItDirty(t *testing.T) {
	ctx, bump := contestedFixture(t)
	handOverNow(t, ctx, bump)
	var buf bytes.Buffer
	if err := Sync(ctx, SyncOptions{NoFetch: true}, &buf); err != nil {
		t.Fatalf("Sync: %v", err)
	}
	block := syncBlock(t, buf.String(), "bump")
	// Both commands, as Preflight and doctor name them: resume refuses a
	// handover the person aborted by hand, and undo ends that one.
	if !strings.Contains(block, "contested") || !strings.Contains(block, wtsync.WayOut(wtsync.Way{Plan: true, Rebasing: true})) {
		t.Fatalf("bump block %q:\n%s", block, buf.String())
	}
	if strings.Contains(block, "dirty") {
		t.Fatalf("a handover is called dirty: %q", block)
	}
	if strings.Index(buf.String(), "needs you") > strings.Index(buf.String(), "  bump ") {
		t.Errorf("a handover is filed under needs you:\n%s", buf.String())
	}
}

// A handed-over row keeps what a person returning cold needs: the stop and
// its total, the subject of the commit being replayed, the file that is
// theirs, then the way out. Before this the row said only that the worktree
// was left mid-rebase, and everything the same row had shown before the run
// was gone.
func TestSyncKeepsTheStopAndFileOnAHandedOverRow(t *testing.T) {
	ctx, bump := contestedFixture(t)
	_, st := handOverNow(t, ctx, bump)
	var buf bytes.Buffer
	if err := Sync(ctx, SyncOptions{NoFetch: true}, &buf); err != nil {
		t.Fatalf("Sync: %v", err)
	}
	block := syncBlock(t, buf.String(), "bump")
	want := fmt.Sprintf("at %d/%d %q  a.txt✗ v.txt✓  waits on you: %s", st.Stop, st.Total, "bump", wtsync.WayOut(wtsync.Way{Plan: true, Rebasing: true}))
	if !strings.Contains(block, want) {
		t.Fatalf("want %q in the bump block:\n%s", want, block)
	}
}

// A handover whose rebase somebody finished with git alone is not left
// mid-rebase any more: the row says it was finished by hand and that
// resume runs what is left, and the detail view's run line says the same.
// One aborted by hand is called that, and sent to undo.
func TestSyncShowsAFinishedByHandHandoverAsSuch(t *testing.T) {
	ctx, bump := contestedFixture(t)
	handOverNow(t, ctx, bump)
	writeFile(t, bump, "a.txt", "merged by hand\n")
	gitOut(t, bump, "add", "--", "a.txt")
	gitTry(t, bump, "rebase", "--continue")
	if busy, err := wtsync.RebaseInProgress(bump); err != nil || busy {
		t.Fatalf("RebaseInProgress = %v, %v; the hand continue did not finish", busy, err)
	}
	var buf bytes.Buffer
	if err := Sync(ctx, SyncOptions{NoFetch: true}, &buf); err != nil {
		t.Fatalf("Sync: %v", err)
	}
	block := syncBlock(t, buf.String(), "bump")
	want := wtsync.WayOut(wtsync.Way{Plan: true, Finished: true})
	if !strings.Contains(block, want) || !strings.Contains(want, "finished by hand") {
		t.Fatalf("want %q in the bump block:\n%s", want, block)
	}
	for _, not := range []string{"left mid-rebase", "waits on you"} {
		if strings.Contains(block, not) {
			t.Fatalf("a finished rebase is still %q:\n%s", not, block)
		}
	}
	buf.Reset()
	if err := SyncWorktree(ctx, "bump", SyncOptions{NoFetch: true}, &buf); err != nil {
		t.Fatalf("SyncWorktree: %v", err)
	}
	if !strings.Contains(buf.String(), "\n  run     refused: "+want+"\n") {
		t.Fatalf("the run line does not say finished by hand:\n%s", buf.String())
	}
	// The stop is not live any more: the plan line stays, the stop
	// listing with its "yours" files does not.
	if !strings.Contains(buf.String(), "\n  plan    ") || strings.Contains(buf.String(), "handed over at") {
		t.Fatalf("the detail view lists a finished stop as live, or lost the plan line:\n%s", buf.String())
	}

	ctx, bump = contestedFixture(t)
	handOverNow(t, ctx, bump)
	gitOut(t, bump, "rebase", "--abort")
	buf.Reset()
	if err := Sync(ctx, SyncOptions{NoFetch: true}, &buf); err != nil {
		t.Fatalf("Sync: %v", err)
	}
	block = syncBlock(t, buf.String(), "bump")
	want = wtsync.WayOut(wtsync.Way{Plan: true, Aborted: true})
	if !strings.Contains(block, want) || !strings.Contains(want, "aborted") || !strings.Contains(want, "wt sync undo") {
		t.Fatalf("want %q in the bump block:\n%s", want, block)
	}
}

// A handover finished by hand with a commit made inside it is one resume
// will refuse, so the row and doctor must not send a person to resume:
// the branch moved, and the forced undo is the way out.
func TestSyncShowsAHandoverFinishedWithACommitInsideAsMoved(t *testing.T) {
	ctx, bump := contestedFixture(t)
	handOverNow(t, ctx, bump)
	gitOut(t, ctx.Repo.MainRoot, "config", "core.hooksPath", filepath.Join(ctx.Repo.MainRoot, ".git", "hooks"))
	writeFile(t, bump, "a.txt", "merged by hand\n")
	gitOut(t, bump, "add", "--", "a.txt")
	gitOut(t, bump, "commit", "-q", "-m", "resolved by hand")
	gitOut(t, bump, "commit", "-q", "--allow-empty", "-m", "inside the rebase")
	gitTry(t, bump, "rebase", "--continue")
	if busy, err := wtsync.RebaseInProgress(bump); err != nil || busy {
		t.Fatalf("RebaseInProgress = %v, %v; the hand continue did not finish", busy, err)
	}
	var buf bytes.Buffer
	if err := Sync(ctx, SyncOptions{NoFetch: true}, &buf); err != nil {
		t.Fatalf("Sync: %v", err)
	}
	block := syncBlock(t, buf.String(), "bump")
	if want := wtsync.WayOut(wtsync.Way{Plan: true, Moved: true}); !strings.Contains(block, want) || strings.Contains(block, "finished by hand") {
		t.Fatalf("want %q and not finished by hand in the bump block:\n%s", want, block)
	}
	buf.Reset()
	if err := SyncDoctor(ctx, DoctorOptions{}, &buf); err != nil {
		t.Fatalf("doctor: %v\n%s", err, buf.String())
	}
	if want := "bump: " + wtsync.WayOut(wtsync.Way{Work: "bump", Path: bump, Plan: true, Moved: true}); !strings.Contains(buf.String(), want) {
		t.Fatalf("want %q in doctor's plan row:\n%s", want, buf.String())
	}
}

// wt sync <work> is what the overview points at for the detail, so
// mid-handover it must at least name the plan file and the files that are
// the person's, not only the run's refusal.
func TestSyncDetailNamesThePlanAndTheYoursFilesMidHandover(t *testing.T) {
	ctx, bump := contestedFixture(t)
	gitDir, _ := handOverNow(t, ctx, bump)
	var buf bytes.Buffer
	if err := SyncWorktree(ctx, "bump", SyncOptions{NoFetch: true}, &buf); err != nil {
		t.Fatalf("SyncWorktree: %v", err)
	}
	out := buf.String()
	for _, want := range []string{
		"\n  plan    " + wtsync.PlanPath(gitDir) + "\n",
		"\nhanded over at 1/1  bump\n",
		"\n    ✗ a.txt  yours\n",
		"\n    ✓ v.txt  resolved by owned-line\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("want %q in:\n%s", want, out)
		}
	}
}

func syncRepo(t *testing.T) *kit.Context {
	t.Helper()
	main := committedRepo(t, minimalConf)
	write := func(rel, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(main, rel), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(".wt-sync.yaml", "conflicts:\n  - paths: [v.txt]\n    strategy: owned-line\n    line: '^\\d'\n    rule: max-plus-patch\n")
	write("v.txt", "1.0.0\n")
	// a.txt is claimed by nothing and touched by nobody here; it is in the
	// base so a test can make both sides edit it and get a real
	// modify/modify conflict rather than an add/add.
	write("a.txt", "base\n")
	gitIn(t, main, "add", "-A")
	gitIn(t, main, "commit", "-q", "-m", "declare")
	ctx, err := kit.Open(main)
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	bump, err := New(ctx, "feat/bump", NewOptions{NoSetup: true}, &buf)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bump, "v.txt"), []byte("1.0.1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitIn(t, bump, "commit", "-q", "-am", "bump")
	write("v.txt", "1.0.5\n")
	gitIn(t, main, "commit", "-q", "-am", "trunk bump")
	if _, err := New(ctx, "feat/other", NewOptions{NoSetup: true}, &buf); err != nil {
		t.Fatal(err)
	}
	gitIn(t, main, "remote", "add", "origin", main)
	gitIn(t, main, "fetch", "-q", "origin")
	return ctx
}

func TestSyncPrintsTheTriageAndChangesNothing(t *testing.T) {
	ctx := syncRepo(t)
	before := gitOut(t, ctx.Repo.MainRoot, "for-each-ref", "refs/heads")
	var buf bytes.Buffer
	if err := Sync(ctx, SyncOptions{NoFetch: true}, &buf); err != nil {
		t.Fatalf("Sync: %v", err)
	}
	out := buf.String()
	block := syncBlock(t, out, "bump")
	if !strings.Contains(block, "recipe") {
		t.Errorf("expected the bump worktree as recipe:\n%s", out)
	}
	if strings.Index(out, "ready · wt sync rebase") > strings.Index(out, "  bump ") {
		t.Errorf("a recipe worktree nothing holds is filed under ready:\n%s", out)
	}
	if strings.Contains(out, "other") {
		t.Errorf("a current worktree is not printed:\n%s", out)
	}
	if !strings.Contains(block, "1/1") || !strings.Contains(block, "v.txt✓") {
		t.Errorf("the stop line names the stop and the resolved file:\n%s", out)
	}
	if after := gitOut(t, ctx.Repo.MainRoot, "for-each-ref", "refs/heads"); after != before {
		t.Error("sync changed a ref")
	}
	if !strings.Contains(out, "against origin/main ") || !strings.Contains(out, "as last fetched") {
		t.Errorf("expected the header to name trunk as last fetched:\n%s", out)
	}
}

// The overview assesses worktrees side by side and prints exactly what
// assessing them one at a time prints: the same rows in the same order, with
// a failed assessment on its own row. The fixture has one worktree of every
// kind the table files differently, plus one whose directory is gone.
func TestSyncAssessedInParallelPrintsTheSequentialResult(t *testing.T) {
	ctx := syncRepo(t)
	main := ctx.Repo.MainRoot
	var buf bytes.Buffer
	// contested: both sides edit a.txt, which nothing claims.
	contested, err := New(ctx, "feat/contested", NewOptions{NoSetup: true}, &buf)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, contested, "a.txt", "branch\n")
	gitIn(t, contested, "commit", "-q", "-am", "branch edits a")
	// clean: a file of its own, nothing trunk touches.
	clean, err := New(ctx, "feat/clean", NewOptions{NoSetup: true}, &buf)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, clean, "c.txt", "clean\n")
	gitIn(t, clean, "add", "--", "c.txt")
	gitIn(t, clean, "commit", "-q", "-m", "adds c")
	// stale: nothing of its own once trunk moves on.
	if _, err := New(ctx, "feat/stale", NewOptions{NoSetup: true}, &buf); err != nil {
		t.Fatal(err)
	}
	// gone: the row is its error.
	gone, err := New(ctx, "feat/gone", NewOptions{NoSetup: true}, &buf)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(gone); err != nil {
		t.Fatal(err)
	}
	writeFile(t, main, "a.txt", "trunk\n")
	gitIn(t, main, "commit", "-q", "-am", "trunk edits a")
	gitIn(t, main, "fetch", "-q", "origin")

	buf.Reset()
	onto, cfg, agents, _, err := syncInputs(ctx, SyncOptions{NoFetch: true}, &buf, nil)
	if err != nil {
		t.Fatal(err)
	}
	worktrees, err := ctx.Repo.Worktrees()
	if err != nil {
		t.Fatal(err)
	}
	var entries []syncEntry
	for _, wt := range worktrees {
		if !wt.IsMain {
			entries = append(entries, syncEntry{work: kit.BranchWorkName(ctx, wt.Branch), a: wtsync.Assess(main, onto, cfg, wt, agents)})
		}
	}
	if len(entries) < 5 {
		t.Fatalf("%d worktrees in the fixture, want at least 5", len(entries))
	}
	var want bytes.Buffer
	printOverview(&want, cfg != nil, entries)
	for _, work := range []string{"bump", "contested", "clean", "stale", "gone"} {
		if !strings.Contains(want.String(), "  "+work+" ") {
			t.Fatalf("the sequential overview has no row for %s:\n%s", work, want.String())
		}
	}
	for _, class := range []string{"recipe", "contested", "clean", "stale", "unknown"} {
		if !strings.Contains(want.String(), class) {
			t.Fatalf("the sequential overview has no %s row:\n%s", class, want.String())
		}
	}

	for _, workers := range []int{2, 4, 8} {
		old := assessWorkers
		assessWorkers = workers
		buf.Reset()
		err := Sync(ctx, SyncOptions{NoFetch: true}, &buf)
		assessWorkers = old
		if err != nil {
			t.Fatalf("Sync with %d workers: %v", workers, err)
		}
		// Past the header line, which carries the age of the last fetch.
		_, got, _ := strings.Cut(buf.String(), "\n")
		if got != want.String() {
			t.Fatalf("Sync with %d workers printed:\n%s\nwant:\n%s", workers, got, want.String())
		}
	}
}

// fetchHead is the fixture's FETCH_HEAD, whose mtime is the age --no-fetch
// reports.
func fetchHead(t *testing.T, main string) string {
	t.Helper()
	path := gitOut(t, main, "rev-parse", "--git-path", "FETCH_HEAD")
	if !filepath.IsAbs(path) {
		path = filepath.Join(main, path)
	}
	return path
}

func ageFile(t *testing.T, path string, d time.Duration) {
	t.Helper()
	old := time.Now().Add(-d)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
}

// wt sync fetches trunk before it looks: a trunk commit nobody fetched yet is
// what the overview compares with, and the header names it with no warning.
// The fetch moves origin/main and no branch.
func TestSyncFetchesTrunkFirst(t *testing.T) {
	ctx := syncRepo(t)
	main := ctx.Repo.MainRoot
	if err := os.WriteFile(filepath.Join(main, "a.txt"), []byte("trunk\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitIn(t, main, "commit", "-q", "-am", "trunk edits a")
	head := gitOut(t, main, "rev-parse", "HEAD")
	before := gitOut(t, main, "for-each-ref", "refs/heads")

	var buf bytes.Buffer
	if err := Sync(ctx, SyncOptions{}, &buf); err != nil {
		t.Fatalf("Sync: %v", err)
	}
	out := buf.String()
	if !strings.Contains(out, "against origin/main "+head[:7]+"\n") {
		t.Errorf("want the header to name the fetched trunk %s:\n%s", head[:7], out)
	}
	for _, not := range []string{"not fetched", "as last fetched", "fetch failed"} {
		if strings.Contains(out, not) {
			t.Errorf("a fetched header says %q:\n%s", not, out)
		}
	}
	if got := gitOut(t, main, "rev-parse", "origin/main"); got != head {
		t.Errorf("origin/main is %s after the fetch, want %s", got, head)
	}
	if after := gitOut(t, main, "for-each-ref", "refs/heads"); after != before {
		t.Error("the fetch changed a branch")
	}
}

// --no-fetch reaches nothing: the header names trunk as last fetched, with
// the age of FETCH_HEAD, or no age when there is none.
func TestSyncNoFetchComparesWithTrunkAsLastFetched(t *testing.T) {
	ctx := syncRepo(t)
	main := ctx.Repo.MainRoot
	stale := gitOut(t, main, "rev-parse", "origin/main")
	if err := os.WriteFile(filepath.Join(main, "a.txt"), []byte("trunk\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitIn(t, main, "commit", "-q", "-am", "trunk edits a")
	ageFile(t, fetchHead(t, main), 3*time.Hour+5*time.Minute)

	var buf bytes.Buffer
	if err := Sync(ctx, SyncOptions{NoFetch: true}, &buf); err != nil {
		t.Fatalf("Sync: %v", err)
	}
	if want := "against origin/main " + stale[:7] + ", as last fetched 3h ago\n"; !strings.Contains(buf.String(), want) {
		t.Errorf("want %q in:\n%s", want, buf.String())
	}
	if got := gitOut(t, main, "rev-parse", "origin/main"); got != stale {
		t.Error("--no-fetch moved origin/main")
	}

	if err := os.Remove(fetchHead(t, main)); err != nil {
		t.Fatal(err)
	}
	buf.Reset()
	if err := SyncWorktree(ctx, "bump", SyncOptions{NoFetch: true}, &buf); err != nil {
		t.Fatalf("SyncWorktree: %v", err)
	}
	if want := "against origin/main " + stale[:7] + ", as last fetched (when is not recorded)\n"; !strings.Contains(buf.String(), want) {
		t.Errorf("want %q with no FETCH_HEAD in:\n%s", want, buf.String())
	}
}

// A fetch that fails does not cost the read-only view: one line says why and
// what the overview compares with instead, then the table as usual.
func TestSyncReportsAFailedFetchAndStillPrintsTheTable(t *testing.T) {
	ctx := syncRepo(t)
	main := ctx.Repo.MainRoot
	sha := gitOut(t, main, "rev-parse", "origin/main")
	gitIn(t, main, "remote", "set-url", "origin", filepath.Join(t.TempDir(), "gone"))
	ageFile(t, fetchHead(t, main), 3*time.Hour+5*time.Minute)

	var buf bytes.Buffer
	if err := Sync(ctx, SyncOptions{}, &buf); err != nil {
		t.Fatalf("Sync: %v", err)
	}
	out := buf.String()
	if !strings.Contains(out, "fetch failed: ") ||
		!strings.Contains(out, "; comparing with origin/main "+sha[:7]+", as last fetched 3h ago\n") {
		t.Errorf("want the fetch failure and trunk as last fetched:\n%s", out)
	}
	if strings.Count(out, "fetch failed") != 1 {
		t.Errorf("want the failure on one line:\n%s", out)
	}
	if block := syncBlock(t, out, "bump"); !strings.Contains(block, "recipe") {
		t.Errorf("want the table after a failed fetch:\n%s", out)
	}

	buf.Reset()
	if err := SyncWorktree(ctx, "bump", SyncOptions{}, &buf); err != nil {
		t.Fatalf("SyncWorktree: %v", err)
	}
	if !strings.Contains(buf.String(), "fetch failed: ") || !strings.Contains(buf.String(), "  run     wt sync rebase bump") {
		t.Errorf("want the failure and the detail:\n%s", buf.String())
	}

	// The failed fetch emptied FETCH_HEAD, so its fresh mtime is no age.
	buf.Reset()
	if err := Sync(ctx, SyncOptions{NoFetch: true}, &buf); err != nil {
		t.Fatalf("Sync: %v", err)
	}
	if want := "against origin/main " + sha[:7] + ", as last fetched (when is not recorded)\n"; !strings.Contains(buf.String(), want) {
		t.Errorf("want %q after a failed fetch in:\n%s", want, buf.String())
	}
}

// With no origin/main even after trying, there is nothing to compare with:
// that is still an error, with the reason the fetch gave printed first.
func TestSyncWithNoTrunkAfterAFailedFetchIsAnError(t *testing.T) {
	ctx := syncRepo(t)
	main := ctx.Repo.MainRoot
	gitIn(t, main, "remote", "set-url", "origin", filepath.Join(t.TempDir(), "gone"))
	gitIn(t, main, "update-ref", "-d", "refs/remotes/origin/main")

	var buf bytes.Buffer
	err := Sync(ctx, SyncOptions{}, &buf)
	if err == nil || !strings.Contains(err.Error(), "origin/main is not known here") {
		t.Fatalf("want origin/main not known, got %v\n%s", err, buf.String())
	}
	if !strings.Contains(buf.String(), "fetch failed: ") {
		t.Errorf("want the fetch failure printed:\n%s", buf.String())
	}
}

func TestAgoIsTheLargestWholeUnit(t *testing.T) {
	for d, want := range map[time.Duration]string{
		30 * time.Second:          "just now",
		59 * time.Minute:          "59m ago",
		3*time.Hour + time.Minute: "3h ago",
		47 * time.Hour:            "47h ago",
		50 * time.Hour:            "2d ago",
	} {
		if got := kit.Ago(d); got != want {
			t.Errorf("ago(%s) = %q, want %q", d, got, want)
		}
	}
}

func TestFetchReasonSkipsWarningsAndHints(t *testing.T) {
	err := errors.New("Warning: Identity file /tmp/key not accessible: No such file or directory.\n" +
		"ssh: Could not resolve hostname github.com: nodename nor servname provided\n" +
		"fatal: Could not read from remote repository.")
	if got, want := kit.FetchReason(err), "ssh: Could not resolve hostname github.com: nodename nor servname provided"; got != want {
		t.Errorf("fetchReason = %q, want %q", got, want)
	}
	if got := kit.FetchReason(errors.New("fatal: unable to access 'https://x/': Could not resolve host: x")); got != "unable to access 'https://x/': Could not resolve host: x" {
		t.Errorf("fetchReason = %q", got)
	}
}

// The stop line names the stop that decides the class, not the first one
// the rebase reaches. Here stop 1 is the declared owned line, which the
// strategy resolves, and stop 2 is a file nothing claims: 2/2 is what a
// person needs, and the resolved stop is a count, not the headline.
func TestSyncNamesTheDecidingStopNotTheFirstOne(t *testing.T) {
	ctx := syncRepo(t)
	main := ctx.Repo.MainRoot
	wts, err := ctx.Repo.Worktrees()
	if err != nil {
		t.Fatal(err)
	}
	bump := ""
	for _, wt := range wts {
		if strings.HasSuffix(wt.Branch, "/bump") {
			bump = wt.Path
		}
	}
	if bump == "" {
		t.Fatal("no bump worktree in the fixture")
	}
	// a second branch commit on a file nothing claims, against a trunk that
	// changed the same file: the replay's second stop, and its last.
	if err := os.WriteFile(filepath.Join(bump, "a.txt"), []byte("branch\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitIn(t, bump, "commit", "-q", "-am", "branch edits a")
	if err := os.WriteFile(filepath.Join(main, "a.txt"), []byte("trunk\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitIn(t, main, "commit", "-q", "-am", "trunk edits a")
	gitIn(t, main, "fetch", "-q", "origin")

	var buf bytes.Buffer
	if err := Sync(ctx, SyncOptions{NoFetch: true}, &buf); err != nil {
		t.Fatalf("Sync: %v", err)
	}
	out := buf.String()
	if !strings.Contains(out, "contested") {
		t.Errorf("a later unclaimed stop is contested:\n%s", out)
	}
	if !strings.Contains(out, "2/2") {
		t.Errorf("expected the deciding stop 2/2:\n%s", out)
	}
	if strings.Contains(out, "1/2") {
		t.Errorf("the first stop resolved, so it must not be the one named:\n%s", out)
	}
	if !strings.Contains(out, "a.txt✗") {
		t.Errorf("expected the unclaimed file marked unresolved:\n%s", out)
	}
	if !strings.Contains(out, "1 earlier stop resolved") {
		t.Errorf("expected the line counting the stops already resolved:\n%s", out)
	}

	// wt sync <work> lists both stops in full, and says which one is yours.
	buf.Reset()
	if err := SyncWorktree(ctx, "bump", SyncOptions{NoFetch: true}, &buf); err != nil {
		t.Fatalf("SyncWorktree: %v", err)
	}
	out = buf.String()
	for _, want := range []string{
		"\n  1/2  bump\n",
		"\n    ✓ v.txt  resolved by owned-line\n",
		"\n  2/2  branch edits a  ← yours\n",
		"\n    ✗ a.txt  yours: no strategy claims it\n",
		"  run     wt sync rebase bump rebases up to 2/2 and hands that stop to you\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("want %q in:\n%s", want, out)
		}
	}
}

func TestSyncPrintsAnUnknownRowWithItsError(t *testing.T) {
	ctx := syncRepo(t)
	// break one worktree: its directory is gone, so status fails before a class is decided
	wts, err := ctx.Repo.Worktrees()
	if err != nil {
		t.Fatal(err)
	}
	for _, wt := range wts {
		if strings.HasSuffix(wt.Branch, "/bump") {
			if err := os.RemoveAll(wt.Path); err != nil {
				t.Fatal(err)
			}
		}
	}
	var buf bytes.Buffer
	if err := Sync(ctx, SyncOptions{NoFetch: true}, &buf); err != nil {
		t.Fatalf("Sync: %v", err)
	}
	out := buf.String()
	if !strings.Contains(out, "unknown") || !strings.Contains(out, "error:") {
		t.Errorf("a failed assessment is printed as unknown with its error, never dropped:\n%s", out)
	}
	if !strings.Contains(out, "no such file") {
		t.Errorf("expected the chdir error's own text, not an empty message:\n%s", out)
	}
}

func TestSyncSaysWhenTrunkDeclaresNothing(t *testing.T) {
	main := committedRepo(t, minimalConf)
	gitIn(t, main, "remote", "add", "origin", main)
	gitIn(t, main, "fetch", "-q", "origin")
	ctx, _ := kit.Open(main)
	var buf bytes.Buffer
	if err := Sync(ctx, SyncOptions{NoFetch: true}, &buf); err != nil {
		t.Fatalf("Sync: %v", err)
	}
	if !strings.Contains(buf.String(), "no .wt-sync.yaml") {
		t.Errorf("expected the no-config notice:\n%s", buf.String())
	}
}

func TestSyncGroupsAWorktreeByWhatToDoAboutIt(t *testing.T) {
	busy := wtsync.Sessions{{Name: "busy"}}
	parked := wtsync.Sessions{{Name: "parked-1", Kind: "interactive", Status: "idle"}}
	for _, tc := range []struct {
		name string
		a    wtsync.Assessment
		want syncSection
	}{
		{"clean", wtsync.Assessment{Class: wtsync.Clean}, sectionReady},
		{"recipe", wtsync.Assessment{Class: wtsync.Recipe}, sectionReady},
		{"contested", wtsync.Assessment{Class: wtsync.Contested}, sectionNeedsYou},
		{"divergent", wtsync.Assessment{Class: wtsync.Divergent}, sectionNeedsYou},
		{"dirty recipe", wtsync.Assessment{Class: wtsync.Recipe, Dirty: true}, sectionNeedsYou},
		{"handed over", wtsync.Assessment{Class: wtsync.Contested, Paused: true}, sectionNeedsYou},
		{"not assessed", wtsync.Assessment{Err: errors.New("boom")}, sectionNeedsYou},
		{"session in a recipe", wtsync.Assessment{Class: wtsync.Recipe, Sessions: busy}, sectionSkipped},
		{"session in a dirty contested", wtsync.Assessment{Class: wtsync.Contested, Dirty: true, Sessions: busy}, sectionSkipped},
		{"idle session in a recipe", wtsync.Assessment{Class: wtsync.Recipe, Sessions: parked}, sectionReady},
		{"idle session in a contested", wtsync.Assessment{Class: wtsync.Contested, Sessions: parked}, sectionNeedsYou},
		{"stale", wtsync.Assessment{Class: wtsync.Stale}, sectionSkipped},
		{"detached", wtsync.Assessment{Class: wtsync.Detached}, sectionSkipped},
	} {
		if got := sectionOf(tc.a); got != tc.want {
			t.Errorf("%s: section %d, want %d", tc.name, got, tc.want)
		}
	}
}

// The overview counts what wt sync <work> lists.
func TestSyncSummaryCutsListsToCounts(t *testing.T) {
	a := wtsync.Assessment{
		Class: wtsync.Divergent,
		Divergent: []wtsync.Collision{{Path: "etc/openapi_v3.json", Groups: []wtsync.KeyGroup{
			{Section: "paths", Keys: []string{"/a", "/b"}},
			{Section: "schemas", Keys: []string{"S"}},
		}}},
		Graph: &wtsync.GraphOverlap{Branch: []string{"core/build.gradle", "build.gradle"}, Trunk: []string{"build.gradle"}},
	}
	got := strings.Join(summaryLines(a), "\n")
	for _, want := range []string{
		"openapi_v3.json: both sides changed 2 paths, 1 schema",
		"dependency graph changed on both sides: 2 files on branch, 1 on trunk",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("want %q in:\n%s", want, got)
		}
	}
	if strings.Contains(got, "/a") || strings.Contains(got, "core/build.gradle") {
		t.Errorf("the overview lists what it should count:\n%s", got)
	}
}

func TestSyncSummaryNamesAFewFilesYoursFirst(t *testing.T) {
	a := wtsync.Assessment{
		Class:  wtsync.Contested,
		Replay: wtsync.Replay{Stop: &wtsync.Stop{Index: 2, Total: 5, Subject: "s"}},
		Files: []wtsync.FileOutcome{
			{Path: "x/A.java", Resolved: true}, {Path: "x/B.java"}, {Path: "C.java", Resolved: true}, {Path: "D.java"},
		},
	}
	if got := summaryLines(a)[0]; got != `2/5 "s"  B.java✗ D.java✗ +2 more` {
		t.Errorf("stop line = %q", got)
	}
}

// wt sync <work> is the untruncated view, and still meant to be read: every
// key and file on a line of its own, under what it belongs to.
func TestSyncDetailListsEveryKeyAndFileOnItsOwnLine(t *testing.T) {
	a := wtsync.Assessment{
		Branch: "feat_wt/api", Path: "/src/demo_wt/feat_wt/api", Class: wtsync.Divergent, Behind: 3, Ahead: 2,
		Divergent: []wtsync.Collision{{Path: "etc/openapi_v3.json", Groups: []wtsync.KeyGroup{
			{Section: "paths", Keys: []string{"/a", "/b"}},
			{Section: "schemas", Keys: []string{"S"}},
		}}},
		Graph: &wtsync.GraphOverlap{Branch: []string{"core/build.gradle", "build.gradle"}, Trunk: []string{"pins/build.gradle"}},
	}
	var buf bytes.Buffer
	printDetail(&buf, "api", a)
	out := buf.String()
	for _, want := range []string{
		"\napi  divergent  3 behind  2 ahead\n",
		"\n  run     refused: divergent: openapi refuses etc/openapi_v3.json at the endpoint: both sides changed 2 paths, 1 schema\n",
		"\n  etc/openapi_v3.json\n    paths (2)\n      /a\n      /b\n    schemas (1)\n      S\n",
		"\n  on the branch (2)\n    core/build.gradle\n    build.gradle\n  on trunk (1)\n    pins/build.gradle\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("want %q in:\n%s", want, out)
		}
	}
}

// `recipe?` is not `recipe`: the replay could not be carried to the end, so
// the class is what it earned up to the stop it stopped at.
func TestClassLabelMarksAnUnverifiedReplayWithAQuestionMark(t *testing.T) {
	a := wtsync.Assessment{Class: wtsync.Recipe}
	if got := classLabel(a); got != "recipe" {
		t.Errorf("verified: got %q, want recipe", got)
	}
	a.Unverified = true
	if got := classLabel(a); got != "recipe?" {
		t.Errorf("unverified: got %q, want recipe?", got)
	}
}

func TestSummaryLinesFlattenAMultilineNote(t *testing.T) {
	a := wtsync.Assessment{Files: []wtsync.FileOutcome{{Path: "x", Note: "line one\nline two"}}}
	for _, line := range summaryLines(a) {
		if strings.Contains(line, "\n") {
			t.Errorf("expected single-line notes, got %q", line)
		}
	}
}

func TestHeldByNamesTheSessionsInTheWorktree(t *testing.T) {
	parked := wtsync.Sessions{{Name: "parked-1", Kind: "interactive", Status: "idle"}}
	for _, tc := range []struct {
		name string
		a    wtsync.Assessment
		want string
	}{
		{"named", wtsync.Assessment{Sessions: wtsync.Sessions{{Name: "busy"}}}, "session busy"},
		{"kind only", wtsync.Assessment{Sessions: wtsync.Sessions{{Kind: "codex"}}}, "session codex"},
		{"nothing to call it", wtsync.Assessment{Sessions: wtsync.Sessions{{}}}, "an unnamed session"},
		{"dirty, nobody in it", wtsync.Assessment{Dirty: true}, "dirty"},
		{"idle", wtsync.Assessment{Sessions: parked}, "session parked-1 (idle)"},
		{"two idle", wtsync.Assessment{Sessions: append(wtsync.Sessions{{Name: "old-1", Kind: "interactive", Status: "idle"}}, parked...)}, "session old-1 (idle) +1"},
		{"a busy one leads", wtsync.Assessment{Sessions: append(wtsync.Sessions{{Name: "new-2", Status: "busy"}}, parked...)}, "session new-2 +1"},
		{"idle and dirty", wtsync.Assessment{Dirty: true, Sessions: parked}, "session parked-1 (idle)  dirty"},
		{"busy and dirty", wtsync.Assessment{Dirty: true, Sessions: wtsync.Sessions{{Name: "busy"}}}, "session busy"},
	} {
		if got := heldBy(tc.a); got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestRunVerdictSaysItAsksFirstUnderAnIdleSession(t *testing.T) {
	a := wtsync.Assessment{Class: wtsync.Clean, Sessions: wtsync.Sessions{{Name: "parked-1", Kind: "interactive", Status: "idle"}}}
	if got := runVerdict("bump", a); got != "wt sync rebase bump; asks first: session parked-1 (idle) is in it" {
		t.Errorf("got %q", got)
	}
}

func TestSessionsChangedNamesWhatIsNewOrBusy(t *testing.T) {
	parked := wtsync.Agent{ID: "a1", Name: "parked-1", Cwd: "/w", Kind: "interactive", Status: "idle"}
	busy := parked
	busy.Status = "busy"
	other := wtsync.Agent{ID: "a2", Name: "new-2", Cwd: "/w", Kind: "interactive", Status: "idle"}
	told := wtsync.Sessions{parked}
	for _, tc := range []struct {
		now  wtsync.Sessions
		want string
	}{
		{wtsync.Sessions{parked}, ""},
		{nil, ""},
		{wtsync.Sessions{busy}, "an agent session is busy in it now: parked-1"},
		{wtsync.Sessions{parked, other}, "a session arrived since it was checked: new-2 (idle)"},
	} {
		if got := sessionsChanged(told, tc.now); got != tc.want {
			t.Errorf("now %+v: got %q, want %q", tc.now, got, tc.want)
		}
	}
}

// A file nobody conflicted on that the version rule still rewrote is shown
// beside the resolved files, in the overview's note and the detail's stop
// list alike, saying what it did and what trunk had.
func TestSyncShowsALiftedVersionBesideTheResolvedFiles(t *testing.T) {
	lifted := wtsync.FileOutcome{Path: "app/src/main/resources/application.yaml", Strategy: "owned-line", Resolved: true, Lifted: true, Note: "lifted the version to 1.2.4: trunk took 1.2.3"}
	a := wtsync.Assessment{
		Branch: "feat_wt/api", Path: "/src/demo_wt/feat_wt/api", Class: wtsync.Recipe, Behind: 3, Ahead: 2,
		Replay: wtsync.Replay{Commits: 2, Stops: []wtsync.Stop{{Index: 1, Total: 2, Subject: "bump the api", Files: []wtsync.FileOutcome{lifted}, Resolved: true}}},
		Files:  []wtsync.FileOutcome{lifted},
	}
	var buf bytes.Buffer
	printDetail(&buf, "api", a)
	out := buf.String()
	for _, want := range []string{
		"\n  1/2  bump the api\n",
		"\n    ✓ app/src/main/resources/application.yaml  owned-line lifted the version to 1.2.4: trunk took 1.2.3\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("want %q in:\n%s", want, out)
		}
	}
	lines := summaryLines(a)
	if len(lines) != 2 || lines[0] != "1 stop, resolved · 1/2: application.yaml✓" || lines[1] != "application.yaml: owned-line lifted the version to 1.2.4: trunk took 1.2.3" {
		t.Errorf("summary lines = %q", lines)
	}
	// A handover that staged a lift says the same under its own heading.
	st := &wtsync.State{
		Left: []string{"a.txt"}, Resolved: map[string]string{lifted.Path: "deadbeef"},
		Strategy: map[string]string{lifted.Path: "owned-line"}, Lifted: map[string]string{lifted.Path: lifted.Note},
	}
	files := handoverFiles(st)
	if len(files) != 2 || !files[1].Lifted || fileVerdict(files[1]) != "owned-line lifted the version to 1.2.4: trunk took 1.2.3" {
		t.Errorf("handover files = %+v", files)
	}
}
