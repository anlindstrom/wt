package wtsync

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/anlindstrom/wt/internal/git"
)

// startRebase runs git rebase with args, which starts one.
func (d *driver) startRebase(env []string, args ...string) error {
	args = rebaseCommand(args...)
	d.trace(args...)
	_, err := gitEnv(d.req.Path, env, nil, args...)
	return err
}

// exited is whether git ended by itself with an error. One cut off says nothing
// of what it did: it may have finished the rebase.
func exited(err error) bool {
	var failed *git.Error
	return errors.As(err, &failed) && failed.Code >= 0
}

// startEdited starts the rebase args ask for with the list p makes of git's
// own. Only git can make that one, so it is started twice: first to copy the
// list out, then to take the edited one. todo is the list git took, "" where it
// took none; gitErr is what git returned; err is why wt gave git no list.
func (d *driver) startEdited(p todoPlan, args []string) (todo string, gitErr, err error) {
	list, gitErr, err := d.copyListOut(args)
	if err != nil {
		return "", nil, err
	}
	// git rebases whatever is checked out, and an equal list says nothing of
	// which branch that is.
	if err := d.checkedOut(); err != nil {
		return "", nil, err
	}
	if list == nil {
		return "", gitErr, nil
	}
	lines, refusal := p.applyTo(parseCommands(list))
	if refusal != "" {
		return "", nil, foldRefusal(d.req.Path, refusal)
	}
	return d.startWithList(args, list, lines, p.edit)
}

// copyListOut is the list git makes for the rebase args ask for, read by an
// editor that copies it and fails: git then ends the rebase before anything
// moves. list is nil where git never got that far.
func (d *driver) copyListOut(args []string) (list []byte, gitErr, err error) {
	dir, cleanup, err := tempDir("wtsync-todo-")
	if err != nil {
		return nil, nil, err
	}
	defer cleanup()
	copied := filepath.Join(dir, "copied")
	env, err := sequenceEditor(dir, replaceFile(shellQuote(copied), `"$1"`)+"; exit 1")
	if err != nil {
		return nil, nil, err
	}
	gitErr = d.startRebase(env, args...)
	if !exited(gitErr) {
		return nil, gitErr, nil
	}
	list, err = os.ReadFile(copied)
	if errors.Is(err, os.ErrNotExist) {
		return nil, gitErr, nil
	}
	return list, nil, err
}

// startWithList starts the rebase args ask for with lines in place of list, or
// not at all where git's list is no longer that one. The commit of edit is
// noted in the directory git has just made, before the list that stops at it.
// The pre-rebase hook ran when list was copied out, and does not run again.
func (d *driver) startWithList(args []string, list []byte, lines []string, edit string) (todo string, gitErr, err error) {
	dir, cleanup, err := tempDir("wtsync-todo-")
	if err != nil {
		return "", nil, err
	}
	defer cleanup()
	edited, err := writeList(dir, lines)
	if err != nil {
		return "", nil, err
	}
	expected, offered := filepath.Join(dir, "expected"), filepath.Join(dir, "offered")
	if err := os.WriteFile(expected, list, 0o600); err != nil {
		return "", nil, err
	}
	take := []string{replaceFile(shellQuote(offered), `"$1"`), "cmp -s " + shellQuote(offered) + " " + shellQuote(expected)}
	if edit != "" {
		take = append(take, fmt.Sprintf(`echo %s > "$(dirname "$1")"/%s`, edit, editMarker))
	}
	take = append(take, replaceFile(`"$1"`, shellQuote(edited)))
	env, err := sequenceEditor(dir, strings.Join(take, " && "))
	if err != nil {
		return "", nil, err
	}
	if gitErr = d.startRebase(env, append([]string{"--no-verify"}, args...)...); gitErr != nil {
		now, err := os.ReadFile(offered)
		switch {
		case errors.Is(err, os.ErrNotExist):
			// A start cut off here can leave a rebase, which drive would put
			// back over what is checked out now.
			return "", gitErr, d.checkedOut()
		case err != nil:
			// Counts only where no rebase is in progress: one has the list.
			gitErr = errors.Join(gitErr, err)
		case !bytes.Equal(now, list):
			return "", nil, errors.New("git's list changed while the rebase was started: the branch or what it goes onto moved; run it again")
		}
	}
	return strings.Join(lines, "\n"), gitErr, nil
}

// markTodo rewrites the rest of the sequencer's list through git's own
// --edit-todo: a break before and an edit in place of every pick that may
// need a version lift, the picks trunk already carries taken out, and a
// break after every pick to check. A list with nothing to mark, drop or
// check is left alone.
func (d *driver) markTodo() error {
	lift, err := planLift(d.req.Path, d.cfg, d.req.target(), d.req.Branch)
	if err != nil {
		return err
	}
	if err := d.planChecks(); err != nil {
		return err
	}
	d.liftMarks = lift.marks
	plan := todoPlan{liftPlan: lift, checks: d.calls.commits, tips: atTips(d.req.EachCommit), targets: d.req.EachCommit == EachTargets, sources: d.calls.sources}
	plan.stops, plan.tail = d.layerStops()
	plan.edit, plan.final = d.editMarks()
	if plan.open, plan.due, plan.folded, err = d.stoppedGroup(); err != nil {
		return err
	}
	if plan.carry, err = d.tipCarry(); err != nil {
		return err
	}
	if d.req.Stack != nil && d.req.Stack.Autosquash {
		if plan.foldEnd, plan.openFolds, err = d.foldsLeft(); err != nil {
			return err
		}
	}
	if !plan.edits() {
		return nil
	}
	dir, err := rebaseDir(d.req.Path)
	if err != nil {
		return err
	}
	list, err := readCommandsWithFoldEnd(dir, todoList)
	if err != nil {
		return err
	}
	lines, refusal := plan.applyTo(list)
	if refusal != "" {
		return foldRefusal(d.req.Path, refusal)
	}
	return byRun.editTodo(d.req.Path, lines)
}

