// Package retire implements wt remove and wt sweep: taking a worktree away,
// or putting it in quarantine, once nothing in it would be lost.
package retire

import (
	"cmp"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/anlindstrom/wt/internal/agents"
	"github.com/anlindstrom/wt/internal/commands/kit"
	"github.com/anlindstrom/wt/internal/commands/supersetws"
	"github.com/anlindstrom/wt/internal/commands/syncrun"
	"github.com/anlindstrom/wt/internal/git"
	"github.com/anlindstrom/wt/internal/jsonout"
	"github.com/anlindstrom/wt/internal/naming"
	"github.com/anlindstrom/wt/internal/quarantine"
	"github.com/anlindstrom/wt/internal/refpins"
	"github.com/anlindstrom/wt/internal/repo"
	"github.com/anlindstrom/wt/internal/wtsync"
)

// RemoveOptions carries the caller's confirmation policy.
//
// Confirm is a function rather than a bool because whether to ask is a question
// about the terminal, not about the repository, and terminals are the CLI
// layer's business. A nil Confirm removes without asking — which is what a
// hook, a script and `--yes` all want.
type RemoveOptions struct {
	Confirm kit.Confirm[Plan]
	// Force is what the removal goes past, category by category: an idle
	// or a busy agent session in the worktree, a session listing that
	// failed, files git status is told not to look at, and a git worktree
	// lock whose holder is still running. Nothing forces past uncommitted
	// work, an operation in progress, or commits only the checkout's HEAD
	// holds.
	Force kit.ForceSet
	// Agents are the agent sessions to check the worktree against. Nil
	// lists them; an empty slice means there are none. AgentsErr
	// is a listing the caller could not get, which refuses the way a
	// listing that fails here does. Relist lists them again right before
	// the checkout goes; nil lists them the way Agents did.
	Agents    []agents.Agent
	AgentsErr error
	Relist    func() ([]agents.Agent, error)
	// DryRun prints the plan and stops.
	DryRun bool
	// Landed answers whether a branch at tip is a pull request GitHub merged
	// into trunk, and which. `wt sweep` passes the listing it has just read;
	// nil reads the cache, which is all a plain `wt remove` may do.
	Landed func(branch, tip string) int
	// Quarantine is a new folder, absolute, to move the worktree into
	// instead of deleting it; "" deletes it.
	Quarantine string
	// QuarantineHooks are the quarantine.Hooks a test runs the move with; nil but in tests.
	QuarantineHooks *quarantine.Hooks
	// AfterFinalCheck runs between the last read of the checkout and the
	// first change: a test writes there what a real editor would. AfterRefDeleted
	// runs between the branch's ref delete and its config removal, and an
	// error from it ends the removal there, as a crash would. Nil but in
	// tests.
	AfterFinalCheck func()
	AfterRefDeleted func(name string) error
	// Result, when set, receives what the removal did, effect by effect.
	Result *RemoveResult
	// Expect is the token wt remove --dry-run --json gave: the removal
	// refuses, touching nothing, unless the plan it makes now has that token.
	Expect string
	// Journal records the plan and the run for --json; nil records nothing.
	Journal *RemoveJournal
	// KeepSuperset leaves the worktree's Superset workspace alone: Superset
	// is not asked anything.
	KeepSuperset bool
	// Reap ends the processes working in the checkout before it goes:
	// SIGTERM, then SIGKILL after reapGrace. Without it they are named and
	// left running.
	Reap bool
	// Scan is the process table already read, for a sweep's many plans;
	// nil reads it for this plan.
	Scan func() (*agents.ProcessScan, error)
	// keepBusy keeps the worktree for the processes working in it, unless
	// Reap ends them: a sweep takes only what nothing is using.
	keepBusy bool
	// idleFor keeps the worktree until it has been idle that long; 0 does not ask.
	idleFor time.Duration
	// threads is what T3 Code says of the threads on each worktree of a
	// sweep, asked about together; nil asks for this plan.
	threads map[string]kit.Threads
}

// RemoveResult is what a removal did, effect by effect, as far as it got.
type RemoveResult struct {
	// Outcome is one of the Remove* outcomes.
	Outcome string
	// Worktree is what became of the checkout: one of the Worktree*
	// values. CheckoutMoved and AdminMoved say which moves a quarantine
	// made, Quarantine is its folder.
	Worktree      string
	Quarantine    string
	CheckoutMoved bool
	AdminMoved    bool
	// Branch is what the branch step came to — quarantine.BranchDeleted,
	// Untouched, Kept or Failed — and "" when the run did not get that
	// far. BranchName and BranchTip are the branch the plan read. Pin is
	// where a deleted branch was moved to, "" when it was not.
	Branch     string
	BranchName string
	BranchTip  string
	Pin        string
	// RunID is the run under refs/wt-swept/ the branch was moved into, ""
	// when there is none.
	RunID string
	// Superset is what came of deleting the worktree's Superset workspace
	// — supersetws.StepDeregistered, supersetws.StepNotRegistered,
	// jsonout.StepSkipped or jsonout.StepFailed —
	// and "" when no worktree was removed. SupersetReason says why for a
	// skip or a failure.
	Superset       string
	SupersetReason string
	// Forced is the --force categories the removal went past.
	Forced kit.ForceSet
	// Reaped is the processes --reap ended, or tried to, and what each took.
	Reaped []agents.Reaped
	// Error is why the run refused or stopped, "" when it did neither.
	Error string
}

// What a removal came to.
const (
	// RemoveRemoved: the worktree is gone, or quarantined, and the branch
	// step did what the plan said.
	RemoveRemoved = "removed"
	// RemoveRemovedWithBranchProblem: the worktree is gone, and the branch
	// was left as it was on purpose — it moved, is no longer merged, or a
	// worktree took it.
	RemoveRemovedWithBranchProblem = "removedWithBranchProblem"
	// RemoveRefused: nothing was changed.
	RemoveRefused = "refused"
	// RemovePartial: something changed and a later step failed: the
	// second move, or the branch step.
	RemovePartial = "partial"
)

// What became of the checkout.
const (
	WorktreeRemoved     = "removed"
	WorktreeQuarantined = "quarantined"
	// WorktreeKept is a checkout left where it was.
	WorktreeKept = "kept"
	// WorktreePartlyMoved is a quarantine that moved the checkout but not
	// its admin dir.
	WorktreePartlyMoved = "partlyMoved"
)

// landed asks the question RemoveOptions.Landed answers, falling back to the
// cache: a file read, no process and no network, so this runs from a git hook.
func (o RemoveOptions) landed(ctx *kit.Context, branch, tip string) int {
	if o.Landed != nil {
		return o.Landed(branch, tip)
	}
	return kit.LandedPR(ctx, branch, tip)
}

// BranchOutcome is what removal will do to the branch checked out in a
// worktree.
type BranchOutcome int

const (
	// BranchUntouched is an unmerged branch, whoever created it, a detached
	// HEAD and a branch already gone: only the checkout goes.
	BranchUntouched BranchOutcome = iota
	// BranchDeleted is a branch already merged into the main branch, whoever
	// created it: merged means nothing is lost.
	BranchDeleted
)

// MergeState is what is known about a branch's relation to the main branch.
// It is the fact a removal turns on, so it is read for every branch — a
// branch nobody here created still has a merge state, and a user reading the
// plan wants it whoever made the branch.
type MergeState int

const (
	// MergeUnknown is a detached HEAD, a branch already deleted, or a
	// repository with no main branch to compare against.
	MergeUnknown MergeState = iota
	// Merged is a branch the main branch already contains.
	Merged
	// Unmerged is a branch carrying commits the main branch does not have.
	Unmerged
	// Applied is a branch trunk does not contain whose every commit is on
	// trunk already under another id — rebased or cherry-picked there, as a
	// rebase merge on GitHub leaves it. Deleting it loses nothing.
	Applied
)

// Plan is what a removal is about to do, assembled before anything is touched.
//
// It exists because the branch outcome is the surprising half of this command —
// a worktree is obviously deleted, but whether the branch is deleted or kept
// depends on facts the user cannot see from the argument they typed. Printing
// it first turns a destructive command into one you can check.
type Plan struct {
	planFacts
	deps planDeps
}

