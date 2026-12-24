package wtsync

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/anlindstrom/wt/internal/repo"
)

// StepsRecord writes down, for a run whose rebase is done, what it still has to
// do, before it does it. A run stopped anywhere is finished by wt sync steps, or
// taken back by undo, from what is on disk.
type StepsRecord struct {
	MainRoot string
	// Owed is what is written: the steps not yet done, and the tip wt last left
	// the branch at. The layers' steps still owed are in it from the start.
	Owed Owed
	// Found is where a wt sync steps run found the branch, "" for any other run.
	Found string
	// Keep leaves the owed record as it is, for a wt sync steps run over a line
	// that moved since the run that owes.
	Keep bool
	// Handover, for a --stack run, is what wt sync resume takes the run up from
	// until its layers are settled; nil for a branch alone.
	Handover *SettleHandover
	// Wrote, when set, runs after each write, for a test to stop the run there.
	Wrote func(stage string)
}

// Where Wrote is called: before the first write, then after each, in the order
// they are made.
const (
	WroteNothing    = "nothing"    // the rebase is done
	WroteHandover   = "handover"   // a --stack run's handover holds what the next writes will say
	WroteCleared    = "cleared"    // the push record says an earlier owed record goes
	WroteBefore     = "before"     // that record is kept for undo
	WroteOwed       = "owed"       // the owed record holds every step that is due
	WroteResult     = "result"     // the result ref is at the rebased tip
	WroteBelow      = "below"      // the branches below are moved, and out of the owed record
	WroteCommitting = "committing" // the commit a step is about to make is written down
	WroteCommit     = "commit"     // git made it
	WroteMoved      = "moved"      // the result ref is at it
	WroteMarked     = "marked"     // the push record says the owing run's record gets shorter
	WroteDone       = "done"       // the step is out of the owed record
)

func (r *StepsRecord) wrote(stage string) {
	if r.Wrote != nil {
		r.Wrote(stage)
	}
}

// Begin writes down the steps that are due, before the first of them runs, and
// pins the rebased tip as the run's result.
func (r *StepsRecord) Begin(due []OwedStep) error {
	r.wrote(WroteNothing)
	r.Owed.Steps = append(r.Owed.Steps, due...)
	if err := r.handOver(); err != nil {
		return err
	}
	return r.begin()
}

func (r *StepsRecord) begin() error {
	if !r.Keep {
		if err := r.replaceEarlier(); err != nil {
			return err
		}
		if err := WriteOwed(r.MainRoot, &r.Owed); err != nil {
			return err
		}
		r.wrote(WroteOwed)
	}
	if err := WriteResult(r.MainRoot, r.Owed.Branch, r.Owed.Tip, r.Owed.By); err != nil {
		return err
	}
	r.wrote(WroteResult)
	return nil
}

// handOver writes what the owed record is to hold to the handover, ahead of the
// record itself: a step the handover no longer lists is done, whatever the record
// still says.
func (r *StepsRecord) handOver() error {
	if r.Handover == nil {
		return nil
	}
	if err := r.Handover.write(r.Owed, r.Found, r.Keep); err != nil {
		return fmt.Errorf("the handover for wt sync resume: %w", err)
	}
	r.wrote(WroteHandover)
	return nil
}

// replaceEarlier readies the owed record of an earlier run to be written over.
// The push record is marked first: an undo of this run would bring back tips that
// lack the output of the steps it held. A wt sync steps run that left the line
// where it found it has nothing to undo there. The record is kept for that undo.
func (r *StepsRecord) replaceEarlier() error {
	was, err := ReadOwed(r.MainRoot, r.Owed.Branch)
	if err != nil || was == nil || was.By == r.Owed.By {
		return err
	}
	if len(was.Steps) > 0 && r.Owed.Tip != r.Found {
		if err := MarkOwedCleared(r.MainRoot, r.Owed.Branch, was.Epoch, r.Owed.By); err != nil {
			return err
		}
		r.wrote(WroteCleared)
	}
	if err := keepOwedBefore(r.MainRoot, was, r.Owed.By); err != nil {
		return err
	}
	r.wrote(WroteBefore)
	return nil
}

