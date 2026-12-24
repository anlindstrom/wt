package syncrun

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"strings"
	"sync"

	"github.com/anlindstrom/wt/internal/commands/kit"
	"github.com/anlindstrom/wt/internal/git"
	"github.com/anlindstrom/wt/internal/jsonout"
	"github.com/anlindstrom/wt/internal/wtsync"
	"github.com/anlindstrom/wt/schema"
)

// The results a participant of a run can come to, for --json. The set is
// exhaustive: every participant ends as exactly one of these.
const (
	// ResultRebased is rebased onto trunk, every step after it done.
	ResultRebased = "rebased"
	// ResultRebasedStepFailed is rebased — the branch moved — but a step
	// after the rebase did not finish: a deferred step, the result ref, the
	// plan's cleanup. FailedSteps names them.
	ResultRebasedStepFailed = "rebasedStepFailed"
	// ResultFastForwarded is moved, not rebased: the branch was behind its
	// own remote, whose commit is on trunk already or has nothing of its own,
	// so the run fast-forwarded the branch there and had nothing to rebase.
	ResultFastForwarded = "fastForwarded"
	// ResultSkipped is nothing to do: on trunk already, or nothing of its own.
	ResultSkipped = "skipped"
	// ResultRefused is refused before anything was touched, for a reason of
	// its own: dirt, a session, a conflict that would be yours.
	ResultRefused = "refused"
	// ResultNotRun is not touched because of another member of its stack:
	// one refused, failed or waiting on a person.
	ResultNotRun = "notRun"
	// ResultRestored is a rebase that failed or stopped and was put back, or
	// failed before it moved anything: branch, index, HEAD and working tree as
	// the run found them.
	ResultRestored = "restored"
	// ResultNeedsRecovery is a rebase that failed and could not be put back
	// by itself; Recovery says how.
	ResultNeedsRecovery = "needsRecovery"
	// ResultHandedOver is stopped at a conflict that is a person's, with a
	// plan file: wt sync resume finishes it, wt sync undo puts it back.
	ResultHandedOver = "handedOver"
	// ResultInterrupted is the participant a signal caught; Recovery says
	// how to put it back.
	ResultInterrupted = "interrupted"
	// ResultUndone is a branch wt sync undo put back at its safety ref, or
	// whose handed-over rebase it aborted. Only wt sync undo reports it.
	ResultUndone = "undone"
	// ResultPushed: wt sync push sent the line's recorded branches; nothing
	// was rebased.
	ResultPushed = "pushed"
)

// What a deferred step came to, for wt sync --json.
const (
	// DeferredDone ran and changed nothing tracked.
	DeferredDone = "done"
	// DeferredCommitted ran and its output was committed.
	DeferredCommitted = "committed"
	// DeferredFailed ran and failed: owed, to run by hand.
	DeferredFailed = "failed"
	// DeferredSkipped did not run; Reason says why.
	DeferredSkipped = "skipped"
)

// UpParticipant is one worktree of a run, as --json reports it.
type UpParticipant struct {
	Work        string               `json:"work"`
	Branch      string               `json:"branch"`
	Path        string               `json:"path"`
	Result      string               `json:"result"`
	Reason      *string              `json:"reason"`
	Before      *string              `json:"before"`
	After       *string              `json:"after"`
	FailedSteps jsonout.List[string] `json:"failedSteps"`
	Recovery    *string              `json:"recovery"`
	PushCommand []string             `json:"pushCommand"`
	Pushed      bool                 `json:"pushed"`
	// NoPushReason is why a rebased branch has no push command, and
	// FixCommand what settles it, when a command does.
	NoPushReason *string  `json:"noPushReason"`
	FixCommand   []string `json:"fixCommand"`
	// OwnRemoteSync is nil from wt sync resume and undo, which do not check.
	OwnRemoteSync *OwnRemoteSync `json:"ownRemoteSync"`
	// Layers is the branches in no worktree that sit on this worktree's
	// commits and were moved along with it, or were left and why; empty when
	// there are none.
	Layers jsonout.List[LayerBranch] `json:"layers"`
}

