package synccmd_test

import (
	"bytes"
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/anlindstrom/wt/internal/agents"
	"github.com/anlindstrom/wt/internal/commands/synccmd"
	"github.com/anlindstrom/wt/internal/commands/synccmd/synccmdtest"
	"github.com/anlindstrom/wt/internal/commands/syncfix"
	"github.com/anlindstrom/wt/internal/commands/syncrun"
	"github.com/anlindstrom/wt/internal/commands/testkit"
	"github.com/anlindstrom/wt/internal/gittest"
	"github.com/anlindstrom/wt/internal/wtsync"
)

const (
	newLayer = "tmp/layer/d"
	newDest  = "feat_wt/d"
	// recordIt is the command a layer left out for want of a destination
	// is given.
	recordIt = "wt sync push-to --branch 'tmp/layer/d' <remote>/<name>"
)

// newLayerLine is a mapped line whose own branch is on origin, with a layer on
// top that origin has no branch for.
type newLayerLine struct {
	*mappedLine
	main, path, hooks string
	// epoch numbers the runs, which each need their own.
	epoch int64
}

func newNewLayerLine(t *testing.T) *newLayerLine {
	t.Helper()
	m := newMappedLine(t)
	l := &newLayerLine{mappedLine: m, main: m.ctx.Repo.MainRoot, hooks: filepath.Join(t.TempDir(), "pushes.log")}
	l.path = strings.TrimSpace(testkit.GitOut(t, l.main, "for-each-ref", "--format=%(worktreepath)", "refs/heads/"+mappedTop))
	testkit.WriteFile(t, l.path, "d.txt", "d\n")
	testkit.GitIn(t, l.path, "add", "-A")
	testkit.GitIn(t, l.path, "commit", "-q", "--no-verify", "-m", "feat(d): add d")
	testkit.GitIn(t, l.main, "branch", newLayer, mappedTop)
	testkit.GitIn(t, l.main, "push", "-q", "origin", "refs/heads/"+mappedTop+":refs/heads/"+mappedTop)
	gittest.WriteExecutable(t, filepath.Join(m.bare, "hooks", "pre-receive"), "#!/bin/sh\necho push >> '"+l.hooks+"'\n")
	return l
}

func (l *newLayerLine) record(t *testing.T) {
	t.Helper()
	testkit.GitIn(t, l.main, "config", "branch."+newLayer+".wtPushTo", "origin "+newDest)
}

func (l *newLayerLine) run(t *testing.T, mode syncrun.PushMode) (syncrun.RunResult, string) {
	t.Helper()
	l.epoch++
	opts := synccmdtest.At(synccmdtest.NoAgents(), l.epoch*1000)
	opts.Push = mode
	opts.Stack = &synccmd.StackOptions{Layers: []string{"tmp/layer/*"}}
	res, human, err := synccmdtest.StackRun(t, l.ctx, mappedTop, opts)
	if err != nil {
		t.Fatalf("run: %v\n%s", err, human)
	}
	return res, human
}

func (l *newLayerLine) push(t *testing.T, dryRun bool) (string, error) {
	t.Helper()
	var human bytes.Buffer
	opts := syncfix.PushLaterOptions{DryRun: dryRun}
	opts.Push = syncrun.PushAlways
	err := syncfix.SyncPushLater(l.ctx, mappedTop, opts, &human)
	return human.String(), err
}

func (l *newLayerLine) tip(t *testing.T, branch string) string {
	t.Helper()
	return testkit.GitOut(t, l.main, "rev-parse", "refs/heads/"+branch)
}

func (l *newLayerLine) created(t *testing.T) bool {
	t.Helper()
	return testkit.GitOut(t, l.bare, "for-each-ref", "refs/heads/"+newDest) != ""
}

// createPush is the dry run's line for the creation of the new layer.
func (l *newLayerLine) createPush(t *testing.T) string {
	t.Helper()
	return "would push " + newLayer + "  origin/" + newDest + " (recorded)  new on origin → " + l.tip(t, newLayer)[:7]
}