// foldsLeft is, for a list with a fold still to run, the commit that closes a
// group and the folds of the open group already run; "" for a list with none.
func (d *driver) foldsLeft() (end string, open int, err error) {
	dir, err := rebaseDir(d.req.Path)
	if err != nil {
		return "", 0, err
	}
	// The closing line says the group is closed, and one left to run is written
	// again.
	todo, err := readCommandsWithFoldEnd(dir, todoList)
	if err != nil || !slices.ContainsFunc(todo, seqCommand.isFold) {
		return "", 0, err
	}
	done, err := readCommandsWithFoldEnd(dir, doneList)
	if err != nil {
		return "", 0, err
	}
	if end, err = foldEnd(d.req.Path); err != nil {
		return "", 0, err
	}
	return end, openFolds(done), nil
}

// StripMarks takes the run's own stops out of the rest of a rebase's list:
// every break dropped, every edit a pick, the list a plain rebase would
// have, so that a person's own git rebase --continue does not stop where
// the run would have. A list with no such line, or no rebase in progress,
// is left alone. It runs wherever the run lets go of a rebase mid-way: a
// handover, a resume that fails, an interrupt.
func StripMarks(wtPath string) error { return byRun.stripMarks(wtPath) }

// StripMarksOnExit is StripMarks for the handler of a signal.
func StripMarksOnExit(wtPath string) error { return byHandler.stripMarks(wtPath) }

// listEditor is who edits a rebase's list: the run, or the handler of the
// signal that stopped it. The handler is given no temporary directory after
// CloseTempDirs, and no git that writes after git.Interrupt, so it has a
// directory of its own, which it removes before it exits, and says so to git.
type listEditor struct {
	tempDir        func(pattern string) (string, func(), error)
	afterInterrupt bool
}

var (
	byRun     = listEditor{tempDir: tempDir}
	byHandler = listEditor{tempDir: handlerTempDir, afterInterrupt: true}
)

func (e listEditor) stripMarks(wtPath string) error {
	dir, err := rebaseDir(wtPath)
	if err != nil {
		return err
	}
	todo, err := readCommandsWithFoldEnd(dir, todoList)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if !slices.ContainsFunc(todo, func(c seqCommand) bool { return c.name == "break" || c.name == "edit" }) {
		return nil
	}
	// The edit --edit asked for is a person's stop, not the run's: it stays.
	keep, err := readEditMarker(wtPath)
	if err != nil {
		return err
	}
	return e.editTodo(wtPath, withoutStops(todo, keep))
}

// MarksLeft is what a person is told when the run's stops could not be taken
// out of a list it is leaving to them.
func MarksLeft(err error) string {
	return fmt.Sprintf("the rebase's list still carries the run's own break and edit lines (%v): take them out with git rebase --edit-todo before continuing by hand, or wt sync resume handles them", err)
}

// editTodo has git take lines as the rest of the list, through --edit-todo.
func (e listEditor) editTodo(wtPath string, lines []string) error {
	dir, cleanup, err := e.tempDir("wtsync-todo-")
	if err != nil {
		return err
	}
	defer cleanup()
	edited, err := writeList(dir, lines)
	if err != nil {
		return err
	}
	env, err := sequenceEditor(dir, replaceFile(`"$1"`, shellQuote(edited)))
	if err != nil {
		return err
	}
	if _, err := execGit(git.Opts{Dir: wtPath, Env: env, AfterInterrupt: e.afterInterrupt}, rebaseCommand("--edit-todo")...); err != nil {
		return fmt.Errorf("editing the rebase's list: %w", err)
	}
	return nil
}

func writeList(dir string, lines []string) (path string, err error) {
	path = filepath.Join(dir, "edited")
	return path, os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600)
}

// sequenceEditor is the environment of a git rebase that runs command, written
// to dir, as the editor of its list, whose path is the command's $1.
func sequenceEditor(dir, command string) ([]string, error) {
	path := filepath.Join(dir, "editor.sh")
	if err := os.WriteFile(path, []byte(command+"\n"), 0o600); err != nil {
		return nil, err
	}
	return append(slices.Clone(sequencerEnv), "GIT_SEQUENCE_EDITOR=sh "+shellQuote(path)), nil
}

// replaceFile is the shell command that puts a copy of from in to's place, both
// quoted: a copy cut short leaves to as it was.
func replaceFile(to, from string) string {
	return fmt.Sprintf("cp %s %s.wt && mv %s.wt %s", from, to, to, to)
}
