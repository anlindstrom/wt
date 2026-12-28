package synccmdtest

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/anlindstrom/wt/internal/commands/kit"
	"github.com/anlindstrom/wt/internal/commands/synccmd"
	"github.com/anlindstrom/wt/internal/commands/syncrun"
	"github.com/anlindstrom/wt/internal/commands/testkit"
	"github.com/anlindstrom/wt/internal/gittest"
)

// StackYAML is what StackLine declares on trunk: the owned-line rule that
// resolves s3's bump of v.txt against trunk's.
const StackYAML = "conflicts:\n  - paths: [v.txt]\n    strategy: owned-line\n    line: '^\\d'\n    rule: max-plus-patch\n"

// StackLine is gittest's StackLine in a repository wt opens, with yaml
// declared on trunk (StackYAML when empty).
func StackLine(t *testing.T, yaml string) (*kit.Context, *gittest.StackLine) {
	t.Helper()
	if yaml == "" {
		yaml = StackYAML
	}
	ctx, s, move := LineTemplate(t, "StackLine "+yaml, 0, func(main, wtDir string, _ []string) *gittest.StackLine {
		return gittest.BuildStackLine(t, main, wtDir, yaml)
	})
	return ctx, s.CopyAt(t, move)
}

// OpenLine is the setup every line fixture shares: a committed repository
// with its hooks path pinned, a directory for the worktrees with its symlinks
// resolved, build to put the line there (a gittest constructor), and the
// repository opened the way wt opens it. It returns the context and the
// main checkout.
func OpenLine(t *testing.T, build func(main, wtDir string)) (*kit.Context, string) {
	t.Helper()
	parent, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	wtDir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	main := lineRepo(t, parent)
	build(main, wtDir)
	return OpenMain(t, main), main
}

// LineTemplate is OpenLine for a line many tests build the same way: the
// test binary builds it once, as key, and each test opens a copy of its own
// (gittest.Template, which says what build may not do). build is given the
// main checkout, the directory for the worktrees and extra more directories,
// for a remote or a log, and returns what a test needs to know of the line:
// its paths are the template's, which the caller maps with the move.
func LineTemplate[S any](t *testing.T, key string, extra int, build func(main, wtDir string, more []string) S) (*kit.Context, S, gittest.Move) {
	t.Helper()
	s, dirs, move := gittest.Template(t, key, 2+extra, func(dirs []string) S {
		return build(lineRepo(t, dirs[0]), dirs[1], dirs[2:])
	})
	return OpenMain(t, filepath.Join(dirs[0], "demo")), s, move
}

func lineRepo(t *testing.T, parent string) string {
	t.Helper()
	main := testkit.CommittedRepoIn(t, parent, testkit.MinimalConf)
	testkit.GitIn(t, main, "config", "core.hooksPath", filepath.Join(main, ".git", "hooks"))
	return main
}