func (l *newLayerLine) wantAllAtTips(t *testing.T, human string) {
	t.Helper()
	for branch, remote := range map[string]string{"tmp/layer/a": "feat_wt/a", "tmp/layer/b": "feat_wt/b",
		"tmp/layer/c": "feat_wt/c", newLayer: newDest, mappedTop: mappedTop} {
		if got, want := refIn(t, l.bare, remote), l.tip(t, branch); got != want {
			t.Errorf("origin/%s is at %s, want %s's tip %s\n%s", remote, got, branch, want, human)
		}
	}
}

// wt#269: a new layer with a recorded destination is created in the line's one
// atomic push, over a lease that says it must not exist, as the dry run and the
// command the run printed for it say.
func TestStackPushCreatesANewLayerWithARecordedDestination(t *testing.T) {
	t.Parallel()
	skipShort(t)
	l := newNewLayerLine(t)
	l.record(t)
	res, human := l.run(t, syncrun.PushNever)
	want := []string{"git", "-C", l.main, "push", "--force-with-lease=refs/heads/" + newDest + ":", "-u", "origin",
		"refs/heads/" + newLayer + ":refs/heads/" + newDest}
	var printed []string
	for _, s := range synccmdtest.Participant(t, res, mappedTop).Stack.Layers {
		if s.Branch == newLayer {
			printed = s.PushCommand
		}
	}
	if !slices.Equal(printed, want) {
		t.Errorf("push command %q, want %q\n%s", printed, want, human)
	}
	dry, err := l.push(t, true)
	if err != nil || !strings.Contains(dry, l.createPush(t)) || l.created(t) {
		t.Fatalf("--dry-run: err %v, want %q and nothing created\n%s", err, l.createPush(t), dry)
	}
	before := pushCount(t, l.hooks)
	human, err = l.push(t, false)
	if err != nil {
		t.Fatalf("push: %v\n%s", err, human)
	}
	l.wantAllAtTips(t, human)
	if n := pushCount(t, l.hooks) - before; n != 1 {
		t.Errorf("%d pushes, want one atomic push\n%s", n, human)
	}
	// Its remote branch deleted since is gone, not new.
	if got := testkit.GitOut(t, l.main, "rev-parse", "--abbrev-ref", newLayer+"@{upstream}"); got != "origin/"+newDest {
		t.Errorf("upstream %q, want origin/%s", got, newDest)
	}
}

// The destination of a new layer appears on the remote after the run read it:
// the empty lease refuses the remote's whole push.
func TestStackPushRefusesWhenTheNewLayersDestinationAppeared(t *testing.T) {
	t.Parallel()
	skipShort(t)
	l := newNewLayerLine(t)
	l.record(t)
	l.run(t, syncrun.PushNever)
	// An ancestor of the tip, so only the lease stands in the way.
	testkit.GitIn(t, l.bare, "update-ref", "refs/heads/"+newDest, refIn(t, l.bare, "main"))
	before := bareRefs(t, l.bare)
	human, err := l.push(t, false)
	if err == nil || !strings.Contains(human, newLayer+" moved under its lease") {
		t.Errorf("err %v, want the push refused over %s\n%s", err, newLayer, human)
	}
	if got := bareRefs(t, l.bare); got != before {
		t.Errorf("origin changed:\n%s\nwas\n%s", got, before)
	}
}

// wt#269: a new layer with nothing recorded is left out, and the run and the
// later push both name the command that records a destination. Once it is
// recorded the same push creates the layer, though it has sent all else.
func TestPushLaterCreatesALayerRecordedAfterItWasLeftOut(t *testing.T) {
	t.Parallel()
	skipShort(t)
	for name, older := range map[string]bool{"": false, "a record that did not keep what the layer stood as": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			l := newNewLayerLine(t)
			_, human := l.run(t, syncrun.PushNever)
			if !strings.Contains(human, recordIt) {
				t.Errorf("the run does not say %q\n%s", recordIt, human)
			}
			if older {
				forgetWhatLeftLayersStoodAs(t, l.main)
			}
			for _, again := range []string{"the push", "a push again"} {
				human, err := l.push(t, false)
				if err != nil || !strings.Contains(human, recordIt) || l.created(t) {
					t.Fatalf("%s: err %v, want %s left out with %q\n%s", again, err, newLayer, recordIt, human)
				}
			}
			if got, want := refIn(t, l.bare, mappedTop), l.tip(t, mappedTop); got != want {
				t.Fatalf("the line was not pushed: %s, want %s", got, want)
			}
			// A layer worked on since it was sent does not hold the new one
			// back: the record owes only the creation.
			testkit.GitIn(t, l.main, "branch", "-f", "tmp/layer/a", "main")
			l.record(t)
			dry, err := l.push(t, true)
			if err != nil || !strings.Contains(dry, l.createPush(t)) || strings.Contains(dry, newLayer+" left out") || l.created(t) {
				t.Fatalf("--dry-run: err %v, want %q\n%s", err, l.createPush(t), dry)
			}
			human, err = l.push(t, false)
			if err != nil {
				t.Fatalf("push: %v\n%s", err, human)
			}
			if got, want := refIn(t, l.bare, newDest), l.tip(t, newLayer); got != want {
				t.Errorf("origin/%s is at %s, want %s\n%s", newDest, got, want, human)
			}
			if _, kept, _ := wtsync.ReadPushRecord(l.main, mappedTop); kept {
				t.Errorf("the record stayed after everything was sent\n%s", human)
			}
		})
	}
}

