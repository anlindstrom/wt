package synccmd

import (
	"errors"
	"fmt"
	"strings"

	"github.com/anlindstrom/wt/internal/commands/kit"
	"github.com/anlindstrom/wt/internal/commands/syncrun"
	"github.com/anlindstrom/wt/internal/git"
	"github.com/anlindstrom/wt/internal/jsonout"
	"github.com/anlindstrom/wt/internal/repo"
	"github.com/anlindstrom/wt/internal/wtsync"
)

// readStack reads the stack held on the named worktree's line, for --stack,
// before anything is fetched further or moved: a line that cannot be one is
// refused here. It lists the layers and what holds each.
func (r *RunPlan) readStack() error {
	if r.opts.Stack == nil {
		return nil
	}
	b := r.branches[0]
	declared := r.cfg.StackFoldRefusal()
	base := r.trunkSHA
	if r.target != nil {
		base = r.target.cutoff()
	}
	line, err := syncrun.ReadLine(r.ctx, b, base, r.opts.Stack.Layers)
	r.layered = err == nil && len(line.Layers) > 0
	if r.layered && r.trunkAfterRead {
		// Read again: local trunk may have been one of the layers, and the
		// run works on the line as it is once trunk has moved.
		r.syncTrunk()
		line, err = syncrun.ReadLine(r.ctx, b, base, r.opts.Stack.Layers)
	}
	r.layerless = err == nil && len(line.Layers) == 0
	r.alone = r.layerless && r.opts.Stack.Autosquash
	// A fold of a line with no layer has its own rule for the declaration.
	if declared != "" && !r.alone {
		return errors.New(declared)
	}
	if err != nil {
		return err
	}
	if r.target != nil {
		if why := r.target.onLine(r.ctx, line, r.trunkSHA, r.parts[b].work); why != "" {
			return errors.New(why + "; nothing is rebased")
		}
	}
	switch {
	case r.alone:
		why, err := layerlessRefusal(r.parts[b].wt.Path, r.cfg, r.parts[b].work, line, r.target, true)
		if err != nil {
			return err
		}
		if why != "" {
			return errors.New(why)
		}
	case len(line.Layers) == 0:
		return noLayerRefusal(r.parts[b].work)
	}
	if rev := r.opts.Stack.Edit; rev != "" {
		e, err := editOnLine(r.ctx.Repo.MainRoot, rev, line, r.parts[b].work)
		if err != nil {
			return err
		}
		r.edit = e
	}
	r.line = line
	r.printFoldHeader(r.parts[b].work, line.Base)
	listed, err := r.listAgents()
	if err != nil {
		return err
	}
	holders, err := syncrun.ReadHolders(r.ctx, line, listed, r.opts.Clock())
	if err != nil {
		return err
	}
	s := syncrun.StackOf(line, r.opts.Stack.Autosquash, holders, r.parts[b].wt.Path)
	if !r.opts.Stack.NoSideBranches {
		if r.sides, err = readSides(r.ctx, line, r.trunkSHA, r.target); err != nil {
			return fmt.Errorf("the branches off the line of %s could not be read: %w; --no-side-branches leaves them out", r.parts[b].work, err)
		}
		sideHolders, err := syncrun.ReadSideHolders(r.ctx, r.sides, listed, r.opts.Clock())
		if err != nil {
			return err
		}
		syncrun.SetSides(s, r.sides, sideHolders, aloneSides(r.opts.Alone))
	}
	if r.opts.Stack.Autosquash || r.opts.Stack.Edit != "" {
		if err := r.readReorder(line); err != nil {
			return err
		}
	}
	if r.opts.Stack.Autosquash {
		// Named before anything replays; a warning, so the run goes ahead.
		dir := r.parts[b].wt.Path
		// What each fixup names, read once: the gaps are of these targets,
		// and under the lock the run refuses any other.
		pairs, err := wtsync.FoldPairs(dir, line.Commits)
		if err != nil {
			return err
		}
		r.folds = wtsync.TargetsOf(pairs)
		if r.planned != nil {
			r.planned.Pairs = pairs
		}
		r.gaps, r.gapsRead = syncrun.ContextGaps(dir, line, r.folds, s, r.cfg, r.target == nil)
		wtsync.OfferByGit(dir, line.Commits, r.trunkSHA, r.gaps)
		r.gapsUnchecked = s.ContextUnchecked
		r.noted = wtsync.Noted(s.Fixups.Outcomes)
	}
	r.shape = lineShape(line, r.sides)
	syncrun.PrintLayers(r.w, s)
	if r.opts.Alone {
		if err := r.layersLeftAlone(b, line); err != nil {
			return err
		}
	}
	r.opts.Journal.SetSync(b, func(jp *syncrun.SyncParticipant) {
		jp.Stack = s
		if r.opts.Stack.Autosquash || r.opts.Steps != nil || r.edit != nil {
			jp.Fold = &syncrun.StackFold{InPlace: r.foldsInPlace(), Base: line.Base, Moves: []syncrun.FoldMove{}, Reorders: []wtsync.Reorder{}}
			if r.reorder != nil {
				jp.Fold.Reorders = r.reorder.Moves
			}
		}
	})
	return nil
}