// MovedBelow takes the branches below out of what is owed, once they are moved.
func (r *StepsRecord) MovedBelow() error {
	r.Owed.Unmoved = nil
	if err := WriteOwed(r.MainRoot, &r.Owed); err != nil {
		return err
	}
	r.wrote(WroteBelow)
	return nil
}

// committing writes down the commit step is about to make.
func (r *StepsRecord) committing(step string, c pendingCommit) error {
	if r == nil {
		return nil
	}
	r.Owed.Committing = &OwedCommit{Step: step, pendingCommit: c}
	if err := r.handOver(); err != nil || r.Keep {
		return err
	}
	if err := WriteOwed(r.MainRoot, &r.Owed); err != nil {
		return err
	}
	r.wrote(WroteCommitting)
	return nil
}

// committed records the commit step made, now the branch's tip, and that the
// step is done.
func (r *StepsRecord) committed(step, tip string) error {
	if r == nil {
		return nil
	}
	r.wrote(WroteCommit)
	r.Owed.Tip, r.Owed.Committing = tip, nil
	r.drop(step)
	if err := r.handOver(); err != nil {
		return err
	}
	if err := WriteResult(r.MainRoot, r.Owed.Branch, tip, r.Owed.By); err != nil {
		return err
	}
	r.wrote(WroteMoved)
	if !r.Keep && r.Owed.Epoch != r.Owed.By {
		if err := MarkOwedCleared(r.MainRoot, r.Owed.Branch, r.Owed.Epoch, r.Owed.By); err != nil {
			return err
		}
		r.wrote(WroteMarked)
	}
	return r.shorten()
}

// done takes step, which changed nothing, out of what is owed.
func (r *StepsRecord) done(step string) error {
	if r == nil {
		return nil
	}
	r.drop(step)
	if err := r.handOver(); err != nil {
		return err
	}
	return r.shorten()
}

func (r *StepsRecord) drop(step string) {
	if i := r.index(step); i >= 0 {
		r.Owed.Steps = slices.Delete(r.Owed.Steps, i, i+1)
	}
}

// shorten writes the owed record once a step is out of it.
func (r *StepsRecord) shorten() error {
	if r.Keep {
		return nil
	}
	if err := WriteOwed(r.MainRoot, &r.Owed); err != nil {
		return err
	}
	r.wrote(WroteDone)
	return nil
}

// notDone writes down why each step of ran that is still owed was not done.
func (r *StepsRecord) notDone(ran []DeferredResult) error {
	if r == nil {
		return nil
	}
	r.Owed.Committing = nil
	for _, d := range ran {
		if i := r.index(d.Step.Run); i >= 0 && (d.Err != nil || d.Blocked != "") {
			r.Owed.Steps[i].Why = d.owedWhy()
		}
	}
	if err := r.handOver(); err != nil || r.Keep {
		return err
	}
	return WriteOwed(r.MainRoot, &r.Owed)
}

// index is where the step after the rebase is in what is owed, -1 when it is not.
func (r *StepsRecord) index(step string) int {
	return slices.IndexFunc(r.Owed.Steps, func(s OwedStep) bool { return s.Layer == "" && s.Step == step })
}

