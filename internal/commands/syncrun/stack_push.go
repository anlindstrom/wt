package syncrun

import (
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/anlindstrom/wt/internal/commands/kit"
	"github.com/anlindstrom/wt/internal/git"
	"github.com/anlindstrom/wt/internal/jsonout"
	"github.com/anlindstrom/wt/internal/wtsync"
)

// What came of one branch of a stack's push, for --json.
const (
	// PushedOK: the remote branch is at the new commit.
	PushedOK = "pushed"
	// PushedLeaseFailed: the remote branch is no longer at the commit the
	// run took the lease on; somebody pushed to it since it was fetched.
	PushedLeaseFailed = "leaseFailed"
	// PushedNotSent: nothing on its remote moved: another branch of the same
	// atomic push failed, or the remote refused the push as a whole.
	PushedNotSent = "notSent"
	// PushedUnknown: the push ended in a transport failure and the remote's
	// refs could not say where the branch is.
	PushedUnknown = "unknown"
	// PushedPlanned: a --dry-run of wt sync push --stack --unrecorded would
	// push it, and git's own dry run of the push went through.
	PushedPlanned = "planned"
)

// StackPush is, for a --stack run that pushed, what each pushed branch came
// to: every moved layer and the line's own branch that had somewhere to push,
// with the lease the run took and the commit it pushed. One atomic push per
// remote; null for a run that pushed nothing.
type StackPush struct {
	Branches jsonout.List[StackPushed] `json:"branches"`
	// LineLeftOut is why the line's own branch is not in Branches, when it
	// was left out; null otherwise.
	LineLeftOut *string `json:"lineLeftOut"`
	// Conflicted are the branches a push from a record of several runs
	// refused for: the runs push it to different places, or took different
	// leases and the remote is not at the newest. Empty when none did.
	Conflicted jsonout.List[StackConflicted] `json:"conflicted"`
	// Unrecorded says the push is of a line no run recorded (wt sync push
	// --stack --unrecorded): each lease is the branch's remote-tracking ref as
	// last fetched, and LeaseWhy says why it may be pushed over.
	Unrecorded bool `json:"unrecorded"`
	// Refused are the branches such a push is refused for: each has no safe
	// push and differs from its remote branch. Empty when none does.
	Refused jsonout.List[StackRefused] `json:"refused"`
}

// StackRefused is a branch that stops the push of a line no run recorded.
type StackRefused struct {
	Branch string `json:"branch"`
	Why    string `json:"why"`
}

// StackConflicted is a branch whose recorded runs cannot be one push.
type StackConflicted struct {
	Branch string `json:"branch"`
	Why    string `json:"why"`
}

// StackRunRef names a run: its epoch and when it was written.
type StackRunRef struct {
	Epoch int64     `json:"epoch"`
	Time  time.Time `json:"time"`
}

// StackPushed is one branch of a stack's push.
type StackPushed struct {
	Branch       string `json:"branch"`
	Remote       string `json:"remote"`
	RemoteBranch string `json:"remoteBranch"`
	// Old is the commit the push was leased on, null for a branch that must
	// not exist on the remote yet; New is the commit pushed.
	Old     *string `json:"old"`
	New     string  `json:"new"`
	Outcome string  `json:"outcome"`
	// Rule is what decided the remote branch: recorded, or its own name.
	Rule string `json:"rule"`
	// Why is, for an outcome other than pushed, what git said.
	Why *string `json:"why"`
	// From is, for the push of a record kept by several runs
	// (wt sync push --stack), the run the pushed tip is from: the newest that
	// moved the branch. Null for a run's own push.
	From *StackRunRef `json:"from"`
	// LeaseWhy is, for the push of a line no run recorded, why Old is the
	// lease: how the branch stands against its remote-tracking ref. Null for
	// a push over a run's lease.
	LeaseWhy *string `json:"leaseWhy"`
	// markOwed says the branch was pushed and its publication not recorded.
	markOwed bool
}

// LineLeftOutWhy is why a stack push leaves the line's own branch out, and the
// flag that includes it.
func LineLeftOutWhy(bp wtsync.BranchPush, work string) string {
	return fmt.Sprintf("pushing it would create %s/%s on %s; %s, or --push-line on the run, pushes it", bp.Remote, bp.RemoteBranch, bp.Remote, wtsync.StackPushCommand(work, "--push-line"))
}

