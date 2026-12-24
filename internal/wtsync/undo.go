package wtsync

import (
	"cmp"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/anlindstrom/wt/internal/agents"
	"github.com/anlindstrom/wt/internal/git"
	"github.com/anlindstrom/wt/internal/repo"
)

// Restored is what undo did with one branch of the run.
type Restored struct {
	Branch, From, To, Ref string
	Path                  string
	// Aborted is a branch whose handed-over rebase was aborted to put it
	// back: the ref itself never moved during the run.
	Aborted bool
	// NotRewound is an aborted branch that still had to be rewound to To
	// when a failure stopped the undo: From is where it is now, and the
	// rewind never happened.
	NotRewound bool
	// Kept is the safety ref a forced undo wrote for this branch, pinning
	// KeptTip: the tip it discarded, or the detached HEAD of the rebase it
	// aborted. Ref never names it: Ref is the run's own ref, the one that
	// supplied To. Empty for a plain undo.
	Kept, KeptTip string
	// Gone is a branch of the run that is deleted: undo leaves it so, and From
	// is empty.
	Gone bool
}

// BringBack is the command that makes a Gone branch again where the run found it.
func (r Restored) BringBack() string {
	return "git branch " + ShellArg(r.Branch) + " " + ShellArg(r.Ref)
}

// Undo resets every ref the newest run touching branch moved: all safety
// refs sharing that run's epoch. A branch deleted since stays deleted, and is
// returned as Gone. Every checkout involved, the main one
// included, is locked and checked (clean, not mid-rebase, no busy session) before
// anything is reset, and every branch is checked against where the run left
// it: a branch that has moved since is refused rather than rewound, because
// the reset would discard commits the run never made. force turns that
// refusal into a fresh safety ref at the current tip, so the forced undo is
// itself undoable; a run stopped while it ran its steps is known by what it wrote
// down (stoppedAtOwnTip); a branch with a later run is refused either way (laterRun).
//
// A rebase a run handed over is the one mid-rebase checkout undo accepts:
// its lock is taken over rather than waited out, the rebase is aborted only after
// every branch has passed every check, and its handover is removed only once every
// branch is back, so that a second undo finishes one that stopped part way.
// A rebase with no handover is still refused.
//
// An idle session is not a refusal here: naming it, and asking about it
// before a single lock is taken, is the caller's. A file git does not track
// that putting any checkout back would lose is one, for a forced undo too.
// list reads the worktrees
// as they are when it is called.
func Undo(mainRoot string, list func() (repo.Worktrees, error), listed []agents.Agent, branch string, now time.Time, force bool) ([]Restored, error) {
	// Before the listing, so that a run that goes on meanwhile is seen under the locks.
	all, err := ListSafety(mainRoot)
	if err != nil {
		return nil, err
	}
	worktrees, err := list()
	if err != nil {
		return nil, err
	}
	u := newUndo(mainRoot, nil, worktrees, now)
	u.list, u.branch, u.force = list, branch, force
	run, err := runToUndo(mainRoot, all, branch, u.plannedEpoch())
	if err != nil {
		return nil, err
	}
	u.run = run
	if err := u.refuseOlder(); err != nil {
		return nil, err
	}
	defer u.release()
	if err := u.lockCheckouts(listed, now, force); err != nil {
		return nil, err
	}
	if err := u.checkBranches(force); err != nil {
		return nil, err
	}
	if err := u.checkFiles(); err != nil {
		return nil, err
	}
	if err := u.startOwed(); err != nil {
		return nil, err
	}
	if err := WriteRun(mainRoot, u.forceEpoch, u.pins); err != nil {
		return nil, err
	}
	// Only now, with every branch of the run checked and the forced-undo
	// pins written, does anything change: aborting is a mutation, and doing
	// it earlier would let a refusal raised by a later branch leave an
	// already-discarded resolution behind.
	if err := u.abortHandovers(); err != nil {
		return u.stopped(run, err)
	}
	out, err := u.resetBranches()
	if err != nil {
		return out, err
	}
	for _, s := range u.gone {
		out = append(out, Restored{Branch: s.Branch, To: s.Tip, Ref: s.Ref, Gone: true})
	}
	derr := errors.Join(u.pinPutBack(run), u.disown(run))
	// A run of a stack held on one line leaves its markers and its record
	// when it stopped part way: undone, they describe nothing.
	if ferr := ForgetStack(mainRoot, run[0].Epoch); ferr != nil {
		derr = errors.Join(derr, fmt.Errorf("the run is undone, but the stack's markers or record are left: %w", ferr))
	}
	for _, s := range run {
		if ferr := ForgetOwedOfRun(mainRoot, s.Branch, s.Epoch); ferr != nil {
			derr = errors.Join(derr, fmt.Errorf("the run is undone, but what it left owed on %s could not be removed: %w", s.Branch, ferr))
		}
	}
	// The push a --no-push run left for later names tips that are gone now.
	if ferr := ForgetPushRecordOfRun(mainRoot, run[0].Epoch); ferr != nil {
		derr = errors.Join(derr, fmt.Errorf("the run is undone, but the record of the push left for later could not be removed: %w", ferr))
	}
	// Last, and only with the rest done: while the plan is there, the next undo takes
	// this run and not the pins of a forced one.
	if derr != nil {
		return out, u.keepsPlan(derr)
	}
	return out, u.clearHandovers()
}

