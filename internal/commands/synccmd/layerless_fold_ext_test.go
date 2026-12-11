package synccmd_test

import (
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/anlindstrom/wt/internal/commands/synccmd"
	"github.com/anlindstrom/wt/internal/commands/synccmd/synccmdtest"
	"github.com/anlindstrom/wt/internal/commands/testkit"
	"github.com/anlindstrom/wt/internal/gittest"
	"github.com/anlindstrom/wt/internal/wtsync"
)

func layerlessRun(hook func()) synccmd.RunOptions {
	opts := synccmdtest.NoAgents()
	opts.Stack = &synccmd.StackOptions{Autosquash: true}
	opts.Hooks.BeforeRebase = hook
	return opts
}

// What the line was read with is read again under the lock.
func TestLayerlessFoldRefusesWhatChangedSinceTheLineWasRead(t *testing.T) {
	t.Parallel()
	skipShort(t)
	for name, c := range map[string]struct {
		change func(t *testing.T, l *synccmdtest.Layerless)
		why    string
	}{
		"a layer": {why: "layers or side branches changed", change: func(t *testing.T, l *synccmdtest.Layerless) {
			testkit.GitIn(t, l.Main, "branch", "new-layer", synccmdtest.LayerlessWork+"~8")
		}},
		"a side branch": {why: "layers or side branches changed", change: func(t *testing.T, l *synccmdtest.Layerless) {
			fork := testkit.GitOut(t, l.Main, "rev-parse", synccmdtest.LayerlessWork+"~8")
			testkit.GitIn(t, l.Main, "branch", "side", testkit.GitOut(t, l.Main, "commit-tree", fork+"^{tree}", "-p", fork, "-m", "feat: side"))
		}},
		"a marker": {why: "the line moved since it was read", change: func(t *testing.T, l *synccmdtest.Layerless) {
			testkit.GitIn(t, l.Path, "commit", "-q", "--no-verify", "--allow-empty", "-m", "move! feat: x")
		}},
		"behind its remote": {why: "changed since it was read", change: func(t *testing.T, l *synccmdtest.Layerless) {
			theirs := testkit.GitOut(t, l.Main, "commit-tree", synccmdtest.LayerlessWork+"^{tree}", "-p", synccmdtest.LayerlessWork, "-m", "feat: theirs")
			testkit.GitIn(t, l.Main, "update-ref", "refs/remotes/origin/"+synccmdtest.LayerlessWork, theirs)
		}},
		"diverged from its remote": {why: "changed since it was read", change: func(t *testing.T, l *synccmdtest.Layerless) {
			theirs := testkit.GitOut(t, l.Main, "commit-tree", "main^{tree}", "-p", synccmdtest.LayerlessWork+"~1", "-m", "feat: theirs")
			testkit.GitIn(t, l.Main, "update-ref", "refs/remotes/origin/"+synccmdtest.LayerlessWork, theirs)
		}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			l := synccmdtest.LayerlessLine(t, "", true)
			l.BareOrigin(t, true)
			_, human, err := synccmdtest.StackRun(t, l.Ctx, synccmdtest.LayerlessWork, layerlessRun(func() { c.change(t, l) }))
			if err == nil || !strings.Contains(human, c.why) {
				t.Fatalf("%v\n%s", err, human)
			}
			if refs := testkit.GitOut(t, l.Main, "for-each-ref", "refs/wt-sync/"); refs != "" {
				t.Errorf("a safety ref was written: %s", refs)
			}
		})
	}
}

// With --onto the layers are read from where the run read them, and the last
// of them going is seen.
func TestStackOntoRereadsFromTheSameBase(t *testing.T) {
	t.Parallel()
	skipShort(t)
	for name, deleted := range map[string]bool{"unchanged": false, "last layer gone": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			l := synccmdtest.LayerlessLine(t, "", false)
			// Trunk holds the line's first two commits; the layer is the
			// first, between --upstream and trunk.
			testkit.GitIn(t, l.Main, "branch", "low", synccmdtest.LayerlessWork+"~10")
			upstream := testkit.GitOut(t, l.Main, "rev-parse", synccmdtest.LayerlessWork+"~11")
			testkit.GitIn(t, l.Main, "merge", "-q", "--no-edit", synccmdtest.LayerlessWork+"~9")
			testkit.GitIn(t, l.Main, "fetch", "-q", "origin")
			gittest.Git(t, l.Main, "branch", "dest", "main")
			opts := layerlessRun(func() {
				if deleted {
					testkit.GitIn(t, l.Main, "branch", "-D", "low")
				}
			})
			opts.Onto, opts.Upstream, opts.Stack.Autosquash = "dest", upstream, false
			_, human, err := synccmdtest.StackRun(t, l.Ctx, synccmdtest.LayerlessWork, opts)
			if deleted != (err != nil) || deleted && !strings.Contains(human, "since it was read") {
				t.Fatalf("%v\n%s", err, human)
			}
		})
	}
}

