package wtsync

import (
	"cmp"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/anlindstrom/wt/internal/repo"
)

// The last release that reads a record an older wt wrote, from before formats
// were kept; the next one refuses it.
const olderReadThrough = "v0.26.0"

// Older reports a handover an older wt wrote.
func (s State) Older() bool { return s.Format == 0 }

// Older reports a stack record an older wt wrote.
func (r *StackRecord) Older() bool { return r.Format == 0 }

// Older reports an owed record an older wt wrote.
func (o *Owed) Older() bool { return o.Format == 0 }

// Older reports a run an older wt wrote: it did not keep the line's layers,
// how a moved layer it left out stood against its remote, or the remote
// branch a lease was read from. The record's format does not tell: a run this
// build adds to an older record gives the record its own format.
func (run PushRun) Older() bool {
	if !run.KeptLayers() {
		return true
	}
	if slices.ContainsFunc(run.Left, func(l PushLeft) bool { return l.Own == "" && run.moved(l.Branch) }) {
		return true
	}
	return slices.ContainsFunc(run.Items, func(it PushRecordItem) bool { return it.Lease != "" && it.Seen == SeenBranch{} })
}

// OlderRecords is a line for every record an older wt wrote that is still
// there, in the common git dir and in each worktree's: the file, whose run
// it is, and the command that finishes or drops that run. A worktree or a
// record that cannot be read is a line too. It changes nothing.
func OlderRecords(mainRoot string, dirs []WorktreeDir) ([]string, error) {
	ways, unread := worktreeWays(dirs)
	lines := unread
	for _, w := range ways {
		lines = append(lines, w.older()...)
	}
	scan := recordScan{mainRoot: mainRoot, unread: len(unread) > 0, handovers: map[int64]string{}, checkedOut: map[string]bool{}}
	for _, w := range ways {
		if w.st != nil {
			scan.handovers[w.st.Epoch] = w.way
		}
	}
	for _, d := range dirs {
		scan.worktrees = append(scan.worktrees, d.Worktree)
		if !d.IsMain && d.Branch != "" {
			scan.checkedOut[d.Branch] = true
		}
	}
	stack, err := scan.stackRecords()
	if err != nil {
		return nil, err
	}
	push, err := scan.pushRecords()
	if err != nil {
		return nil, err
	}
	owed, err := scan.owedRecords()
	if err != nil {
		return nil, err
	}
	return slices.Concat(lines, stack, push, owed), nil
}

// worktreeWay is a worktree, its handover when it holds one, and the way out
// of what is there.
type worktreeWay struct {
	WorktreeDir
	work string
	st   *State
	way  string
}

// worktreeWays is the way out of each worktree but the main checkout, and a
// line for each whose handover cannot be read.
func worktreeWays(dirs []WorktreeDir) ([]worktreeWay, []string) {
	var ways []worktreeWay
	var lines []string
	for _, d := range dirs {
		if d.IsMain {
			continue
		}
		w := worktreeWay{WorktreeDir: d, work: cmp.Or(d.Branch, d.Path), way: WayOut(Way{Path: d.Path, Rebasing: true})}
		if d.Err != nil {
			lines = append(lines, fmt.Sprintf("%s: %v; its records are not read", w.work, d.Err))
			continue
		}
		st, ok, err := ReadState(d.GitDir)
		if err != nil {
			lines = append(lines, unreadable(err)...)
		}
		if ok {
			w.st, w.work = &st, cmp.Or(st.Work, w.work)
			if w.way, err = HandoverWayOut(d.Path, w.work, st); err != nil {
				lines = append(lines, fmt.Sprintf("%s: %v; its records are not read", w.work, err))
				continue
			}
		}
		ways = append(ways, w)
	}
	return ways, lines
}

// older is the lines for w's handover and for a rebase there an older wt
// stopped, which a person gets out of the same way.
func (w worktreeWay) older() []string {
	var lines []string
	if w.st != nil && w.st.Older() {
		lines = append(lines, older(StatePath(w.GitDir), "the handover of "+w.work, w.way))
	}
	start, err := layerStartPath(w.Path)
	if err != nil {
		return append(lines, fmt.Sprintf("%s: %v; its rebase is not read", w.work, err))
	}
	if _, err := os.Stat(start); err == nil {
		lines = append(lines, older(start, "the rebase of "+w.work, w.way))
	}
	return lines
}

// recordScan reads the records of the common git dir, knowing the way out of
// each handover's run, by epoch, and which branches a worktree has checked
// out: a command that names a record's line reaches it only through one.
type recordScan struct {
	mainRoot   string
	handovers  map[int64]string
	checkedOut map[string]bool
	worktrees  repo.Worktrees
	// unread is that a worktree's records could not be read, so handovers may
	// lack one.
	unread bool
}

