package wtsync

import (
	"slices"
	"strings"
)

// FoldStop is a commit a rewrite stops at to check, named as it is on the
// line now.
type FoldStop struct {
	Commit
	// Unchanged says the run leaves the commit as it is and runs no check at
	// it; false for a check it makes.
	Unchanged bool
	// Layer is the branch of the commit's layer where the run leaves that as
	// a whole.
	Layer string
	// Steps is the steps an unchanged commit would have been checked with
	// whose script it holds.
	Steps []EachCommit
}

// rewriteGroup is a pick of the list with what folds into it.
type rewriteGroup struct {
	at      int // the pick's place on the line
	members []string
}

// rewrite is a rebase that rewrites a line, read as the driver will drive it:
// its groups, and which layers it leaves unchanged.
type rewrite struct {
	cfg     *Config
	req     Request
	commits []string // the line, oldest first
	groups  []rewriteGroup
	// subjects and paths are each commit's and each move part's.
	subjects map[string]string
	paths    map[string][]string
	calls    checkCalls
	// kept is how many commits from the bottom the rebase leaves as they are.
	kept int
	owed owedRecord
	// onBase says the rebase goes onto the line's own base.
	onBase bool
	// unsure says a listed stop may turn out to run no check.
	unsure bool
}

// inPlace is whether the rebase replays the line onto its own base.
func (w *rewrite) inPlace() bool {
	return w.req.Upstream == "" && w.onBase
}

// Folds is the fold commits of a line as a caller already resolved them.
type Folds struct {
	Pairs []FoldPair
	Moves []PartMove
}

// RewriteDue is what a fold, an edit or wt sync steps may run: the commits it
// stops to check, and the steps with them, req being the rebase the run makes.
// It need not be exact, but misses nothing the driver may run: a check at each
// commit once its fixups are folded in, or where --each-commit puts it; none at
// a commit the rebase surely leaves as it was; each per-layer step where its
// paths changed, it is owed or it is forced; and every check where such a step
// or an edit may change what a commit holds. Due.AtMost says the run may check
// fewer commits than listed. A fold the run refuses has nothing due. known,
// when not nil, is the line's folds, not resolved again.
func RewriteDue(mainRoot string, cfg *Config, req Request, known *Folds) (Due, []FoldStop, error) {
	var due Due
	if cfg == nil || (len(cfg.EachCommit) == 0 && len(cfg.Defer) == 0) {
		return due, nil, nil
	}
	w, why, err := readRewrite(mainRoot, cfg, req, known)
	if err != nil || why != "" {
		return due, nil, err
	}
	stops, steps, err := w.checkStops()
	if err != nil {
		return due, nil, err
	}
	if due.Deferred, err = w.deferredDue(); err != nil {
		return due, nil, err
	}
	// A per-layer step that commits or folds, and an edit, change what a
	// later check reads: any check may then run.
	perLayer := slices.ContainsFunc(due.Deferred, Deferred.PerLayer)
	every := req.EachCommit != EachOff && (perLayer || req.Edit != nil)
	for j, s := range cfg.EachCommit {
		if every || steps[j] {
			due.Checks = append(due.Checks, s)
		}
	}
	for _, s := range stops {
		if !s.Unchanged {
			due.CheckCommits = append(due.CheckCommits, s.Commit)
		}
	}
	due.AtMost = len(due.CheckCommits) > 0 && (w.unsure || perLayer || req.Edit != nil || !w.inPlace() || !w.owed.empty())
	return due, stops, nil
}