// stackItem is one branch that goes into a stack's push.
type stackItem struct {
	wtsync.BranchPush
	New string
	// Top says it is the line's own branch.
	Top bool
	// creates is, for a layer the record has no push of yet, the epoch of the
	// run that left it out; zero otherwise.
	creates int64
	// leaseWhy is StackPushed.LeaseWhy, "" for a push over a run's lease.
	leaseWhy string
}

// pushOf is where branch pushes, from the leases the record holds: none is
// read afresh, since a fresh reading is a lease on whatever was fetched since.
func pushOf(rec *wtsync.StackRecord, branch string) wtsync.BranchPush {
	for _, bp := range rec.Pushes {
		if bp.Branch == branch {
			return bp
		}
	}
	return wtsync.BranchPush{Branch: branch, Why: "the run recorded no lease for it"}
}

// PushesOf is where each layer of line and its own branch push, and the
// lease each push takes, read now: a run keeps it in its record before it
// moves anything.
func PushesOf(own *wtsync.Own, line wtsync.Line) []wtsync.BranchPush {
	out := make([]wtsync.BranchPush, 0, len(line.Layers)+1)
	for _, l := range line.Layers {
		out = append(out, own.BranchPush(l.Branch, false))
	}
	return append(out, own.BranchPush(line.Branch, true))
}

// planLayerPush decides how the moved layer of m is pushed: the command that
// pushes it by hand, or why nothing does. One with somewhere safe to go over
// the run's own lease is queued for the push of the stack. empty is a layer
// left with no commits of its own.
func (f *stackFinisher) planLayerPush(m wtsync.LayerMove, empty bool) (command []string, noPush string) {
	run, rec := f.run, f.rec
	bp := pushOf(rec, m.Branch)
	run.movedLayers[m.Branch] = movedLayer{stood: bp.Own, empty: empty}
	// The command comes from the destination and lease the push itself goes
	// over, never from a reading made since.
	switch {
	case len(rec.Pushes) == 0:
		return layerPush(f.in.Own, m.Branch, m.Path, f.main)
	case empty && (bp.Pushes() && bp.Lease == "" || bp.Own == wtsync.OwnNone):
		return nil, noCommitsOfItsOwn
	case bp.Pushes():
		run.layerPushes = append(run.layerPushes, stackItem{BranchPush: bp, New: m.New})
		return pushArgv(m.Branch, m.Path, f.main, bp.Remote, bp.RemoteBranch, bp.Lease, bp.SetUpstream && bp.Lease == ""), ""
	}
	return nil, bp.Why
}

// layerPush is the push of a moved layer for a run whose record holds no
// leases: to the branch's own remote, with a lease on the commit wt last
// fetched there, or why there is no safe one.
func layerPush(own *wtsync.Own, branch, path, mainRoot string) ([]string, string) {
	if own == nil {
		return nil, "its own remote was not read"
	}
	to := own.Push(branch)
	if to.Remote == "" {
		return nil, to.Why
	}
	st := own.State(branch)
	switch st.State {
	case wtsync.OwnNone, wtsync.OwnGone:
		return nil, wtsync.NoRemoteBranchYet
	case wtsync.OwnBehind, wtsync.OwnDiverged:
		return nil, own.HasMore(branch, st, to.Ref())
	case wtsync.OwnInSync, wtsync.OwnAhead, wtsync.OwnRebased:
	default:
		return nil, "it cannot be compared with " + to.Ref() + ": " + st.Why
	}
	return pushArgv(branch, path, mainRoot, to.Remote, to.Branch, st.Commit, false), ""
}

// noCommitsOfItsOwn is why a layer a run emptied gets no remote branch: its
// commits went elsewhere, as when it was squash-merged.
const noCommitsOfItsOwn = "it has no commits of its own, so its remote branch is not created"

// pushArgv is the push of a layer by hand, over a lease: "" says the remote
// branch must not exist yet.
func pushArgv(branch, path, mainRoot, remote, remoteBranch, lease string, setUpstream bool) []string {
	dir := path
	if dir == "" {
		dir = mainRoot
	}
	argv := []string{"git", "-C", dir, "push", "--force-with-lease=refs/heads/" + remoteBranch + ":" + lease}
	if setUpstream {
		argv = append(argv, "-u")
	}
	return append(argv, remote, "refs/heads/"+branch+":refs/heads/"+remoteBranch)
}

