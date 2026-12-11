package synccmd

import (
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/anlindstrom/wt/internal/agents"
	"github.com/anlindstrom/wt/internal/commands/kit"
	"github.com/anlindstrom/wt/internal/commands/syncrun"
	"github.com/anlindstrom/wt/internal/git"
	"github.com/anlindstrom/wt/internal/wtsync"
)

// FoldLook is what a fold does to the line, read from the line as it is: with
// no --onto the run folds in place, on the line's own base, and moves nothing
// onto trunk; with --onto it is made only for a line with a move! commit,
// replayed onto the target. Null in --json for any other look.
type FoldLook struct {
	// ofLine is a refusal made from the line itself, which a run makes
	// before it assesses the worktree.
	ofLine bool
	// onto is the target of a fold that moves the line, nil in place.
	onto *OntoTarget
	// analysis is the line's folds, for what a run of it may run.
	analysis wtsync.Folds
	// commits is the line's, oldest first.
	commits []string
	// look is what was asked for, for the command that runs it.
	look *StackLook
	// Base is the line's own base, which a fold in place stays on.
	Base string `json:"base"`
	// Refusal is why the run refuses the fold, the words it refuses with;
	// null when it does not. When set, Folds, Unchanged, Repointed and Held
	// are all empty and the summary is withheld.
	Refusal *string `json:"refusal"`
	// Folds is every fixup with the commit and layer it folds into, oldest
	// fixup first. A fixup above the top layer is on the line's own branch.
	Folds []FoldLookPair `json:"folds"`
	FoldLookSummary
	// Unchanged is the layers below every fold target: the fold leaves their
	// commits as they are.
	Unchanged []string `json:"unchanged"`
	// Repointed is the layers the fold gives new commits, bottom first.
	Repointed []string `json:"repointed"`
	// MayRepoint is the layers that get new commits only if a per-layer step
	// commits on them or on a layer below them.
	MayRepoint []string `json:"mayRepoint"`
	// owedCommits says a step the last run left owed may commit on the line,
	// though nothing folds.
	owedCommits bool
	// Held is the layers the run leaves on their old commits although the
	// fold changes them: a worktree holds them, or --alone.
	Held []FoldLookHeld `json:"held"`
	// endsHeld is how many of Held a worktree holds and the fold surely
	// changes, and endsSides how many side branches the run holds: it ends
	// not completed for them.
	endsHeld, endsSides int
	// Checks is what the replayed checks came to, in the order the rebase
	// made them; null for a look that replayed none.
	Checks []FoldLookCheck `json:"checks"`
	// HooksNotRun is the active hooks the run would run and the replay did
	// not; null for a look that replayed no check.
	HooksNotRun []string `json:"hooksNotRun"`
	// forks is the line's side branches' fork points, as read with the stack.
	forks []string
	// Reorders is the order! commits the fold folds, oldest first; empty
	// for none.
	Reorders []wtsync.Reorder `json:"reorders"`
	// reordered is the line as they leave it, nil for none; token is what
	// the printed run command expects of it.
	reordered *wtsync.Reordered
	token     string
}

// FoldLookSummary counts the fixup commits of Folds, no move! commit, by
// what the analysis found of each.
type FoldLookSummary struct {
	// Analysis is done; failed, when none could be analysed; or none, for a
	// refused fold or one with no fixup.
	Analysis string `json:"analysis"`
	// Fixups is the fixup commits in Folds. Done, the four outcome counts add
	// up to it; failed, they are 0.
	Fixups          int `json:"fixups"`
	AppliesAtTarget int `json:"appliesAtTarget"`
	AheadOfContext  int `json:"aheadOfContext"`
	Conflicts       int `json:"conflicts"`
	NotAnalysed     int `json:"notAnalysed"`
	// listed is the fixups the printed summary names, oldest first, and failed
	// why the analysis failed.
	listed []wtsync.FixupOutcome
	failed error
}

// The values of FoldLookSummary.Analysis.
const (
	foldAnalysisDone   = "done"
	foldAnalysisFailed = "failed"
	foldAnalysisNone   = "none"
)

