package retire_test

import (
	"bytes"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/anlindstrom/wt/internal/agents"
	"github.com/anlindstrom/wt/internal/commands/kit"
	"github.com/anlindstrom/wt/internal/commands/provision/provisiontest"
	"github.com/anlindstrom/wt/internal/commands/retire"
	"github.com/anlindstrom/wt/internal/commands/retire/retiretest"
	"github.com/anlindstrom/wt/internal/commands/testkit"
	"github.com/anlindstrom/wt/internal/config"
	"github.com/anlindstrom/wt/internal/github"
	"github.com/anlindstrom/wt/internal/reposel"
)

const day = 24 * time.Hour

var reflogTime = regexp.MustCompile(`> [0-9]+ `)

// lastUsed makes the worktree at path one last used ago: its index and every
// entry of its HEAD's reflog are that old.
func lastUsed(t *testing.T, path string, ago time.Duration) {
	t.Helper()
	at, dir := time.Now().Add(-ago), testkit.GitDirFor(t, path)
	log := filepath.Join(dir, "logs", "HEAD")
	data, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	old := reflogTime.ReplaceAllString(string(data), "> "+strconv.FormatInt(at.Unix(), 10)+" ")
	testkit.MustWrite(t, log, old)
	if err := os.Chtimes(filepath.Join(dir, "index"), at, at); err != nil {
		t.Fatal(err)
	}
}

// mergedAndUsed is a merged worktree for work, last used ago.
func mergedAndUsed(t *testing.T, ctx *kit.Context, work string, ago time.Duration) string {
	t.Helper()
	path := provisiontest.MergedWorktree(t, ctx, work)
	lastUsed(t, path, ago)
	return path
}

// idleFor is a sweep of the worktrees idle for that long, with nobody about.
func idleFor(age time.Duration) retire.SweepOptions {
	return retire.SweepOptions{NoFetch: true, IdleFor: age, Agents: []agents.Agent{}, PRs: map[string]github.PR{}}
}

func TestSweepKeepsAWorktreeUsedLately(t *testing.T) {
	t.Parallel()
	ctx, _, _ := testkit.SweepRepo(t)
	fresh, old := mergedAndUsed(t, ctx, "feat/fresh", 3*time.Hour), mergedAndUsed(t, ctx, "feat/old", 25*time.Hour)
	opts := idleFor(day)

	opts.DryRun = true
	var look bytes.Buffer
	if err := retire.Sweep(ctx, opts, &look); err != nil || !testkit.Exists(old) {
		t.Fatalf("%v\n%s", err, look.String())
	}
	opts.DryRun, opts.Yes = false, true
	var run bytes.Buffer
	if err := retire.Sweep(ctx, opts, &run); err != nil {
		t.Fatalf("%v\n%s", err, run.String())
	}
	if !testkit.Exists(fresh) || testkit.Exists(old) {
		t.Errorf("want the one used lately kept, and the other gone:\n%s", run.String())
	}
	for _, out := range []string{look.String(), run.String()} {
		if want := "used 3h ago, 21h left of --idle-for 24h; wt remove fresh"; !strings.Contains(out, want) {
			t.Errorf("want %q in:\n%s", want, out)
		}
	}

	if err := retire.Sweep(ctx, retire.SweepOptions{NoFetch: true, Yes: true, Agents: []agents.Agent{}, PRs: map[string]github.PR{}}, &run); err != nil || testkit.Exists(fresh) {
		t.Errorf("without the flag it goes: %v\n%s", err, run.String())
	}
}

// Each trace on its own is a use: a commit or checkout, which HEAD's reflog
// has, and the index.
func TestSweepTakesTheNewestTraceAsTheLastUse(t *testing.T) {
	t.Parallel()
	for name, use := range map[string]func(t *testing.T, path string){
		"a checkout there": func(t *testing.T, path string) {
			index := filepath.Join(testkit.GitDirFor(t, path), "index")
			before, err := os.Stat(index)
			if err != nil {
				t.Fatal(err)
			}
			branch := testkit.GitOut(t, path, "symbolic-ref", "--short", "HEAD")
			testkit.GitIn(t, path, "checkout", "-q", "--detach")
			testkit.GitIn(t, path, "checkout", "-q", branch)
			if err := os.Chtimes(index, before.ModTime(), before.ModTime()); err != nil {
				t.Fatal(err)
			}
		},
		"the index": func(t *testing.T, path string) {
			now := time.Now()
			if err := os.Chtimes(filepath.Join(testkit.GitDirFor(t, path), "index"), now, now); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx, _, _ := testkit.SweepRepo(t)
			use(t, mergedAndUsed(t, ctx, "feat/one", 9*day))
			p, err := retiretest.SweepPlanJSON(t, ctx, idleFor(day))
			if it := planItem(t, p, "feat_wt/one"); err != nil || !slices.Equal(it.Kept, []string{retire.KeptRecentlyUsed}) {
				t.Errorf("%v %+v", err, it)
			}
		})
	}
}