// forgetWhatLeftLayersStoodAs takes "own" out of the line's push record, as a
// record written before the field was kept has none.
func forgetWhatLeftLayersStoodAs(t *testing.T, main string) {
	t.Helper()
	path := filepath.Join(main, ".git", "wt-sync-push", url.PathEscape(mappedTop)+".json")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, regexp.MustCompile(`(?m),\s*"own": "[^"]*"`).ReplaceAll(raw, nil), 0o644); err != nil { //nolint:gosec // the test's own repository
		t.Fatal(err)
	}
}

// A layer left out is created later only while it is where the run left it and
// its destination was never there.
func TestPushLaterDoesNotCreateALayerItCannotStandBehind(t *testing.T) {
	t.Parallel()
	skipShort(t)
	for name, c := range map[string]struct {
		before, after func(t *testing.T, l *newLayerLine)
		want          string
		kept          bool
	}{
		"moved since the run": {after: func(t *testing.T, l *newLayerLine) {
			testkit.GitIn(t, l.main, "branch", "-f", newLayer, "main")
			l.record(t)
		}, want: "the run left it at", kept: true},
		"a destination that is there": {after: func(t *testing.T, l *newLayerLine) {
			testkit.GitIn(t, l.main, "push", "-q", "origin", "refs/heads/main:refs/heads/"+newDest)
			l.record(t)
		}, want: "origin/" + newDest, kept: true},
		"a remote branch that was deleted": {before: func(t *testing.T, l *newLayerLine) {
			l.record(t)
			testkit.GitIn(t, l.main, "config", "branch."+newLayer+".remote", "origin")
			testkit.GitIn(t, l.main, "config", "branch."+newLayer+".merge", "refs/heads/"+newDest)
		}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			l := newNewLayerLine(t)
			if c.before != nil {
				c.before(t, l)
			}
			l.run(t, syncrun.PushNever)
			if c.after != nil {
				c.after(t, l)
			}
			was := testkit.GitOut(t, l.bare, "for-each-ref", "refs/heads/"+newDest)
			human, err := l.push(t, false)
			if err != nil || !strings.Contains(human, c.want) {
				t.Errorf("err %v, want %q\n%s", err, c.want, human)
			}
			if got := testkit.GitOut(t, l.bare, "for-each-ref", "refs/heads/"+newDest); got != was {
				t.Errorf("origin/%s changed: %q, was %q\n%s", newDest, got, was, human)
			}
			if got, want := refIn(t, l.bare, mappedTop), l.tip(t, mappedTop); got != want {
				t.Errorf("the line was not pushed: %s, want %s\n%s", got, want, human)
			}
			if _, kept, _ := wtsync.ReadPushRecord(l.main, mappedTop); kept != c.kept {
				t.Errorf("record kept %v, want %v\n%s", kept, c.kept, human)
			}
		})
	}
}