// summariseFixups sums up what read found of the fixups of folds.
func summariseFixups(folds []FoldLookPair, read *syncrun.FixupsRead) FoldLookSummary {
	var fixups []string
	for _, p := range folds {
		if p.Kind == foldKindFold {
			fixups = append(fixups, p.Fixup)
		}
	}
	sum := FoldLookSummary{Analysis: foldAnalysisNone, Fixups: len(fixups)}
	switch {
	case len(fixups) == 0 || read == nil:
		return sum
	case read.Err != nil:
		sum.Analysis, sum.failed = foldAnalysisFailed, read.Err
		return sum
	}
	sum.Analysis = foldAnalysisDone
	found := map[string]wtsync.FixupOutcome{}
	for _, o := range read.Outcomes {
		found[o.Fixup] = o
	}
	for _, sha := range fixups {
		o, ok := found[sha]
		if !ok {
			o = wtsync.FixupOutcome{Fixup: sha, State: wtsync.FixupNotAnalysed, Why: "the analysis says nothing of it"}
		}
		switch o.State {
		case wtsync.FixupApplies:
			sum.AppliesAtTarget++
		case wtsync.FixupAheadOfContext:
			sum.AheadOfContext++
		case wtsync.FixupConflicts:
			sum.Conflicts++
			sum.listed = append(sum.listed, o)
		default:
			sum.NotAnalysed++
			sum.listed = append(sum.listed, o)
		}
	}
	return sum
}

// printSummary writes the summary line and, under it, each fixup that
// conflicts or is not analysed.
func (sum FoldLookSummary) printSummary(w io.Writer) {
	switch sum.Analysis {
	case foldAnalysisNone:
		return
	case foldAnalysisFailed:
		fmt.Fprintf(w, "  fold: which fixups apply could not be analysed: %s\n", kit.OneLine(sum.failed.Error()))
		return
	}
	total := kit.Count(sum.Fixups, "fixup")
	switch {
	case sum.AppliesAtTarget == 1 && sum.Fixups == 1:
		fmt.Fprintf(w, "  fold: %s, applies at its target\n", total)
	case sum.AppliesAtTarget == sum.Fixups:
		fmt.Fprintf(w, "  fold: %s, each applies at its target\n", total)
	default:
		var parts []string
		part := func(n int, one, many string) {
			switch {
			case n == 1:
				parts = append(parts, "1 "+one)
			case n > 1:
				parts = append(parts, fmt.Sprintf("%d %s", n, many))
			}
		}
		part(sum.AppliesAtTarget, "applies at its target", "apply at their target")
		part(sum.AheadOfContext, "ahead of its context", "ahead of their context")
		part(sum.Conflicts, "conflicts", "conflict")
		part(sum.NotAnalysed, "not analysed", "not analysed")
		fmt.Fprintf(w, "  fold: %s: %s\n", total, strings.Join(parts, ", "))
	}
	for _, o := range sum.listed {
		what := "conflicts"
		if o.State != wtsync.FixupConflicts {
			what = "not analysed: " + strings.TrimPrefix(kit.OneLine(o.Why), "not analysed: ")
		}
		fmt.Fprintf(w, "    %s %s\n", git.ShortID(o.Fixup, 7), what)
	}
}

// FoldLookHeld is a layer the run leaves where it is, and why.
type FoldLookHeld struct {
	Branch string `json:"branch"`
	Why    string `json:"why"`
}

// FoldLookPair is one fixup or move! commit of a FoldLook.
type FoldLookPair struct {
	// Kind is fold for a fixup!, squash! or amend! commit, move for a move!
	// commit, whose Move says what it moves.
	Kind          string        `json:"kind"`
	Fixup         string        `json:"fixup"`
	FixupSubject  string        `json:"fixupSubject"`
	FixupLayer    string        `json:"fixupLayer"`
	Target        string        `json:"target"`
	TargetSubject string        `json:"targetSubject"`
	TargetLayer   string        `json:"targetLayer"`
	Move          *FoldLookMove `json:"move"`
}

// The kinds of a FoldLookPair.
const (
	foldKindFold = "fold"
	foldKindMove = "move"
)