// A side branch forked at a fixup's target is carried onto that commit as the
// fold rewrote it, with its own change alone.
func TestLayerlessFoldCarriesASideFork(t *testing.T) {
	t.Parallel()
	skipShort(t)
	l := synccmdtest.LayerlessLine(t, "", true)
	main := l.Main
	// "feat: retry", the second commit of the line.
	fork := testkit.GitOut(t, main, "rev-parse", synccmdtest.LayerlessWork+"~11")
	sideWT := l.Path + "_side"
	testkit.GitIn(t, main, "worktree", "add", "-q", "-b", "side", sideWT, fork)
	gittest.WriteFile(t, filepath.Join(sideWT, "side.txt"), "side\n")
	testkit.GitIn(t, sideWT, "add", "side.txt")
	testkit.GitIn(t, sideWT, "commit", "-q", "--no-verify", "-m", "feat: side")
	testkit.GitIn(t, main, "worktree", "remove", sideWT)
	if _, human, err := synccmdtest.StackRun(t, l.Ctx, synccmdtest.LayerlessWork, layerlessRun(nil)); err != nil {
		t.Fatalf("%v\n%s", err, human)
	}
	rewritten := testkit.GitOut(t, main, "rev-parse", synccmdtest.LayerlessWork+"~9")
	if got := testkit.GitOut(t, main, "log", "-1", "--format=%s", rewritten); got != "feat: retry" || rewritten == fork {
		t.Fatalf("the new line has %q %s where feat: retry should be", got, rewritten)
	}
	if got := testkit.GitOut(t, main, "rev-parse", "side~1"); got != rewritten {
		t.Errorf("side sits on %s, want %s", got, rewritten)
	}
	if got := testkit.GitOut(t, main, "diff", "--name-only", "side~1", "side"); got != "side.txt" {
		t.Errorf("side changes %q", got)
	}
}

// A pick a fixup emptied is named. Dropping it changes what the line holds
// unless a later commit drops the same, so only then does the tree guard pass.
func TestLayerlessFoldNamesAnEmptiedPick(t *testing.T) {
	t.Parallel()
	skipShort(t)
	for name, dropsAgain := range map[string]bool{"changes the tree": false, "keeps the tree": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			l := synccmdtest.LayerlessLine(t, "", false)
			l.Commit(t, "feat: x", "retry.txt", "r1\nr2\n")
			x := testkit.GitOut(t, l.Path, "rev-parse", "HEAD")
			l.Commit(t, "feat: drop r2", "retry.txt", "r1\n")
			l.Commit(t, "fixup! feat: retry", "retry.txt", "r1\nr2\n")
			if dropsAgain {
				l.Commit(t, "chore: drop r2 again", "retry.txt", "r1\n")
			}
			old := testkit.GitOut(t, l.Path, "rev-parse", "HEAD^{tree}")
			res, human, err := synccmdtest.StackRun(t, l.Ctx, synccmdtest.LayerlessWork, layerlessRun(nil))
			if (err == nil) != dropsAgain {
				t.Fatalf("%v\n%s", err, human)
			}
			var named []string
			for _, e := range synccmdtest.Participant(t, res, synccmdtest.LayerlessWork).Emptied {
				named = append(named, e.Commit)
			}
			if !slices.Contains(named, x) {
				t.Errorf("emptied %q lacks %s\n%s", named, x, human)
			}
			if got := testkit.GitOut(t, l.Path, "rev-parse", "HEAD^{tree}"); dropsAgain && got != old {
				t.Errorf("the tip's tree changed\n%s", human)
			}
			fold := synccmdtest.Participant(t, res, synccmdtest.LayerlessWork).Fold
			if !dropsAgain && (fold == nil || fold.Guard == nil || fold.Guard.Outcome != "failed") {
				t.Errorf("want the guard failed, fold %+v\n%s", fold, human)
			}
		})
	}
}

// trunkBehind puts a commit on origin's main that local main lacks, and
// returns local main.
func trunkBehind(t *testing.T, l *synccmdtest.Layerless) string {
	t.Helper()
	next := testkit.GitOut(t, l.Main, "commit-tree", "main^{tree}", "-p", "main", "-m", "feat: more trunk")
	testkit.GitIn(t, l.Main, "push", "-q", "origin", next+":refs/heads/main")
	return testkit.GitOut(t, l.Main, "rev-parse", "main")
}