// planFacts is everything a plan read from the repository and the options
// it was given: what two readings of a worktree are compared on.
type planFacts struct {
	Path    string
	Branch  string // the branch checked out there, "" when detached
	Outcome BranchOutcome
	Reason  string // why an outcome of BranchUntouched was reached
	// Dirty is anything uncommitted in the checkout, its submodules
	// included, read so that no configuration can hide it. StatusError is
	// why it could not be read, which refuses rather than reads as clean.
	Dirty       bool
	StatusError string
	// Hidden are unedited files git status is told not to look at
	// (assume-unchanged, or skip-worktree and on disk). An edited one is
	// Dirty.
	Hidden []string
	// Moved are submodules checked out at another commit than the one
	// recorded, with nothing else changed in them.
	Moved []string
	// Nested are other worktrees whose checkouts are inside this one, and
	// would go with it.
	Nested []string
	// Operation is a git operation stopped halfway there — "rebase",
	// "merge", "cherry-pick", "revert", "bisect" — or "" for none.
	Operation string
	// Head is the commit checked out there, "" before the first commit.
	Head string
	// Unreachable is each tip whose commits nothing would hold once the
	// removal is done, counted against every ref and worktree HEAD that
	// survives it; ReachError is why that could not be worked out.
	Unreachable []Lost
	ReachError  string
	// Sessions are the agent sessions working in the checkout, idle or
	// busy; SessionsError is why they could not be listed, ThreadsError why
	// T3 Code could not be asked about a thread noted there.
	Sessions      agents.Sessions
	SessionsError string
	ThreadsError  string
	// Merge, Ahead and Base are the branch's standing against trunk: Base is
	// the ref the answer is about (the one containing it when merged, the one
	// counted against otherwise), and Ahead is how many commits it carries
	// that Base does not, meaningful only when Merge is Unmerged.
	Merge MergeState
	Ahead int
	Base  string
	// Tip is the commit the branch was at when the plan was made. A merged
	// branch is deleted only while it is still there.
	Tip string
	// MergedPR is a pull request GitHub merged into trunk at exactly Tip,
	// which is what says the work landed when a squash or rebase merge has
	// left the branch looking unmerged to git. Sweep reads it from GitHub,
	// remove from the cache — a merge is permanent, so that cannot go stale.
	MergedPR int
	// Locked is git's own lock on the checkout, which stops it being removed
	// at all. LockReason is git's text for it, LockHolder names whoever wt
	// could work out is behind it, and LockHeld says that holder is still
	// there — a lock is held unless it is proved stale.
	Locked     bool
	LockReason string
	LockHolder string
	LockHeld   bool
	// LockPid is the process the reason named, 0 when it named none.
	LockPid int
	// SyncLock is what holds the worktree's wt-sync.lock — a sync run,
	// another removal or wt migrate — or why that cannot be told; "" for
	// nothing.
	SyncLock string
	// Force is what the caller lets the removal go past.
	Force kit.ForceSet
	// MainBranch is carried on the plan so rendering needs nothing but the
	// plan itself.
	MainBranch string
	// AdminDir is the worktree's own git dir, .git/worktrees/<id>, ""
	// when it cannot be read.
	AdminDir string
	// identity tells the worktree from another one put at Path since.
	identity string
	// Quarantine is the folder the checkout is to be moved into instead of
	// deleted, "" to delete it; QuarantineError is why it cannot be.
	Quarantine      string
	QuarantineError string
	// KeepSuperset leaves the Superset workspace alone.
	KeepSuperset bool
	// Holder is the tool whose directory the worktree is in, Foreign where
	// none's is. Orca removes its worktrees, and their branches, itself.
	Holder naming.Layout
	// Processes are the processes working in the checkout that wt does not
	// spare (agents.ScanProcesses says which it spares); ProcessesError is
	// why they could not be found. Reap ends them before the checkout goes;
	// keepBusy refuses for them instead.
	Processes      []agents.Process
	ProcessesError string
	Reap           bool
	keepBusy       bool
	// Idle is how long the worktree has been left alone, read for a sweep
	// with --idle-for only.
	Idle idleness
}

// planDeps is what carrying out a plan needs: never compared, never printed.
type planDeps struct {
	// quarantineBy names the command in recovery.json.
	quarantineBy string
	// quarantineHooks are the options' QuarantineHooks, and afterFinalCheck
	// and afterRefDeleted its AfterFinalCheck and AfterRefDeleted.
	quarantineHooks *quarantine.Hooks
	afterFinalCheck func()
	afterRefDeleted func(name string) error
	// relist lists the sessions again for the check right before the
	// checkout goes.
	relist func() ([]agents.Agent, error)
	// who is where the sessions and the processes are read again.
	who *kit.Context
	// pins is the run a deleted branch is moved into; nil deletes it
	// outright, as a quarantine does, which pins it itself.
	pins *refpins.BranchPins
}

// Lost is a tip a removal would leave nothing holding.
type Lost struct {
	// Kind is LostBranch for the branch the removal deletes, LostHead for
	// the checkout's own HEAD, LostSubmodule for a submodule's commits.
	Kind  string
	OID   string
	Count int    // commits reachable from it and from nothing that survives
	Path  string // for LostSubmodule: the submodule, relative to the checkout
}

// The tips a removal can leave unreachable.
const (
	LostBranch    = "branch"
	LostHead      = "head"
	LostSubmodule = "submodule"
)

// Remove deletes the worktree named by arg, then decides what happens to its
// branch.
func Remove(ctx *kit.Context, arg string, opts RemoveOptions, w io.Writer) error {
	wt, err := kit.Locate(ctx, arg)
	if err != nil {
		return err
	}
	// Locate has just listed the worktrees; the plan wants the same entry.
	return removeWorktree(ctx, wt, opts, w)
}

// RemoveAt removes the worktree at path.
//
// The branch is read from the worktree rather than rebuilt from the work name:
// once the type can vary, the name no longer determines the branch, and a
// reconstructed name may belong to an unrelated branch that this would then
// delete. A detached HEAD and a branch outside the worktree convention both
// lose only the checkout; the branch, if any, is named in the plan and left
// alone.
func RemoveAt(ctx *kit.Context, path string, opts RemoveOptions, w io.Writer) error {
	return removeWorktree(ctx, worktreeRecord(ctx, path), opts, w)
}

// worktreeRecord is git's record of the worktree at path — its lock above all.
// The path stays as the caller spelled it, because that is the path every
// message about this removal names. A path git knows nothing about, or a list
// that cannot be read, leaves a record holding only the path: no lock, which
// is what the removal would have concluded anyway.
func worktreeRecord(ctx *kit.Context, path string) repo.Worktree {
	worktrees, err := ctx.Repo.Worktrees()
	if err != nil {
		return repo.Worktree{Path: path}
	}
	wt, ok := worktrees.ByPath(path)
	if !ok {
		return repo.Worktree{Path: path}
	}
	wt.Path = path
	return wt
}

func removeWorktree(ctx *kit.Context, wt repo.Worktree, opts RemoveOptions, w io.Writer) error {
	res, err := removeWorktreeResult(ctx, wt, opts, w)
	if err != nil && res.Error == "" {
		res.Error = err.Error()
	}
	if opts.Result != nil {
		*opts.Result = res
	}
	return err
}

func removeWorktreeResult(ctx *kit.Context, wt repo.Worktree, opts RemoveOptions, w io.Writer) (RemoveResult, error) {
	res := RemoveResult{Outcome: RemoveRefused, Worktree: WorktreeKept, Quarantine: opts.Quarantine}
	if _, err := os.Stat(wt.Path); err != nil {
		return res, fmt.Errorf("no worktree at %s", wt.Path)
	}
	plan := planFor(ctx, wt, opts)
	res.BranchName, res.BranchTip = plan.Branch, plan.Tip
	plan.Render(w)
	if opts.Expect != "" || opts.Journal != nil {
		token := removeToken(ctx, plan)
		opts.Journal.planned(ctx, plan, jsonout.Deref(token))
		if opts.Expect != "" && jsonout.Deref(token) != opts.Expect {
			return res, errRemovePlanChanged
		}
	}

	// The lock is decided before the question, because the question does not
	// change the answer: a directory somebody is working in is not removed
	// because a prompt was answered quickly.
	if plan.blockedByLock() {
		hint := "pass --force=lock to break the lock"
		if f := plan.forceWould(); f != 0 {
			hint = "pass " + (plan.Force | f).Flag() + " to break the lock and remove it"
		}
		return res, fmt.Errorf("%s is locked and its holder is still there: %s\n"+
			"  Finish or stop it, or %s", wt.Path, plan.LockHolder, hint)
	}
	if why := plan.refusal(); why != "" {
		hint := ""
		if f := plan.forceWould(); f != 0 {
			hint = "\n  pass " + (plan.Force | f).Flag() + " to remove it anyway"
		}
		if _, ok := plan.lost(LostHead); ok {
			hint += "\n  keep them on a branch first: git -C " + wt.Path + " branch <name>"
		}
		return res, fmt.Errorf("%s was not removed: %s%s", wt.Path, why, hint)
	}
	if opts.DryRun {
		fmt.Fprintln(w, "Nothing was removed: --dry-run.")
		return res, nil
	}

	if opts.Confirm != nil {
		if !opts.Confirm(plan) {
			fmt.Fprintln(w, "Nothing was removed.")
			return res, nil
		}
		// The prompt can stay open for a while, and another session can land
		// commits meanwhile: a branch shown as merged may no longer be. The
		// delete does not re-ask that question — it carries out the plan — so
		// this re-read is what stands between a stale answer and somebody's
		// commits. The plan the user confirmed is the plan that runs, or
		// nothing runs. git's record is read again too: a lock can be taken
		// while the prompt is open, and that is a change to the plan.
		if fresh := planFor(ctx, worktreeRecord(ctx, wt.Path), opts); !fresh.same(plan) {
			if vanished, err := removedMeanwhile(ctx, plan, w); vanished {
				return res, err
			}
			fmt.Fprintln(w, "The worktree changed while the prompt was open. Removal would now do this:")
			fresh.Render(w)
			fmt.Fprintln(w, "Nothing was removed.")
			return res, fmt.Errorf("the plan changed during confirmation; run the command again")
		}
	}
	opts.Journal.applying()
	if plan.Quarantine == "" {
		plan.deps.pins = &refpins.BranchPins{Command: "wt remove", WtVersion: kit.Version, Begun: opts.Journal.ran, AfterRef: opts.AfterRefDeleted}
	}
	res, err := plan.run(ctx, w)
	res.RunID = plan.deps.pins.Finish(ctx.Repo, w)
	return res, err
}

