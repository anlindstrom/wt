// Package syncfix implements wt sync resume and wt sync undo: finishing a run
// a person took over, and putting back what a run did.
package syncfix

import (
	"cmp"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/anlindstrom/wt/internal/agents"
	"github.com/anlindstrom/wt/internal/commands/kit"
	"github.com/anlindstrom/wt/internal/commands/syncrun"
	"github.com/anlindstrom/wt/internal/git"
	"github.com/anlindstrom/wt/internal/jsonout"
	"github.com/anlindstrom/wt/internal/repo"
	"github.com/anlindstrom/wt/internal/wtsync"
)

// ResumeOptions tunes SyncResume for callers and tests. Resume asks only when
// idle sessions are in the worktree.
type ResumeOptions struct {
	// Journal records what the resume does, for --json; nil records
	// nothing.
	Journal *syncrun.RunJournal
	// Adopt takes over a rebase finished by hand with commits added on top,
	// when the branch's reflog proves that shape: --adopt.
	Adopt bool
	// AllowDropped goes on past a resolution that drops lines of a fixup
	// moved ahead of its context: --allow-dropped.
	AllowDropped bool
	// Drop takes the drop a conflict stop at a commit the target carries
	// reworked offers, by that commit: --drop.
	Drop  string
	Hooks Hooks
	// PushByYes says Push is PushAlways because --yes answered the push
	// question, not because --push was given: it does not push a run
	// started with --no-push.
	PushByYes bool
	syncrun.VerbOptions
	syncrun.PushOptions
	syncrun.StepOptions
}

// SyncResume continues the rebase a run left at a stop a person owned. It
// verifies the worktree is still what the run left, then drives the same
// loop to the end: the strategies at any later stop, the deferred steps, the
// result ref, the push. A later stop a person owns is handed over again,
// with a fresh plan file.
//
// A rebase somebody finished themselves with `git rebase --continue` is
// tolerated: there is nothing to continue, so only what follows the rebase
// runs — after checking that it really finished rather than being aborted.
// Nothing here ever resets the worktree: a person's own resolution is in it.
//
// Every refusal comes before the lock is taken over. Taking it and then
// refusing would release the lock the handover kept, so a refusal would not
// change nothing after all.
func SyncResume(ctx *kit.Context, work string, opts ResumeOptions, w io.Writer) error {
	return syncrun.Journaled(opts.Journal, func() error { return syncResume(ctx, work, opts, w) })
}

func syncResume(ctx *kit.Context, work string, opts ResumeOptions, w io.Writer) (err error) {
	r := &resume{ctx: ctx, opts: opts, w: w, j: opts.Journal, tracker: &syncrun.RebaseTracker{}}
	defer syncrun.WatchSignals(w, r.tracker)()

	if err := r.locate(work); err != nil {
		return err
	}
	ctx.NotePending(r.gitDir)
	if err := r.readHandover(work); err != nil {
		return err
	}
	r.joinJournal()
	// A resume that ends without closing the fold's fixups leaves them
	// unverified.
	defer func() {
		syncrun.PrintUnverified(w, r.noted, cmp.Or(r.unverified, "the resume did not finish the run"))
	}()
	// Whatever returns an error before the rebase is touched refused it;
	// every other end says what it came to on the way out.
	defer func() { r.recordEnd(err) }()
	if err := r.checkSafety(); err != nil {
		return err
	}
	if ok, err := r.askSessions(); err != nil || !ok {
		return err
	}
	// Said before verify can advise resolving a conflict no replay would use;
	// the check that decides is the one under the lock.
	if err := r.checkRecordKept(); err != nil {
		return err
	}
	if err := r.refuseOlder(); err != nil {
		return err
	}
	if r.st.Settle != nil {
		if err := r.verifySettling(); err != nil {
			return err
		}
	} else if err := r.verify(); err != nil {
		return err
	}
	if err := r.checkStack(); err != nil {
		return err
	}
	if err := r.checkDropped(); err != nil {
		return err
	}
	// Released however the resume ends, the refusal after the take-over
	// included, unless a fresh handover keeps it.
	defer r.releaseLock()
	if r.opts.Hooks.BeforeLock != nil {
		r.opts.Hooks.BeforeLock()
	}
	if err := r.takeLock(); err != nil {
		return err
	}
	if err := r.checkRecordKept(); err != nil {
		return err
	}
	if err := r.refuseOlder(); err != nil {
		return err
	}
	if err := r.keepNoPush(); err != nil {
		return err
	}
	if err := r.takeDrop(); err != nil {
		return err
	}
	if err := r.keepStop(); err != nil {
		return err
	}
	if r.opts.Hooks.AfterKeepStop != nil {
		if err := r.opts.Hooks.AfterKeepStop(); err != nil {
			return err
		}
	}
	if r.st.Settle != nil {
		if err := r.takeUp(); err != nil {
			return err
		}
		res, err := r.settledResult()
		if err != nil {
			return err
		}
		if err := r.complete(res); err != nil {
			return err
		}
		return r.push()
	}
	// Before the error is looked at: a resume that is refused after it ran
	// checks has still timed them.
	res, err := r.rebase()
	defer syncrun.ReportTimings(w, r.j, r.st.Branch, r.timings, true)
	if err != nil {
		return err
	}
	if res.Left != nil {
		return r.handOverAgain(res)
	}
	if err := r.complete(res); err != nil {
		return err
	}
	return r.push()
}

// resume is one wt sync resume under way: the handover it continues, and
// what each step learns for the steps after it.
type resume struct {
	ctx     *kit.Context
	opts    ResumeOptions
	w       io.Writer
	j       *syncrun.RunJournal
	tracker *syncrun.RebaseTracker
	// timings is what this resume's checks and steps came to, filled as they
	// finish.
	timings *wtsync.Timings

	target repo.Worktree
	gitDir string
	// tip is where the finish left the branch, which is what may be pushed.
	tip string
	st  wtsync.State
	// reorder is a run of order! commits, planned its reorder as the rebase
	// leg checked it.
	reorder bool
	planned *wtsync.Reordered
	// stacked is a resume of a --stack run, by the handover or its record.
	stacked bool
	// name is the work as the run recorded it.
	name string
	// confirmed is whether this resume began with the rebase still at the
	// handover's stop, on a run no earlier leg of which was advanced by hand.
	confirmed bool
	// held is the failure a stack that held layers ends with, when the push
	// still goes ahead.
	held []string
	// stack is what the layers' finish left, for the push of a --stack run.
	stack *syncrun.StackRun
	// pinned is the tip the safety ref pins.
	pinned   string
	sessions agents.Sessions
	// landed is how many commits trunk gained since the run, counted for
	// an idle session's notice.
	landed int
	cfg    *wtsync.Config
	// busy is the rebase still in progress, rather than finished by hand.
	busy bool
	// resolved is what a person resolved at the stop this resume goes on
	// from, as the index held it.
	resolved []wtsync.StopResolution
	// fixed is what a person changed at the check stop this resume goes on
	// from.
	fixed []wtsync.CheckFix
	// lock is the handover's lock, taken over; nil once a fresh handover
	// keeps it.
	lock *wtsync.Lock
	// unavailable is the needs that did not answer, in a resume told to go
	// on with --allow-owed: the steps that need one are owed.
	unavailable map[string]string
	// answered is the needs probed that did.
	answered []string
	// adopt is the rebase finished by hand that --adopt takes over, and
	// adoptTips the layers' new tips, read from the run's markers and
	// checked before anything moves; nil without --adopt.
	adopt     *wtsync.Adoption
	adoptTips []wtsync.LayerTip
	// probed is every need probed before anything moved.
	probed map[string]bool
	// gaps is, for a fold, the hunks of its fixups that lack their context
	// behind their targets.
	gaps []wtsync.ContextGap
	// unchecked is what of the fold's fixups could not be analysed.
	unchecked []string
	// noted is the fixups of the fold still to close with what became of
	// them, unverified why one the resume ends without closing is, and line
	// and onto what the run folded and rebased onto.
	noted      []wtsync.NotedFixup
	unverified string
	line       wtsync.Line
	onto       string
	// checks is the checks the finish leaves owed.
	checks []string
	// keptNoPush says the run's --no-push turned a yes to the push (--yes,
	// or a person to ask) into none.
	keptNoPush bool
}

// joinJournal records the run's repository and trunk, and the branch as
// resume finds it: the run's old tip while the rebase waits, the rebased
// tip when a person finished it by hand.
func (r *resume) joinJournal() {
	st := r.st
	r.j.Repo(r.ctx.Repo.MainRoot)
	r.j.Trunk(strings.TrimPrefix(st.TrunkRef, "origin/"), nil, st.TrunkRef, st.Trunk, false)
	if st.OntoRef != "" {
		t := &syncrun.RunTarget{Ref: st.OntoRef, Upstream: jsonout.Strp(st.Upstream)}
		r.j.Target(t, st.Onto)
	} else {
		r.j.Target(&syncrun.RunTarget{Ref: st.TrunkRef, Trunk: true}, st.Trunk)
	}
	// The journal's record: a tip git cannot read is recorded as none.
	found, _, _ := r.ctx.Repo.ResolveRef("refs/heads/" + st.Branch)
	r.j.Join(r.name, st.Branch, r.target.Path, found, nil)
	// The fold as the stack's record has it, so a resume that stops again,
	// is refused or is interrupted still says what the line is folded on.
	var fold *syncrun.StackFold
	if rec, ok, err := wtsync.ReadStackRecord(r.ctx.Repo.MainRoot, st.Epoch); err == nil && ok {
		fold = syncrun.FoldOf(rec)
		if n := rec.Noted; n != nil {
			r.noted, r.line, r.onto = n.Fixups, rec.Line, rec.Onto
		}
	}
	r.j.SetSync(st.Branch, func(p *syncrun.SyncParticipant) {
		p.Fold = fold
		p.SafetyRef, p.PlanFile = jsonout.Strp(st.Safety), syncrun.PlanFileOf(r.target.Path)
		// The run's own mode, also for a resume refused or interrupted
		// before its rebase says it.
		p.EachCommit, _ = wtsync.EachCommitMode(st.EachCommit)
	})
}