// A refused fold of a line with no layer leaves local trunk where it was,
// with the run fetching.
func TestLayerlessFoldRefusedLeavesTrunk(t *testing.T) {
	t.Parallel()
	skipShort(t)
	for name, c := range map[string]struct {
		prepare func(t *testing.T, l *synccmdtest.Layerless)
		set     func(t *testing.T, l *synccmdtest.Layerless, o *synccmd.RunOptions)
		why     string
	}{
		"edit": {why: "no layer branch", set: func(_ *testing.T, _ *synccmdtest.Layerless, o *synccmd.RunOptions) {
			o.Stack = &synccmd.StackOptions{Edit: synccmdtest.LayerlessWork + "~3"}
		}},
		"an ambiguous fixup": {why: "names more than one commit", prepare: func(t *testing.T, l *synccmdtest.Layerless) {
			l.Commit(t, "feat: parse", "again.txt", "a\n")
			l.Commit(t, "fixup! feat: parse", "again.txt", "b\n")
		}},
		"a merge on the line": {why: "merge", prepare: func(t *testing.T, l *synccmdtest.Layerless) {
			addMerge(t, l)
		}},
		"the last layer leaving": {why: "nothing to fold", prepare: func(t *testing.T, l *synccmdtest.Layerless) {
			testkit.GitIn(t, l.Main, "branch", "low", synccmdtest.LayerlessWork+"~8")
		}, set: func(t *testing.T, l *synccmdtest.Layerless, o *synccmd.RunOptions) {
			o.Hooks.AfterExpect = func() { testkit.GitIn(t, l.Main, "branch", "-q", "-D", "low") }
		}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			l := synccmdtest.LayerlessLine(t, "", name != "the last layer leaving")
			if c.prepare != nil {
				c.prepare(t, l)
			}
			l.BareOrigin(t, true)
			was := trunkBehind(t, l)
			opts := layerlessRun(nil)
			opts.NoFetch = false
			if c.set != nil {
				c.set(t, l, &opts)
			}
			_, human, err := synccmdtest.StackRun(t, l.Ctx, synccmdtest.LayerlessWork, opts)
			if err == nil || !strings.Contains(err.Error()+human, c.why) {
				t.Fatalf("%v\n%s", err, human)
			}
			if got := testkit.GitOut(t, l.Main, "rev-parse", "main"); got != was {
				t.Errorf("a refused run moved local main\n%s", human)
			}
		})
	}
}

// A remote branch the run's fetch found gone, with its tracking ref left
// ahead, does not read as a change under the lock.
func TestLayerlessFoldWithTheRemoteBranchGone(t *testing.T) {
	t.Parallel()
	skipShort(t)
	l := synccmdtest.LayerlessLine(t, "", true)
	bare := l.BareOrigin(t, true)
	theirs := testkit.GitOut(t, l.Main, "commit-tree", synccmdtest.LayerlessWork+"^{tree}", "-p", synccmdtest.LayerlessWork, "-m", "feat: theirs")
	testkit.GitIn(t, l.Main, "update-ref", "refs/remotes/origin/"+synccmdtest.LayerlessWork, theirs)
	testkit.GitIn(t, bare, "update-ref", "-d", "refs/heads/"+synccmdtest.LayerlessWork)
	opts := layerlessRun(nil)
	opts.NoFetch = false
	if _, human, err := synccmdtest.StackRun(t, l.Ctx, synccmdtest.LayerlessWork, opts); err != nil {
		t.Fatalf("%v\n%s", err, human)
	}
}

// The stack's record is written only once the locked checks have passed.
func TestLayerlessFoldWritesNoRecordBeforeTheLockedChecks(t *testing.T) {
	t.Parallel()
	skipShort(t)
	l := synccmdtest.LayerlessLine(t, "", true)
	var records []string
	_, human, err := synccmdtest.StackRun(t, l.Ctx, synccmdtest.LayerlessWork, layerlessRun(func() {
		records, _ = filepath.Glob(filepath.Join(l.Main, ".git", "wt-sync-stack", "*"))
	}))
	if err != nil || len(records) != 0 {
		t.Errorf("records before the checks %q: %v\n%s", records, err, human)
	}
}

// An own remote that cannot be read again refuses the fold.
func TestLayerlessFoldRefusesAnUnreadableRemote(t *testing.T) {
	// In its own process: it replaces the re-read.
	if gittest.OwnProcess(t) {
		return
	}
	skipShort(t)
	l := synccmdtest.LayerlessLine(t, "", true)
	old := testkit.GitOut(t, l.Path, "rev-parse", "HEAD")
	defer synccmd.SetRereadOwn(func(*wtsync.Own) (*wtsync.Own, error) { return nil, errors.New("no refs today") })()
	_, human, err := synccmdtest.StackRun(t, l.Ctx, synccmdtest.LayerlessWork, layerlessRun(nil))
	if got := testkit.GitOut(t, l.Path, "rev-parse", "HEAD"); err == nil || got != old || !strings.Contains(human, "could not be read again: no refs today") {
		t.Errorf("%v\n%s", err, human)
	}
}