// A destination that appears while a run is stopped: the command the resume
// prints and the push it makes both keep the lease the run took, that the
// branch does not exist.
func TestResumePushesANewLayerOverTheLeaseTheRunTook(t *testing.T) {
	t.Parallel()
	skipShort(t)
	l := newNewLayerLine(t)
	l.record(t)
	l.trunkMoves(t, "d.txt", "trunk d\n")
	opts := synccmdtest.NoAgents()
	opts.Push = syncrun.PushNever
	opts.Stack = &synccmd.StackOptions{Layers: []string{"tmp/layer/*"}}
	if _, human, err := synccmdtest.StackRun(t, l.ctx, mappedTop, opts); err == nil || !strings.Contains(err.Error(), "needs you") {
		t.Fatalf("run: err %v, want a handover at d.txt\n%s", err, human)
	}
	testkit.GitIn(t, l.main, "push", "-q", "origin", "refs/heads/tmp/layer/c:refs/heads/"+newDest)
	testkit.WriteFile(t, l.path, "d.txt", "d\n")
	testkit.GitIn(t, l.path, "add", "d.txt")
	var out, human bytes.Buffer
	ropts := yesFlag()
	ropts.Journal = syncrun.NewSyncRunJournal(&out, "sync resume")
	ropts.Push = syncrun.PushNever
	ropts.Agents, ropts.Probes = []agents.Agent{}, synccmdtest.DockerUp()
	ropts.Now = func() time.Time { return time.Unix(5, 0) }
	if err := syncfix.SyncResume(l.ctx, mappedTop, ropts, &human); err != nil {
		t.Fatalf("resume: %v\n%s", err, human.String())
	}
	lease := "--force-with-lease=refs/heads/" + newDest + ":"
	var printed []string
	for _, s := range synccmdtest.Participant(t, synccmdtest.DecodeSyncRun(t, out.Bytes()), mappedTop).Stack.Layers {
		if s.Branch == newLayer {
			printed = s.PushCommand
		}
	}
	if !slices.Contains(printed, lease) {
		t.Errorf("push command %q, want %s in it\n%s", printed, lease, human.String())
	}
	before := bareRefs(t, l.bare)
	pushed, err := l.push(t, false)
	if err == nil || bareRefs(t, l.bare) != before {
		t.Errorf("err %v, want the push refused whole\n%s", err, pushed)
	}
}

// wt#269: a layer wt published whose remote branch was deleted and pruned is
// gone, not new, whatever its upstream says.
func TestStackPushDoesNotRemakeAPublishedLayerThatWasDeleted(t *testing.T) {
	t.Parallel()
	skipShort(t)
	l := newNewLayerLine(t)
	l.record(t)
	// An upstream on trunk, so the push sets none and git keeps no trace.
	testkit.GitIn(t, l.main, "branch", "--set-upstream-to=origin/main", newLayer)
	l.run(t, syncrun.PushAlways)
	if !l.created(t) {
		t.Fatal("the layer was not published")
	}
	testkit.GitIn(t, l.bare, "update-ref", "-d", "refs/heads/"+newDest)
	testkit.GitIn(t, l.main, "fetch", "-q", "--prune", "origin")
	l.trunkMoves(t, "more.txt", "more\n")
	_, human := l.run(t, syncrun.PushAlways)
	if l.created(t) || !strings.Contains(human, "wt pushed it to origin/"+newDest) {
		t.Errorf("want the deleted branch left deleted, with the reason\n%s", human)
	}
	if _, kept, _ := wtsync.ReadPushRecord(l.main, mappedTop); kept {
		t.Errorf("the record waits to create it\n%s", human)
	}
}

// A layer the run emptied, as after a squash merge deleted its branch, is not
// created, whether it is the bottom of the line or above another.
func TestStackPushDoesNotCreateAnEmptiedLayer(t *testing.T) {
	t.Parallel()
	skipShort(t)
	for name, c := range map[string]struct {
		layer, dest, file string
		recorded          bool
	}{
		"the bottom layer":              {"tmp/layer/a", "feat_wt/a", "a", true},
		"a layer above":                 {newLayer, newDest, "d", true},
		"one with nothing recorded yet": {newLayer, newDest, "d", false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			l := newNewLayerLine(t)
			if c.recorded {
				testkit.GitIn(t, l.main, "config", "branch."+c.layer+".wtPushTo", "origin "+c.dest)
			}
			testkit.GitIn(t, l.bare, "update-ref", "-d", "refs/heads/"+c.dest)
			testkit.GitIn(t, l.main, "fetch", "-q", "--prune", "origin")
			l.trunkMoves(t, c.file+".txt", c.file+"\n")
			_, human := l.run(t, syncrun.PushAlways)
			if !strings.Contains(human, "no commits of its own") || strings.Contains(human, "push-to --branch '"+c.layer+"' <") {
				t.Errorf("want %s left out as empty\n%s", c.layer, human)
			}
			if !c.recorded {
				testkit.GitIn(t, l.main, "config", "branch."+c.layer+".wtPushTo", "origin "+c.dest)
				if human, err := l.push(t, false); err == nil || !strings.Contains(err.Error(), "nothing recorded") {
					t.Errorf("err %v, want no record left\n%s", err, human)
				}
			}
			if got := testkit.GitOut(t, l.bare, "for-each-ref", "refs/heads/"+c.dest); got != "" {
				t.Errorf("origin/%s was created: %s\n%s", c.dest, got, human)
			}
		})
	}
}