// anyDestination stands in a printed command for a destination wt has no
// evidence to name.
const anyDestination = "<remote>/<name>"

// recordCommand is the command that records dest, as a shell takes it, as
// where branch pushes.
func recordCommand(branch, dest string) string {
	return "wt sync " + PushToName + " --branch " + kit.ShellQuote(branch) + " " + dest
}

// HasPush reports that a stack push has something to say: a layer was moved
// and has somewhere safe to push, the line's own branch has, or the push is
// refused as a whole.
func (run *StackRun) HasPush() bool {
	return len(run.layerPushes) > 0 || run.declined != "" || run.linePush.Pushes()
}

// PushStack is the end of a --stack run or resume that pushes: it pushes the
// layers the run moved and the line's own branch, one atomic push per remote,
// each branch over a lease on the commit the run recorded for its remote
// branch. A held layer, and a layer with nowhere safe to push, are left out;
// they were named when the layers moved. Anything that would leave the stack
// half pushed refuses the whole push instead: the line was not left pushable
// (a check or step failed or is owed), the record has no leases, the line's
// own branch has nowhere safe to push, or a remote no longer means what it
// did. Nothing is pushed then, and the commands are printed as they are
// without a push. It pushes only when told to or when the person says yes;
// with --no-push, or with nobody to ask, it changes nothing. The targets
// returned are for OfferPush, with the mode to offer them in.
func PushStack(ctx *kit.Context, w io.Writer, mode PushMode, ask PushOptions, run *StackRun, targets []PushTarget) (rest []PushTarget, restMode PushMode, pushed []PushTarget, failed []string) {
	rest, restMode = targets, mode
	// Whatever way this ends, what is left to print or ask about.
	defer func() { rest = run.withoutLine(ctx, w, rest) }()
	asking := mode == PushAsk && ask.ConfirmPush != nil
	if run == nil || mode == PushNever || mode == PushAsk && !asking {
		return
	}
	// refuse is the whole push declined: the targets are printed, not asked
	// about or pushed, and a push that was asked for is a failure.
	refuse := func(why string) ([]PushTarget, PushMode, []PushTarget, []string) {
		fmt.Fprintf(w, "\n  ✗ stack not pushed: %s; nothing was pushed, and the push of each branch is the command printed for it\n", why)
		var f []string
		if mode == PushAlways {
			f = []string{run.work + " (stack not pushed)"}
		}
		return targets, PushNever, nil, f
	}
	var top *PushTarget
	for i := range targets {
		if targets[i].Branch == run.Report.Branch {
			top = &targets[i]
		}
	}
	switch {
	case run.declined != "":
		return refuse(run.declined)
	case run.later.unended:
		return refuse("what comes after the rebase could not be written down")
	case top == nil:
		if rec, ok, err := wtsync.ReadPushRecord(ctx.Repo.MainRoot, run.Report.Branch); err == nil && ok {
			if why := owedWhy(ctx.Repo.MainRoot, rec); why != "" {
				return refuse(why)
			}
		}
		// finishRebase did not offer the line: a deferred step failed, a
		// check is owed, or the completion errored.
		return refuse("the line " + run.Report.Branch + " was not left pushable: a step or check of it failed or is owed")
	case !run.linePush.Pushes():
		return refuse(run.Report.Branch + " has no safe push: " + run.linePush.Why)
	}
	head, err := git.Tip(ctx.Repo.MainRoot, "refs/heads/"+top.Branch)
	if err != nil {
		return refuse("the tip of " + top.Branch + " could not be read: " + pushReason(err))
	}
	if run.provedTip != "" && head != run.provedTip {
		// No command for the line either: it would send the unproved tip.
		since := " moved since the run left it"
		if run.reordered {
			since = " moved since its reorder was proved"
		}
		run.moved = top.Branch + since
		refuse(run.moved)
		targets = slices.DeleteFunc(slices.Clone(targets), func(t PushTarget) bool { return t.Branch == run.Report.Branch })
		if mode == PushAlways {
			failed = []string{run.work + " (stack not pushed)"}
		}
		return targets, PushNever, nil, failed
	}
	items, leftOut, stale, why := run.pushItems(ctx, head, ask.PushLine)
	if why != "" {
		return refuse(why)
	}
	remotes := byRemote(items)
	if err := checkEndpoints(ctx.Repo.MainRoot, remotes); err != nil {
		return refuse(err.Error())
	}
	rest = slices.DeleteFunc(slices.Clone(targets), func(t PushTarget) bool { return t == *top })
	fmt.Fprintln(w)
	if leftOut {
		fmt.Fprintf(w, "  = %s left out: %s\n", run.Report.Branch, LineLeftOutWhy(run.linePush, run.work))
		if len(items) == 0 {
			return rest, restMode, nil, nil
		}
	}
	if asking {
		names := make([]string, len(items))
		for i, it := range items {
			names[i] = it.Branch
		}
		if !ask.ConfirmPush(names) {
			// No to all of them: the commands are printed, and the line's own
			// branch is not asked about a second time.
			return targets, PushNever, nil, nil
		}
		// A fetch while the question waited may have moved a remote branch;
		// the push still goes to the endpoints recorded.
		again, _, notice, why := run.pushItems(ctx, head, ask.PushLine)
		if why != "" {
			return refuse(why)
		}
		if !samePush(items, again) {
			return refuse(changedWhileAsked)
		}
		stale = notice
	}
	// The branches as they are now, and the remote of a layer to be created:
	// the question took time, and an undo may have run before the line was
	// taken. A branch pushed over a lease still goes to the URL recorded.
	why = sourcesAt(ctx, items)
	if why == "" {
		created := slices.DeleteFunc(slices.Clone(items), func(it stackItem) bool { return it.Top || it.Lease != "" })
		if err := checkEndpoints(ctx.Repo.MainRoot, byRemote(created)); err != nil {
			why = err.Error()
		}
	}
	if why != "" {
		if asking {
			why = changedWhileAsked + ": " + why
		}
		return refuse(why)
	}
	if run.read != nil {
		run.read.sayKept(w)
		run.done = run.read.keepDone(ctx, w)
	}
	if stale != "" {
		fmt.Fprintf(w, "  %s\n", stale)
	}
	if err := run.keepCreations(ctx, items); err != nil {
		return refuse("the layers to create could not be saved in the push record (" + err.Error() + ")")
	}
	results, allIn := pushRemotes(ctx, w, remotes, afterRebase(run.work))
	// In item order, whatever the remotes: layers bottom first, then the line.
	run.Report.Push = &StackPush{}
	if leftOut {
		run.Report.Push.LineLeftOut = jsonout.Strp(LineLeftOutWhy(run.linePush, run.work))
	}
	for _, it := range items {
		run.Report.Push.Branches = append(run.Report.Push.Branches, results[it.Branch])
	}
	run.settleLayerPushes()
	if results[run.Report.Branch].Outcome == PushedOK {
		pushed = append(pushed, *top)
	}
	if !allIn {
		failed = append(failed, run.work+" (stack push failed)")
	}
	return rest, restMode, pushed, failed
}