// recordEnd records where the branch is, unless push recorded it under the
// lock, and a resume that ended in err before anything else as refused.
func (r *resume) recordEnd(err error) {
	after, _, _ := r.ctx.Repo.ResolveRef("refs/heads/" + r.st.Branch) // recorded as none when unreadable
	r.j.SetSync(r.st.Branch, func(p *syncrun.SyncParticipant) {
		if p.After == nil {
			p.After = jsonout.Strp(after)
		}
		if p.Result == syncrun.ResultNotRun && err != nil {
			p.Result, p.Reason = syncrun.ResultRefused, jsonout.Strp(err.Error())
		}
	})
}

// locate finds work's worktree.
func (r *resume) locate(work string) (err error) {
	if r.target, err = kit.LocateBranch(r.ctx, work); err != nil {
		return err
	}
	r.gitDir, err = wtsync.GitDir(r.target.Path)
	return err
}

// readHandover reads the handover the run left in work's worktree.
func (r *resume) readHandover(work string) error {
	st, ok, err := wtsync.ReadState(r.gitDir)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("%s was not left mid-rebase by wt sync rebase: nothing to resume", work)
	}
	if st.Branch != r.target.Branch {
		return fmt.Errorf("the handover in %s is for %s, not %s; nothing is resumed", r.gitDir, st.Branch, r.target.Branch)
	}
	// One name from here on: the one the run recorded, so every message and
	// a fresh handover say what the run said, whichever form was typed.
	st.Work = cmp.Or(st.Work, work)
	r.st, r.name = st, st.Work
	r.stacked = st.Stack || st.Reorder || st.Edit != nil || st.Settle != nil
	return nil
}

// keepRunNoPush holds the resume to the --no-push of the run it resumes:
// neither --yes nor a yes to the question pushes such a run; only --push on
// the resume does.
func (r *resume) keepRunNoPush() {
	explicit := r.opts.Push == syncrun.PushAlways && !r.opts.PushByYes
	if r.st.NoPush && r.opts.Push != syncrun.PushNever && !explicit {
		r.opts.Push, r.keptNoPush = syncrun.PushNever, true
	}
}

// sayKeptNoPush says why a resume told yes to the push does not push.
func (r *resume) sayKeptNoPush() {
	if r.keptNoPush {
		fmt.Fprintf(r.w, "  = not pushed: the run was told --no-push\n")
	}
}

// checkSafety checks the handover's safety ref is the run's and pins the
// tip the handover says.
func (r *resume) checkSafety() error {
	st := r.st
	// The sidecar must describe the run it claims to: a safety ref built
	// from a different branch or epoch is somebody else's, and pinning the
	// wrong old tip would make undo restore to the wrong commit.
	if want := wtsync.SafetyRef(st.Branch, st.Epoch); st.Safety != want {
		return fmt.Errorf("the handover names %s, not %s; nothing is resumed", st.Safety, want)
	}
	tip, err := git.Tip(r.ctx.Repo.MainRoot, st.Safety)
	if err != nil {
		return fmt.Errorf("the safety ref %s is gone; nothing is resumed", st.Safety)
	}
	// What the safety ref pins: the tip the rebase started from, or the one
	// the run found before it fast-forwarded the branch to its own remote.
	r.pinned = cmp.Or(st.Found, st.OldTip)
	if tip != r.pinned {
		return fmt.Errorf("%s pins %s but the handover says %s; nothing is resumed", st.Safety, git.ShortID(tip, 7), git.ShortID(r.pinned, 7))
	}
	return nil
}

// askSessions refuses a busy session in the worktree and asks about an idle
// one. ok is false when the answer was no, which the journal records.
func (r *resume) askSessions() (ok bool, err error) {
	ctx, st, name := r.ctx, r.st, r.name
	listed, err := r.opts.SessionsNow(ctx, syncrun.ResumedNothing)
	if err != nil {
		return false, err
	}
	r.sessions = agents.SessionsAt(listed, r.target.Path)
	if len(r.sessions.Busy()) > 0 {
		return false, fmt.Errorf("an agent session is busy in %s: %s; nothing is resumed", name, r.sessions.Label(kit.SessionLabel))
	}
	// An idle session is named and asked about before the handover is
	// verified: a person can go on editing while the question waits, so the
	// verification has to see what they left after answering.
	if len(r.sessions) == 0 {
		return true, nil
	}
	landedOn := st.Trunk
	if st.OntoRef != "" {
		landedOn = st.Onto
	}
	behind, _, err := wtsync.BehindAhead(ctx.Repo.MainRoot, landedOn, st.OldTip)
	if err != nil {
		return false, fmt.Errorf("%s: counting what landed: %w; nothing is resumed", name, err)
	}
	r.landed = behind
	fmt.Fprintln(r.w, syncrun.IdleNotice(name, r.sessions))
	told := []syncrun.Idle{{Label: name, Path: r.target.Path, Sessions: r.sessions}}
	ok, _, err = syncrun.AskIdle(ctx, r.w, r.opts.VerbOptions, []string{name}, told, listed, syncrun.ResumedNothing)
	if err != nil {
		return false, err
	}
	if !ok {
		r.j.Set(st.Branch, func(p *syncrun.UpParticipant) {
			p.Result, p.Reason = syncrun.ResultRefused, jsonout.Strp("not confirmed: "+syncrun.ResumedNothing.Line)
		})
		r.j.FailWith(errors.New("not confirmed: " + syncrun.ResumedNothing.Line))
	}
	return ok, nil
}

// verify loads the run's declaration and checks the worktree is what the
// run left: the rebase it handed over, or that rebase finished by hand.
func (r *resume) verify() error {
	st, name := r.st, r.name
	// The run's trunk, not today's: a resume that read a newer declaration
	// would apply strategies the stopped rebase was never planned with.
	cfg, err := wtsync.LoadFromRef(r.ctx.Repo.MainRoot, st.Trunk)
	if err != nil {
		return err
	}
	r.cfg = cfg
	if r.busy, err = wtsync.RebaseInProgress(r.target.Path); err != nil {
		return err
	}
	if r.busy && r.opts.Adopt {
		return fmt.Errorf("%s: --adopt takes over a rebase finished by hand, and this one is still in progress; nothing is resumed: wt sync resume %s goes on with it", name, name)
	}
	if r.opts.Adopt {
		// Proved first: which checks the adopt runs, and so which needs are
		// probed, follows from the layers' tips and the adopted commits.
		a, tips, err := r.proveAdopt()
		if err != nil {
			return fmt.Errorf("%s: %w; nothing is resumed", name, err)
		}
		r.adopt, r.adoptTips = &a, tips
	}
	if err := r.probeNeeds(); err != nil {
		return err
	}
	if len(st.DropLeft) > 0 && (r.opts.Drop == "" || !r.busy) {
		way := wtsync.DropCommand(st.Work, st.StoppedCommit) + " finishes it"
		if !r.busy {
			way = "the rebase went on by hand past it, so wt sync undo " + st.Work + " puts everything back"
		}
		return fmt.Errorf("%s: the drop of %s stopped part way, with %s still to be set to trunk's side; nothing is resumed: %s",
			name, git.ShortID(st.StoppedCommit, 7), strings.Join(st.DropLeft, ", "), way)
	}
	if r.busy {
		if err := wtsync.VerifyLeft(r.target.Path, st); err != nil {
			return fmt.Errorf("%s: %w; nothing is resumed", name, err)
		}
		var dropping []string
		if r.opts.Drop != "" {
			if err := wtsync.CheckDrop(r.target.Path, st, r.opts.Drop); err != nil {
				return fmt.Errorf("%s: %w; nothing is resumed", name, err)
			}
			dropping = st.TrunkCopy.Taken
		}
		if err := verifyHandover(r.target.Path, st, dropping, r.w); err != nil {
			return err
		}
		r.resolved = wtsync.ResolutionsAtStop(r.target.Path, st)
		r.fixed = wtsync.FixAtCheckStop(r.target.Path, st)
		wtsync.StampStops(st, r.resolved, r.fixed)
		return nil
	}
	if r.opts.Drop != "" {
		return fmt.Errorf("%s: --drop is for a conflict stop at a commit trunk carries reworked, and the rebase is no longer stopped; nothing is resumed", name)
	}
	if a := r.adopt; a != nil {
		fmt.Fprintf(r.w, "%s  the rebase was finished by hand at %s, with %s made after it; adopting it\n", name, git.ShortID(a.Finish, 7), kit.Count(len(a.Commits), "commit"))
		if len(st.Resolved)+len(st.Deleted) > 0 {
			noteNotRechecked(r.w, fmt.Sprintf("it was finished by hand from the %d/%d the plan describes", st.Stop, st.Total), st)
		}
		return nil
	}
	// An edit nobody amended ends on the tip it started from.
	if st.Edit == nil || !wtsync.FinishedUnmoved(r.target.Path, st.Branch, st.OldTip) {
		if err := wtsync.VerifyHandedOver(r.target.Path, name, st); err != nil {
			if _, _, perr := r.proveAdopt(); perr == nil {
				// The one shape --adopt can prove: said, and still refused
				// here, since a plain resume cannot tell whose the commits are.
				return fmt.Errorf("%s: %w; nothing is resumed. It was finished by hand with commits made on top, which wt sync resume --adopt %s takes over", name, err, name)
			}
			return fmt.Errorf("%s: %w; nothing is resumed", name, err)
		}
	}
	fmt.Fprintf(r.w, "%s  the rebase is already finished; running what is left\n", name)
	if len(st.Resolved)+len(st.Deleted) > 0 {
		noteNotRechecked(r.w, fmt.Sprintf("it was finished by hand from the %d/%d the plan describes", st.Stop, st.Total), st)
	}
	return nil
}