// undo is one Undo under way: the run it puts back, and what each phase
// learns about its branches for the phases after it.
type undo struct {
	mainRoot string
	// branch is the one Undo was asked for, and run the run it puts back, without
	// gone: the branches deleted since (setGoneAside).
	branch    string
	run, gone []Safety
	force     bool
	// runs is every safety ref there is, read under the locks.
	runs     []Safety
	list     func() (repo.Worktrees, error)
	all      []repo.Worktree
	byBranch map[string]repo.Worktree
	// Each worktree's git dir, read once and reused.
	gitDirs map[string]string
	locks   []*Lock
	// The branches whose handed-over rebase is to be aborted, collected
	// by lockCheckouts and aborted only once every branch has passed every
	// check.
	aborting map[string]bool
	// Of those, the ones whose rebase carries commits a person made inside
	// it, and the HEAD the abort will discard: a forced undo pins it.
	insideHead map[string]string
	// Each checkout's sidecar, for the branch checks: a handover whose
	// rebase is gone may have been finished by hand, which is named as such
	// rather than as a branch that moved.
	states map[string]State
	// Where each branch is now, read once under the locks by checkBranches
	// and reused by the resets: nothing may move between the check and the
	// reset.
	tips map[string]string
	// What a forced undo will pin. Collected by checkBranches and written
	// only once every branch has passed: a refusal raised by a later branch
	// of the same run must not leave a stray safety ref behind, which would
	// make every later plain undo report "already at" and strand the run.
	pins       []Pin
	forceEpoch int64
	aborted    map[string]bool
	// The branches whose pinned tip this undo has actually discarded: reset
	// past it, or aborted a rebase that carried it. A failure past the pins
	// must leave a forced-undo pin for exactly these and no other. A pin left
	// for a branch that never moved would be the newest run touching it, with
	// its safety at the branch's own tip, so every later plain undo would say
	// "already at" and the run it was meant to supersede would be out of
	// reach.
	moved map[string]bool
	// moving is the layer moves of a --stack run that an interrupt left
	// under way, by branch; settling is those checked, under their locks,
	// to be at the new tip over the old tip's index and files, whose ref
	// the resets put back.
	moving   map[string]LayerMove
	settling map[string]bool
}

func newUndo(mainRoot string, run []Safety, worktrees []repo.Worktree, now time.Time) *undo {
	return &undo{mainRoot: mainRoot, run: run, all: worktrees, byBranch: checkouts(worktrees), gitDirs: map[string]string{},
		aborting: map[string]bool{}, insideHead: map[string]string{}, states: map[string]State{},
		tips: map[string]string{}, forceEpoch: now.UnixNano(), aborted: map[string]bool{}, moved: map[string]bool{},
		moving: map[string]LayerMove{}, settling: map[string]bool{}}
}

// checkouts is the worktree each branch is checked out in.
func checkouts(worktrees []repo.Worktree) map[string]repo.Worktree {
	by := map[string]repo.Worktree{}
	for _, wt := range worktrees {
		if wt.Branch != "" && !wt.Detached {
			by[wt.Branch] = wt
		}
	}
	return by
}

// relist reads the worktrees again, with the lock of every checkout the
// first listing showed held, and refuses a branch of the run that is no
// longer where that listing had it: a reset moves whatever its worktree has
// checked out, and a ref moved under a checkout leaves its files behind.
func (u *undo) relist() error {
	fresh, err := u.list()
	if err != nil {
		return err
	}
	now := checkouts(fresh)
	for _, s := range u.run {
		was, had := u.byBranch[s.Branch]
		is, has := now[s.Branch]
		switch {
		case had && !has:
			return fmt.Errorf("%s is no longer checked out in %s; nothing undone", s.Branch, was.Path)
		case had && !samePath(was.Path, is.Path):
			return fmt.Errorf("%s is checked out in %s now, not in %s; nothing undone", s.Branch, is.Path, was.Path)
		case !had && has:
			return fmt.Errorf("%s was checked out in %s meanwhile; nothing undone: run it again", s.Branch, is.Path)
		}
	}
	u.all, u.byBranch = fresh, now
	return nil
}

func (u *undo) gitDirOf(wt repo.Worktree) (string, error) {
	if dir, ok := u.gitDirs[wt.Path]; ok {
		return dir, nil
	}
	dir, err := GitDir(wt.Path)
	if err != nil {
		return "", err
	}
	u.gitDirs[wt.Path] = dir
	return dir, nil
}

func (u *undo) release() {
	for _, l := range u.locks {
		_ = l.Release()
	}
}

// lockCheckouts takes the lock of every checkout the run touched, reads the
// worktrees again, takes the deleted branches out of the run (setGoneAside), and
// checks each checkout under its lock: no busy session,
// no tracked changes, and no rebase but one the run handed over, which it
// marks for aborting.
func (u *undo) lockCheckouts(listed []agents.Agent, now time.Time, force bool) error {
	for _, s := range u.run {
		wt, ok := u.byBranch[s.Branch]
		if !ok {
			continue
		}
		gitDir, err := u.gitDirOf(wt)
		if err != nil {
			return err
		}
		// A handover left its lock behind; undo is one of the two commands
		// entitled to take that exact lock over. A sidecar that cannot be
		// read is a refusal: the lock it records cannot be recognised, and
		// the handover it marks cannot be trusted enough to abort.
		st, stateOK, err := ReadState(gitDir)
		if err != nil {
			return fmt.Errorf("%s: %w; nothing undone", s.Branch, err)
		}
		if !stateOK {
			st = State{}
		}
		lock, err := TakeOver(gitDir, now, st)
		if err != nil {
			return fmt.Errorf("%s: %w; nothing undone", s.Branch, err)
		}
		u.locks = append(u.locks, lock)
		// A run at work until now wrote on in its handover, or took it away.
		if st, stateOK, err = ReadState(gitDir); err != nil {
			return fmt.Errorf("%s: %w; nothing undone", s.Branch, err)
		}
		if stateOK {
			u.states[s.Branch] = st
		}
	}
	if err := u.relist(); err != nil {
		return err
	}
	// A run that ended while undo waited for its lock may have moved more.
	var err error
	if u.runs, err = ListSafety(u.mainRoot); err != nil {
		return err
	}
	run, err := runToUndo(u.mainRoot, u.runs, u.branch, u.states[u.branch].Epoch)
	if err != nil {
		return err
	}
	if !slices.Equal(run, u.run) {
		return fmt.Errorf("a run of %s went on meanwhile; nothing undone: run it again", u.branch)
	}
	if err := u.setGoneAside(); err != nil {
		return err
	}
	if err := u.refuseLater(); err != nil {
		return err
	}
	// A layer move a --stack run left under way, ref moved and files not,
	// is only recognised here; its ref is put back with the resets, once
	// every branch has passed every check under its lock.
	if err := u.readMoving(); err != nil {
		return err
	}
	for _, s := range u.run {
		wt, ok := u.byBranch[s.Branch]
		if !ok {
			continue
		}
		gitDir, err := u.gitDirOf(wt)
		if err != nil {
			return err
		}
		st, stateOK := u.states[s.Branch]
		// The busy session first, from the listing alone: a worktree refused
		// for it is not read at all, so an interrupt during the reads below
		// cannot land on one that was already refused.
		if sessions := agents.SessionsAt(listed, wt.Path); len(sessions.Busy()) > 0 {
			return fmt.Errorf("%s: an agent session is busy in it: %s; nothing undone", s.Branch, sessions.Label(agentLabel))
		}
		// Read under the lock, so what the abort and the reset later trust
		// is what is there. The sidecar read above is the handover marker
		// this loop goes by; the lock is what keeps it true.
		stand := RecheckGit(wt.Path, gitDir)
		if stand.Err != nil {
			return stand.Err
		}
		if stand.Rebasing {
			if err := u.checkHandover(s, wt, st, stateOK, force); err != nil {
				return err
			}
			continue
		}
		if m, ok := u.moving[s.Branch]; ok {
			settle, err := u.checkMoving(m, wt)
			if err != nil {
				return err
			}
			if settle {
				u.settling[s.Branch] = true
				continue
			}
		}
		if stand.Dirty {
			return fmt.Errorf("%s has tracked changes%s; nothing undone", s.Branch, LeftByStep(u.mainRoot, s.Branch, u.workOf(s), u.states[s.Branch]))
		}
	}
	return nil
}