// wt's own looks leave no trace: a sweep every day must not keep a worktree
// for ever.
func TestSweepsAreNoUse(t *testing.T) {
	t.Parallel()
	ctx, _, _ := testkit.SweepRepo(t)
	path := provisiontest.MergedWorktree(t, ctx, "feat/one")
	testkit.MustWrite(t, filepath.Join(path, "a.txt"), "a\n")
	testkit.GitIn(t, path, "add", "a.txt")
	testkit.GitIn(t, path, "commit", "-q", "-m", "a")
	testkit.LandOnMain(t, ctx.Repo.MainRoot, "feat_wt/one")
	// A file touched since is what makes a plain git status write the index.
	now := time.Now()
	if err := os.Chtimes(filepath.Join(path, "a.txt"), now, now); err != nil {
		t.Fatal(err)
	}
	lastUsed(t, path, 2*day)
	for range 2 {
		p, err := retiretest.SweepPlanJSON(t, ctx, idleFor(day))
		if it := planItem(t, p, "feat_wt/one"); err != nil || it.Category != retire.SweepRemove {
			t.Fatalf("%v %+v", err, it)
		}
	}
}

// gc expires a reflog in time; the commit checked out then says when.
func TestSweepReadsTheLastCommitWhereTheReflogIsGone(t *testing.T) {
	t.Parallel()
	ctx, _, _ := testkit.SweepRepo(t)
	path := mergedAndUsed(t, ctx, "feat/one", 9*day)
	testkit.MustWrite(t, filepath.Join(testkit.GitDirFor(t, path), "logs", "HEAD"), "")
	p, err := retiretest.SweepPlanJSON(t, ctx, idleFor(day))
	if it := planItem(t, p, "feat_wt/one"); err != nil || !slices.Equal(it.Kept, []string{retire.KeptRecentlyUsed}) {
		t.Errorf("want the commit made just now to keep it: %v %+v", err, it)
	}
}

// The plan's --json says when each was last used and for how long it has to be
// idle; its token stands while time passes, and falls with a use or another age.
func TestSweepPlanJSONOfIdleWorktrees(t *testing.T) {
	t.Parallel()
	ctx, _, _ := testkit.SweepRepo(t)
	fresh := mergedAndUsed(t, ctx, "feat/fresh", 3*time.Hour)
	mergedAndUsed(t, ctx, "feat/old", 9*day)
	p, err := retiretest.SweepPlanJSON(t, ctx, idleFor(day))
	if err != nil || p.Token == nil || p.IdleForSeconds == nil || *p.IdleForSeconds != 86400 {
		t.Fatalf("%v %+v", err, p)
	}
	it := planItem(t, p, "feat_wt/fresh")
	if it.Category != retire.SweepInUse || !slices.Equal(it.Kept, []string{retire.KeptRecentlyUsed}) || it.LastUsedAt == nil {
		t.Fatalf("%+v", it)
	}
	if at, err := time.Parse(time.RFC3339, *it.LastUsedAt); err != nil || time.Since(at).Round(time.Hour) != 3*time.Hour {
		t.Errorf("lastUsedAt = %s, %v", *it.LastUsedAt, err)
	}
	if other, _ := retiretest.SweepPlanJSON(t, ctx, idleFor(25*time.Hour)); *other.Token == *p.Token {
		t.Error("the token does not cover the age")
	}
	if plain, _ := retiretest.SweepPlanJSON(t, ctx, idleFor(0)); plain.IdleForSeconds != nil || planItem(t, plain, "feat_wt/fresh").LastUsedAt != nil {
		t.Errorf("without the flag nothing is read: %+v", plain)
	}
	lastUsed(t, fresh, time.Hour)
	opts := idleFor(day)
	opts.Expect = *p.Token
	if _, _, err := retiretest.SweepJSON(t, ctx, opts); err == nil || !strings.Contains(err.Error(), "changed since it was read") {
		t.Errorf("want a use to change the plan, got %v", err)
	}
	next, _ := retiretest.SweepPlanJSON(t, ctx, idleFor(day))
	opts.Expect = *next.Token
	if r, human, err := retiretest.SweepJSON(t, ctx, opts); err != nil || !testkit.Exists(fresh) ||
		retiretest.ResultItem(t, r, "feat_wt/old").Result != retire.SweepRemoved {
		t.Errorf("%v\n%s", err, human)
	}
}