// lineShape is the layers and side branches of a line as the run reads them,
// to tell one added, moved or gone.
func lineShape(line wtsync.Line, sides []wtsync.SideBranch) string {
	var b strings.Builder
	for _, l := range line.Layers {
		fmt.Fprintf(&b, "layer %s %s %d\n", l.Branch, l.Tip, l.Count)
	}
	for _, s := range sides {
		fmt.Fprintf(&b, "side %s %s %s %s %q %s\n", s.Branch, s.Tip, s.Fork, s.On, s.Left, s.With)
	}
	return b.String()
}

// lockedLine is the line, its side branches and its own remote as they stand
// under the lock.
type lockedLine struct {
	line  wtsync.Line
	sides []wtsync.SideBranch
	own   *wtsync.Own
	err   error
}

func (r *RunPlan) readLocked(b string) lockedLine {
	var now lockedLine
	// What the run's fetch said of a ref that has not moved since still holds.
	if now.own, now.err = rereadOwn(r.own); now.err != nil {
		return now
	}
	base := r.trunkSHA
	if r.target != nil {
		base = r.target.cutoff()
	}
	now.line, now.err = syncrun.ReadLine(r.ctx, b, base, r.opts.Stack.Layers)
	if now.err == nil && !r.opts.Stack.NoSideBranches {
		now.sides, now.err = readSides(r.ctx, now.line, r.trunkSHA, r.target)
	}
	return now
}

var rereadOwn = (*wtsync.Own).Reread

// rebase is the rebase a run makes: the package's tests hold each one to
// what wtsync.RewriteDue said of its request.
var rebase = wtsync.Rebase

// changedSinceRead is why the line's layers, its side branches or its own
// remote are no longer what the run read; "" when they are.
func (r *RunPlan) changedSinceRead(b string, now lockedLine) string {
	if now.err != nil {
		return "the line and its own remote could not be read again: " + now.err.Error() + "; nothing is rebased"
	}
	own := syncrun.OwnStateOf(now.own, b)
	was := syncrun.OwnStateOf(r.own, b)
	if own.Uncompared != "" && own.Uncompared != was.Commit && own.Uncompared != was.Uncompared {
		return own.Why + ", which changed since it was read; nothing is rebased: run it again"
	}
	if (own.State == wtsync.OwnBehind || own.State == wtsync.OwnDiverged) &&
		(own.State != was.State || own.Commit != was.Commit) {
		return "its own remote (" + own.Ref + ") changed since it was read; nothing is rebased: run it again"
	}
	if lineShape(now.line, now.sides) != r.shape {
		return "the line's layers or side branches changed since they were read; nothing is rebased: run it again"
	}
	return ""
}