// asked is what a person calls the worktree undo was asked for.
func (u *undo) asked() string {
	return cmp.Or(u.states[u.branch].Work, u.branch)
}

// goesOn is err, which stopped the undo at s, with the command that finishes it once
// err is solved. Only a plan ties the branch undo was asked for to this run: without
// one a forced undo may have pinned it already, and s, which it did not, has the run
// as its newest.
func (u *undo) goesOn(s Safety, err error) error {
	work := u.asked()
	if _, planned := u.states[u.branch]; !planned {
		if _, ok := u.byBranch[s.Branch]; ok {
			work = u.workOf(s)
		}
	}
	verb := "undo"
	if u.force {
		verb = "undo --force"
	}
	return fmt.Errorf("%w; with that solved, %s goes on", err, workCommand(verb, work))
}

// refuseLater refuses the undo where a branch of the run has a later one, and says how
// to end this run without undo.
func (u *undo) refuseLater() error {
	for _, s := range u.run {
		later, ok, err := laterRun(u.mainRoot, u.runs, s)
		if err != nil {
			return err
		}
		if !ok {
			continue
		}
		way := ""
		for _, o := range u.run {
			if u.states[o.Branch].Epoch != s.Epoch {
				continue
			}
			plan, err := u.planWay(o)
			if err != nil {
				return err
			}
			way += plan + "; "
		}
		if way == "" {
			// A run of a stack that was killed, or whose plan is gone, still holds up
			// the next one by its record.
			record, err := u.stackRecordLeft(s.Epoch)
			if err != nil {
				return err
			}
			if record != "" {
				way = "to drop the record it left: rm " + record + "; "
			}
		}
		return fmt.Errorf("%s has a later run (%d), and undo takes back no run from under a later one; nothing undone: %sthe old tips of this run stay: git for-each-ref %s lists them; to put a branch back at its own, without the commits it got since: git reset --keep <ref> in its worktree, with no rebase in progress",
			s.Branch, later.Epoch, way, ShellArg(fmt.Sprintf("%s**/%d", SafetyPrefix, s.Epoch)))
	}
	return nil
}

// planWay is the way out for the plan in the checkout of s's branch without undo: the
// command that finishes its run where one does, and those that give it up.
func (u *undo) planWay(s Safety) (string, error) {
	wt, st := u.byBranch[s.Branch], u.states[s.Branch]
	gitDir, err := u.gitDirOf(wt)
	if err != nil {
		return "", err
	}
	rebasing, err := RebaseInProgress(wt.Path)
	if err != nil {
		return "", err
	}
	record, err := u.stackRecordLeft(st.Epoch)
	if err != nil {
		return "", err
	}
	work := u.workOf(s)
	resume := workCommand("resume", work) + " finishes the run stopped in " + work
	drop := strings.TrimSpace("rm " + ShellArg(StatePath(gitDir)) + " " + ShellArg(PlanPath(gitDir)) + " " + record)
	ownRebase := rebasing && VerifyLeft(wt.Path, st) == nil
	switch {
	case rebasing && !ownRebase:
		return fmt.Sprintf("the rebase in %s is not the one the run stopped in: finish or abort it yourself, then drop the plan left there: %s", work, drop), nil
	case rebasing:
		return fmt.Sprintf("with its conflicts resolved, %s; to give that up, which throws away what you changed or committed there since it stopped, and ignored files in the way: git -C %s rebase --abort && %s", resume, ShellArg(wt.Path), drop), nil
	case st.Settle != nil:
		// Not when it was stopped inside the move of a layer.
		return fmt.Sprintf("%s; where that refuses, drop what it wrote down, which moves no branch: %s", resume, drop), nil
	case VerifyHandedOver(wt.Path, work, st) == nil:
		return resume, nil
	default:
		return fmt.Sprintf("to drop the plan left in %s: %s", work, drop), nil
	}
}

// stackRecordLeft is the record of the run of epoch as a command takes it, "" when it
// left none.
func (u *undo) stackRecordLeft(epoch int64) (string, error) {
	path, err := stackRecordPath(u.mainRoot, epoch)
	if err != nil {
		return "", err
	}
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		return "", nil
	} else if err != nil {
		return "", err
	}
	return ShellArg(path), nil
}

// keepsPlan is err, which left something of an undone run behind, with the command that
// clears it once err is solved. Without a plan no command is sure to take this run again.
func (u *undo) keepsPlan(err error) error {
	for _, s := range u.run {
		if u.states[s.Branch].Epoch == s.Epoch {
			return fmt.Errorf("%w; the plan stays until that is solved: then %s clears both", err, UndoCommand(u.workOf(s)))
		}
	}
	return err
}

// workOf is what a person calls the worktree of s's branch.
func (u *undo) workOf(s Safety) string {
	return cmp.Or(u.states[s.Branch].Work, s.Branch)
}