// FoldLookMove is what a move! commit moves: whole paths of Source, and line
// ranges of others, in Source's own line numbers.
type FoldLookMove struct {
	Source        string             `json:"source"`
	SourceSubject string             `json:"sourceSubject"`
	SourceLayer   string             `json:"sourceLayer"`
	Paths         []string           `json:"paths"`
	Lines         []wtsync.LineRange `json:"lines"`
}

// noticeFixupRefusal says on progress, ahead of the look's slow phases, that
// a fixup's target refuses the fold of look's line. It reads the fixups alone,
// the first thing a line with no order! commit is refused for; the look reads
// everything the line refuses again (wtsync.PlanFold) and prints that. It says
// nothing where the run is refused before it reads the fixups.
func noticeFixupRefusal(ctx *kit.Context, base, trunkSHA string, cfg *wtsync.Config, target *OntoTarget, look *StackLook, progress lookProgress) {
	progress.phase("resolving fixup targets")
	line, path, err := readLookLine(ctx, base, trunkSHA, target, look)
	if err != nil || runStopsAhead(cfg, line, path) {
		return
	}
	main := ctx.Repo.MainRoot
	// A line with an order! commit is not refused for its fixups' targets.
	if reorders, err := wtsync.HasReorders(main, line.Commits); err != nil || reorders {
		return
	}
	onto, upstream := line.Base, ""
	if target != nil {
		if moves, err := wtsync.HasMoves(main, line.Commits); err != nil || !moves {
			return
		}
		onto, upstream = target.SHA, target.Upstream
	}
	// In the line's worktree, as the run: a fixup may name its target by a
	// revision, HEAD~1.
	if why, err := wtsync.FixupOfCarried(path, onto, upstream, line.Branch, line.Commits); err == nil && why != "" {
		progress.line("wt: unless something else stops it first, the run will refuse the fold: %s", kit.OneLine(why))
	}
}

// runStopsAhead is whether the run of the fold of line, checked out at path,
// is refused before it reads the fixups' targets: no declaration or one that
// refuses the fold, or a line with no layer it does not take.
func runStopsAhead(cfg *wtsync.Config, line wtsync.Line, path string) bool {
	if cfg == nil {
		return true
	}
	if len(line.Layers) > 0 && cfg.StackFoldRefusal() != "" {
		return true
	}
	why, err := layerlessRefusal(path, cfg, "", line, nil, true)
	return err != nil || why != ""
}

// foldLookAt reads the stack of look and the fold a run of it makes; a nil
// fold for a run onto target with no move! commit on the line.
func foldLookAt(ctx *kit.Context, base, trunkSHA string, cfg *wtsync.Config, target *OntoTarget, look *StackLook, listed []agents.Agent, progress lookProgress) (lookedStack, *FoldLook, error) {
	looked, err := stackLookAt(ctx, base, trunkSHA, cfg, target, look, listed, progress)
	if err != nil {
		return looked, nil, err
	}
	fl, err := foldLookFor(ctx.Repo.MainRoot, cfg, looked, target, look.Alone)
	if err != nil {
		return looked, nil, err
	}
	if fl != nil {
		fl.look, fl.forks = look, wtsync.ForkPoints(looked.sides)
	}
	return looked, fl, nil
}

// foldLookFor is foldLookOf where a look has a fold to show: in place, or onto
// target for a line with a move! commit, or with an order! commit, which it
// then refuses.
func foldLookFor(main string, cfg *wtsync.Config, looked lookedStack, target *OntoTarget, alone bool) (*FoldLook, error) {
	if target != nil {
		commits, err := lineCommits(main, looked.stack)
		if err != nil {
			return nil, err
		}
		moves, err := wtsync.HasMoves(main, commits)
		if err != nil {
			return nil, err
		}
		if !moves {
			if reorders, err := wtsync.HasReorders(main, commits); err != nil || !reorders {
				return nil, err
			}
		}
	}
	return foldLookOf(main, cfg, looked, target, alone)
}

// lineCommits is the commits of s's line, oldest first.
func lineCommits(main string, s *syncrun.Stack) ([]string, error) {
	out, err := git.Run(main, "rev-list", "--reverse", s.Base+".."+s.Head)
	return strings.Fields(out), err
}