// verifySettling is verify for a run whose rebase and steps are done: the
// worktree is on the branch with no rebase under way.
func (r *resume) verifySettling() error {
	cfg, err := wtsync.LoadFromRef(r.ctx.Repo.MainRoot, r.st.Trunk)
	if err != nil {
		return err
	}
	r.cfg = cfg
	if r.opts.Adopt || r.opts.Drop != "" {
		return fmt.Errorf("%s: the rebase and its steps are done, and only the layers are left to settle: wt sync resume %s does; nothing is resumed", r.name, r.name)
	}
	busy, err := wtsync.RebaseInProgress(r.target.Path)
	if err != nil {
		return err
	}
	if busy {
		return fmt.Errorf("%s: a rebase is under way in %s, which this run's finished one is not; nothing is resumed: wt sync undo %s puts the run back", r.name, r.target.Path, r.name)
	}
	if r.st.AtWork() {
		if until := r.st.Lock.BelievedUntil(); !until.IsZero() {
			return fmt.Errorf("%s: the run that rebased it was started on another host, and counts as still at work until %s; nothing is resumed", r.name, until.Format(time.RFC3339))
		}
		return fmt.Errorf("%s: the run that rebased it is still at work: wait for it to end, or stop it; nothing is resumed", r.name)
	}
	done := "the rebase and its steps are done"
	if r.st.Settle.Record != nil {
		done = "the rebase is done"
	}
	fmt.Fprintf(r.w, "%s  %s; settling the layers\n", r.name, done)
	return nil
}

// checkRecordKept refuses, under the lock and before anything is touched, a
// --stack run whose record is gone: nothing could check what it left.
func (r *resume) checkRecordKept() error {
	st, name := r.st, r.name
	if !r.stacked {
		return nil
	}
	_, ok, err := wtsync.ReadStackRecord(r.ctx.Repo.MainRoot, st.Epoch)
	if err != nil {
		return fmt.Errorf("%s: the stack's record: %w", name, err)
	}
	if ok {
		return nil
	}
	return r.recordGone()
}

// refuseOlder refuses a run stopped beside what an older wt left of a branch it
// moves.
func (r *resume) refuseOlder() error {
	main := r.ctx.Repo.MainRoot
	rec, ok, err := wtsync.ReadStackRecord(main, r.st.Epoch)
	if err != nil {
		return fmt.Errorf("%s: the stack's record: %w", r.name, err)
	}
	err = wtsync.RefuseOlderPending(main, r.st.Branch)
	if err == nil && ok && !wtsync.IsAlone(main, r.st.Epoch) {
		err = wtsync.RefuseOlderBeside(main, rec.Line, rec.Sides)
	}
	var older *wtsync.OlderError
	if errors.As(err, &older) && older.Way != "" {
		return fmt.Errorf("%s: %w; resume or undo its stopped run with that wt first", r.name, err)
	}
	if err != nil {
		return fmt.Errorf("%s: %w; nothing is resumed", r.name, err)
	}
	return nil
}

// recordGone is the refusal of a --stack run whose record is gone, naming the
// undo that takes it.
func (r *resume) recordGone() error {
	st, name := r.st, r.name
	worktrees, err := r.ctx.Repo.Worktrees()
	if err != nil {
		return fmt.Errorf("%s: the stack's record is gone, and the worktrees could not be listed: %w; nothing is resumed", name, err)
	}
	force, err := wtsync.UndoWouldTake(r.ctx.Repo.MainRoot, worktrees, r.target.Path, st)
	if err != nil {
		return fmt.Errorf("%s: the stack's record is gone; nothing is resumed or pushed, and wt sync undo will not take it either: %w", name, err)
	}
	undo := "wt sync undo "
	if force {
		undo += "--force "
	}
	return fmt.Errorf("%s: the stack's record is gone, so what the run left cannot be checked; nothing is resumed or pushed: %s%s", name, undo, name)
}

// takeUp finishes, under the lock, what the run was stopped in the middle of
// writing down, and holds the line to where that run left it: the tip proved and
// pushed is the one it says.
func (r *resume) takeUp() error {
	st, err := wtsync.TakeUp(r.ctx.Repo.MainRoot, r.gitDir, r.st)
	if err == nil && r.st.Settle.Record == nil && r.st.Reorder {
		var tip string
		if tip, err = git.Tip(r.target.Path, "refs/heads/"+r.st.Branch); err == nil && tip != r.st.Settle.Head {
			err = wtsync.ErrMoved
		}
	}
	if errors.Is(err, wtsync.ErrMoved) {
		return fmt.Errorf("%s: %s %w, from %s: nothing is moved or pushed; %s puts the line back",
			r.name, r.st.Branch, err, git.ShortID(r.st.Settle.Head, 7), wtsync.UndoCommand(r.name))
	}
	if err != nil {
		return fmt.Errorf("%s: %w; nothing is moved or pushed", r.name, err)
	}
	r.st = st
	return nil
}

// settledResult is the result a finished rebase left in the handover and the
// stack's record.
func (r *resume) settledResult() (wtsync.Result, error) {
	st := r.st
	s := *st.Settle
	res := wtsync.Result{Branch: st.Branch, OldTip: st.OldTip, NewTip: s.NewTip, Edit: st.Edit, Layered: true, EachCommit: st.EachCommit,
		Emptied: s.Emptied, Safety: wtsync.Safety{Branch: st.Branch, Epoch: st.Epoch, Ref: st.Safety, Tip: r.pinned}}
	if s.Record == nil {
		return res, nil
	}
	rec, ok, err := wtsync.ReadStackRecord(r.ctx.Repo.MainRoot, st.Epoch)
	if err != nil {
		return res, fmt.Errorf("%s: the stack's record: %w", r.name, err)
	}
	if !ok {
		return res, r.recordGone()
	}
	res.Replay = rec.Replay
	wtsync.SayPassedOver(r.w, rec.PassedOver)
	if rec.Autosquash {
		r.gaps, r.unchecked = r.fixupContext(rec)
	}
	if s.Adopting {
		for _, c := range r.adoptedChecks(s.Head) {
			if !slices.Contains(s.Owed, c) {
				st.Settle.Owed = append(st.Settle.Owed, c)
			}
		}
	}
	top := len(rec.Line.Layers) + 1
	for _, o := range s.Record.Steps {
		if o.Layer == "" {
			continue
		}
		n := 1 + slices.IndexFunc(rec.Line.Layers, func(l wtsync.LineLayer) bool { return l.Branch == o.Layer })
		res.LayerSteps = append(res.LayerSteps, wtsync.LayerStep{Layer: cmp.Or(n, top), Layers: top, Branch: o.Layer,
			Step: wtsync.Deferred{Run: o.Step}, Why: o.Why, Result: wtsync.LayerOwed})
	}
	return res, nil
}

// probeNeeds probes the needs of the steps the rest of the rebase may run,
// before anything moves, as a run does: a resume whose step needs one that
// does not answer is refused, unless told to go on, when the step is owed.
func (r *resume) probeNeeds() error {
	st := r.st
	base := cmp.Or(st.Upstream, st.Onto)
	due, err := wtsync.StepsDue(r.target.Path, r.cfg, base, st.OldTip, st.Onto, st.Upstream)
	due = due.WithOwed(r.ctx.Repo.MainRoot, r.cfg, st.Branch)
	if r.busy && (st.EachCommit == "" || st.EachCommit == wtsync.EachAll) {
		due = wtsync.DueAtStop(r.target.Path, r.cfg, due)
	}
	if a := r.adopt; a != nil && err == nil {
		// What the adopt runs: the checks at the tips, which the adopted
		// commits may call for, and the deferred steps over the line as it
		// is now.
		var tips []wtsync.Tip
		if st.EachCommit != wtsync.EachOff {
			tips = r.tipsOf(a.Head)
		}
		due, err = wtsync.AdoptDue(r.target.Path, r.cfg, tips, r.pinned, a.Head)
	}
	if err != nil {
		return fmt.Errorf("%s: could not tell which steps the rest of the rebase runs: %w; nothing is resumed", r.name, err)
	}
	if (!r.busy && r.adopt == nil) || st.EachCommit == wtsync.EachOff {
		// Finished by hand, or a run whose checks are off: only the deferred
		// steps are left. An adopt checks the tips.
		due.Checks, due.CheckCommits = nil, nil
	}
	r.probed = map[string]bool{}
	for _, n := range due.Needs() {
		r.probed[n] = true
	}
	unavailable, refusal := syncrun.NeedsFor(r.opts.Prober(), due, r.opts.AllowOwed)
	if refusal != "" {
		return fmt.Errorf("%s: %s; nothing is resumed", r.name, refusal)
	}
	r.unavailable, r.answered = unavailable, syncrun.Answered(due, unavailable)
	if line := syncrun.AllowedOwedLine(unavailable); line != "" {
		fmt.Fprintf(r.w, "  %s\n", line)
	}
	return nil
}

// takeLock takes over the lock the handover kept, and checks the handover
// did not change while the checks ran without it.
func (r *resume) takeLock() error {
	lock, err := wtsync.TakeOver(r.gitDir, r.opts.Clock(), r.st)
	if err != nil {
		return fmt.Errorf("%s: %w; nothing is resumed", r.name, err)
	}
	r.lock = lock
	r.ctx.NoteLock(r.gitDir)
	// The checks ran without the lock. Another wt that ended this run in
	// between had to hold it to do so, so with the lock in hand the handover
	// is either still the one they read or gone. A run whose rebase is done
	// writes on in it until it ends.
	cur, ok, err := wtsync.ReadState(r.gitDir)
	if err != nil {
		return err
	}
	if !ok || cur.Epoch != r.st.Epoch || (cur.Settle == nil) != (r.st.Settle == nil) {
		return fmt.Errorf("the handover in %s changed while resume was checking it; nothing is resumed", r.name)
	}
	if cur.Settle != nil {
		r.st = cur
		r.st.Work = r.name
	}
	if r.st.Settle == nil || r.st.Settle.Record == nil {
		// settleHandover names this resume once it has finished the rebase. A
		// handover of an older wt counts as left behind by whoever it names
		// (State.AtWork), which this run is not.
		return nil
	}
	r.st.Lock = lock.Left()
	// Before anything else, so that the lock of a resume that is killed is known
	// for one its handover names.
	return wtsync.WriteState(r.gitDir, r.st)
}

// plannedReplay is what the run planned, for the report of what the rebase
// emptied. A run with no record was no stack, so it folded nothing. A fold
// whose record has no plan is nil: nobody knows what it folded.
func plannedReplay(rec *wtsync.StackRecord, hasRec bool) *wtsync.ReplayPlan {
	switch {
	case hasRec && rec.Replay != nil:
		return rec.Replay
	case hasRec && rec.Autosquash:
		return nil
	}
	return &wtsync.ReplayPlan{Folds: []string{}}
}