// planFor reads every fact a removal depends on, before any of them change.
// wt is git's record of the worktree, which the caller has already read.
//
// The branch still comes from BranchAt rather than from wt.Branch: mid-rebase
// those two differ, and the branch the sequencer will return HEAD to is not
// the branch this checkout has.
func planFor(ctx *kit.Context, wt repo.Worktree, opts RemoveOptions) Plan {
	p := Plan{planFacts: planFacts{Path: wt.Path, Branch: ctx.Repo.BranchAt(wt.Path),
		MainBranch: ctx.Config.MainBranch, Force: opts.Force.Implied(), KeepSuperset: opts.KeepSuperset,
		Reap: opts.Reap, keepBusy: opts.keepBusy},
		deps: planDeps{who: ctx, relist: func() ([]agents.Agent, error) { return opts.relistAgents(ctx) }}}
	p.Holder = ctx.Scheme().ToolLayout(p.Path)
	p.Idle = readIdle(p.Path, opts.idleFor)
	ctx.WarnOrcaRead()
	listed, agentsErr := opts.Agents, opts.AgentsErr
	if listed == nil && agentsErr == nil {
		if listed, agentsErr = ctx.ListAgents(); listed == nil {
			listed = []agents.Agent{}
		}
	}
	p.setSessions(ctx.SessionsIn(listed, agentsErr, p.Path))
	p.addThreads(ctx, opts.threads)
	p.readProcesses(ctx, opts.Scan, listed, agentsErr)
	p.readLock(wt)
	p.AdminDir, _ = repo.AdminDir(wt.Path)
	p.identity = identityOf(wt.Path)
	p.readSyncLock()
	p.readCheckout()
	p.deps.afterFinalCheck, p.deps.afterRefDeleted = opts.AfterFinalCheck, opts.AfterRefDeleted
	if opts.Quarantine != "" {
		p.Quarantine, p.deps.quarantineBy, p.deps.quarantineHooks = opts.Quarantine, "remove", opts.QuarantineHooks
		p.QuarantineError = quarantineProblem(ctx, p.Quarantine, p.Path, p.AdminDir, p.deps.quarantineHooks)
	}

	s, standingErr := mergeStanding(ctx, p.Branch)
	p.Merge, p.Ahead, p.Base, p.Tip = s.Merge, s.Ahead, s.Base, s.Tip
	if p.Merge == Unmerged || p.Merge == MergeUnknown {
		p.MergedPR = opts.landed(ctx, p.Branch, p.Tip)
	}

	switch {
	case p.Branch == "":
		p.Reason = "detached HEAD"
	case standingErr != nil:
		// Not knowing where the branch stands is neither gone nor merged.
		p.Reason = "git could not say where it stands: " + kit.OneLine(standingErr.Error())
	case p.Tip == "":
		// mergeStanding has just asked git for the branch's tip, and no tip is
		// a branch that is not there.
		p.Reason = "already gone"
	case p.Merge == Merged, p.Merge == Applied, p.MergedPR > 0:
		// Merged first, and whoever created the branch: nothing is lost, and
		// leaving it behind because wt did not make it only leaves litter.
		p.Outcome = BranchDeleted
	default:
		p.Reason = p.standing()
	}
	p.readReach(ctx)
	return p
}

// readProcesses finds the processes working in the checkout: from scan
// when the caller has read the table already, else from a scan sparing the
// agents listed. A listing that failed leaves the agents unknown, and
// then nothing is known to be safe to end.
func (p *Plan) readProcesses(ctx *kit.Context, scan func() (*agents.ProcessScan, error), listed []agents.Agent, agentsErr error) {
	procs, err := processesIn(ctx, p.Path, scan, listed, agentsErr)
	if err != nil {
		p.ProcessesError = kit.OneLine(err.Error())
		return
	}
	p.Processes = procs
}

// processesIn is the processes working in the worktree at path.
func processesIn(ctx *kit.Context, path string, scan func() (*agents.ProcessScan, error), listed []agents.Agent,
	agentsErr error) ([]agents.Process, error) {
	if scan == nil {
		if agentsErr != nil {
			return nil, fmt.Errorf("cannot tell which are agent sessions: %w", agentsErr)
		}
		scan = func() (*agents.ProcessScan, error) { return ctx.ScanProcesses(listed) }
	}
	s, err := scan()
	if err != nil {
		return nil, err
	}
	return s.In(path), nil
}

// reapGrace is how long SIGTERM has before SIGKILL.
var reapGrace = 5 * time.Second

func (p *Plan) setSessions(s agents.Sessions, err error) {
	if err != nil {
		p.SessionsError = err.Error()
		return
	}
	p.Sessions = s
}

// errReplaced is a plan for a worktree that another one has taken the place of.
var errReplaced = errors.New("another worktree is there now")

// identityOf names the worktree at path: its admin dir, and when git made it,
// since git gives a new worktree the name of one that is gone. "" where that
// cannot be read, which refuses a removal as a status that cannot be read.
func identityOf(path string) string {
	admin, err := repo.AdminDir(path)
	if err != nil {
		return ""
	}
	// Written when the worktree is made, and never again.
	info, err := os.Stat(filepath.Join(admin, "commondir"))
	if err != nil {
		return ""
	}
	return fmt.Sprintf("%s made at %d", admin, info.ModTime().UnixNano())
}

// replaces reports that p was read from another worktree than was, at the
// same path.
func (p Plan) replaces(was Plan) bool { return p.identity != "" && p.identity != was.identity }

// addThreads counts the T3 Code threads open on the worktree as sessions,
// where no session was found: one that is there may be the thread's own. A
// listing that failed does not answer for them. Where --force goes past the
// session, T3 is asked all the same: a thread it does not answer about, or one
// with a turn under way, need not be that session's.
// asked is their answer when the caller has it, nil to ask.
func (p *Plan) addThreads(ctx *kit.Context, asked map[string]kit.Threads) {
	found := len(p.Sessions) > 0
	idle, busy, unknown := p.Force.Has(kit.ForceIdleSessions), p.Force.Has(kit.ForceBusySessions), p.Force.Has(kit.ForceSessionsUnknown)
	if found && (!idle || busy && unknown) {
		return // no answer would change what happens
	}
	if asked == nil {
		asked = ctx.OpenThreads(p.Path)
	}
	on := asked[p.Path]
	for _, a := range on.Open {
		if !found || !a.Idle() {
			p.Sessions = append(p.Sessions, a)
		}
	}
	if on.Err != nil {
		// Never empty, which would read as an answer.
		p.ThreadsError = cmp.Or(kit.OneLine(on.Err.Error()), "no reason given")
	}
}

// sessionsUnknown is each reason the sessions in the checkout are not all
// known, as a person reads it.
func (p Plan) sessionsUnknown() []string {
	var why []string
	if p.SessionsError != "" {
		why = append(why, "cannot list agent sessions ("+p.SessionsError+")")
	}
	if p.ThreadsError != "" {
		why = append(why, p.threadsUnknown())
	}
	return why
}

// threadsUnknown is ThreadsError as a sentence.
func (p Plan) threadsUnknown() string {
	return "cannot ask T3 Code whether a thread is still open in it (" + p.ThreadsError + ")"
}

// relistAgents is the listing for the check right before the checkout
// goes: Relist, else the listing the plan was given, else claude's.
func (o RemoveOptions) relistAgents(ctx *kit.Context) ([]agents.Agent, error) {
	switch {
	case o.Relist != nil:
		return o.Relist()
	case o.AgentsErr != nil:
		return nil, o.AgentsErr
	case o.Agents != nil:
		return o.Agents, nil
	}
	return ctx.ListAgents()
}

// readCheckout reads what the files and the git dir say: anything
// uncommitted, anything hidden from status, an operation stopped halfway,
// and the commit checked out.
func (p *Plan) readCheckout() {
	st, err := repo.DirtyStrict(p.Path)
	if err != nil {
		p.StatusError = kit.OneLine(gitSaid(err))
	} else {
		p.Dirty, p.Hidden, p.Moved = st.Dirty, st.Hidden, st.Moved
	}
	op, err := repo.OperationInProgress(p.Path)
	if err != nil && p.StatusError == "" {
		p.StatusError = "its git dir cannot be read: " + err.Error()
	}
	p.Operation = op
	head, err := repo.HeadOf(p.Path)
	if err != nil && p.StatusError == "" {
		p.StatusError = kit.OneLine(err.Error())
	}
	p.Head = head
}

// readSyncLock reads wt sync's own lock on the worktree, which no git
// operation file shows while a run sits between two of its steps. An admin
// dir that cannot be read is readCheckout's to report.
func (p *Plan) readSyncLock() {
	if p.AdminDir != "" {
		p.setSyncLock(wtsync.HeldFor(p.AdminDir, time.Now(), wtsync.LockByRemoval))
	}
}

// setSyncLock records err, why wt sync's lock keeps the removal out.
func (p *Plan) setSyncLock(err error) { p.SyncLock = syncrun.SyncLockRefusal("it", err) }

// readReach works out what the whole removal leaves unreachable: the
// branch it deletes and this checkout's HEAD, each counted against every
// ref and worktree HEAD that survives it, and the commits of submodules
// whose repositories go with the checkout. A branch kept survives, so a HEAD
// on it loses nothing. It also finds the worktrees nested inside this one,
// which would go with it.
func (p *Plan) readReach(ctx *kit.Context) {
	worktrees, err := ctx.Repo.Worktrees()
	if err != nil {
		p.ReachError = kit.OneLine(gitSaid(err))
		return
	}
	for _, wt := range worktrees {
		if !repo.SamePath(wt.Path, p.Path) && repo.Inside(p.Path, wt.Path, true) {
			p.Nested = append(p.Nested, wt.Path)
		}
	}
	subs, err := repo.SubmoduleLosses(p.Path)
	if err != nil {
		p.ReachError = kit.OneLine(gitSaid(err))
		return
	}
	for _, l := range subs {
		p.Unreachable = append(p.Unreachable, Lost{Kind: LostSubmodule, OID: l.OID, Count: l.Count, Path: l.Path})
	}
	var drop []string
	if p.Outcome == BranchDeleted {
		drop = []string{"refs/heads/" + p.Branch}
	}
	keep, err := ctx.Repo.Survivors(drop, p.Path)
	if err != nil {
		p.ReachError = kit.OneLine(gitSaid(err))
		return
	}
	count := func(kind, tip string) {
		n, err := ctx.Repo.CountLost(tip, keep)
		switch {
		case err != nil:
			p.ReachError = kit.OneLine(gitSaid(err))
		case n > 0:
			p.Unreachable = append(p.Unreachable, Lost{Kind: kind, OID: tip, Count: n})
		}
	}
	if p.Outcome == BranchDeleted {
		count(LostBranch, p.Tip)
	}
	if p.Head != "" && (p.Outcome != BranchDeleted || p.Head != p.Tip) {
		count(LostHead, p.Head)
	}
}