// LeaveUnpushed records a branch the run left at tip and does not push, for why:
// it is somewhere else since.
func (p *UpParticipant) LeaveUnpushed(tip, why string) {
	p.Result, p.After = ResultRebasedStepFailed, jsonout.Strp(tip)
	p.FailedSteps = append(p.FailedSteps, "finish: "+why)
}

// The results of a layer branch.
const (
	LayerMoved = "moved"
	LayerLeft  = "left"
)

// LayerBranch is a branch in no worktree on a participant's line: moved with
// the rebase, or left where it was.
type LayerBranch struct {
	Branch string `json:"branch"`
	Before string `json:"before"`
	// After is the commit it was moved to; null for a branch left.
	After  *string `json:"after"`
	Result string  `json:"result"`
	// Reason is why it was left; null for a branch moved.
	Reason *string `json:"reason"`
}

// LayerBranchesOf reports the layers of a line that were moved or left;
// a layer that stayed because its commits did not change is not one.
func LayerBranchesOf(l *wtsync.LooseLine) []LayerBranch {
	if l == nil {
		return nil
	}
	var out []LayerBranch
	for _, x := range l.Layers {
		switch {
		case x.New != "":
			out = append(out, LayerBranch{Branch: x.Branch, Before: x.Old, After: jsonout.Strp(x.New), Result: LayerMoved})
		case x.Left != "":
			out = append(out, LayerBranch{Branch: x.Branch, Before: x.Old, Result: LayerLeft, Reason: jsonout.Strp(x.Left)})
		}
	}
	return out
}

// DeferredStep is one deferred step of a finished rebase.
type DeferredStep struct {
	Step   string  `json:"step"`
	Result string  `json:"result"`
	Reason *string `json:"reason"`
	Commit *string `json:"commit"`
}

// SyncParticipant is one worktree of a wt sync rebase, resume or undo: what wt
// up reports of it, and the way back.
type SyncParticipant struct {
	UpParticipant
	SafetyRef   *string                    `json:"safetyRef"`
	Deferred    jsonout.List[DeferredStep] `json:"deferred"`
	UndoCommand []string                   `json:"undoCommand"`
	// OwedStepsCommand runs the deferred steps a fold of a line with no
	// layer left owed; null otherwise.
	OwedStepsCommand []string `json:"owedStepsCommand"`
	PlanFile         *string  `json:"planFile"`
	// Checked is how many replayed commits the each_commit checks ran at.
	Checked int `json:"checked"`
	// EachCommit is where the run's each_commit checks ran: all, tips,
	// targets or off.
	EachCommit string `json:"eachCommit"`
	// CheckFailed is the check that stopped the rebase; nil when none did.
	CheckFailed *CheckFailed `json:"checkFailed"`
	// Rechecked is how many commits the each_commit checks ran at again
	// once a per-layer step had folded into them or committed.
	Rechecked int `json:"rechecked"`
	// Stack is the stack held on this worktree's line, for a --stack run:
	// its layers and what came of each. Null for any other run.
	Stack *Stack `json:"stack"`
	// stackRun is the run Stack is the report of, read for what its push has
	// come to when the result is printed; nil before the stack's finish.
	stackRun *StackRun
	// Fold is, for a --stack run that folds the line in place or with
	// --autosquash, what it folded on and what its tree guard compared. Null
	// for any other run.
	Fold *StackFold `json:"fold"`
	// LayerSteps is what each per-layer step came to at each layer's end,
	// bottom first; empty when none ran or was due.
	LayerSteps jsonout.List[LayerStepJSON] `json:"layerSteps"`
	// Emptied is each commit the rebase set out to replay that left no
	// commit in the result; empty when none, and after a run that did not
	// finish.
	Emptied jsonout.List[DroppedJSON] `json:"emptied"`
	// TestsOnly is each commit whose replay kept only the declared
	// test_paths; empty when none or when none are declared.
	TestsOnly jsonout.List[DroppedJSON] `json:"testsOnly"`
	// Adopted is the rebase finished by hand that wt sync resume --adopt
	// took over; null for anything else.
	Adopted *AdoptedJSON `json:"adopted"`
	// Timings is how long the run's each_commit checks and per-layer steps
	// took; empty lists when none ran.
	Timings TimingsJSON `json:"timings"`
	// DroppedRecord is what wt sync push --stack --forget dropped of the
	// line's push record; null for anything else.
	DroppedRecord *DroppedRecordJSON `json:"droppedRecord"`
}