// leftOut is a line pushed without its new layer, which has nothing recorded
// yet: the record is kept for it alone.
func leftOut(t *testing.T) *newLayerLine {
	t.Helper()
	l := newNewLayerLine(t)
	l.run(t, syncrun.PushNever)
	if human, err := l.push(t, false); err != nil {
		t.Fatalf("push: %v\n%s", err, human)
	}
	return l
}

// A yes covers the push that was shown: a creation whose remote or destination
// changes while the question waits is not sent.
func TestPushLaterRefusesACreationChangedWhileTheQuestionWaits(t *testing.T) {
	t.Parallel()
	skipShort(t)
	for name, change := range map[string]func(t *testing.T, l *newLayerLine, other string){
		"the remote's URL": func(t *testing.T, l *newLayerLine, other string) {
			testkit.GitIn(t, l.main, "remote", "set-url", "origin", other)
		},
		"the destination": func(t *testing.T, l *newLayerLine, _ string) {
			testkit.GitIn(t, l.main, "config", "branch."+newLayer+".wtPushTo", "origin feat_wt/e")
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			l := leftOut(t)
			l.record(t)
			other := filepath.Join(t.TempDir(), "other.git")
			testkit.GitIn(t, l.main, "clone", "-q", "--mirror", l.bare, other)
			before, otherBefore := bareRefs(t, l.bare), bareRefs(t, other)
			var human bytes.Buffer
			opts := syncfix.PushLaterOptions{}
			opts.ConfirmPush = func([]string) bool { change(t, l, other); return true }
			err := syncfix.SyncPushLater(l.ctx, mappedTop, opts, &human)
			if err == nil || !strings.Contains(err.Error(), "changed while the question waited") {
				t.Errorf("err %v, want the push refused\n%s", err, human.String())
			}
			if bareRefs(t, l.bare) != before || bareRefs(t, other) != otherBefore {
				t.Errorf("something was pushed\n%s", human.String())
			}
		})
	}
}

// The push of a run that carries an earlier run's creation is refused whole
// when the creation is gone from it by the time of the yes.
func TestRunPushRefusesASelectionChangedWhileTheQuestionWaits(t *testing.T) {
	t.Parallel()
	skipShort(t)
	l := newNewLayerLine(t)
	l.run(t, syncrun.PushNever)
	l.record(t)
	// d is held, so this run does not move it: the earlier run's creation goes
	// with its push.
	held := filepath.Join(t.TempDir(), "d")
	testkit.GitIn(t, l.main, "worktree", "add", "-q", held, newLayer)
	testkit.WriteFile(t, held, "dirt.txt", "dirt\n")
	testkit.GitIn(t, held, "add", "-A")
	l.trunkMoves(t, "more.txt", "more\n")
	before := bareRefs(t, l.bare)
	var asked []string
	opts := synccmdtest.At(synccmdtest.NoAgents(), 9000)
	opts.Push = syncrun.PushAsk
	opts.ConfirmPush = func(branches []string) bool {
		asked = branches
		testkit.GitIn(t, l.main, "config", "--unset", "branch."+newLayer+".wtPushTo")
		return true
	}
	opts.Stack = &synccmd.StackOptions{Layers: []string{"tmp/layer/*"}}
	_, human, _ := synccmdtest.StackRun(t, l.ctx, mappedTop, opts)
	if !slices.Contains(asked, newLayer) || !strings.Contains(human, "changed while the question waited") {
		t.Errorf("asked about %v, want %s in it and the push refused\n%s", asked, newLayer, human)
	}
	if got := bareRefs(t, l.bare); got != before {
		t.Errorf("origin changed:\n%s\nwas\n%s\n%s", got, before, human)
	}
}