// checkHandover checks a checkout found mid-rebase: only a rebase the run
// handed over may be aborted, and only a forced undo aborts one that
// carries a person's commits, pinning them. It marks the branch for
// aborting.
func (u *undo) checkHandover(s Safety, wt repo.Worktree, st State, stateOK, force bool) error {
	// The sidecar lockCheckouts read is the handover marker; a rebase
	// without one is somebody's own.
	if !stateOK {
		return fmt.Errorf("%s is mid-rebase; nothing undone", s.Branch)
	}
	if st.Epoch != s.Epoch {
		way, err := u.planWay(s)
		if err != nil {
			return err
		}
		return fmt.Errorf("%s waits in the rebase of another run (%d); nothing undone: %s", s.Branch, st.Epoch, way)
	}
	// A sidecar beside a rebase does not make the rebase the run's:
	// a person may have aborted the run's and started their own,
	// from a commit of theirs, leaving the sidecar behind. Aborting
	// that would discard the commit, and no pin covers it (the
	// branch ref never moved), so force does not lift this refusal.
	foreign := Way{Work: cmp.Or(st.Work, s.Branch), Path: wt.Path, Plan: true, Rebasing: true, Foreign: true}
	if err := VerifyLeft(wt.Path, st); err != nil {
		return fmt.Errorf("%s: %w; %s; nothing undone", s.Branch, err, WayOut(foreign))
	}
	// The run's own rebase may still carry a person's commits: the
	// stop's resolution committed by hand, or a pick their own
	// rebase --continue made before stopping again. The abort would
	// discard them and nothing but a reflog would name them, so a
	// plain undo refuses and a forced one pins the HEAD it discards.
	in, err := CommittedInside(wt.Path, st)
	if err != nil {
		foreign.Inside = 1 // commits it cannot name, which an abort loses
		return fmt.Errorf("%s: %w; %s; nothing undone", s.Branch, err, WayOut(foreign))
	}
	if keep, err := editKept(wt.Path, st, in); err != nil {
		return fmt.Errorf("%s: %w; nothing undone", s.Branch, err)
	} else if keep {
		// What the person made of the commit --edit stopped at, and
		// every pick replayed onto it since: the abort would discard
		// them, so the undo keeps them under a safety ref, forced or not.
		u.insideHead[s.Branch] = in.Head
		u.aborting[s.Branch] = true
		return nil
	}
	if len(in.Commits) > 0 {
		if !force {
			return insideRefusal(cmp.Or(st.Work, s.Branch), in.Commits)
		}
		u.insideHead[s.Branch] = in.Head
	}
	// A rebase this tool left: aborting it is what undo is for, and
	// its staged conflicts are not dirt. The abort happens later,
	// once every branch has passed every check.
	u.aborting[s.Branch] = true
	return nil
}

// setGoneAside moves the branches deleted since the run from run to gone. It comes
// before the check for a later run: with nothing to put back, one is not in the way of
// a deleted branch. A ref that is broken is not a deleted one, and stays for checkBranches.
func (u *undo) setGoneAside() error {
	var there []Safety
	for _, s := range u.run {
		_, ok, err := git.Resolve(u.mainRoot, "refs/heads/"+s.Branch)
		if err != nil && !errors.Is(err, git.ErrBrokenRef) {
			return err
		}
		if err != nil || ok {
			there = append(there, s)
			continue
		}
		r := Restored{Branch: s.Branch, Ref: s.Ref}
		if wt, checkedOut := u.byBranch[s.Branch]; checkedOut {
			return fmt.Errorf("%s is deleted, but still checked out in %s: %s brings it back; nothing undone", s.Branch, wt.Path, r.BringBack())
		}
		u.gone = append(u.gone, s)
	}
	u.run = there
	return nil
}

// checkBranches reads where each branch of the run is now and checks it
// against where the run left it, collecting the pins a forced undo writes.
func (u *undo) checkBranches(force bool) error {
	for _, s := range u.run {
		tip, err := git.Tip(u.mainRoot, "refs/heads/"+s.Branch)
		if err != nil {
			return err
		}
		u.tips[s.Branch] = tip
		want, err := leftAt(u.mainRoot, s)
		unreadable := errors.Is(err, git.ErrBrokenRef)
		if err != nil && !unreadable {
			return err
		}
		if tip == s.Tip || tip == want {
			// Where the run found it or where the run left it: nothing of
			// the branch's own to discard — unless the abort will discard a
			// person's commits inside the rebase. The forced undo then pins
			// that HEAD as what it discards and s.Tip as where it leaves the
			// branch, exactly as for a moved branch, so a plain undo of the
			// forced undo puts those commits back. The branch ref is at the
			// old tip under a rebase the run started from there, and at the
			// remote's commit under one it fast-forwarded first: the pin is
			// the same for both.
			if h := u.insideHead[s.Branch]; h != "" {
				u.pins = append(u.pins, Pin{Branch: s.Branch, Safety: h, Result: s.Tip})
			}
			continue
		}
		own, committing, oerr := stoppedAtOwnTip(u.mainRoot, s, u.states[s.Branch].handedOwed(s.Epoch), want, tip)
		if own {
			continue
		}
		// Past a broken ref a forced undo goes on with want "": it keeps the
		// tip it discards, whoever made it.
		if unreadable && !force {
			return u.unreadableRefusal(s, err)
		}
		if oerr != nil && !force {
			return fmt.Errorf("%s: what that run left owed could not be read, so its tip cannot be told from a commit of yours: %w; nothing undone", s.Branch, oerr)
		}
		if u.noPlanFinished(s) {
			// The run's own rebase, finished by hand, and with no plan resume
			// cannot finish it. Its count cannot prove that nobody committed
			// inside it (a folded fixup makes room for a commit), so the tip
			// it discards is kept, as a forced undo keeps it.
			u.pins = append(u.pins, Pin{Branch: s.Branch, Safety: tip, Result: s.Tip})
			continue
		}
		if !force {
			return u.movedRefusal(s, want, tip, committing)
		}
		// A branch moved by hand whose rebase also carries a person's
		// commits is two things to keep, and a forced undo pins one.
		if u.insideHead[s.Branch] != "" {
			yours := WayOut(Way{Work: cmp.Or(u.states[s.Branch].Work, s.Branch), Path: u.byBranch[s.Branch].Path, Plan: true, Rebasing: true, Foreign: true, Moved: true, Inside: 1})
			return fmt.Errorf("%s has moved since that run and carries commits made inside its handed-over rebase; one safety ref cannot keep both, so %s; nothing undone", s.Branch, yours)
		}
		// The forced undo is itself a run: it moves the branch from tip to
		// s.Tip, so those are its safety and its result. Pinning the result
		// too is what lets a plain undo of the forced undo see the branch
		// where it was left and put the discarded commits back.
		u.pins = append(u.pins, Pin{Branch: s.Branch, Safety: tip, Result: s.Tip})
	}
	return nil
}

