package synccmd_test

import (
	"cmp"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/anlindstrom/wt/internal/commands/admin"
	"github.com/anlindstrom/wt/internal/commands/kit"
	"github.com/anlindstrom/wt/internal/commands/synccmd"
	"github.com/anlindstrom/wt/internal/commands/synccmd/synccmdtest"
	"github.com/anlindstrom/wt/internal/commands/syncfix"
	"github.com/anlindstrom/wt/internal/commands/syncrun"
	"github.com/anlindstrom/wt/internal/commands/testkit"
	"github.com/anlindstrom/wt/internal/gittest"
	"github.com/anlindstrom/wt/internal/wtsync"
)

// command is a wt command run on the work an older record is of. says is what its
// refusal says beside the file and the release, the case's way where it is empty.
// One that only looks prints the refusal and returns no error.
type command struct {
	name  string
	run   func(w io.Writer) error
	says  string
	looks bool
}

func stackCommand(ctx *kit.Context, name, work string, opts synccmd.RunOptions) command {
	opts.Stack = &synccmd.StackOptions{}
	return command{name: name, run: func(w io.Writer) error { return synccmd.SyncRebase(ctx, []string{work}, opts, w) }}
}

func undoCommands(ctx *kit.Context, work string) []command {
	return []command{
		{name: "undo", run: func(w io.Writer) error { return syncfix.SyncUndo(ctx, work, syncfix.UndoOptions{}, w) }},
		{name: "undo --force", run: func(w io.Writer) error { return syncfix.SyncUndo(ctx, work, syncfix.UndoOptions{Force: true}, w) }},
	}
}

func resumeCommand(ctx *kit.Context, work string) command {
	return command{name: "resume", run: func(w io.Writer) error {
		opts := syncfix.ResumeOptions{}
		opts.Push = syncrun.PushNever
		return syncfix.SyncResume(ctx, work, opts, w)
	}}
}

func upCommand(ctx *kit.Context, work string, opts synccmd.RunOptions) command {
	return command{name: "up", run: func(w io.Writer) error { return synccmd.Up(ctx, work, opts, w) }}
}

// cutAfterS1 leaves what a stack run of an older wt left when it stopped after
// its first layer: the stack's record, and no handover beside it.
func cutAfterS1(t *testing.T, ctx *kit.Context, s *gittest.StackLine, opts synccmd.RunOptions) {
	t.Helper()
	opts.Hooks.AfterMove = stopAfter("s1")
	if _, human, err := synccmdtest.StackRun(t, ctx, gittest.StackTmp, opts); err == nil {
		t.Fatalf("the run was not cut short\n%s", human)
	}
	gitDir, err := wtsync.GitDir(s.Paths[gittest.StackTmp])
	if err != nil {
		t.Fatal(err)
	}
	if err := wtsync.RemovePlan(gitDir); err != nil {
		t.Fatal(err)
	}
}

