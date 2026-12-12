package synccmd_test

import (
	"bytes"
	"os"
	"path/filepath"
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

// dropRecord is a deferred step that removes the stack's record, after the
// run wrote it and before its finish reads it.
const dropRecord = "defer:\n  - run: rm -f \"$(git rev-parse --git-common-dir)\"/wt-sync-stack/*.json\n"

// assertUnverified holds a run whose finish did not verify the stack: the
// remote is as it was, nothing is kept for a later push, and the undo puts
// the line back.
func assertUnverified(t *testing.T, p *pushedLine, remote, human string) {
	t.Helper()
	if got := bareRefs(t, p.bare); got != remote {
		t.Errorf("the remote changed:\nbefore %s\nafter %s\n%s", remote, got, human)
	}
	if _, ok, _ := wtsync.ReadPushRecord(p.ctx.Repo.MainRoot, gittest.StackTmp); ok {
		t.Errorf("a push record was kept for an unverified stack\n%s", human)
	}
	p.undo(t, false)
}

func TestRunThatLosesTheStacksRecordPushesNothing(t *testing.T) {
	t.Parallel()
	skipShort(t)
	p := newPushedLineWith(t, "conflicts:\n  - paths: [v.txt]\n    strategy: owned-line\n    line: '^\\d'\n    rule: max-plus-patch\n"+dropRecord)
	remote := bareRefs(t, p.bare)
	res, human, err := synccmdtest.StackRun(t, p.ctx, gittest.StackTmp, synccmdtest.PushAlways())
	if err == nil || !strings.Contains(human, "the stack's record is gone") {
		t.Fatalf("err %v, want the record named as gone\n%s", err, human)
	}
	if w := synccmdtest.Participant(t, res, gittest.StackTmp); w.PushCommand != nil {
		t.Errorf("an unverified line is offered: %v", w.PushCommand)
	}
	assertUnverified(t, p, remote, human)
}

func TestRunWhoseSideCarryFailsPushesNothing(t *testing.T) {
	t.Parallel()
	skipShort(t)
	for name, mode := range map[string]syncrun.PushMode{"pushed now": syncrun.PushAlways, "kept for later": syncrun.PushNever} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := newPushedLine(t)
			main := p.ctx.Repo.MainRoot
			fork := testkit.GitOut(t, main, "rev-parse", p.s.Tips["s2"]+"~1")
			side := testkit.GitOut(t, main, "commit-tree", fork+"^{tree}", "-p", fork, "-m", "feat(side): x")
			testkit.GitIn(t, main, "branch", "side", side)
			remote := bareRefs(t, p.bare)
			opts := synccmdtest.NoAgents()
			opts.Push = mode
			opts.Stack = &synccmd.StackOptions{}
			opts.Hooks.AfterMove = stopAfter("side")
			_, human, err := synccmdtest.StackRun(t, p.ctx, gittest.StackTmp, opts)
			if err == nil || !strings.Contains(human, "the layer moves stopped") {
				t.Fatalf("err %v, want the side carry to fail\n%s", err, human)
			}
			assertUnverified(t, p, remote, human)
		})
	}
}

// A commit made between the run's lock and its push is not sent.
func TestFoldPushSendsOnlyTheTipTheRunLeft(t *testing.T) {
	t.Parallel()
	skipShort(t)
	p := newPushedLine(t)
	tmp := p.s.Paths[gittest.StackTmp]
	remote := bareRefs(t, p.bare)
	opts := synccmdtest.PushAlways()
	opts.Stack = &synccmd.StackOptions{}
	opts.Hooks.BeforePush = func() {
		testkit.GitIn(t, tmp, "commit", "-q", "--no-verify", "--allow-empty", "-m", "feat: too late")
	}
	_, human, err := synccmdtest.StackRun(t, p.ctx, gittest.StackTmp, opts)
	if err == nil || !strings.Contains(human, "moved since the run left it") {
		t.Errorf("err %v, want the push refused\n%s", err, human)
	}
	if got := bareRefs(t, p.bare); got != remote {
		t.Errorf("pushed:\nbefore %s\nafter %s\n%s", remote, got, human)
	}
}