// handedFrom is the handover st records, with the run's plan.
func handedFrom(st wtsync.State, plan *wtsync.ReplayPlan) wtsync.Handed {
	h := wtsync.Handed{Total: st.Total, Stop: st.Stop, Head: st.Head, Layers: st.Layers, Unchecked: st.Unchecked, Plan: plan}
	if st.Check != nil {
		h.FailedCheck = st.Check.Commit
	}
	return h
}

// rebase drives the rebase on from where the handover left it.
func (r *resume) rebase() (wtsync.Result, error) {
	st, name := r.st, r.name
	// Stacked is deliberately not set. It exists so a run does not leave a
	// branch its children are about to be rebased onto waiting on a person;
	// a resume rebases exactly one worktree, so there is no child in flight
	// to strand, and a later unclaimed stop is better answered with a fresh
	// plan file than with a refusal whose only remedy is undo.
	req := wtsync.Request{
		Path: r.target.Path, Branch: st.Branch, Trunk: st.Trunk,
		Onto: st.Onto, Upstream: st.Upstream, Epoch: st.Epoch, Work: name, Again: st.Again,
		Unavailable: r.unavailable, Answered: r.answered,
	}
	// The run's own mode, whatever the flags of this resume (it has none).
	req.EachCommit = st.EachCommit
	if st.Edit != nil {
		// A --stack --edit run goes on in place, its content held at the
		// end of the list to the old line with the edit merged in.
		req.Edit = st.Edit
		req.Content = syncrun.EditContent(r.ctx.Repo.MainRoot, st.OldTip, syncrun.FoldPaths(r.cfg), st.Stopped)
	}
	rec, hasRec, err := wtsync.ReadStackRecord(r.ctx.Repo.MainRoot, st.Epoch)
	if err != nil {
		return wtsync.Result{}, fmt.Errorf("%s: the stack's record: %w", name, err)
	}
	req.Handed = handedFrom(st, plannedReplay(rec, hasRec))
	if hasRec && rec.Autosquash {
		// A later stop at a fixup ahead of its context says so too, and
		// the report keeps them.
		r.gaps, r.unchecked = r.fixupContext(rec)
		req.Gaps = r.gaps
	}
	if !hasRec && r.stacked {
		// Gone since the locked check; not read again, lest it be back.
		return wtsync.Result{}, r.recordGone()
	}
	// A record is a stack run's, with per-layer steps or none.
	r.stacked = r.stacked || hasRec
	if hasRec {
		req.Stack = &wtsync.StackRequest{Line: rec.Line, Autosquash: rec.Autosquash}
	}
	reorder := hasRec && len(rec.Reorders) > 0
	if reorder {
		o, why, err := wtsync.CheckReorders(r.ctx.Repo.MainRoot, rec.Line, rec.Reorders, wtsync.ReorderContext{})
		if err == nil && why != "" {
			err = errors.New(why)
		}
		if err != nil {
			return wtsync.Result{}, fmt.Errorf("%s: the run's reorder: %w", name, err)
		}
		req.Stack.Apply(o)
		r.planned = o
		if err := r.keepState(func(s *wtsync.State) { s.Reorder = true }, "that the run has a reorder"); err != nil {
			return wtsync.Result{}, err
		}
	}
	req.Closes = len(r.noted) > 0
	if l := st.Layers; l != nil {
		req.Steps, req.ForceSteps = l.StepSelection(), l.ForceSteps
	}
	r.confirmed = r.adopt == nil && !st.ByHand && wtsync.AtHandoverStop(r.target.Path, st)
	// A resume that only settles the layers finds no sequencer to be at.
	if reorder && !st.ByHand && st.Drove != "" {
		tip, err := git.Tip(r.target.Path, "refs/heads/"+st.Branch)
		r.confirmed = r.adopt == nil && err == nil && tip == st.Drove
	}
	if reorder && !r.confirmed && !st.ByHand && st.Settle == nil {
		// Kept before the rebase goes on: a later leg no longer sees that
		// this one was advanced by hand, and a reorder is then refused.
		if err := r.keepState(func(s *wtsync.State) { s.ByHand = true }, "that the rebase was advanced by hand"); err != nil {
			return wtsync.Result{}, err
		}
	}
	safety := wtsync.Safety{Branch: st.Branch, Epoch: st.Epoch, Ref: st.Safety, Tip: r.pinned}
	if r.busy {
		fmt.Fprintf(r.w, "%s  %s  resuming at %d/%d\n", name, st.Branch, st.Stop, st.Total)
	}
	// Resuming, not rebasing: an interrupt must point back at resume, since
	// the abort that is right for a run would discard a person's resolution.
	r.timings = wtsync.NewTimings()
	req.Timings = r.timings
	r.j.TrackTimings(st.Branch, r.timings)
	res, rerr := syncrun.TrackedRebase(r.tracker, &syncrun.RebaseInFlight{Work: name, Path: r.target.Path, Safety: st.Safety, Resuming: true}, func() (wtsync.Result, error) {
		if r.adopt != nil {
			return wtsync.Adopt(r.ctx.Repo.MainRoot, r.cfg, req, st.OldTip, safety, *r.adopt, r.w)
		}
		return wtsync.Resume(r.ctx.Repo.MainRoot, r.cfg, req, st.OldTip, safety, r.w)
	})
	r.j.SetSync(st.Branch, func(p *syncrun.SyncParticipant) {
		p.Checked, p.CheckFailed, p.Rechecked = res.Checked, syncrun.CheckFailedOf(res.CheckFailed), res.Rechecked
		p.EachCommit = cmp.Or(res.EachCommit, p.EachCommit)
	})
	if rerr != nil && res.Restored {
		// An edit run whose content was refused: the rebase is put back,
		// with what it came to kept under a ref the error names.
		fmt.Fprintf(r.w, "  ✗ refused: %v\n", rerr)
		r.j.SetSync(st.Branch, func(p *syncrun.SyncParticipant) {
			p.Result, p.Reason, p.SafetyRef = syncrun.ResultRestored, jsonout.Strp(rerr.Error()), jsonout.Strp(st.Safety)
			p.After, p.PlanFile = jsonout.Strp(st.OldTip), nil
		})
		return res, fmt.Errorf("not completed: %s (refused, nothing moved)", name)
	}
	if rerr != nil {
		recordResumeFailed(r.j, st, r.target.Path, rerr)
		return res, fmt.Errorf("%s: %w", name, rerr)
	}
	if res.Adopted != nil {
		// On record from the moment the tip is kept, whatever stops the
		// resume after.
		r.j.SetSync(st.Branch, func(p *syncrun.SyncParticipant) { p.Adopted = syncrun.AdoptedOf(res.Adopted) })
	}
	if reorder && r.confirmed && res.Left == nil {
		if err := r.keepDrove(res); err != nil {
			return res, err
		}
	}
	return res, nil
}

// fixupContext is the gaps of the fold rec records, and what of them could
// not be told: as the run read them, or read again from the targets it
// recorded. No name is resolved here, where HEAD is not the line's.
func (r *resume) fixupContext(rec *wtsync.StackRecord) ([]wtsync.ContextGap, []string) {
	if c := rec.Context; c != nil {
		wtsync.OfferByGit(r.ctx.Repo.MainRoot, rec.Line.Commits, r.st.Trunk, c.Gaps)
		return c.Gaps, c.Unchecked
	}
	read := syncrun.ReadFixups(r.ctx.Repo.MainRoot, rec.Line.Commits, rec.FoldTargets, r.cfg)
	if read.Err == nil {
		wtsync.OfferByGit(r.ctx.Repo.MainRoot, rec.Line.Commits, r.st.Trunk, read.Gaps)
		return read.Gaps, read.Unchecked
	}
	for _, why := range read.Unchecked {
		fmt.Fprintf(r.w, "  note: %s\n", why)
	}
	return nil, read.Unchecked
}

// handOverAgain hands a rebase that stopped again at a stop a person owns
// back to them, with a fresh plan file, keeping the lock.
func (r *resume) handOverAgain(res wtsync.Result) error {
	st, name := r.st, r.name
	out := syncrun.HandOver(r.ctx, r.w, r.j, syncrun.HandoverInput{
		Format: st.Format,
		Work:   name, Branch: st.Branch, Path: r.target.Path, TrunkRef: st.TrunkRef, TrunkSHA: st.Trunk, OntoRef: st.OntoRef,
		Onto: st.Onto, Upstream: st.Upstream, Epoch: st.Epoch, Cfg: r.cfg, Res: res, Lock: r.lock,
		Found: st.Found, Earlier: st.Stopped, EarlierResolved: r.resolutions(), EarlierFixed: r.fixes(), Tracker: r.tracker, FollowUps: st.FollowUps, ByHand: st.ByHand || !r.confirmed,
		NoPush: st.NoPush, Stack: r.stacked, Again: st.Again, Resumed: true,
	})
	if out.Err != nil {
		return fmt.Errorf("not completed: %s (failed)", name)
	}
	r.lock = nil // kept on purpose
	r.unverified = out.Why
	return fmt.Errorf("not completed: %s (needs you)", name)
}