// Time that goes back in a reflog, as a commit made with a date of its own
// leaves it, does not hide a use before it.
func TestSweepTakesTheNewestEntryOfAReflogOutOfOrder(t *testing.T) {
	t.Parallel()
	ctx, _, _ := testkit.SweepRepo(t)
	path := mergedAndUsed(t, ctx, "feat/one", 9*day)
	log := filepath.Join(testkit.GitDirFor(t, path), "logs", "HEAD")
	data, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.SplitAfter(strings.TrimSpace(string(data))+"\n", "\n")
	last := lines[len(lines)-2]
	recent := reflogTime.ReplaceAllString(last, "> "+strconv.FormatInt(time.Now().Add(-time.Hour).Unix(), 10)+" ")
	testkit.MustWrite(t, log, string(data)+recent+last)
	p, err := retiretest.SweepPlanJSON(t, ctx, idleFor(day))
	if it := planItem(t, p, "feat_wt/one"); err != nil || !slices.Equal(it.Kept, []string{retire.KeptRecentlyUsed}) {
		t.Errorf("%v %+v", err, it)
	}
}

// A branch switched at the same commit before the last look is another branch.
func TestSweepKeepsAWorktreeSwitchedToAnotherBranch(t *testing.T) {
	t.Parallel()
	ctx, _, _ := testkit.SweepRepo(t)
	path := provisiontest.MergedWorktree(t, ctx, "feat/one")
	opts, n := idleFor(0), 0
	opts.Yes = true
	opts.Relist = func() ([]agents.Agent, error) {
		if n++; n == 2 {
			testkit.GitIn(t, path, "checkout", "-q", "-b", "elsewhere")
		}
		return nil, nil
	}
	var out bytes.Buffer
	if err := retire.Sweep(ctx, opts, &out); err == nil || !testkit.Exists(path) || !strings.Contains(out.String(), "it is on elsewhere now") {
		t.Errorf("%v\n%s", err, out.String())
	}
}

// Another worktree at the path, on the same branch and commit, is not the one
// the plan read, whenever it came there.
func TestSweepKeepsAWorktreePutInThePlaceOfThePlanned(t *testing.T) {
	t.Parallel()
	swaps := map[string]func(t *testing.T, main, path string){
		"moved there": func(t *testing.T, main, path string) {
			other := filepath.Join(filepath.Dir(path), "other")
			testkit.GitIn(t, main, "worktree", "remove", path)
			testkit.GitIn(t, main, "worktree", "add", "-q", other, "feat_wt/one")
			testkit.GitIn(t, main, "worktree", "move", other, path)
		},
		// git gives it the admin dir's name again.
		"made there": func(t *testing.T, main, path string) {
			testkit.GitIn(t, main, "worktree", "remove", path)
			testkit.GitIn(t, main, "worktree", "add", "-q", path, "feat_wt/one")
		},
	}
	// The listings: the fresh plan's, the processes' and the last look's.
	for when, listing := range map[string]int{"at the question": 0, "before the processes": 2, "at the last listing": 3} {
		for how, swap := range swaps {
			t.Run(how+" "+when, func(t *testing.T) {
				t.Parallel()
				ctx, main, _ := testkit.SweepRepo(t)
				path := provisiontest.MergedWorktree(t, ctx, "feat/one")
				opts, n := idleFor(0), 0
				opts.Confirm = func(retire.SweepPlan) bool {
					if listing == 0 {
						swap(t, main, path)
					}
					return true
				}
				opts.Relist = func() ([]agents.Agent, error) {
					if n++; n == listing {
						swap(t, main, path)
					}
					return nil, nil
				}
				var out bytes.Buffer
				if err := retire.Sweep(ctx, opts, &out); err == nil || !testkit.Exists(path) || !strings.Contains(out.String(), "another worktree is there now") {
					t.Errorf("%v\n%s", err, out.String())
				}
			})
		}
	}
}