// A fold whose content the tree guard refuses is not pushed.
func TestFoldTheGuardRefusesIsNotPushed(t *testing.T) {
	t.Parallel()
	skipShort(t)
	p := newPushedLine(t)
	main, tmp := p.ctx.Repo.MainRoot, p.s.Paths[gittest.StackTmp]
	testkit.WriteFile(t, tmp, "e3.txt", "folded\n")
	testkit.GitIn(t, tmp, "commit", "-q", "--no-verify", "-am", "fixup! feat(s5): e3.txt")
	p.s.Tips[gittest.StackTmp] = p.localTip(t, gittest.StackTmp)
	remote := bareRefs(t, p.bare)
	hook := filepath.Join(main, ".git", "hooks", "post-rewrite")
	gittest.WriteExecutable(t, hook, "#!/bin/sh\n[ \"$1\" = rebase ] || exit 0\n"+
		"echo slipped >slipped.txt\ngit add slipped.txt\ngit commit -q --no-verify -m 'feat: slipped in'\n")
	opts := synccmdtest.PushAlways()
	opts.Stack = &synccmd.StackOptions{Autosquash: true}
	res, human, err := synccmdtest.StackRun(t, p.ctx, gittest.StackTmp, opts)
	if err := os.Remove(hook); err != nil {
		t.Fatal(err)
	}
	fold := synccmdtest.Participant(t, res, gittest.StackTmp).Fold
	if err == nil || fold == nil || fold.Guard == nil || fold.Guard.Outcome != "failed" {
		t.Fatalf("err %v, fold %+v, want the guard failed\n%s", err, fold, human)
	}
	if w := synccmdtest.Participant(t, res, gittest.StackTmp); w.PushCommand != nil {
		t.Errorf("an unverified line is offered: %v", w.PushCommand)
	}
	assertUnverified(t, p, remote, human)
}

// A fold that leaves git's squash template as a commit's message, its content
// untouched, is refused before anything is pushed, naming the commit.
func TestFoldLeavingTheSquashTemplateIsNotPushed(t *testing.T) {
	t.Parallel()
	skipShort(t)
	p := newPushedLine(t)
	main, tmp := p.ctx.Repo.MainRoot, p.s.Paths[gittest.StackTmp]
	testkit.WriteFile(t, tmp, "e3.txt", "folded\n")
	testkit.GitIn(t, tmp, "commit", "-q", "--no-verify", "-am", "fixup! feat(s5): e3.txt")
	p.s.Tips[gittest.StackTmp] = p.localTip(t, gittest.StackTmp)
	remote := bareRefs(t, p.bare)
	template := filepath.Join(t.TempDir(), "template")
	gittest.WriteFile(t, template, "# This is a combination of 2 commits.\n# This is the 1st commit message:\n\nfeat(s5): e3.txt\n\n"+
		"# The commit message #2 will be skipped:\n\n# fixup! feat(s5): e3.txt\n")
	hook := filepath.Join(main, ".git", "hooks", "post-rewrite")
	gittest.WriteExecutable(t, hook, "#!/bin/sh\n[ \"$1\" = rebase ] || exit 0\n"+
		"git commit -q --amend --no-verify --cleanup=verbatim -F '"+template+"'\n")
	opts := synccmdtest.PushAlways()
	opts.Stack = &synccmd.StackOptions{Autosquash: true}
	res, human, err := synccmdtest.StackRun(t, p.ctx, gittest.StackTmp, opts)
	if err := os.Remove(hook); err != nil {
		t.Fatal(err)
	}
	leaked := testkit.GitOut(t, tmp, "rev-parse", "--short=7", "HEAD")
	want := "the fold left git's squash template as the message of " + leaked + ` "# This is a combination of 2 commits."`
	if err == nil || !strings.Contains(human, want) {
		t.Fatalf("err %v, want the fold refused with %q\n%s", err, want, human)
	}
	if fold := synccmdtest.Participant(t, res, gittest.StackTmp).Fold; fold == nil || fold.Guard == nil || fold.Guard.Outcome != "passed" {
		t.Errorf("fold %+v, want the tree guard passed: only the message changed", fold)
	}
	if w := synccmdtest.Participant(t, res, gittest.StackTmp); w.PushCommand != nil {
		t.Errorf("an unverified line is offered: %v", w.PushCommand)
	}
	assertUnverified(t, p, remote, human)
}