// SettleOwed finishes, under the lock of branch's worktree, the writes a run or an
// undo of it was stopped between: the run's result ref, a commit it had written
// down and git made, and the owed record an undo puts back. It returns what is owed
// after that, nil for nothing.
func SettleOwed(mainRoot, branch string) (*Owed, error) {
	if err := settleUndo(mainRoot, branch); err != nil {
		return nil, err
	}
	o, err := ReadOwed(mainRoot, branch)
	if err != nil || o == nil || o.By == 0 {
		return o, err
	}
	tip, ok, err := resolveRev(mainRoot, "refs/heads/"+branch)
	if err != nil || !ok {
		return o, err
	}
	if c := o.Committing; c != nil {
		made, err := c.is(mainRoot, tip)
		if err != nil || !made {
			return o, err
		}
		r := &StepsRecord{MainRoot: mainRoot, Owed: *o}
		if err := r.committed(c.Step, tip); err != nil {
			return nil, err
		}
		return ReadOwed(mainRoot, branch)
	}
	if _, pinned, err := ResultTip(mainRoot, branch, o.By); err != nil || pinned || tip != o.Tip {
		return o, err
	}
	return o, WriteResult(mainRoot, branch, tip, o.By)
}

// stoppedAtOwnTip says whether tip is where the run of s left its branch while
// its steps were under way: the tip its owed record holds, or the one commit past
// it, or past want, that the record wrote down before git made it. handed is what
// the handover of a --stack run says the record holds, nil for none: it is written
// first. committing is the step whose commit was written down when tip is another
// commit in its place.
func stoppedAtOwnTip(mainRoot string, s Safety, handed *Owed, want, tip string) (own bool, committing string, err error) {
	o := handed
	if o == nil {
		o, err = ReadOwed(mainRoot, s.Branch)
	}
	if err != nil || o == nil || o.By != s.Epoch {
		return false, "", err
	}
	c := o.Committing
	if tip == o.Tip || c == nil || c.Parent != want && c.Parent != o.Tip {
		return tip == o.Tip, "", nil
	}
	if own, err = c.is(mainRoot, tip); err != nil || own {
		return own, "", err
	}
	parent, _, err := resolveRev(mainRoot, tip+"^")
	if parent == c.Parent {
		committing = c.Step
	}
	return false, committing, err
}

// CutShort says whether the newest run of branch was stopped once its rebase had
// moved the branch and before it wrote down what it still had to do: nothing
// tells which steps those were.
func CutShort(mainRoot, branch string) (bool, error) {
	s, ok, err := LatestSafety(mainRoot, branch)
	if err != nil || !ok {
		return false, err
	}
	return cutShort(mainRoot, s)
}

func cutShort(mainRoot string, s Safety) (bool, error) {
	branch := s.Branch
	tip, ok, err := resolveRev(mainRoot, "refs/heads/"+branch)
	if err != nil || !ok || tip == s.Tip {
		return false, err
	}
	if _, pinned, err := ResultTip(mainRoot, branch, s.Epoch); err != nil || pinned {
		return false, err
	}
	if o, err := ReadOwed(mainRoot, branch); err != nil || o != nil && o.By == s.Epoch {
		return false, err
	}
	// Commits made since a rebase that did not come to anything are nothing the
	// run left: its own finished from where it found the branch, or from the
	// commit it had fast-forwarded it to.
	from, _, err := ForwardTip(mainRoot, branch, s.Epoch)
	if err != nil {
		return false, err
	}
	from = cmp.Or(from, s.Tip)
	log, err := readReflog(mainRoot, branch)
	if err != nil {
		under, err := isAncestor(mainRoot, s.Tip, tip)
		return !under, err
	}
	for _, e := range slices.Backward(log) {
		if e.rebaseFinished() && e.old == from {
			return true, nil
		}
		if e.new == from {
			return false, nil
		}
	}
	return false, nil
}

// stoppedRun is where the last run of a branch was stopped after its rebase.
type stoppedRun struct {
	// cut is CutShort's.
	cut bool
	// onOld is, for a cut run, the branches in no worktree on the line it found. It
	// was to move them, or to leave them: nothing says which, but for a stack's run
	// told to leave them, which has none here.
	onOld []string
	// unmoved is what the run was to move and had not yet, "" for nothing: only the
	// rebase moves it, so nothing but undo takes the run up.
	unmoved string
	// later says an undo that was itself undone came after the run, so undo no
	// longer reaches it.
	later bool
}