// problem is one reason a removal does not go ahead.
type problem struct {
	code string // why, as sweep's --json names it: a Kept* constant
	text string
	// force is the --force category that goes past it, 0 for none: only
	// somebody's claim on the directory, never work lost with it.
	force kit.ForceSet
}

// problems is every reason this removal would not go ahead, --force or not,
// in the order they are named.
func (p Plan) problems() []problem {
	var out []problem
	add := func(code, text string, force kit.ForceSet) {
		out = append(out, problem{code: code, text: text, force: force})
	}
	for _, why := range p.sessionsUnknown() {
		add(KeptSessionsUnknown, why, kit.ForceSessionsUnknown)
	}
	// Idle and busy sessions are forced apart, so each is a problem of
	// its own.
	var idle, busy agents.Sessions
	for _, a := range p.Sessions {
		if a.Idle() {
			idle = append(idle, a)
		} else {
			busy = append(busy, a)
		}
	}
	if len(idle) > 0 {
		add(KeptSession, kit.WhoLabel(idle)+" in it", kit.ForceIdleSessions)
	}
	if len(busy) > 0 {
		add(KeptSession, kit.WhoLabel(busy)+" in it", kit.ForceBusySessions)
	}
	if p.Locked && p.LockHeld {
		add(KeptLockHeld, heldLock(p), kit.ForceLock)
	}
	if p.SyncLock != "" {
		add(KeptSyncRun, p.SyncLock, kit.ForceLock)
	}
	if p.StatusError != "" {
		add(KeptStatusUnknown, "cannot read its status ("+p.StatusError+")", 0)
	}
	if p.Dirty {
		add(KeptDirty, "dirty", 0)
	}
	for _, sm := range p.Moved {
		add(KeptDirty, "submodule "+sm+" is not at the commit recorded for it "+
			"(git submodule update, or commit the new one)", 0)
	}
	if len(p.Nested) > 0 {
		add(KeptNestedWorktree, "the worktree "+someOf(p.Nested, 3)+" is inside it", 0)
	}
	if len(p.Hidden) > 0 {
		add(KeptHiddenChanges, "git status is told not to look at "+someOf(p.Hidden, 3), kit.ForceHiddenFiles)
	}
	if p.Operation != "" {
		add(KeptOperation, "a "+p.Operation+" is in progress", 0)
	}
	for _, l := range p.Unreachable {
		switch l.Kind {
		case LostHead:
			add(KeptHeadUnreachable, fmt.Sprintf("%s on its HEAD %s would be on no branch",
				kit.Count(l.Count, "commit"), git.ShortID(l.OID, 12)), 0)
		case LostSubmodule:
			add(KeptSubmoduleUnreachable, fmt.Sprintf("submodule %s has %s nothing outside this worktree holds (%s)",
				l.Path, kit.Count(l.Count, "commit"), git.ShortID(l.OID, 12)), 0)
		}
	}
	if p.ReachError != "" {
		add(KeptReachUnknown, "cannot tell what the removal would leave unreachable ("+p.ReachError+")", 0)
	}
	if p.QuarantineError != "" {
		add(ProblemQuarantineUnusable, "it cannot be moved aside: "+p.QuarantineError, 0)
	}
	if code, why := p.Idle.kept(); why != "" {
		add(code, why, 0)
	}
	// No --force goes past these: an agent's process is never ended, and
	// when it cannot be told which are agents, nothing is.
	// A sweep that cannot list the sessions keeps the worktree for that
	// already; under --reap it is named, since no --force goes past it.
	if p.ProcessesError != "" && (p.Reap || (p.keepBusy && p.SessionsError == "")) {
		add(KeptProcessesUnknown, "cannot tell which processes run in it ("+p.ProcessesError+")", 0)
	}
	if len(p.Processes) > 0 && p.keepBusy && !p.Reap {
		add(KeptProcesses, processesLabel(p.Processes)+" running in it", 0)
	}
	return out
}

// processesLabel names processes for a line of text: how many, and the
// pid and command of the first few.
func processesLabel(procs []agents.Process) string {
	names := make([]string, len(procs))
	for i, p := range procs {
		names[i] = fmt.Sprintf("%d (%s)", p.PID, p.Short(40))
	}
	n := "1 process"
	if len(procs) != 1 {
		n = fmt.Sprintf("%d processes", len(procs))
	}
	return n + ", " + someOf(names, 3)
}

// ProblemQuarantineUnusable is a quarantine folder that cannot be used: it
// exists, is on another volume, or is inside the repository. Sweep checks its
// folder before it plans, so this never reaches its --json.
const ProblemQuarantineUnusable = "quarantineUnusable"

// quarantineProblem is why the checkout at path and its admin dir cannot be
// moved into dir, "" when they can.
func quarantineProblem(ctx *kit.Context, dir, path, admin string, h *quarantine.Hooks) string {
	if admin == "" {
		return "its git dir under .git/worktrees cannot be read"
	}
	if err := quarantineOutside(ctx, dir); err != nil {
		return err.Error()
	}
	if err := quarantine.Check(dir, h, path, admin); err != nil {
		return err.Error()
	}
	return ""
}

// quarantineOutside refuses a quarantine folder inside any checkout of the
// repository or inside its git dir: another removal would take it with a
// checkout, and git's own files are git's.
func quarantineOutside(ctx *kit.Context, dir string) error {
	worktrees, err := ctx.Repo.Worktrees()
	if err != nil {
		return fmt.Errorf("cannot list the worktrees to check where %s is: %w", dir, err)
	}
	common, err := git.CommonDir(ctx.Repo.MainRoot)
	if err != nil {
		return fmt.Errorf("cannot read where the git dir is to check where %s is: %w", dir, err)
	}
	roots := []string{common}
	for _, wt := range worktrees {
		roots = append(roots, wt.Path)
	}
	// dir does not exist yet: its parent, symlinks resolved, says where it is.
	where := dir
	if parent, err := filepath.EvalSymlinks(filepath.Dir(dir)); err == nil {
		where = filepath.Join(parent, filepath.Base(dir))
	}
	for _, root := range roots {
		if repo.Inside(root, dir, false) || repo.Inside(root, where, false) || insideResolved(root, where) {
			return fmt.Errorf("%s is inside %s: the folder goes outside every checkout and the git dir", dir, root)
		}
	}
	return nil
}

func insideResolved(root, p string) bool {
	r, err := filepath.EvalSymlinks(root)
	return err == nil && repo.Inside(r, p, false)
}

// blocking is the problems that stop this removal: all of them, less the
// ones whose --force category was given.
func (p Plan) blocking() []problem {
	var out []problem
	for _, pr := range p.problems() {
		if !p.Force.Has(pr.force) {
			out = append(out, pr)
		}
	}
	return out
}

// forced is the --force categories this removal goes past.
func (p Plan) forced() kit.ForceSet {
	var f kit.ForceSet
	for _, pr := range p.problems() {
		if p.Force.Has(pr.force) {
			f |= pr.force
		}
	}
	return f
}

// refusal is why this removal will not go ahead, "" when it will.
func (p Plan) refusal() string {
	var why []string
	for _, pr := range p.blocking() {
		why = append(why, pr.text)
	}
	return strings.Join(why, ", ")
}

// forceWould is the --force categories that are all that stands between
// this plan and the removal, 0 when a problem no force goes past is there
// too, or none is.
func (p Plan) forceWould() kit.ForceSet {
	var f kit.ForceSet
	for _, pr := range p.blocking() {
		if pr.force == 0 {
			return 0
		}
		f |= pr.force
	}
	return f
}

// same reports two readings of a worktree as the same plan. Sessions count
// by who they are, not by what they are doing. A deleted branch's lost
// commits are what the removal reports, not a reason to refuse it: they
// change when a sweep removes another worktree holding the same tip. The
// losses that refuse are compared.
func (p Plan) same(q Plan) bool {
	a, b := p.planFacts, q.planFacts
	a.Sessions, b.Sessions = identities(a.Sessions), identities(b.Sessions)
	// Processes come and go; the ones there right before the checkout goes
	// are the ones reaped, or the ones a sweep refuses for.
	a.Processes, b.Processes, a.ProcessesError, b.ProcessesError = nil, nil, "", ""
	// Time passes between two readings; a use shows as a problem.
	a.Idle, b.Idle = idleness{}, idleness{}
	a.Unreachable, b.Unreachable = refusingLosses(a.Unreachable), refusingLosses(b.Unreachable)
	return reflect.DeepEqual(a, b)
}

func refusingLosses(lost []Lost) []Lost {
	var out []Lost
	for _, l := range lost {
		if l.Kind != LostBranch {
			out = append(out, l)
		}
	}
	return out
}

func identities(s agents.Sessions) agents.Sessions {
	var out agents.Sessions
	for _, a := range s {
		out = append(out, agents.Agent{ID: a.ID, Name: a.Name, Cwd: a.Cwd, PID: a.PID})
	}
	return out
}

// someOf names up to n of a list, and how many more there are.
func someOf(list []string, n int) string {
	if len(list) <= n {
		return strings.Join(list, ", ")
	}
	return fmt.Sprintf("%s and %d more", strings.Join(list[:n], ", "), len(list)-n)
}

// pidInReason finds the pid a lock reason names, if it names one. Claude Code
// writes "(pid 9253 start ...)"; nothing else is assumed.
var pidInReason = regexp.MustCompile(`\bpid (\d+)\b`)