// DroppedRecordJSON is the push record --forget dropped (or, with --dry-run,
// would drop): its runs, oldest first, and the branches they held entries for.
type DroppedRecordJSON struct {
	Runs     jsonout.List[StackRunRef] `json:"runs"`
	Branches jsonout.List[string]      `json:"branches"`
	// Unrecorded says the record held what an --unrecorded push wrote of
	// itself and did not finish. No run wrote that: it is not in Runs.
	Unrecorded bool `json:"unrecorded"`
	// LayersToCreate is the layers the record held no push for and could
	// still create.
	LayersToCreate jsonout.List[string] `json:"layersToCreate"`
	// Dropped is false for --dry-run, which drops nothing.
	Dropped bool `json:"dropped"`
	// Unreadable is why the record's contents could not be read, when they
	// could not: runs and branches are then empty. Null otherwise.
	Unreadable *string `json:"unreadable"`
}

// AdoptedJSON is what wt sync resume --adopt took over: the ref that keeps
// the tip it found, where the rebase itself finished, and the commits made
// after it, which stay on the line.
type AdoptedJSON struct {
	KeptRef   string                      `json:"keptRef"`
	RebaseTip string                      `json:"rebaseTip"`
	Commits   jsonout.List[AdoptedCommit] `json:"commits"`
}

// AdoptedCommit is one commit made after the rebase.
type AdoptedCommit struct {
	Commit  string `json:"commit"`
	Subject string `json:"subject"`
}

// AdoptedOf is a as --json reports it; nil for nil.
func AdoptedOf(a *wtsync.Adoption) *AdoptedJSON {
	if a == nil {
		return nil
	}
	j := &AdoptedJSON{KeptRef: a.Kept, RebaseTip: a.Finish}
	for _, c := range a.Commits {
		j.Commits = append(j.Commits, AdoptedCommit{Commit: c.SHA, Subject: c.Subject})
	}
	return j
}

// DroppedJSON is one commit of Emptied or TestsOnly.
type DroppedJSON struct {
	// Commit is the original's full id, Subject its subject.
	Commit  string `json:"commit"`
	Subject string `json:"subject"`
	// Layer is the layer branch it was in; null for a rebase that is not
	// of a stack, and for a commit of no layer.
	Layer *string `json:"layer"`
	// Unmatched says the commit could not be told apart from another of the
	// same author, author date and subject, of which fewer came out.
	Unmatched bool `json:"unmatched"`
}