// A creation is saved before it is sent: a retry goes where the first try did,
// whatever is recorded by then.
func TestPushLaterRetriesACreationAtTheSavedDestination(t *testing.T) {
	t.Parallel()
	skipShort(t)
	l := leftOut(t)
	l.record(t)
	hook := filepath.Join(l.bare, "hooks", "pre-receive")
	gittest.WriteExecutable(t, hook, "#!/bin/sh\nexit 1\n")
	if human, err := l.push(t, false); err == nil || l.created(t) {
		t.Fatalf("err %v, want the push to fail\n%s", err, human)
	}
	gittest.WriteExecutable(t, hook, "#!/bin/sh\nexit 0\n")
	// A layer sent earlier and worked on since does not hold the retry back.
	testkit.GitIn(t, l.main, "branch", "-f", "tmp/layer/a", "main")
	testkit.GitIn(t, l.main, "config", "branch."+newLayer+".wtPushTo", "origin feat_wt/e")
	human, err := l.push(t, false)
	if err != nil || !l.created(t) || testkit.GitOut(t, l.bare, "for-each-ref", "refs/heads/feat_wt/e") != "" {
		t.Errorf("err %v, want %s created and nothing else\n%s", err, newDest, human)
	}
}

// git takes a destination already at the very commit as up to date, lease or
// no lease: the layer is published, and wt settles it.
func TestPushLaterSettlesANewLayerAlreadyAtItsTip(t *testing.T) {
	t.Parallel()
	skipShort(t)
	l := leftOut(t)
	l.record(t)
	testkit.GitIn(t, l.main, "push", "-q", l.bare, "refs/heads/"+newLayer+":refs/heads/"+newDest)
	human, err := l.push(t, false)
	if err != nil {
		t.Fatalf("push: %v\n%s", err, human)
	}
	l.wantSettled(t, human)
}

// A layer found at its destination is dropped from the record only once the
// remote itself says so; one whose branch is gone is dropped too.
func TestPushLaterDropsACreationOnlyWhenNothingIsLeftOfIt(t *testing.T) {
	t.Parallel()
	skipShort(t)
	fetched := func(t *testing.T, l *newLayerLine) {
		testkit.GitIn(t, l.main, "push", "-q", "origin", "refs/heads/"+newLayer+":refs/heads/"+newDest)
	}
	t.Run("the remote is at it", func(t *testing.T) {
		t.Parallel()
		l := leftOut(t)
		l.record(t)
		fetched(t, l)
		human, err := l.push(t, false)
		if err != nil || !strings.Contains(human, "is at origin/"+newDest+" already") {
			t.Fatalf("push: %v\n%s", err, human)
		}
		l.wantSettled(t, human)
	})
	t.Run("only the tracking ref is at it", func(t *testing.T) {
		t.Parallel()
		l := leftOut(t)
		l.record(t)
		fetched(t, l)
		testkit.GitIn(t, l.bare, "update-ref", "refs/heads/"+newDest, refIn(t, l.bare, "main"))
		human, err := l.push(t, false)
		if rec, kept, _ := wtsync.ReadPushRecord(l.main, mappedTop); err != nil || !kept || !slices.Equal(rec.Owed(), []string{newLayer}) {
			t.Errorf("err %v, want %s still owed\n%s", err, newLayer, human)
		}
		if !strings.Contains(human, "on the remote it is") {
			t.Errorf("the push does not say the remote disagrees\n%s", human)
		}
	})
	t.Run("the local branch is gone", func(t *testing.T) {
		t.Parallel()
		l := leftOut(t)
		testkit.GitIn(t, l.main, "branch", "-q", "-D", newLayer)
		human, err := l.push(t, false)
		if _, kept, _ := wtsync.ReadPushRecord(l.main, mappedTop); err != nil || kept || !strings.Contains(human, newLayer+" is gone") {
			t.Errorf("err %v, kept %v, want the entry dropped\n%s", err, kept, human)
		}
	})
}

