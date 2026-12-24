package wtsync

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"time"

	"github.com/anlindstrom/wt/internal/git"
)

// SettleHandover is the handover of a --stack run whose rebase is done: on disk
// from before its first step until its layers are settled and what comes after
// them is written down, so that wt sync resume can take a stopped run up.
type SettleHandover struct {
	GitDir string
	// State has the Settle the run starts from. Its Head, Record, Found and Keep
	// are written by the run's StepsRecord.
	State State
}

// Written is whether h is on disk.
func (h *SettleHandover) Written() bool {
	return h != nil && h.State.Settle != nil && h.State.Settle.Record != nil
}

// write writes the handover with owed as what the owed record is to hold.
func (h *SettleHandover) write(owed Owed, found string, keep bool) error {
	first := !h.Written()
	owed.Steps = slices.Clone(owed.Steps)
	settle := *h.State.Settle
	settle.Head, settle.Record, settle.Found, settle.Keep = owed.Tip, &owed, found, keep
	st := h.State
	st.Format, st.Settle = settleFormat, &settle
	if first {
		if err := WritePlanFile(h.GitDir, renderSettlePlan(st)); err != nil {
			return err
		}
	}
	if err := WriteState(h.GitDir, st); err != nil {
		return err
	}
	h.State = st
	return nil
}

func renderSettlePlan(st State) string {
	return fmt.Sprintf("# rebase %s onto %s\nthe rebase of the stack is done, and its layers are not settled yet\n\n%s\n",
		st.Work, st.onto(), WayOut(Way{Work: st.Work, Plan: true, Settling: true}))
}

// onto is what a person calls what the run rebases onto.
func (s State) onto() string {
	if s.OntoRef != "" {
		return s.OntoRef
	}
	return s.TrunkRef
}

// AtWork is whether the run that wrote the handover s may still be at work: one
// that hands a stop over is not, and one whose rebase is done is while its process
// runs, or while its lock is believed when nothing here can see that process.
func (s State) AtWork() bool {
	if s.Settle == nil || s.Settle.Record == nil {
		return false
	}
	if until := s.Lock.BelievedUntil(); !until.IsZero() {
		return time.Now().Before(until)
	}
	return ProcessRunning(s.Lock.PID, time.Unix(s.Lock.Started, 0))
}

// BelievedUntil is when the lock of a run on another host, as one in a container over
// the same checkout, is too old to believe: its process cannot be seen from here.
// Zero for a run on this host.
func (l LeftLock) BelievedUntil() time.Time {
	if host, err := os.Hostname(); err == nil && host == l.Host {
		return time.Time{}
	}
	return time.Unix(l.Started, 0).Add(LockExpiry)
}

// handedOwed is what the handover of the run of epoch says its owed record is to
// hold; nil when it is another run's, or says nothing of it.
func (s State) handedOwed(epoch int64) *Owed {
	if s.Epoch != epoch || s.Settle == nil {
		return nil
	}
	return s.Settle.Record
}

// ErrMoved is TakeUp's for a branch that is not where the run left it.
var ErrMoved = errors.New("moved since its rebase finished")

// TakeUp finishes the writes the run of st was stopped between, under the lock of
// its worktree at gitDir, before a layer moves or anything is pushed: a commit it
// wrote down and git made, the owed record, and the result ref. It returns st as
// it is then. It is safe to repeat. A handover without a Record is of an older wt,
// which wrote it after the steps, and is returned as it is.
func TakeUp(mainRoot, gitDir string, st State) (State, error) {
	s := st.Settle
	if s == nil {
		return st, nil
	}
	tip, err := git.Tip(mainRoot, "refs/heads/"+st.Branch)
	if err != nil {
		return st, err
	}
	// The line of an edit run whose layers were refused may be back already.
	if s.Record == nil || st.Edit != nil && tip == st.OldTip && tip != s.Head {
		return st, nil
	}
	r := &StepsRecord{MainRoot: mainRoot, Owed: *s.Record, Found: s.Found, Keep: s.Keep, Handover: &SettleHandover{GitDir: gitDir, State: st}}
	r.Owed.Steps = slices.Clone(s.Record.Steps)
	if tip != s.Head {
		c := s.Record.Committing
		if c == nil || c.Parent != s.Head {
			return st, ErrMoved
		}
		if made, err := c.is(mainRoot, tip); err != nil || !made {
			return st, errors.Join(err, ErrMoved)
		}
		err := r.committed(c.Step, tip)
		return r.Handover.State, err
	}
	r.Owed.Committing = nil
	if err := r.handOver(); err != nil {
		return st, err
	}
	if !s.Keep && r.Owed.Epoch != r.Owed.By && s.Head != s.Found {
		// The run of wt sync steps was stopped before its commit was marked.
		if err := MarkOwedCleared(mainRoot, st.Branch, r.Owed.Epoch, r.Owed.By); err != nil {
			return r.Handover.State, err
		}
	}
	err = r.begin()
	return r.Handover.State, err
}
