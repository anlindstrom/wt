package synccmd

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/anlindstrom/wt/internal/git"
	"github.com/anlindstrom/wt/internal/gittest"
	"github.com/anlindstrom/wt/internal/jsonout"

	"github.com/anlindstrom/wt/internal/commands/kit"
	"github.com/anlindstrom/wt/internal/commands/provision"
	"github.com/anlindstrom/wt/internal/commands/testkit"
	"github.com/anlindstrom/wt/internal/wtsync"
)

// doctorFixture is a main checkout that is its own origin, declaring v.txt
// owned-line max-plus-patch, with core.hooksPath pinned to its own hooks dir
// (so an ambient global hooks path cannot make the hooks check fail) and
// rerere.enabled explicitly set, local, to rerereOn: rerereCheck reads the
// effective config value, so an ambient global rerere.enabled=true must not
// be able to leak into a fixture that means to be testing "off".
func doctorFixture(t *testing.T, rerereOn bool) *kit.Context {
	t.Helper()
	main := testkit.CommittedRepo(t, testkit.MinimalConf)
	yaml := "conflicts:\n  - paths: [v.txt]\n    strategy: owned-line\n    line: '^\\d'\n    rule: max-plus-patch\n"
	if err := os.WriteFile(filepath.Join(main, ".wt-sync.yaml"), []byte(yaml), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(main, "v.txt"), []byte("1.0.0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	testkit.GitIn(t, main, "add", "-A")
	testkit.GitIn(t, main, "commit", "-q", "-m", "declare")
	testkit.GitIn(t, main, "config", "core.hooksPath", filepath.Join(main, ".git", "hooks"))
	testkit.GitIn(t, main, "config", "rerere.enabled", strconv.FormatBool(rerereOn))
	testkit.GitIn(t, main, "remote", "add", "origin", main)
	testkit.GitIn(t, main, "fetch", "-q", "origin")
	ctx, err := kit.Open(main, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	return ctx
}

// DoctorRows splits SyncDoctor's tabwriter output into its data rows,
// failing the test if the header is missing.
func DoctorRows(t *testing.T, out string) []string {
	t.Helper()
	lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
	if len(lines) == 0 || !strings.HasPrefix(lines[0], "CHECK") {
		t.Fatalf("missing header:\n%s", out)
	}
	return lines[1:]
}

func TestSyncDoctorPrintsFifteenOKRowsForAHealthyFixture(t *testing.T) {
	// In its own process: sets HOME for the process.
	if gittest.OwnProcess(t) {
		return
	}
	ctx := doctorFixture(t, true)
	// No keeper is installed in the fixture's home, whatever this machine has.
	t.Setenv("HOME", t.TempDir())
	var out bytes.Buffer
	if err := SyncDoctor(ctx, DoctorOptions{}, &out); err != nil {
		t.Fatalf("err %v\n%s", err, out.String())
	}
	rows := DoctorRows(t, out.String())
	if len(rows) != 15 {
		t.Fatalf("got %d rows, want 15:\n%s", len(rows), out.String())
	}
	for _, row := range rows {
		fields := strings.Fields(row)
		if len(fields) < 2 || fields[1] != "ok" {
			t.Errorf("row not ok: %q", row)
		}
	}
}

func TestSyncDoctorFixesRerereOffWithFixFlag(t *testing.T) {
	t.Parallel()
	ctx := doctorFixture(t, false)
	var out bytes.Buffer
	if err := SyncDoctor(ctx, DoctorOptions{Fix: true}, &out); err != nil {
		t.Fatalf("err %v\n%s", err, out.String())
	}
	if !strings.Contains(out.String(), "fixed rerere") {
		t.Fatalf("out does not report the fix:\n%s", out.String())
	}
	if got := testkit.GitOut(t, ctx.Repo.MainRoot, "config", "--get", "rerere.enabled"); got != "true" {
		t.Fatalf("rerere.enabled = %q", got)
	}
}

// goneRow runs wt sync doctor and gives its row and its record on the
// worktrees whose folder is gone.
func goneRow(t *testing.T, ctx *kit.Context) (string, kit.CheckRecord) {
	t.Helper()
	var out bytes.Buffer
	f := kit.NewFindings(io.Discard)
	if err := SyncDoctor(ctx, DoctorOptions{Findings: f}, &out); err != nil {
		t.Fatalf("err %v\n%s", err, out.String())
	}
	rows := DoctorRows(t, out.String())
	row := slices.IndexFunc(rows, func(r string) bool { return strings.HasPrefix(r, "worktrees") })
	rec := slices.IndexFunc(f.Records(), func(r kit.CheckRecord) bool { return r.ID == "sync.worktrees" })
	if len(rows) != 15 || row < 0 || rec < 0 {
		t.Fatalf("want 15 rows, with one and a record for the worktrees:\n%s", out.String())
	}
	return rows[row], f.Records()[rec]
}

// A worktree whose folder was deleted by hand does not stop the doctor: it is
// named as gone, with the command that drops it, and the rest is checked. One
// that is locked is no finding.
func TestSyncDoctorNamesAWorktreeWhoseFolderIsGone(t *testing.T) {
	t.Parallel()
	ctx := doctorFixture(t, true)
	main := ctx.Repo.MainRoot
	parent, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for name, args := range map[string][]string{
		"detached": {"--detach", "--no-checkout"}, "branch": {"-b", "feat_wt/layer-a"}, "locked": {"--lock", "-b", "feat_wt/layer-b"},
	} {
		dir := filepath.Join(parent, name)
		testkit.GitIn(t, main, append(append([]string{"worktree", "add", "-q"}, args...), dir)...)
		if err := os.RemoveAll(dir); err != nil {
			t.Fatal(err)
		}
	}
	// Git calls no locked one prunable, whatever is left of it.
	if err := os.Mkdir(filepath.Join(parent, "locked"), 0o755); err != nil {
		t.Fatal(err)
	}
	row, rec := goneRow(t, ctx)
	for _, want := range []string{"warn", "gone: ", filepath.Join(parent, "detached"), filepath.Join(parent, "branch"),
		"; git worktree prune drops", "not there, and locked: " + filepath.Join(parent, "locked")} {
		if !strings.Contains(row, want) {
			t.Errorf("the row should have %q: %s", want, row)
		}
	}
	if rec.Status != kit.CheckWarn || jsonout.Deref(rec.Fix) != "git worktree prune" {
		t.Errorf("record %+v", rec)
	}
	testkit.GitIn(t, main, "worktree", "prune")
	if row, rec := goneRow(t, ctx); rec.Status != kit.CheckOK || !strings.Contains(row, "locked: ") {
		t.Errorf("after the prune only the locked one is left, which is no finding: %s", row)
	}
}

// git worktree prune drops what only git's record of a worktree has, so the
// doctor names that first, with what keeps it, and offers no prune as the fix
// until it is kept.
func TestSyncDoctorNamesWhatGoesWithAGoneWorktree(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		// lose leaves something only the record of the worktree dir has: a
		// commit, or else what the row says of it.
		lose     func(t *testing.T, main, dir string) (commit, says string)
		conflict bool // the index holds one too
	}{
		{"a commit on no branch, in two worktrees", func(t *testing.T, main, dir string) (string, string) {
			testkit.GitIn(t, dir, "commit", "-q", "--allow-empty", "-m", "on no branch")
			tip := testkit.GitOut(t, dir, "rev-parse", "HEAD")
			testkit.GitIn(t, main, "worktree", "add", "-q", "--detach", dir+"-2", tip)
			if err := os.RemoveAll(dir + "-2"); err != nil {
				t.Fatal(err)
			}
			// A tag of that name is what git would take the short id for.
			testkit.GitIn(t, main, "tag", tip[:12], "main")
			return tip, ""
		}, false},
		{"where a stopped rebase started", func(t *testing.T, main, dir string) (string, string) {
			testkit.WriteFile(t, dir, "x.txt", "ours\n")
			testkit.GitIn(t, dir, "add", "x.txt")
			testkit.GitIn(t, dir, "commit", "-q", "-m", "ours")
			tip := testkit.GitOut(t, dir, "rev-parse", "HEAD")
			testkit.WriteFile(t, main, "x.txt", "theirs\n")
			testkit.GitIn(t, main, "add", "x.txt")
			testkit.GitIn(t, main, "commit", "-q", "-m", "theirs")
			if _, err := git.Run(dir, "rebase", "main"); err == nil {
				t.Fatal("the rebase should stop")
			}
			return tip, ""
		}, true},
		{"a ref of the worktree's own", func(t *testing.T, _, dir string) (string, string) {
			testkit.GitIn(t, dir, "commit", "-q", "--allow-empty", "-m", "saved")
			tip := testkit.GitOut(t, dir, "rev-parse", "HEAD")
			testkit.GitIn(t, dir, "update-ref", "refs/worktree/saved", tip)
			testkit.GitIn(t, dir, "checkout", "-q", "HEAD~1")
			return tip, ""
		}, false},
		{"what a bisect marked", func(t *testing.T, _, dir string) (string, string) {
			testkit.GitIn(t, dir, "commit", "-q", "--allow-empty", "-m", "bad")
			tip := testkit.GitOut(t, dir, "rev-parse", "HEAD")
			testkit.GitIn(t, dir, "bisect", "start", "HEAD", "HEAD~1")
			testkit.GitIn(t, dir, "checkout", "-q", "--detach", "HEAD~1")
			return tip, ""
		}, false},
		{"what a stopped merge stashed", func(t *testing.T, _, dir string) (string, string) {
			testkit.WriteFile(t, dir, "v.txt", "edited\n")
			testkit.GitIn(t, dir, "add", "v.txt")
			stash := testkit.GitOut(t, dir, "stash", "create")
			testkit.GitIn(t, dir, "reset", "-q", "--hard")
			testkit.WriteFile(t, testkit.GitOut(t, dir, "rev-parse", "--absolute-git-dir"), "MERGE_AUTOSTASH", stash+"\n")
			return stash, ""
		}, false},
		{"what was staged", func(t *testing.T, _, dir string) (string, string) {
			testkit.WriteFile(t, dir, "new.txt", "new\n")
			testkit.GitIn(t, dir, "add", "new.txt")
			return "", "what was staged in " + dir + " is only there: git --git-dir=" + testkit.GitOut(t, dir, "rev-parse", "--absolute-git-dir") + " diff --cached shows it"
		}, false},
		{"a submodule's repository", func(t *testing.T, _, dir string) (string, string) {
			modules := filepath.Join(testkit.GitOut(t, dir, "rev-parse", "--absolute-git-dir"), "modules")
			if err := os.MkdirAll(modules, 0o755); err != nil {
				t.Fatal(err)
			}
			return "", "look for unpushed submodule commits in " + modules
		}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := doctorFixture(t, true)
			main := ctx.Repo.MainRoot
			parent, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			dir := filepath.Join(parent, "gone")
			testkit.GitIn(t, main, "worktree", "add", "-q", "--detach", dir)
			commit, says := tc.lose(t, main, dir)
			if err := os.RemoveAll(dir); err != nil {
				t.Fatal(err)
			}
			// A folder made again is no worktree, and a prune takes its record too.
			if err := os.Mkdir(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			if commit != "" {
				says = "no branch has the commit " + commit[:12] + ": git branch kept-" + commit[:12] + " " + commit + " keeps it"
			}
			row, rec := goneRow(t, ctx)
			if strings.Count(row, says) != 1 || !strings.Contains(row, "; after that, git worktree prune") || rec.Status != kit.CheckWarn || rec.Fix != nil {
				t.Fatalf("want %q once and no fix: %s\n%+v", says, row, rec)
			}
			if commit == "" {
				return
			}
			testkit.GitIn(t, main, "branch", "kept-"+commit[:12], commit)
			row, rec = goneRow(t, ctx)
			if strings.Contains(row, "no branch has") {
				t.Errorf("the commit is kept, and still named: %s", row)
			}
			if tc.conflict {
				if !strings.Contains(row, "what was staged") || rec.Fix != nil {
					t.Errorf("the conflict is still in the index: %s", row)
				}
			} else if jsonout.Deref(rec.Fix) != "git worktree prune" {
				t.Errorf("with the commit kept, the prune is the fix: %s", row)
			}
		})
	}
}

func TestSyncDoctorReportsAWorktreeWaitingOnAPerson(t *testing.T) {
	t.Parallel()
	ctx := doctorFixture(t, true)
	var buf bytes.Buffer
	bump, err := provision.New(ctx, "feat/bump", provision.NewOptions{NoSetup: true}, &buf)
	if err != nil {
		t.Fatal(err)
	}
	gitDir, err := wtsync.GitDir(bump)
	if err != nil {
		t.Fatal(err)
	}
	if err := wtsync.WriteState(gitDir, wtsync.State{Format: wtsync.StateFormat, Branch: "feat_wt/bump", Work: "bump"}); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := SyncDoctor(ctx, DoctorOptions{}, &out); err != nil {
		t.Fatalf("a worktree waiting on a person does not block a run elsewhere: %v\n%s", err, out.String())
	}
	var plan string
	for _, row := range DoctorRows(t, out.String()) {
		if strings.HasPrefix(row, "plan ") {
			plan = row
		}
	}
	// A sidecar with no rebase in progress, no old tip and no onto is a
	// handover nothing can certify as finished: the branch reads as moved,
	// and the forced undo is named, as the row and the run's refusal do.
	if fields := strings.Fields(plan); len(fields) < 2 || fields[1] != "warn" || !strings.Contains(plan, "bump: "+wtsync.WayOut(wtsync.Way{Work: "bump", Path: bump, Plan: true, Moved: true})) {
		t.Fatalf("plan row %q:\n%s", plan, out.String())
	}
}