// undo puts the line and every layer back.
func (p *pushedLine) undo(t *testing.T, force bool) {
	t.Helper()
	opts := syncfix.UndoOptions{Force: force}
	opts.Agents = []agents.Agent{}
	opts.Now = func() time.Time { return time.Unix(9, 0) }
	var out bytes.Buffer
	if err := syncfix.SyncUndo(p.ctx, gittest.StackTmp, opts, &out); err != nil {
		t.Fatalf("undo: %v\n%s", err, out.String())
	}
	for _, b := range append([]string{gittest.StackTmp}, p.s.Layers...) {
		if got := p.localTip(t, b); got != p.s.Tips[b] {
			t.Errorf("%s is at %s after the undo, want %s\n%s", b, got, p.s.Tips[b], out.String())
		}
	}
}

// handedLine is a --stack run of declare stopped at v.txt's conflict, with
// the conflict resolved and staged.
func handedLine(t *testing.T, declare string) *pushedLine {
	t.Helper()
	p := newPushedLineWith(t, "conflicts: []\n"+declare)
	opts := synccmdtest.NoAgents()
	opts.Push = syncrun.PushNever
	if _, human, err := synccmdtest.StackRun(t, p.ctx, gittest.StackTmp, opts); err == nil || !strings.Contains(err.Error(), "needs you") {
		t.Fatalf("err %v, want a handover at the conflict\n%s", err, human)
	}
	tmp := p.s.Paths[gittest.StackTmp]
	testkit.WriteFile(t, tmp, "v.txt", "1.0.6\n")
	testkit.GitIn(t, tmp, "add", "v.txt")
	return p
}

func resumeOptions(mode syncrun.PushMode) syncfix.ResumeOptions {
	opts := dropResume("")
	opts.Push = mode
	return opts
}

func forgetRecords(t *testing.T, main string) {
	t.Helper()
	found, err := filepath.Glob(filepath.Join(main, ".git", "wt-sync-stack", "*.json"))
	if err != nil || len(found) == 0 {
		t.Fatalf("no stack record to remove: %v %v", found, err)
	}
	for _, f := range found {
		if err := os.Remove(f); err != nil {
			t.Fatal(err)
		}
	}
}

// A stack run's handover whose record is gone is refused on the locked read,
// before any replay, naming the undo that fits how the worktree was left.
func TestResumeWithoutTheStacksRecordRefusesBeforeReplay(t *testing.T) {
	t.Parallel()
	skipShort(t)
	for name, byHand := range map[string]bool{"mid-rebase": false, "finished by hand": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := handedLine(t, "")
			main, tmp := p.ctx.Repo.MainRoot, p.s.Paths[gittest.StackTmp]
			if byHand {
				testkit.GitIn(t, tmp, "-c", "core.editor=true", "rebase", "--continue")
			}
			refs := testkit.GitOut(t, main, "for-each-ref", "refs/heads/")
			head := testkit.GitOut(t, tmp, "rev-parse", "HEAD")
			remote := bareRefs(t, p.bare)
			opts := resumeOptions(syncrun.PushAlways)
			opts.Hooks.BeforeLock = func() { forgetRecords(t, main) }
			var out bytes.Buffer
			err := syncfix.SyncResume(p.ctx, gittest.StackTmp, opts, &out)
			want := "wt sync undo " + gittest.StackTmp
			if byHand {
				want = "wt sync undo --force " + gittest.StackTmp
			}
			if err == nil || !strings.Contains(err.Error(), "the stack's record is gone") || !strings.HasSuffix(err.Error(), want) {
				t.Fatalf("err %v, want a refusal naming %q\n%s", err, want, out.String())
			}
			if got := testkit.GitOut(t, main, "for-each-ref", "refs/heads/"); got != refs {
				t.Errorf("a branch moved:\nbefore %s\nafter %s", refs, got)
			}
			if got := testkit.GitOut(t, tmp, "rev-parse", "HEAD"); got != head {
				t.Errorf("HEAD is %s, was %s: something was replayed", got, head)
			}
			if got := bareRefs(t, p.bare); got != remote {
				t.Errorf("pushed:\nbefore %s\nafter %s", remote, got)
			}
			p.undo(t, byHand)
		})
	}
}