// readLock fills in what git's worktree lock means for this removal: whether
// there is one, who is behind it, and whether they are still there.
//
// A lock is held unless it can be shown stale. Somebody took it on purpose,
// and the cost of being wrong runs one way: refusing costs a flag, breaking a
// live session's ground costs its work.
func (p *Plan) readLock(wt repo.Worktree) {
	if !wt.Locked {
		return
	}
	p.Locked, p.LockReason, p.LockHeld = true, wt.LockReason, true
	p.LockHolder = wt.LockReason
	if p.LockHolder == "" {
		p.LockHolder = "a lock with no reason given"
	}
	if m := pidInReason.FindStringSubmatch(wt.LockReason); m != nil {
		pid, _ := strconv.Atoi(m[1])
		p.LockPid = pid
		p.LockHeld = pidAlive(pid)
		return
	}
	// No pid to ask about: the sessions wt can see are the second opinion, and
	// finding one names the holder properly.
	if a := p.Sessions.Lead(); a != nil {
		p.LockHolder = kit.SessionLabel(a)
	}
}

// pidAlive reports whether a process is still there. Signal 0 checks for
// existence without touching it; a process owned by somebody else answers
// "permission denied", which is still an answer that it exists.
func pidAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	proc, err := os.FindProcess(pid)
	if err != nil {
		return false
	}
	err = proc.Signal(syscall.Signal(0))
	return err == nil || errors.Is(err, syscall.EPERM)
}

// blockedByLock reports the one state a removal will not talk itself out of.
func (p Plan) blockedByLock() bool {
	return p.Locked && p.LockHeld && !p.Force.Has(kit.ForceLock)
}

// standing is where a branch stands against trunk, as mergeStanding read it.
type standing struct {
	Merge MergeState
	Ahead int
	Base  string
	Tip   string
}

// mergeStanding reads where a branch stands against trunk. Merged means its
// tip is reachable from origin/<trunk> as last fetched or from the local
// trunk, the bases wt sweep uses: a pull request merged on GitHub counts even
// while the main checkout's trunk is behind. Applied is the next best answer:
// no base contains the tip, but one of them has every commit's change. Nothing
// is fetched, because remove runs from hooks. The count comes from git rather
// than from "is it merged", because "not merged" on its own does not say
// whether one commit or thirty are at stake; it is taken against the first
// base, origin/<trunk> when there is one. A tip git could not read is an
// error, never a branch that is gone.
func mergeStanding(ctx *kit.Context, branch string) (standing, error) {
	s := standing{Base: ctx.Config.MainBranch}
	if branch == "" {
		return s, nil
	}
	tip, ok, err := ctx.Repo.ResolveRef("refs/heads/" + branch)
	if err != nil || !ok {
		return s, err
	}
	s.Tip = tip
	bases, err := ctx.Repo.TrunkBases(ctx.Config.MainBranch)
	var none *repo.NoTrunkBaseError
	if errors.As(err, &none) {
		return s, nil
	} else if err != nil {
		return s, err
	}
	s.Merge, s.Base = Unmerged, bases[0].Name
	for i, b := range bases {
		n, ok := ctx.Repo.CommitsAhead(tip, b.Tip)
		if ok && n == 0 {
			s.Merge, s.Ahead, s.Base = Merged, 0, b.Name
			return s, nil
		}
		if i == 0 {
			s.Ahead = n
		}
	}
	for _, b := range bases {
		if ctx.Repo.Applied(tip, b.Tip) {
			// The count the plan prints is against the base it names.
			s.Merge, s.Base = Applied, b.Name
			s.Ahead, _ = ctx.Repo.CommitsAhead(tip, b.Tip)
			break
		}
	}
	return s, nil
}

// appliedTo is the first base holding every commit of tip under another id,
// "" when none does.
func appliedTo(ctx *kit.Context, tip string, bases []repo.TrunkBase) string {
	for _, b := range bases {
		if ctx.Repo.Applied(tip, b.Tip) {
			return b.Name
		}
	}
	return ""
}

// removedMeanwhile handles a plan that changed under the prompt because
// something else is removing the worktree: an agent session ending, an editor
// closing its workspace, another wt. Telling the user to run the command again
// would send them after a checkout that is no longer there, so this waits
// briefly for the deletion to finish and then says what is left. vanished is
// false when the worktree is still there to be removed.
func removedMeanwhile(ctx *kit.Context, plan Plan, w io.Writer) (vanished bool, err error) {
	if !worktreeGone(ctx, plan.Path) {
		if plan.Dirty || !repo.Vanishing(plan.Path) {
			return false, nil
		}
		for deadline := time.Now().Add(vanishWait); !worktreeGone(ctx, plan.Path) && time.Now().Before(deadline); {
			time.Sleep(vanishWait / 20)
		}
	}
	if !worktreeGone(ctx, plan.Path) {
		fmt.Fprintln(w, "Files are disappearing from the worktree: something else is removing it.")
		fmt.Fprintln(w, "wt removed nothing.")
		return true, fmt.Errorf("%s is being removed by something else; wt list shows when it is done", plan.Path)
	}
	fmt.Fprintln(w, "Something else removed the worktree while the prompt was open; wt removed nothing.")
	if plan.Branch == "" {
		return true, nil
	}
	_, ok, err := ctx.Repo.ResolveRef("refs/heads/" + plan.Branch)
	switch {
	case err != nil:
		fmt.Fprintf(w, "  whether branch %s is still here, git could not say: %s\n", plan.Branch, gitSaid(err))
	case !ok:
		fmt.Fprintf(w, "  branch %s is gone too\n", plan.Branch)
	default:
		fmt.Fprintf(w, "  branch %s is still here\n", plan.Branch)
	}
	return true, nil
}

// vanishWait is how long a removal waits for a worktree somebody else is
// deleting to be gone. A var so tests need not sit through it.
var vanishWait = 3 * time.Second

// worktreeGone is a checkout with no directory left, or one git no longer
// lists.
func worktreeGone(ctx *kit.Context, path string) bool {
	if _, err := os.Stat(path); err != nil {
		return true
	}
	worktrees, err := ctx.Repo.Worktrees()
	if err != nil {
		return false
	}
	_, ok := worktrees.ByPath(path)
	return !ok
}

// removalFailed turns git's answer into wt's. git's own advice for a locked
// worktree is to run `remove -f -f`, which is not a command anyone here
// should type: the flag on this command is the one that means that.
func removalFailed(path string, err error) error {
	said := gitSaid(err)
	if strings.Contains(strings.ToLower(said), "lock") {
		return fmt.Errorf("git refused to remove %s: %s; try wt remove --force", path, said)
	}
	return fmt.Errorf("git refused to remove %s: %s", path, said)
}

// gitSaid reduces a git failure to the sentence worth showing: its first real
// line, without the "fatal:" and without git's advice to run something else.
func gitSaid(err error) string {
	return git.Reason(err, "use '", "hint:")
}

// stillMerged asks the merged question once more, in the moment before the
// branch is destroyed. It is a guard, not a decision: the plan decided this
// and nothing here can change the outcome, only stop it.
//
// A confirmed removal already re-reads the whole plan under the prompt, but
// --yes, a script and a hook go straight from the plan to the delete, and the
// delete does not ask whether the branch is merged: it only refuses a branch
// that moved.
func stillMerged(ctx *kit.Context, p Plan) error {
	// git cannot answer this for a squash- or rebase-merged branch, which
	// looks unmerged for ever. In its place: MergedPR is only set for a pull
	// request merged into trunk whose head commit is this tip, DeleteBranchAt
	// refuses a branch that has moved off it, and sweep re-reads the pull
	// request state before it acts.
	if p.MergedPR > 0 {
		return nil
	}
	now, err := mergeStanding(ctx, p.Branch)
	if err != nil {
		return fmt.Errorf("branch %s could not be re-read before deleting it, so nothing was deleted: %w", p.Branch, err)
	}
	if now.Merge == Merged || now.Merge == Applied {
		return nil
	}
	found := "cannot be compared with it any more — one of the two has gone"
	if now.Merge == Unmerged {
		found = "is " + aheadOf(now.Ahead, now.Base)
	}
	return fmt.Errorf("branch %s was merged into %s when the plan was made and %s now; "+
		"nothing was deleted", p.Branch, p.Base, found)
}