// --forget --json keeps branches as the branches the record held a push for,
// and names the layers it could still create apart.
func TestForgetJSONNamesTheLayersToCreateApart(t *testing.T) {
	t.Parallel()
	skipShort(t)
	l := newNewLayerLine(t)
	l.run(t, syncrun.PushNever)
	var out, human bytes.Buffer
	opts := syncfix.PushLaterOptions{Forget: true, DryRun: true, Journal: syncrun.NewSyncRunJournal(&out, "sync push")}
	if err := syncfix.SyncPushLater(l.ctx, mappedTop, opts, &human); err != nil {
		t.Fatalf("forget: %v\n%s", err, human.String())
	}
	var res struct {
		Worktrees []struct {
			DroppedRecord struct {
				Branches       []string `json:"branches"`
				LayersToCreate []string `json:"layersToCreate"`
			} `json:"droppedRecord"`
		} `json:"worktrees"`
	}
	if err := json.Unmarshal(out.Bytes(), &res); err != nil || len(res.Worktrees) != 1 {
		t.Fatalf("--json: %v\n%s", err, out.String())
	}
	d := res.Worktrees[0].DroppedRecord
	if !slices.Equal(d.Branches, []string{"tmp/layer/a", "tmp/layer/b", "tmp/layer/c", mappedTop}) ||
		!slices.Equal(d.LayersToCreate, []string{newLayer}) || !strings.Contains(human.String(), "kept to create: "+newLayer) {
		t.Errorf("dropped %+v\n%s", d, human.String())
	}
}

func (l *newLayerLine) trunkMoves(t *testing.T, file, content string) {
	t.Helper()
	testkit.WriteFile(t, l.main, file, content)
	testkit.GitIn(t, l.main, "add", file)
	testkit.GitIn(t, l.main, "commit", "-q", "--no-verify", "-m", "feat: trunk's "+file)
	testkit.GitIn(t, l.main, "push", "-q", "origin", "main")
}

// wantSettled is the new layer on its destination, noted as published, with no
// record left.
func (l *newLayerLine) wantSettled(t *testing.T, human string) {
	t.Helper()
	if got, want := refIn(t, l.bare, newDest), l.tip(t, newLayer); got != want {
		t.Errorf("origin/%s is at %s, want %s\n%s", newDest, got, want, human)
	}
	if got := testkit.GitOut(t, l.main, "config", "--get-all", "branch."+newLayer+".wtPushed"); got != newDest+" "+l.bare {
		t.Errorf("wtPushed %q\n%s", got, human)
	}
	if _, kept, _ := wtsync.ReadPushRecord(l.main, mappedTop); kept {
		t.Errorf("the record stayed\n%s", human)
	}
}

// leftSaved is a record that holds a saved creation of the new layer: its push
// was refused by the remote.
func leftSaved(t *testing.T) *newLayerLine {
	t.Helper()
	l := leftOut(t)
	l.record(t)
	hook := filepath.Join(l.bare, "hooks", "pre-receive")
	gittest.WriteExecutable(t, hook, "#!/bin/sh\nexit 1\n")
	if human, err := l.push(t, false); err == nil || l.created(t) {
		t.Fatalf("err %v, want the push to fail\n%s", err, human)
	}
	gittest.WriteExecutable(t, hook, "#!/bin/sh\necho push >> '"+l.hooks+"'\n")
	return l
}

// A saved creation whose publication wt has noted, as by a push cut short
// before it settled, is settled by what the remote says and never sent again.
func TestPushLaterNeverResendsAPublishedCreation(t *testing.T) {
	t.Parallel()
	skipShort(t)
	for name, there := range map[string]bool{"the remote is at it": true, "the branch was deleted": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			l := leftSaved(t)
			testkit.GitIn(t, l.main, "config", "--add", "branch."+newLayer+".wtPushed", newDest+" "+l.bare)
			if there {
				testkit.GitIn(t, l.main, "push", "-q", l.bare, "refs/heads/"+newLayer+":refs/heads/"+newDest)
			}
			pushes := pushCount(t, l.hooks)
			human, err := l.push(t, false)
			if err != nil || l.created(t) != there || pushCount(t, l.hooks) != pushes {
				t.Errorf("err %v, created %v, want no push\n%s", err, l.created(t), human)
			}
			if _, kept, _ := wtsync.ReadPushRecord(l.main, mappedTop); kept {
				t.Errorf("the record stayed\n%s", human)
			}
		})
	}
}