// again is the command that starts a --stack --autosquash run of work over,
// with the scope it was given; "" for any other run.
func (r *RunPlan) again(work string) string {
	st := r.opts.Stack
	if st == nil || !st.Autosquash {
		return ""
	}
	var flags []string
	if r.opts.EachCommit != "" {
		flags = append(flags, "--each-commit="+r.eachCommit)
	}
	for _, f := range []struct {
		set  bool
		flag string
	}{{r.opts.Push == syncrun.PushNever, "--no-push"}, {r.opts.NoFetch, "--no-fetch"},
		{r.opts.NoFFTrunk, "--no-ff-trunk"}, {r.opts.AllowDiverged, "--allow-diverged"}} {
		if f.set {
			flags = append(flags, f.flag)
		}
	}
	return foldCommand(work, r.target, &StackLook{Autosquash: true, Layers: st.Layers, Alone: r.opts.Alone, NoSideBranches: st.NoSideBranches}, false, flags...)
}

// readReorder reads the line's order! commits as the run will fold them, and
// the token of what it then starts on. For a fold it reads everything the
// line refuses a fold for, as the look does (wtsync.PlanFold), so the run
// refuses for it before it assesses the worktree.
func (r *RunPlan) readReorder(line wtsync.Line) error {
	dir := r.parts[r.branches[0]].wt.Path
	ctx := wtsync.ReorderContext{Onto: r.target != nil, Edit: r.opts.Stack.Edit != "", Sides: r.sides}
	var o *wtsync.Reordered
	var why string
	var err error
	if r.opts.Stack.Autosquash {
		// In place unless --onto names where the line goes, as the rebase is
		// asked for (request).
		onto := r.tgt.Onto
		if r.target == nil || r.edit != nil {
			onto = line.Base
		}
		var plan wtsync.FoldPlan
		plan, why, err = wtsync.PlanFold(dir, r.cfg, line, onto, r.tgt.Upstream, ctx)
		o = plan.Reordered
		if err == nil && why == "" {
			r.planned, r.plannedOnto, r.plannedUpstream = &wtsync.Folds{Moves: plan.Moves}, onto, r.tgt.Upstream
		}
	} else {
		o, why, err = wtsync.PlanReorder(dir, line, ctx)
	}
	if err != nil {
		return err
	}
	if why != "" {
		if !strings.HasSuffix(why, "nothing is rebased") {
			why += "; nothing is rebased"
		}
		return errors.New(why)
	}
	if o == nil {
		return nil
	}
	r.reorder = o
	r.reorderToken, err = reorderToken(r.ctx, r.trunk, r.trunkSHA, line, r.sides, syncrun.OwnStateOf(r.own, line.Branch), o)
	return err
}

// reorderMoved is why what the reorder was read from is no longer so: a
// layer or side branch added, moved or gone since, which lineMoved's look at
// what was already read cannot see. "" when it all holds.
func (r *RunPlan) reorderMoved(b string, now lockedLine) string {
	var token string
	err := now.err
	if err == nil {
		token, err = reorderToken(r.ctx, r.trunk, r.trunkSHA, now.line, now.sides, syncrun.OwnStateOf(now.own, b), r.reorder)
	}
	switch {
	case err != nil:
		return "what the reorder was read from could not be read again: " + err.Error() + "; nothing is rebased"
	case token != r.reorderToken:
		return "the line's layers or side branches changed since the reorder was read; nothing is rebased: run the look again"
	}
	return ""
}

// namesReorder is whether the run is a fold or edit of the one line named
// that has an order! commit. It reads only the subjects above trunk, so a line
// with none fails, and moves local trunk, where it did without this look: what
// cannot be read here is left for readStack to refuse.
func (r *RunPlan) namesReorder(works []string) bool {
	st := r.opts.Stack
	if st == nil || !st.Autosquash && st.Edit == "" || r.target != nil || len(works) != 1 {
		return false
	}
	wt, err := kit.LocateBranch(r.ctx, works[0])
	if err != nil {
		return false
	}
	commits, err := git.Lines(r.ctx.Repo.MainRoot, "rev-list", r.trunkSHA+"..refs/heads/"+wt.Branch)
	if err != nil {
		return false
	}
	marked, err := wtsync.HasReorders(r.ctx.Repo.MainRoot, commits)
	return err == nil && marked
}

