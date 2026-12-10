package wtsync

// FoldPlan is what a fold makes of a line's order! and move! commits.
type FoldPlan struct {
	// Reordered is the line with its order! commits applied, nil for none.
	Reordered *Reordered
	Moves     []PartMove
}

// PlanFold reads the fold of line, in its worktree dir, onto onto, with
// upstream as --upstream gives it, and why a run refuses the line for what it
// holds, "" when it takes it: a reorder it cannot make, then a fixup whose
// target it cannot take, then a move! commit it cannot take. A look and a run
// read it here, so they name the same refusal of two; Rebase reads the fixups
// and the moves again under the lock.
func PlanFold(dir string, cfg *Config, line Line, onto, upstream string, ctx ReorderContext) (FoldPlan, string, error) {
	var plan FoldPlan
	var why string
	var err error
	if plan.Reordered, why, err = PlanReorder(dir, line, ctx); err != nil || why != "" {
		return plan, why, err
	}
	if why, err = FixupOfCarried(dir, onto, upstream, line.Branch, line.Commits); err != nil || why != "" {
		return plan, why, err
	}
	plan.Moves, why, err = PlanMovesOnto(dir, cfg, line.Commits, onto, upstream)
	return plan, why, err
}