func readRewrite(mainRoot string, cfg *Config, req Request, known *Folds) (*rewrite, string, error) {
	listed, err := req.target().commits(req.Path, req.Branch, "--right-only", "--no-merges")
	if err != nil {
		return nil, "", err
	}
	slices.Reverse(listed)
	w := &rewrite{cfg: cfg, req: req, subjects: map[string]string{}, paths: map[string][]string{}, owed: readOwedRecord(mainRoot, req.Branch)}
	lift := cfg.liftPatterns()
	var replayed []commitPaths
	for _, c := range listed {
		w.subjects[c.SHA], w.paths[c.SHA] = c.Subject, c.Paths
		if !c.carried(lift) {
			replayed = append(replayed, c)
			w.commits = append(w.commits, c.SHA)
		}
	}
	if req.Stack != nil {
		w.commits = req.Stack.Line.Commits
	}
	folds, why, err := foldsOfLine(cfg, req, w.commits, known)
	if err != nil || why != "" {
		return nil, why, err
	}
	for _, m := range folds.Moves {
		w.paths[m.Part] = m.touched()
	}
	w.groups = groupPicks(w.commits, replayed, folds)
	if w.calls, err = req.checkCalls(cfg, replayed, folds.Moves); err != nil {
		return nil, "", err
	}
	if err := w.predictKept(); err != nil {
		return nil, "", err
	}
	return w, "", nil
}

// foldsOfLine is the folds a run of req makes of the line's commits, known where
// the caller has read them, or why the run refuses them.
func foldsOfLine(cfg *Config, req Request, commits []string, known *Folds) (Folds, string, error) {
	if req.Stack == nil || !req.Stack.Autosquash {
		return Folds{}, "", nil
	}
	if known != nil {
		return *known, "", nil
	}
	moves, why, err := PlanMovesOnto(req.Path, cfg, commits, req.Onto, req.Upstream)
	if err != nil || why != "" {
		return Folds{}, why, err
	}
	pairs, err := FoldPairs(req.Path, commits)
	return Folds{Pairs: pairs, Moves: moves}, "", err
}

// groupPicks is the picks of the list a rebase of commits starts with, each with
// what folds into it. A commit git leaves out of the list is no pick; its place
// on the line still counts.
func groupPicks(commits []string, replayed []commitPaths, folds Folds) []rewriteGroup {
	into, moved, picked := map[string]string{}, map[string]bool{}, map[string]bool{}
	for _, p := range folds.Pairs {
		into[p.Fixup] = p.Target
	}
	for _, m := range folds.Moves {
		moved[m.Commit] = true
	}
	for _, c := range replayed {
		picked[c.SHA] = true
	}
	var groups []rewriteGroup
	groupOf := map[string]int{}
	for at, c := range commits {
		if into[c] == "" && !moved[c] && picked[c] {
			groupOf[c] = len(groups)
			groups = append(groups, rewriteGroup{at: at, members: []string{c}})
		}
	}
	join := func(target, member string) {
		for into[target] != "" {
			target = into[target]
		}
		if i, ok := groupOf[target]; ok {
			groups[i].members = append(groups[i].members, member)
		}
	}
	for _, c := range commits {
		if into[c] != "" {
			join(into[c], c)
		}
	}
	for _, m := range folds.Moves {
		join(m.Target, m.Part)
		join(m.Target, m.Commit)
	}
	return groups
}

// predictKept counts the commits from the bottom the rebase surely leaves as they
// are: onto the line's own base, picked in order with nothing folded in, none a
// lift edits, and no layer below owing a step, which may commit there. A lift
// that turns out to change nothing leaves its commit too, so the count of
// checks is then an upper bound.
func (w *rewrite) predictKept() error {
	var err error
	if w.onBase, err = w.req.ontoOwnBase(); err != nil || !w.onBase || !w.req.mayLeaveCommits() {
		return err
	}
	s := w.req.Stack
	lift := w.cfg.liftPatterns()
	for _, g := range w.groups {
		owedBelow := slices.ContainsFunc(s.Line.Layers, func(l LineLayer) bool { return l.Count <= g.at && w.owes(l.Branch) })
		if o := s.Reorder; o != nil && g.at >= o.Prefix {
			break
		}
		// A layer the reorder re-points can have a step commit on it.
		committed, err := w.committedBelow(g.at)
		if err != nil {
			return err
		}
		if committed {
			break
		}
		if g.at != w.kept || len(g.members) > 1 || owedBelow {
			break
		}
		if touchesAny(lift, w.paths[w.commits[g.at]]) {
			w.unsure = true
			break
		}
		w.kept++
	}
	return nil
}