// addMerge puts a merge commit on the line.
func addMerge(t *testing.T, l *synccmdtest.Layerless) {
	t.Helper()
	side := testkit.GitOut(t, l.Main, "commit-tree", "HEAD^{tree}", "-p", synccmdtest.LayerlessWork+"~3", "-m", "feat: side")
	testkit.GitIn(t, l.Path, "merge", "-q", "--no-ff", "--no-verify", "-s", "ours", "-m", "feat: merge", side)
}

// A comparison with the own remote that fails under the lock refuses the fold.
func TestLayerlessFoldRefusesAnUncomparableRemote(t *testing.T) {
	t.Parallel()
	skipShort(t)
	l := synccmdtest.LayerlessLine(t, "", true)
	l.BareOrigin(t, true)
	old := testkit.GitOut(t, l.Path, "rev-parse", "HEAD")
	_, human, err := synccmdtest.StackRun(t, l.Ctx, synccmdtest.LayerlessWork, layerlessRun(func() {
		blob := testkit.GitOut(t, l.Main, "rev-parse", "HEAD:.wt-sync.yaml")
		testkit.GitIn(t, l.Main, "update-ref", "refs/remotes/origin/"+synccmdtest.LayerlessWork, blob)
	}))
	if got := testkit.GitOut(t, l.Path, "rev-parse", "HEAD"); err == nil || got != old || !strings.Contains(human, "cannot compare") {
		t.Errorf("%v\n%s", err, human)
	}
}

// A layered fold syncs trunk once, before the layers it works on are read.
func TestLayeredFoldSyncsTrunkBeforeItsLayers(t *testing.T) {
	t.Parallel()
	skipShort(t)
	l := synccmdtest.LayerlessLine(t, "", false)
	l.Commit(t, "fixup! feat: filler 5", "f5.txt", "y\n")
	bare := l.BareOrigin(t, true)
	testkit.GitIn(t, l.Main, "branch", "low", synccmdtest.LayerlessWork+"~6")
	base := testkit.GitOut(t, l.Main, "rev-parse", synccmdtest.LayerlessWork+"~12")
	// Local main is on the line, and origin's is past it, off the line.
	mid := testkit.GitOut(t, l.Main, "rev-parse", synccmdtest.LayerlessWork+"~10")
	next := testkit.GitOut(t, l.Main, "commit-tree", mid+"^{tree}", "-p", mid, "-m", "feat: more trunk")
	testkit.GitIn(t, l.Main, "push", "-q", "--force", "origin", next+":refs/heads/main")
	testkit.GitIn(t, l.Main, "checkout", "-q", "--detach")
	testkit.GitIn(t, l.Main, "update-ref", "refs/heads/main", mid)
	testkit.GitIn(t, bare, "gc", "-q")
	opts := layerlessRun(nil)
	opts.NoFetch, opts.Onto, opts.Upstream = false, "origin/main", base
	res, human, err := synccmdtest.StackRun(t, l.Ctx, synccmdtest.LayerlessWork, opts)
	if err != nil || res.TrunkSync == nil || !res.TrunkSync.FastForwarded {
		t.Errorf("%v %+v\n%s", err, res.TrunkSync, human)
	}
}

// A declaration refusal of a layered fold reports the fast-forward it made.
func TestLayeredFoldRefusalReportsItsTrunkSync(t *testing.T) {
	t.Parallel()
	skipShort(t)
	l := synccmdtest.LayerlessLine(t, "defer:\n  - run: 'true'\n    fold: owner\n    paths: [parse.txt]\n", true)
	l.BareOrigin(t, true)
	testkit.GitIn(t, l.Main, "branch", "low", synccmdtest.LayerlessWork+"~8")
	testkit.GitIn(t, l.Main, "checkout", "-q", "--detach")
	was := trunkBehind(t, l)
	opts := layerlessRun(nil)
	opts.NoFetch = false
	res, human, err := synccmdtest.StackRun(t, l.Ctx, synccmdtest.LayerlessWork, opts)
	moved := testkit.GitOut(t, l.Main, "rev-parse", "main") != was
	if err == nil || !moved || res.TrunkSync == nil || !res.TrunkSync.FastForwarded {
		t.Errorf("moved %v, %v %+v\n%s", moved, err, res.TrunkSync, human)
	}
}