// stackRecords is the lines for the stack records an older wt wrote: a run
// with a handover is left the way its handover is, any other by undo where undo
// takes back that very run, and by deleting its file where it does not.
func (s recordScan) stackRecords() ([]string, error) {
	epochs, err := stackRecordEpochs(s.mainRoot)
	if err != nil {
		return nil, err
	}
	all, err := ListSafety(s.mainRoot)
	if err != nil {
		return nil, err
	}
	var lines []string
	for _, epoch := range epochs {
		rec, ok, err := ReadStackRecord(s.mainRoot, epoch)
		if err != nil {
			lines = append(lines, unreadable(err)...)
			continue
		}
		if !ok || !rec.Older() {
			continue
		}
		path, err := stackRecordPath(s.mainRoot, epoch)
		if err != nil {
			return nil, err
		}
		work := cmp.Or(rec.Work, rec.Branch)
		way, held := s.handovers[epoch]
		if !held {
			by, err := undoReaches(s.mainRoot, all, epoch, rec.Branch, s.worktrees)
			switch {
			case err != nil:
				return nil, err
			case by != "":
				way = UndoCommand(by) + " puts the line back"
			case s.unread:
				way = "no wt sync undo takes back its run; a worktree's records are not read, so keep it until they are"
			default:
				way = "it is left over, for no wt sync undo takes back its run: rm " + ShellArg(path) + " drops it"
			}
		}
		lines = append(lines, older(path, fmt.Sprintf("the record of %s on %s", RunRef{Epoch: epoch}.Name(), work), way))
	}
	return lines, nil
}

// pushRecords is the lines for the push records holding a run an older wt
// wrote. The push refuses a run that did not keep the line's layers, and
// pushes any other.
func (s recordScan) pushRecords() ([]string, error) {
	branches, err := recordNames(s.mainRoot, pushRecordDir)
	if err != nil {
		return nil, err
	}
	var lines []string
	for _, branch := range branches {
		rec, ok, err := ReadPushRecord(s.mainRoot, branch)
		if err != nil {
			lines = append(lines, unreadable(err)...)
			continue
		}
		if !ok {
			continue
		}
		var runs []string
		pushes := true
		for _, run := range rec.Runs() {
			if run.Older() {
				runs = append(runs, RunRef{Epoch: run.Epoch, Time: run.Written, Unrecorded: run.Unrecorded}.Name())
			}
			pushes = pushes && run.KeptLayers()
		}
		if len(runs) == 0 {
			continue
		}
		path, err := pushRecordPath(s.mainRoot, branch)
		if err != nil {
			return nil, err
		}
		work := cmp.Or(rec.Work, rec.Branch)
		way := StackPushCommand(work, "--forget") + " drops it, every run in it; the push refuses a run that did not keep the line's layers"
		if pushes {
			way = StackPushCommand(work) + " pushes it, or " + StackPushCommand(work, "--forget") + " drops it, every run in it"
		}
		lines = append(lines, older(path, "the push record of "+work+", for "+strings.Join(runs, ", "), s.reached(path, rec.Branch, way)))
	}
	return lines, nil
}

// owedRecords is the lines for the owed records an older wt wrote: a run of
// wt sync steps writes the branch's record anew.
func (s recordScan) owedRecords() ([]string, error) {
	branches, err := recordNames(s.mainRoot, owedDir)
	if err != nil {
		return nil, err
	}
	var lines []string
	for _, branch := range branches {
		o, err := ReadOwed(s.mainRoot, branch)
		if err != nil {
			lines = append(lines, unreadable(err)...)
			continue
		}
		if o == nil || !o.Older() {
			continue
		}
		path, err := owedPath(s.mainRoot, branch)
		if err != nil {
			return nil, err
		}
		lines = append(lines, older(path, "the steps "+branch+" owes", s.reached(path, branch, StepsCommand(branch)+" runs them")))
	}
	return lines, nil
}

// reached is way for the record at path of branch's line while a worktree has
// that branch checked out; with none, no command reaches the record, and the
// way is to delete it.
func (s recordScan) reached(path, branch, way string) string {
	if s.checkedOut[branch] {
		return way
	}
	return "no worktree has " + branch + " checked out for a command to reach it: rm " + ShellArg(path) + " drops it"
}

// older is the line for the record at file, which is what, and the way out
// of its run.
func older(file, what, way string) string {
	return fmt.Sprintf("%s: %s, from an older wt; a wt after %s refuses it: %s", file, what, olderReadThrough, way)
}

// unreadable is the line for a record that could not be read; none for one a
// newer wt wrote, which is no older wt's.
func unreadable(err error) []string {
	var newer *NewerError
	if errors.As(err, &newer) {
		return nil
	}
	return []string{err.Error() + "; which wt wrote it is not known"}
}