// changedWhileAsked refuses a push that is no longer the one agreed to.
const changedWhileAsked = "what would be pushed changed while the question waited"

// samePush is whether two readings of a push send the same commits to the same
// places over the same leases.
func samePush(a, b []stackItem) bool {
	return slices.EqualFunc(a, b, func(a, b stackItem) bool {
		return a.Branch == b.Branch && a.Remote == b.Remote && a.RemoteBranch == b.RemoteBranch &&
			a.Endpoint == b.Endpoint && a.Lease == b.Lease && a.New == b.New
	})
}

// sourcesAt is why a push may not send items, "" when it may: the branch of
// one is gone, or no longer at the commit to be sent.
func sourcesAt(ctx *kit.Context, items []stackItem) string {
	for _, it := range items {
		tip, there, err := ctx.Repo.ResolveRef("refs/heads/" + it.Branch)
		switch {
		case err != nil:
			return "the tip of " + it.Branch + " could not be read: " + pushReason(err)
		case !there:
			return it.Branch + " is gone"
		case tip != it.New:
			return fmt.Sprintf("%s is at %s, not at %s, the commit to be pushed", it.Branch, git.ShortID(tip, 7), git.ShortID(it.New, 7))
		}
	}
	return ""
}

// HoldLine takes the lock of the line's worktree, which a run holds from the
// last reading of its push to the settling of its record, so that no undo or
// other run comes between, taken at now. It returns what lets the lock go. A
// lock it cannot take refuses the push.
func (run *StackRun) HoldLine(mode PushMode, now time.Time) func() {
	if run == nil || mode == PushNever || !run.HasPush() || run.Report.Top.Worktree == nil {
		return func() {}
	}
	gitDir, err := wtsync.GitDir(*run.Report.Top.Worktree)
	var lock *wtsync.Lock
	if err == nil {
		lock, err = wtsync.Acquire(gitDir, now)
	}
	if err != nil {
		run.declined = "the line's worktree could not be locked for the push (" + err.Error() + ")"
		return func() {}
	}
	return sync.OnceFunc(func() { _ = lock.Release() })
}