// complete runs what follows a finished rebase, as a run does: the deferred
// steps, the result ref, the handover's removal.
func (r *resume) complete(res wtsync.Result) error {
	st, name := r.st, r.name
	line := "  ✓ rebased " + kit.Count(res.Replayed, "commit")
	if st.OntoRef != "" {
		line += " onto " + st.OntoRef
	}
	var extra []string
	if res.EachCommit == wtsync.EachTargets {
		extra = append(extra, "    after a fold the checks cover every rewritten commit: a resumed run does not know the fold targets of the run before it")
	}
	var adopt func() []wtsync.LayerStep
	if a := res.Adopted; a != nil {
		for _, c := range a.Commits {
			extra = append(extra, fmt.Sprintf("  + %s %s  adopted: made after the rebase", git.ShortID(c.SHA, 7), kit.OneLine(c.Subject)))
		}
		adopt = func() []wtsync.LayerStep {
			owed, err := wtsync.AdoptedLayerSteps(r.target.Path, r.cfg, res.LayerSteps, r.tipsOf(a.Head))
			if err != nil {
				fmt.Fprintf(r.w, "  note: which per-layer steps the hand finish skipped could not be read: %v\n", err)
				return nil
			}
			return owed
		}
	}
	var stackFailure string
	var stepsCommand []string
	if rec, ok, err := wtsync.ReadStackRecord(r.ctx.Repo.MainRoot, st.Epoch); err == nil && ok {
		r.reorder = r.reorder || len(rec.Reorders) > 0
		if len(rec.Line.Layers) == 0 {
			stepsCommand = syncrun.StepsCommand(name)
		}
	}
	if st.Settle != nil {
		line = "  ✓ rebased"
	}
	owing := syncrun.OwingOf(name, st.Settle)
	if r.stacked && st.Settle == nil && st.Layers != nil && st.Layers.ForceSteps {
		owing = syncrun.ReadOwing(r.ctx, r.w, name, st.Branch, r.pinned)
	}
	out := syncrun.Finish(r.ctx, r.w, r.cfg, r.tracker, r.j, syncrun.FinishInput{
		Owing:   owing,
		Settled: st.Settle, StepsCommand: stepsCommand,
		Work: name, Path: r.target.Path, Branch: st.Branch, Epoch: st.Epoch, Onto: st.Onto, Res: res,
		Headline: line, Layered: res.Layered, Extra: extra, Adopt: adopt,
		Complete: func() syncrun.CompleteInput {
			// As a run does: the tip the run found is what the deferred steps
			// compare with and what the undo line names.
			done := res
			done.OldTip = r.pinned
			return syncrun.CompleteInput{
				Branch: st.Branch, Epoch: st.Epoch, Res: done, Handover: r.settleHandover(res),
				Tell: r.sessions, TrunkName: cmp.Or(st.OntoRef, strings.TrimPrefix(st.TrunkRef, "origin/")), Landed: r.landed,
				Check:       syncrun.PathsOnce(st.Stopped, st.Left, st.ResolvedPaths(), st.Deleted, wtsync.StopPaths(res.Stops)),
				Unavailable: r.unavailable,
				// A wt sync steps run handed over goes on as it was: its
				// selection, run whatever the rebase changed.
				Steps: st.Layers.StepSelection(), ForceSteps: st.Layers != nil && st.Layers.ForceSteps, Wrote: r.opts.Hooks.Wrote,
			}
		},
		Layers: func(head string) (bool, string) {
			settled := res
			// The layers are where the rebase itself finished; the commits made
			// after it stay on the line.
			if a := res.Adopted; a != nil {
				settled.NewTip = a.Finish
			} else if s := st.Settle; s != nil && s.Finish != "" {
				settled.NewTip = s.Finish
			}
			stackFailure = r.finishStack(settled, head)
			return r.stack.Restored(), stackFailure
		},
		Settle: func(head string, cerr error, _ bool) []string { return r.checkAdoptedTips(res, head, cerr) },
	})
	cerr, owed := out.Err, out.Owed
	r.tip = out.Head
	r.stack.TakeOwing(owing)
	r.checks = out.Checks
	if cerr == nil {
		syncrun.CloseFold(r.w, syncrun.Closing{Main: r.ctx.Repo.MainRoot, Noted: r.noted, Line: r.line, Onto: r.onto, Res: res,
			Run: r.stack, Unverified: r.unverified})
		r.noted = nil
	}
	r.j.SetSync(st.Branch, func(p *syncrun.SyncParticipant) {
		p.Result, p.PlanFile = syncrun.ResultRebased, nil
		p.Adopted = syncrun.AdoptedOf(res.Adopted)
		switch {
		case cerr != nil:
			p.Result, p.FailedSteps = syncrun.ResultRebasedStepFailed, append(p.FailedSteps, "finish: "+cerr.Error())
		case len(owed) > 0:
			p.Result, p.FailedSteps = syncrun.ResultRebasedStepFailed, append(p.FailedSteps, owed...)
		}
		if r.stack.Restored() {
			// An edit run whose layers were refused: the line is back at
			// the tip the run found.
			p.Result, p.After, p.Reason = syncrun.ResultRestored, jsonout.Strp(r.stack.Report.Head), r.stack.Report.Refusal
		}
	})
	if cerr != nil || r.stack.Unkept() {
		if err := r.endStack(nil); err != nil {
			return err
		}
	}
	if cerr != nil {
		return cerr
	}
	if r.stack.Unkept() {
		// Nothing is pushed: the line is refused and still to be put back.
		return fmt.Errorf("not completed: %s (%s)", name, stackFailure)
	}
	syncrun.PrintFollowUps(r.w, name, st.FollowUps)
	failures := out.OwedFailures
	if stackFailure != "" {
		failures = append(failures, name+" ("+stackFailure+")")
	}
	if out.Moved != "" {
		r.stack.Decline(out.Moved)
		r.j.Set(st.Branch, func(p *syncrun.UpParticipant) { p.LeaveUnpushed(r.tip, out.Moved) })
		if err := r.endStack(nil); err != nil {
			return err
		}
		return fmt.Errorf("not completed: %s", strings.Join(append(failures, name+" (moved)"), ", "))
	}
	if len(failures) > 0 {
		if r.pushesStack() && len(out.OwedFailures) == 0 {
			// Layers held, as in a run: the ones that moved are still pushed,
			// and the held ones are named in the failure the resume ends with.
			r.held = failures
			return nil
		}
		keepsOwed := r.stack.Pushable() && r.stack.KeepsOwed(r.ctx, owed)
		if stackFailure != "" && len(out.OwedFailures) == 0 || keepsOwed {
			// Layers held or steps owed, and nothing pushed: what the resume
			// moved is still kept for wt sync push --stack, as a run keeps it.
			if !keepsOwed {
				r.sayKeptNoPush()
			}
			var kept []syncrun.PushTarget
			if r.stack.Pushable() {
				kept = []syncrun.PushTarget{{Work: name, Branch: st.Branch, Path: r.target.Path}}
			}
			if err := r.endStack(kept); err != nil {
				return err
			}
			syncrun.SettleStackPush(r.ctx, r.w, r.stack)
			syncrun.SayPushLater(r.w, r.stack)
		} else if err := r.endStack(nil); err != nil {
			return err
		}
		return fmt.Errorf("not completed: %s", strings.Join(failures, ", "))
	}
	return nil
}

// endStack is syncrun.EndStack for a --stack resume, which keeps targets for a
// later push.
func (r *resume) endStack(targets []syncrun.PushTarget) error {
	if !r.stacked {
		return nil
	}
	return syncrun.EndStack(r.ctx, r.w, syncrun.StackEnd{Run: r.stack, Work: r.name, Path: r.target.Path, Epoch: r.st.Epoch,
		Targets: targets, Head: r.tip, Checks: r.checks, Tracker: r.tracker, Wrote: r.opts.Hooks.Wrote})
}

// pushesStack reports a --stack resume that will push the layers it moved:
// --push, or a question to put to somebody.
func (r *resume) pushesStack() bool {
	s := r.stack
	asking := r.opts.Push == syncrun.PushAsk && r.opts.ConfirmPush != nil
	return s != nil && !s.Refused() && (r.opts.Push == syncrun.PushAlways || asking) && s.HasPush()
}

// proveAdopt proves the one shape --adopt takes over, before anything
// moves: a worktree with nothing uncommitted, the branch's reflog showing
// the rebase's own finish with only commits added on top after it, and,
// for a stack, every layer's marker where the run's plan says it must be on
// the rebase's result. tips is the layers' new tips, bottom first.
func (r *resume) proveAdopt() (wtsync.Adoption, []wtsync.LayerTip, error) {
	st, main := r.st, r.ctx.Repo.MainRoot
	dirty, err := repo.Dirty(r.target.Path, true)
	if err != nil {
		return wtsync.Adoption{}, nil, err
	}
	if dirty {
		return wtsync.Adoption{}, nil, fmt.Errorf("the worktree has changes that are not committed, and the adopted tip is what is committed: commit them or put them aside, then wt sync resume --adopt %s", r.name)
	}
	a, err := wtsync.ProveAdoption(r.target.Path, st.Branch, st.Onto, st.OldTip, st.Total)
	if err != nil {
		return wtsync.Adoption{}, nil, err
	}
	rec, ok, err := wtsync.ReadStackRecord(main, st.Epoch)
	if err != nil {
		return wtsync.Adoption{}, nil, fmt.Errorf("the stack's record cannot be read (%w)", err)
	}
	if !ok {
		return a, nil, nil
	}
	switch {
	case rec.Edit != nil:
		return wtsync.Adoption{}, nil, errors.New("--adopt does not take over a --stack --edit run: its content is held to the edit, which a hand finish never reached")
	case rec.Autosquash || rec.InPlace:
		return wtsync.Adoption{}, nil, errors.New("--adopt does not take over a fold: its content is held to the line it folded, and commits made after it are not part of that")
	}
	plans := rec.Plans
	if st.Layers != nil && st.Layers.Plans != nil {
		plans = st.Layers.Plans
	}
	// No reconcile: wt did not drive this rebase from start to end, so no
	// commit can be proved dropped; a layer that counts differently is refused.
	tips, err := wtsync.CheckLayers(main, a.Finish, rec.Onto, plans)
	if err != nil {
		return wtsync.Adoption{}, nil, err
	}
	return a, tips, nil
}

// tipsOf is the tips an adopt checks, bottom first: every layer's new tip,
// then the line's own at head.
func (r *resume) tipsOf(head string) []wtsync.Tip {
	var tips []wtsync.Tip
	base := r.st.Onto
	for _, t := range r.adoptTips {
		tips = append(tips, wtsync.Tip{Branch: t.Branch, Commit: t.New, Base: base})
		base = t.New
	}
	return append(tips, wtsync.Tip{Branch: r.st.Branch, Commit: head, Base: base})
}