// RunResult is the one object a wt sync verb that runs prints with --json.
type RunResult struct {
	Schema        int                            `json:"schema"`
	SchemaVersion string                         `json:"schemaVersion"`
	Command       string                         `json:"command"`
	Repo          *string                        `json:"repo"`
	Trunk         *string                        `json:"trunk"`
	TrunkRef      *string                        `json:"trunkRef"`
	Onto          *string                        `json:"onto"`
	Target        *RunTarget                     `json:"target"`
	Fetched       bool                           `json:"fetched"`
	TrunkSync     *TrunkSync                     `json:"trunkSync"`
	Outcome       string                         `json:"outcome"`
	Error         *string                        `json:"error"`
	Worktrees     jsonout.List[*SyncParticipant] `json:"worktrees"`
	// LeftAlone is the worktrees a run given --alone did not take along:
	// stacked on the same history as the one it rebased, and still on the
	// commits they were on. [] for every other run.
	LeftAlone jsonout.List[LeftAlone] `json:"leftAlone"`
	Recovery  *string                 `json:"recovery"`
	// Detail is which rows the object holds: DetailSummary or DetailFull.
	Detail string `json:"detail"`
	// TrunkSource is printed by wt up alone, not by sync-run.
	TrunkSource *string `json:"-"`
}

// LeftAlone is one worktree a run with --alone left as it was.
type LeftAlone struct {
	// Work and Path are null for a layer branch of a --stack line that is in
	// no worktree.
	Work   *string `json:"work"`
	Branch string  `json:"branch"`
	Path   *string `json:"path"`
}

// UpResult is the one object wt up --json prints.
type UpResult struct {
	Schema        int                          `json:"schema"`
	SchemaVersion string                       `json:"schemaVersion"`
	Command       string                       `json:"command"`
	Trunk         *string                      `json:"trunk"`
	TrunkSource   *string                      `json:"trunkSource"`
	TrunkRef      *string                      `json:"trunkRef"`
	Onto          *string                      `json:"onto"`
	Target        *RunTarget                   `json:"target"`
	Fetched       bool                         `json:"fetched"`
	TrunkSync     *TrunkSync                   `json:"trunkSync"`
	Outcome       string                       `json:"outcome"`
	Error         *string                      `json:"error"`
	Worktrees     jsonout.List[*UpParticipant] `json:"worktrees"`
	Recovery      *string                      `json:"recovery"`
}

// RunJournal collects what a run did, participant by participant, as it
// does it, so that one object can be written at the end — by the run when it
// returns, or by the signal handler when it does not. Every method is safe
// from both, and the object is written once.
type RunJournal struct {
	*jsonout.Journal[RunResult]
	// up writes wt up's object; otherwise the journal writes wt sync's,
	// which reports more of each participant.
	up bool
	// summary leaves out the rows of wt sync's object that need no
	// attention.
	summary bool
	byBr    map[string]*SyncParticipant
	// eachCommit is the mode every joining participant starts with.
	eachCommit string
	// changed tells a signal which participants still recorded as not run
	// it caught changed, for a verb that moves several with nothing in
	// flight to name: undo.
	changed func(p *SyncParticipant) bool
	// live is the timing record of each branch's rebase in flight, which a
	// signal reads into the object: the handler exits without running the
	// summary that ends a run.
	liveMu sync.Mutex
	live   map[string]*wtsync.Timings
}

// NewRunJournal is a journal that writes wt up's object to out.
func NewRunJournal(out io.Writer) *RunJournal {
	j := newJournal(out, "up", "up")
	j.up = true
	return j
}

// NewSyncRunJournal is a journal that writes the object of a wt sync verb
// to out: command is the verb, such as "sync rebase". The object holds every
// row unless Summarize says otherwise.
func NewSyncRunJournal(out io.Writer, command string) *RunJournal {
	return newJournal(out, "sync-run", command)
}

func newJournal(out io.Writer, schemaName, command string) *RunJournal {
	j := &RunJournal{byBr: map[string]*SyncParticipant{}, eachCommit: wtsync.EachAll}
	j.Journal = jsonout.NewJournal(out, RunResult{Schema: schema.MajorOf(schemaName), SchemaVersion: schema.VersionOf(schemaName), Command: command},
		jsonout.JournalRules[RunResult]{Error: func(r *RunResult, err error) { r.Error = jsonout.Strp(err.Error()) },
			Caught: j.caught, Close: j.close, Compact: schemaName == "sync-run"})
	return j
}

