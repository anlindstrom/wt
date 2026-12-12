package wtsync

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/anlindstrom/wt/internal/agents"
	"github.com/anlindstrom/wt/internal/git"
	"github.com/anlindstrom/wt/internal/repo"
)

// Verdict is Preflight's answer.
type Verdict int

// The verdicts. Not Go/Skip/Refuse: Refuse is already the refusal
// constructor in conflict.go.
const (
	Proceed   Verdict = iota // rebase it
	SkipRun                  // nothing to do; say why
	RefuseRun                // must not be touched; say why
)

// rebaseEnv keeps every rebase step from ever prompting.
var rebaseEnv = []string{"GIT_EDITOR=true", "GIT_SEQUENCE_EDITOR=true"}

// sequencerEnv is rebaseEnv for git rebase itself, which writes into commit
// messages: its messages are untranslated. Not for a step or a check, which
// runs in the person's locale.
var sequencerEnv = append(slices.Clone(rebaseEnv), untranslated(os.Getenv)...)

// untranslated is the locale that has git write the English lines TemplateLeaks
// reads, in the caller's charset. LC_ALL would override it, so it is emptied
// and its charset kept in LC_CTYPE. LANG is set too: Homebrew's git on macOS
// translates by LANG whatever LC_MESSAGES says.
func untranslated(getenv func(string) string) []string {
	env := []string{"LC_ALL=", "LANG=C", "LC_MESSAGES=C"}
	if ctype := cmp.Or(getenv("LC_ALL"), getenv("LC_CTYPE"), getenv("LANG")); ctype != "" {
		env = append(env, "LC_CTYPE="+ctype)
	}
	return env
}

// rebaseConfig pins the behaviour the loop is written against, whatever the
// user's configuration says: the merge backend (rebase-merge bookkeeping),
// no merge preservation, no autostash, no ref updating.
var rebaseConfig = []string{
	"-c", "rebase.backend=merge",
	"-c", "rebase.rebaseMerges=false",
	"-c", "rebase.autoStash=false",
	"-c", "rebase.updateRefs=false",
	// Not passing --rerere-autoupdate does not disable autoupdate: a user
	// with rerere.autoupdate=true would still get cached resolutions staged,
	// which removes them from ls-files -u before any strategy sees them and
	// before a handover can record what it staged.
	"-c", "rerere.autoupdate=false",
	// The run edits the sequencer's list to stop around the picks that may
	// need a version lift and to leave out the picks trunk already carries,
	// matching each by the word pick and its id: no abbreviated command, no
	// autosquash reordering what the simulation replayed in order, and no
	// check refusing a list a pick was taken out of. The ids keep the
	// repository's own abbreviation, which is what a conflict marker a person
	// resolves by hand shows too.
	"-c", "rebase.abbreviateCommands=false",
	"-c", "rebase.autoSquash=false",
	"-c", "rebase.missingCommitsCheck=ignore",
}

// Preflight decides from a triage assessment whether a run may start. The
// checks that make a worktree untouchable come before the class, so a dirty
// worktree is refused for its dirt whatever its class.
func Preflight(a Assessment) (Verdict, string) {
	switch {
	case a.Err != nil:
		return RefuseRun, "assessment failed: " + a.Err.Error()
	// Below the error, so the resume advice cannot hide a failed
	// assessment; above the dirt, because a handover's staged conflicts
	// are what a person is finishing, not dirt.
	case a.Paused && a.Rebasing:
		return RefuseRun, "left mid-rebase by an earlier run: " + WayOut(a.Way())
	case a.Paused:
		// The handover is there and its rebase is not: finished or aborted
		// by hand, and the sentence says which and what runs the rest.
		return RefuseRun, WayOut(a.Way())
	case a.Class == Detached:
		return RefuseRun, "no branch"
	case a.NoConfig:
		return RefuseRun, "no declaration on trunk"
	case a.Dirty:
		return RefuseRun, "tracked changes in the worktree"
	case len(a.Sessions.Busy()) > 0:
		return RefuseRun, "an agent session is busy in it: " + a.Sessions.Label(agentLabel)
	}
	// A branch behind its own remote that cannot be fast-forwarded is refused
	// whatever its class: what a run would do with it is decided at the
	// remote's commit, which it cannot get to.
	// So is one whose remote could not be fetched: nothing says how it
	// stands now.
	if a.Own.FetchFailed != "" || (a.Own.State == OwnBehind && a.Own.Refuses()) {
		return RefuseRun, a.Own.Refusal()
	}
	switch {
	case a.OnlyFastForward():
		// Nothing to rebase once it is at its remote's commit: the run
		// moves it there and is done.
		return Proceed, ""
	case a.Class == Current:
		return SkipRun, "already on " + Target{Name: a.Target}.name()
	case a.Class == Stale:
		return SkipRun, "nothing ahead of " + Target{Name: a.Target}.name()
	}
	// Below the skips: a branch a run does not rebase is not pushed over
	// its remote either.
	if a.Own.Refuses() {
		return RefuseRun, a.Own.Refusal()
	}
	if a.InPlace {
		return Proceed, ""
	}
	switch a.Class {
	case Divergent:
		reason := "divergent"
		if len(a.Divergent) > 0 {
			reason += ": " + a.Divergent[0].String()
		}
		return RefuseRun, reason
	case Contested:
		// A contested stop is handed over rather than refused: the run
		// rebases up to it, resolves what it can, and leaves the rest with
		// a plan file. Where it stops is printed by the caller.
		return Proceed, ""
	case Clean, Recipe:
		return Proceed, ""
	}
	return RefuseRun, "class unknown"
}

func agentLabel(a *agents.Agent) string {
	switch {
	case a.Name != "":
		return a.Name
	case a.Kind != "":
		return a.Kind
	}
	return "?"
}

// Request names one rebase.
type Request struct {
	// Timings is the record the run fills as each check and step finishes,
	// when the caller keeps it too (an interrupt reads it); nil makes the
	// run its own.
	Timings  *Timings
	Path     string // the worktree
	Branch   string
	Trunk    string // the ref the declaration and scripts are read from; never a parent's tip
	Onto     string // what to rebase onto: Trunk, or a stack parent's new tip
	Upstream string // "" for a plain rebase; the parent's old tip for a stack child
	Epoch    int64
	// Work is what a person calls this worktree, for the messages a run puts
	// in front of them: every other line of wt sync names the work, not the
	// branch. Empty falls back to the branch.
	Work string
	// Again is the command that starts the run over; "" for wt sync rebase
	// <work>.
	Again string
	// Stacked says this branch has descendants in the same run. A stop a
	// person owns is then restored rather than handed over: a parent left
	// mid-rebase strands every child on a base that is about to be
	// rewritten, and a stack is never left half-applied.
	Stacked bool
	// Total is how many commits the run set out to replay, for a resume
	// that finds the rebase finished by hand: more on the branch than that
	// were committed inside it. Zero, as a run passes, is not checked.
	Total int
	// Unavailable is the needs whose probe failed in a run told to go on
	// anyway, each with the probe's answer: a check that needs one is not
	// run, and is owed (Result.Unchecked).
	Unavailable map[string]string
	// Safety is the safety ref the run already pinned for this branch: at
	// the tip it found, before fast-forwarding the branch to its own remote.
	// Rebase then pins nothing itself, and a restore goes back to that tip
	// rather than to the one the rebase started from. Zero has Rebase pin
	// the tip it starts from.
	Safety Safety
	// Stack is a rebase of a stack held on the line: nil for any other.
	Stack *StackRequest
	// EachCommit is where the each_commit checks run: EachAll (also empty),
	// EachTips or EachOff. A resume takes the run's own, from its state.
	EachCommit string
	// Steps names the per-layer steps to run, by their run; nil runs every
	// one declared.
	Steps map[string]bool
	// ForceSteps runs the per-layer steps at every layer whatever changed:
	// wt sync steps, which replays nothing.
	ForceSteps bool
	// Resumed is what the layer stops did before the handover a resume
	// goes on from; nil for a run.
	Resumed *LayerState
	// UncheckedBefore is the checks the run did not run before the handover
	// a resume goes on from: they stay owed.
	UncheckedBefore []Unchecked
	// Answered is the needs probed that answered; Unavailable those probed
	// that did not. A need in neither was not probed.
	Answered []string
	// HandedCheck is the commit a check failed at where the handover is one.
	HandedCheck string
	// Edit is the commit a --stack --edit run stops at for a person, and,
	// in a resume past that stop, what it was amended to; nil for any other
	// run. The rebase is in place, onto the line's own base.
	Edit *EditStop
	// HandedAt is the stop the handover a resume goes on from recorded,
	// 1-based; zero for a run.
	HandedAt int
	// ReportLine and ReportPlan are what the run planned, as a resume
	// finds them recorded, for the report of what the rebase emptied: the
	// stack's line and its plan. A resume sets them whether or not it
	// resumes a stack; a nil plan is a record of none, and the report then
	// treats every commit it cannot match as unmatched.
	ReportLine *Line
	ReportPlan *ReplayPlan
	// Closes says the run closes fixups with what its checks came to: they
	// are then recorded, and a record that cannot be saved stops it.
	Closes bool
	// look records the checks instead of stopping at one that fails; set only
	// by LookAtChecks.
	look *checkLook
	// planReplay replaces replayPlanOf in a test.
	planReplay func(dir string, line Line, todo string) (*ReplayPlan, error)
	// HandedHead is HEAD as that handover recorded it: a stop a person
	// reached past it must be on top of it.
	HandedHead string
	// Gaps is the hunks of the fold's fixups that lack their context behind
	// their targets (AnalyseFixups): a stop at one of those fixups says so.
	Gaps []ContextGap
	// Content is the content check of an edit run at the end of its list,
	// before the line's branch moves: given the rebased tip, the edit as the
	// run went on from it, and the paths this rebase stopped on, why the
	// content is refused, "" when it holds.
	Content func(head string, edit EditStop, stopped []string) string
}

// target is the request as wtsync assesses it: onto, above the upstream.
func (r Request) target() Target { return Target{Onto: r.Onto, Upstream: r.Upstream, Trunk: r.Trunk} }

// base is what the rebase replays from: the parent's old tip for a stack
// child, and the rebase target itself otherwise.
func (r Request) base() string {
	if r.Upstream != "" {
		return r.Upstream
	}
	return r.Onto
}

// StopResult is one place the rebase stopped and what happened there.
type StopResult struct {
	Index, Total int
	Commit       string
	Subject      string
	Files        []FileOutcome
}