// committedBelow is whether a step may commit on a layer below the place at
// that the reorder re-points.
func (w *rewrite) committedBelow(at int) (bool, error) {
	for _, l := range w.req.Stack.Line.Layers {
		if l.Count > at || !w.relayered(l.Branch, l.Count) {
			continue
		}
		may, err := MayCommitAt(w.req.Path, w.cfg, w.req.reorder(), l.Branch)
		if may || err != nil {
			return may, err
		}
	}
	return false, nil
}

// MayCommitAt is whether a per-layer step may commit at the layer of branch
// as the reorder o leaves it: one that matches a path of a commit the layer
// had or gets.
func MayCommitAt(dir string, cfg *Config, o *Reordered, branch string) (bool, error) {
	old, prevOld, prev := "", o.Line.Base, 0
	var commits []string
	for _, l := range o.Line.Layers {
		if l.Branch == branch {
			old, commits = l.Tip, o.Line.Commits[prev:l.Count]
			break
		}
		prevOld, prev = l.Tip, l.Count
	}
	if old == "" {
		return false, nil
	}
	had, err := gitEnv(dir, nil, nil, "rev-list", prevOld+".."+old)
	if err != nil {
		return false, err
	}
	for _, c := range append(strings.Fields(had), commits...) {
		paths, err := pathsOfCommit(dir, c)
		if err != nil {
			return false, err
		}
		if cfg.mayCommit(paths) {
			return true, nil
		}
	}
	return false, nil
}

// owes is whether a per-layer step is owed at the layer of branch.
func (w *rewrite) owes(branch string) bool {
	return w.owed.holdsAny(w.req.layerSteps(w.cfg), branch)
}

// layer is the branch of the layer the commit at place at is in, and how many
// commits of the line end with it.
func (w *rewrite) layer(at int) (branch string, end int) {
	if s := w.req.Stack; s != nil {
		for _, l := range s.Line.Layers {
			if at < l.Count {
				return l.Branch, l.Count
			}
		}
	}
	return w.req.Branch, len(w.commits)
}

// untouched is whether the run leaves the layer of branch, ending at end, as
// it was and runs nothing there.
func (w *rewrite) untouched(branch string, end int) bool {
	if w.kept == 0 || end > w.kept || w.relayered(branch, end) {
		return false
	}
	return !w.owes(branch)
}

// relayered is whether a reorder leaves the layer of branch, ending at end,
// at another commit than it was: one that moved no commit can still take a
// commit from, or give one to, the layer above.
func (w *rewrite) relayered(branch string, end int) bool {
	o := w.req.reorder()
	if o == nil {
		return false
	}
	old := o.Line.Head
	for _, l := range o.Line.Layers {
		if l.Branch == branch {
			old = l.Tip
		}
	}
	return end == 0 || o.Line.Commits[end-1] != old
}

// checkStops is every commit the run stops to check, bottom first, and which
// each_commit steps run at one it makes.
func (w *rewrite) checkStops() ([]FoldStop, map[int]bool, error) {
	steps := map[int]bool{}
	if w.req.EachCommit == EachOff || len(w.cfg.EachCommit) == 0 {
		return nil, steps, nil
	}
	var stops []FoldStop
	for i, g := range w.groups {
		pick := w.commits[g.at]
		branch, end := w.layer(g.at)
		run, tipStop, err := w.predictStop(i)
		if err != nil {
			return nil, nil, err
		}
		if len(run) == 0 {
			continue
		}
		stop := FoldStop{Commit: Commit{SHA: pick, Subject: w.subjects[pick]}}
		// A pick git fast-forwards is checked only at the end of a layer
		// where a step is owed.
		var absent []int
		for _, j := range run {
			gone, err := w.goneAtReplay(pick, w.cfg.EachCommit[j].Run)
			if err != nil {
				return nil, nil, err
			}
			if gone {
				absent = append(absent, j)
			}
		}
		kept := g.at < w.kept && (!tipStop || !w.owes(branch))
		if kept && w.mayFoldInto(g.at) {
			// The step's fold would make a new commit of it, to be checked.
			kept, w.unsure = false, true
		}
		if kept {
			stop.Unchanged = true
			if w.untouched(branch, end) {
				stop.Layer = branch
			}
			for _, j := range run {
				if !slices.Contains(absent, j) {
					stop.Steps = append(stop.Steps, w.cfg.EachCommit[j])
				}
			}
		} else {
			for _, j := range run {
				steps[j] = true
			}
			if len(absent) > 0 {
				w.unsure = true
			}
		}
		stops = append(stops, stop)
	}
	return stops, steps, nil
}

