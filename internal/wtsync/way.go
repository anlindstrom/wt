package wtsync

import (
	"cmp"
	"fmt"
)

// Way is where a sync verb left a worktree, as far as what gets a person out
// of it is concerned. WayOut turns it into the one sentence every verb
// prints for that state, so the wording lives in one table and no caller
// composes a remedy of its own: a caller says what it found, then prints
// WayOut for what to do about it.
type Way struct {
	Work string // what a person calls it; "" prints the verbs bare
	Path string // for the git -C form; "" leaves the abort unqualified
	// Plan is a handover (sidecar) in the git dir; Rebasing a rebase in
	// progress. Both: the run's stop is still waiting. Plan alone: the
	// rebase was finished or aborted by hand, which Finished and Aborted
	// tell apart. Rebasing alone: a rebase with no handover, which only git
	// puts back.
	Plan     bool
	Rebasing bool
	OwesAdd  bool // paths a person has to git add before resume will continue
	Moved    bool // the branch carries commits the run did not make: undo needs --force
	// Settling: the rebase of a --stack run is done and its handover says what
	// is left. Resume settles the layers, and leaves the steps owed.
	Settling bool
	// AtWork: the process of a Settling run may still be running.
	AtWork   bool
	Finished bool   // no rebase in progress and VerifyFinished passed: resume runs what is left
	Aborted  bool   // no rebase in progress and the branch is back at the old tip
	Result   bool   // the run pinned its result: a plain undo puts it back
	Safety   string // the old tip, as a ref or a short id, when the sentence should name it
	Inside   int    // commits made inside the handed-over rebase
	Unproven bool   // an old sidecar: whether commits were made inside cannot be told
	Foreign  bool   // the rebase in progress is not the one the handover describes
	Restart  bool   // the stop cannot be continued as it stands: undo, then run again
	Again    string // what starts the run again; "" for wt sync rebase <work>
	// Unreadable: the ref saying where the run left the branch is broken, so
	// nothing tells what is there from what the run made: undo needs --force.
	Unreadable bool
	// InTheWay: a file git does not track, which the caller names, is where the
	// way back puts one of git's.
	InTheWay bool
	// Unlooked: whether there is such a file could not be told, which the caller
	// says why.
	Unlooked bool
	// Broken is the branch of a rebase whose own files do not say it is the
	// run's, so git's abort is not relied on. It takes Safety.
	Broken string
	// Steps: of a run stopped after its rebase, wt sync steps runs what it had
	// left. Without Result nothing says which steps those are.
	Steps bool
}

// HandoverWay reads where a worktree's handover stands, touching nothing:
// its rebase still in progress and waiting at the stop, or gone, in which
// case the branch back at the tip the run started from means it was
// aborted by hand, a branch VerifyHandedOver certifies means it was finished
// by hand and resume runs what is left, and anything else (a commit made
// inside, HEAD reset elsewhere, a reflog that shows another move) is a
// branch that moved, which only the forced undo puts back. A handover that
// did not record HEAD cannot show what was committed inside its rebase.
// Work and Path are the caller's to fill.
func HandoverWay(wtPath string, st State) (Way, error) {
	busy, err := RebaseInProgress(wtPath)
	if err != nil {
		return Way{}, err
	}
	w := Way{Plan: true, Rebasing: busy, Again: st.Again, Unproven: st.Head == ""}
	if busy {
		return w, nil
	}
	if st.Settle != nil && st.Settle.Record != nil {
		w.Settling, w.AtWork = true, st.AtWork()
		return w, nil
	}
	if st.Settle != nil {
		// Only the layers are left, wherever the steps or a line already put
		// back have the branch.
		w.Finished = true
		return w, nil
	}
	head, err := gitEnv(wtPath, nil, nil, "rev-parse", "HEAD")
	if err != nil {
		return Way{}, err
	}
	switch {
	case head == st.OldTip:
		w.Aborted = true
	case VerifyHandedOver(wtPath, st.Work, st) == nil:
		w.Finished = true
	default:
		w.Moved = true
	}
	return w, nil
}

// SettlingWay is WayOut for the worktree at wtPath, which a person calls work, when
// a --stack run left it with its layers not settled; "" when none did.
func SettlingWay(wtPath, work string) (string, error) {
	gitDir, err := GitDir(wtPath)
	if err != nil {
		return "", err
	}
	st, ok, err := ReadState(gitDir)
	if err != nil || !ok || st.Settle == nil || st.Settle.Record == nil {
		return "", err
	}
	return HandoverWayOut(wtPath, work, st)
}

// HandoverWayOut is WayOut for the handover st of the worktree at wtPath,
// which a person calls work.
func HandoverWayOut(wtPath, work string, st State) (string, error) {
	w, err := HandoverWay(wtPath, st)
	if err != nil {
		return "", err
	}
	w.Work, w.Path = work, wtPath
	return WayOut(w), nil
}

