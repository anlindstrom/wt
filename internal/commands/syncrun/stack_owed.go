package syncrun

import (
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"

	"github.com/anlindstrom/wt/internal/commands/kit"
	"github.com/anlindstrom/wt/internal/git"
	"github.com/anlindstrom/wt/internal/wtsync"
)

// Owing is what a stack run found, before its finish writes what it owes,
// about a run the line's push record holds that still owes steps. The zero
// value says there is none.
type Owing struct {
	// epoch is the owing run's, which a wt sync steps run keeps what it still
	// owes under; zero for any other run.
	epoch int64
	// moved is why a steps run may not clear what is owed: the line is not
	// where the recorded runs left it.
	moved string
	// found is where the steps run found the line's own branch.
	found string
}

// ReadOwing reads, for a wt sync steps run, under its lock and before its
// finish, what the line owes and its push record holds. lineTip is where it
// found the line's own branch. A run over a line moved since the recorded runs
// is told so: it clears nothing.
func ReadOwing(ctx *kit.Context, w io.Writer, work, branch, lineTip string) Owing {
	main := ctx.Repo.MainRoot
	rec, ok, err := wtsync.ReadPushRecord(main, branch)
	if err != nil || !ok {
		return Owing{}
	}
	owed, err := owedBlock(main, rec)
	if err != nil || owed == nil {
		return Owing{}
	}
	o := Owing{epoch: owed.Epoch, found: lineTip}
	if o.moved = movedSinceRecorded(main, rec, lineTip); o.moved != "" {
		o.moved += notCleared(work)
		fmt.Fprintf(w, "  ✗ %s\n", o.moved)
	}
	return o
}

func notCleared(work string) string {
	return "; what is owed is not cleared and nothing of the line is pushed: " +
		wtsync.UndoCommand(work) + " puts the run back, or " + forgetAndRunAgain(work)
}

// OwingOf is what ReadOwing told the run that left s, for a resume of it.
func OwingOf(work string, s *wtsync.Settling) Owing {
	if s == nil || s.Record == nil || s.Record.Epoch == s.Record.By {
		return Owing{}
	}
	o := Owing{epoch: s.Record.Epoch, found: s.Found}
	if s.Keep {
		o.moved = "the line moved since the runs its push record holds" + notCleared(work)
	}
	return o
}

// TakeOwing gives the stack what its run's ReadOwing found.
func (run *StackRun) TakeOwing(o Owing) {
	if run == nil {
		return
	}
	run.owing = o.epoch
	if o.moved != "" {
		run.declined, run.stale = o.moved, true
	}
}

// Decline keeps the stack from being pushed: why.
func (run *StackRun) Decline(why string) {
	if run != nil {
		run.declined = why
	}
}

// KeepsOwed is whether a run that ends owing owed keeps its push record all
// the same: all of it is steps recorded for wt sync steps, which clears them
// and so frees the record. A check that was not run is not one.
func (run *StackRun) KeepsOwed(ctx *kit.Context, owed []string) bool {
	if run == nil || len(owed) == 0 {
		return false
	}
	o, err := wtsync.ReadOwed(ctx.Repo.MainRoot, run.Report.Branch)
	if err != nil || o == nil || o.Epoch != run.epoch && (run.owing == 0 || o.Epoch != run.owing) {
		return false
	}
	return !slices.ContainsFunc(owed, func(item string) bool {
		return !slices.ContainsFunc(o.Steps, func(step wtsync.OwedStep) bool {
			if step.Layer == "" {
				return item == step.Step
			}
			return strings.HasPrefix(item, step.Step+" at "+step.Layer+" (")
		})
	})
}

// owedBlock is the owed record that stops a push of rec, nil when none does:
// steps or checks are still owed by a run rec holds.
func owedBlock(main string, rec *wtsync.PushRecord) (*wtsync.Owed, error) {
	o, err := wtsync.ReadOwed(main, rec.Branch)
	if err != nil || o == nil || len(o.Steps)+len(o.Checks) == 0 {
		return nil, err
	}
	if !slices.ContainsFunc(rec.Runs(), func(r wtsync.PushRun) bool { return r.Epoch == o.Epoch }) {
		return nil, nil
	}
	return o, nil
}

// owedWhy is why the owed record stops a push of rec, "" when it does not.
func owedWhy(main string, rec *wtsync.PushRecord) string {
	o, err := owedBlock(main, rec)
	switch {
	case err != nil:
		return "what the line still owes could not be read (" + err.Error() + ")"
	case o == nil:
		return ""
	}
	var of string
	for _, r := range rec.Runs() {
		if r.Epoch == o.Epoch {
			of = " by the run of " + runLabel(r.Written)
		}
	}
	n, names := owedNames(o)
	return fmt.Sprintf("%s still owed%s: %s; %s runs %s, then push again",
		n, of, names, wtsync.StackStepsCommand(rec.Work), itOrThem(len(o.Steps)+len(o.Checks)))
}

// owedNames counts and names what o owes.
func owedNames(o *wtsync.Owed) (count, names string) {
	var counts, all []string
	if n := len(o.Steps); n > 0 {
		counts = append(counts, kit.Count(n, "step"))
	}
	for _, s := range o.Steps {
		name := s.Step
		if s.Layer != "" {
			name += " at " + s.Layer
		}
		all = append(all, name)
	}
	if n := len(o.Checks); n > 0 {
		counts = append(counts, kit.Count(n, "check"))
	}
	return strings.Join(counts, " and "), strings.Join(append(all, o.Checks...), ", ")
}

// movedSinceRecorded is why the line is not where rec's runs left it, ""
// when it is: each branch at the newest tip a run gave it, the line's own at
// lineTip.
func movedSinceRecorded(main string, rec *wtsync.PushRecord, lineTip string) string {
	left := map[string]string{}
	for _, run := range rec.Runs() {
		for _, l := range run.Layers {
			left[l.Branch] = l.Tip
		}
		for _, it := range run.Items {
			left[it.Branch] = it.New
		}
	}
	var m movedBranches
	for _, b := range slices.Sorted(maps.Keys(left)) {
		tip, err := lineTip, error(nil)
		if b != rec.Branch {
			tip, err = git.Tip(main, "refs/heads/"+b)
		}
		m.add(b, tip, left[b], err)
	}
	return m.why(rec)
}

// movedBranches collects the branches that are not at the tips a run left.
type movedBranches struct{ names, how []string }

func (m *movedBranches) add(branch, tip, left string, err error) {
	switch {
	case err != nil:
		m.how = append(m.how, branch+" is gone")
	case tip != left:
		m.how = append(m.how, fmt.Sprintf("%s is at %s, the run left it at %s", branch, git.ShortID(tip, 7), git.ShortID(left, 7)))
	default:
		return
	}
	m.names = append(m.names, branch)
}

// why names the branches that moved since rec's newest run, "" when none did.
func (m *movedBranches) why(rec *wtsync.PushRecord) string {
	if len(m.names) == 0 {
		return ""
	}
	return strings.Join(m.names, ", ") + " moved since " + runOf(rec.Run()) + ": " + strings.Join(m.how, "; ")
}