// noLayerRefusal refuses --stack for the line of work when no layer branch is
// on it.
func noLayerRefusal(work string) error {
	return fmt.Errorf("no layer branch is on the line of %s: nothing for --stack to move; wt sync rebase %s rebases it alone", work, work)
}

// foldHeader is what the header of a fold in place says, apart from the
// line and its base.
type foldHeader struct {
	label, onto, trunkSHA, fetched string
}

// printFoldHeader prints the header of a run that folds work in place on
// its own base, once.
func (r *RunPlan) printFoldHeader(work, base string) {
	h := r.foldHeader
	if h == nil {
		return
	}
	r.foldHeader = nil
	verb := "folds " + work
	switch {
	case r.opts.Stack.Autosquash:
	case r.edit != nil:
		verb = "edits " + work
	default:
		verb = "runs its steps over " + work
	}
	fmt.Fprintf(r.w, "%s  %s in place on its own base %s\n", h.label, verb, git.ShortID(base, 7))
	fmt.Fprintf(r.w, "the declaration and its scripts are read from trunk, %s %s %s\n", h.onto, h.trunkSHA, h.fetched)
	if r.opts.Stack.Autosquash {
		fmt.Fprintln(r.w, "the fold's own stops are not simulated before it runs")
	}
}

// flushFoldHeader prints the plain header in place of a fold's own when the
// run stops before the line is read, so a failure still says what was run.
func (r *RunPlan) flushFoldHeader() {
	if h := r.foldHeader; h != nil {
		r.foldHeader = nil
		fmt.Fprintf(r.w, "%s  onto %s %s %s\n", h.label, h.onto, h.trunkSHA, h.fetched)
	}
}

// foldsInPlace is whether the run folds the line on its own base: with
// --autosquash and no --onto, with wt sync steps --stack, and with --edit.
// A run that folds the line does not rebase it onto trunk, which is only
// what it is assessed against.
func (r *RunPlan) foldsInPlace() bool {
	st := r.opts.Stack
	return st != nil && ((st.Autosquash && r.opts.Onto == "") || r.opts.Steps != nil || st.Edit != "")
}

// lineMoved is why the line or a layer is no longer what readStack read,
// or the worktree at path is no longer on the line's branch at its tip; ""
// when everything is as read.
func (r *RunPlan) lineMoved(b, path string) string {
	main := r.ctx.Repo.MainRoot
	// The rebase moves whatever the worktree has checked out: it must still
	// be the line's branch, at the line's tip.
	if ref, on := repo.OnBranch(path, b); !on {
		return fmt.Sprintf("the worktree is no longer on %s (HEAD is %q); nothing is rebased: run it again", b, ref)
	}
	if head, err := git.Run(path, "rev-parse", "--verify", "HEAD"); err != nil || head != r.line.Head {
		return fmt.Sprintf("the line moved since it was read (%s then, %s now); nothing is rebased: run it again", git.ShortID(r.line.Head, 7), git.ShortID(head, 7))
	}
	if tip, err := git.Run(main, "rev-parse", "--verify", "refs/heads/"+b); err != nil || tip != r.line.Head {
		return fmt.Sprintf("the line moved since it was read (%s then, %s now); nothing is rebased: run it again", git.ShortID(r.line.Head, 7), git.ShortID(tip, 7))
	}
	for _, l := range r.line.Layers {
		if tip, err := git.Run(main, "rev-parse", "--verify", "refs/heads/"+l.Branch); err != nil || tip != l.Tip {
			return fmt.Sprintf("layer %s moved since it was read (%s then, %s now); nothing is rebased: run it again", l.Branch, git.ShortID(l.Tip, 7), git.ShortID(tip, 7))
		}
	}
	return ""
}

