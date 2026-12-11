package synccmd

import (
	"github.com/anlindstrom/wt/internal/commands/syncrun"
	"github.com/anlindstrom/wt/internal/wtsync"
)

// foldGate is whether a run of a fold goes, as a look reads it.
type foldGate struct {
	// refusal is why the run refuses it, "" when it goes.
	refusal string
	// early says it is refused before the run probes what its steps need.
	early bool
	// due is what the fold may run, with the commits it stops at under each.
	due   wtsync.Due
	stops []wtsync.FoldStop
	each  string
}

// gateFold reads whether the run of the fold fl of s's line, checked out at
// path and assessed as a, goes, in the run's order: what the line itself
// refuses, the verdict it gives the worktree, another run's lock, a need of
// its steps that does not answer. fl is nil for a fold onto a target with no
// move! commit.
func gateFold(main, path string, cfg *wtsync.Config, s *syncrun.Stack, target *OntoTarget, a wtsync.Assessment, prober *syncrun.Prober, fl *FoldLook) (foldGate, error) {
	var g foldGate
	if fl != nil && fl.Refusal != nil {
		g.refusal, g.early = *fl.Refusal, true
		return g, nil
	}
	if g.refusal = stackRefusal(cfg, s, a); g.refusal != "" {
		g.early = true
		return g, nil
	}
	var err error
	if g.refusal, err = lockedOut(path); err != nil || g.refusal != "" {
		g.early = true
		return g, err
	}
	if g.due, g.stops, g.each, err = foldDue(main, path, cfg, s, target, fl); err != nil {
		return g, err
	}
	g.refusal = needRefusal(prober, g.due)
	return g, nil
}