func TestResumeWithoutTheStacksRecordTakesNoDrop(t *testing.T) {
	t.Parallel()
	skipShort(t)
	ctx, s, lifted, _ := foldLiftedLine(t)
	tmp := s.Paths[gittest.StackTmp]
	before := testkit.GitOut(t, tmp, "status", "--porcelain=v1")
	opts := dropResume(lifted)
	opts.Hooks.BeforeLock = func() { forgetRecords(t, ctx.Repo.MainRoot) }
	var out bytes.Buffer
	err := syncfix.SyncResume(ctx, gittest.StackTmp, opts, &out)
	if err == nil || !strings.Contains(err.Error(), "the stack's record is gone") {
		t.Fatalf("err %v, want the refusal\n%s", err, out.String())
	}
	if got := testkit.GitOut(t, tmp, "status", "--porcelain=v1"); got != before {
		t.Errorf("the drop changed the worktree:\nbefore %s\nafter %s", before, got)
	}
}

// A record a deferred step of the resume removes, after the locked check,
// fails the resume.
func TestResumeThatLosesTheStacksRecordFails(t *testing.T) {
	t.Parallel()
	skipShort(t)
	p := handedLine(t, dropRecord)
	remote := bareRefs(t, p.bare)
	var out bytes.Buffer
	err := syncfix.SyncResume(p.ctx, gittest.StackTmp, resumeOptions(syncrun.PushAlways), &out)
	if err == nil || !strings.Contains(out.String(), "the stack's record is gone") {
		t.Fatalf("err %v, want the resume to fail\n%s", err, out.String())
	}
	assertUnverified(t, p, remote, out.String())
}

func TestResumeWhoseSideCarryFailsPushesNothing(t *testing.T) {
	t.Parallel()
	skipShort(t)
	for name, mode := range map[string]syncrun.PushMode{"pushed now": syncrun.PushAlways, "kept for later": syncrun.PushNever} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := newPushedLineWith(t, "conflicts: []\n")
			main := p.ctx.Repo.MainRoot
			fork := testkit.GitOut(t, main, "rev-parse", p.s.Tips["s2"]+"~1")
			side := testkit.GitOut(t, main, "commit-tree", fork+"^{tree}", "-p", fork, "-m", "feat(side): x")
			testkit.GitIn(t, main, "branch", "side", side)
			run := synccmdtest.NoAgents()
			run.Push = syncrun.PushNever
			if _, human, err := synccmdtest.StackRun(t, p.ctx, gittest.StackTmp, run); err == nil {
				t.Fatalf("want a handover\n%s", human)
			}
			testkit.WriteFile(t, p.s.Paths[gittest.StackTmp], "v.txt", "1.0.6\n")
			testkit.GitIn(t, p.s.Paths[gittest.StackTmp], "add", "v.txt")
			remote := bareRefs(t, p.bare)
			opts := resumeOptions(mode)
			opts.Hooks.AfterMove = stopAfter("side")
			var out bytes.Buffer
			err := syncfix.SyncResume(p.ctx, gittest.StackTmp, opts, &out)
			if err == nil || !strings.Contains(out.String(), "the layer moves stopped") {
				t.Fatalf("err %v, want the side carry to fail\n%s", err, out.String())
			}
			assertUnverified(t, p, remote, out.String())
		})
	}
}