// Summarize has the object leave out the rows that need no attention: wt
// sync's --json without --full.
func (j *RunJournal) Summarize() {
	if j == nil {
		return
	}
	j.Lock()
	defer j.Unlock()
	j.summary = true
}

// Fail records an error that stopped the run before it began, and writes
// the object.
func (j *RunJournal) Fail(err error) {
	if j != nil {
		j.Journal.Fail(err)
	}
}

// Finish writes the object for a run that returned.
func (j *RunJournal) Finish() {
	if j != nil {
		j.Journal.Finish()
	}
}

// Interrupted writes the object for a run a signal ended.
func (j *RunJournal) Interrupted(inFlight, recovery string) {
	if j != nil {
		j.Journal.Interrupted(inFlight, recovery)
	}
}

// Repo records the repository the run is in: its main checkout.
func (j *RunJournal) Repo(name string) {
	if j == nil {
		return
	}
	j.Lock()
	defer j.Unlock()
	j.Res.Repo = jsonout.Strp(name)
}

// Trunk records the run's trunk, and how it was found, under one lock: an
// interrupt between the two would print a trunk without its source.
func (j *RunJournal) Trunk(name string, source *string, ref, onto string, fetched bool) {
	if j == nil {
		return
	}
	j.Lock()
	defer j.Unlock()
	j.Res.Trunk, j.Res.TrunkSource, j.Res.TrunkRef = jsonout.Strp(name), source, jsonout.Strp(ref)
	j.Res.Onto, j.Res.Fetched = jsonout.Strp(onto), fetched
}

// RunTarget is what a run rebases onto: trunk, or the ref --onto names.
type RunTarget struct {
	// Ref is the ref as given, or origin/<trunk>.
	Ref string `json:"ref"`
	// Trunk says the target is trunk.
	Trunk bool `json:"trunk"`
	// Upstream is the commit --upstream names: only the commits above it
	// are rebased. Null without it.
	Upstream *string `json:"upstream"`
}

// Target records what the run rebases onto, and the commit that is: onto.
func (j *RunJournal) Target(t *RunTarget, onto string) {
	if j == nil {
		return
	}
	j.Lock()
	defer j.Unlock()
	j.Res.Target, j.Res.Onto = t, jsonout.Strp(onto)
}

// TrunkSync records what the run did to local trunk after its fetch.
func (j *RunJournal) TrunkSync(ts *TrunkSync) {
	if j == nil {
		return
	}
	j.Lock()
	defer j.Unlock()
	j.Res.TrunkSync = ts
}

// SetEachCommit is the --each-commit mode the participants that join after
// it start with: the run's, whether or not it reaches them. A nil journal
// records nothing.
func (j *RunJournal) SetEachCommit(mode string) {
	if j == nil {
		return
	}
	j.Lock()
	defer j.Unlock()
	j.eachCommit = mode
}

// Join records the participants, parents first, before any is touched: each
// starts as not run, which is what a run that stops before reaching it
// leaves it as.
func (j *RunJournal) Join(work, branch, path, before string, own *OwnRemoteSync) {
	if j == nil {
		return
	}
	j.Lock()
	defer j.Unlock()
	p := &SyncParticipant{UpParticipant: UpParticipant{Work: work, Branch: branch, Path: path, Result: ResultNotRun,
		Before: jsonout.Strp(before), After: jsonout.Strp(before), OwnRemoteSync: own}, EachCommit: j.eachCommit}
	j.Res.Worktrees = append(j.Res.Worktrees, p)
	j.byBr[branch] = p
}

// SetLeftAlone records the worktrees an --alone run left as they were.
func (j *RunJournal) SetLeftAlone(left []LeftAlone) {
	if j == nil {
		return
	}
	j.Lock()
	defer j.Unlock()
	j.Res.LeftAlone = left
}