// OpenMain opens the repository of the main checkout the way wt opens it.
func OpenMain(t *testing.T, main string) *kit.Context {
	t.Helper()
	ctx, err := kit.Open(main, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	return ctx
}

// StackRun runs wt sync rebase <work> --stack --json with opts and returns
// its checked result and what it printed for a person.
func StackRun(t *testing.T, ctx *kit.Context, work string, opts synccmd.RunOptions) (syncrun.RunResult, string, error) {
	t.Helper()
	var out, human bytes.Buffer
	command := "sync rebase"
	if opts.Steps != nil {
		command = "sync steps"
	}
	opts.Journal = syncrun.NewSyncRunJournal(&out, command)
	if opts.Stack == nil {
		opts.Stack = &synccmd.StackOptions{}
	}
	err := synccmd.SyncRebase(ctx, []string{work}, opts, &human)
	return DecodeSyncRun(t, out.Bytes()), human.String(), err
}

// Participant is the run's row for branch.
func Participant(t *testing.T, r syncrun.RunResult, branch string) *syncrun.SyncParticipant {
	t.Helper()
	for _, p := range r.Worktrees {
		if p.Branch == branch {
			return p
		}
	}
	t.Fatalf("no row for %s in %+v", branch, r.Worktrees)
	return nil
}

// FoldLine is gittest's FoldLine in a repository wt opens, with yaml
// declared on trunk.
func FoldLine(t *testing.T, yaml string) (*kit.Context, *gittest.FoldLine) {
	t.Helper()
	ctx, s, move := LineTemplate(t, "FoldLine "+yaml, 0, func(main, wtDir string, _ []string) *gittest.FoldLine {
		return gittest.NewFoldLine(t, main, wtDir, yaml)
	})
	return ctx, s.CopyAt(move)
}

// WriteFakeDocker puts a docker that answers docker info in dir, for a child
// process whose step needs docker: the child's PATH starts with dir. A test
// that runs wt in its own process gives the run a docker through opts.Probes
// instead (DockerUp), and changes nothing the test binary shares.
func WriteFakeDocker(t *testing.T, dir string) {
	t.Helper()
	gittest.WriteExecutable(t, filepath.Join(dir, "docker"), "#!/bin/sh\nexit 0\n")
}

// CheckedLine is StackLine with an each_commit step on trunk running
// bin/check.sh, which appends the subject it ran at to the returned log and
// fails at every commit that has b1.txt until a commit has fix.txt: the shape
// of a line whose early commits do not pass a check that its tip does. The
// file logPath+".pass", when it exists, makes the script pass at every commit.
func CheckedLine(t *testing.T) (ctx *kit.Context, s *gittest.StackLine, logPath string) {
	t.Helper()
	return CheckedLineWith(t, "each_commit:\n  - run: bin/check.sh\n")
}

// CheckedLineWith is CheckedLine with its own each_commit declaration.
func CheckedLineWith(t *testing.T, eachCommit string) (ctx *kit.Context, s *gittest.StackLine, logPath string) {
	t.Helper()
	return CheckedLineYAML(t, StackYAML+eachCommit)
}

// CheckedLineYAML is CheckedLine with the whole declaration its own.
func CheckedLineYAML(t *testing.T, yaml string) (ctx *kit.Context, s *gittest.StackLine, logPath string) {
	t.Helper()
	logPath = filepath.Join(t.TempDir(), "checked.log")
	ctx, s = StackLine(t, yaml)
	main := ctx.Repo.MainRoot
	script := "#!/bin/sh\ngit log -1 --format=%s >> '" + logPath + "'\n" +
		"if [ -f b1.txt ] && [ ! -f fix.txt ] && [ ! -f '" + logPath + ".pass' ]; then echo 'b1.txt needs fix.txt'; exit 1; fi\n"
	if err := os.MkdirAll(filepath.Join(main, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(main, "bin", "check.sh"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	testkit.GitIn(t, main, "add", "-A")
	testkit.GitIn(t, main, "commit", "-q", "--no-verify", "-m", "chore: add the check script")
	testkit.GitIn(t, main, "fetch", "-q", "origin")
	return ctx, s, logPath
}

// CheckedSubjects is the subjects a CheckedLine's script ran at, in order.
func CheckedSubjects(t *testing.T, logPath string) []string {
	t.Helper()
	raw, err := os.ReadFile(logPath)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	return lines(string(raw))
}

func lines(s string) []string {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil
	}
	return strings.Split(s, "\n")
}

// ContextYAML is what ContextLine declares on trunk: a check of every
// commit that fails on a marker file.
const ContextYAML = "each_commit:\n  - run: test ! -e broken.marker\n"

// ContextLine is gittest's ContextLine in a repository wt opens, with
// ContextYAML declared on trunk; both adds its second fixup.
func ContextLine(t *testing.T, both bool) (*kit.Context, *gittest.ContextLine) {
	t.Helper()
	var s *gittest.ContextLine
	ctx, _ := OpenLine(t, func(main, wtDir string) { s = gittest.NewContextLine(t, main, wtDir, ContextYAML, both) })
	return ctx, s
}

// SignatureLine is gittest's SignatureLine in a repository wt opens, with
// an each_commit check on trunk that fails where FooTest.java calls make(x)
// as Foo.java no longer takes it, and otherwise appends the subject it
// passed at to the returned log.
func SignatureLine(t *testing.T) (ctx *kit.Context, s *gittest.SignatureLine, logPath string) {
	t.Helper()
	logPath = filepath.Join(t.TempDir(), "checked.log")
	yaml := "each_commit:\n  - run: |\n" +
		"      if grep -q 'make(x, extra)' Foo.java && grep -q 'make(x);' FooTest.java; then exit 1; fi\n" +
		"      git log -1 --format=%s >> '" + logPath + "'\n"
	ctx, _ = OpenLine(t, func(main, wtDir string) { s = gittest.NewSignatureLine(t, main, wtDir, yaml) })
	return ctx, s, logPath
}

// MoveLine is gittest's MoveLine in a repository wt opens, with an
// each_commit step on trunk that appends the subject it ran at to the
// returned log; between makes the commit between target and source change
// the part's context, and move puts the move! commit at the top.
func MoveLine(t *testing.T, between, move bool) (ctx *kit.Context, s *gittest.MoveLine, logPath string) {
	t.Helper()
	return moveLine(t, gittest.MoveShape{Between: between, Move: move}, "each_commit:\n  - run: "+LoggedCheck+"\n")
}

// MoveLineForLook is MoveLine with its move! commit, built for one test, the
// check logging to a file of the test's: a --each-commit=targets look runs
// the checks in a scratch repository, and what is logged in its git dir goes
// with it.
func MoveLineForLook(t *testing.T) (ctx *kit.Context, s *gittest.MoveLine, logPath string) {
	t.Helper()
	logPath = filepath.Join(t.TempDir(), "checked.log")
	yaml := "each_commit:\n  - run: git log -1 --format=%s >> '" + logPath + "'\n"
	ctx, _ = OpenLine(t, func(main, wtDir string) { s = gittest.NewMoveLine(t, main, wtDir, yaml, false, true) })
	return ctx, s, logPath
}

// MoveLineShaped is MoveLine with gittest's shape. paths, when not empty, is
// the check's paths list, as YAML; failOnce makes the check fail the first
// time it runs and pass after.
func MoveLineShaped(t *testing.T, shape gittest.MoveShape, paths string, failOnce bool) (ctx *kit.Context, s *gittest.MoveLine, logPath string) {
	t.Helper()
	yaml := "each_commit:\n  - run: |\n      git log -1 --format=%s" + appendTo(checksLog) + "\n"
	if shape.LiftAtSource {
		yaml = StackYAML + yaml
	}
	if failOnce {
		yaml += "      failed=\"$(git rev-parse --path-format=absolute --git-path " + checksLog + ").failed\"\n" +
			"      if [ ! -f \"$failed\" ]; then touch \"$failed\"; echo 'fails once'; exit 1; fi\n"
	}
	if paths != "" {
		yaml += "    paths: " + paths + "\n"
	}
	return moveLine(t, shape, yaml)
}

// moveLine is the template of the move line of shape and yaml, whose check
// logs in the git dir, and the test's copy of it.
func moveLine(t *testing.T, shape gittest.MoveShape, yaml string) (ctx *kit.Context, s *gittest.MoveLine, logPath string) {
	t.Helper()
	ctx, built, move := LineTemplate(t, fmt.Sprintf("MoveLine %#v %q", shape, yaml), 0, func(main, wtDir string, _ []string) *gittest.MoveLine {
		return gittest.NewMoveLineShaped(t, main, wtDir, yaml, shape)
	})
	return ctx, built.CopyAt(move), CheckLog(ctx)
}

// CheckLog is the file LoggedCheck writes to in ctx's repository.
func CheckLog(ctx *kit.Context) string {
	return filepath.Join(ctx.Repo.MainRoot, ".git", checksLog)
}