// moveWhenListed is a Relist that commits on the line the first time the
// sessions are listed after its rebase finished: between the finish's steps
// and its checks.
func (p *pushedLine) moveWhenListed(t *testing.T, ran *bool) func() ([]agents.Agent, error) {
	t.Helper()
	tmp := p.s.Paths[gittest.StackTmp]
	return func() ([]agents.Agent, error) {
		busy, err := wtsync.RebaseInProgress(tmp)
		if err == nil && !busy && !*ran && p.localTip(t, gittest.StackTmp) != p.s.Tips[gittest.StackTmp] {
			*ran = true
			testkit.GitIn(t, tmp, "commit", "-q", "--no-verify", "--allow-empty", "-m", "feat: meanwhile")
		}
		return []agents.Agent{}, err
	}
}

// A commit made while the layers are checked is not the tip the run verified:
// nothing pushes it, and no command offers it.
func TestACommitDuringTheFinishIsNeitherPushedNorOffered(t *testing.T) {
	t.Parallel()
	skipShort(t)
	for name, resumed := range map[string]bool{"run": false, "resume": true} {
		for mode, push := range map[string]syncrun.PushMode{"pushed now": syncrun.PushAlways, "kept for later": syncrun.PushNever} {
			t.Run(name+", "+mode, func(t *testing.T) {
				t.Parallel()
				var p *pushedLine
				var human, command string
				var remote string
				var moved bool
				if resumed {
					p = handedLine(t, "")
					remote = bareRefs(t, p.bare)
					opts := resumeOptions(push)
					opts.Relist = p.moveWhenListed(t, &moved)
					var raw, out bytes.Buffer
					opts.Journal = syncrun.NewSyncRunJournal(&raw, "sync resume")
					_ = syncfix.SyncResume(p.ctx, gittest.StackTmp, opts, &out)
					res := synccmdtest.DecodeSyncRun(t, raw.Bytes())
					human, command = out.String(), strings.Join(synccmdtest.Participant(t, res, gittest.StackTmp).PushCommand, " ")
				} else {
					p = newPushedLine(t)
					remote = bareRefs(t, p.bare)
					opts := synccmdtest.NoAgents()
					opts.Push = push
					opts.Relist = p.moveWhenListed(t, &moved)
					res, out, _ := synccmdtest.StackRun(t, p.ctx, gittest.StackTmp, opts)
					human, command = out, strings.Join(synccmdtest.Participant(t, res, gittest.StackTmp).PushCommand, " ")
				}
				if !moved {
					t.Fatalf("nothing was committed during the finish\n%s", human)
				}
				late := p.localTip(t, gittest.StackTmp)
				if push == syncrun.PushAlways && !strings.Contains(human, "moved since the run left it") {
					t.Errorf("want the push refused for the move\n%s", human)
				}
				if push == syncrun.PushNever {
					rec, ok, err := wtsync.ReadPushRecord(p.ctx.Repo.MainRoot, gittest.StackTmp)
					want := p.localTip(t, gittest.StackTmp+"^")
					if err != nil || !ok || !slices.ContainsFunc(rec.Items, func(it wtsync.PushRecordItem) bool { return it.Top && it.New == want }) {
						t.Errorf("the record does not hold the verified tip %s: %v %v\n%s", want, ok, err, human)
					}
				}
				if got := bareRefs(t, p.bare); got != remote {
					t.Errorf("pushed:\nbefore %s\nafter %s\n%s", remote, got, human)
				}
				if strings.Contains(command, "refs/heads/"+gittest.StackTmp+":refs/heads/") || strings.Contains(command, late) {
					t.Errorf("the command offers the late commit: %s", command)
				}
				if strings.Contains(human, "refs/heads/"+gittest.StackTmp+":refs/heads/") {
					t.Errorf("a printed command sends the branch as it is:\n%s", human)
				}
				if push == syncrun.PushAlways && command != "" {
					t.Errorf("a refused push still has a command: %s", command)
				}
			})
		}
	}
}