// keepCreations saves in the run's record where each layer that an earlier run
// left out is about to be created, before it is pushed.
func (run *StackRun) keepCreations(ctx *kit.Context, items []stackItem) error {
	if run.later.kept == nil {
		return nil
	}
	kept, err := saveCreations(ctx.Repo.MainRoot, run.later.kept, items)
	if err == nil {
		run.later.kept = kept
	}
	return err
}

// withoutLine is targets without the line's own branch where it would get a
// git push of its own: wt sync push sends a stack's line. With no record kept
// for that, it says so.
func (run *StackRun) withoutLine(ctx *kit.Context, w io.Writer, targets []PushTarget) []PushTarget {
	if run == nil {
		return targets
	}
	return slices.DeleteFunc(slices.Clone(targets), func(t PushTarget) bool {
		if t.Branch != run.Report.Branch || PushOf(ctx, t).Remote == "" {
			return false
		}
		if run.later.kept == nil && !run.stale {
			fmt.Fprintf(w, "  = %s not pushed, and no push of it is printed: no record of it was kept for wt sync push --stack\n", t.Branch)
		}
		return true
	})
}

// settleLayerPushes takes the push command off each layer the push sent: a
// layer carries one only while its push is still owed.
func (run *StackRun) settleLayerPushes() {
	for i, l := range run.Report.Layers {
		if slices.ContainsFunc(run.Report.Push.Branches, func(b StackPushed) bool { return b.Branch == l.Branch && b.Outcome == PushedOK }) {
			run.Report.Layers[i].PushCommand = nil
		}
	}
}

// pushItems is what the push of a run sends, whether the line's own branch
// is left out because pushing it would create its remote branch, what to say
// of stale leases it goes without, and why the push refuses, "" when it does
// not. It is the layers the run moved and the
// line's own branch; or, when the record holds earlier runs of the line that
// nobody pushed, everything the record holds, as wt sync push --stack sends
// it and under the same checks, so a layer only an earlier run moved is not
// left behind on the remote (wt#223). A line with a record this run is not in
// (it could not be added) refuses: this run's branches alone could leave
// what the record holds behind.
func (run *StackRun) pushItems(ctx *kit.Context, head string, pushLine bool) (items []stackItem, leftOut bool, stale, why string) {
	if run.later.kept == nil {
		if why := run.unkeptRecord(ctx); why != "" {
			return nil, false, "", why
		}
	}
	run.read = nil
	if run.later.kept != nil && (len(run.later.kept.Earlier) > 0 || run.later.adopted) {
		read := recordedItems(ctx, run.later.kept)
		if read.why != "" {
			return nil, false, "", read.why
		}
		// A layer this run left out stays out of its own push, as printed.
		read.items = slices.DeleteFunc(read.items, func(it stackItem) bool {
			return it.creates != 0 && it.creates == run.later.kept.Epoch
		})
		run.read = &read
		all := len(read.items)
		items = slices.DeleteFunc(read.items, func(it stackItem) bool { return it.Top && it.Creates() && !pushLine })
		return items, len(items) < all, read.staleNotice(false, nil), ""
	}
	items = slices.Clone(run.layerPushes)
	leftOut = run.linePush.Creates() && !pushLine
	if !leftOut {
		items = append(items, stackItem{BranchPush: run.linePush, New: head, Top: true})
	}
	return items, leftOut, "", run.unchangedOffRemote(ctx)
}