// lineDir is where the revisions s's commits name are resolved: the
// worktree of its line, where the run resolves them, else main.
func lineDir(main string, s *syncrun.Stack) string {
	if s.Top != nil && s.Top.Worktree != nil {
		return *s.Top.Worktree
	}
	return main
}

// aloneHeld is why --alone leaves a layer where it is.
const aloneHeld = "--alone leaves every layer on its old commits"

// foldLookOf reads the fold the run of s would make from the commits of its
// line, as the run decides it: the refusals it makes before it writes
// anything, the layers a worktree holds, and --alone.
func foldLookOf(main string, cfg *wtsync.Config, looked lookedStack, target *OntoTarget, alone bool) (*FoldLook, error) {
	s := looked.stack
	dir := lineDir(main, s)
	commits, err := lineCommits(main, s)
	if err != nil {
		return nil, err
	}
	fl := &FoldLook{commits: commits, Base: s.Base, Folds: []FoldLookPair{}, Unchanged: []string{}, Repointed: []string{}, MayRepoint: []string{}, Held: []FoldLookHeld{},
		FoldLookSummary: summariseFixups(nil, nil), Reorders: []wtsync.Reorder{}}
	onto, upstream := s.Base, ""
	if target != nil {
		fl.onto, onto, upstream = target, target.SHA, target.Upstream
	}
	var why string
	if len(s.Layers) > 0 {
		why = cfg.StackFoldRefusal()
	} else if why, err = layerlessRefusal(dir, cfg, looked.work, looked.line, target, true); err != nil {
		return nil, err
	}
	var plan wtsync.FoldPlan
	if why == "" {
		if plan, why, err = wtsync.PlanFold(dir, cfg, looked.line, onto, upstream, wtsync.ReorderContext{Onto: target != nil, Sides: looked.sides}); err != nil {
			return nil, err
		}
	}
	if why != "" {
		fl.Refusal, fl.ofLine = &why, true
		return fl, nil
	}
	reordered, moves := plan.Reordered, plan.Moves
	pairs, err := wtsync.FoldPairs(dir, commits)
	if err != nil {
		return nil, err
	}
	layerAt := func(i int) string {
		for _, l := range s.Layers {
			if i < l.Commits {
				return l.Branch
			}
		}
		return s.Branch
	}
	fl.analysis = wtsync.Folds{Pairs: pairs, Moves: moves}
	lowest := len(commits)
	for _, p := range pairs {
		fl.Folds = append(fl.Folds, FoldLookPair{Kind: foldKindFold, Fixup: p.Fixup, FixupSubject: p.FixupSubject, FixupLayer: layerAt(p.FixupAt),
			Target: p.Target, TargetSubject: p.TargetSubject, TargetLayer: layerAt(p.TargetAt)})
		lowest = min(lowest, p.TargetAt)
	}
	at := map[string]int{}
	for i, c := range commits {
		at[c] = i
	}
	for _, m := range moves {
		fl.Folds = append(fl.Folds, FoldLookPair{Kind: foldKindMove, Fixup: m.Commit, FixupSubject: m.Subject, FixupLayer: layerAt(at[m.Commit]),
			Target: m.Target, TargetSubject: m.TargetSubject, TargetLayer: layerAt(at[m.Target]),
			Move: &FoldLookMove{Source: m.Source, SourceSubject: m.SourceSubject, SourceLayer: layerAt(at[m.Source]),
				Paths: append([]string{}, m.Paths...), Lines: append([]wtsync.LineRange{}, m.Lines...)}})
		lowest = min(lowest, at[m.Target])
	}
	slices.SortStableFunc(fl.Folds, func(a, b FoldLookPair) int { return at[a.Fixup] - at[b.Fixup] })
	if reordered != nil {
		fl.reordered, fl.Reorders = reordered, reordered.Moves
	}
	fl.FoldLookSummary = summariseFixups(fl.Folds, s.Fixups)
	// A step that commits on a layer moves it and every layer above it: one a
	// reorder re-points, or one the last run left a step owed at.
	owed := wtsync.MayCommitOwed(main, cfg, s.Branch)
	fl.owedCommits = owed(s.Branch) || slices.ContainsFunc(s.Layers, func(l syncrun.StackLayer) bool { return owed(l.Branch) })
	committed := false
	for _, l := range s.Layers {
		changes := onto != s.Base || len(fl.Folds) > 0 && l.Commits > lowest || reordered != nil && reordered.Repoints(l.Branch)
		committed = committed || !changes && owed(l.Branch)
		may := !changes && committed
		if changes && reordered != nil && !committed {
			if committed, err = wtsync.MayCommitAt(dir, cfg, reordered, l.Branch); err != nil {
				return nil, err
			}
		}
		changes = changes || may
		switch {
		case alone:
			fl.Held = append(fl.Held, FoldLookHeld{Branch: l.Branch, Why: aloneHeld})
		case !changes:
			fl.Unchanged = append(fl.Unchanged, l.Branch)
		case (wtsync.LayerHolder{State: l.State}).Holds():
			why := l.State
			if l.StateDetail != nil {
				why += ": " + *l.StateDetail
			}
			fl.Held = append(fl.Held, FoldLookHeld{Branch: l.Branch, Why: why})
			if !may {
				fl.endsHeld++
			}
		case may:
			fl.MayRepoint = append(fl.MayRepoint, l.Branch)
		default:
			fl.Repointed = append(fl.Repointed, l.Branch)
		}
	}
	if !alone {
		held := map[string]string{}
		for _, x := range s.SideBranches {
			if (wtsync.LayerHolder{State: x.State}).Holds() {
				held[x.Branch] = x.State
			}
		}
		plan := wtsync.PlanSides(looked.sides, false, func(branch string) string { return held[branch] }, func(x wtsync.SideBranch) bool {
			return onto != s.Base || len(fl.Folds) > 0 && x.Count > lowest || reordered != nil && x.Count > reordered.Prefix
		})
		for _, hold := range plan {
			if hold.Rule != wtsync.SideFree && hold.Rule != wtsync.SideBackup {
				fl.endsSides++
			}
		}
	}
	return fl, nil
}