// predictStop foresees the driver's stop at group i: the each_commit steps it
// checks with, none where it does not, and whether it checks the group's layer
// as a whole, at its end.
func (w *rewrite) predictStop(i int) (steps []int, tipStop bool, err error) {
	g := w.groups[i]
	pick := w.commits[g.at]
	branch, end := w.layer(g.at)
	layerEnds := i == len(w.groups)-1 || w.groups[i+1].at >= end
	if layerEnds && (atTips(w.req.EachCommit) || w.owes(branch)) {
		var members []string
		for _, below := range w.groups[:i+1] {
			if b, _ := w.layer(below.at); b == branch {
				members = append(members, below.members...)
			}
		}
		if steps = w.calls.ofLayer(members); len(steps) > 0 {
			return steps, true, nil
		}
	}
	if !w.calls.atEndOf(w.calls.group(pick, g.members[1:])) {
		return nil, false, nil
	}
	changed, err := w.netPaths(g)
	if err != nil {
		return nil, false, err
	}
	return unionOf(w.cfg.checksCalledBy(changed), w.calls.calledAtSource(pick)), false, nil
}

// mayFoldInto is whether a step may fold its output into the commit at place at
// or one below it in its layer, which rewrites it. Which commit will own the
// output is known only as the step runs, a fixup may take a change of its paths
// back: it may be any from the first that changes them.
func (w *rewrite) mayFoldInto(at int) bool {
	branch, end := w.layer(at)
	if w.untouched(branch, end) {
		return false
	}
	return slices.ContainsFunc(w.req.layerSteps(w.cfg), func(d Deferred) bool {
		if d.Fold != FoldOwner || !d.runsAtLayer(end == len(w.commits)) {
			return false
		}
		return slices.ContainsFunc(w.groups, func(g rewriteGroup) bool {
			b, _ := w.layer(g.at)
			return b == branch && g.at <= at && slices.ContainsFunc(g.members, func(m string) bool { return touchesAny(d.Paths, w.paths[m]) })
		})
	})
}

// goneAtReplay predicts scriptAbsent for the run's checkout of sha: a script
// the worktree tracks now is gone from it at a commit that does not hold it.
func (w *rewrite) goneAtReplay(sha, run string) (bool, error) {
	if absent, err := scriptAbsent(w.req.Path, sha, run); err != nil || absent {
		return absent, err
	}
	script := repoScript(run)
	if script == "" {
		return false, nil
	}
	if has, err := gitHas(w.req.Path, sha, script); err != nil || has {
		return false, err
	}
	_, err := gitEnv(w.req.Path, nil, nil, "ls-files", "--error-unmatch", "--", script)
	return err == nil, nil
}

// netPaths is what g's commit changes once its folds are in it: a path a fold
// puts back is no part of it. Where a fold does not apply on its target alone,
// every path of the group counts.
func (w *rewrite) netPaths(g rewriteGroup) ([]string, error) {
	pick := w.commits[g.at]
	if len(g.members) == 1 {
		return w.paths[pick], nil
	}
	tree := pick + "^{tree}"
	for _, m := range g.members[1:] {
		next, clean, _, _, err := mergeTree(w.req.Path, m+"^", tree, m)
		if err != nil {
			return nil, err
		}
		if !clean {
			w.unsure = true
			var all []string
			for _, c := range g.members {
				all = append(all, w.paths[c]...)
			}
			return all, nil
		}
		tree = next
	}
	return ChangedPaths(w.req.Path, pick+"^", tree)
}