// checkAdoptedTips runs the each_commit checks at every tip of an adopted
// line, the way --each-commit=tips does, under the run's own mode: under all
// the commits between were never checked, which is said; under off nothing
// runs. What fails or cannot run is owed. head is the line's tip after the
// deferred steps; a finish that failed checks nothing.
func (r *resume) checkAdoptedTips(res wtsync.Result, head string, cerr error) []string {
	if res.Adopted == nil || cerr != nil || r.stack.Restored() {
		return nil
	}
	switch res.EachCommit {
	case wtsync.EachOff:
		return nil
	case wtsync.EachAll:
		fmt.Fprintf(r.w, "    each_commit checks run at each layer's tip only: the rebase was finished by hand, so the commits between are not checked\n")
	case wtsync.EachTargets:
		fmt.Fprintf(r.w, "    each_commit checks run at each layer's tip only: the rebase was finished by hand, so the commits a fixup folded into are not known, and are not checked\n")
	}
	// The line is finished, its result pinned and its layers moved: what an
	// interrupt now leaves is checks owed, which it says, and undo's way
	// back.
	r.j.SetSync(r.st.Branch, func(p *syncrun.SyncParticipant) {
		p.Adopted, p.UndoCommand, p.PlanFile = syncrun.AdoptedOf(res.Adopted), syncrun.UndoCommand(r.name), nil
	})
	settling := r.tracker.Get()
	r.tracker.Set(&syncrun.RebaseInFlight{Work: r.name, Path: r.target.Path, Rebased: true, Adopted: res.Adopted.Kept, Settling: r.stacked})
	r.probeLate(head)
	checks := wtsync.CheckTips(r.target.Path, r.cfg, r.tipsOf(head), r.unavailable, res.Timings, r.w)
	r.tracker.Set(settling)
	syncrun.PrintUnchecked(r.w, checks.Unchecked)
	owed := syncrun.OwedChecks(checks.Unchecked)
	for _, f := range checks.Failed {
		owed = append(owed, f.Owed())
	}
	r.j.SetSync(r.st.Branch, func(p *syncrun.SyncParticipant) { p.Checked += checks.Checked })
	return owed
}

// probeLate probes the needs of the checks that came due only once the
// deferred steps committed their output on top of the line, which nothing
// probed before anything moved. The layers have moved by now, so a need that
// does not answer owes the checks that need it, with --allow-owed or not.
func (r *resume) probeLate(head string) {
	steps, err := wtsync.TipsDue(r.target.Path, r.cfg, r.tipsOf(head))
	if err != nil {
		// Which checks are due cannot be told: every need not yet probed
		// owes the checks that need it.
		steps = r.cfg.EachCommit
	}
	var prober *syncrun.Prober
	for _, n := range (wtsync.Due{Checks: steps}).Needs() {
		if r.probed[n] {
			continue
		}
		r.probed[n] = true
		why := ""
		if err != nil {
			why = "which checks the deferred steps' output calls for could not be read: " + err.Error()
		} else {
			if prober == nil {
				prober = r.opts.Prober()
			}
			if perr := prober.Probe(n); perr != nil {
				why = kit.OneLine(perr.Error())
			}
		}
		if why == "" {
			continue
		}
		if r.unavailable == nil {
			r.unavailable = map[string]string{}
		}
		r.unavailable[n] = why
		fmt.Fprintf(r.w, "  ⚠ %s did not answer: the checks that need it are owed (%s)\n", n, why)
	}
}

// checkStack refuses, before anything moves, a handover of a --stack run
// whose record has no plan of its layers: the layers could be neither
// checked nor moved once the rebase finished.
func (r *resume) checkStack() error {
	rec, ok, err := wtsync.ReadStackRecord(r.ctx.Repo.MainRoot, r.st.Epoch)
	undo := "wt sync undo " + r.name + " puts back the line"
	switch {
	case err != nil:
		return fmt.Errorf("the stack's record cannot be read (%w); nothing is resumed: %s", err, undo)
	case ok && len(rec.Plans) == 0 && len(rec.Line.Layers) > 0:
		// Either way undo puts it back: it aborts a rebase still in
		// progress, and accepts one finished by hand as the run's own.
		undo = "wt sync undo " + r.name + " aborts the rebase and puts back the line"
		if !r.busy {
			undo = "the rebase was finished by hand, and wt sync undo " + r.name + " puts back the line"
		}
		return fmt.Errorf("the stack's record has no plan of its layers, so they could not be checked or moved; nothing is resumed: %s", undo)
	}
	return nil
}

// checkDropped refuses, at a stop at a fixup a fold moved ahead of its
// context, a resolution that drops lines of the fixup the old tip has and no
// commit still to be replayed brings: today such a loss shows only at the
// content check after the whole run. It reads and moves nothing but what it
// prints; --allow-dropped goes on, saying what it lets through.
func (r *resume) checkDropped() error {
	st, name := r.st, r.name
	if !r.busy || r.adopt != nil || len(st.Context) == 0 {
		return nil
	}
	fixup := st.Context[0]
	// A check that cannot run is never a block --allow-dropped cannot pass.
	cannot := func(err error) error {
		why := fmt.Sprintf("what the resolution keeps of %s could not be checked: %v", git.ShortID(fixup.Fixup, 7), err)
		if r.opts.AllowDropped {
			fmt.Fprintf(r.w, "  ⚠ --allow-dropped: %s; going on\n", why)
			return nil
		}
		return fmt.Errorf("%s: %s; nothing is resumed: --allow-dropped goes on without the check", name, why)
	}
	p, err := wtsync.RebaseProgress(r.target.Path)
	if err != nil {
		return cannot(err)
	}
	if p.Index != st.Stop || len(wtsync.GapsAt(st.Context, p.Commit)) == 0 {
		// The rebase went on by hand past the fixup's stop: what it made of
		// the fixup is committed, and the content check at the end holds
		// the line to the old tip.
		return nil
	}
	drops, unchecked, err := wtsync.ResolutionDrops(r.target.Path, fixup.Fixup, st.Safety)
	if err != nil {
		return cannot(err)
	}
	// What the check cannot see is said, never passed in silence.
	for _, u := range unchecked {
		fmt.Fprintf(r.w, "  ⚠ not checked, of %s: %s\n", git.ShortID(fixup.Fixup, 7), u)
	}
	if len(drops) == 0 {
		return nil
	}
	line := wtsync.DropsLine(drops, fixup.Fixup, fixup.FixupSubject)
	if r.opts.AllowDropped {
		fmt.Fprintf(r.w, "  ⚠ --allow-dropped: %s; going on as resolved\n", line)
		return nil
	}
	back := "puts everything back"
	gaps := wtsync.GapsAt(st.Context, p.Commit)
	// The git command of each gap is worked out here, from the stack's line.
	rec, ok, err := wtsync.ReadStackRecord(r.ctx.Repo.MainRoot, st.Epoch)
	if err != nil {
		return cannot(err)
	} else if ok {
		wtsync.OfferByGit(r.ctx.Repo.MainRoot, rec.Line.Commits, st.Trunk, gaps)
	}
	to, err := wtsync.DroppedGaps(r.target.Path, fixup.Fixup, drops, gaps)
	if err != nil {
		fmt.Fprintf(r.w, "  note: which commit the dropped lines need could not be read: %v\n", err)
	}
	if moves := movesOf(to); moves != "" {
		back = "and " + moves
	}
	return fmt.Errorf("%s: %s, and no later commit brings them; nothing is resumed: put them in the resolution, git add it and wt sync resume %s, "+
		"or wt sync undo %s %s; --allow-dropped goes on when the drop is meant",
		name, line, name, name, back)
}

// movesOf says where the hunks of gaps go, those of one commit together under
// the command that makes its fixup; "" for none.
func movesOf(gaps []wtsync.ContextGap) string {
	var moves []string
	for i, g := range gaps {
		same := func(o wtsync.ContextGap) bool { return o.Needs == g.Needs }
		if slices.ContainsFunc(gaps[:i], same) {
			continue
		}
		var at []string
		for _, o := range gaps[i:] {
			if same(o) {
				at = append(at, o.Path+":"+o.Lines)
			}
		}
		hunks, them := "hunk", "it"
		if len(at) > 1 {
			hunks, them = "hunks", "them"
		}
		moves = append(moves, fmt.Sprintf("move the %s at %s into a fixup of %s (stage %s, then %s)",
			hunks, strings.Join(at, ", "), git.ShortID(g.Needs, 7), them, g.Command()))
	}
	return strings.Join(moves, ", and ")
}

// finishStack checks and moves the layers of a stack held on the line, when
// the run that handed this rebase over was one, exactly as the run would
// have once its rebase finished. It returns the failure the resume ends with.
func (r *resume) finishStack(res wtsync.Result, head string) string {
	out := syncrun.FinishLayers(r.ctx, r.w, r.j, syncrun.LayersInput{
		Work: r.name, Branch: r.st.Branch, Epoch: r.st.Epoch, Res: res, Cfg: r.cfg, Verb: r.opts.VerbOptions,
		Required:    r.stacked,
		CallerInput: func(rec *wtsync.StackRecord) (syncrun.CallerInput, error) { return r.callerInput(rec, res, head) },
	})
	r.stack = out.Run
	if out.Unverified != "" {
		r.unverified = out.Unverified
	}
	return out.Failure
}

// amendRecord brings the run's record up to what the rebase made of it: the
// plan as the layer stops changed it, the edit as it was amended, and the
// commits a reorder made, which it has already for a rebase this resume did not
// drive.
func (r *resume) amendRecord(rec *wtsync.StackRecord, res wtsync.Result) {
	if res.Layers != nil {
		rec.Plans = res.Layers
	}
	if res.Edit != nil {
		rec.Edit = res.Edit
	}
	if r.st.Settle == nil && len(rec.Reorders) > 0 && res.LayerSteps != nil {
		rec.Made = syncrun.StepCommits(res.LayerSteps)
	}
}