// retargeted is why the run does not go on with the targets it analysed: a
// tag or another ref a fixup names may have moved while the run asked and
// waited for the lock. "" when each fixup req replays names what it did.
func (r *RunPlan) retargeted(b string, req wtsync.Request, locked lockedLine) string {
	st := r.opts.Stack
	if st == nil || !st.Autosquash {
		return ""
	}
	if r.reorder != nil {
		if why := r.reorderMoved(b, locked); why != "" {
			return why
		}
	}
	look := &StackLook{Autosquash: true, Layers: st.Layers, Alone: r.opts.Alone, NoSideBranches: st.NoSideBranches,
		EachCommit: r.opts.EachCommit}
	again := "nothing is rebased: run the look again: wt sync " + r.parts[b].work + " " + foldFlags(r.target, look)
	path := req.Path
	pairs, err := wtsync.FoldPairs(path, r.line.Commits)
	var skip map[string]bool
	if err == nil {
		skip, err = wtsync.LeftOut(r.cfg, req)
		// The rebase holds git's list to the same commits.
		req.Stack.LeftOut = skip
	}
	if err != nil {
		return "what the fixups name could not be read again: " + err.Error() + "; " + again
	}
	now := wtsync.TargetsOf(pairs)
	named := func(target, none string) string {
		if target == "" {
			return none
		}
		return git.ShortID(target, 7)
	}
	for _, c := range r.line.Commits {
		if was := r.folds[c]; was != now[c] && !skip[c] {
			subject, _ := git.Run(path, "log", "-1", "--format=%s", c) // only names it
			return fmt.Sprintf("%s %q was analysed naming %s and now names %s; %s", git.ShortID(c, 7), kit.OneLine(subject),
				named(was, "no one commit"), named(now[c], "no one commit"), again)
		}
	}
	return ""
}

// putBackStack puts back a --stack rebase that stopped at a stop a person
// owns when its plan could not be recorded: a handover with no plan would
// leave a resume nothing to check the layers against.
func (r *RunPlan) putBackStack(b string, p *participant, res wtsync.Result, why string) {
	main := r.ctx.Repo.MainRoot
	head, busy, aerr := wtsync.AbortRebase(p.wt.Path)
	if err := wtsync.DropStackMap(main, res.Layers); err != nil {
		fmt.Fprintf(r.w, "  note: the markers of the layers' new tips could not all be removed (%v): wt sync doctor --prune clears them\n", err)
	}
	ferr := wtsync.ForgetStack(main, r.epoch)
	if aerr != nil || busy || head != res.OldTip {
		r.rebaseFailed(b, p, res, fmt.Errorf("%s, and the rebase could not be put back", why))
		return
	}
	restored := why + "; the rebase is put back"
	if ferr != nil {
		// The safety ref stays: it is how undo finds this run, and with it
		// the record to remove.
		restored += fmt.Sprintf("; the stack's record could not be removed (%v): wt sync undo %s removes it", ferr, p.work)
	} else if err := wtsync.DeleteSafety(main, res.Safety); err != nil {
		fmt.Fprintf(r.w, "  note: %v\n", err)
	}
	fmt.Fprintf(r.w, "  ✗ restored: %s\n", restored)
	r.opts.Journal.SetSync(b, func(jp *syncrun.SyncParticipant) {
		jp.Result, jp.Reason, jp.After = syncrun.ResultRestored, jsonout.Strp(restored), jsonout.Strp(res.OldTip)
	})
	r.settle("restored", "✗ "+p.work+"  "+restored, p.work+" (restored)")
}

// stackRecord writes the record of a --stack run before its rebase starts,
// so a resume or an undo knows the line and its layers however the run
// ends; nil for any other run. A record that cannot be written refuses the
// run.
func (r *RunPlan) stackRecord(b string, p *participant, req wtsync.Request) (*wtsync.StackRecord, error) {
	st := r.opts.Stack
	if st == nil {
		return nil, nil
	}
	rec := &wtsync.StackRecord{Epoch: r.epoch, Work: p.work, Branch: b, Path: p.wt.Path, Onto: req.Onto, OntoRef: r.ontoRef(), Upstream: req.Upstream,
		Autosquash: st.Autosquash, InPlace: r.opts.Steps != nil, Force: r.opts.Force, Line: r.line, Edit: r.edit, Sides: r.sides,
		// Before anything moves: the lease of each push is what the remote
		// held when the run began.
		Pushes: syncrun.PushesOf(r.own, r.line)}
	if r.reorder != nil {
		rec.Reorders = r.reorder.Moves
	}
	if st.Autosquash {
		rec.FoldTargets = r.folds
	}
	if st.Autosquash && r.gapsRead {
		rec.Context = &wtsync.RunContext{Gaps: r.gaps, Unchecked: r.gapsUnchecked}
		if len(r.noted) > 0 {
			rec.Noted = &wtsync.NotedFixups{Fixups: r.noted}
		}
	}
	if err := wtsync.WriteStackRecord(r.ctx.Repo.MainRoot, rec); err != nil {
		return rec, err
	}
	if r.opts.Alone {
		// A resume of this run's handover must move no layer either.
		if err := syncrun.MarkAlone(r.ctx.Repo.MainRoot, r.epoch); err != nil {
			return rec, err
		}
	}
	return rec, nil
}

