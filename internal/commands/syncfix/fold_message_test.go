package syncfix

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"

	"github.com/anlindstrom/wt/internal/commands/synccmd"
	"github.com/anlindstrom/wt/internal/commands/testkit"
	"github.com/anlindstrom/wt/internal/gittest"
	"github.com/anlindstrom/wt/internal/wtsync"
)

const targetMessage = "feat: t\n\nbody of t"

// stoppedAt runs a fold of a line whose steps begin with feat: a and feat: t,
// onto onto ("" folds in place), and checks it stopped for a person at want,
// a message of the line.
func stoppedAt(t *testing.T, want, onto string, steps ...[3]string) *closingLine {
	t.Helper()
	l := newClosingLine(t, noopStep+loggedCheck, append([][3]string{
		{"feat: a", "s.txt", "a\nb\nb\n"},
		{targetMessage, "s.txt", "a\na\nb\n"},
	}, steps...)...)
	mode := wtsync.EachTargets
	if onto != "" {
		mode = wtsync.EachTips // targets is for a fold in place
		// Trunk adds x.txt too, which a fold of the line adds otherwise.
		main := l.ctx.Repo.MainRoot
		gittest.WriteFile(t, filepath.Join(main, "x.txt"), "trunk\n")
		gittest.Git(t, main, "add", "-A")
		gittest.Git(t, main, "commit", "-q", "--no-verify", "-m", "trunk: x")
		gittest.Git(t, main, "fetch", "-q", "origin")
	}
	out, err := l.run(mode, func(o *synccmd.RunOptions) { o.Onto = onto })
	if err == nil || !strings.Contains(err.Error(), "needs you") {
		t.Fatalf("run: err %v, want a stop handed over\n%s", err, out)
	}
	if got := testkit.GitOut(t, l.tmp, "rev-parse", "REBASE_HEAD"); got != l.commit[want] {
		t.Fatalf("stopped at %s, want %q %s\n%s", got, want, l.commit[want], out)
	}
	return l
}

// stoppedAtTarget is a line whose earlier fixup of feat: a replays clean
// behind it and leaves feat: t, which wrote the lines that fixup's context
// reads, to conflict; tail is what is folded into feat: t at the tip.
func stoppedAtTarget(t *testing.T, tail ...[3]string) *closingLine {
	t.Helper()
	return stoppedAt(t, targetMessage, "", append([][3]string{{"fixup! feat: a", "s.txt", "a\na\nb\na\n"}}, tail...)...)
}

// resolveAndResume writes each file as resolved, stages it and resumes to
// the end, which must find every commit it set out to replay.
func (l *closingLine) resolveAndResume(files map[string]string) string {
	l.t.Helper()
	for path, content := range files {
		gittest.WriteFile(l.t, filepath.Join(l.tmp, path), content)
		gittest.Git(l.t, l.tmp, "add", path)
	}
	out, err := l.resume()
	if err != nil {
		l.t.Fatalf("resume: %v\n%s", err, out)
	}
	for _, s := range []string{"not found after the rebase", "not certain"} {
		if strings.Contains(out, s) {
			l.t.Errorf("the resume says %q:\n%s", s, out)
		}
	}
	return out
}

func (l *closingLine) wantMessage(rev, want string) {
	l.t.Helper()
	if got := testkit.GitOut(l.t, l.tmp, "log", "-1", "--format=%B", rev); got != want {
		l.t.Errorf("%s's message is\n%s\nwant\n%s", rev, got, want)
	}
}

// The case of #280: a fold stopped at its target, resolved with what the
// target's last fixup adds, which git then drops as empty, leaves the target
// its own message, and the summary finds it.
func TestAFoldResumedAtItsTargetKeepsTheTargetsMessage(t *testing.T) {
	t.Parallel()
	skipClosing(t)
	l := stoppedAtTarget(t,
		[3]string{"fixup! feat: t", "t.txt", "one\n"},
		[3]string{"fixup! feat: t", "s.txt", "a\na\nb\na\nc\n"})
	out := l.resolveAndResume(map[string]string{"s.txt": "a\na\nb\na\nc\n"})
	l.wantMessage("tmp/rev", targetMessage)
	f1, f2, target := l.id("fixup! feat: t"), l.id("fixup! feat: t (2)"), l.id(targetMessage)
	wantClosing(t, out,
		f1+": folded at "+target+" with "+f2+"; checks passed there",
		f2+": folded at "+target+" with "+f1+"; checks passed there")
}

// foldKinds is the first fold of feat: t in each kind, and the message git
// leaves feat: t with once it and a fixup are folded in.
var foldKinds = []struct{ name, message, want string }{
	{"fixup", "fixup! feat: t", targetMessage},
	{"squash", "squash! feat: t\n\nbody of the squash", targetMessage + "\n\nbody of the squash"},
	{"amend", "amend! feat: t\n\nfeat: t, amended\n\nbody of the amend", "feat: t, amended\n\nbody of the amend"},
}