// Handover is a stop the run left for a person: where the rebase is, the
// three blobs of every conflict there, what the strategies answered, the
// blob each resolved path was staged with, the paths a strategy resolved by
// deleting, and the paths a person owns. Staged and Deleted are what resume
// compares against to prove nothing was hand-merged where a strategy owns
// the file.
type Handover struct {
	Index, Total int
	Commit       string
	Subject      string
	Conflicts    []Conflict
	Files        []FileOutcome
	Staged       map[string]string
	Deleted      []string
	Left         []string
	// Check is the each_commit check that failed at this stop, when that is
	// what stopped it: nothing is unmerged, and HEAD is the commit checked.
	Check *CheckFailure
	// Edit says this is the stop --edit asked for: HEAD is the commit, for
	// a person to amend, and nothing is unmerged.
	Edit bool
	// Context is, at a fixup moved ahead of its context, the hunks of it
	// that lack their context here.
	Context []ContextGap
	// TrunkCopy is the target's commit with the stopped commit's subject
	// and author, when it has one: the stop offers to drop the stopped
	// commit's changes to the files that commit touched.
	TrunkCopy *TrunkCopy
}

// Result is what a rebase did.
type Result struct {
	Branch, OldTip, NewTip string
	Safety                 Safety
	Replayed               int
	Stops                  []StopResult
	Restored               bool // an unresolved stop: aborted and verified back at the tip Safety pins
	SignaturesDropped      int
	// Emptied is each commit the rebase set out to replay that left no
	// commit in the result, and TestsOnly each whose replay kept only the
	// test paths the declaration names; set when the rebase finished.
	Emptied, TestsOnly []Dropped
	// Adopted is the rebase finished by hand that resume --adopt took
	// over; nil for any other.
	Adopted *Adoption
	// Replay is the plan a rebase of a stack read from its list; nil for
	// any other.
	Replay *ReplayPlan
	// PassedOver is the commits passed over as unchanged, for the record.
	PassedOver []string
	// Checked is how many replayed commits the each_commit checks ran at.
	Checked int
	// EachCommit is where the run's each_commit checks ran: all, tips, off.
	EachCommit string
	// Layered says the run is a stack's: its line is known, whether or not
	// per-layer steps are declared (Layers is set only for those).
	Layered bool
	// CheckFailed is the check that failed, whether the stop was handed
	// over (Left.Check) or restored.
	CheckFailed *CheckFailure
	// Unchecked is the checks not run for a need Request.Unavailable
	// names: owed, once each for the branch.
	Unchecked []Unchecked
	// Layers is what the rebase planned for each layer of a stack held on
	// the line, read from the list as git started it; nil for any other.
	Layers []LayerPlan
	// Forks is what the rebase planned for each fork commit of
	// StackRequest.Forks, read from the list as Layers is.
	Forks []LayerPlan
	// LayerSteps is what each per-layer step came to at each layer's end,
	// bottom first.
	LayerSteps []LayerStep
	// Rechecked is how many folded commits the each_commit checks ran at
	// again, because the fold changed what they read.
	Rechecked int
	// Timings is how long each check and step of this run, or of this
	// resume, took.
	Timings *Timings
	// LayerState is the per-layer state at a handover, for the resume to
	// go on from; nil otherwise.
	LayerState *LayerState
	// Left is the stop the run handed over to a person: the rebase is still
	// in progress in the worktree, with every strategy's answer staged.
	// Nil when the rebase finished or was restored.
	Left *Handover
	// Edit is the request's edit as the rebase left it: Amended filled once
	// it went on from the edit stop. Nil for any other run.
	Edit *EditStop
	// Moves is the move! commits the fold folds, each with the part it
	// kept; nil for a run with none, and for a resume.
	Moves []PartMove
	// ByHand is, in an edit run's resume, the paths that really conflicted
	// at the stop it went on from when that is not the stop the handover
	// recorded: one a person reached with git alone and resolved, rebuilt
	// from the pick.
	ByHand []string
}

// driver is one rebase in flight: Rebase starts one and drives it, Resume
// re-enters the same loop for one a previous run left stopped.
type driver struct {
	mainRoot string
	cfg      *Config
	req      Request
	log      io.Writer
	old      string
	// keep forbids the restore. A run's restore throws away only the tool's
	// own work; a resume's would throw away a person's, so a resume that
	// fails leaves the worktree exactly as it is and says so.
	keep bool
	// watch is what the run saw of its folds (fold_evidence.go): nil when
	// the plan is unknown or was recorded before wt watched.
	watch *foldWatch
	res   Result
	// before is HEAD as the last break left it: what the pick after the
	// break is applied on. At that pick's edit stop HEAD either moved past
	// it, so the pick was committed, or did not, so git dropped the pick as
	// empty; nothing else tells the two apart. A resume that finds the
	// sequencer past such a pick reads it back from the marker the break
	// wrote in the sequencer's own directory.
	before string
	// checks is the commits the each_commit steps run after, full ids.
	checks []string
	// moves is the move! commits of the fold, each with its kept part: a
	// run's from PlanMoves, a resume's from the refs the run kept.
	// moveSources is their sources that are checked for them under targets
	// (planTipChecks), full ids.
	moves       []PartMove
	moveSources []string
	// callSteps is, under --each-commit=tips, the indexes of the steps each
	// of them calls for. layerIDs is the commands of the layer a check stop
	// ends, as the list names their commits, and layerEdit whether one was
	// an edit.
	callSteps map[string][]int
	layerIDs  []string
	layerEdit bool
	// foldTargets says, for each commit of the run a per-layer step folds its
	// output into (the owner and the commits after it), whether a fixup or
	// squash had been folded into it; set only under --each-commit=targets.
	foldTargets []bool
	// targetShas is every commit of the line known to be a target, by the id
	// it has now: a fold recommits the commits it rewrites, so what the
	// sequencer recorded for a target no longer names it, and the next fold
	// that reaches it takes it from here. Set only under targets.
	targetShas map[string]bool
	// resumed is a driver made by Resume: it has no record of the targets
	// the run before it found, so under targets a fold's rechecks cover
	// every rewritten commit, the safe side.
	resumed bool
	// tipStop is whether the check stop checkAt found ends a layer, as
	// opposed to closing a fold target.
	tipStop bool
	// checkTail is the abbreviated id of the last fixup or squash folded
	// into the commit at a check stop, as the sequencer's done list names
	// it; empty for a pick with none.
	checkTail string
	// recheck makes the first check stop run its checks whatever git
	// recorded of the pick: a resume there may follow a person's amend.
	recheck bool
	// stepFailed is the layer each per-layer step failed or was owed at:
	// it is owed for every layer above, and not run there.
	stepFailed map[string]int
	// made is the commits the per-layer steps committed.
	made map[string]bool
	// declared is the steps whose missing script was already said.
	declared map[string]bool
	// planned is each layer's count from the new base as the list planned
	// it, before any stop changed the plan.
	planned []int
	// subjectMoved says the last layer stop moved its layer's planned tip
	// subject, which a layer above with no commit of its own follows.
	subjectMoved bool
	// liftMarks is the picks a lifting rule marked, full ids.
	liftMarks []string
	// untouched is the layers whose checks and steps this run skipped
	// since the line saying so was last printed.
	untouched map[int]bool
	// passedOver is the commits, of the whole rebase, that went unchecked as
	// the very commits they were, each with what it counts as.
	passedOver map[string]passedCommit
	// layerHead is HEAD as the layer's steps found it.
	layerHead string
	// layerSeq is LayerState.Seq: how many layer ends the run has had.
	layerSeq int
	// owedSet is what the last run of the branch left owed, by step and
	// layer branch, once read; owedUnknown when it could not be read.
	owedSet               map[string]bool
	owedRead, owedUnknown bool
	// unsavedNoted is that noteUnsaved has said its line.
	unsavedNoted bool
}

func (d *driver) git(args ...string) (string, error) {
	d.trace(args...)
	env := rebaseEnv
	if args[0] == "rebase" {
		env = sequencerEnv
	}
	return gitEnv(d.req.Path, env, nil, args...)
}

// trace prints a git call under WT_SYNC_TRACE.
func (d *driver) trace(args ...string) {
	if d.log != nil && os.Getenv("WT_SYNC_TRACE") != "" {
		fmt.Fprintf(d.log, "  $ git %s\n", strings.Join(args, " "))
	}
}

// resetToSafety puts the worktree back at the tip the run pinned before it
// touched anything. A reset that will not go is the end of the restore: the
// message names the tip, since nothing else will put it back.
func (d *driver) resetToSafety() error {
	if _, err := d.git("reset", "--hard", d.res.Safety.Ref); err != nil {
		return fmt.Errorf("not restored: reset failed: %w; the old tip is %s", err, d.res.Safety.Ref)
	}
	return nil
}

// restore puts the worktree back where the run found it: no rebase in
// progress, HEAD on the branch at the old tip, nothing left in the index.
func (d *driver) restore() error {
	// The tip the run found: the safety ref's, which is the one the rebase
	// started from unless the run fast-forwarded the branch first.
	found := d.old
	if d.res.Safety.Tip != "" {
		found = d.res.Safety.Tip
	}
	_, _ = d.git("rebase", "--abort")
	if busy, _ := RebaseInProgress(d.req.Path); busy {
		_, _ = d.git("rebase", "--quit")
		// --quit drops the sequencer's state and nothing else: HEAD is
		// left detached where the rebase stopped, the conflict is still
		// in the index, and the branch ref never moved. So reset first,
		// unconditionally, while HEAD is still detached (the guarded
		// reset below compares HEAD with the branch's own tip, which
		// re-attaching first would make equal and skip), and only then
		// put HEAD back on the branch.
		if err := d.resetToSafety(); err != nil {
			return err
		}
		_, _ = d.git("symbolic-ref", "HEAD", "refs/heads/"+d.req.Branch)
	}
	if head, _ := d.git("rev-parse", "HEAD"); head != found {
		if err := d.resetToSafety(); err != nil {
			return err
		}
	}
	if busy, _ := RebaseInProgress(d.req.Path); busy {
		return fmt.Errorf("not restored: a rebase is still in progress; the old tip is %s", d.res.Safety.Ref)
	}
	d.trace("symbolic-ref", "--quiet", "HEAD")
	if ref, on := repo.OnBranch(d.req.Path, d.req.Branch); !on {
		return fmt.Errorf("not restored: HEAD is %q, not %s; the old tip is %s", ref, d.req.Branch, d.res.Safety.Ref)
	}
	if head, _ := d.git("rev-parse", "HEAD"); head != found {
		return fmt.Errorf("not restored: HEAD is %s, not %s; the old tip is %s", git.ShortID(head, 7), git.ShortID(found, 7), d.res.Safety.Ref)
	}
	// A status that cannot be read is not a clean status: this check
	// fails closed, since its whole job is to prove the worktree is
	// untouched.
	status, serr := d.git("--no-optional-locks", "status", "--porcelain", "--untracked-files=no")
	if serr != nil {
		return fmt.Errorf("not restored: status could not be read: %w; the old tip is %s", serr, d.res.Safety.Ref)
	}
	if status != "" {
		return fmt.Errorf("not restored: tracked changes remain; the old tip is %s", d.res.Safety.Ref)
	}
	return nil
}