// callerInput is what this resume knows of the finish. It amends rec, and
// keeps every path stopped on with the handover for a retry.
func (r *resume) callerInput(rec *wtsync.StackRecord, res wtsync.Result, head string) (syncrun.CallerInput, error) {
	r.amendRecord(rec, res)
	confirmed := r.confirmed
	// A resume that only settles the layers drives no rebase: what the
	// handover kept says whether the one before it was driven by hand.
	if s := r.st.Settle; s != nil && s.Record != nil {
		confirmed = s.Confirmed
	} else if s != nil && len(rec.Reorders) > 0 {
		confirmed = !r.st.ByHand
	}
	stopped := append(append(slices.Clone(r.st.Stopped), wtsync.StopPaths(res.Stops)...), res.ByHand...)
	if err := r.keepStopped(stopped); err != nil {
		return syncrun.CallerInput{}, err
	}
	// Confirmed only for a replay wt drove from start to end: the sequencer
	// was still at the handover's stop when this resume began (what the
	// person did there was to resolve it), and no earlier leg was advanced by
	// hand. Anything else leaves the plan strict.
	return syncrun.CallerInput{
		Head: head, OldTip: r.st.OldTip, Own: wtsync.ReadOwnOrUnknown(r.ctx.Repo.MainRoot, r.ctx.Config.MainBranch),
		Stopped: stopped, Resolved: r.resolutions(), Fixed: r.fixes(),
		Confirmed: confirmed, Gaps: r.gaps, Unchecked: r.unchecked, Planned: r.planned,
		Hooks: r.opts.Hooks.Hooks,
	}, nil
}

// settleHandover is what a resume takes this one up from once its rebase is done,
// with the record brought up to what the rebase made of it; nil for a branch alone.
func (r *resume) settleHandover(res wtsync.Result) func() (*wtsync.State, error) {
	if !r.stacked {
		return nil
	}
	return func() (*wtsync.State, error) {
		main := r.ctx.Repo.MainRoot
		rec, ok, err := wtsync.ReadStackRecord(main, r.st.Epoch)
		if err != nil {
			return nil, fmt.Errorf("the stack's record: %w", err)
		}
		if !ok {
			return nil, r.recordGone()
		}
		r.amendRecord(rec, res)
		if err := wtsync.WriteStackRecord(main, rec); err != nil {
			return nil, err
		}
		st := r.st
		st.Edit, st.AtEdit, st.Check = rec.Edit, false, nil
		st.Stopped = syncrun.PathsOnce(st.Stopped, wtsync.StopPaths(res.Stops), res.ByHand)
		st.Lock = r.lock.Left()
		st.Settle = &wtsync.Settling{NewTip: res.NewTip, Owed: syncrun.OwedChecks(res.Unchecked), Confirmed: r.confirmed, Emptied: res.Emptied}
		if a := res.Adopted; a != nil {
			st.Settle.Finish, st.Settle.Adopting = a.Finish, r.st.EachCommit != wtsync.EachOff
			st.Settle.Owed = append(st.Settle.Owed, r.adoptedChecks(a.Head)...)
		}
		r.st.Stopped = st.Stopped
		return &st, nil
	}
}

// adoptedChecks is the checks an adopted line at head is due, none of which has
// run; every declared one when that cannot be told.
func (r *resume) adoptedChecks(head string) []string {
	if r.st.EachCommit == wtsync.EachOff {
		return nil
	}
	steps, err := wtsync.TipsDue(r.target.Path, r.cfg, r.tipsOf(head))
	if err != nil {
		steps = r.cfg.EachCommit
	}
	var names []string
	for _, s := range steps {
		names = append(names, s.Run)
	}
	return names
}

// push offers the rebased branch's push, as a run does.
func (r *resume) push() error {
	ctx, st := r.ctx, r.st
	r.sayKeptNoPush()
	t := syncrun.PushTarget{Work: r.name, Branch: st.Branch, Path: r.target.Path, Tip: r.tip}
	targets := []syncrun.PushTarget{t}
	unverified := r.stacked && !r.stack.Pushable()
	r.j.Set(st.Branch, func(p *syncrun.UpParticipant) {
		p.After = jsonout.Strp(r.tip)
		if unverified {
			why := syncrun.Unverified(r.name)
			if r.reorder {
				why = syncrun.UnprovedReorder(r.name)
			}
			p.PushCommand, p.NoPushReason = nil, jsonout.Strp(why)
			return
		}
		p.PushCommand, p.NoPushReason, p.FixCommand = r.stack.OfferJSON(ctx, t)
	})
	if unverified {
		targets = nil
	}
	if err := r.endStack(targets); err != nil {
		r.j.Set(st.Branch, func(p *syncrun.UpParticipant) {
			p.Result, p.PushCommand, p.NoPushReason = syncrun.ResultRebasedStepFailed, nil, jsonout.Strp(err.Error())
			p.FailedSteps = append(p.FailedSteps, "finish: "+err.Error())
		})
		return err
	}
	pushed, failed, err := syncrun.PushAtEnd(ctx, r.w, syncrun.EndPush{
		Run: r.stack, Targets: targets, Options: r.opts.PushOptions, Release: r.releaseLock,
	})
	if err != nil {
		return err
	}
	failed = append(slices.Clone(r.held), failed...)
	r.j.Set(st.Branch, func(p *syncrun.UpParticipant) {
		if moved := r.stack.Moved(); moved != "" {
			p.PushCommand, p.NoPushReason, p.FixCommand = nil, jsonout.Strp(moved), nil
		} else if _, moved := syncrun.NotAtTip(ctx, t); moved != "" && len(pushed) == 0 && !unverified {
			p.PushCommand, p.NoPushReason, p.FixCommand = nil, jsonout.Strp(moved), nil
		} else if p.NoPushReason != nil && !unverified {
			// An answer to the push question may have given it a destination.
			p.PushCommand, p.NoPushReason, p.FixCommand = r.stack.OfferJSON(ctx, t)
		}
		p.Pushed = len(pushed) > 0
		if p.Pushed && r.stack != nil {
			p.NoPushReason = nil
		}
	})
	if len(failed) > 0 {
		return fmt.Errorf("not completed: %s", strings.Join(failed, ", "))
	}
	return nil
}

// releaseLock lets go of the lock the resume took over.
func (r *resume) releaseLock() {
	if r.lock != nil {
		_ = r.lock.Release()
		r.lock = nil
	}
}

// recordResumeFailed records a resume whose rebase failed, by what it left:
// the handover still standing, which resume or undo takes on from, or a
// worktree that needs putting back by hand.
func recordResumeFailed(j *syncrun.RunJournal, st wtsync.State, path string, rerr error) {
	busy, _ := wtsync.RebaseInProgress(path)
	gitDir, _ := wtsync.GitDir(path)
	_, planned, _ := wtsync.ReadState(gitDir)
	j.SetSync(st.Branch, func(p *syncrun.SyncParticipant) {
		p.Reason = jsonout.Strp(rerr.Error())
		if busy && planned {
			p.Result, p.UndoCommand = syncrun.ResultHandedOver, syncrun.UndoCommand(st.Work)
			p.Recovery = jsonout.Strp(wtsync.WayOut(wtsync.Way{Work: st.Work, Plan: true, Rebasing: true}))
			return
		}
		p.Result, p.PlanFile = syncrun.ResultNeedsRecovery, nil
		p.Recovery = jsonout.Strp(wtsync.WayOut(wtsync.Way{Work: st.Work, Path: path, Rebasing: busy, Safety: st.Safety}))
	})
}