// checkFiles refuses the undo when putting back any checkout of the run would
// lose a file git does not track there.
func (u *undo) checkFiles() error {
	for _, s := range u.run {
		wt, ok := u.byBranch[s.Branch]
		if !ok || u.settling[s.Branch] {
			continue
		}
		var to []string
		if u.aborting[s.Branch] {
			to = append(to, u.states[s.Branch].OldTip)
		}
		if u.aborting[s.Branch] || u.tips[s.Branch] != s.Tip {
			to = append(to, s.Tip)
		}
		if err := AskInTheWay(wt.Path, to...); err != nil {
			return fmt.Errorf("%s: %w; nothing undone", s.Branch, err)
		}
	}
	return nil
}

// UndoWouldTake runs undo's own checks of the handover st in the worktree at
// wtPath, changing nothing: force is whether it takes the run only with
// --force, and err why it takes it neither way.
func UndoWouldTake(mainRoot string, worktrees []repo.Worktree, wtPath string, st State) (force bool, err error) {
	all, err := ListSafety(mainRoot)
	if err != nil {
		return false, err
	}
	run, err := runToUndo(mainRoot, all, st.Branch, st.Epoch)
	if err != nil {
		return false, err
	}
	gitDir, err := GitDir(wtPath)
	if err != nil {
		return false, err
	}
	stand := RecheckGit(wtPath, gitDir)
	if stand.Err != nil {
		return false, stand.Err
	}
	if !stand.Rebasing && stand.Dirty {
		return false, fmt.Errorf("%s has tracked changes", st.Branch)
	}
	// The line's own last: its rebase may have left it detached.
	wt := repo.Worktree{Path: wtPath, Branch: st.Branch}
	worktrees = append(slices.Clone(worktrees), wt)
	others := newUndo(mainRoot, run, worktrees, time.Time{})
	for _, s := range run {
		other, ok := others.byBranch[s.Branch]
		if !ok || s.Branch == st.Branch {
			continue
		}
		dir, err := GitDir(other.Path)
		if err != nil {
			return false, err
		}
		switch at := RecheckGit(other.Path, dir); {
		case at.Err != nil:
			return false, at.Err
		case at.Rebasing:
			return false, fmt.Errorf("%s is mid-rebase", s.Branch)
		case at.Dirty:
			return false, fmt.Errorf("%s has tracked changes", s.Branch)
		}
	}
	for _, force = range []bool{false, true} {
		u := newUndo(mainRoot, run, worktrees, time.Time{})
		u.branch, u.runs = st.Branch, all
		u.states[st.Branch] = st
		if stand.Rebasing {
			i := slices.IndexFunc(run, func(s Safety) bool { return s.Branch == st.Branch })
			if err = u.checkHandover(run[i], wt, st, true, force); err != nil {
				continue
			}
		}
		if err = u.setGoneAside(); err != nil {
			return false, err
		}
		if err = u.checkBranches(force); err == nil {
			return force, u.checkFiles()
		}
	}
	return false, err
}

// leftAt is where the run of s left its branch: at the run's own result, or,
// when it never finished for this branch, at the commit it fast-forwarded the
// branch to, or where it found it.
func leftAt(mainRoot string, s Safety) (string, error) {
	if tip, ok, err := ResultTip(mainRoot, s.Branch, s.Epoch); err != nil || ok {
		return tip, err
	}
	if tip, ok, err := ForwardTip(mainRoot, s.Branch, s.Epoch); err != nil || ok {
		return tip, err
	}
	return s.Tip, nil
}

// movedRefusal is a plain undo's answer to a branch that is neither where
// the run found it nor where the run left it. committing is the step whose
// commit the run had written down, when another is there in its place.
func (u *undo) movedRefusal(s Safety, want, tip, committing string) error {
	// A handed-over rebase somebody finished with git alone leaves
	// the branch rebased and the handover behind: the run's own
	// rebase, which resume runs the rest of, not a branch that
	// moved. Read-only, and only where a handover has no rebase.
	st, stateOK := u.states[s.Branch]
	if o := st.handedOwed(s.Epoch); o != nil {
		want = o.Tip
	} else if stateOK && !u.aborting[s.Branch] {
		wt := u.byBranch[s.Branch]
		if st.Settle != nil || VerifyHandedOver(wt.Path, cmp.Or(st.Work, s.Branch), st) == nil {
			return fmt.Errorf("%s: %s; nothing undone", s.Branch, WayOut(Way{Work: cmp.Or(st.Work, s.Branch), Path: wt.Path, Plan: true, Finished: true}))
		}
	}
	// Also what a rebase finished by hand with a commit made inside
	// it comes to: the count refuses it as the run's, so the way out
	// is the forced undo, and the refusal has to say so.
	moved := WayOut(Way{Work: u.asked(), Plan: stateOK, Moved: true})
	if committing != "" {
		return fmt.Errorf("%s: the run was stopped while it committed the output of %s, and the commit there is not the one it wrote down: a hook changed it, or it is yours; undo would discard it: %s",
			s.Branch, committing, moved)
	}
	return fmt.Errorf("%s has moved since that run (%s commits ahead of it); undo would discard them: %s", s.Branch, aheadCount(u.mainRoot, want, tip), moved)
}