// printFoldLook is the look's lines for a fold in place: what folds into
// what, and which layers change.
func printFoldLook(w io.Writer, fl *FoldLook) {
	if fl.Refusal != nil {
		fmt.Fprintf(w, "  the run refuses the fold, and nothing moves:\n")
		printLines(w, 2, *fl.Refusal)
		return
	}
	nothing := len(fl.Folds) == 0 && len(fl.Reorders) == 0
	switch {
	case nothing && !fl.owedCommits:
		fmt.Fprintf(w, "  no fixup!, squash! or amend! commit on the line: the fold changes nothing\n")
		return
	case nothing:
		fmt.Fprintf(w, "  no fixup!, squash! or amend! commit on the line: nothing folds, and a step the last run left owed runs and may commit\n")
	case len(fl.Reorders) > 0:
		fmt.Fprintf(w, "  %s in place on the line's own base %s, nothing is rebased onto trunk:\n",
			kit.Count(len(fl.Reorders), "reorder"), git.ShortID(fl.Base, 7))
		for _, r := range fl.Reorders {
			fmt.Fprintf(w, "    %s\n", reorderLine(r))
		}
	case fl.onto != nil:
		fmt.Fprintf(w, "  %s as the line is replayed onto %s:\n", foldVerb(fl.Folds), fl.onto.Short())
	default:
		fmt.Fprintf(w, "  %s in place on the line's own base %s, nothing is rebased onto trunk:\n",
			foldVerb(fl.Folds), git.ShortID(fl.Base, 7))
	}
	moves := 0
	for _, p := range fl.Folds {
		fmt.Fprintf(w, "    %s %s  → %s %s  (layer %s)\n", git.ShortID(p.Fixup, 7), kit.OneLine(p.FixupSubject),
			git.ShortID(p.Target, 7), kit.OneLine(p.TargetSubject), p.TargetLayer)
		if m := p.Move; m != nil {
			moves++
			fmt.Fprintf(w, "      moves %s of %s %s  (layer %s)\n", wtsync.MoveWhat(m.Paths, m.Lines), git.ShortID(m.Source, 7), kit.OneLine(m.SourceSubject), m.SourceLayer)
		}
	}
	fl.printSummary(w)
	if moves > 0 {
		fmt.Fprintf(w, "  a move! commit needs the run's checks at its target and source: --each-commit=targets\n")
	}
	if len(fl.Held) > 0 && fl.Held[0].Why == aloneHeld {
		fmt.Fprintf(w, "  --alone: no layer moves; each stays on its old commits\n")
		return
	}
	fmt.Fprintf(w, "  layers unchanged: %s; re-pointed: %s\n", listOrNone(fl.Unchanged), listOrNone(fl.Repointed))
	if len(fl.MayRepoint) > 0 {
		fmt.Fprintf(w, "  may be re-pointed, if a step commits on them or below: %s\n", strings.Join(fl.MayRepoint, ", "))
	}
	if len(fl.Held) > 0 {
		held := make([]string, len(fl.Held))
		for i, h := range fl.Held {
			held[i] = h.Branch + " (" + h.Why + ")"
		}
		fmt.Fprintf(w, "  held where they are: %s\n", strings.Join(held, ", "))
	}
}