// unkeptRecord is why a run whose own record was not kept may not push, ""
// when nothing is recorded for the line: the record earlier runs left holds
// pushes still owed, or cannot be read.
func (run *StackRun) unkeptRecord(ctx *kit.Context) string {
	rec, ok, err := wtsync.ReadPushRecord(ctx.Repo.MainRoot, run.Report.Branch)
	switch {
	case err != nil:
		return "the record of what earlier runs left unpushed cannot be read (" + err.Error() + "), so the push cannot show it sends every layer they moved"
	case !ok:
		return ""
	}
	return "this run could not be added to the record of what earlier runs left unpushed (" + strings.Join(rec.Owed(), ", ") +
		"), so pushing only this run's branches could leave theirs behind on the remote; " + wtsync.UndoCommand(run.work) + " puts this run back, and " + wtsync.StackPushCommand(run.work) + " then pushes the record"
}

// unchangedOffRemote is why a layer the run left unchanged stops the push of
// the layers above it, "" when none does: one not level with its remote
// branch would leave the stack split on the remote (unsentLayer).
func (run *StackRun) unchangedOffRemote(ctx *kit.Context) string {
	own := wtsync.ReadOwnOrUnknown(ctx.Repo.MainRoot, ctx.Config.MainBranch)
	for _, l := range run.Report.Layers {
		if l.Result == nil || *l.Result != wtsync.MoveUnchanged {
			continue
		}
		pl := wtsync.PushLayer{Branch: l.Branch, Result: wtsync.MoveUnchanged, Tip: l.OldTip}
		way := "push " + l.Branch + " first, then " + wtsync.StackPushCommand(run.work)
		if why := unsentLayer(ctx, own, pl, "where this run left it", "the run left it unchanged, so it was already off its remote branch before it", way); why != "" {
			return why
		}
	}
	return ""
}

// checkEndpoints holds each remote to what the leases were recorded for: it
// has one push URL, and it is the one every branch of it was recorded with.
func checkEndpoints(main string, remotes map[string][]stackItem) error {
	for _, remote := range slices.Sorted(maps.Keys(remotes)) {
		now, err := wtsync.PushEndpoint(main, remote)
		if err != nil {
			return err
		}
		for _, it := range remotes[remote] {
			if it.Endpoint != now {
				return fmt.Errorf("%s pushed to %s when the run took its leases and pushes to %s now", remote, it.Endpoint, now)
			}
		}
	}
	return nil
}

// afterRebase is what a failed push of a run's branches says of the local
// ones.
func afterRebase(work string) string {
	return fmt.Sprintf("every local branch stays where the rebase put it; %s puts back the line and every layer moved", wtsync.UndoCommand(work))
}

// saySeveralRemotes says that a push to more than one remote is not one
// atomic push.
func saySeveralRemotes(w io.Writer, remotes map[string][]stackItem) {
	if len(remotes) > 1 {
		fmt.Fprintf(w, "  the branches push to %d remotes: one atomic push per remote; a push is atomic within its remote only\n", len(remotes))
	}
}

// pushRemotes is one atomic push per remote, in remote name order: what came
// of each branch, and whether every one is at its new commit. after is what a
// failed push says of the local branches.
func pushRemotes(ctx *kit.Context, w io.Writer, remotes map[string][]stackItem, after string) (map[string]StackPushed, bool) {
	saySeveralRemotes(w, remotes)
	results := map[string]StackPushed{}
	allIn := true
	for _, remote := range slices.Sorted(maps.Keys(remotes)) {
		got, ok := pushGroup(ctx, w, remote, remotes[remote], after)
		allIn = ok && allIn
		maps.Copy(results, got)
	}
	return results, allIn
}

func byRemote(items []stackItem) map[string][]stackItem {
	out := map[string][]stackItem{}
	for _, it := range items {
		out[it.Remote] = append(out[it.Remote], it)
	}
	return out
}

// atomicRefs is group as one atomic push takes it.
func atomicRefs(group []stackItem) []wtsync.AtomicRef {
	refs := make([]wtsync.AtomicRef, len(group))
	for i, it := range group {
		refs[i] = wtsync.AtomicRef{RemoteBranch: it.RemoteBranch, Lease: it.Lease, New: it.New}
	}
	return refs
}

// noAtomic is in git's error for a remote that takes no atomic push.
const noAtomic = "does not support --atomic"