// A publication wt cannot note stays in the record and is noted later, with no
// second push.
func TestPushLaterNotesAPublicationItCouldNotRecord(t *testing.T) {
	t.Parallel()
	skipShort(t)
	l := leftOut(t)
	l.record(t)
	lock := filepath.Join(l.main, ".git", "config.lock")
	testkit.WriteFile(t, filepath.Dir(lock), filepath.Base(lock), "")
	human, err := l.push(t, false)
	if err != nil || !l.created(t) || !strings.Contains(human, "until wt has recorded its publication") {
		t.Fatalf("push: %v\n%s", err, human)
	}
	if err := os.Remove(lock); err != nil {
		t.Fatal(err)
	}
	pushes := pushCount(t, l.hooks)
	human, err = l.push(t, false)
	if err != nil || pushCount(t, l.hooks) != pushes {
		t.Fatalf("err %v, want it noted with no push\n%s", err, human)
	}
	l.wantSettled(t, human)
}

// An upstream set after the run read the layer is left as it is.
func TestPushLaterKeepsAnUpstreamSetSinceTheRun(t *testing.T) {
	t.Parallel()
	skipShort(t)
	l := newNewLayerLine(t)
	l.record(t)
	l.run(t, syncrun.PushNever)
	testkit.GitIn(t, l.main, "branch", "-q", "--set-upstream-to=origin/main", newLayer)
	human, err := l.push(t, false)
	if got := testkit.GitOut(t, l.main, "rev-parse", "--abbrev-ref", newLayer+"@{upstream}"); err != nil || got != "origin/main" {
		t.Errorf("err %v, upstream %q, want origin/main\n%s", err, got, human)
	}
}

// A run's own push sends only what was asked about, as the branches stand once
// the answer is in, and holds the line while it does.
func TestRunPushReadsItsBranchesAgainAfterTheQuestion(t *testing.T) {
	t.Parallel()
	skipShort(t)
	for name, c := range map[string]struct {
		during func(t *testing.T, l *newLayerLine)
		want   string
	}{
		"a layer moved":   {func(t *testing.T, l *newLayerLine) { testkit.GitIn(t, l.main, "branch", "-f", newLayer, "main") }, newLayer + " is at "},
		"a layer deleted": {func(t *testing.T, l *newLayerLine) { testkit.GitIn(t, l.main, "branch", "-q", "-D", newLayer) }, newLayer + " is gone"},
		"the new layer's remote moved": {func(t *testing.T, l *newLayerLine) {
			testkit.GitIn(t, l.main, "remote", "set-url", "origin", filepath.Join(t.TempDir(), "other.git"))
		}, "origin pushed to "},
		"an undo": {func(t *testing.T, l *newLayerLine) {
			var out strings.Builder
			undo := syncfix.UndoOptions{VerbOptions: synccmdtest.NoAgents().VerbOptions}
			if err := syncfix.SyncUndo(l.ctx, mappedTop, undo, &out); err == nil {
				t.Errorf("an undo ran while the push held the line\n%s", out.String())
			}
		}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			l := newNewLayerLine(t)
			l.record(t)
			before := bareRefs(t, l.bare)
			opts := synccmdtest.At(synccmdtest.NoAgents(), 9000)
			opts.Push = syncrun.PushAsk
			opts.ConfirmPush = func([]string) bool { c.during(t, l); return true }
			opts.Stack = &synccmd.StackOptions{Layers: []string{"tmp/layer/*"}}
			_, human, err := synccmdtest.StackRun(t, l.ctx, mappedTop, opts)
			if c.want == "" {
				if err != nil || !l.created(t) {
					t.Errorf("err %v, want the push made\n%s", err, human)
				}
				return
			}
			if !strings.Contains(human, "changed while the question waited: "+c.want) || bareRefs(t, l.bare) != before {
				t.Errorf("want the push refused over %q\n%s", c.want, human)
			}
			if got := testkit.GitOut(t, l.main, "config", "--list"); strings.Contains(got, "wtpushed") {
				t.Errorf("a publication was noted\n%s", human)
			}
		})
	}
}