// readStopped reads where the last run of the worktree wt was stopped. A worktree
// in a rebase, with a handover or with a run still at work says itself where it
// stands.
func readStopped(mainRoot string, wt repo.Worktree) (r stoppedRun, err error) {
	gitDir, err := GitDir(wt.Path)
	if err != nil {
		return r, err
	}
	if held, err := HasPlan(gitDir); err != nil || held {
		return r, err
	}
	if busy, err := RebaseInProgress(wt.Path); err != nil || busy {
		return r, err
	}
	if l, ok, err := ReadLock(gitDir); err != nil || ok && ProcessRunning(l.PID, l.Started) {
		return r, err
	}
	o, err := ReadOwed(mainRoot, wt.Branch)
	if err != nil {
		return r, err
	}
	if err := RefuseOlderPending(mainRoot, wt.Branch); err != nil {
		return r, err
	}
	s, ok, err := LatestSafety(mainRoot, wt.Branch)
	if err != nil || !ok {
		return r, err
	}
	if r.cut, err = cutShort(mainRoot, s); err != nil {
		return r, err
	}
	if _, stack, err := unsettledStack(mainRoot, s); err != nil {
		return r, err
	} else if stack {
		r.unmoved = "the layers of its stack"
		return r, nil
	}
	if r.cut && IsAlone(mainRoot, s.Epoch) {
		return r, nil
	}
	if r.cut {
		r.onOld, err = onOldLine(mainRoot, s, true)
		return r, err
	}
	if o == nil || len(o.Unmoved) == 0 {
		return r, nil
	}
	r.later = o.By != s.Epoch
	s.Ref = SafetyRef(s.Branch, o.By)
	if s.Tip, ok, err = resolveRev(mainRoot, s.Ref); err != nil || !ok {
		return r, err
	}
	below, err := onOldLine(mainRoot, s, false)
	// A branch moved or deleted by hand since is none the run left.
	below = slices.DeleteFunc(below, func(b string) bool { return !slices.Contains(o.Unmoved, b) })
	r.unmoved = strings.Join(below, ", ")
	return r, err
}

// onOldLine is the branches at a commit the run of s replayed: on the line it
// found, and not on the one its branch is at now. loose is only those in no
// worktree.
func onOldLine(mainRoot string, s Safety, loose bool) ([]string, error) {
	out, err := gitEnv(mainRoot, nil, nil, "for-each-ref", "--format=%(refname:lstrip=2) %(worktreepath)",
		"--merged="+s.Tip, "--no-merged=refs/heads/"+s.Branch, "refs/heads/")
	if err != nil {
		return nil, err
	}
	var names []string
	for _, l := range strings.Split(out, "\n") {
		if name, at, _ := strings.Cut(l, " "); name != "" && (at == "" || !loose) {
			names = append(names, name)
		}
	}
	return names, nil
}

// refusal is why nothing but undo takes up the run r of work, "" when something
// else does.
func (r stoppedRun) refusal(work string) string {
	if r.unmoved == "" {
		return ""
	}
	left := fmt.Sprintf("the last run of %s was stopped before it had moved %s", work, r.unmoved)
	if r.later {
		return left + ": move or delete what it left by hand, then run this again"
	}
	return fmt.Sprintf("%s: %s, then run the rebase again", left, WayOut(Way{Work: work, Result: !r.cut, Moved: r.cut}))
}

// StoppedBeforeMoves is why the last run of the worktree wt, which work names, is
// to be undone before another: it was stopped before it had moved every branch it
// moves. "" when it was not.
func StoppedBeforeMoves(mainRoot string, cfg *Config, wt repo.Worktree, work string) (string, error) {
	r, err := readStopped(mainRoot, wt)
	return r.refusal(work), OwedWayOut(cfg, work, err)
}

// LeftOnOldLine is, when the last run of the worktree wt was stopped before it
// wrote down which branches it moves, those that may have been among them.
func LeftOnOldLine(mainRoot string, wt repo.Worktree) ([]string, error) {
	r, err := readStopped(mainRoot, wt)
	return r.onOld, err
}