// work is the name to put in front of a person: the caller's, or the branch
// when the caller named none.
func (d *driver) work() string {
	if d.req.Work != "" {
		return d.req.Work
	}
	return d.req.Branch
}

func (d *driver) fail(err error) (Result, error) {
	if d.keep {
		// Not "untouched": a resume that reached a stop may already have
		// applied a strategy's answer before it failed. What is true is
		// that nothing was put back, which is the whole point. The rest of
		// the list is a person's from here, so the run's own stops come out
		// of it; a list that cannot be edited now is said so.
		err = fmt.Errorf("%w; the rebase is left where it stopped: %s", err, WayOut(Way{Work: d.work(), Plan: true, Rebasing: true}))
		if serr := StripMarks(d.req.Path); serr != nil {
			err = fmt.Errorf("%w; %s", err, MarksLeft(serr))
		}
		return d.res, err
	}
	rerr := d.restore()
	if rerr == nil {
		d.res.Restored = true
	}
	return d.res, errors.Join(err, rerr)
}

// Rebase rebases one worktree, applying the declared strategies at each
// stop. A stop no strategy resolves is left in place with what the
// strategies did resolve already staged, and reported as a handover
// (Result.Left): the worktree stays mid-rebase for a person, and
// `wt sync resume` or `wt sync undo` is what moves next. A stack parent is
// the exception: its stop is restored, because leaving it would strand its
// children. An error is a git failure, after a restore to the safety ref,
// or a restore that could not be verified.
func Rebase(mainRoot string, cfg *Config, req Request, log io.Writer) (Result, error) {
	defer releaseFoldEnd(req.Path)
	mode, err := EachCommitMode(req.EachCommit)
	if err != nil {
		return Result{Branch: req.Branch}, err
	}
	if mode == EachTargets {
		if why, err := targetsRefusedFor(req); err != nil || why != "" {
			return Result{Branch: req.Branch}, cmp.Or(err, errors.New(why))
		}
	}
	if mode == EachTips && req.Edit != nil {
		return Result{Branch: req.Branch}, errors.New("--each-commit=tips cannot be combined with --edit: the checks of an edit run sit at the commits above the edit")
	}
	req.EachCommit = mode
	d := &driver{mainRoot: mainRoot, cfg: cfg, req: req, log: log, res: Result{Branch: req.Branch, Edit: req.Edit, EachCommit: mode, Timings: req.timings(), Layered: req.Stack != nil || req.ReportLine != nil},
		stepFailed: map[string]int{}, made: map[string]bool{}}
	old, err := d.git("rev-parse", "--verify", req.Branch)
	if err != nil {
		return d.res, err
	}
	d.old, d.res.OldTip = old, old
	if err := d.checkedOut(); err != nil {
		d.res.Safety = req.Safety
		return d.res, err
	}
	// A line with no layer is one layer, so fold: owner has no marker to cross.
	if why := cfg.StackFoldRefusal(); req.Stack != nil && len(req.Stack.Line.Layers) > 0 && why != "" {
		return d.res, errors.New(why)
	}
	// A fold that has a fixup of a carried commit is refused before any ref
	// is written; the one thing a run may have done by now is the
	// fast-forward, which is put back.
	if req.Stack != nil && req.Stack.Autosquash {
		why, err := FixupOfCarried(req.Path, req.Onto, req.Upstream, req.Branch, req.Stack.Line.Commits)
		if err == nil && why != "" {
			err = errors.New(why)
		}
		if err != nil {
			if req.Safety.Ref != "" {
				d.res.Safety = req.Safety
				return d.fail(err)
			}
			return d.res, err
		}
		// So is a move! commit the fold cannot take, with the whole fold
		// replayed in the object store to prove it.
		moves, why, err := PlanMovesOnto(req.Path, cfg, req.Stack.Line.Commits, req.Onto, req.Upstream)
		if err == nil && why == "" && len(moves) > 0 {
			why = MoveRunRefusal(req.Edit != nil, mode)
		}
		if err == nil && why != "" {
			err = errors.New(why)
		}
		if err != nil {
			if req.Safety.Ref != "" {
				d.res.Safety = req.Safety
				return d.fail(err)
			}
			return d.res, err
		}
		d.moves = moves
	}
	if req.Safety.Ref != "" {
		d.res.Safety = req.Safety
	} else if d.res.Safety, err = WriteSafety(mainRoot, req.Branch, old, req.Epoch); err != nil {
		return d.res, err
	}
	// A failure before the rebase starts has moved nothing, unless the run
	// fast-forwarded the branch first: that is put back with it.
	early := func(err error) (Result, error) {
		if req.Safety.Ref == "" {
			return d.res, err
		}
		return d.fail(err)
	}
	if d.res.SignaturesDropped, err = signedCount(req.Path, req.base(), old); err != nil {
		return early(err)
	}
	// Each move's part is kept before the rebase can fold it: the line's
	// list names it, and a resume reads it back from there.
	if len(d.moves) > 0 {
		if err := KeepMoves(mainRoot, req.Branch, req.Epoch, d.moves); err != nil {
			return early(err)
		}
		d.res.Moves = d.moves
		if log != nil {
			for _, m := range d.moves {
				fmt.Fprintf(log, "  %s\n", m.Line())
			}
		}
	}
	// The picks that may need a version lift are the ones changing a file a
	// lifting rule claims. Around each the sequencer's list gets a break
	// before and an edit in place of the pick, so the run sees HEAD before
	// the pick is applied and stops after it. The list is git's own, edited
	// by a script git runs as the sequence editor: --interactive is what
	// makes git ask for one. --empty=drop keeps what a plain rebase does with
	// a pick that becomes empty, which --interactive alone would stop at.
	// A commit trunk already carries patch for patch is left out of the
	// list, as a plain rebase leaves it out — unless it changes a lifted
	// file, when the whole list is asked for (--reapply-cherry-picks), that
	// commit is replayed and lifted rather than dropped before anything sees
	// it, and the editor takes out the other such commits itself. A branch
	// with nothing to lift gets the same list a plain rebase would,
	// untouched.
	lift, err := planLift(req.Path, cfg, req.target(), req.Branch)
	if err != nil {
		return early(err)
	}
	// The commits to check get a break after their pick, whether or not
	// anything is lifted: the editor goes in for either.
	if err := d.planChecks(); err != nil {
		return early(err)
	}
	d.liftMarks = lift.marks
	plan := todoPlan{liftPlan: lift, checks: d.checks, tips: atTips(req.EachCommit), targets: req.EachCommit == EachTargets}
	if req.Stack != nil && req.Stack.Autosquash {
		if plan.foldEnd, err = foldEnd(req.Path); err != nil {
			return early(err)
		}
	}
	plan.stops, plan.tail = d.layerStops()
	plan.edit, plan.final = d.editMarks()
	plan.moves, plan.sources = d.moves, d.moveSources
	if req.Stack != nil {
		if plan.stack, err = stackMarksFor(req); err != nil {
			return early(err)
		}
		if o := req.Stack.Reorder; o != nil {
			plan.order, plan.markers = o.Line.Commits, o.Markers
		}
		if req.Stack.Autosquash && req.Stack.Folds != nil {
			skip := req.Stack.LeftOut
			if skip == nil {
				if skip, err = LeftOut(cfg, req); err != nil {
					return early(err)
				}
			}
			plan.folds = &foldList{after: req.Stack.Folds.listedAfter(req.Stack.Line.Commits, skip), skip: skip}
		}
	}
	env := sequencerEnv
	refused := ""
	if plan.edits() {
		var b strings.Builder
		todoEditor(&b, plan)
		script, cleanup, err := writeScript(b.String())
		if err != nil {
			return early(err)
		}
		defer cleanup()
		env = append(slices.Clone(sequencerEnv), "GIT_SEQUENCE_EDITOR="+shellQuote(script))
		refused = foldsRefused(script)
	}
	args := append(append([]string{}, rebaseConfig...), "rebase", "--interactive", "--empty=drop")
	if plan.reapply {
		args = append(args, "--reapply-cherry-picks")
	}
	if req.Stack != nil && req.Stack.Autosquash {
		args = append(args, "--autosquash")
	}
	args = append(args, "--no-update-refs", "--no-gpg-sign")
	if req.Upstream != "" {
		args = append(args, "--onto", req.Onto, req.Upstream)
	} else {
		args = append(args, req.Onto)
	}
	if d.log != nil && os.Getenv("WT_SYNC_TRACE") != "" {
		fmt.Fprintf(d.log, "  $ git %s\n", strings.Join(args, " "))
	}
	_, err = gitEnv(req.Path, env, nil, args...)
	if req.Stack == nil {
		// No fold is planned in a rebase that is not of a stack.
		d.res.Replay = &ReplayPlan{Folds: []string{}}
	}
	if why, rerr := foldRefusal(req.Path, refused); rerr != nil {
		return d.fail(rerr)
	} else if why != "" {
		return d.fail(errors.New(why))
	}
	if req.Stack != nil {
		// The editor has run by now, whatever the rebase came to after it:
		// what it wrote is the plan every layer is checked against.
		todo, rerr := os.ReadFile(plan.stack.copy)
		_ = os.Remove(plan.stack.copy)
		if rerr != nil {
			// The editor leaves the list only when it ran: a list wt does
			// not edit has no layer to plan, and a rebase git refused to
			// start is drive's to report. One that started, finished or
			// stopped, has no plan for its layers without the list.
			if busy, _ := RebaseInProgress(req.Path); plan.edits() && (err == nil || busy) {
				return d.fail(fmt.Errorf("the rebase's list could not be read back: %w", rerr))
			}
		}
		if rerr == nil {
			if d.res.Layers, rerr = planLayers(req.Path, req.Epoch, req.Stack.Line, string(todo)); rerr != nil {
				return d.fail(rerr)
			}
			if d.res.Forks, rerr = planForks(req.Path, req.Epoch, req.Stack.Line, req.Stack.Forks, string(todo)); rerr != nil {
				return d.fail(rerr)
			}
			// Read only for the report: a failure is noted and leaves the
			// plan unknown, and never changes what the rebase does.
			planReplay := replayPlanOf
			if req.planReplay != nil {
				planReplay = req.planReplay
			}
			if d.res.Replay, rerr = planReplay(req.Path, req.Stack.Line, string(todo)); rerr != nil {
				d.noteUnread(rerr)
				d.res.Replay = nil
			}
			if d.res.Replay != nil {
				d.res.Replay.Observed = true
				d.watch = newFoldWatch(d.res.Replay)
			}
		}
	}
	return d.drive(err)
}