// A record of a wt from before v0.21.0 stops every command that would act on
// it, which names the file and the release that finishes it, and changes
// nothing. Both doctors name it too.
func TestEveryCommandRefusesARecordOfAnOlderWt(t *testing.T) {
	t.Parallel()
	skipShort(t)
	noPush := synccmdtest.NoAgents()
	noPush.Push = syncrun.PushNever
	steps := synccmdtest.NoAgents()
	steps.Steps = &synccmd.StepsOptions{}
	const line = gittest.StackTmp
	stopped := func(t *testing.T) (*kit.Context, string) {
		ctx, s := synccmdtest.StackLine(t, "conflicts: []\n")
		if _, human, err := synccmdtest.StackRun(t, ctx, line, synccmdtest.NoAgents()); err == nil || !strings.Contains(err.Error(), "needs you") {
			t.Fatalf("err %v, want a handover\n%s", err, human)
		}
		gitDir, err := wtsync.GitDir(s.Paths[line])
		if err != nil {
			t.Fatal(err)
		}
		return ctx, gitDir
	}
	for _, c := range []struct {
		name string
		// older leaves one older record and says where, with the commands to run.
		older func(t *testing.T) (ctx *kit.Context, path, way string, commands []command)
	}{
		{"a stopped run", func(t *testing.T) (*kit.Context, string, string, []command) {
			ctx, gitDir := stopped(t)
			path := wtsync.StatePath(gitDir)
			testkit.OlderRecord(t, path)
			return ctx, path, "wt sync undo " + line, append(undoCommands(ctx, line), resumeCommand(ctx, line),
				stackCommand(ctx, "rebase --stack", line, noPush))
		}},
		{"owed steps beside a stopped run", func(t *testing.T) (*kit.Context, string, string, []command) {
			ctx, _ := stopped(t)
			path := testkit.OwedRecordPath(ctx.Repo.MainRoot, line)
			gittest.WriteFile(t, path, `{"branch":"`+line+`","epoch":1,"steps":[{"step":"./gen.sh"}]}`)
			resume, undo := resumeCommand(ctx, line), undoCommands(ctx, line)[0]
			resume.says, undo.says = "resume or undo its stopped run with that wt first", "undo this run with that wt too"
			return ctx, path, "wt sync steps " + line, []command{resume, undo}
		}},
		{"a kept push beside a stopped run", func(t *testing.T) (*kit.Context, string, string, []command) {
			ctx, _ := stopped(t)
			path := testkit.PushRecordPath(ctx.Repo.MainRoot, line)
			gittest.WriteFile(t, path, `{"branch":"`+line+`","work":"`+line+`","epoch":1,"items":[]}`)
			resume := resumeCommand(ctx, line)
			resume.says = "resume or undo its stopped run with that wt first"
			return ctx, path, "wt sync push " + line + " --stack --forget", []command{resume}
		}},
		{"owed steps of a layer beside a stopped run", func(t *testing.T) (*kit.Context, string, string, []command) {
			ctx, _ := stopped(t)
			path := testkit.OwedRecordPath(ctx.Repo.MainRoot, "s1")
			gittest.WriteFile(t, path, `{"branch":"s1","epoch":1,"steps":[{"step":"./gen.sh"}]}`)
			resume := resumeCommand(ctx, line)
			resume.says = "resume or undo its stopped run with that wt first"
			return ctx, path, "wt sync steps s1", []command{resume}
		}},
		{"owed steps of a layer", func(t *testing.T) (*kit.Context, string, string, []command) {
			ctx, _ := synccmdtest.StackLine(t, "")
			path := testkit.OwedRecordPath(ctx.Repo.MainRoot, "s1")
			gittest.WriteFile(t, path, `{"branch":"s1","epoch":1,"steps":[{"step":"./gen.sh"}]}`)
			look := command{name: "look --stack", run: func(w io.Writer) error {
				return synccmd.Sync(ctx, synccmd.SyncOptions{NoFetch: true, Stack: &synccmd.StackLook{Work: line}}, w)
			}, looks: true}
			return ctx, path, "wt sync steps s1", []command{look, stackCommand(ctx, "rebase --stack", line, noPush)}
		}},
		{"the stack of a stopped run", func(t *testing.T) (*kit.Context, string, string, []command) {
			ctx, _ := stopped(t)
			path := testkit.StackRecordPath(ctx.Repo.MainRoot, 99)
			testkit.OlderRecord(t, path)
			return ctx, path, "wt sync undo " + line, append(undoCommands(ctx, line), resumeCommand(ctx, line))
		}},
		{"the stack of a run cut short", func(t *testing.T) (*kit.Context, string, string, []command) {
			ctx, s := synccmdtest.StackLine(t, "")
			cutAfterS1(t, ctx, s, noPush)
			path := testkit.StackRecordPath(ctx.Repo.MainRoot, 99)
			testkit.OlderRecord(t, path)
			return ctx, path, "wt sync undo " + line, undoCommands(ctx, line)
		}},
		{"owed steps", func(t *testing.T) (*kit.Context, string, string, []command) {
			s := newStepsBase(t, false, "")
			s.rebaseOwed(t)
			path := testkit.OwedRecordPath(s.main, "layer-b")
			testkit.OlderRecord(t, path)
			all := synccmdtest.NoAgents()
			all.Steps = &synccmd.StepsOptions{All: true}
			return s.ctx, path, "wt sync steps layer-b", append(undoCommands(s.ctx, "layer-b"),
				command{name: "steps", run: func(w io.Writer) error { return synccmd.SyncRebase(s.ctx, []string{"layer-b"}, steps, w) }},
				command{name: "steps --all", run: func(w io.Writer) error { return synccmd.SyncRebase(s.ctx, []string{"layer-b"}, all, w) }},
				upCommand(s.ctx, "layer-b", noPush),
				command{name: "rebase", run: func(w io.Writer) error { return synccmd.SyncRebase(s.ctx, []string{"layer-b"}, noPush, w) }})
		}},
		{"a kept push", func(t *testing.T) (*kit.Context, string, string, []command) {
			p, _ := newUnpushedLine(t)
			path := testkit.PushRecordPath(p.ctx.Repo.MainRoot, line)
			testkit.OlderRecord(t, path, "layersRead")
			push := func(name string, opts syncfix.PushLaterOptions) command {
				opts.Push = syncrun.PushAlways
				return command{name: name, run: func(w io.Writer) error { return syncfix.SyncPushLater(p.ctx, line, opts, w) }}
			}
			// The record holds the run undo would take back.
			undo := undoCommands(p.ctx, line)
			for i := range undo {
				undo[i].says = "wt sync undo " + line + " puts everything back; nothing undone"
			}
			return p.ctx, path, "wt sync push " + line + " --stack --forget", append(undo,
				push("push --stack", syncfix.PushLaterOptions{}), push("push --stack --dry-run", syncfix.PushLaterOptions{DryRun: true}),
				push("push --stack --unrecorded", syncfix.PushLaterOptions{Unrecorded: true}),
				stackCommand(p.ctx, "rebase --stack", line, noPush), stackCommand(p.ctx, "steps --stack", line, steps), upCommand(p.ctx, line, noPush))
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			ctx, path, way, commands := c.older(t)
			main := ctx.Repo.MainRoot
			doctors := []command{
				{name: "wt sync doctor", run: func(w io.Writer) error { return synccmd.SyncDoctor(ctx, synccmd.DoctorOptions{}, w) }, looks: true},
				{name: "wt doctor", run: func(w io.Writer) error { _, err := admin.Doctor(ctx, w); return err }, looks: true},
			}
			for _, cmd := range append(doctors, commands...) {
				before := testkit.SyncState(t, main)
				var out strings.Builder
				err := cmd.run(&out)
				if (err == nil) != cmd.looks {
					t.Errorf("%s: err %v", cmd.name, err)
				}
				if err != nil {
					out.WriteString(err.Error())
				}
				for _, want := range []string{filepath.Base(path) + " is from a wt before v0.21.0", "with wt v0.26.0", cmp.Or(cmd.says, way)} {
					if !strings.Contains(out.String(), want) {
						t.Errorf("%s lacks %q:\n%s", cmd.name, want, out.String())
					}
				}
				if diff := testkit.StateDiff(before, testkit.SyncState(t, main)); diff != "" {
					t.Errorf("%s changed:\n%s", cmd.name, diff)
				}
			}
		})
	}
}