// AddLeftAlone appends to what the run left alone.
func (j *RunJournal) AddLeftAlone(left []LeftAlone) {
	if j == nil {
		return
	}
	j.Lock()
	defer j.Unlock()
	j.Res.LeftAlone = append(j.Res.LeftAlone, left...)
}

// OnSignal has a signal ask changed which participants still recorded as
// not run it caught changed; those are interrupted.
func (j *RunJournal) OnSignal(changed func(p *SyncParticipant) bool) {
	if j == nil {
		return
	}
	j.Lock()
	defer j.Unlock()
	j.changed = changed
}

// Has reports whether branch has joined the run.
func (j *RunJournal) Has(branch string) bool {
	j.Lock()
	defer j.Unlock()
	return j.byBr[branch] != nil
}

// Set records what one participant came to.
func (j *RunJournal) Set(branch string, edit func(p *UpParticipant)) {
	j.SetSync(branch, func(p *SyncParticipant) { edit(&p.UpParticipant) })
}

// SetSync records what one participant came to, the parts only wt sync
// reports included.
func (j *RunJournal) SetSync(branch string, edit func(p *SyncParticipant)) {
	if j == nil {
		return
	}
	j.Lock()
	defer j.Unlock()
	if p := j.byBr[branch]; p != nil {
		edit(p)
	}
}

// FailWith records an error that ended the run before any participant was
// touched: the configuration, the fetch, an --expect that no longer holds.
func (j *RunJournal) FailWith(err error) {
	if j == nil {
		return
	}
	j.RunError(err)
}

// untouched reports that no participant got past not run: the run stopped
// before it touched any, or chose none.
func (j *RunJournal) untouched() bool {
	j.Lock()
	defer j.Unlock()
	for _, p := range j.Res.Worktrees {
		if p.Result != ResultNotRun {
			return false
		}
	}
	return true
}

// caught marks interrupted the participant in flight, the branch or the
// work the handler names, and any still recorded as not run that changed
// says the signal caught changed; the rest stand as recorded.
func (j *RunJournal) caught(r *RunResult, inFlight, recovery string) {
	j.liveMu.Lock()
	for _, p := range r.Worktrees {
		if rec := j.live[p.Branch]; rec != nil {
			p.Timings = TimingsOf(rec.Summary())
		}
	}
	j.liveMu.Unlock()
	for _, p := range r.Worktrees {
		caught := p.Branch == inFlight || p.Work == inFlight
		if !caught && p.Result == ResultNotRun && j.changed != nil {
			caught = j.changed(p)
		}
		if caught {
			p.Result = ResultInterrupted
			p.Recovery = jsonout.Strp(recovery)
			j.fastForwardSeen(p)
		}
	}
}

// close is the object: the outcome follows from the participants, by the
// rules in docs/json.md, or is interrupted.
func (j *RunJournal) close(r *RunResult, signalled bool, recovery string) any {
	if signalled {
		r.Outcome = jsonout.OutcomeInterrupted
		r.Recovery = jsonout.Strp(recovery)
	} else {
		r.Outcome = OutcomeOf(r.Worktrees, r.Error != nil)
	}
	if !j.up {
		out := *r
		out.Detail = DetailFull
		if j.summary {
			out.Detail = DetailSummary
		}
		out.Worktrees = make([]*SyncParticipant, len(r.Worktrees))
		for i, p := range r.Worktrees {
			out.Worktrees[i] = reported(p, j.summary)
		}
		return &out
	}
	up := UpResult{Schema: r.Schema, SchemaVersion: r.SchemaVersion, Command: r.Command,
		Trunk: r.Trunk, TrunkSource: r.TrunkSource, TrunkRef: r.TrunkRef, Onto: r.Onto, Target: r.Target, Fetched: r.Fetched,
		TrunkSync: r.TrunkSync, Outcome: r.Outcome, Error: r.Error, Recovery: r.Recovery}
	for _, p := range r.Worktrees {
		up.Worktrees = append(up.Worktrees, &p.UpParticipant)
	}
	return up
}