// A run offers no git push of a stack's line: wt sync push does it, to where
// the run took its lease, and gives the branch its upstream.
func TestTheStacksLineIsPushedByWtSyncPush(t *testing.T) {
	t.Parallel()
	skipShort(t)
	p := newPushedLine(t)
	opts := synccmdtest.NoAgents()
	opts.Push = syncrun.PushNever
	res, human, _ := synccmdtest.StackRun(t, p.ctx, gittest.StackTmp, opts)
	w := synccmdtest.Participant(t, res, gittest.StackTmp)
	if w.PushCommand != nil || w.NoPushReason == nil || !strings.Contains(*w.NoPushReason, "wt sync push "+gittest.StackTmp+" --stack") {
		t.Errorf("command %v, reason %v\n%s", w.PushCommand, w.NoPushReason, human)
	}
	for _, line := range pushLines(human) {
		if strings.Contains(line, ":refs/heads/"+gittest.StackTmp) {
			t.Errorf("a git push of the line is printed: %s", line)
		}
	}
	if out, err := p.pushLater(t, false); err != nil {
		t.Fatalf("push: %v\n%s", err, out)
	}
	if got, want := refIn(t, p.bare, gittest.StackTmp), p.localTip(t, gittest.StackTmp); got != want {
		t.Errorf("remote is at %s, want %s", got, want)
	}
	if got := p.ctx.Repo.Upstream(gittest.StackTmp); got != "refs/remotes/origin/"+gittest.StackTmp {
		t.Errorf("upstream is %q", got)
	}
}

// A record already gone is said before any advice to resolve the conflict,
// and one that goes after the locked check still stops the replay.
func TestResumeSaysTheRecordIsGoneBeforeReplayOrAdvice(t *testing.T) {
	t.Parallel()
	skipShort(t)
	for name, late := range map[string]bool{"unresolved conflict": false, "gone after the locked check": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := handedLine(t, "")
			main, tmp := p.ctx.Repo.MainRoot, p.s.Paths[gittest.StackTmp]
			opts := resumeOptions(syncrun.PushNever)
			if late {
				opts.Hooks.AfterKeepStop = func() error { forgetRecords(t, main); return nil }
			} else {
				testkit.GitIn(t, tmp, "checkout", "-q", "-m", "v.txt")
				forgetRecords(t, main)
			}
			head := testkit.GitOut(t, tmp, "rev-parse", "HEAD")
			var out bytes.Buffer
			err := syncfix.SyncResume(p.ctx, gittest.StackTmp, opts, &out)
			if err == nil || !strings.Contains(err.Error(), "the stack's record is gone") {
				t.Fatalf("err %v, want the record named\n%s", err, out.String())
			}
			if got := testkit.GitOut(t, tmp, "rev-parse", "HEAD"); got != head {
				t.Errorf("HEAD is %s, was %s: something was replayed", got, head)
			}
		})
	}
}

// A branch moved under the stopped rebase takes the forced undo; with a
// commit inside the rebase too, no undo takes it and none is named.
func TestResumeWithoutTheRecordNamesOnlyAnUndoThatWorks(t *testing.T) {
	t.Parallel()
	skipShort(t)
	for name, inside := range map[string]bool{"branch moved": false, "branch moved and a commit inside": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := handedLine(t, "")
			main, tmp := p.ctx.Repo.MainRoot, p.s.Paths[gittest.StackTmp]
			if inside {
				testkit.GitIn(t, tmp, "commit", "-q", "--no-verify", "-m", "feat: inside")
			}
			tip := p.s.Tips[gittest.StackTmp]
			other := testkit.GitOut(t, main, "commit-tree", tip+"^{tree}", "-p", tip, "-m", "feat: elsewhere")
			testkit.GitIn(t, main, "update-ref", "refs/heads/"+gittest.StackTmp, other)
			forgetRecords(t, main)
			var out bytes.Buffer
			err := syncfix.SyncResume(p.ctx, gittest.StackTmp, resumeOptions(syncrun.PushNever), &out)
			if err == nil {
				t.Fatalf("resumed\n%s", out.String())
			}
			if inside {
				if !strings.Contains(err.Error(), "wt sync undo will not take it either") {
					t.Errorf("err %v", err)
				}
				return
			}
			if !strings.HasSuffix(err.Error(), "wt sync undo --force "+gittest.StackTmp) {
				t.Fatalf("err %v", err)
			}
			p.undo(t, true)
		})
	}
}