// StrandedNote says what moves the branches LeftOnOldLine named for work, as long
// as no other run of it has started.
func StrandedNote(work string, stranded []string) string {
	// The command first: the overview cuts a long note.
	return fmt.Sprintf("only %s and a new run move what a stopped run left: %s", workCommand("undo --force", work), strings.Join(stranded, ", "))
}

func areStill(names []string) string {
	verb := " is"
	if len(names) > 1 {
		verb = " are"
	}
	return strings.Join(names, ", ") + verb
}

// StoppedAfterRebase is why wt sync steps cannot finish the last run of the
// worktree wt, which work names: it was stopped before it wrote down its steps, or
// before it had moved every branch it moves. "" when it can. all is whether every
// step is asked for, which needs no record of them.
func StoppedAfterRebase(mainRoot string, cfg *Config, wt repo.Worktree, work string, all bool) (string, error) {
	r, err := readStopped(mainRoot, wt)
	if err != nil {
		return "", OwedWayOut(cfg, work, err)
	}
	if why := r.refusal(work); why != "" || all || !r.cut {
		return why, nil
	}
	why := fmt.Sprintf("the last run of %s was stopped after its rebase, before it wrote down the steps it still had to run: %s",
		work, WayOut(Way{Work: work, Moved: true, Steps: declaresSteps(cfg)}))
	if len(r.onOld) > 0 {
		why += fmt.Sprintf("; %s still at the commits it found, which only the rebase moves", areStill(r.onOld))
	}
	return why, nil
}

func declaresSteps(cfg *Config) bool { return cfg != nil && len(cfg.Defer) > 0 }

// unsettledStack is the record of the run of s when it was a stack's, stopped
// before the layers it was to move were settled.
func unsettledStack(mainRoot string, s Safety) (*StackRecord, bool, error) {
	rec, ok, err := ReadStackRecord(mainRoot, s.Epoch)
	return rec, ok && rec.Branch == s.Branch && !rec.Settled && !IsAlone(mainRoot, s.Epoch), err
}

// OwedWayOut is err, with the way out when it is that the file saying what the last
// run of work left owed is damaged or another branch's: no run starts there until
// it is gone.
func OwedWayOut(cfg *Config, work string, err error) error {
	var unread *OwedUnread
	if !errors.As(err, &unread) {
		return err
	}
	then := ""
	if declaresSteps(cfg) {
		then = "; what it says is owed is not known then, and " + everyStepCommand(work) + " runs every step"
	}
	return fmt.Errorf("what its last run left owed cannot be read: %w; move that file away and run this again%s", err, then)
}

// LeftByStep follows a refusal of work's worktree, on branch, for its uncommitted
// changes, when its last run was stopped in a step: they may be that step's
// output, and wt does not guess. "" when no run was. st is the handover of a
// --stack run there, the zero State for none: a commit would move its line.
func LeftByStep(mainRoot, branch, work string, st State) string {
	if st.Settle != nil {
		if step := st.Settle.Record.StoppedAt(); step != "" {
			return fmt.Sprintf("; the last run was stopped while it ran %s, which may have made them: move them away or discard them, then %s settles its layers and leaves the steps not run owed, or %s puts everything back",
				step, workCommand("resume", work), UndoCommand(work))
		}
	}
	o, err := ReadOwed(mainRoot, branch)
	step := o.StoppedAt()
	if err != nil || step == "" {
		return ""
	}
	then := StepsCommand(work) + " runs what is left"
	s, unsettled, err := LatestSafety(mainRoot, branch)
	if err == nil && unsettled {
		_, unsettled, err = unsettledStack(mainRoot, s)
	}
	if err != nil || unsettled {
		then = UndoCommand(work) + " puts the line back"
	}
	return fmt.Sprintf("; the last run was stopped while it ran %s, which may have made them: commit them or discard them, then %s", step, then)
}
