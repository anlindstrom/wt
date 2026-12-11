package syncrun

import (
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/anlindstrom/wt/internal/commands/kit"
	"github.com/anlindstrom/wt/internal/git"
	"github.com/anlindstrom/wt/internal/jsonout"
	"github.com/anlindstrom/wt/internal/repo"
	"github.com/anlindstrom/wt/internal/wtsync"
)

// PushUnrecorded is wt sync push <work> --stack --unrecorded: the push of a
// line that was moved outside a wt run, so that no run recorded its leases.
// The line is read as a run reads it, and each branch that differs from its
// remote branch goes over the lease Own.BranchPush takes from its
// remote-tracking ref: only where that commit is one the branch holds or once
// had. A branch level with its remote branch is left alone. Nothing is
// fetched. It refuses, before anything is pushed, a line that has a push
// record (its leases are the ones to push over), a line a run or a rebase is
// still moving, a line that owes steps, and a line with a branch that has no
// safe push and differs from its remote branch: the layers above it would
// leave the stack split on the remote. The returned Stack carries the push,
// for --json.
func PushUnrecorded(ctx *kit.Context, w io.Writer, work, branch string, opts LaterOptions) (*Stack, error) {
	main := ctx.Repo.MainRoot
	read, err := readUnrecorded(ctx, work, branch, opts.PushLine)
	if err != nil {
		return nil, err
	}
	s := read.stack(work)
	refuse := func(why string) (*Stack, error) {
		s.Refusal = jsonout.Strp(why)
		if len(read.refused) > 0 {
			s.Push = &StackPush{Branches: []StackPushed{}, Conflicted: []StackConflicted{}, Unrecorded: true, Refused: read.refused}
		}
		fmt.Fprintf(w, "  ✗ not pushed: %s; nothing was pushed\n", why)
		return s, errors.New("not pushed: " + why)
	}
	if read.why == "" || len(read.refused) > 0 {
		fmt.Fprintf(w, "  %s: a line no run recorded, %s to push, each over a lease on its remote branch as last fetched\n", work, kit.Count(len(read.items), "branch", "branches"))
	}
	read.say(w)
	switch {
	case read.why != "":
		return refuse(read.why)
	case len(read.items) == 0:
		fmt.Fprintf(w, "  nothing to push\n")
		return s, nil
	}
	if opts.DryRun {
		remotes := byRemote(read.items)
		saySeveralRemotes(w, remotes)
		going, stopped, err := predictPushes(w, main, remotes)
		printWouldPush(w, slices.DeleteFunc(slices.Clone(read.items), func(it stackItem) bool { return !going[it.Remote] }),
			func(it stackItem) string { return "lease: " + it.leaseWhy })
		s.Push = &StackPush{Branches: []StackPushed{}, LineLeftOut: read.lineWhy(), Conflicted: []StackConflicted{}, Unrecorded: true, Refused: []StackRefused{}}
		for _, it := range read.items {
			p := StackPushed{Branch: it.Branch, Remote: it.Remote, RemoteBranch: it.RemoteBranch, New: it.New, Outcome: PushedPlanned, Rule: it.Rule, LeaseWhy: jsonout.Strp(it.leaseWhy)}
			if it.Lease != "" {
				p.Old = jsonout.Strp(it.Lease)
			}
			if v, ok := stopped[it.Branch]; ok {
				p.Outcome, p.Why = v.outcome, jsonout.Strp(v.why)
			}
			s.Push.Branches = append(s.Push.Branches, p)
		}
		fmt.Fprintf(w, "  --dry-run: nothing pushed\n")
		return s, err
	}
	if opts.Push != PushAlways {
		if opts.ConfirmPush == nil {
			return refuse("nobody to ask: pass --yes to push")
		}
		names := make([]string, len(read.items))
		for i, it := range read.items {
			names[i] = it.Branch
		}
		if !opts.ConfirmPush(names) {
			return refuse("not confirmed")
		}
		// The answer took time: the line, its remote-tracking refs and its
		// reflogs are read again, and only that reading is pushed.
		asked := read.items
		if read, err = readUnrecorded(ctx, work, branch, opts.PushLine); err != nil {
			return nil, err
		}
		s = read.stack(work)
		switch {
		case read.why != "":
			return refuse(changedWhileAsked + ": " + read.why)
		case !samePush(asked, read.items):
			return refuse(changedWhileAsked)
		}
	}
	// No run or push writes the line a record while this push holds its lock,
	// and the reading above found none.
	rec, err := wtsync.AddPushRun(main, read.record(work))
	if err != nil {
		return refuse("the push could not be recorded before it was sent (" + err.Error() + ")")
	}
	fmt.Fprintln(w)
	results, allIn := pushRemotes(ctx, w, byRemote(read.items),
		"every local branch is unchanged; git fetch, then look at what each remote branch named holds before pushing again")
	s.Push = &StackPush{Branches: []StackPushed{}, LineLeftOut: read.lineWhy(), Conflicted: []StackConflicted{}, Unrecorded: true, Refused: []StackRefused{}}
	settled, owed := map[string]bool{}, map[string]bool{}
	var unknown []string
	for _, it := range read.items {
		r := results[it.Branch]
		switch r.Outcome {
		case PushedLeaseFailed:
			r.Why = jsonout.Strp("its remote branch is not at the commit last fetched (git: stale info)")
		case PushedUnknown:
			unknown = append(unknown, it.Branch)
		}
		s.Push.Branches = append(s.Push.Branches, r)
		settled[it.Branch], owed[it.Branch] = !r.markOwed && r.Outcome != PushedUnknown, r.markOwed
	}
	// The record was for the push only: what it sent is done, and what the
	// remote refused is read afresh by the next push. What stays in it is a
	// publication wt could not note, and a branch the remote may or may not
	// have taken.
	sayMarkOwed(w, work, owed)
	if len(unknown) > 0 {
		fmt.Fprintf(w, "  note: the push record keeps %s, as whether the remote took the push is not known: %s takes it up over the same leases, and %s drops it\n",
			strings.Join(unknown, ", "), stackPushCommand(work), stackPushCommand(work, "--forget"))
	}
	if err := wtsync.ReplacePushRecord(main, rec, rec.WithMarkOwed(owed).Without(settled)); err != nil {
		fmt.Fprintf(w, "  note: the record this push made of itself could not be settled (%v); %s drops it\n", err, stackPushCommand(work, "--forget"))
	}
	if !allIn {
		return s, errors.New(work + " (stack push failed)")
	}
	return s, nil
}