// What another terminal does while the last look reads the files, which takes
// a while in a large checkout, keeps the worktree.
func TestSweepSeesWhatHappensDuringTheLastScan(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		age  time.Duration
		does string
	}{
		"another branch at the same commit":  {0, "git checkout -q -b elsewhere"},
		"a use that leaves HEAD where it is": {day, "git reset -q --soft HEAD"},
		"something staged and unstaged":      {day, "touch .git-index-probe; git add .git-index-probe; git rm -q -f .git-index-probe"},
		"a T3 Code thread that sets it up":   {0, "echo t-9 >> \"$(git rev-parse --absolute-git-dir)/wt-t3-threads\""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx, main, _ := testkit.SweepRepo(t)
			path := provisiontest.MergedWorktree(t, ctx, "feat/one")
			testkit.MustWrite(t, filepath.Join(path, ".gitattributes"), "a.txt filter=meanwhile\n")
			testkit.MustWrite(t, filepath.Join(path, "a.txt"), "a\n")
			// git status runs the filter on a file touched since: only once
			// armed does it do what the other terminal does.
			armed := filepath.Join(t.TempDir(), "armed")
			testkit.GitIn(t, main, "config", "filter.meanwhile.clean",
				"if rm '"+armed+"' 2>/dev/null; then (cd '"+path+"' && "+c.does+" </dev/null >/dev/null 2>&1); fi; cat")
			testkit.GitIn(t, path, "add", ".")
			testkit.GitIn(t, path, "commit", "-q", "-m", "a")
			testkit.LandOnMain(t, main, "feat_wt/one")
			lastUsed(t, path, 9*day)
			old := time.Now().Add(-8 * day)
			if err := os.Chtimes(filepath.Join(path, "a.txt"), old, old); err != nil {
				t.Fatal(err)
			}
			opts, n := idleFor(c.age), 0
			opts.Yes = true
			opts.Relist = func() ([]agents.Agent, error) {
				if n++; n == 3 { // the last look's listing, right before its scan
					testkit.MustWrite(t, armed, "")
				}
				return nil, nil
			}
			var out bytes.Buffer
			err := retire.Sweep(ctx, opts, &out)
			if testkit.Exists(armed) {
				t.Fatal("nothing happened during the scan")
			}
			if err == nil || !testkit.Exists(path) || !strings.Contains(out.String(), "somebody used it meanwhile") {
				t.Errorf("%v\n%s", err, out.String())
			}
		})
	}
}

// A worktree used between any two looks of the sweep is kept at the next.
func TestSweepKeepsAWorktreeUsedMeanwhile(t *testing.T) {
	t.Parallel()
	// The sessions are listed again for the fresh plan, for the first
	// worktree's processes and last look, for the second's re-read, and for
	// its processes and last look.
	for listing, wantOne := range map[int]bool{1: true, 3: true, 4: false, 6: false} {
		t.Run(strconv.Itoa(listing), func(t *testing.T) {
			t.Parallel()
			ctx, _, _ := testkit.SweepRepo(t)
			one, two := mergedAndUsed(t, ctx, "feat/one", 9*day), mergedAndUsed(t, ctx, "feat/two", 9*day)
			opts, n := idleFor(day), 0
			opts.Yes = true
			opts.Relist = func() ([]agents.Agent, error) {
				if n++; n == listing {
					for _, path := range []string{one, two} {
						if testkit.Exists(path) {
							lastUsed(t, path, time.Minute)
						}
					}
				}
				return nil, nil
			}
			var out bytes.Buffer
			err := retire.Sweep(ctx, opts, &out)
			if err == nil || testkit.Exists(one) != wantOne || !testkit.Exists(two) || !strings.Contains(out.String(), "used 1m ago") {
				t.Errorf("%v\n%s", err, out.String())
			}
		})
	}
}

// Time adds to what else holds a worktree, and does not hide it.
func TestSweepNamesTheUseBesideTheRest(t *testing.T) {
	t.Parallel()
	ctx, _, _ := testkit.SweepRepo(t)
	dirty := mergedAndUsed(t, ctx, "feat/dirty", time.Hour)
	testkit.MustWrite(t, filepath.Join(dirty, "scratch.txt"), "not yet\n")
	p, err := retiretest.SweepPlanJSON(t, ctx, idleFor(day))
	it := planItem(t, p, "feat_wt/dirty")
	if err != nil || !slices.Equal(it.Kept, []string{retire.KeptDirty, retire.KeptRecentlyUsed}) || !strings.Contains(it.Reason, "commit or discard") {
		t.Errorf("%v %+v", err, it)
	}
}

func TestSweepAllKeepsWorktreesUsedLately(t *testing.T) {
	t.Parallel()
	ctxA, _, _ := testkit.SweepRepo(t)
	ctxB, _, _ := testkit.SweepRepo(t)
	fresh, old := mergedAndUsed(t, ctxA, "feat/fresh", time.Hour), mergedAndUsed(t, ctxB, "feat/old", 9*day)
	u := &config.User{Profiles: []config.Profile{{Name: "p", Repos: []string{ctxA.Repo.MainRoot, ctxB.Repo.MainRoot}}}}
	opts := retire.SweepAllOptions{SweepOptions: idleFor(day)}
	opts.Yes = true
	var out bytes.Buffer
	if err := retire.SweepAll(u, reposel.Selection{Profiles: []string{"p"}}, opts, &out); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if !testkit.Exists(fresh) || testkit.Exists(old) || !strings.Contains(out.String(), "left of --idle-for 24h") {
		t.Errorf("want the one used lately kept, and the other gone:\n%s", out.String())
	}
}