// unreadableRefusal is a plain undo's answer to a branch the run moved, when
// the ref that says where the run left it is broken.
func (u *undo) unreadableRefusal(s Safety, broken error) error {
	way := WayOut(Way{Work: u.asked(), Unreadable: true})
	return fmt.Errorf("where that run left %s cannot be told: %w; nothing undone: %s", s.Branch, broken, way)
}

// abortHandovers aborts every handed-over rebase lockCheckouts marked.
//
// The aborts are a pass of their own, before any branch is reset. A leaf
// handed over onto a parent the run rebased must never be left mid-rebase
// onto a parent that has already been put back, so if an abort fails the
// undo stops there, with nothing reset, and reports the aborts that did
// happen.
func (u *undo) abortHandovers() error {
	for _, s := range u.run {
		if !u.aborting[s.Branch] {
			continue
		}
		wt := u.byBranch[s.Branch]
		if err := abortRebase(wt); err != nil {
			return u.goesOn(s, err)
		}
		u.aborted[s.Branch] = true
		// The abort resets the branch to the tip the rebase started from.
		// That discards what the pin keeps in two cases: the commits made
		// inside the rebase, and a branch ref moved by hand meanwhile, which
		// the abort puts back before any reset would have.
		if u.insideHead[s.Branch] != "" || u.tips[s.Branch] != s.Tip {
			u.moved[s.Branch] = true
		}
	}
	return nil
}

// clearHandovers removes the handover of every checkout of the run, also one whose
// rebase somebody finished or aborted by hand. It comes after the resets: an undo
// that stops before then leaves the handovers for the next one.
func (u *undo) clearHandovers() error {
	var errs error
	for _, s := range u.run {
		wt, ok := u.byBranch[s.Branch]
		if st, planned := u.states[s.Branch]; !ok || planned && st.Epoch != s.Epoch {
			continue
		}
		gitDir, err := u.gitDirOf(wt)
		if err == nil {
			err = RemovePlan(gitDir)
		}
		if err != nil {
			errs = errors.Join(errs, fmt.Errorf("%s is back, but its handover was not removed: %w; with that solved, %s removes it", s.Branch, err, UndoCommand(u.workOf(s))))
		}
	}
	return errs
}

// resetBranches puts every branch of the run back at its safety tip. A
// failure here returns the rows already put back, and every abort among the
// branches not reached yet, so a partial restore is visible.
func (u *undo) resetBranches() ([]Restored, error) {
	pinned := map[string]Pin{}
	for _, p := range u.pins {
		pinned[p.Branch] = p
	}
	var out []Restored
	for i, s := range u.run {
		from := u.tips[s.Branch]
		r := Restored{Branch: s.Branch, From: from, To: s.Tip, Ref: s.Ref, Aborted: u.aborted[s.Branch]}
		if p, ok := pinned[s.Branch]; ok {
			r.Kept, r.KeptTip = SafetyRef(s.Branch, u.forceEpoch), p.Safety
		}
		if wt, ok := u.byBranch[s.Branch]; ok {
			r.Path = wt.Path
			if from != s.Tip && u.settling[s.Branch] {
				// The worktree's index and files are the old tip's already:
				// only the ref goes back, guarded by the tip it moved to.
				if _, err := gitEnv(u.mainRoot, nil, nil, "update-ref", "-m", "wt sync undo", "refs/heads/"+s.Branch, s.Tip, from); err != nil {
					rows, err := u.stopped(u.run[i:], u.goesOn(s, err))
					return append(out, rows...), err
				}
				u.moved[s.Branch] = true
			} else if from != s.Tip {
				if err := resetKeeping(wt.Path, s.Tip); err != nil {
					rows, err := u.stopped(u.run[i:], u.goesOn(s, err))
					return append(out, rows...), err
				}
				u.moved[s.Branch] = true
			}
		} else if from != s.Tip {
			if _, err := gitEnv(u.mainRoot, nil, nil, "update-ref", "refs/heads/"+s.Branch, s.Tip, from); err != nil {
				rows, err := u.stopped(u.run[i:], u.goesOn(s, err))
				return append(out, rows...), err
			}
			u.moved[s.Branch] = true
		}
		out = append(out, r)
	}
	return out, nil
}

// disown takes back what the run fast-forwarded each branch to, the deleted ones
// too, once every branch is back: it was the remote's and is no longer anything the
// branch had. Past the resets a failure here undoes nothing, so it is reported with
// the rows, not instead.
func (u *undo) disown(run []Safety) error {
	var derr error
	for _, s := range run {
		if err := Disown(u.mainRoot, s.Branch, s.Epoch); err != nil {
			derr = errors.Join(derr, fmt.Errorf("the run is undone, but the commit it fast-forwarded %s to still reads as one the branch had: %w", s.Branch, err))
		}
	}
	return derr
}

// refuseOlder refuses the undo of a run beside what an older wt left of its
// branches. It comes before any lock is taken: a refusal under one would drop the
// lock a handover kept.
func (u *undo) refuseOlder() error {
	var older *OlderError
	if _, _, err := ReadStackRecord(u.mainRoot, u.run[0].Epoch); errors.As(err, &older) {
		return fmt.Errorf("%w; nothing undone", err)
	}
	for _, s := range u.run {
		if _, err := ReadOwed(u.mainRoot, s.Branch); errors.As(err, &older) {
			bringBack, possible, uerr := beforeOlderUndo(u.mainRoot, s.Epoch)
			if uerr != nil || !possible {
				return fmt.Errorf("%s: %w; nothing undone", s.Branch, errors.Join(err, uerr))
			}
			return fmt.Errorf("%s: %w; %sundo this run with that wt too; nothing undone", s.Branch, err, bringBack)
		}
	}
	if err := refuseOlderPushOf(u.mainRoot, u.run[0].Epoch, u.branch); err != nil {
		return fmt.Errorf("%w; nothing undone", err)
	}
	return nil
}

// startOwed is startOwedUndo for every branch of the run.
func (u *undo) startOwed() error {
	for _, s := range u.run {
		var forced int64
		if slices.ContainsFunc(u.pins, func(p Pin) bool { return p.Branch == s.Branch }) {
			forced = u.forceEpoch
		}
		if err := startOwedUndo(u.mainRoot, s, u.tips[s.Branch], forced); err != nil {
			var unread *OwedUnread
			then := ""
			if errors.As(err, &unread) {
				then = "move that file away and run this again; "
			}
			return fmt.Errorf("%s: what it owes could not be read or kept: %w; %snothing undone", s.Branch, err, then)
		}
	}
	return nil
}