// unrecordedPush is a line no run recorded as a push takes it, read now.
type unrecordedPush struct {
	line wtsync.Line
	// path is where the line's own branch is checked out.
	path string
	// items is what goes: layers bottom first, then the line's own branch.
	items []stackItem
	// level is the branches at their remote branch's commit, each with that
	// branch; left the ones left out, with why; lineLeft why the line's own
	// branch is, "" when it is not.
	level    []StackSkipped
	left     []StackSkipped
	lineLeft string
	// refused is the branches that stop the push, and why what stops it as a
	// whole, "" when it goes.
	refused []StackRefused
	why     string
}

func (p *unrecordedPush) lineWhy() *string {
	if p.lineLeft == "" {
		return nil
	}
	return jsonout.Strp(p.lineLeft)
}

// stack is the line as the push reports it: no layer moves, and every branch
// that is not pushed is named as skipped with why.
func (p *unrecordedPush) stack(work string) *Stack {
	l := p.line
	s := &Stack{Branch: l.Branch, Base: l.Base, Head: l.Head,
		Layers: []StackLayer{}, Skipped: []StackSkipped{}, SideBranches: []StackSide{}, ContextGaps: []StackContextGap{}, ContextUnchecked: []string{},
		Top: &StackTop{Branch: l.Branch, OldTip: l.Head, Commits: len(l.Commits), Subject: l.Subject}, work: work}
	if p.path != "" {
		s.Top.Worktree = jsonout.Strp(p.path)
	}
	for _, x := range l.Skipped {
		s.Skipped = append(s.Skipped, StackSkipped{Branch: x.Branch, Tip: x.Tip, Reason: x.Why})
	}
	s.Skipped = append(append(s.Skipped, p.level...), p.left...)
	return s
}

// say names every branch of the line the push does not send, and the ones
// that stop it.
func (p *unrecordedPush) say(w io.Writer) {
	for _, x := range p.line.Skipped {
		fmt.Fprintf(w, "  = %s not taken as a layer: %s\n", x.Branch, x.Why)
	}
	for _, x := range p.level {
		fmt.Fprintf(w, "  = %s is %s\n", x.Branch, x.Reason)
	}
	for _, x := range p.left {
		fmt.Fprintf(w, "  = %s left out: %s\n", x.Branch, x.Reason)
	}
	if p.lineLeft != "" {
		fmt.Fprintf(w, "  = %s left out: %s\n", p.line.Branch, p.lineLeft)
	}
	for _, x := range p.refused {
		fmt.Fprintf(w, "  ✗ %s: %s\n", x.Branch, x.Why)
	}
}