// checkedOut refuses a worktree that is not on the request's branch at the
// tip the run read: git rebases whatever HEAD is on. Nothing is put back,
// since a restore resets whatever is checked out too; a branch the run
// fast-forwarded first stays there, and the error names its old tip.
func (d *driver) checkedOut() error {
	why := ""
	if ref, on := repo.OnBranch(d.req.Path, d.req.Branch); !on {
		why = fmt.Sprintf("the worktree is no longer on %s (HEAD is %q)", d.req.Branch, ref)
	} else if head, err := d.git("rev-parse", "--verify", "HEAD"); err != nil || head != d.old {
		why = fmt.Sprintf("%s is at %s and the worktree at %s", d.req.Branch, git.ShortID(d.old, 7), git.ShortID(head, 7))
	}
	switch {
	case why == "":
		return nil
	case d.req.Safety.Ref != "":
		return fmt.Errorf("%s; nothing is rebased: run it again; the tip before the fast-forward is %s", why, d.req.Safety.Ref)
	}
	return fmt.Errorf("%s; nothing is rebased: run it again", why)
}

// foldRefusal is why the sequence editor refused git's list, as the file at
// path says it; "" when there is no such file.
func foldRefusal(dir, path string) (string, error) {
	if path == "" {
		return "", nil
	}
	b, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("why the rebase's list was refused could not be read: %w", err)
	}
	f := strings.Fields(string(b))
	if len(f) == 1 && f[0] == "order" {
		return "git's list is not the list the reorder planned: the line changed; run the look again", nil
	}
	if len(f) != 3 {
		return "", fmt.Errorf("why the rebase's list was refused does not read: %q", b)
	}
	// The list abbreviates ids, and so may what the editor took from it.
	named := func(id string) string {
		if id == "-" {
			return "no commit"
		}
		return git.ShortID(id, 7)
	}
	subject, _ := gitEnv(dir, nil, nil, "log", "-1", "--format=%s", f[0]) // only names it
	return fmt.Sprintf("git would fold %s %q behind %s, which the run analysed behind %s: what a fixup names changed; run the look again",
		named(f[0]), oneLinePlan(subject), named(f[2]), named(f[1])), nil
}

// stackMarksFor is the markers a rebase of a stack held on the line puts in
// its list, and where the editor leaves a copy of that list.
func stackMarksFor(req Request) (stackMarks, error) {
	gitDir, err := GitDir(req.Path)
	if err != nil {
		return stackMarks{}, err
	}
	copyPath := filepath.Join(gitDir, "wt-sync-stack-todo")
	if err := os.Remove(copyPath); err != nil && !os.IsNotExist(err) {
		return stackMarks{}, err
	}
	line := req.Stack.Line
	marks := stackMarks{prefix: StackMapPrefix + strconv.FormatInt(req.Epoch, 10) + "/", top: len(line.Layers),
		layerOf: line.layerOf(), copy: copyPath}
	if forks := req.Stack.Forks; len(forks) > 0 {
		pos := map[string]int{}
		for i, c := range line.Commits {
			pos[c] = i + 1
		}
		marks.forkPrefix = ForkMapPrefix + strconv.FormatInt(req.Epoch, 10) + "/"
		marks.forks = len(forks)
		marks.forksBelow = map[string]int{}
		for i, c := range line.Commits {
			for _, f := range forks {
				if pos[f] < i+1 {
					marks.forksBelow[c]++
				}
			}
		}
	}
	return marks, nil
}

// liftPlan is what the run does to the sequencer's list: marks is the picks
// it stops around, the commits changing a file a lifting rule claims; drops
// is the picks it takes out, the commits trunk already carries patch for
// patch, which git would have left out itself had the list not been asked
// to keep them (reapply) for a marked commit's sake.
type liftPlan struct {
	marks, drops []string
	reapply      bool
}

func (p liftPlan) edits() bool { return len(p.marks) > 0 || len(p.drops) > 0 }

// planLift reads the commits of base...branch the way the rebase selects
// them — the right side, merges left out — and sorts them into the plan.
func planLift(wtPath string, cfg *Config, t Target, branch string) (liftPlan, error) {
	var plan liftPlan
	patterns := cfg.liftPatterns()
	if len(patterns) == 0 {
		return plan, nil
	}
	commits, err := t.commits(wtPath, branch, "--right-only", "--no-merges")
	if err != nil {
		return plan, err
	}
	return liftOf(patterns, commits), nil
}

// liftOf is planLift of the commits the rebase replays.
func liftOf(patterns []string, commits []commitPaths) liftPlan {
	var plan liftPlan
	if len(patterns) == 0 {
		return plan
	}
	for _, c := range commits {
		switch {
		case touchesAny(patterns, c.Paths):
			plan.marks = append(plan.marks, c.SHA)
			if c.OnTrunk {
				plan.reapply = true
			}
		case c.OnTrunk:
			plan.drops = append(plan.drops, c.SHA)
		}
	}
	if !plan.reapply {
		// git leaves them out itself.
		plan.drops = nil
	}
	return plan
}

// writeScript writes a sequence editor to a private directory and returns
// its path and what removes it. git runs it once, for the one command it is
// handed to; nothing reads it after.
func writeScript(body string) (string, func(), error) { return writeScriptIn(tempDir, body) }

// writeScriptIn is writeScript in a directory temp makes.
func writeScriptIn(temp func(pattern string) (string, func(), error), body string) (string, func(), error) {
	dir, cleanup, err := temp("wtsync-todo-")
	if err != nil {
		return "", nil, err
	}
	path := filepath.Join(dir, "edit-todo.sh")
	if err := os.WriteFile(path, []byte(body), 0o700); err != nil {
		cleanup()
		return "", nil, err
	}
	return path, cleanup, nil
}

// shellQuote quotes s for the shell git runs an editor through.
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// targetsRefusedFor is why req cannot run under --each-commit=targets, ""
// when it can: it folds the line's fixups, in place or, with a move! commit,
// onto another commit.
func targetsRefusedFor(req Request) (string, error) {
	if req.Stack == nil || !req.Stack.Autosquash || req.Edit != nil {
		return TargetsRefusal(req.Edit != nil), nil
	}
	if req.Onto == req.Stack.Line.Base {
		return "", nil
	}
	moves, err := HasMoves(req.Path, req.Stack.Line.Commits)
	if err != nil || moves {
		return "", err
	}
	return TargetsRefusal(false), nil
}

