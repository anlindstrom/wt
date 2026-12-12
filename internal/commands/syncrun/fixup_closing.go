package syncrun

import (
	"cmp"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/anlindstrom/wt/internal/git"
	"github.com/anlindstrom/wt/internal/wtsync"
)

// Closing is a fold whose rebase finished and whose layers are settled, for
// the line that closes each fixup its analysis could not say applies.
type Closing struct {
	Main  string
	Noted []wtsync.NotedFixup
	Line  wtsync.Line
	// Onto is what the line was rebased onto, and Res what the rebase came
	// to: its record of the folds and checks is what the lines are read from.
	Onto string
	Res  wtsync.Result
	Run  *StackRun
	// Unverified is why the run did not get there, "" when it did.
	Unverified string
}

// CloseFold prints, one line per fixup of c.Noted, where git folded it and
// what the checks there came to, or why that is not verified.
func CloseFold(w io.Writer, c Closing) {
	if len(c.Noted) == 0 {
		return
	}
	why := c.Unverified
	switch {
	case why != "":
	case c.Run != nil && c.Run.Report.Restored:
		why = "the line was put back"
	case c.Run == nil || c.Run.Report.Refusal != nil:
		why = "no layer moved"
	}
	if why != "" {
		PrintUnverified(w, c.Noted, why)
		return
	}
	// Read once for every fixup.
	landed, err := wtsync.Landings(c.Main, c.Line.Commits, c.Onto, c.Res.NewTip, c.Res.Replay)
	if err != nil {
		PrintUnverified(w, c.Noted, "where they landed could not be read: "+err.Error())
		return
	}
	for _, f := range c.Noted {
		fmt.Fprintf(w, "  %s: %s\n", git.ShortID(f.Fixup, 7), c.close(f.Fixup, landed))
	}
}

// PrintUnverified prints that each fixup of noted is still unverified.
func PrintUnverified(w io.Writer, noted []wtsync.NotedFixup, why string) {
	for _, f := range noted {
		fmt.Fprintf(w, "  %s: %s\n", git.ShortID(f.Fixup, 7), unverified(why))
	}
}

// StoppedWhy is why the fixups of a run that handed work's rebase over at h
// are not verified.
func StoppedWhy(work string, h *wtsync.Handover) string {
	at := "for you"
	if h.Check != nil {
		at = "at a check that failed at " + git.ShortID(h.Check.Commit, 7)
	}
	return fmt.Sprintf("the run stopped %s; wt sync resume %s goes on", at, work)
}

func unverified(why string) string { return "still unverified: " + why }

// close is what became of fixup in a finished fold, landed saying where each
// commit of the line is now.
func (c Closing) close(fixup string, landed map[string]string) string {
	plan := c.Res.Replay
	if plan == nil || !plan.Observed {
		return unverified("the run kept no record of what folded")
	}
	folded := func(id string) bool {
		return plan.Confirmed && slices.Contains(plan.Folds, id) || slices.Contains(plan.Folded, id)
	}
	target := plan.Targets[fixup]
	if target == "" || !folded(fixup) {
		return unverified("the run did not see git fold it")
	}
	now := landed[target]
	if now == "" || slices.Contains(plan.Parted, fixup) {
		return "folded; where it landed is not certain"
	}
	at := git.ShortID(target, 7)
	// The end of the target's layer as the rebase left it, "" where that was
	// not read.
	tip := c.Res.NewTip
	pos := slices.Index(c.Line.Commits, target)
	for n, l := range c.Line.Layers {
		if pos >= l.Count {
			continue
		}
		if held := c.Run.Report.Layers[n].Held; held != nil {
			return unverified(fmt.Sprintf("layer %s, which holds %s, is held: %s", l.Branch, at, *held))
		}
		tip = ""
		if n < len(c.Run.ends) {
			tip = c.Run.ends[n]
		}
		break
	}
	said := "folded at " + at
	var others []string
	for _, id := range c.Line.Commits {
		if id != fixup && plan.Targets[id] == target && folded(id) && !slices.Contains(plan.Parted, id) {
			others = append(others, git.ShortID(id, 7))
		}
	}
	with := said
	if len(others) > 0 {
		with += " with " + strings.Join(others, ", ")
	}
	passed, not := cameTo(plan.Checks, func(k wtsync.FoldCheck) bool { return k.At == now })
	switch {
	case not != nil:
		if not.Result == wtsync.CheckFailed && not.Ran != "" {
			return unverified(fmt.Sprintf("check %q failed at %s before a step recommitted the commit, and was not run again there",
				not.Step, git.ShortID(not.Ran, 7)))
		}
		return unverified(fmt.Sprintf("check %q %s there: %s", not.Step, verb(*not), not.Why))
	case passed:
		return with + "; checks passed there"
	}
	// Only under tips does a layer's tip stand for the commits below it.
	passed, not = cameTo(plan.Checks, func(k wtsync.FoldCheck) bool {
		return c.Res.EachCommit == wtsync.EachTips && k.Tip && k.At == tip
	})
	switch {
	case not != nil:
		return unverified(fmt.Sprintf("check %q %s at the layer tip %s: %s", not.Step, verb(*not), git.ShortID(tip, 7), not.Why))
	case passed:
		return with + "; checks passed at the layer tip " + git.ShortID(tip, 7) + ", not at the target"
	}
	return said + "; no check ran there"
}

// cameTo is what the checks which picks came to: passed when each that ran
// passed and one did, and not the one that keeps them from it, a failure
// before one owed, and that before one superseded beside a pass. Superseded
// checks alone are no check that ran.
func cameTo(checks []wtsync.FoldCheck, which func(wtsync.FoldCheck) bool) (passed bool, not *wtsync.FoldCheck) {
	first := map[string]*wtsync.FoldCheck{}
	for _, k := range checks {
		if which(k) && first[k.Result] == nil {
			first[k.Result] = &k
		}
	}
	passed = first[wtsync.CheckPassed] != nil
	if not = cmp.Or(first[wtsync.CheckFailed], first[wtsync.CheckOwed]); not == nil && passed {
		not = first[wtsync.CheckSuperseded]
	}
	return passed && not == nil, not
}

func verb(k wtsync.FoldCheck) string {
	switch k.Result {
	case wtsync.CheckOwed:
		return "is owed"
	case wtsync.CheckSuperseded:
		return "was not run again"
	}
	return "failed"
}