func listOrNone(names []string) string {
	if len(names) == 0 {
		return "none"
	}
	return strings.Join(names, ", ")
}

// foldVerb is "1 fixup folds", "2 fixups fold", or with move! commits
// among them "1 fixup and 1 move fold".
func foldVerb(folds []FoldLookPair) string {
	moves := 0
	for _, p := range folds {
		if p.Move != nil {
			moves++
		}
	}
	fixups := len(folds) - moves
	switch {
	case moves == 0 && fixups == 1:
		return "1 fixup folds"
	case moves == 0:
		return kit.Count(fixups, "fixup") + " fold"
	case fixups == 0 && moves == 1:
		return "1 move folds"
	case fixups == 0:
		return kit.Count(moves, "move") + " fold"
	}
	return kit.Count(fixups, "fixup") + " and " + kit.Count(moves, "move") + " fold"
}

// printFoldDetail is wt sync <work> --stack --autosquash for a look with a
// fold: the worktree and what the run does with it. A run folds the line on
// its own base, or onto --onto's target, so nothing is said of a rebase onto
// trunk.
func printFoldDetail(w io.Writer, work string, a wtsync.Assessment, fl *FoldLook) {
	where := "in place"
	if fl.onto != nil {
		where = "onto " + fl.onto.Ref
	}
	fmt.Fprintf(w, "\n%s  folds %s\n", work, where)
	printFacts(w, a)
	fmt.Fprintf(w, "  run     %s\n", foldVerdict(work, a, fl))
	if a.PlanFile != "" {
		fmt.Fprintf(w, "  plan    %s\n", a.PlanFile)
	}
	printErrorAndHandover(w, a)
	fmt.Fprintln(w)
	printFoldLook(w, fl)
}

// stackRunLine is runVerdict for a --stack look with no fold of its own to
// show, with the verdict the run gives a stack and refusal, why the run
// refuses its stack. A fold onto a target shows none without a move! commit,
// and the command a run of it takes carries its flags.
func stackRunLine(work string, a wtsync.Assessment, mode verdictMode, target *OntoTarget, look *StackLook, refusal string) string {
	if refusal != "" {
		return "refused: " + refusal
	}
	_, v, why := mode.verdict(a)
	switch {
	case v == wtsync.SkipRun:
		return "skipped: " + why
	case v != wtsync.Proceed:
		return "refused: " + why
	case mode.rewrites:
		return foldCommand(work, target, look, false) + proseLine + foldDoes(target) + asksFirst(a)
	}
	return runVerdict(work, a)
}

// foldFlags is the flags that name the fold of the stack of look, onto target
// when not nil.
func foldFlags(target *OntoTarget, look *StackLook) string {
	flags := "--stack --autosquash"
	if t := target; t != nil {
		flags += " --onto " + syncrun.ShellArg(t.Ref)
		if t.UpstreamRef != "" {
			flags += " --upstream " + syncrun.ShellArg(t.UpstreamRef)
		}
	}
	if look != nil {
		for _, l := range look.Layers {
			flags += " --layer " + kit.ShellQuote(l)
		}
		if look.Alone {
			flags += " --alone"
		}
		if look.NoSideBranches {
			flags += " --no-side-branches"
		}
	}
	if look.replaysChecks() {
		flags += " --each-commit=targets"
	}
	return flags
}