// Resume drives a rebase a previous run left stopped. The caller has already
// verified the worktree against the run's sidecar. A rebase that is no
// longer in progress is checked before it is believed finished: HEAD on the
// branch, the run's onto an ancestor of it, the tip moved, and moved from the
// old tip. An aborted, reset or restarted rebase is not this run's result,
// and certifying it would let a later undo discard commits the run never
// made.
func Resume(mainRoot string, cfg *Config, req Request, old string, safety Safety, log io.Writer) (Result, error) {
	defer releaseFoldEnd(req.Path)
	mode, err := EachCommitMode(req.EachCommit)
	if err != nil {
		return Result{Branch: req.Branch}, err
	}
	req.EachCommit = mode
	d := &driver{mainRoot: mainRoot, cfg: cfg, req: req, log: log, old: old, keep: true, resumed: true,
		res: Result{Branch: req.Branch, OldTip: old, Safety: safety, Edit: req.Edit, EachCommit: mode, Timings: req.timings(), Layered: req.Stack != nil || req.ReportLine != nil}, stepFailed: map[string]int{}, made: map[string]bool{}}
	d.res.Unchecked = slices.Clone(req.UncheckedBefore)
	if req.Epoch != 0 {
		// The parts the run folds are in its list already; their checks
		// are planned again from the refs it kept them under.
		if d.moves, err = KeptMoves(mainRoot, req.Branch, req.Epoch); err != nil {
			return d.res, err
		}
	}
	if d.res.SignaturesDropped, err = signedCount(req.Path, req.base(), old); err != nil {
		return d.res, err
	}
	busy, err := RebaseInProgress(req.Path)
	if err != nil {
		return d.res, err
	}
	if busy {
		err = d.resumeLayersInRebase()
	} else {
		err = d.resumeLayersAfterRebase()
	}
	if err != nil {
		return d.res, err
	}
	if rp := req.ReportPlan; rp != nil && rp.Observed {
		// The run's record of the folds it saw run goes on, so what this
		// resume sees is added to it.
		plan := *rp
		plan.Folded, plan.Checks = slices.Clone(rp.Folded), slices.Clone(rp.Checks)
		d.res.Replay = &plan
		if busy {
			if d.watch, err = startAt(req.Path, &plan); err != nil {
				return d.res, err
			}
		} else {
			d.watch = newFoldWatch(&plan)
			d.watch.executed, d.watch.parted = slices.Clone(rp.Folded), slices.Clone(rp.Parted)
		}
	}
	if !busy {
		if err := d.verifyFinished(); err != nil {
			return d.res, err
		}
		// An interrupt after the rebase ended: its count is still unsaid.
		if err := d.loadPassedOver(false); err != nil {
			return d.res, err
		}
		defer d.sayUnchanged()
		return d.finish()
	}
	if err := d.loadPassedOver(true); err != nil {
		return d.fail(err)
	}
	// An interrupt may have left a layer's steps half done.
	if err := d.undoLayerSteps(); err != nil {
		return d.fail(err)
	}
	// Where the sequencer sits decides how the run gets going again. A
	// handover left it at a conflict, or after a pick whose lift was refused
	// with what a person staged waiting to be amended in: --continue is the
	// move. A resume interrupted at one of the run's own stops left it at a
	// break, before a pick that may need a lift, or after that pick with the
	// lift not yet done: the break is taken as the run takes one, and the
	// pick after it is handled here before anything continues. The marker
	// the break wrote is what tells the interrupted stop from a handed-over
	// one: the run forgets it once it has handled the pick.
	p, err := RebaseProgress(req.Path)
	if err != nil {
		return d.fail(err)
	}
	if d.watch != nil && req.HandedHead != "" {
		if err := d.partCommittedAt(p, req.HandedHead); err != nil {
			return d.fail(err)
		}
	}
	atPick, atEdit := false, false
	if e := req.Edit; e != nil {
		// The note is the latest amend there is: written when a resume went
		// on from the edit stop or took a second amend at the edited
		// commit's check stop, and read even when the handover names an
		// amend, since a resume cut short after either never recorded it.
		amended, err := readAmended(req.Path)
		if err != nil {
			return d.fail(err)
		}
		if amended != "" && amended != e.Amended {
			e2 := *e
			e2.Amended = amended
			d.req.Edit, d.res.Edit = &e2, &e2
			req.Edit = &e2
		}
	}
	editing, err := d.atEditStop(p)
	if err != nil {
		return d.fail(err)
	}
	switch {
	case p.Command == "break":
		// The loop takes the break as a run would: a lift's break before a
		// pick, or a check stop, whose checks run again at HEAD — a check
		// that failed and was handed over, which a person has amended or
		// added to since, or one an interrupt cut short.
		if err := d.markTodo(); err != nil {
			return d.fail(err)
		}
		if err := d.refreshAmend(); err != nil {
			return d.fail(err)
		}
		d.recheck = true
		return d.drive(nil)
	case editing:
		// The edit stop: what HEAD is now is what the person made of the
		// commit, which the rest of the line is replayed onto and the
		// content check holds the line to. A check of the commit runs
		// again at HEAD, whatever git recorded of the amend.
		head, err := d.git("rev-parse", "HEAD")
		if err != nil {
			return d.fail(err)
		}
		if err := noteAmended(req.Path, head); err != nil {
			return d.fail(err)
		}
		e := *req.Edit
		e.Amended = head
		d.req.Edit, d.res.Edit = &e, &e
		atEdit = true
	case p.Command == "edit" && p.Applied:
		before, ok, err := readBefore(req.Path)
		if err != nil {
			return d.fail(err)
		}
		d.before, atPick = before, ok
	}
	// The handover left the list without the run's own stops; the picks
	// still to come that may need a version lift get them back.
	if err := d.markTodo(); err != nil {
		return d.fail(err)
	}
	if atEdit {
		d.recheck = slices.Contains(d.checks, d.req.Edit.Commit)
		if d.recheck {
			// The edit is a check to run again, amended or not.
			if err := d.noteStarted(d.req.Edit.Commit); err != nil {
				return d.fail(err)
			}
		}
	}
	if d.req.Edit != nil && !atEdit && !atPick && !p.Applied && p.Index != req.HandedAt {
		// A conflict no handover recorded, which a person reached with git
		// alone and resolved. Which files it really conflicted on is
		// rebuilt from the pick itself; only those are the person's. At the
		// stop the handover recorded, the handover already says which.
		paths, err := d.conflictedAt(p)
		if err != nil {
			return d.fail(fmt.Errorf("the rebase is at %d/%d, a stop no handover recorded, and which files conflicted there cannot be told (%w): nothing is held for you, so it stays paused", p.Index, p.Total, err))
		}
		d.res.ByHand = append(d.res.ByHand, paths...)
	}
	if atPick {
		return d.drive(nil)
	}
	_, cerr := d.git("rebase", "--continue")
	return d.drive(cerr)
}

// atBreak is what the run does at a break it put before a pick: it records
// HEAD, what the pick is applied on, in memory and in the sequencer's
// directory for a resume, and continues. moved is what the continue
// returned, for drive; err is a failure of the bookkeeping itself.
func (d *driver) atBreak() (moved, err error) {
	head, err := d.git("rev-parse", "HEAD")
	if err != nil {
		return nil, err
	}
	d.before = head
	if err := noteBefore(d.req.Path, head); err != nil {
		return nil, err
	}
	_, moved = d.git("rebase", "--continue")
	return moved, nil
}

// beforePath is the marker a break writes: HEAD before the pick after it,
// kept in the sequencer's own directory so that git's abort or finish
// removes it with the rest.
func beforePath(wtPath string) (string, error) {
	dir, err := rebaseDir(wtPath)
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "wt-sync-before"), nil
}

func noteBefore(wtPath, head string) error {
	path, err := beforePath(wtPath)
	if err != nil {
		return err
	}
	return os.WriteFile(path, []byte(head+"\n"), 0o644)
}

func readBefore(wtPath string) (string, bool, error) {
	path, err := beforePath(wtPath)
	if err != nil {
		return "", false, err
	}
	b, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return strings.TrimSpace(string(b)), true, nil
}

func forgetBefore(wtPath string) error {
	path, err := beforePath(wtPath)
	if err != nil {
		return err
	}
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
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
	plan := todoPlan{liftPlan: lift, checks: d.checks, tips: atTips(d.req.EachCommit), targets: d.req.EachCommit == EachTargets, sources: d.moveSources}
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
	var b strings.Builder
	todoEditor(&b, plan)
	return editTodo(tempDir, d.req.Path, b.String())
}