// verifyHandover refuses to continue a rebase that is not what the run left.
// None of what it finds is something the tool may repair by re-running a
// strategy over the recorded stop: that would overwrite a person's work.
//
//   - A tracked file changed but not staged makes git refuse to continue,
//     and the loop's did-not-advance guard would read that refusal as a
//     stuck rebase. In a run that means a restore; here it would mean
//     throwing away the resolution. This is refused wherever the rebase is.
//   - At the recorded stop, something still unmerged means the person is not
//     done — unless a strategy resolved it, in which case merging it is not
//     the person's to do and they are pointed at undo instead.
//   - At the recorded stop, a different blob under a strategy's name means a
//     file the brief said never to hand-merge was hand-merged.
//
// Past the recorded stop, reached by a person's own git rebase --continue,
// whatever is unmerged belongs to a stop the strategies have never seen. The
// loop gives it to them exactly as the run would have and hands over afresh
// what they do not claim; telling the person to resolve it would invite a
// hand-merge of a file a strategy owns. The recorded stop's blobs are
// committed by then, so they are not compared, and that is said out loud.
//
// dropping is the files a drop the resume takes sets to the target's side:
// unmerged or changed there is what the drop replaces, not refused.
func verifyHandover(wtPath string, st wtsync.State, dropping []string, w io.Writer) error {
	// --untracked-files=no: an untracked file never blocks a rebase, and a
	// script may have left one.
	dirty, err := git.Run(wtPath, "--no-optional-locks", "status", "--porcelain", "--untracked-files=no")
	if err != nil {
		return err
	}
	atEdit, atCheck := st.AtEdit, st.Check != nil
	if atEdit || (atCheck && st.Edit != nil) {
		// Past the edit stop, or in an edit run past a check stop, by a
		// person's own continue or a resume cut short, what is left is an
		// ordinary stop.
		if p, err := wtsync.RebaseProgress(wtPath); err == nil && p.Index != st.Stop {
			atEdit, atCheck = false, false
		}
	}
	if atEdit {
		// The edit stop: what HEAD is when the resume goes on is what the
		// rest of the line is replayed onto, so the change must be
		// committed; git would amend staged changes into the commit on its
		// own and leave unstaged ones in the way.
		if strings.TrimSpace(dirty) != "" {
			return fmt.Errorf("the edit of %s goes on from what is committed, and the worktree has changes that are not: amend them into the commit (git commit --amend) or commit them, then wt sync resume %s",
				git.ShortID(st.Edit.Commit, 7), st.Work)
		}
		return nil
	}
	if atCheck {
		// A failed check: HEAD is the commit, and resume runs the check
		// there again. Nothing a strategy staged is waiting, so there is
		// nothing to compare; what must hold is that the fix is committed,
		// since the check runs on the worktree and judges the commit.
		if strings.TrimSpace(dirty) != "" {
			return fmt.Errorf("the check that failed at %s runs on what is committed, and the worktree has changes that are not: amend them into the commit (git commit --amend) or commit them, then wt sync resume %s",
				git.ShortID(st.Check.Commit, 7), st.Work)
		}
		return nil
	}
	var unstaged []string
	for _, line := range strings.Split(dirty, "\n") {
		// The second status column is the worktree against the index: any
		// mark there is a change git will refuse to continue over. An
		// unmerged path marks both columns and is not a change of that kind.
		if len(line) > 3 && line[1] != ' ' && !unmergedStatus(line[:2]) && !slices.Contains(dropping, strings.TrimSpace(line[3:])) {
			unstaged = append(unstaged, strings.TrimSpace(line[3:]))
		}
	}
	add := wtsync.WayOut(wtsync.Way{Work: st.Work, Plan: true, Rebasing: true, OwesAdd: true})
	undo := wtsync.WayOut(wtsync.Way{Work: st.Work, Plan: true, Rebasing: true, Restart: true, Again: st.Again})
	if len(unstaged) > 0 {
		return fmt.Errorf("changed but not staged: %s; git refuses to continue over that, so %s", strings.Join(unstaged, ", "), add)
	}
	p, err := wtsync.RebaseProgress(wtPath)
	if err != nil {
		return err
	}
	if p.Index != st.Stop {
		noteNotRechecked(w, fmt.Sprintf("the rebase is at %d/%d, not the %d/%d the plan describes", p.Index, p.Total, st.Stop, st.Total), st)
		return nil
	}
	unmerged, err := wtsync.StagedConflicts(wtPath)
	if err != nil {
		return err
	}
	if len(unmerged) > 0 {
		var owned, yours []string
		for _, c := range unmerged {
			if slices.Contains(dropping, c.Path) && st.Strategy[c.Path] == "" {
				continue
			}
			if s := st.Strategy[c.Path]; s != "" {
				owned = append(owned, c.Path+" ("+s+")")
			} else {
				yours = append(yours, c.Path)
			}
		}
		if len(owned) > 0 {
			return fmt.Errorf("unmerged again after a strategy resolved it: %s; that is not yours to merge: %s", strings.Join(owned, ", "), undo)
		}
		if len(yours) > 0 {
			return fmt.Errorf("still unmerged: %s; %s", strings.Join(yours, ", "), add)
		}
	}
	var changed []string
	for path := range st.Resolved {
		cur, err := git.Run(wtPath, "rev-parse", "--verify", ":0:"+path)
		if err != nil {
			return fmt.Errorf("%s is no longer staged and %s owns it: %s", path, st.Strategy[path], undo)
		}
		if cur != st.Resolved[path] {
			changed = append(changed, path)
		}
	}
	for _, path := range st.Deleted {
		if _, err := git.Run(wtPath, "rev-parse", "--verify", ":0:"+path); err == nil {
			changed = append(changed, path)
		}
	}
	sort.Strings(changed)
	var named []string
	for _, p := range changed {
		fmt.Fprintf(w, "  %s was hand-merged; %s owns it\n", p, st.Strategy[p])
		if oid := st.Resolved[p]; oid != "" {
			fmt.Fprintf(w, "    put it back: git -C %s show %s > %s && git -C %s add -- %s\n",
				wtPath, oid, filepath.Join(wtPath, p), wtPath, p)
		} else {
			fmt.Fprintf(w, "    put it back: git -C %s rm --cached -- %s && rm %s\n", wtPath, p, filepath.Join(wtPath, p))
		}
		named = append(named, p+" ("+st.Strategy[p]+")")
	}
	if len(changed) > 0 {
		return fmt.Errorf("%s under \"never hand-merge here\" changed: %s; nothing is resumed",
			kit.Count(len(changed), "file"), strings.Join(named, ", "))
	}
	return nil
}

// unmergedStatus reports whether a porcelain v1 XY pair marks an unmerged
// path: DD, AU, UD, UA, DU, AA or UU.
func unmergedStatus(xy string) bool {
	return xy[0] == 'U' || xy[1] == 'U' || xy == "AA" || xy == "DD"
}

// noteNotRechecked says, where the recorded stop is already committed, which
// of the strategies' answers there resume can no longer compare.
func noteNotRechecked(w io.Writer, where string, st wtsync.State) {
	ps := append(st.ResolvedPaths(), st.Deleted...)
	sort.Strings(ps)
	line := "  note: " + where + "; what the strategies staged there is already committed and is not re-checked"
	for i, p := range ps {
		ps[i] = p + " (" + st.Strategy[p] + ")"
	}
	if len(ps) > 0 {
		line += ": " + strings.Join(ps, ", ")
	}
	fmt.Fprintln(w, line)
}

// resolutions is what a person resolved at every stop of the run up to this
// resume's: the earlier handovers' and the one this resume goes on from.
func (r *resume) resolutions() []wtsync.StopResolution {
	resolutions, _ := r.st.SettledAt(r.resolved, r.fixed)
	return resolutions
}

// takeDrop takes the drop --drop names, under the handover's lock, before
// what was settled at the stop is kept: the files it takes are the stop's
// resolutions, as a person's would be.
func (r *resume) takeDrop() error {
	if r.opts.Drop == "" {
		return nil
	}
	d, st, err := wtsync.TakeDrop(r.target.Path, r.gitDir, r.st, r.opts.Hooks.DuringDrop)
	r.st = st
	for i, line := range d.Lines(r.target.Path) {
		mark := "    "
		if i == 0 {
			mark = r.name + "  ✓ "
		}
		fmt.Fprintln(r.w, mark+line)
	}
	if err != nil {
		return fmt.Errorf("%s: the drop of %s stopped part way (%w); nothing is resumed: wt sync resume %s --drop %s goes on with it", r.name, git.ShortID(r.st.StoppedCommit, 7), err, r.st.Work, git.ShortID(r.st.StoppedCommit, 7))
	}
	r.resolved = wtsync.ResolutionsAtStop(r.target.Path, r.st)
	wtsync.StampStops(r.st, r.resolved, r.fixed)
	return nil
}

// keepNoPush decides the push from the handover as it reads it under the
// lock: another resume of the run may have kept a --no-push there since the
// checks read it. This resume's own --no-push is written into it before
// anything moves, so a resume cut short or failing later leaves it for the
// retry, which then does not push either.
func (r *resume) keepNoPush() error {
	cur, ok, err := wtsync.ReadState(r.gitDir)
	if err != nil {
		return err
	}
	if !ok || cur.Epoch != r.st.Epoch {
		return fmt.Errorf("the handover in %s changed while resume was checking it; nothing is resumed", r.name)
	}
	own := r.opts.Push == syncrun.PushNever
	if own && !cur.NoPush {
		cur.NoPush = true
		if err := wtsync.WriteState(r.gitDir, cur); err != nil {
			return fmt.Errorf("%s: --no-push could not be kept with the handover (%w); nothing is resumed", r.name, err)
		}
	}
	r.st.NoPush = cur.NoPush
	r.keepRunNoPush()
	return nil
}

// keepDrove writes into the handover what wt's own drive of a reorder came
// to: where it left the branch, and what its steps did at each layer, which a
// retry has no sequencer to say.
func (r *resume) keepDrove(res wtsync.Result) error {
	return r.keepState(func(s *wtsync.State) {
		s.Drove = res.NewTip
		if res.LayerState != nil {
			s.Layers = res.LayerState
		}
	}, "where the rebase ended")
}

// keepState writes one thing, what, into the handover.
func (r *resume) keepState(set func(*wtsync.State), what string) error {
	cur, ok, err := wtsync.ReadState(r.gitDir)
	if err != nil {
		return err
	}
	if !ok || cur.Epoch != r.st.Epoch {
		return fmt.Errorf("the handover in %s changed while resume was checking it; nothing is resumed", r.name)
	}
	set(&cur)
	if err := wtsync.WriteState(r.gitDir, cur); err != nil {
		return fmt.Errorf("%s: %s could not be kept with the handover (%w); nothing is resumed", r.name, what, err)
	}
	set(&r.st)
	return nil
}

// keepStop writes what was resolved and fixed at the stop this resume goes
// on from into the handover, before the rebase goes on: a finish that then
// fails leaves the handover for a retry, which no longer sees the stop and
// would hold the fold to the line without them. It replaces what an earlier
// resume of the same stop kept, so a retry counts the stop once.
func (r *resume) keepStop() error {
	resolutions, fixes := r.st.SettledAt(r.resolved, r.fixed)
	if slices.Equal(resolutions, r.st.Resolutions) && slices.Equal(fixes, r.st.Fixes) {
		return nil
	}
	cur, ok, err := wtsync.ReadState(r.gitDir)
	if err != nil {
		return err
	}
	if !ok || cur.Epoch != r.st.Epoch {
		return fmt.Errorf("the handover in %s changed while resume was checking it; nothing is resumed", r.name)
	}
	cur.Resolutions, cur.Fixes = cur.SettledAt(r.resolved, r.fixed)
	if err := wtsync.WriteState(r.gitDir, cur); err != nil {
		return fmt.Errorf("%s: what was settled at the stop could not be kept with the handover (%w); nothing is resumed", r.name, err)
	}
	r.st.Resolutions, r.st.Fixes = cur.Resolutions, cur.Fixes
	return nil
}

// keepStopped writes the paths the rebase stopped on, up to its end, into
// the handover before any layer moves: a finish that fails after the moves
// leaves the handover for a retry, whose rebase is already finished and
// stops on nothing, and whose fold is held to the same paths.
func (r *resume) keepStopped(stopped []string) error {
	if slices.Equal(stopped, r.st.Stopped) {
		return nil
	}
	cur, ok, err := wtsync.ReadState(r.gitDir)
	if err != nil || !ok || cur.Epoch != r.st.Epoch {
		// The finish removed the handover already: nothing is retried.
		return err
	}
	cur.Stopped = syncrun.PathsOnce(stopped)
	if err := wtsync.WriteState(r.gitDir, cur); err != nil {
		return fmt.Errorf("the paths the rebase stopped on could not be kept with the handover (%w)", err)
	}
	r.st.Stopped = cur.Stopped
	return nil
}

// fixes is what a person changed at every check stop of the run up to this
// resume's.
func (r *resume) fixes() []wtsync.CheckFix {
	_, fixes := r.st.SettledAt(r.resolved, r.fixed)
	return fixes
}
