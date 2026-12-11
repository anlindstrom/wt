package wtsync

import "fmt"

// Resolution is what a strategy answered for one conflict: the outcome as
// triage reports it, and the bytes to write when it resolved. InPlace means
// the strategy resolved in the worktree (inWorktree): it wrote and staged the
// file itself, so there are no bytes to write.
type Resolution struct {
	Outcome FileOutcome
	Content []byte
	InPlace bool
}

// resolveConflict asks the declared strategy for its answer. A conflict
// without three regular blobs is refused before any strategy sees it. wtPath
// is "" at triage, where nothing may be written; a run passes the worktree.
// The error return is for things going wrong — a strategy that cannot be
// built, a script that cannot run — as opposed to a refusal, which is a
// normal outcome carried in the Note.
func resolveConflict(mainRoot, onto string, cfg *Config, c Conflict, wtPath string) (Resolution, error) {
	r, err := resolveDeclared(mainRoot, onto, cfg, c, wtPath)
	if err != nil || r.Outcome.Resolved || c.Incomplete != "" {
		return r, err
	}
	return regeneratedLater(cfg, c, r), nil
}

// regeneratedLater settles a conflict the declared strategy left on a file a
// per-layer step writes: the replayed commit's side is taken, since the
// step regenerates the file at the end of the commit's layer. r is what the
// strategy answered; it is returned unchanged for any other file.
func regeneratedLater(cfg *Config, c Conflict, r Resolution) Resolution {
	if cfg == nil {
		return r
	}
	for _, s := range cfg.LayerSteps() {
		if len(s.Paths) == 0 || !matchesAny(s.Paths, c.Path) {
			continue
		}
		why := "unclaimed"
		if r.Outcome.Strategy != "" {
			why = r.Outcome.Strategy + " refused: " + r.Outcome.Note
		}
		note := "took the commit's side (" + why + "); " + s.Run + " writes it again at the end of the layer"
		return Resolution{Outcome: FileOutcome{Path: c.Path, Strategy: StrategyEachLayer, Resolved: true, Note: note}, Content: c.Branch}
	}
	return r
}

func resolveDeclared(mainRoot, onto string, cfg *Config, c Conflict, wtPath string) (Resolution, error) {
	r := Resolution{Outcome: FileOutcome{Path: c.Path, Note: "unclaimed"}}
	if c.Incomplete != "" {
		r.Outcome.Note = c.Incomplete
		return r, nil
	}
	if cfg == nil {
		return r, nil
	}
	rule, ok := cfg.RuleFor(c.Path)
	if !ok {
		return r, nil
	}
	r.Outcome.Strategy = rule.Strategy
	s, err := FromRule(rule, mainRoot, onto)
	if err != nil {
		r.Outcome.Note = err.Error()
		return r, fmt.Errorf("%s: %w", c.Path, err)
	}
	// A strategy that resolves in the worktree writes and stages the file
	// itself, so it yields no bytes; every other one answers with the
	// resolved file. Either way a refusal is a normal outcome and anything
	// else is a failure, which is why both go through one set of branches.
	var content []byte
	inPlace := false
	if w, ok := s.(inWorktree); ok && wtPath != "" {
		err, inPlace = w.ResolveInWorktree(wtPath, c.Path), true
	} else {
		content, err = s.Resolve(c)
	}
	if err != nil {
		if ref := refusalOf(err); ref != nil {
			r.Outcome.Note = ref.Reason
			r.Outcome.Keys = ref.Keys
			r.Outcome.Groups = ref.Groups
			return r, nil //nolint:nilerr // a refusal is an outcome, recorded above, not a failure
		}
		r.Outcome.Note = err.Error()
		return r, fmt.Errorf("%s: %w", c.Path, err)
	}
	r.Outcome.Resolved, r.Outcome.Note = true, ""
	r.Content, r.InPlace = content, inPlace
	return r, nil
}

// tryStrategy is the triage view of resolveConflict: the outcome only.
func tryStrategy(mainRoot, onto string, cfg *Config, c Conflict) (FileOutcome, error) {
	r, err := resolveConflict(mainRoot, onto, cfg, c, "")
	return r.Outcome, err
}