// record is what the push writes before it sends anything, so that a push cut
// short is taken up over the same leases and a publication wt could not note
// is noted later: the items, and every layer at the tip it was read at. It
// names no run.
func (p *unrecordedPush) record(work string) *wtsync.PushRecord {
	l := p.line
	rec := &wtsync.PushRecord{Branch: l.Branch, Work: work, Path: p.path, Written: time.Now(), Unrecorded: true,
		Head: l.Head, Base: l.Base, Commits: len(l.Commits), Subject: l.Subject, LayersRead: true}
	for _, layer := range l.Layers {
		result := wtsync.MoveUnchanged
		if slices.ContainsFunc(p.items, func(it stackItem) bool { return it.Branch == layer.Branch }) {
			result = wtsync.MoveMoved
		}
		rec.Layers = append(rec.Layers, wtsync.PushLayer{Branch: layer.Branch, Result: result, Tip: layer.Tip})
	}
	for _, it := range p.items {
		rec.Items = append(rec.Items, wtsync.PushRecordItem{BranchPush: it.BranchPush, New: it.New, Top: it.Top})
	}
	return rec
}

// recordedWhy is why a line with a push record is not pushed as unrecorded.
func recordedWhy(work string, unfinished bool) string {
	what := "its leases are the ones to push over"
	if unfinished {
		what = "an --unrecorded push wrote it and did not finish"
	}
	return fmt.Sprintf("%s has a push record, and %s: %s pushes it, and %s drops it", work, what, stackPushCommand(work), stackPushCommand(work, "--forget"))
}

// readUnrecorded reads the line of branch and what a push of it sends, each
// lease from the branch's remote-tracking ref as Own.BranchPush takes it.
func readUnrecorded(ctx *kit.Context, work, branch string, pushLine bool) (*unrecordedPush, error) {
	main := ctx.Repo.MainRoot
	trunk, err := git.Run(main, "rev-parse", "--verify", "refs/remotes/origin/"+ctx.Config.MainBranch)
	if err != nil {
		return nil, fmt.Errorf("origin/%s cannot be read, so where the line of %s leaves trunk is not known: %w", ctx.Config.MainBranch, work, err)
	}
	line, err := ReadLine(ctx, branch, trunk, nil)
	if err != nil {
		return nil, err
	}
	worktrees, err := ctx.Repo.Worktrees()
	if err != nil {
		return nil, err
	}
	p := &unrecordedPush{line: line}
	if top, ok := worktrees.ByBranch(branch); ok {
		p.path = top.Path
	}
	rec, unreadable, err := wtsync.InspectPushRecord(main, branch)
	switch {
	case err != nil:
		return nil, err
	case unreadable != nil:
		p.why = fmt.Sprintf("%s has a push record that cannot be read (%v): %s drops it", work, unreadable, stackPushCommand(work, "--forget"))
	case rec != nil:
		p.why = recordedWhy(work, rec.Unrecorded)
	default:
		p.why = inProgress(ctx, work, line, worktrees)
	}
	if p.why != "" {
		return p, nil
	}
	own, err := wtsync.ReadOwn(main, ctx.Config.MainBranch)
	if err != nil {
		return nil, err
	}
	layers := make([]string, len(line.Layers))
	for i, l := range line.Layers {
		layers[i] = l.Branch
	}
	again := stackPushCommand(work, "--unrecorded")
	below := line.Base
	for i, bp := range PushesOf(own, line) {
		top := i == len(line.Layers)
		tip := line.Head
		if !top {
			tip = line.Layers[i].Tip
		}
		ref := bp.Remote + "/" + bp.RemoteBranch
		switch {
		case own.State(bp.Branch).Local != tip:
			p.why = bp.Branch + " moved while the line was read"
			return p, nil
		case top && !bp.Pushes():
			p.refused = append(p.refused, StackRefused{Branch: bp.Branch, Why: "the line's own branch has no safe push: " + bp.Why})
		case !bp.Pushes():
			layer := wtsync.PushLayer{Branch: bp.Branch, Result: wtsync.MoveUnchanged, Tip: tip}
			way := "look at what its remote branch holds, then merge that in or reset the branch to it, or push the branch by hand; " + again + " then pushes the line"
			if stops := unsentLayer(ctx, own, layer, "where this push read it", wtsync.NoSafePush+bp.Why, way); stops != "" {
				p.refused = append(p.refused, StackRefused{Branch: bp.Branch, Why: stops})
				break
			}
			why := bp.Why
			if bp.Own == wtsync.OwnNone && own.NowhereRecorded(bp.Branch) {
				dest := anyDestination
				if to, ok := own.SiblingPushTo(bp.Branch, layers); ok {
					dest = kit.ShellQuote(to.String())
				}
				why += fmt.Sprintf("; %s records where it pushes, and %s then creates it", recordCommand(bp.Branch, dest), again)
			}
			p.left = append(p.left, StackSkipped{Branch: bp.Branch, Tip: tip, Reason: why})
		case bp.Lease == tip:
			p.level = append(p.level, StackSkipped{Branch: bp.Branch, Tip: tip, Reason: "level with " + ref + ": nothing of it to push"})
		case top && bp.Creates() && !pushLine:
			p.lineLeft = fmt.Sprintf("pushing it would create %s on %s; %s pushes it", ref, bp.Remote, stackPushCommand(work, "--unrecorded", "--push-line"))
		case !top && bp.Lease == "" && tip == below:
			p.left = append(p.left, StackSkipped{Branch: bp.Branch, Tip: tip, Reason: noCommitsOfItsOwn})
		default:
			p.items = append(p.items, stackItem{BranchPush: bp, New: tip, Top: top, leaseWhy: leaseWhy(bp)})
		}
		below = tip
	}
	if n := len(p.refused); n > 0 {
		names := make([]string, n)
		for i, x := range p.refused {
			names[i] = x.Branch
		}
		p.why = "1 branch has no safe push and differs from its remote branch: " + names[0]
		if n > 1 {
			p.why = fmt.Sprintf("%d branches have no safe push and differ from their remote branches: %s", n, strings.Join(names, ", "))
		}
	}
	return p, nil
}