// A squash or an amend ahead of the emptied fixup leaves the message git
// makes of it.
func TestAFoldResumedAtItsTargetKeepsASquashOrAmendMessage(t *testing.T) {
	t.Parallel()
	skipClosing(t)
	for _, k := range foldKinds[1:] {
		t.Run(k.name, func(t *testing.T) {
			t.Parallel()
			l := stoppedAtTarget(t,
				[3]string{k.message, "t.txt", "one\n"},
				[3]string{"fixup! feat: t", "s.txt", "a\na\nb\na\nc\n"})
			l.resolveAndResume(map[string]string{"s.txt": "a\na\nb\na\nc\n"})
			l.wantMessage("tmp/rev", k.want)
		})
	}
}

// A stop at the first fold of a group, resolved with what the group's last
// one adds, leaves the message git makes of the group.
func TestAFoldStoppedInsideItsGroupKeepsTheGroupsMessage(t *testing.T) {
	t.Parallel()
	skipClosing(t)
	for _, k := range foldKinds {
		t.Run(k.name, func(t *testing.T) {
			t.Parallel()
			l := stoppedAt(t, k.message, "origin/main",
				[3]string{k.message, "x.txt", "fold\n"},
				[3]string{"fixup! feat: t", "z.txt", "z\n"},
				[3]string{"fixup! feat: t", "y.txt", "y\n"})
			// What wt lists of its own is no command of the line's.
			if p, err := wtsync.RebaseProgress(l.tmp); err != nil || p.Total != len(l.commit)-1 {
				t.Errorf("progress %+v, err %v, want %d commits", p, err, len(l.commit)-1)
			}
			l.wantFoldEndHeld(true)
			l.resolveAndResume(map[string]string{"x.txt": "fold\n", "y.txt": "y\n"})
			l.wantFoldEndHeld(false)
			l.wantMessage("tmp/rev", k.want)
		})
	}
}

// git carries a commit's note along its own record of what it rewrote, which a
// commit that takes two folds is in as what it ends up as.
func TestAFoldOfTwoFixupsKeepsTheTargetsNote(t *testing.T) {
	t.Parallel()
	skipClosing(t)
	l := newClosingLine(t, "",
		[3]string{"feat: a", "a.txt", "a\n"},
		[3]string{targetMessage, "t.txt", "one\n"},
		[3]string{"fixup! feat: t", "u.txt", "u\n"},
		[3]string{"fixup! feat: t", "v.txt", "v\n"})
	gittest.Git(t, l.tmp, "config", "notes.rewriteRef", "refs/notes/commits")
	gittest.Git(t, l.tmp, "notes", "add", "-m", "note of t", l.commit[targetMessage])
	main := l.ctx.Repo.MainRoot
	gittest.WriteFile(t, filepath.Join(main, "x.txt"), "trunk\n")
	gittest.Git(t, main, "add", "-A")
	gittest.Git(t, main, "commit", "-q", "--no-verify", "-m", "trunk: x")
	gittest.Git(t, main, "fetch", "-q", "origin")
	if out, err := l.run("", func(o *synccmd.RunOptions) { o.Onto = "origin/main" }); err != nil {
		t.Fatalf("run: %v\n%s", err, out)
	}
	if got := testkit.GitOut(t, l.tmp, "log", "-1", "--format=%N", "tmp/rev"); got != "note of t" {
		t.Errorf("feat: t's note is %q", got)
	}
}

// wantFoldEndHeld checks whether the worktree holds the commit its run lists
// after a group of folds, which gc would otherwise prune from under the list.
func (l *closingLine) wantFoldEndHeld(want bool) {
	l.t.Helper()
	got := testkit.GitOut(l.t, l.tmp, "for-each-ref", "--format=%(contents:subject)", "refs/worktree/")
	if held := got == "wt sync: end of a fold"; held != want {
		l.t.Errorf("the closing commit held %v, want %v: %q", held, want, got)
	}
}

// An undo of a stopped fold lets go of it too.
func TestUndoOfAStoppedFoldLetsGoOfItsClosingCommit(t *testing.T) {
	t.Parallel()
	skipClosing(t)
	l := stoppedAtTarget(t,
		[3]string{"fixup! feat: t", "t.txt", "one\n"},
		[3]string{"fixup! feat: t", "u.txt", "u\n"})
	l.wantFoldEndHeld(true)
	var out bytes.Buffer
	if err := SyncUndo(l.ctx, "tmp/rev", noAgentsUndo(), &out); err != nil {
		t.Fatalf("undo: %v\n%s", err, out.String())
	}
	l.wantFoldEndHeld(false)
}