// pushGroup is the one atomic push to remote: every ref carries a lease on
// the commit the run recorded, and git moves all of them or none. It returns
// what came of each branch and whether every one is at its new commit.
func pushGroup(ctx *kit.Context, w io.Writer, remote string, group []stackItem, after string) (map[string]StackPushed, bool) {
	noun := "branches"
	if len(group) == 1 {
		noun = "branch"
	}
	fmt.Fprintf(w, "  pushing %d %s to %s in one atomic push\n", len(group), noun, remote)
	out := map[string]StackPushed{}
	record := func(it stackItem, outcome, why string) {
		p := StackPushed{Branch: it.Branch, Remote: remote, RemoteBranch: it.RemoteBranch, New: it.New, Outcome: outcome, Rule: it.Rule}
		if it.Lease != "" {
			p.Old = jsonout.Strp(it.Lease)
		}
		if why != "" {
			p.Why = jsonout.Strp(why)
		}
		if it.leaseWhy != "" {
			p.LeaseWhy = jsonout.Strp(it.leaseWhy)
		}
		out[it.Branch] = p
	}
	// To the URL the leases were recorded for, which PushStack has checked the
	// remote still pushes to, and not to the remote's name.
	endpoint := group[0].Endpoint
	err := wtsync.PushAtomic(ctx.Repo.MainRoot, endpoint, atomicRefs(group), kit.NetworkTimeout)
	if err == nil {
		for _, it := range group {
			record(it, PushedOK, "")
			from := "new on " + remote
			if it.Lease != "" {
				from = git.ShortID(it.Lease, 7)
			}
			fmt.Fprintf(w, "  ✓ pushed %s  %s → %s\n", it.Branch, from, git.ShortID(it.New, 7))
			noteOwed(out, it.Branch, afterPushed(ctx, w, it))
		}
		return out, true
	}
	reasons := refusals(err)
	if len(reasons) == 0 && !strings.Contains(err.Error(), noAtomic) {
		reconcile(ctx, w, remote, endpoint, group, err, record, out, after)
		return out, allAt(out, group)
	}
	for _, it := range group {
		switch r := reasons[it.RemoteBranch]; r {
		case "stale info":
			record(it, PushedLeaseFailed, "its remote branch is not at the commit the run recorded (git: stale info)")
			fmt.Fprintf(w, "  ✗ %s moved under its lease: %s on %s is no longer at %s, somebody pushed to it since it was fetched; nothing on %s was pushed\n",
				it.Branch, it.RemoteBranch, remote, leaseWord(it.Lease), remote)
		case "", "atomic push failed":
			record(it, PushedNotSent, pushReason(err))
		default:
			record(it, PushedNotSent, r)
			fmt.Fprintf(w, "  ✗ %s was refused by %s: %s; nothing on %s was pushed\n", it.Branch, remote, r, remote)
		}
	}
	if strings.Contains(err.Error(), noAtomic) {
		fmt.Fprintf(w, "  ✗ %s does not accept an atomic push: nothing was pushed to it, and wt does not push a stack branch by branch\n", remote)
	}
	fmt.Fprintf(w, "      %s\n", after)
	return out, false
}

func allAt(out map[string]StackPushed, group []stackItem) bool {
	return !slices.ContainsFunc(group, func(it stackItem) bool { return out[it.Branch].Outcome != PushedOK })
}

// noteOwed keeps on branch's result that its publication is still to note.
func noteOwed(out map[string]StackPushed, branch string, owed bool) {
	p := out[branch]
	p.markOwed = owed
	out[branch] = p
}