// Render writes the plan as the two things a user needs to check: which
// worktree this is, and what it will cost.
func (p Plan) Render(w io.Writer) {
	state := "clean"
	switch {
	case p.StatusError != "":
		state = "unknown: cannot read its status (" + p.StatusError + ")"
	case p.Dirty:
		state = "uncommitted changes"
	case len(p.Moved) > 0:
		state = "submodule " + someOf(p.Moved, 3) + " not at its recorded commit"
	}
	branch := "(none) — detached HEAD"
	if p.Branch != "" {
		branch = p.Branch + " — " + p.standing()
	}

	rows := [][]string{{"  path", p.Path}, {"  branch", branch}, {"  state", state}}
	if len(p.Hidden) > 0 {
		rows = append(rows, []string{"  hidden", "git status is told not to look at " + someOf(p.Hidden, 3)})
	}
	if p.Operation != "" {
		rows = append(rows, []string{"  operation", "a " + p.Operation + " is in progress"})
	}
	for _, why := range p.sessionsUnknown() {
		rows = append(rows, []string{"  sessions", why})
	}
	if len(p.Sessions) > 0 {
		rows = append(rows, []string{"  sessions", kit.WhoLabel(p.Sessions) + " in it"})
	}
	if p.Locked {
		rows = append(rows, []string{"  lock", p.lockLine()})
	}
	if p.SyncLock != "" {
		rows = append(rows, []string{"  sync lock", p.SyncLock})
	}
	_ = kit.PrintTable(w, rows)
	fmt.Fprintln(w)

	// A held lock ends the plan: what would happen to the branch is beside
	// the point when the checkout is not going anywhere. So does anything
	// else that refuses it, which the error names.
	if p.blockedByLock() {
		return
	}
	if p.refusal() != "" {
		fmt.Fprintln(w, "  nothing will be removed")
		fmt.Fprintln(w)
		return
	}
	if p.Holder == naming.Orca {
		fmt.Fprintln(w, "  ! this is Orca's layout: its workspace holds this path, and Orca removes")
		fmt.Fprintln(w, "    the worktree and its branch itself; remove the workspace in Orca instead")
	}
	for _, pr := range p.problems() {
		// A held lock has its own words on the line below.
		if pr.code != KeptLockHeld {
			fmt.Fprintf(w, "  ! --force: going past %s\n", pr.text)
		}
	}
	switch {
	case len(p.Processes) > 0 && p.Reap:
		fmt.Fprintf(w, "  first, %s will be stopped\n", processesLabel(p.Processes))
	case len(p.Processes) > 0:
		fmt.Fprintf(w, "  ! %s will keep running in it; --reap stops them\n", processesLabel(p.Processes))
	case p.ProcessesError != "":
		fmt.Fprintf(w, "  ! cannot tell what still runs in it (%s)\n", p.ProcessesError)
	}
	if p.Quarantine != "" {
		fmt.Fprintf(w, "  the checkout will be moved to %s%s\n", p.Quarantine, p.lockNote())
	} else {
		fmt.Fprintf(w, "  the checkout will be deleted%s\n", p.lockNote())
	}
	switch p.Outcome {
	case BranchDeleted:
		if p.MergedPR > 0 {
			fmt.Fprintf(w, "  the branch will be deleted (#%d merged on GitHub)\n", p.MergedPR)
			break
		}
		if p.Merge == Applied {
			fmt.Fprintf(w, "  the branch will be deleted (every commit is on %s)\n", p.Base)
			break
		}
		fmt.Fprintf(w, "  the branch will be deleted (merged into %s)\n", p.Base)
	default:
		if p.keepsBranch() {
			fmt.Fprintf(w, "  the branch will be kept: %s (%s)\n", p.Branch, p.Reason)
			break
		}
		fmt.Fprintf(w, "  no branch will be touched: %s\n", p.Reason)
	}
	if l, ok := p.lost(LostBranch); ok {
		fmt.Fprintf(w, "  its %s will then be on no branch: %s brings them back\n",
			kit.Count(l.Count, "commit"), p.restoreHint(l))
	}
	fmt.Fprintln(w)
}

// keepsBranch says the removal leaves a branch behind, under its own name.
func (p Plan) keepsBranch() bool { return p.Outcome == BranchUntouched && p.Tip != "" }

// lost is the tip of that kind the removal leaves unreachable, if any.
func (p Plan) lost(kind string) (Lost, bool) {
	for _, l := range p.Unreachable {
		if l.Kind == kind {
			return l, true
		}
	}
	return Lost{}, false
}

// restoreHint is the command that puts a deleted branch's commits back.
func (p Plan) restoreHint(l Lost) string {
	return "git branch " + p.Branch + " " + git.ShortID(l.OID, 12)
}

// lockLine is the lock as the plan shows it: git's own reason, and what wt
// worked out about whoever is behind it.
func (p Plan) lockLine() string {
	switch {
	case !p.LockHeld && p.LockPid > 0:
		return fmt.Sprintf("stale: %s — pid %d is gone", p.LockReason, p.LockPid)
	case !p.LockHeld:
		return fmt.Sprintf("stale: %s", p.LockHolder)
	case p.LockHolder != p.LockReason && p.LockReason != "":
		// A session found by wt rather than named in the reason.
		return fmt.Sprintf("%s — %s is working in it", p.LockReason, p.LockHolder)
	}
	return p.LockHolder + " — still there"
}

// lockNote says what will happen to the lock, on the line about the checkout
// it is holding.
func (p Plan) lockNote() string {
	switch {
	case !p.Locked:
		return ""
	case p.LockHeld:
		return ", breaking the lock above"
	}
	return ", releasing its stale lock first"
}

// standing is the branch's merge state in words, which the plan states for
// every branch: it is the fact that decides what removal costs.
func (p Plan) standing() string {
	switch {
	case p.Branch == "":
		return "detached HEAD"
	case p.Reason == "already gone":
		return "already gone"
	case p.MergedPR > 0 && p.Merge != Merged:
		// git still counts the original commits, so state both, and which
		// one the removal believes.
		return fmt.Sprintf("#%d merged on GitHub, squashed or rebased, so git still counts it %s",
			p.MergedPR, aheadOf(p.Ahead, p.Base))
	case p.Merge == Merged:
		return "merged into " + p.Base
	case p.Merge == Applied:
		return fmt.Sprintf("every commit is on %s under a new id, rebased or cherry-picked, so git still counts it %s",
			p.Base, aheadOf(p.Ahead, p.Base))
	case p.Merge == Unmerged:
		return "not merged: " + aheadOf(p.Ahead, p.Base)
	}
	return repo.NoTrunkHere(p.MainBranch) + " to compare with"
}

// aheadOf counts the work at stake: n commits base does not have. A branch
// with no count read — git could not answer — says only that it is unmerged,
// rather than claiming a zero it does not know.
func aheadOf(n int, base string) string {
	switch n {
	case 0:
		return "not merged into " + base
	case 1:
		return "1 commit ahead of " + base
	}
	return fmt.Sprintf("%d commits ahead of %s", n, base)
}

// run carries out the plan and reports what it did, effect by effect. Every
// decision was already made in planFor, so nothing here re-reads state that the
// removal itself has changed — except the checkout, read once more right before
// it goes. The checkout goes first, deleted or quarantined, and then the branch
// step, so a removal that fails leaves its branch where it was. Once the
// checkout is gone from its path, its Superset workspace goes too; it is looked
// up before, while the path still resolves. KeepSuperset asks Superset nothing.
func (p Plan) run(ctx *kit.Context, w io.Writer) (RemoveResult, error) {
	workspaces := supersetws.Kept(ctx)
	if !p.KeepSuperset {
		workspaces = supersetws.Find(ctx, p.Path)
	}
	res, err := p.remove(ctx, w)
	if res.Worktree == WorktreeRemoved || res.Worktree == WorktreeQuarantined {
		res.Superset, res.SupersetReason = workspaces.Deregister(ctx, p.Path, w)
	}
	return res, err
}

// remove is run without Superset.
func (p Plan) remove(ctx *kit.Context, w io.Writer) (RemoveResult, error) {
	res := RemoveResult{Outcome: RemoveRefused, Worktree: WorktreeKept, Quarantine: p.Quarantine,
		BranchName: p.Branch, BranchTip: p.Tip}
	// Before the last look at the checkout: a process may write a file as
	// it stops, and that file is then work the recheck sees.
	if p.Reap || p.keepBusy {
		reaped, err := p.clearProcesses(w)
		res.Reaped = reaped
		if err != nil {
			return res, fmt.Errorf("%s was not removed: %w", p.Path, err)
		}
	}
	admin, err := repo.AdminDir(p.Path)
	if err != nil {
		return res, fmt.Errorf("%s was not removed: its git dir cannot be read: %w", p.Path, err)
	}
	// Held until the checkout is gone, so no sync run starts in it after the
	// last check.
	defer syncrun.WatchSignals(w, nil)()
	syncLock, lockErr := wtsync.AcquireAs(admin, time.Now(), wtsync.LockByRemoval)
	defer syncrun.ReleaseSyncLock(w, p.Path, syncLock)
	now, why := p.recheck(lockErr)
	if why != nil {
		hint := ""
		if f := now.forceWould(); f != 0 {
			hint = "\n  pass " + (p.Force | f).Flag() + " to remove it anyway"
		}
		return res, fmt.Errorf("%s was not removed: %w%s", p.Path, why, hint)
	}
	res.Forced = p.forced() | now.forced()
	if p.deps.afterFinalCheck != nil {
		p.deps.afterFinalCheck()
	}
	var rec *quarantine.Record
	if p.Quarantine != "" {
		if rec, err = p.beginQuarantine(ctx, admin); err != nil {
			return res, err
		}
		defer rec.UnlockDir()
		if err := p.moveIntoQuarantine(ctx, w, rec, syncLock, &res); err != nil {
			return res, err
		}
	} else {
		if err := p.releaseLock(ctx, w); err != nil {
			return res, err
		}
		if err := ctx.Repo.RemoveWorktree(p.Path); err != nil {
			return res, p.lockAgain(ctx, w, removalFailed(p.Path, err))
		}
		res.Worktree = WorktreeRemoved
	}
	res.Outcome = RemoveRemoved

	removed := "worktree removed"
	if rec != nil {
		removed = "worktree moved to " + p.Quarantine
	}
	result, msg, err := p.branchStep(ctx)
	res.Branch = result
	if p.deps.pins != nil {
		res.Pin = refpins.PinHolding(ctx.Repo.MainRoot, p.deps.pins.RunID, p.Branch, p.Tip)
	}
	if rec != nil {
		if jerr := rec.RecordBranch(result, err); jerr != nil {
			res.Outcome = RemovePartial
			return res, jerr
		}
	}
	restore := ""
	switch {
	case rec != nil:
		restore = fmt.Sprintf("  wt restore %s puts it back\n", p.Quarantine)
	case res.Pin != "":
		restore = fmt.Sprintf("  %s puts the branch back\n", strings.Join(refpins.RestoreFromRun(p.deps.pins.RunID, p.Branch), " "))
	}
	switch result {
	case quarantine.BranchFailed:
		res.Outcome = RemovePartial
		fmt.Fprintf(w, "! partly done: %s, but the branch step failed\n%s", removed, restore)
		return res, err
	case quarantine.BranchKept:
		res.Outcome = RemoveRemovedWithBranchProblem
		fmt.Fprintf(w, "✓ %s\n%s", removed, restore)
		return res, err
	}
	if msg == "" {
		fmt.Fprintf(w, "✓ %s\n", removed)
	} else {
		fmt.Fprintf(w, "✓ %s; %s\n", removed, msg)
	}
	fmt.Fprintf(w, "%s", restore)
	if l, ok := p.lost(LostBranch); ok && res.Pin == "" && p.Outcome == BranchDeleted {
		fmt.Fprintf(w, "  %s restores its commits\n", p.restoreHint(l))
	}
	return res, nil
}