// pinPutBack is pinPutBack for every branch of the run, also a deleted one, which a
// person may bring back.
func (u *undo) pinPutBack(run []Safety) error {
	var perr error
	for _, s := range run {
		if err := pinPutBack(u.mainRoot, s); err != nil {
			perr = errors.Join(perr, fmt.Errorf("the run is undone, but the old tip of %s could not be written down as its result: %w", s.Branch, err))
		}
	}
	return perr
}

// stopped is what an undo that failed after its pins were written returns:
// the rows of the branches among run it aborted, and err, joined with any
// forced-undo pin it could not drop for a branch it did not move.
func (u *undo) stopped(run []Safety, err error) ([]Restored, error) {
	return abortedRows(u.mainRoot, run, u.byBranch, u.tips, u.aborted), u.dropUnmovedPins(err)
}

// dropUnmovedPins deletes the forced-undo pin of every branch this undo has
// not moved, so the run it was meant to supersede stays in reach.
func (u *undo) dropUnmovedPins(err error) error {
	for _, p := range u.pins {
		if u.moved[p.Branch] {
			continue
		}
		s := Safety{Branch: p.Branch, Epoch: u.forceEpoch, Ref: SafetyRef(p.Branch, u.forceEpoch), Tip: p.Safety}
		if derr := DeleteSafety(u.mainRoot, s); derr != nil {
			err = errors.Join(err, fmt.Errorf("%s: the forced undo's safety ref %s could not be removed: %w", p.Branch, s.Ref, derr))
		}
	}
	return err
}

// insideRefusal is the plain undo's answer to commits made inside a
// handed-over rebase: the commits, named, and both ways of keeping them.
func insideRefusal(work string, inside []Commit) error {
	first := fmt.Sprintf("%s %q", git.ShortID(inside[0].SHA, 7), inside[0].Subject)
	what, them := fmt.Sprintf("1 commit made inside the handed-over rebase (%s)", first), "it"
	if len(inside) > 1 {
		what, them = fmt.Sprintf("%d commits made inside the handed-over rebase (first: %s)", len(inside), first), "them"
	}
	return fmt.Errorf("%s has %s; undo would discard %s: %s", work, what, them, WayOut(Way{Work: work, Plan: true, Rebasing: true, Inside: len(inside)}))
}

// abortRebase aborts the rebase in wt and checks the abort took.
func abortRebase(wt repo.Worktree) error {
	if _, err := gitEnv(wt.Path, rebaseEnv, nil, "rebase", "--abort"); err != nil {
		return fmt.Errorf("%s: rebase --abort: %w", wt.Branch, err)
	}
	if busy, err := RebaseInProgress(wt.Path); err != nil {
		return err
	} else if busy {
		return fmt.Errorf("%s is still mid-rebase after the abort", wt.Branch)
	}
	releaseFoldEnd(wt.Path)
	return nil
}

// abortedRows reports the branches of run that were aborted when a failure
// stopped the undo before their row was written. None of them has been
// reset. A handover the run never moved is fully put back by its abort; one
// a forced undo also had to rewind is reported from where it is now, as not
// rewound, rather than as a rewind that never happened.
func abortedRows(mainRoot string, run []Safety, byBranch map[string]repo.Worktree, tips map[string]string, aborted map[string]bool) []Restored {
	var rows []Restored
	for _, s := range run {
		if !aborted[s.Branch] {
			continue
		}
		r := Restored{Branch: s.Branch, From: tips[s.Branch], To: s.Tip, Ref: s.Ref, Path: byBranch[s.Branch].Path, Aborted: true}
		if r.From != s.Tip {
			// The abort itself moves the branch to where the rebase began,
			// which is the old tip only if nobody restarted it from elsewhere.
			cur, err := git.Tip(mainRoot, "refs/heads/"+s.Branch)
			if err != nil || cur != s.Tip {
				r.NotRewound = true
				if err == nil {
					r.From = cur
				}
			}
		}
		rows = append(rows, r)
	}
	return rows
}

// aheadCount is how many commits tip carries beyond base, as text, so a
// refusal can say what it would have discarded. A count git cannot produce
// is reported as unknown rather than guessed at.
func aheadCount(mainRoot, base, tip string) string {
	out, err := gitEnv(mainRoot, nil, nil, "rev-list", "--count", base+".."+tip)
	if err != nil || out == "" {
		return "unknown"
	}
	return out
}

// laterRun is a run of s's branch after s, which an undo of s would take back unasked.
// Only one that ended at the very tip s found is not in the way: so do the pins of a
// forced undo of s's run, which the next undo passes to finish one that stopped part
// way. One without a result may still be at work, or wait at a conflict.
func laterRun(mainRoot string, all []Safety, s Safety) (later Safety, ok bool, err error) {
	for _, other := range all { // newest first
		if other.Branch != s.Branch || other.Epoch <= s.Epoch {
			continue
		}
		left, there, err := ResultTip(mainRoot, other.Branch, other.Epoch)
		broken := errors.Is(err, git.ErrBrokenRef)
		if err != nil && !broken {
			return Safety{}, false, err
		}
		if broken || !there || left != s.Tip {
			return other, true, nil
		}
	}
	return Safety{}, false, nil
}

// plannedEpoch is the run whose plan is in the checkout of the branch undo was asked
// for, 0 for none. One that cannot be read is refused once the checkout is locked.
func (u *undo) plannedEpoch() int64 {
	wt, ok := u.byBranch[u.branch]
	if !ok {
		return 0
	}
	gitDir, err := u.gitDirOf(wt)
	if err != nil {
		return 0
	}
	st, _, err := ReadState(gitDir)
	if err != nil {
		return 0
	}
	return st.Epoch
}