// WayOut is the sentence for w: one clause, no full stop, so a caller can
// put it after its own finding. The situations are listed once, adjacent,
// so a change of wording is a one-place edit.
func WayOut(w Way) string {
	resume, undo, force := workCommand("resume", w.Work), workCommand("undo", w.Work), workCommand("undo --force", w.Work)
	steps, every := workCommand("steps", w.Work), everyStepCommand(w.Work)
	rebase := cmp.Or(w.Again, workCommand("rebase", w.Work))
	git := "git"
	if w.Path != "" {
		git += " -C " + ShellArg(w.Path)
	}
	abort := git + " rebase --abort"
	first := ""
	if w.InTheWay {
		first = "move the files away, then "
	}
	if w.Unlooked {
		first = fmt.Sprintf("git may overwrite files here that it does not track, and they could not be looked for: solve that error first, move away the files you want (%s ls-files --others lists them), then ", git)
	}
	switch {
	case w.Plan && w.Rebasing && w.Foreign:
		// J: the rebase is the person's to end, not undo's: a foreign
		// sequencer, or the run's own carrying commits undo cannot pin.
		// A branch that also moved still needs the forced undo afterwards.
		then := undo
		if w.Moved {
			then = force
		}
		if w.Inside > 0 {
			return fmt.Sprintf("finish that rebase yourself, or abort it (%s) and lose those commits, then %s", abort, then)
		}
		return fmt.Sprintf("finish or abort that rebase yourself (%s), then %s", abort, then)
	case w.Plan && w.Rebasing && w.Unproven:
		// I, for a sidecar written before HEAD was recorded: nothing tells
		// the run's picks from a person's commits, so both ways keep what
		// is there.
		return fmt.Sprintf("%s carries on; %s aborts and keeps what is at HEAD under a safety ref", resume, force)
	case w.Plan && w.Rebasing && w.Inside > 0:
		// I: commits a person made inside the run's rebase.
		them := "it"
		if w.Inside > 1 {
			them = "them"
		}
		return fmt.Sprintf("%s keeps %s and carries on; %s aborts and keeps %s under a safety ref", resume, them, force, them)
	case w.Plan && w.Rebasing && w.Restart:
		// K: the stop is not one a person may finish (a strategy's file
		// hand-merged or unmerged again), so the run starts over.
		return fmt.Sprintf("%s puts everything back, then %s starts again", undo, rebase)
	case w.Plan && w.Rebasing && w.OwesAdd:
		// B: the stop is waiting on the person's own resolution.
		return fmt.Sprintf("resolve what is yours, git add it, then %s; or %s puts everything back", resume, undo)
	case w.Plan && w.Rebasing:
		// A: the stop is waiting, and either verb takes it from here.
		return fmt.Sprintf("%s, or %s", resume, undo)
	case w.Rebasing && w.Broken != "":
		return fmt.Sprintf("%sput it back with %s rebase --quit, then %s checkout --force -B %s %s", first, git, git, ShellArg(w.Broken), ShellArg(w.Safety))
	case w.Rebasing:
		// C: a rebase with no handover. Undo refuses it (nothing to abort
		// on its behalf, nothing pinned), so git is the whole of the way
		// back, and the tip is named when the caller knows it.
		s := fmt.Sprintf("%sfinish it by hand, or put it back with %s", first, abort)
		if w.Safety != "" {
			s += "; the old tip is " + w.Safety
		}
		return s
	case w.AtWork:
		return "a run is still at work in it: wait for it to end, or stop it"
	case w.Plan && w.Settling:
		// N: undo takes the tip the handover names for the run's own.
		return fmt.Sprintf("the stack is rebased, and its layers are not settled: %s settles them and leaves the steps not run owed; %s puts everything back", resume, undo)
	case w.Plan && w.Finished:
		// D: git rebase --continue finished the handed-over rebase. Resume
		// runs the deferred steps and pins the result; a plain undo would
		// call the rebased branch "moved since the run".
		return fmt.Sprintf("the handed-over rebase was finished by hand: %s runs what is left; %s puts the old tip back and keeps what is there now under a safety ref", resume, force)
	case w.Plan && w.Aborted:
		// E: the branch is back where it started with the handover still
		// there. A run refuses while the plan is there, so undo clears it
		// first.
		return fmt.Sprintf("the handed-over rebase was aborted, not finished: %s clears its plan, then %s starts again", undo, rebase)
	case w.Unreadable:
		// L: where the run left the branch is not known.
		return fmt.Sprintf("%s puts the old tip back and keeps what is there now under a safety ref", force)
	case w.Moved && !w.Plan && !w.Result:
		// G: interrupted after the rebase and before the result was pinned.
		if w.Steps {
			return fmt.Sprintf("the rebase stands; %s runs every step, or %s puts the branch back", every, force)
		}
		return fmt.Sprintf("the rebase stands; %s puts it back", force)
	case w.Moved:
		// F: the branch carries commits the run did not make.
		return fmt.Sprintf("%s puts the run's tip back and keeps what is there now under a safety ref", force)
	case w.Result && w.Steps:
		// M: interrupted once what was left to do was written down.
		return fmt.Sprintf("the rebase stands; %s runs the steps it still owes, or %s puts the branch back", steps, undo)
	case w.Result:
		// H: a completed run.
		if w.Safety != "" {
			return fmt.Sprintf("%s puts it back (was %s)", undo, w.Safety)
		}
		return fmt.Sprintf("%s puts it back", undo)
	}
	return fmt.Sprintf("%s puts it back", undo)
}