// fastForwardSeen reads where a participant a signal caught is, when the
// run was about to fast-forward it to its own remote: git moves the branch
// before the merge returns, so the signal can land with the branch at the
// remote's commit and the run not yet having said so. Called with the lock
// held.
func (j *RunJournal) fastForwardSeen(p *SyncParticipant) {
	o := p.OwnRemoteSync
	if o == nil || o.FastForwarded || o.Remote == nil || o.State != string(wtsync.OwnBehind) || j.Res.Repo == nil {
		return
	}
	if tip, err := git.Tip(*j.Res.Repo, "refs/heads/"+p.Branch); err == nil && tip == *o.Remote {
		o.FastForwarded, p.After = true, jsonout.Strp(tip)
	}
}

// Journaled runs a verb that reports to j, when there is one: j is the one
// a signal finishes while the verb runs, an error before any participant was
// touched is the run's own, and the object is written once the verb
// returns.
func Journaled(j *RunJournal, verb func() error) error {
	if j == nil {
		return verb()
	}
	defer kit.SetInterruptJournal(j)()
	err := verb()
	// An error after a participant was touched is in the participants
	// already.
	if err != nil && j.untouched() {
		j.FailWith(err)
	}
	j.Finish()
	return j.Ended(err)
}

// OutcomeOf is the rule: done when every participant is rebased,
// fast-forwarded, undone or skipped; refused when nothing changed (every one skipped, refused, not run
// or restored, or none chosen); partial otherwise.
func OutcomeOf(ps []*SyncParticipant, failedEarly bool) string {
	if len(ps) == 0 {
		if failedEarly {
			return jsonout.OutcomeRefused
		}
		return jsonout.OutcomeDone
	}
	finished, changed := true, false
	for _, p := range ps {
		switch p.Result {
		case ResultRebased, ResultFastForwarded, ResultUndone, ResultPushed:
			changed = true
		case ResultSkipped:
		case ResultRebasedStepFailed, ResultNeedsRecovery, ResultHandedOver, ResultInterrupted:
			changed, finished = true, false
		default:
			finished = false
		}
	}
	switch {
	case finished && !failedEarly:
		return jsonout.OutcomeDone
	case !changed:
		return jsonout.OutcomeRefused
	}
	return jsonout.OutcomePartial
}

// PlanToken names the inputs a plan was computed from: the trunk wt up
// resolves, the configuration file it reads, and the stack's branches in
// order. A newer trunk commit is not in it; a different trunk name,
// configuration or stack is. Nor is the commit of a branch's own remote,
// except for a branch that has diverged from it: diverged maps each such
// branch to that commit, so that a caller who allows the divergence it was
// shown is refused over one that moved since. With nothing diverged the
// token is what it was before wt looked at the remotes, which docs/json.md
// promises: so it is built by hand, not with jsonout.Token.
//
// layers maps each member to the branches in no worktree on its line that wt
// up would move with it, in the order wt status lists them. They are in the
// token only where there are some, so a stack with none keeps its token.
func PlanToken(ctx *kit.Context, trunk string, stack []string, diverged map[string]string, layers map[string][]string) string {
	h := sha256.New()
	h.Write([]byte("wt-plan-1\x00" + trunk + "\x00"))
	h.Write(kit.ConfigFingerprint(ctx))
	h.Write([]byte("\x00" + strings.Join(stack, "\x00")))
	for _, b := range stack {
		if commit, ok := diverged[b]; ok {
			h.Write([]byte("\x00diverged\x01" + b + "\x01" + commit))
		}
		if l := layers[b]; len(l) > 0 {
			h.Write([]byte("\x00layers\x01" + b + "\x01" + strings.Join(l, "\x01")))
		}
	}
	return "1:" + hex.EncodeToString(h.Sum(nil))[:32]
}