// deferredDue is the deferred steps that may run: a per-layer step at a layer
// the run changes, where its paths change, it is owed or it is forced; a step
// after the rebase where its paths may change.
func (w *rewrite) deferredDue() ([]Deferred, error) {
	if len(w.cfg.Defer) == 0 {
		return nil, nil
	}
	changed, err := mayChange(w.req.Path, w.req.Branch, w.req.target())
	if err != nil {
		return nil, err
	}
	// The layers, bottom first, those with no pick of their own too, each
	// with the paths its commits change.
	type segment struct {
		branch string
		end    int
		paths  []string
	}
	var segments []segment
	if s := w.req.Stack; s != nil {
		for _, l := range s.Line.Layers {
			segments = append(segments, segment{branch: l.Branch, end: l.Count})
		}
	}
	if n := len(segments); n == 0 || len(w.commits) > segments[n-1].end {
		segments = append(segments, segment{branch: w.req.Branch, end: len(w.commits)})
	}
	for _, g := range w.groups {
		i := slices.IndexFunc(segments, func(s segment) bool { return g.at < s.end })
		if i < 0 {
			continue
		}
		for _, m := range g.members {
			segments[i].paths = append(segments[i].paths, w.paths[m]...)
		}
	}
	if o := w.req.reorder(); o != nil {
		// A layer's step also sees what the layer gave up or took, though no
		// commit of it changed places.
		for i, l := range o.Line.Layers {
			old, err := gitEnv(w.req.Path, nil, nil, "rev-list", o.Line.Base+".."+l.Tip)
			if err != nil {
				return nil, err
			}
			was, is := strings.Fields(old), o.Line.Commits[:l.Count]
			for _, c := range o.Line.Commits {
				if slices.Contains(was, c) != slices.Contains(is, c) {
					segments[i].paths = append(segments[i].paths, w.paths[c]...)
				}
			}
		}
	}
	var out []Deferred
	for _, d := range w.cfg.Defer {
		if !w.req.selects(d) {
			continue
		}
		if !d.PerLayer() {
			if d.isDue(changed, w.req.ForceSteps, false) {
				out = append(out, d)
			}
			continue
		}
		for n, s := range segments {
			if !d.runsAtLayer(n == len(segments)-1) || w.untouched(s.branch, s.end) {
				continue
			}
			paths := s.paths
			if !w.inPlace() {
				paths = changed
			}
			if d.isDue(paths, w.req.ForceSteps, w.owed.holds(d.Run, s.branch)) {
				out = append(out, d)
				break
			}
		}
	}
	return out, nil
}

// WithOwed is d with every per-layer step the last run of branch left owed,
// which runs whatever its paths.
func (d Due) WithOwed(mainRoot string, cfg *Config, branch string) Due {
	owed := readOwedRecord(mainRoot, branch)
	for _, s := range cfg.LayerSteps() {
		if owed.holdsStep(s.Run) && !slices.ContainsFunc(d.Deferred, func(have Deferred) bool { return have.Run == s.Run }) {
			d.Deferred = append(d.Deferred, s)
		}
	}
	return d
}

// DueAtStop narrows due's checks to those of the commits the stopped rebase in
// wtPath still has to replay, with the group it stopped in: for a run that
// checks at each commit and has no per-layer step to rewrite what it passed.
// Where the sequencer's list cannot be read, due stays as it is.
func DueAtStop(wtPath string, cfg *Config, due Due) Due {
	dir, err := rebaseDir(wtPath)
	if err != nil || len(cfg.LayerSteps()) > 0 {
		return due
	}
	done, derr := readCommands(dir, doneList)
	todo, terr := readCommands(dir, todoList)
	if derr != nil || terr != nil {
		return due
	}
	done = picksAndFolds(done)
	group := len(done) - 1 // the pick of the group it stopped in
	for group > 0 && !done[group].isPick() {
		group--
	}
	var paths [][]string
	for _, c := range append(done[max(group, 0):], picksAndFolds(todo)...) {
		p, err := pathsOfCommit(wtPath, c.id)
		if err != nil {
			return due
		}
		paths = append(paths, p)
	}
	due.Checks = slices.DeleteFunc(slices.Clone(due.Checks), func(s EachCommit) bool {
		return !slices.ContainsFunc(paths, func(p []string) bool { return s.matches(p) })
	})
	return due
}