// An undo goes ahead beside an older push record that does not hold its run, and
// leaves that record as it is.
func TestUndoLeavesAnOlderPushRecordOfAnotherRun(t *testing.T) {
	t.Parallel()
	skipShort(t)
	p, _ := newUnpushedLine(t)
	main, line := p.ctx.Repo.MainRoot, gittest.StackTmp
	path := testkit.PushRecordPath(main, line)
	record := `{"branch":"` + line + `","work":"` + line + `","epoch":1,"items":[]}`
	gittest.WriteFile(t, path, record)
	var out strings.Builder
	if err := syncfix.SyncUndo(p.ctx, line, syncfix.UndoOptions{}, &out); err != nil {
		t.Fatalf("undo: %v\n%s", err, out.String())
	}
	if got := testkit.GitOut(t, main, "rev-parse", line); got != p.s.Tips[line] {
		t.Errorf("%s is at %s, want %s back", line, got, p.s.Tips[line])
	}
	if b, err := os.ReadFile(path); err != nil || string(b) != record {
		t.Errorf("undo changed the older record: %s %v", b, err)
	}
}

// A resume beside an older record of a layer no worktree has checked out names the
// file to delete, and no wt to go back to.
func TestResumeNamesTheFileOfAnOlderRecordNoCommandReaches(t *testing.T) {
	t.Parallel()
	skipShort(t)
	ctx, s := synccmdtest.StackLine(t, "conflicts: []\n")
	main, line := ctx.Repo.MainRoot, gittest.StackTmp
	testkit.GitIn(t, main, "worktree", "remove", s.Paths["s1"])
	if _, human, err := synccmdtest.StackRun(t, ctx, line, synccmdtest.NoAgents()); err == nil || !strings.Contains(err.Error(), "needs you") {
		t.Fatalf("err %v, want a handover\n%s", err, human)
	}
	path := testkit.OwedRecordPath(main, "s1")
	gittest.WriteFile(t, path, `{"branch":"s1","epoch":1,"steps":[{"step":"./gen.sh"}]}`)
	before := testkit.SyncState(t, main)
	err := resumeCommand(ctx, line).run(io.Discard)
	if err == nil || !strings.HasSuffix(err.Error(), "rm "+wtsync.ShellArg(path)+" drops it; nothing is resumed") {
		t.Errorf("resume: %v", err)
	}
	if diff := testkit.StateDiff(before, testkit.SyncState(t, main)); diff != "" {
		t.Errorf("resume changed:\n%s", diff)
	}
}