// reconcile is the answer to a push that failed with no word from the
// remote about any ref: a timeout or a dropped connection may come after the
// remote committed the transaction. The remote's own refs say where each
// branch is: at the new commit, at the lease, or neither, which is unknown.
func reconcile(ctx *kit.Context, w io.Writer, remote, endpoint string, group []stackItem, perr error, record func(stackItem, string, string), out map[string]StackPushed, after string) {
	names := make([]string, len(group))
	for i, it := range group {
		names[i] = it.RemoteBranch
	}
	got, rerr := wtsync.RemoteBranchTips(ctx.Repo.MainRoot, endpoint, names, kit.NetworkTimeout)
	if rerr != nil {
		fmt.Fprintf(w, "  ✗ the push to %s failed (%s) and %s could not be read back (%s): whether it moved anything is unknown; check with git ls-remote %s\n",
			remote, pushReason(perr), remote, pushReason(rerr), remote)
		for _, it := range group {
			record(it, PushedUnknown, "the push failed ("+pushReason(perr)+") and the remote could not be read back")
		}
		fmt.Fprintf(w, "      %s\n", after)
		return
	}
	var in, notIn, unknown []string
	for _, it := range group {
		switch at := got[it.RemoteBranch]; at {
		case it.New:
			record(it, PushedOK, "")
			in = append(in, it.Branch)
			noteOwed(out, it.Branch, afterPushed(ctx, w, it))
		case it.Lease:
			record(it, PushedNotSent, pushReason(perr))
			notIn = append(notIn, it.Branch)
		default:
			record(it, PushedUnknown, "the push failed ("+pushReason(perr)+"); the remote has it at "+leaseWord(at)+", neither the lease nor the new commit")
			unknown = append(unknown, it.Branch)
		}
	}
	fmt.Fprintf(w, "  ✗ the push to %s failed: %s\n      read back from %s: ", remote, pushReason(perr), remote)
	var parts []string
	for _, p := range []struct {
		what string
		l    []string
	}{{"at the new commit", in}, {"unchanged", notIn}, {"neither (unknown)", unknown}} {
		if len(p.l) > 0 {
			parts = append(parts, strings.Join(p.l, ", ")+" "+p.what)
		}
	}
	fmt.Fprintf(w, "%s\n      %s\n", strings.Join(parts, "; "), after)
}

// afterPushed is what a push to a URL leaves undone for a branch that is at
// its new commit on the remote: git moved no remote-tracking ref, a layer's
// publication is not recorded, and the line's own branch, or a layer the push
// created, has no upstream yet. Whatever fails is said.
func afterPushed(ctx *kit.Context, w io.Writer, it stackItem) (markOwed bool) {
	if it.Tracking != "" {
		if err := wtsync.UpdateTracking(ctx.Repo.MainRoot, it.Tracking, it.New, it.Lease); err != nil {
			fmt.Fprintf(w, "      note: %s was pushed, but %s could not be moved to it: %s\n", it.Branch, strings.TrimPrefix(it.Tracking, "refs/remotes/"), pushReason(err))
		}
	}
	if !it.Top {
		markOwed = !keepPublished(ctx, w, it.Branch, publication{it.Remote, it.RemoteBranch, it.Endpoint})
	}
	// Read again: an upstream set since the run took its lease stays.
	if it.SetUpstream && (it.Top || it.Lease == "") && ctx.Repo.Upstream(it.Branch) == "" {
		if err := wtsync.SetUpstream(ctx.Repo.MainRoot, it.Remote, it.RemoteBranch, it.Branch); err != nil {
			fmt.Fprintf(w, "      note: %s was pushed, but its upstream could not be set: %s\n", it.Branch, pushReason(err))
		}
	}
	return markOwed
}

// publication is where a branch was published: the remote as it is called, the
// branch there and the push URL.
type publication struct{ remote, branch, endpoint string }

// keepPublished records that branch was published, so that its remote branch,
// deleted since, is not taken for one never pushed; false when it could not.
func keepPublished(ctx *kit.Context, w io.Writer, branch string, at publication) bool {
	err := ctx.Repo.AddPushed(branch, at.endpoint, at.branch)
	if err != nil {
		fmt.Fprintf(w, "      note: %s is on %s/%s, but wt could not record that (%v)\n", branch, at.remote, at.branch, err)
	}
	return err == nil
}

func leaseWord(lease string) string {
	if lease == "" {
		return "absent"
	}
	return git.ShortID(lease, 7)
}

// refusals is, from git's report of a failed push, the reason it gives for
// each remote branch: the text in the parentheses of its " ! [rejected]"
// line.
func refusals(err error) map[string]string {
	out := map[string]string{}
	var gerr *git.Error
	if !errors.As(err, &gerr) {
		return out
	}
	for _, l := range strings.Split(gerr.Stderr, "\n") {
		l = strings.TrimSpace(l)
		if !strings.HasPrefix(l, "! [") {
			continue
		}
		_, rest, ok := strings.Cut(l, " -> ")
		if !ok {
			continue
		}
		name, reason, ok := strings.Cut(rest, " (")
		if !ok {
			continue
		}
		out[strings.TrimPrefix(strings.TrimSpace(name), "refs/heads/")] = strings.TrimSuffix(reason, ")")
	}
	return out
}