// foldsLeft is, for a list with a fold still to run, the commit that closes a
// group and the folds of the open group already run; "" for a list with none.
func (d *driver) foldsLeft() (end string, open int, err error) {
	dir, err := rebaseDir(d.req.Path)
	if err != nil {
		return "", 0, err
	}
	// The lists as they are: the closing line says the group is closed, and one
	// left to run is written again.
	list := func(name string) ([][]string, error) {
		data, err := os.ReadFile(filepath.Join(dir, name))
		return listCommands(data), err
	}
	todo, err := list("git-rebase-todo")
	if err != nil || !slices.ContainsFunc(todo, isFoldCommand) {
		return "", 0, err
	}
	done, err := list("done")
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
func StripMarks(wtPath string) error { return stripMarks(wtPath, tempDir) }

// StripMarksOnExit is StripMarks for the handler of a signal, which is given
// no temporary directory after CloseTempDirs and removes its own before it
// exits.
func StripMarksOnExit(wtPath string) error { return stripMarks(wtPath, handlerTempDir) }

func stripMarks(wtPath string, temp func(pattern string) (string, func(), error)) error {
	dir, err := rebaseDir(wtPath)
	if err != nil {
		return err
	}
	todo, err := readList(dir, "git-rebase-todo")
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	marked := false
	for _, line := range strings.Split(string(todo), "\n") {
		if line == "break" || strings.HasPrefix(line, "break ") || strings.HasPrefix(line, "edit ") {
			marked = true
			break
		}
	}
	if !marked {
		return nil
	}
	// The edit --edit asked for is a person's stop, not the run's: it stays.
	keep, err := readEditMarker(wtPath)
	if err != nil {
		return err
	}
	var b strings.Builder
	plainEditorKeeping(&b, keep)
	return editTodo(temp, wtPath, b.String())
}

// MarksLeft is what a person is told when the run's stops could not be taken
// out of a list it is leaving to them.
func MarksLeft(err error) string {
	return fmt.Sprintf("the rebase's list still carries the run's own break and edit lines (%v): take them out with git rebase --edit-todo before continuing by hand, or wt sync resume handles them", err)
}

// editTodo runs git's --edit-todo with script as the sequence editor.
func editTodo(temp func(pattern string) (string, func(), error), wtPath, script string) error {
	path, cleanup, err := writeScriptIn(temp, script)
	if err != nil {
		return err
	}
	defer cleanup()
	env := append(slices.Clone(sequencerEnv), "GIT_SEQUENCE_EDITOR="+shellQuote(path))
	args := append(append([]string{}, rebaseConfig...), "rebase", "--edit-todo")
	if _, err := gitEnv(wtPath, env, nil, args...); err != nil {
		return fmt.Errorf("editing the rebase's list: %w", err)
	}
	return nil
}

func (d *driver) verifyFinished() error {
	if d.req.Edit != nil && FinishedUnmoved(d.req.Path, d.req.Branch, d.old) {
		return nil
	}
	total, err := withStepCommits(d.req.Path, d.req.Onto, d.req.Total, slices.Collect(maps.Keys(d.made)))
	if err != nil {
		return err
	}
	return VerifyFinished(d.req.Path, d.req.Branch, d.work(), d.req.Onto, d.old, total, d.req.Edit, d.req.Again)
}

// VerifyHandedOver is VerifyFinished for the rebase st was handed over from:
// the commits its per-layer steps made, after the handover too, are the run's.
func VerifyHandedOver(wtPath, work string, st State) error {
	total := st.Total
	layers, err := layersAfterRebase(wtPath, st.Epoch, st.Layers)
	if err != nil {
		return err
	}
	if layers != nil {
		if total, err = withStepCommits(wtPath, st.Onto, total, layers.Made); err != nil {
			return err
		}
	}
	return VerifyFinished(wtPath, st.Branch, work, st.Onto, st.OldTip, total, st.Edit, st.Again)
}

// withStepCommits is total, zero for not known, and those of made that are
// above onto.
func withStepCommits(wtPath, onto string, total int, made []string) (int, error) {
	if total <= 0 || len(made) == 0 {
		return total, nil
	}
	out, err := gitEnv(wtPath, rebaseEnv, nil, "rev-list", onto+"..HEAD")
	if err != nil {
		return 0, err
	}
	for _, c := range strings.Fields(out) {
		if slices.Contains(made, c) {
			total++
		}
	}
	return total, nil
}

// FinishedUnmoved says git finished a rebase of branch that left it on old, as
// an edit nobody amended does: HEAD's own log ends in that finish, where an
// abort or a reset is logged as such.
func FinishedUnmoved(wtPath, branch, old string) bool {
	head, err := gitEnv(wtPath, rebaseEnv, nil, "rev-parse", "HEAD")
	if err != nil || head != old {
		return false
	}
	if _, on := repo.OnBranch(wtPath, branch); !on {
		return false
	}
	last, err := gitEnv(wtPath, rebaseEnv, nil, "log", "-g", "-1", "--format=%gs", "HEAD")
	return err == nil && last == "rebase (finish): returning to refs/heads/"+branch
}

// VerifyFinished proves a rebase nobody is in the middle of actually
// completed, rather than having been aborted, quit or reset: HEAD on the
// branch, onto an ancestor of HEAD, HEAD moved off old, the branch's last
// move made from old, and no more commits on top of onto than the total
// the run set out to replay (fewer is a pick dropped as empty; zero means
// the total is not known and is not checked), besides those edit says were
// added at its edit stop and the line has. A rebase finished from any
// other tip, or with a commit made inside it, carries commits the run
// never made, and certifying it would let a later undo discard them. work
// is the name the refusals give undo. Resume checks it itself; a caller
// that must refuse before it takes a lock checks it first.
func VerifyFinished(wtPath, branch, work, onto, old string, total int, edit *EditStop, again string) error {
	restart := WayOut(Way{Work: work, Plan: true, Rebasing: true, Restart: true, Again: again})
	aborted := WayOut(Way{Work: work, Plan: true, Aborted: true, Again: again})
	moved := WayOut(Way{Work: work, Plan: true, Moved: true})
	if ref, on := repo.OnBranch(wtPath, branch); !on {
		return fmt.Errorf("HEAD is %q, not %s: this is not the rebase that was left here; %s", ref, branch, restart)
	}
	head, err := gitEnv(wtPath, rebaseEnv, nil, "rev-parse", "HEAD")
	if err != nil {
		return err
	}
	if head == old {
		// A run refuses while the plan is there, so wt sync rebase alone is not
		// a way out: undo clears the plan first.
		return fmt.Errorf("%s is back at the tip the run started from: %s", branch, aborted)
	}
	if _, code, err := gitEnvAllow(wtPath, rebaseEnv, nil, 1, "merge-base", "--is-ancestor", onto, "HEAD"); err != nil {
		return err
	} else if code == 1 {
		// HEAD is on the branch and off the old tip, and the run pinned no
		// result, so a plain undo would refuse the moved branch.
		return fmt.Errorf("%s is not on top of what the run was rebasing onto: the rebase did not finish as this run; %s", branch, moved)
	}
	// A rebase that finishes moves the branch once, from the tip it started
	// at, so the reflog entry before HEAD is that tip. Anything else — a
	// commit and a rebase of the person's own, a pull --rebase, or the commit
	// of a deferred step on an earlier try whose finish failed — cannot be
	// told apart from here, so none is certified. A reflog that cannot be
	// read proves nothing, so it refuses too.
	prev, err := gitEnv(wtPath, rebaseEnv, nil, "rev-parse", "--verify", "--quiet", "refs/heads/"+branch+"@{1}")
	if err != nil {
		return fmt.Errorf("%s's reflog cannot show that the rebase started from the run's tip (%s); %s", branch, git.ShortID(old, 7), moved)
	}
	if prev != old {
		return fmt.Errorf("%s was last moved from %s, not from the tip the run started from (%s): something besides the rebase committed on it, a person or a deferred step on an earlier try, and resume cannot tell which; %s", branch, git.ShortID(prev, 7), git.ShortID(old, 7), moved)
	}
	if total <= 0 {
		return nil
	}
	// A rebase finished from the run's tip onto the run's onto still has
	// room for a commit made inside it before the continue: the reflog
	// shows one move, from old, and the extra commit rides in it. The count
	// is the only thing that shows it. Fewer than total is a pick dropped
	// as empty, which is not a person's commit.
	out, err := gitEnv(wtPath, rebaseEnv, nil, "rev-list", "--count", onto+"..HEAD")
	if err != nil {
		return err
	}
	n, err := strconv.Atoi(out)
	if err != nil {
		return fmt.Errorf("counting %s..HEAD: %w", git.ShortID(onto, 7), err)
	}
	added := 0
	if edit.passed() {
		_, at, err := edit.MadeOn(wtPath, onto, "HEAD")
		if err != nil {
			return err
		}
		if _, why, err := edit.Added(wtPath); err != nil {
			return err
		} else if why == "" {
			// The first of them stands where the stopped commit did.
			for _, sha := range at[1:] {
				if sha != "" {
					added++
				}
			}
		}
	}
	if n > total+added {
		return fmt.Errorf("%s carries %d commits on top of what the run rebased onto, and the run set out to replay %d: something was committed inside the rebase; %s", branch, n, total, moved)
	}
	return nil
}

// VerifyLeft is VerifyFinished's twin for a rebase still in progress: it
// proves the one in wtPath is the one the handover st describes — moving
// st.Branch, replaying onto st.Onto, started from st.OldTip — and not a
// person's own, started after aborting the run's, perhaps from a commit of
// theirs. Continuing such a rebase would pin its result under the run's
// epoch, and aborting it would discard that commit with nothing pinning it.
// The onto and orig-head values are resolved to commits before they are
// compared, so an abbreviated or symbolic one can neither refuse the run's
// own rebase nor pass somebody else's. The error names what differs and
// nothing else; the caller says what it did not do.
func VerifyLeft(wtPath string, st State) error {
	notOurs := func(why string) error {
		return fmt.Errorf("the rebase in progress is not the one wt sync rebase left: %s", why)
	}
	t, ok, err := ReadRebaseTarget(wtPath)
	if err != nil {
		return err
	}
	if !ok {
		return notOurs("it is not a merge-backend rebase")
	}
	if t.HeadName != "refs/heads/"+st.Branch {
		return notOurs(fmt.Sprintf("it moves %s, not refs/heads/%s", t.HeadName, st.Branch))
	}
	want, err := commitOf(wtPath, st.Onto)
	if err != nil {
		return fmt.Errorf("the handover's onto %q is not a commit here: %w", st.Onto, err)
	}
	if got, err := commitOf(wtPath, t.Onto); err != nil || got != want {
		return notOurs(fmt.Sprintf("it replays onto %s, not %s", git.ShortID(t.Onto, 7), git.ShortID(want, 7)))
	}
	if got, err := commitOf(wtPath, t.OrigHead); err != nil || got != st.OldTip {
		return notOurs(fmt.Sprintf("it started from %s, not the tip the run started from (%s)", git.ShortID(t.OrigHead, 7), git.ShortID(st.OldTip, 7)))
	}
	return nil
}

// Commit is one commit named to a person: its id and its subject.
type Commit struct{ SHA, Subject string }

// Inside is what a handed-over rebase carries that an abort would discard
// and only HEAD's reflog would then name.
type Inside struct {
	// Head is the rebase's detached HEAD now: what an abort discards, and
	// what a forced undo pins.
	Head string
	// Commits is what was committed inside the rebase since the handover,
	// oldest first: a person's own commit of the stop's resolution, the
	// pick their own git rebase --continue committed before stopping again,
	// or an amend of the pick before the stop.
	Commits []Commit
	// Unproven says the sidecar predates the recorded head, so nothing
	// separates the run's own picks from a person's commits. Commits is
	// then every commit on top of onto, and even none of them proves
	// nothing: a pick dropped as empty and a commit made by hand cancel
	// out in a count. Undo treats an unproven handover as carrying
	// somebody's work.
	Unproven bool
}

// CommittedInside is what a handed-over rebase carries beyond the run's own
// picks, by comparing HEAD with the head the handover st recorded. A HEAD
// behind the recorded head on the run's own line (a reset backwards inside
// the rebase) is an error: what is there is not known to be the run's
// picks plus somebody's commits, so nothing can be pinned. An amend of the
// pick before the stop is not that: the amended commit is a sibling of the
// recorded head, not reachable from it, so it is reported as an inside
// commit, pinned and restorable like any other.
func CommittedInside(wtPath string, st State) (Inside, error) {
	head, err := gitEnv(wtPath, nil, nil, "rev-parse", "HEAD")
	if err != nil {
		return Inside{}, err
	}
	in := Inside{Head: head}
	if st.Head == "" {
		in.Unproven = true
		in.Commits, err = commitsIn(wtPath, st.Onto+"..HEAD")
		return in, err
	}
	if head == st.Head {
		return in, nil
	}
	if in.Commits, err = commitsIn(wtPath, st.Head+"..HEAD"); err != nil {
		return Inside{}, err
	}
	if len(in.Commits) == 0 {
		return Inside{}, fmt.Errorf("HEAD is at %s, behind where the run left the rebase (%s)", git.ShortID(head, 7), git.ShortID(st.Head, 7))
	}
	return in, nil
}

// commitsIn lists the commits of a revision range, oldest first.
func commitsIn(wtPath, rng string) ([]Commit, error) {
	out, err := gitEnv(wtPath, nil, nil, "log", "--reverse", "--format=%H %s", rng)
	if err != nil {
		return nil, err
	}
	var commits []Commit
	for _, line := range strings.Split(out, "\n") {
		if line == "" {
			continue
		}
		sha, subject, _ := strings.Cut(line, " ")
		commits = append(commits, Commit{SHA: sha, Subject: subject})
	}
	return commits, nil
}

// commitOf resolves rev to the commit it names in dir; an empty rev is an
// error rather than HEAD.
func commitOf(dir, rev string) (string, error) {
	if rev == "" {
		return "", errors.New("empty")
	}
	return gitEnv(dir, nil, nil, "rev-parse", "--verify", "--quiet", rev+"^{commit}")
}

// drive runs the stop-resolve-continue loop until the rebase finishes, fails
// or reaches a stop a person owns. err is what the command that got the
// rebase moving returned; a rebase no longer in progress with err nil is
// finished. A rebase still in progress with err nil is at a stop the run
// asked for: the break before a pick that may need a version lift, which
// exits clean, the edit after it, or the break after a pick to check, where
// the each_commit steps run at the commit as it stays.
func (d *driver) drive(err error) (Result, error) {
	defer d.sayUnchanged()
	lastIndex, lastUnmerged := -1, ""
	stops, limit := 0, 0
	for {
		busy, perr := RebaseInProgress(d.req.Path)
		if perr != nil {
			return d.fail(perr)
		}
		if !busy {
			if err != nil {
				return d.fail(fmt.Errorf("rebase: %w", err))
			}
			break
		}
		p, perr := RebaseProgress(d.req.Path)
		if perr != nil {
			return d.fail(perr)
		}
		if err := d.seeFolds(); err != nil {
			return d.fail(err)
		}
		// The guard below compares one stop with the one before it, which an
		// alternating unmerged set would walk straight past; this cap bounds
		// the loop whatever the sequencer does. Three stops per commit (a
		// break, a conflict, an edit) plus one for the end of its layer and
		// slack, or a flat 64 when the
		// sequencer reports no total.
		stops++
		if limit == 0 {
			if limit = 5*p.Total + 2; p.Total == 0 {
				limit = 64
			}
		}
		if stops > limit {
			return d.fail(fmt.Errorf("rebase did not converge after %d stops", limit))
		}
		recheck := d.recheck
		d.recheck = false
		if p.Command == "break" {
			sha, edited, cerr := d.checkAt()
			if cerr != nil {
				return d.fail(cerr)
			}
			if sha != "" {
				d.recheck = recheck
				skip, cerr := d.skipUnchanged(sha)
				d.recheck = false
				if cerr != nil {
					return d.fail(cerr)
				}
				if !skip {
					f, cerr := d.atCheck(sha, edited, p, recheck)
					if cerr != nil {
						return d.fail(cerr)
					}
					if f != nil {
						return d.failCheck(f)
					}
				}
			}
			n, end, lerr := d.layerAt()
			if lerr != nil {
				return d.fail(lerr)
			}
			if end {
				if lerr := d.atLayerEnd(n); lerr != nil {
					return d.fail(lerr)
				}
			}
			if refused, res, ferr := d.atFinal(); refused || ferr != nil {
				if ferr != nil && !refused {
					return d.fail(ferr)
				}
				return res, ferr
			}
			if sha != "" || end {
				_, err = d.git("rebase", "--continue")
				continue
			}
			if left, lerr := d.todoLeft(); lerr != nil {
				return d.fail(lerr)
			} else if !left && d.req.Edit != nil {
				// The break that ends an edit run's list: checked above.
				_, err = d.git("rebase", "--continue")
				continue
			}
			var berr error
			if err, berr = d.atBreak(); berr != nil {
				return d.fail(berr)
			}
			continue
		}
		conflicts, cerr := StagedConflicts(d.req.Path)
		if cerr != nil {
			return d.fail(cerr)
		}
		if l := d.req.look; l != nil {
			for i := range conflicts {
				conflicts[i].helpers = l.root
			}
		}
		unmerged := pathsOf(conflicts)
		if p.Index == lastIndex && (len(conflicts) == 0 || unmerged == lastUnmerged) {
			return d.fail(fmt.Errorf("rebase did not advance at %d/%d: %w", p.Index, p.Total, err))
		}
		lastIndex, lastUnmerged = p.Index, unmerged
		stop := StopResult{Index: p.Index, Total: p.Total, Commit: p.Commit, Subject: p.Subject}
		unresolved := false
		for _, c := range conflicts {
			r, rerr := resolveConflict(d.mainRoot, d.req.Trunk, d.cfg, c, d.req.Path)
			if rerr != nil {
				stop.Files = append(stop.Files, r.Outcome)
				logStop(d.log, stop)
				d.res.Stops = append(d.res.Stops, stop)
				return d.fail(rerr)
			}
			if r.Outcome.Resolved && !r.InPlace {
				if aerr := Apply(d.req.Path, c, r.Content); aerr != nil {
					return d.fail(aerr)
				}
			}
			if !r.Outcome.Resolved {
				unresolved = true
			}
			stop.Files = append(stop.Files, r.Outcome)
		}
		edit, eerr := d.isEdit(p)
		if eerr != nil {
			return d.fail(eerr)
		}
		var lifts []FileOutcome
		var lerr error
		if !edit || d.liftMarked(d.req.Edit.Commit) {
			// At the edit stop of a commit no lifting rule marked there is
			// no break before it recording what it was applied on: there is
			// nothing to lift.
			lifts, lerr = d.liftStop(p, conflicts, d.before)
		}
		if lerr != nil {
			return d.fail(lerr)
		}
		// The pick is handled: a resume finding the sequencer here continues
		// past it rather than handling it again.
		if err := forgetBefore(d.req.Path); err != nil {
			return d.fail(err)
		}
		for _, l := range lifts {
			if !l.Resolved {
				unresolved = true
			}
			stop.Files = append(stop.Files, l)
		}
		if edit && !unresolved {
			return d.editStop(p)
		}
		if len(stop.Files) == 0 {
			if p.Applied {
				// The stop the run asked for after a pick that may have
				// needed a lift, and did not: nothing happened here.
				_, err = d.git("rebase", "--continue")
				continue
			}
			// Stopped with nothing unmerged: rerere or a hook did it all, or
			// the sequencer stopped for a reason we do not handle. One
			// --continue is the honest move; the guard above catches a
			// second stop in the same place.
			stop.Files = append(stop.Files, messagesOutcome("stopped with nothing unmerged"))
		}
		logStop(d.log, stop)
		d.res.Stops = append(d.res.Stops, stop)
		if unresolved {
			if d.req.Stacked {
				// A resume never restores, and a stack parent is no
				// exception: the reset would throw away a person's own
				// resolution, which is worse than the stranded children the
				// restore exists to prevent. Say so and leave it alone.
				if d.keep {
					return d.fail(errors.New("this branch has descendants in the run, and resuming into a stop nobody claims cannot put it back without discarding your work"))
				}
				rerr := d.restore()
				d.res.Restored = rerr == nil
				return d.res, rerr
			}
			h, herr := d.handover(stop, conflicts)
			if herr != nil {
				return d.fail(herr)
			}
			// The rest of the list is a person's now, and the stops the
			// run put in it for itself would only stop them too: their own
			// git rebase --continue sees the list a plain rebase would.
			// Resume puts the stops back before it continues.
			if err := StripMarks(d.req.Path); err != nil {
				return d.fail(err)
			}
			if !d.req.Closes {
				// Not a failure: unrecorded folds are left unconfirmed, which
				// warns.
				d.noteUnsaved(d.saveFolds())
			} else if err := d.saveChecks(); err != nil {
				return d.fail(err)
			}
			d.res.Left = h
			return d.res, nil
		}
		_, err = d.git("rebase", "--continue")
	}
	// The loop leaves only with the sequencer finished.
	return d.finish()
}

// liftStop runs the version lift at a stop over the files the pick changed
// that git merged clean, and applies what it answers. Where the merged file
// is depends on the stop:
//
//   - At a conflict (not Applied), the pick is not committed: the merged
//     files are in the index, HEAD is what the pick is applied on, and a
//     lift is written and staged for --continue to commit with the rest.
//   - At an edit after a pick git committed (HEAD moved past before), the
//     merged files are HEAD's, applied on HEAD's parent. A lift is written
//     and staged, and --continue amends it into the pick: git's own edit
//     flow, which also carries a person's fix in after a refusal here.
//   - At an edit after a pick git dropped as empty (HEAD is still before),
//     nothing of the pick was committed and the merged files are HEAD's own.
//     A lift is committed under the pick's author and message, so the bump
//     commit trunk took patch for patch survives with its own number. A
//     refusal here has no commit for a person's fix to ride in, so the run
//     fails rather than hand over.
func (d *driver) liftStop(p Progress, conflicts []Conflict, before string) ([]FileOutcome, error) {
	if len(d.cfg.liftPatterns()) == 0 || p.Commit == "" {
		return nil, nil
	}
	head, err := d.git("rev-parse", "HEAD")
	if err != nil {
		return nil, err
	}
	sides := liftSides{base: p.Commit + "^", branch: p.Commit}
	dropped := false
	switch {
	case !p.Applied:
		sides.trunk, sides.merged = head, ":0:"
	case before == "":
		return nil, fmt.Errorf("at %d/%d after the pick, with no record of what it was applied on", p.Index, p.Total)
	case head == before:
		dropped = true
		sides.trunk, sides.merged = head, head+":"
	default:
		sides.trunk, sides.merged = before, head+":"
	}
	skip := map[string]bool{}
	for _, c := range conflicts {
		skip[c.Path] = true
	}
	lifts, err := liftAt(d.req.Path, d.cfg, sides, skip, d.mainRoot, d.req.Trunk)
	if err != nil {
		return nil, err
	}
	var outcomes []FileOutcome
	refused := false
	for _, l := range lifts {
		outcomes = append(outcomes, l.Outcome)
		if !l.Outcome.Resolved {
			refused = true
			continue
		}
		if err := stageFile(d.req.Path, l.Outcome.Path, l.Content); err != nil {
			return nil, err
		}
	}
	if dropped {
		if refused {
			var reasons []string
			for _, o := range outcomes {
				if !o.Resolved {
					reasons = append(reasons, o.Path+": "+o.Note)
				}
			}
			return outcomes, fmt.Errorf("%q is already on trunk and its version cannot be lifted: %s", p.Subject, strings.Join(reasons, "; "))
		}
		if len(lifts) > 0 {
			if _, err := d.git("commit", "--quiet", "--no-verify", "--no-gpg-sign", "-C", p.Commit); err != nil {
				return nil, fmt.Errorf("committing the lifted %q: %w", p.Subject, err)
			}
		}
	}
	return outcomes, nil
}

// stageFile writes content over a working file and stages it.
func stageFile(wtPath, path string, content []byte) error {
	return Apply(wtPath, Conflict{Path: path}, content)
}

// finish reads back what the completed rebase produced. Past this point the
// rewrite happened and is what the branch now is: failing to read it back is
// a reporting failure, not a reason to throw the work away, so nothing here
// restores.
func (d *driver) finish() (Result, error) {
	// What a retry of a reorder's finish goes on from, driving nothing.
	if d.req.reorder() != nil {
		d.res.LayerState = d.layerState()
	}
	unread := func(err error) (Result, error) {
		return d.res, fmt.Errorf("rebased but could not read the result: %w; the old tip is %s", err, d.res.Safety.Ref)
	}
	var err error
	if d.res.NewTip, err = d.git("rev-parse", "HEAD"); err != nil {
		return unread(err)
	}
	count, err := d.git("rev-list", "--count", d.req.Onto+"..HEAD")
	if err != nil {
		return unread(err)
	}
	if d.res.Replayed, err = strconv.Atoi(count); err != nil {
		return unread(err)
	}
	if d.watch != nil {
		// The rebase wt drove has gone on to its end: what it was at, and
		// what it had still to do, ran.
		d.watch.settle()
		d.res.Replay.Folded = slices.Clone(d.watch.executed)
		// Before anything after the rebase runs: an interrupt there must
		// leave the record with them.
		d.noteUnsaved(d.saveFolds())
	}
	if d.res.Replay != nil && !d.keep {
		// A rebase wt drove from its start to its end carried out its plan.
		d.res.Replay.Confirmed = true
	}
	d.reportReplay()
	return d.res, nil
}

// reportReplay names the commits the finished rebase emptied and the ones it
// left only tests of (emptied.go). It is a report: what cannot be read is
// said and leaves the lists empty.
func (d *driver) reportReplay() {
	in := ReplayInput{Cutoff: d.req.base(), Old: d.old, Onto: d.req.Onto, New: d.res.NewTip, Plan: cmp.Or(d.res.Replay, d.req.ReportPlan)}
	if d.cfg != nil {
		in.TestPaths = d.cfg.TestPaths
	}
	in.Line = d.req.ReportLine
	if s := d.req.Stack; s != nil {
		in.Line = &s.Line
	}
	if o := d.req.reorder(); o != nil {
		// The run drops the order! commits on purpose.
		in.Skip = o.Markers
	}
	if e := d.req.Edit; e != nil && e.Amended != "" {
		// The edit reports the commit it amended and the commits the amend
		// emptied, which the rebase dropped on purpose.
		in.Skip = []string{e.Commit}
		emptied, err := Emptied(d.req.Path, *e, d.old, d.req.Onto, d.res.NewTip)
		if err != nil {
			d.noteUnread(err)
			return
		}
		for _, c := range emptied {
			in.Skip = append(in.Skip, c.SHA)
		}
	}
	rep, err := ReportReplay(d.req.Path, in)
	if err != nil {
		d.noteUnread(err)
	}
	d.res.Emptied, d.res.TestsOnly = rep.Emptied, rep.TestsOnly
}

func (d *driver) noteUnread(err error) {
	if d.log != nil {
		fmt.Fprintf(d.log, "  note: which commits the rebase dropped as empty could not be read: %v\n", err)
	}
}

// handover records the stop the run is leaving: what a person owns, and what
// each strategy staged — a blob id, or a deletion, which is a resolution a
// script is allowed to make (ResolveInWorktree accepts any outcome that
// leaves nothing unmerged). Resume compares against this to prove nothing
// was hand-merged where a strategy owns the file.
func (d *driver) handover(stop StopResult, conflicts []Conflict) (*Handover, error) {
	h := &Handover{
		Index: stop.Index, Total: stop.Total, Commit: stop.Commit, Subject: stop.Subject,
		Conflicts: conflicts, Files: stop.Files, Staged: map[string]string{},
		Context: GapsAt(d.req.Gaps, stop.Commit),
	}
	d.res.LayerState = d.layerState()
	copied, err := d.trunkCopy(stop.Commit)
	h.TrunkCopy = copied
	if err != nil && d.log != nil {
		fmt.Fprintf(d.log, "  note: whether the target carries %s reworked could not be read, so this stop offers no drop: %v\n", git.ShortID(stop.Commit, 7), err)
	}
	for _, f := range stop.Files {
		if !f.Resolved {
			h.Left = append(h.Left, f.Path)
			continue
		}
		// Literal: as a pathspec, a name like v[1].txt also matches v1.txt,
		// and the first record would be the wrong file's blob.
		out, err := d.git("--literal-pathspecs", "ls-files", "--stage", "-z", "--", f.Path)
		if err != nil {
			return nil, fmt.Errorf("%s: reading what %s staged: %w", f.Path, f.Strategy, err)
		}
		rec, _, _ := strings.Cut(out, "\x00")
		if rec == "" {
			h.Deleted = append(h.Deleted, f.Path)
			continue
		}
		meta, _, _ := strings.Cut(rec, "\t")
		fields := strings.Fields(meta)
		if len(fields) != 3 {
			return nil, fmt.Errorf("%s: cannot read its index entry (%q)", f.Path, rec)
		}
		h.Staged[f.Path] = fields[1]
	}
	return h, nil
}

// trunkCopy is the target's commit with commit's subject and author, among
// those it added since the replayed range began; nil for none.
func (d *driver) trunkCopy(commit string) (*TrunkCopy, error) {
	t := d.req.target()
	base, err := t.base(d.mainRoot, d.old)
	if err != nil {
		return nil, err
	}
	return trunkCopyOf(d.mainRoot, base, t.Onto, commit)
}

func pathsOf(cs []Conflict) string {
	var ps []string
	for _, c := range cs {
		ps = append(ps, c.Path)
	}
	sort.Strings(ps)
	return strings.Join(ps, "\x00")
}

func logStop(log io.Writer, s StopResult) {
	if log == nil {
		return
	}
	parts := []string{fmt.Sprintf("  stop %d/%d %q", s.Index, s.Total, s.Subject)}
	for _, f := range s.Files {
		mark, note := "✗", f.Note
		if f.Resolved {
			mark, note = "✓", f.By()
		}
		parts = append(parts, strings.TrimSpace(mark+" "+f.Path+" "+note))
	}
	fmt.Fprintln(log, strings.Join(parts, "  "))
}

// signedCount counts the commits in base..tip that carry a signature. A
// rewrite drops every signature, so the result says how many were lost.
func signedCount(wtPath, base, tip string) (int, error) {
	out, err := gitEnv(wtPath, nil, nil, "log", "--format=%G?", base+".."+tip)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, l := range strings.Split(out, "\n") {
		if l != "" && l != "N" {
			n++
		}
	}
	return n, nil
}

// StopPaths is every path a rebase stopped on, stop by stop, leaving out the
// stand-in for a stop with nothing unmerged.
func StopPaths(stops []StopResult) []string {
	var paths []string
	for _, s := range stops {
		for _, f := range s.Files {
			if f.Path != messagesPath {
				paths = append(paths, f.Path)
			}
		}
	}
	return paths
}

// AtHandoverStop is whether the rebase in wtPath is still where the handover
// st left it: the same stopped commit, the same number of commands done, and
// HEAD on the recorded head, or one commit above it (the person's resolution
// of the stopped commit), or, at a check stop or an edit, an amend of it.
// Only then has wt driven every pick of the replay: a rebase finished by
// hand, a partial --continue, or a skip past the stop has not, and what its
// result lacks may have been reworded rather than dropped.
func AtHandoverStop(wtPath string, st State) bool {
	if st.Head == "" {
		return false
	}
	if busy, err := RebaseInProgress(wtPath); err != nil || !busy {
		return false
	}
	p, err := RebaseProgress(wtPath)
	if err != nil || p.Index != st.Stop {
		return false
	}
	if st.TodoHash == "" || TodoHash(wtPath) != st.TodoHash {
		// A list edited by hand (a marker moved, an exec added, a pick
		// reordered, reworded or dropped) is not the replay wt planned.
		return false
	}
	if st.StoppedCommit != "" && p.Commit != "" &&
		!strings.HasPrefix(st.StoppedCommit, p.Commit) && !strings.HasPrefix(p.Commit, st.StoppedCommit) {
		return false
	}
	head, err := gitEnv(wtPath, nil, nil, "rev-parse", "HEAD")
	if err != nil {
		return false
	}
	if head == st.Head {
		return true
	}
	parent, err := gitEnv(wtPath, nil, nil, "rev-parse", "HEAD^")
	if err != nil {
		return false
	}
	if parent == st.Head {
		return true
	}
	if st.Check != nil || st.AtEdit {
		was, err := gitEnv(wtPath, nil, nil, "rev-parse", st.Head+"^")
		return err == nil && parent == was
	}
	return false
}

// TodoHash is a hash of the sequencer's list of what is still to replay in
// the rebase in wtPath, "" when it cannot be read.
func TodoHash(wtPath string) string {
	file, err := sequencerDir(wtPath, "rebase-merge/git-rebase-todo")
	if err != nil {
		return ""
	}
	b, err := os.ReadFile(file)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// timings is the record the run fills: the caller's, or a new one.
func (r Request) timings() *Timings {
	if r.Timings != nil {
		return r.Timings
	}
	return NewTimings()
}

// seeFolds takes the folds the sequencer has run into the plan the result
// carries, which a stop records for the resume to go on from.
func (d *driver) seeFolds() error {
	if d.watch == nil || d.res.Replay == nil {
		return nil
	}
	before, was := len(d.watch.executed), *d.res.Replay
	if busy, err := RebaseInProgress(d.req.Path); err == nil && busy {
		if err := d.watch.look(d.req.Path); err != nil {
			return err
		}
	}
	d.watch.record(d.res.Replay)
	if len(d.watch.executed) != before || len(d.res.Replay.Parted) != len(was.Parted) || d.res.Replay.Seen != was.Seen || d.res.Replay.SeenLast != was.SeenLast || d.res.Replay.Floor != was.Floor {
		// Recorded as they are seen, so a handover or an interrupt at any
		// point leaves the record with them.
		d.noteUnsaved(d.saveFolds())
	}
	return nil
}

// noteUnsaved says, once, that the folds this resume saw could not be kept
// in the stack's record.
func (d *driver) noteUnsaved(err error) {
	if err == nil || d.unsavedNoted {
		return
	}
	d.unsavedNoted = true
	if d.log != nil {
		fmt.Fprintf(d.log, "  note: the folds seen so far could not be kept in the stack's record, so a later resume or report cannot confirm them: %v\n", err)
	}
}

// updateStackRecord applies change to a resume's stack record. The first
// run's record is its caller's to write.
func (d *driver) updateStackRecord(change func(rec *StackRecord)) error {
	if !d.keep || d.req.Epoch == 0 {
		return nil
	}
	rec, ok, err := ReadStackRecord(d.mainRoot, d.req.Epoch)
	if err != nil || !ok {
		return err
	}
	change(rec)
	return WriteStackRecord(d.mainRoot, rec)
}

// saveFolds keeps what a resume saw of the folds and their checks in the
// stack's record, so the resume after the stop it hands over at goes on from
// it. A run's first stop is recorded by its caller, with the whole plan. Only a
// run that closes fixups stops over an error.
func (d *driver) saveFolds() error {
	if d.watch == nil || !d.keep || d.req.Epoch == 0 {
		return nil
	}
	rec, ok, err := ReadStackRecord(d.mainRoot, d.req.Epoch)
	switch {
	case err != nil:
		return err
	case !ok || rec.Replay == nil || !rec.Replay.Observed:
		return errors.New("the stack's record is gone")
	}
	d.watch.record(rec.Replay)
	rec.Replay.Checks = d.res.Replay.Checks
	return WriteStackRecord(d.mainRoot, rec)
}