// releaseLock takes git's lock off the checkout, a stale one or one --force
// breaks, and says so.
func (p Plan) releaseLock(ctx *kit.Context, w io.Writer) error {
	if !p.Locked {
		return nil
	}
	if err := ctx.Repo.UnlockWorktree(p.Path); err != nil {
		return fmt.Errorf("could not release the lock on %s: %s", p.Path, gitSaid(err))
	}
	if p.LockHeld {
		fmt.Fprintf(w, "! broke the lock on the checkout: %s\n", kit.OneLine(p.LockHolder))
	} else {
		fmt.Fprintf(w, "- released a stale lock: %s\n", kit.OneLine(p.LockHolder))
	}
	return nil
}

// lockAgain puts back, with its reason, the lock releaseLock took off a
// checkout git then refused to remove, and says so; failed is that refusal,
// returned with the lock that could not be put back when it could not.
func (p Plan) lockAgain(ctx *kit.Context, w io.Writer, failed error) error {
	if !p.Locked {
		return failed
	}
	if err := ctx.Repo.LockWorktree(p.Path, p.LockReason); err != nil {
		return fmt.Errorf("%w; its lock is released and could not be put back: %s", failed, gitSaid(err))
	}
	fmt.Fprintf(w, "- put the lock back: %s\n", kit.OneLine(p.LockHolder))
	return failed
}

// ErrMovedSincePlan is a branch or checkout kept because it is no longer at
// the commit the plan showed. A sweep counts it as kept, not failed.
var ErrMovedSincePlan = errors.New("moved after the plan was made")

// keptError is a branch the branch step kept on purpose: msg is the line wt
// prints, and cause, for errors.As, the reason git or wt gave.
type keptError struct {
	cause error
	msg   string
}

func (e *keptError) Error() string { return e.msg }
func (e *keptError) Unwrap() error { return e.cause }

// branchStep carries out the plan's branch outcome once the checkout is
// gone. result is one of quarantine's Branch* values: BranchKept is a step
// turned down on purpose, BranchFailed one git failed; err says why for
// both. msg is the clause the success line ends with.
func (p Plan) branchStep(ctx *kit.Context) (result, msg string, err error) {
	switch p.Outcome {
	case BranchDeleted:
		if err := stillMerged(ctx, p); err != nil {
			return quarantine.BranchKept, "", err
		}
		// Only at the tip the plan showed, so a commit that lands after the
		// plan is never deleted with the branch. Both refuse a branch another
		// worktree is using, which update-ref would not. Without a
		// quarantine, which pins the branch itself, it is moved into a pin
		// under refs/wt-swept/ rather than deleted outright.
		del := func() error { return ctx.Repo.DeleteBranchAt(p.Branch, p.Tip, p.deps.afterRefDeleted) }
		if p.deps.pins != nil {
			del = func() error { _, err := p.deps.pins.Move(ctx.Repo, p.Branch, p.Tip); return err }
		}
		if err := del(); err != nil {
			var inUse *repo.BranchInUseError
			var configStayed *repo.BranchConfigStayedError
			switch {
			case errors.As(err, &configStayed):
				return quarantine.BranchFailed, "", err
			case errors.As(err, &inUse):
				return quarantine.BranchKept, "", &keptError{cause: inUse, msg: fmt.Sprintf(
					"branch %s is merged into %s but was kept: %s is using it", p.Branch, p.Base, inUse.Path)}
			case errors.Is(err, repo.ErrWorktreesUnknown):
				return quarantine.BranchKept, "", fmt.Errorf("branch %s is merged into %s but was kept: %w", p.Branch, p.Base, err)
			}
			// A tip that cannot be read falls through to the delete's own error.
			if now, ok, _ := ctx.Repo.ResolveRef("refs/heads/" + p.Branch); ok && now != p.Tip {
				return quarantine.BranchKept, "", fmt.Errorf("branch %s was kept: it %w", p.Branch, ErrMovedSincePlan)
			}
			return quarantine.BranchFailed, "", fmt.Errorf("branch %s is merged into %s, but deleting it failed: %s",
				p.Branch, p.Base, gitSaid(err))
		}
		switch {
		case p.MergedPR > 0:
			msg = fmt.Sprintf("branch %s was merged as #%d and has been deleted", p.Branch, p.MergedPR)
		case p.Merge == Applied:
			msg = fmt.Sprintf("every commit of %s is on %s, so the branch has been deleted", p.Branch, p.Base)
		default:
			msg = fmt.Sprintf("branch %s was merged into %s and has been deleted", p.Branch, p.Base)
		}
		return quarantine.BranchDeleted, msg, nil
	}
	if p.keepsBranch() {
		msg = fmt.Sprintf("branch %s is kept (%s)", p.Branch, p.Reason)
	}
	return quarantine.BranchUntouched, msg, nil
}

// beginQuarantine writes the folder p.Quarantine and its journal, before
// anything moves, and returns the journal holding the folder's lock.
func (p Plan) beginQuarantine(ctx *kit.Context, admin string) (*quarantine.Record, error) {
	dir := p.Quarantine
	if err := quarantine.Check(dir, p.deps.quarantineHooks, p.Path, admin); err != nil {
		return nil, fmt.Errorf("%s was not removed: %w", p.Path, err)
	}
	checkoutID, err := quarantine.Identify(p.Path)
	if err != nil {
		return nil, err
	}
	adminID, err := quarantine.Identify(admin)
	if err != nil {
		return nil, err
	}
	gitFile, err := os.ReadFile(filepath.Join(p.Path, ".git"))
	if err != nil {
		return nil, fmt.Errorf("%s was not removed: %w", p.Path, err)
	}
	rec := quarantine.Record{Command: p.deps.quarantineBy, Repo: ctx.Repo.MainRoot, GitFile: string(gitFile),
		CommonDir: filepath.Dir(filepath.Dir(admin)), WorktreeID: filepath.Base(admin),
		Checkout: quarantine.Place{Path: p.Path, Quarantined: filepath.Join(dir, "checkout"),
			Device: checkoutID.Device, Inode: checkoutID.Inode},
		Admin: quarantine.Place{Path: admin, Quarantined: filepath.Join(dir, "admin"),
			Device: adminID.Device, Inode: adminID.Inode},
		Head: jsonout.Strp(p.Head)}
	if p.Branch != "" && p.Tip != "" {
		plan := quarantine.BranchPlanNone
		if p.Outcome == BranchDeleted {
			plan = quarantine.BranchPlanDelete
		}
		rec.Branch = &quarantine.Branch{Name: p.Branch, Tip: p.Tip, Plan: plan}
	}
	r, err := quarantine.Begin(dir, rec, p.deps.quarantineHooks)
	if err != nil {
		return nil, fmt.Errorf("%s was not removed: %w", p.Path, err)
	}
	return r, nil
}

