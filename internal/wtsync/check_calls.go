package wtsync

import (
	"slices"
	"strings"
)

// checkCalls is where a rebase checks its commits with the each_commit steps,
// as the driver plans it and RewriteDue foresees it. The ids its methods take
// may be abbreviated, as the sequencer's list has them.
type checkCalls struct {
	mode string // the run's --each-commit
	// commits is the commits that call for a check, in the order the rebase
	// replays them, then the part of each move. An edit run has only those from
	// its commit up.
	commits []string
	// steps is the each_commit steps a commit calls for, by their index. An
	// edit run has those of the commits below its own too: a layer's end is
	// checked for them where a step is owed there.
	steps map[string][]int
	// sources is the commits that targets checks though nothing folds into
	// them: the source of a move's part, and what a reorder puts on another
	// commit than it was written on.
	sources []string
}

// checkCalls reads which of replayed, oldest first, and of the parts of moves
// call for a check.
func (r Request) checkCalls(cfg *Config, replayed []commitPaths, moves []PartMove) (checkCalls, error) {
	calls := checkCalls{mode: r.EachCommit, steps: map[string][]int{}}
	add := func(commit string, paths []string) {
		if steps := cfg.checksCalledBy(paths); len(steps) > 0 {
			calls.commits = append(calls.commits, commit)
			calls.steps[commit] = steps
		}
	}
	for _, c := range replayed {
		add(c.SHA, c.Paths)
	}
	for _, m := range moves {
		add(m.Part, m.touched())
	}
	if r.EachCommit == EachTargets {
		for _, m := range moves {
			if calls.has(m.Part) && !slices.Contains(calls.sources, m.Source) {
				calls.sources = append(calls.sources, m.Source)
			}
		}
		if o := r.reorder(); o != nil {
			for _, c := range o.Span {
				if calls.has(c) {
					calls.sources = append(calls.sources, c)
				}
			}
		}
	}
	if r.Edit == nil {
		return calls, nil
	}
	out, err := gitEnv(r.Path, nil, nil, "rev-list", r.Edit.Commit+"^.."+r.Branch)
	if err != nil {
		return checkCalls{}, err
	}
	fromEdit := strings.Fields(out)
	calls.commits = slices.DeleteFunc(calls.commits, func(c string) bool { return !slices.Contains(fromEdit, c) })
	return calls, nil
}

func (c checkCalls) has(id string) bool { return namesOneOf(id, c.commits) }

func (c checkCalls) isSource(id string) bool { return namesOneOf(id, c.sources) }

func namesOneOf(id string, commits []string) bool {
	return slices.ContainsFunc(commits, func(sha string) bool { return strings.HasPrefix(sha, id) })
}

// foldGroup is a pick and the folds into it, in a list or in what the rebase
// has run of one.
type foldGroup struct {
	// open says its pick has run or is written: the next fold is its.
	open bool
	// called says one of its commits calls for a check.
	called bool
	// isTarget says targets checks it: something was folded into its pick, or
	// the pick is a source.
	isTarget bool
}

// checked is g once its check is written: the next fold is still its, and only
// that one can call for another.
func (g foldGroup) checked() foldGroup { return foldGroup{open: g.open} }

func (c checkCalls) group(pick string, folds []string) foldGroup {
	return foldGroup{open: true, called: c.hasAny(pick, folds), isTarget: len(folds) > 0 || c.isSource(pick)}
}

// atEndOf is whether the run checks g at its end, and not only at its layer's.
func (c checkCalls) atEndOf(g foldGroup) bool {
	switch c.mode {
	case EachTips:
		return false
	case EachTargets:
		return g.called && g.isTarget
	}
	return g.called
}

func (c checkCalls) hasAny(pick string, folds []string) bool {
	return c.has(pick) || slices.ContainsFunc(folds, c.has)
}

// calledAtSource is the steps a source calls for, checked there though it no
// longer changes the paths moved out of it; none where pick is no source.
func (c checkCalls) calledAtSource(pick string) []int {
	if !c.isSource(pick) {
		return nil
	}
	return c.steps[pick]
}

// ofLayer is the steps the commits ids of a layer call for, in the order
// declared: what its end is checked with.
func (c checkCalls) ofLayer(ids []string) []int {
	var steps []int
	for sha, called := range c.steps {
		if slices.ContainsFunc(ids, func(id string) bool { return strings.HasPrefix(sha, id) }) {
			steps = append(steps, called...)
		}
	}
	return unionOf(steps)
}

// unionOf is every step of sets once, in the order declared.
func unionOf(sets ...[]int) []int {
	all := slices.Concat(sets...)
	slices.Sort(all)
	return slices.Compact(all)
}

// checksCalledBy is the indexes of the each_commit steps a change to paths calls
// for, in the order declared.
func (c *Config) checksCalledBy(paths []string) []int {
	var called []int
	for j, s := range c.EachCommit {
		if s.matches(paths) {
			called = append(called, j)
		}
	}
	return called
}