// foldCommand is the command that runs a fold of work's line, onto target
// when not nil, with more flags after the fold's own.
func foldCommand(work string, target *OntoTarget, look *StackLook, moves bool, more ...string) string {
	flags := foldFlags(target, look)
	if moves && !look.replaysChecks() {
		flags += " --each-commit=targets"
	}
	return rebaseCommand(work, append([]string{flags}, more...)...)
}

// rebaseCommand is wt sync rebase of work with flags, as printed for pasting
// into a shell. A work name that reads as a flag goes last, after --.
func rebaseCommand(work string, flags ...string) string {
	if strings.HasPrefix(work, "-") {
		return "wt sync rebase " + strings.Join(flags, " ") + " -- " + syncrun.ShellArg(work)
	}
	return "wt sync rebase " + syncrun.ShellArg(work) + " " + strings.Join(flags, " ")
}

// proseLine starts the line under a run line's command.
const proseLine = "\n          "

// foldDoes is what a run of foldCommand does, for a verdict.
func foldDoes(target *OntoTarget) string {
	if target != nil {
		return "folds the line and moves it onto " + target.Ref
	}
	return "folds the line in place"
}

func asksFirst(a wtsync.Assessment) string {
	if len(a.Sessions) == 0 {
		return ""
	}
	return "; asks first: " + kit.WhoLabel(a.Sessions) + " is in it"
}

// refuse makes fl the look of a fold the run refuses for why.
// refuseAllowed is refuse for a divergence --allow-diverged lifts: the run
// still starts on the reorder, so its token stays the reorder's.
func (fl *FoldLook) refuseAllowed(why string, allowed bool) {
	reordered, token := fl.reordered, fl.token
	fl.refuse(why)
	if allowed {
		fl.reordered, fl.token = reordered, token
	}
}

func (fl *FoldLook) refuse(why string) {
	fl.Refusal, fl.analysis = &why, wtsync.Folds{}
	fl.Folds, fl.Unchanged, fl.Repointed, fl.Held = []FoldLookPair{}, []string{}, []string{}, []FoldLookHeld{}
	fl.MayRepoint, fl.endsHeld, fl.endsSides = []string{}, 0, 0
	fl.Reorders, fl.reordered, fl.token = []wtsync.Reorder{}, nil, ""
	fl.FoldLookSummary = summariseFixups(nil, nil)
}

// foldVerdict is runVerdict for a fold in place, with the verdict the run
// gives a stack.
func foldVerdict(work string, a wtsync.Assessment, fl *FoldLook) string {
	_, v, why := verdictMode{stack: true, rewrites: true}.verdict(a)
	switch {
	case fl.ofLine && fl.Refusal != nil:
		return "refused: the fold: " + kit.OneLine(*fl.Refusal)
	case v == wtsync.SkipRun:
		return "skipped: " + why
	case v != wtsync.Proceed:
		return "refused: " + why
	case fl.Refusal != nil:
		return "refused: the fold: " + kit.OneLine(*fl.Refusal)
	}
	verdict := foldCommand(work, fl.onto, fl.look, slices.ContainsFunc(fl.Folds, func(p FoldLookPair) bool { return p.Move != nil })) +
		proseLine + foldDoes(fl.onto)
	switch {
	case fl.token != "":
		verdict = rebaseCommand(work, foldFlags(fl.onto, fl.look), "--expect "+fl.token) + proseLine + "folds the line in place"
	case len(fl.Folds) == 0 && len(fl.Reorders) == 0:
		verdict = rebaseCommand(work, "--stack --autosquash") + proseLine + "has no fixup to fold"
	}
	var held []string
	if fl.endsHeld > 0 {
		held = append(held, kit.Count(fl.endsHeld, "layer")+" held")
	}
	if fl.endsSides > 0 {
		held = append(held, kit.Count(fl.endsSides, "side branch", "side branches")+" held")
	}
	if len(held) > 0 {
		verdict += "; ends not completed: " + strings.Join(held, ", ")
	}
	return verdict + asksFirst(a)
}