// finishStack checks and moves the layers once the line's rebase has
// finished, and records what came of them. restored says an edit run's line
// was put back at the tip the run found; ferr is the finish's own error.
func (r *RunPlan) finishStack(b string, p *participant, res wtsync.Result, head string) (restored bool, ferr error) {
	st := r.opts.Stack
	if st == nil {
		return
	}
	if r.stackBroken != "" {
		r.unverified = "no layer moved"
		fmt.Fprintf(r.w, "  ✗ no layer moved: %s; the line is rebased, wt sync undo %s puts it back\n", r.stackBroken, p.work)
		if err := wtsync.DropStackMap(r.ctx.Repo.MainRoot, res.Layers); err != nil {
			fmt.Fprintf(r.w, "  note: %v\n", err)
		}
		if err := wtsync.ForgetStack(r.ctx.Repo.MainRoot, r.epoch); err != nil {
			fmt.Fprintf(r.w, "  ✗ the stack's record could not be removed (%v): wt sync undo %s removes it\n", err, p.work)
		}
		r.failures = append(r.failures, p.work+" (no layer moved)")
		return
	}
	rec, ok, err := wtsync.ReadStackRecord(r.ctx.Repo.MainRoot, r.epoch)
	if err != nil || !ok {
		why := "the stack's record is gone"
		if err != nil {
			why = err.Error()
		}
		fmt.Fprintf(r.w, "  ✗ no layer moved: %s; wt sync undo %s puts the line back\n", why, p.work)
		r.unverified = "no layer moved"
		r.failures = append(r.failures, p.work+" (no layer moved)")
		return
	}
	if res.Edit != nil {
		rec.Edit = res.Edit
	}
	if r.opts.Hooks.BeforeCheck != nil {
		r.opts.Hooks.BeforeCheck(rec)
	}
	// Listed again: a session may have started, or turned busy, in a
	// layer's worktree while the line was rebased. One that cannot be
	// listed holds every layer in a worktree.
	listed, lerr := r.opts.SessionsAgain(r.ctx, syncrun.RebasedNothing)
	s, failure, ferr := syncrun.FinishStack(r.ctx, r.w, syncrun.StackFinishFor(rec, res, r.cfg, r.opts.Clock(), listed, lerr, syncrun.StackFinishCaller{
		Head: head, OldTip: res.OldTip, Own: r.own, Stopped: wtsync.StopPaths(res.Stops), Confirmed: res.Replay != nil && res.Replay.Confirmed,
		Gaps: r.gaps, Unchecked: r.gapsUnchecked, Hooks: r.opts.Hooks.Hooks, Planned: r.reorder}))
	r.opts.Journal.SetSync(b, func(jp *syncrun.SyncParticipant) { jp.Stack = s; syncrun.SetFold(jp, s) })
	r.stack = s
	restored = s != nil && s.Restored
	if ferr != nil {
		r.unverified = "the layer moves stopped"
		fmt.Fprintf(r.w, "  ✗ the layer moves stopped: %v; wt sync undo %s puts back the line and every layer moved\n", ferr, p.work)
		r.failures = append(r.failures, p.work+" (layer moves stopped)")
		return
	}
	if failure != "" {
		r.failures = append(r.failures, p.work+" ("+failure+")")
	}
	return restored, nil
}