// moveIntoQuarantine moves the checkout and its admin dir into the folder r
// is the journal of, each step written there before and after it runs: git's
// lock with the quarantine's reason, so no prune takes the registration while
// the checkout is away, then the checkout, then the admin dir, whose move is
// the unregistration. Nothing is deleted. syncLock is let go once the admin
// dir has moved with it inside.
func (p Plan) moveIntoQuarantine(ctx *kit.Context, w io.Writer, r *quarantine.Record, syncLock *wtsync.Lock, res *RemoveResult) error {
	dir, admin := p.Quarantine, r.Admin.Path
	if err := r.Set(quarantine.StepLock, quarantine.Running, nil); err != nil {
		return err
	}
	if err := p.releaseLock(ctx, w); err != nil {
		_ = r.Set(quarantine.StepLock, quarantine.Failed, err)
		return err
	}
	if err := ctx.Repo.LockWorktree(p.Path, quarantine.LockReason(dir)); err != nil {
		err = fmt.Errorf("%s was not removed: git would not lock it: %s", p.Path, gitSaid(err))
		_ = r.Set(quarantine.StepLock, quarantine.Failed, err)
		if back := p.relock(ctx, w); back != "" {
			err = fmt.Errorf("%w\n  not undone: %s", err, back)
		}
		return err
	}
	// From here to the checkout's move nothing has moved: the lock and the
	// pins are all a failure has to take back. The record stays, and a
	// restore takes back what this could not.
	unmoved := func(err error) error {
		if quarantine.Stopped(err) {
			return err
		}
		return p.takeBack(ctx, w, r, fmt.Errorf("%s was not removed: %w", p.Path, err))
	}
	// The lock is a file in the admin dir: on disk before it is journalled.
	if err := quarantine.SyncDir(admin); err != nil {
		_ = r.Set(quarantine.StepLock, quarantine.Failed, err)
		return unmoved(err)
	}
	if err := r.Set(quarantine.StepLock, quarantine.Done, nil); err != nil {
		return unmoved(err)
	}

	// Once the branch is deleted and the admin dir is out of the
	// repository, nothing else may hold its commits: gc would take them.
	if err := r.Set(quarantine.StepPin, quarantine.Running, nil); err != nil {
		return unmoved(err)
	}
	if err := r.Pin(ctx.Repo); err != nil {
		_ = r.Set(quarantine.StepPin, quarantine.Failed, err)
		return unmoved(err)
	}
	if err := r.Set(quarantine.StepPin, quarantine.Done, nil); err != nil {
		return unmoved(err)
	}

	if err := r.Set(quarantine.StepMoveCheckout, quarantine.Running, nil); err != nil {
		return unmoved(err)
	}
	if err := quarantine.Move(p.Path, r.Checkout.Quarantined, p.deps.quarantineHooks); err != nil {
		_ = r.Set(quarantine.StepMoveCheckout, quarantine.Failed, err)
		if quarantine.Locate(r.Checkout) == quarantine.AtOriginal {
			return unmoved(err)
		}
		// It moved and the rest failed: the lock stays, so no prune takes
		// the registration of a checkout that is not at its path.
		res.CheckoutMoved, res.Worktree, res.Outcome = true, WorktreePartlyMoved, RemovePartial
		fmt.Fprintf(w, "! partly done: the checkout is in %s, its git dir is still registered\n"+
			"  wt restore %s puts it back\n", dir, dir)
		return fmt.Errorf("%s was moved, and then: %w", p.Path, err)
	}
	res.CheckoutMoved, res.Worktree = true, WorktreePartlyMoved
	if err := r.Set(quarantine.StepMoveCheckout, quarantine.Done, nil); err != nil {
		res.Outcome = RemovePartial
		return err
	}

	if err := r.Set(quarantine.StepMoveAdmin, quarantine.Running, nil); err != nil {
		res.Outcome = RemovePartial
		return err
	}
	err := quarantine.MoveThen(admin, r.Admin.Quarantined, func() { syncLock.Moved(r.Admin.Quarantined) }, p.deps.quarantineHooks)
	if quarantine.Locate(r.Admin) != quarantine.AtOriginal {
		res.AdminMoved, res.Worktree = true, WorktreeQuarantined
		// Before the folder's lock, or a restore could bring this one back.
		syncrun.ReleaseSyncLock(w, p.Path, syncLock)
	}
	if err != nil {
		_ = r.Set(quarantine.StepMoveAdmin, quarantine.Failed, err)
		res.Outcome = RemovePartial
		if res.AdminMoved {
			fmt.Fprintf(w, "! partly done: the worktree is in %s\n  wt restore %s puts it back\n", dir, dir)
			return fmt.Errorf("%s was moved, and then: %w", p.Path, err)
		}
		fmt.Fprintf(w, "! partly done: the checkout is in %s, its git dir is still registered\n"+
			"  wt restore %s puts it back\n", dir, dir)
		return fmt.Errorf("%s was moved, but its git dir was not: %w", p.Path, err)
	}
	if err := r.Set(quarantine.StepMoveAdmin, quarantine.Done, nil); err != nil {
		res.Outcome = RemovePartial
		return err
	}

	// The id is free now, and a new worktree may take it: git in the
	// quarantine must work on its own admin dir, never on that one's.
	if err := r.Set(quarantine.StepRelink, quarantine.Running, nil); err != nil {
		res.Outcome = RemovePartial
		return err
	}
	if err := r.Relink(); err != nil {
		_ = r.Set(quarantine.StepRelink, quarantine.Failed, err)
		res.Outcome = RemovePartial
		fmt.Fprintf(w, "! partly done: the worktree is in %s\n  wt restore %s puts it back\n", dir, dir)
		return fmt.Errorf("%s was moved, and then: %w", p.Path, err)
	}
	if err := r.Set(quarantine.StepRelink, quarantine.Done, nil); err != nil {
		res.Outcome = RemovePartial
		return err
	}
	if err := r.BeginBranch(ctx.Repo); err != nil {
		res.Outcome = RemovePartial
		return err
	}
	return nil
}

// takeBack undoes a quarantine that failed with nothing moved: its lock off,
// the lock it replaced back on, its pins deleted. What could not be undone
// is added to failed, with the restore that finishes it.
func (p Plan) takeBack(ctx *kit.Context, w io.Writer, r *quarantine.Record, failed error) error {
	var left []string
	unlocked := true
	if err := ctx.Repo.UnlockWorktree(p.Path); err != nil {
		// Read again what is there: an unlock also fails on a worktree
		// that is no longer locked, and then the first lock is still owed.
		switch now, rerr := p.lockNow(ctx); {
		case rerr != nil:
			unlocked = false
			left = append(left, "its lock could not be taken off ("+gitSaid(err)+") or read ("+gitSaid(rerr)+")")
		case !now.Locked:
		case now.LockReason == quarantine.LockReason(p.Quarantine):
			unlocked = false
			left = append(left, "it is still locked for the quarantine ("+gitSaid(err)+")")
		default:
			// Somebody else's lock by now: not this run's to replace.
			unlocked = false
		}
	}
	if unlocked {
		if back := p.relock(ctx, w); back != "" {
			left = append(left, back)
		}
	}
	if err := r.Unpin(ctx.Repo); err != nil {
		left = append(left, "its pins are still there ("+err.Error()+")")
	}
	if len(left) == 0 {
		return failed
	}
	return fmt.Errorf("%w\n  not undone: %s\n  wt restore %s takes the quarantine's lock and pins off",
		failed, strings.Join(left, "; "), p.Quarantine)
}

// lockNow is git's record of the checkout as it is now, its lock above all.
func (p Plan) lockNow(ctx *kit.Context) (repo.Worktree, error) {
	worktrees, err := ctx.Repo.Worktrees()
	if err != nil {
		return repo.Worktree{}, err
	}
	wt, ok := worktrees.ByPath(p.Path)
	if !ok {
		return repo.Worktree{}, fmt.Errorf("git no longer lists %s", p.Path)
	}
	return wt, nil
}

// relock puts back, with its reason, the lock releaseLock took off a
// checkout that then stayed, and says so. It returns what to tell the user
// when git would not, "" otherwise.
func (p Plan) relock(ctx *kit.Context, w io.Writer) string {
	if !p.Locked {
		return ""
	}
	if err := ctx.Repo.LockWorktree(p.Path, p.LockReason); err != nil {
		return "the lock it had is released and could not be put back (" + gitSaid(err) + ")"
	}
	fmt.Fprintf(w, "- put the lock back: %s\n", kit.OneLine(p.LockHolder))
	return ""
}

// listSessionsAgain lists the sessions once more, as the plan was given
// to: relist, else claude's own listing.
func (p Plan) listSessionsAgain() ([]agents.Agent, error) {
	if p.deps.relist == nil {
		return p.deps.who.ListAgents()
	}
	return p.deps.relist()
}

// clearProcesses finds the processes in the checkout once more, right
// before it goes, and ends them under Reap. Without Reap, any found refuse
// the removal: that is how a sweep keeps a worktree something is using.
// Every process ended is reported; one that would not stop refuses it.
func (p Plan) clearProcesses(w io.Writer) ([]agents.Reaped, error) {
	listed, err := p.listSessionsAgain()
	procs, err := processesIn(p.deps.who, p.Path, nil, listed, err)
	switch {
	case err != nil:
		return nil, fmt.Errorf("cannot tell which processes run in it (%s); nothing was stopped", kit.OneLine(err.Error()))
	case len(procs) == 0:
		return nil, nil
	case !p.Reap:
		return nil, fmt.Errorf("%s running in it; --reap stops them", processesLabel(procs))
	}
	reaped := p.deps.who.Reap(procs, reapGrace)
	var stuck []agents.Process
	for _, r := range reaped {
		mark := "-"
		if r.Result == agents.ReapSurvived {
			mark = "!"
			stuck = append(stuck, r.Process)
		}
		fmt.Fprintf(w, "%s %s\n", mark, agents.ReapedLine(r))
	}
	if len(stuck) > 0 {
		return reaped, fmt.Errorf("%s would not stop", processesLabel(stuck))
	}
	return reaped, nil
}

// recheck reads the checkout and the sessions once more, immediately
// before it is deleted or moved: a plan can sit under a prompt for minutes,
// and a file written or a commit made since is work it never saw, a session
// that turned busy or arrived one it never weighed. A session refuses unless
// --force names its state now. The sessions are listed first, because that
// can take seconds, and the checkout last, as close to the delete as it gets.
// Reading a large one takes a while itself, so what the readings before it stand
// on is compared by its files' times after it, which takes no time.
// lockErr is why the removal could not take wt sync's lock, nil when it did.
// It returns that reading, and why is nil when it can still go.
func (p Plan) recheck(lockErr error) (now Plan, why error) {
	now = Plan{planFacts: planFacts{Path: p.Path, Force: p.Force}, deps: planDeps{who: p.deps.who}}
	listed, err := p.listSessionsAgain()
	if listed == nil {
		listed = []agents.Agent{}
	}
	now.setSessions(p.deps.who.SessionsIn(listed, err, p.Path))
	before := tracesOf(p.AdminDir, p.Idle.For > 0)
	now.addThreads(p.deps.who, nil)
	now.setSyncLock(lockErr)
	now.Branch = p.deps.who.Repo.BranchAt(p.Path)
	now.Idle = readIdle(p.Path, p.Idle.For)
	now.readCheckout()
	if now.identity = identityOf(p.Path); now.replaces(p) {
		return now, errReplaced
	}
	if now.Head != p.Head && now.StatusError == "" {
		return now, fmt.Errorf("its HEAD %w", ErrMovedSincePlan)
	}
	if now.Branch != p.Branch {
		return now, fmt.Errorf("it changed since the plan was made: it is on %s now", cmp.Or(now.Branch, "no branch"))
	}
	if tracesOf(p.AdminDir, p.Idle.For > 0) != before {
		return now, errors.New("it changed since the plan was made: somebody used it meanwhile")
	}
	if why := now.refusal(); why != "" {
		return now, errors.New("it changed since the plan was made: " + why)
	}
	return now, nil
}