// runToUndo is the run an undo of branch takes back: its newest, or the run planned
// (plannedEpoch) when no other than forced undos of that came after it. Its plan still
// there means they stopped part way, and this undo finishes them. all is every safety
// ref there is, newest first.
func runToUndo(mainRoot string, all []Safety, branch string, planned int64) ([]Safety, error) {
	newest := slices.IndexFunc(all, func(s Safety) bool { return s.Branch == branch })
	if newest < 0 {
		return nil, fmt.Errorf("no run to undo for %s", branch)
	}
	i := slices.IndexFunc(all, func(s Safety) bool { return s.Branch == branch && s.Epoch == planned })
	if i > newest {
		if _, inTheWay, err := laterRun(mainRoot, all, all[i]); err != nil {
			return nil, err
		} else if !inTheWay {
			return runOf(all, planned), nil
		}
	}
	return runOf(all, all[newest].Epoch), nil
}

// runOf is the safety refs of the run of epoch.
func runOf(all []Safety, epoch int64) (run []Safety) {
	for _, s := range all {
		if s.Epoch == epoch {
			run = append(run, s)
		}
	}
	return run
}

// UndoBranches is every branch of the run Undo would take back for branch, deleted
// ones included. A caller names what it is about to touch, and asks, before Undo
// takes a single lock.
func UndoBranches(mainRoot string, worktrees []repo.Worktree, branch string) ([]string, error) {
	all, err := ListSafety(mainRoot)
	if err != nil {
		return nil, err
	}
	u := newUndo(mainRoot, nil, worktrees, time.Time{})
	u.branch = branch
	run, err := runToUndo(mainRoot, all, branch, u.plannedEpoch())
	if err != nil {
		return nil, err
	}
	branches := make([]string, len(run))
	for i, s := range run {
		branches[i] = s.Branch
	}
	return branches, nil
}

// readMoving reads, from the run's record, the layer moves an interrupt
// left under way in a worktree. It changes nothing.
func (u *undo) readMoving() error {
	rec, ok, err := ReadStackRecord(u.mainRoot, u.run[0].Epoch)
	if err != nil || !ok {
		return err
	}
	for _, m := range rec.Moves {
		if m.Result == MoveMoving && m.How == MoveByWorktree && m.Path != "" {
			u.moving[m.Branch] = m
		}
	}
	return nil
}

// checkMoving checks, under the lock of wt, the worktree the branch of an
// interrupted move m is checked out in now: it must be the one the record
// names and only that one, on the branch, which is at its new tip or back
// at its old one, with the index and files of exactly one of the two. settle
// is a ref to put back over the old tip's files; false with no error is a
// branch already at its old tip, or one whose files followed it to its new
// tip, which undo's own checks take from here. Anything else refuses the undo,
// changing nothing and keeping the pins.
func (u *undo) checkMoving(m LayerMove, wt repo.Worktree) (settle bool, err error) {
	refuse := func(why string) (bool, error) {
		return false, fmt.Errorf("%s: its move was interrupted, and %s; nothing undone, and its pins are kept", m.Branch, why)
	}
	use, inUse := repo.Worktrees(u.all).Users()[m.Branch]
	switch {
	case !inUse:
		return refuse("it is not checked out in " + m.Path + ", where the record says")
	case use.By != "":
		return refuse("a " + use.By + " in " + use.Path + " holds it")
	case !samePath(use.Path, m.Path) || !samePath(wt.Path, m.Path):
		return refuse("it is checked out in " + use.Path + ", not in " + m.Path + " where the record says: look at " + use.Path)
	}
	if _, on := repo.OnBranch(m.Path, m.Branch); !on {
		return refuse(m.Path + " is not on it")
	}
	tip, err := git.Tip(u.mainRoot, "refs/heads/"+m.Branch)
	if err != nil {
		return false, err
	}
	switch {
	case tip == m.Old:
		return false, nil
	case tip != m.New:
		return refuse(fmt.Sprintf("it is at %s, neither its old nor its new tip", git.ShortID(tip, 7)))
	}
	at := indexAt(m.Path, m.Old, m.New)
	if at == "" {
		return refuse("the index in " + m.Path + " is neither its old nor its new tip's: look at " + m.Path)
	}
	if _, _, err := gitEnvAllow(m.Path, nil, nil, 0, "diff", "--quiet"); err != nil {
		return refuse("files in " + m.Path + " are changed: look at " + m.Path)
	}
	// Index and files at the new tip: the move was cut after its files
	// followed, and undo puts it back as it does a finished move.
	return at == m.Old, nil
}

// samePath compares two worktree paths with their symlinks resolved.
func samePath(a, b string) bool {
	if ra, err := filepath.EvalSymlinks(a); err == nil {
		a = ra
	}
	if rb, err := filepath.EvalSymlinks(b); err == nil {
		b = rb
	}
	return a == b
}

// noPlanFinished is a --stack run's line handed over and finished by hand
// with git, whose record has no plan of its layers: resume refuses it, so
// undo is its way back. The rebase is proved to be the run's own, as resume
// would prove it.
func (u *undo) noPlanFinished(s Safety) bool {
	rec, ok, err := ReadStackRecord(u.mainRoot, s.Epoch)
	if err != nil || !ok || rec.Branch != s.Branch || len(rec.Plans) > 0 {
		return false
	}
	st, stateOK := u.states[s.Branch]
	wt, wtOK := u.byBranch[s.Branch]
	if !stateOK || !wtOK || u.aborting[s.Branch] {
		return false
	}
	return VerifyHandedOver(wt.Path, cmp.Or(st.Work, s.Branch), st) == nil
}

// editKept says whether an undo of the handover st, of a --stack --edit run,
// keeps the rebase's HEAD: at the edit stop, whatever was committed there is
// the edit's own; past it, once the run went on from a commit that is not
// the old one, every stop's HEAD carries that amend. A commit made by hand
// inside a later stop is not the edit's, and is refused as any other is.
func editKept(wtPath string, st State, in Inside) (bool, error) {
	if st.Edit == nil {
		return false, nil
	}
	if st.AtEdit {
		return in.Head != st.Head, nil
	}
	if len(in.Commits) > 0 || st.Edit.Amended == "" || st.Edit.Amended == st.Edit.Commit {
		return false, nil
	}
	ofOldLine, err := isAncestor(wtPath, in.Head, st.OldTip)
	return err == nil && !ofOldLine, err
}