// leaseWhy is why the lease of bp, a push Own.BranchPush found safe, is what
// it is: how the branch stood against its remote-tracking ref.
func leaseWhy(bp wtsync.BranchPush) string {
	ref := bp.Remote + "/" + bp.RemoteBranch
	switch {
	case bp.Lease == "" && bp.Rule == "recorded":
		return "no " + ref + " as last fetched, and wt sync push-to recorded it: it must not exist"
	case bp.Lease == "":
		return "no " + ref + " as last fetched, and --push-line creates it: it must not exist"
	case bp.Own == wtsync.OwnRebased:
		return ref + " as last fetched, a tip " + bp.Branch + " once had"
	}
	return ref + " as last fetched, which " + bp.Branch + " holds"
}

// inProgress is why a line something is still moving is not pushed, "" when
// nothing is: a wt run left its state in a worktree of one of its branches, a
// rebase is in progress there, or the line owes steps.
func inProgress(ctx *kit.Context, work string, line wtsync.Line, worktrees repo.Worktrees) string {
	seen := map[string]bool{}
	branches := make([]string, 0, len(line.Layers)+1)
	for _, l := range line.Layers {
		branches = append(branches, l.Branch)
	}
	for _, b := range append(branches, line.Branch) {
		h := wtsync.ReadHolder(b, worktrees, nil, nil, nil, time.Now())
		if h.Path == "" || seen[h.Path] {
			continue
		}
		seen[h.Path] = true
		name := work
		if b != line.Branch {
			name = kit.WorktreeName(ctx, b, h.Path)
		}
		gitDir, err := wtsync.GitDir(h.Path)
		if err != nil {
			return fmt.Sprintf("%s cannot be read (%v)", h.Path, err)
		}
		switch _, stopped, err := wtsync.ReadState(gitDir); {
		case err != nil:
			return fmt.Sprintf("the state of a wt sync run in %s cannot be read (%v)", h.Path, err)
		case stopped:
			return fmt.Sprintf("a wt sync run stopped in %s and has not finished: wt sync resume %s finishes it, or %s puts it back", h.Path, workArg(name), undoCommand(name))
		}
		switch h.State {
		case wtsync.HolderRebasing:
			return fmt.Sprintf("a rebase is in progress in %s, which holds %s: finish or abort it first", h.Path, b)
		case wtsync.HolderUnknown:
			return fmt.Sprintf("%s, which holds %s, cannot be read (%s)", h.Path, b, h.Detail)
		}
	}
	switch owed, err := wtsync.ReadOwed(ctx.Repo.MainRoot, line.Branch); {
	case err != nil:
		return "what the line still owes could not be read (" + err.Error() + ")"
	case owed != nil && len(owed.Steps) > 0:
		return fmt.Sprintf("a wt sync run of %s still owes %s: %s runs them first", work, kit.Count(len(owed.Steps), "step"), stepsCommand(work))
	}
	return ""
}
