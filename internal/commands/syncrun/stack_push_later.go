package syncrun

import (
	"cmp"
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

// KeepStackPush keeps, for wt sync push <work> --stack, what a --stack run or
// resume may leave unpushed: the moved layers and the line's own branch, with
// the leases the run took and the tips it left. It runs while the run still
// holds the line's lock, so a later run, which has to take it, cannot be
// replaced by this one's save; head is the line's tip as the run left it
// (empty: read now, for a caller that still holds the lock). The record is
// written before anything is pushed; SettleStackPush takes out what the push
// then sent. A line whose steps are owed (StackRun.KeepsOwed) is kept too: what
// is owed blocks its push until wt sync steps has run them. Nothing is kept
// for a line not left pushable (a check failed or is owed, its own branch has
// no safe push, the record has no leases), and a run that moved nothing (refused, restored, nothing to
// rebase) leaves what an earlier one kept: its tips are checked when it is
// pushed, so keeping it longer is safe and deleting it early is what costs.
// A record that cannot be written is said; it never fails the run.
func KeepStackPush(ctx *kit.Context, w io.Writer, run *StackRun, targets []PushTarget, head string) {
	if run == nil || run.Report.Restored || run.Report.Refusal != nil {
		return
	}
	main := ctx.Repo.MainRoot
	head = cmp.Or(run.provedTip, head)
	if head == "" {
		var err error
		if head, err = git.Run(main, "rev-parse", "--verify", "refs/heads/"+run.Report.Branch); err != nil {
			return
		}
	}
	if !movedSomething(run, head) {
		run.adoptOwing(main, targets)
		return
	}
	run.later.kept = keptPush(run, head, targets)
	if run.later.kept == nil {
		// Not pushable: it adds nothing, and what earlier runs kept stays.
		// Their tips no longer match the line, so a push refuses until the
		// line is put back (wt sync undo) or the record is dropped (--forget).
		return
	}
	var err error
	if run.later.kept, err = wtsync.AddPushRun(main, run.later.kept); err != nil {
		run.later.kept, run.later.unsaved = nil, true
		fmt.Fprintf(w, "  note: what is left unpushed could not be kept for a later push (%v)\n", err)
	}
}

// SettleStackPush is the end of the push of a run that KeepStackPush kept a
// record for: what the push sent is taken out of it, and the record goes when
// that was everything. Only the record this run wrote is touched: a later run
// of the line has its own. Nothing is left to say when the push sent it all.
func SettleStackPush(ctx *kit.Context, w io.Writer, run *StackRun) {
	if run == nil || run.later.kept == nil {
		return
	}
	sent, owed := maps.Clone(run.done), map[string]bool{}
	if sent == nil {
		sent = map[string]bool{}
	}
	if run.Report.Push != nil {
		for _, b := range run.Report.Push.Branches {
			sent[b.Branch] = b.Outcome == PushedOK && !b.markOwed
			owed[b.Branch] = b.markOwed
		}
	}
	all := run.later.kept.Branches()
	next := run.later.kept.WithMarkOwed(owed).Without(sent)
	sayMarkOwed(w, run.work, owed)
	var left []string
	if next != nil {
		left = next.Branches()
	}
	// Another push or a --forget may have taken the record since the run let
	// the line's lock go: the result names it only once it is checked, or
	// rewritten, under the records' lock.
	unchanged := len(left) == len(all) && len(left) > 0 && !anyOf(owed)
	var err error
	if unchanged {
		err = wtsync.PushRecordStands(ctx.Repo.MainRoot, run.later.kept)
	} else {
		err = wtsync.ReplacePushRecord(ctx.Repo.MainRoot, run.later.kept, next)
	}
	// Whether the record still owes a branch of this run's.
	mine := next != nil && slices.ContainsFunc(next.Runs(), func(r wtsync.PushRun) bool { return r.Epoch == run.later.kept.Epoch })
	run.later.settled = true
	if next != nil {
		owed, rerr := owedBlock(ctx.Repo.MainRoot, next)
		run.later.owed = owed != nil || rerr != nil
	}
	if err != nil {
		if run.Report.Push != nil {
			run.Report.Push.LineLeftOut = nil
		}
		why := "changed after this run saved it"
		if !errors.Is(err, wtsync.ErrPushRecordReplaced) {
			why = "could not be checked"
			doing := "updated"
			if unchanged {
				doing = "read"
			}
			fmt.Fprintf(w, "  note: the record of what is left for a later push could not be %s (%v)\n", doing, err)
		}
		if mine {
			run.later.note = fmt.Sprintf("the line's push record %s; %s shows what is left to push now", why, stackPushCommand(run.work, "--dry-run"))
			fmt.Fprintf(w, "  note: %s\n", run.later.note)
		}
		return
	}
	// A run whose own branches all went has nothing left to name, whatever
	// earlier runs still hold.
	if mine {
		run.nameLater(next, left)
	}
	switch {
	case len(left) > 0:
		fmt.Fprintf(w, "  ↪ %s\n", run.laterLine(next, left))
		return
	case len(run.nowhere) > 0:
		fmt.Fprintf(w, "  ↪ %s with nowhere to push: %s\n", kit.Count(len(run.nowhere), "moved layer"), strings.Join(run.nowhere, ", "))
	}
	if next != nil && len(left) == 0 && len(next.Owed()) > 0 {
		fmt.Fprintf(w, "  ↪ the push record keeps %s: %s creates a layer once it has a destination it can push to\n",
			strings.Join(next.Owed(), ", "), stackPushCommand(run.work))
	}
}

func anyOf(set map[string]bool) bool {
	return slices.Contains(slices.Collect(maps.Values(set)), true)
}

// sayMarkOwed says which pushed branches the record keeps only so that their
// publication is noted later.
func sayMarkOwed(w io.Writer, work string, owed map[string]bool) {
	for _, b := range slices.Sorted(maps.Keys(owed)) {
		if owed[b] {
			fmt.Fprintf(w, "  note: the push record keeps %s until wt has recorded its publication: %s records it without pushing the branch again\n", b, stackPushCommand(work))
		}
	}
}

// SayPushLater ends what a run or a resume prints about its push with the
// command that pushes what it left in the record, once SettleStackPush has
// checked there is a record and it holds something that command sends; for a
// record no push takes, with the command that says why.
func SayPushLater(w io.Writer, run *StackRun) {
	switch {
	case run == nil:
	case run.later.blocked:
		fmt.Fprintf(w, "no push takes the record: %s lists why\n", stackPushCommand(run.work, "--dry-run"))
	case run.later.stepsCommand != nil:
		fmt.Fprintf(w, "steps: %s\n", stepsCommand(run.work))
	case run.later.pushCommand != nil:
		fmt.Fprintf(w, "push: %s\n", stackPushCommand(run.work))
	}
}

// stackPushCommand is wt sync push <work> --stack with flags, as printed for
// pasting into a shell. A work name that reads as a flag goes last, after --.
func stackPushCommand(work string, flags ...string) string {
	return stackCommand("push", work, flags...)
}

// stepsCommand is wt sync steps <work> --stack, as stackPushCommand prints a
// command.
func stepsCommand(work string) string { return stackCommand("steps", work) }

func stackCommand(verb, work string, flags ...string) string {
	args := append([]string{"--stack"}, flags...)
	if strings.HasPrefix(work, "-") {
		args = append(args, "--", workArg(work))
	} else {
		args = append([]string{workArg(work)}, args...)
	}
	return "wt sync " + verb + " " + strings.Join(args, " ")
}

// undoCommand is wt sync undo <work>, as stackPushCommand prints a command.
func undoCommand(work string) string {
	if strings.HasPrefix(work, "-") {
		return "wt sync undo -- " + workArg(work)
	}
	return "wt sync undo " + workArg(work)
}

// workArg is a work name as a printed command takes it: quoted where a shell
// would read it as anything but itself.
func workArg(work string) string { return ShellArg(work) }

// ShellArg is s as a printed command takes it: quoted where a shell would
// read it as anything but itself.
func ShellArg(work string) string {
	plain := func(r rune) bool {
		return r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("_./@+=:,-", r)
	}
	// zsh expands a word that starts with = to a command's path.
	if work != "" && !strings.HasPrefix(work, "=") && strings.IndexFunc(work, func(r rune) bool { return !plain(r) }) < 0 {
		return work
	}
	return kit.ShellQuote(work)
}

// recoveryNote is what a reader of the result has to be told about a record
// the result cannot name, "" when there is nothing.
func (run *StackRun) recoveryNote() string {
	if run.later.kept != nil && !run.later.settled {
		return fmt.Sprintf("the run ended before it settled its push; %s shows what is left to push", stackPushCommand(run.work, "--dry-run"))
	}
	return run.later.note
}

// laterLine is what is left for wt sync push --stack, counting the branches
// that push sends: the line's own branch, left out when it would create its
// remote branch, is named with the flag that includes it.
func (run *StackRun) laterLine(next *wtsync.PushRecord, left []string) string {
	var line string
	sends := laterSends(next, left)
	switch conflicts := destinationConflicts(next); {
	case len(conflicts) > 0:
		line = fmt.Sprintf("%s: the recorded runs push %s to different remote branches or endpoints", run.unpushedLine(left), strings.Join(conflicts, ", "))
	case run.later.owed:
		line = fmt.Sprintf("%s: %s runs the steps owed, which no push goes before", run.unpushedLine(left), stepsCommand(run.work))
	case len(sends) == 0:
		line = fmt.Sprintf("%s kept for %s", next.Branch, stackPushCommand(run.work, "--push-line"))
	default:
		line = fmt.Sprintf("%s: %s pushes %s later", run.unpushedLine(sends), stackPushCommand(run.work), itOrThem(len(sends)))
		if len(sends) < len(left) {
			line += fmt.Sprintf("; the line's own branch, %s, goes with --push-line", next.Branch)
		}
	}
	return line + run.nowhereClause()
}

// nowhereClause ends the line that counts what is left with the moved layers
// that count leaves out, as nothing says where they push; "" with none.
func (run *StackRun) nowhereClause() string {
	if len(run.nowhere) == 0 {
		return ""
	}
	return fmt.Sprintf("; %d more with nowhere to push: %s", len(run.nowhere), strings.Join(run.nowhere, ", "))
}

// destinationConflicts is the branches rec's runs push to more than one place.
func destinationConflicts(rec *wtsync.PushRecord) []string {
	_, conflicts := rec.Merged()
	out := make([]string, len(conflicts))
	for i, c := range conflicts {
		out[i] = c.Branch
	}
	return out
}

// laterSends is what of left a plain wt sync push --stack sends: all of it
// but the line's own branch when that would create its remote branch.
func laterSends(next *wtsync.PushRecord, left []string) []string {
	if !lineCreates(next) {
		return left
	}
	return slices.DeleteFunc(slices.Clone(left), func(b string) bool { return b == next.Branch })
}

// nameLater is what the run's result says of rec's branches left: the
// command that pushes them, never with --push-line, which publishes the
// line's own branch and is for a person to add. With that branch alone left
// there is no command, and the push says it is left out, unless it tried that
// branch.
func (run *StackRun) nameLater(rec *wtsync.PushRecord, left []string) {
	run.later.blocked = len(destinationConflicts(rec)) > 0
	if len(laterSends(rec, left)) > 0 {
		cmd := []string{"wt", "sync", "push", run.work, "--stack"}
		if run.later.owed {
			cmd[2] = "steps"
			run.later.stepsCommand = cmd
		} else {
			run.later.pushCommand = cmd
		}
		return
	}
	items, _ := rec.Merged()
	for _, it := range items {
		tried := run.Report.Push != nil && slices.ContainsFunc(run.Report.Push.Branches, func(b StackPushed) bool { return b.Branch == it.Branch })
		if !it.Top || tried {
			continue
		}
		if run.Report.Push == nil {
			run.Report.Push = &StackPush{Branches: []StackPushed{}, Conflicted: []StackConflicted{}, Refused: []StackRefused{}}
		}
		run.Report.Push.LineLeftOut = jsonout.Strp(LineLeftOutWhy(it.BranchPush, run.work))
	}
}

// lineCreates is whether the record holds the line's own branch and a push
// would create it on its remote.
func lineCreates(rec *wtsync.PushRecord) bool {
	items, _ := rec.Merged()
	return slices.ContainsFunc(items, func(it wtsync.MergedItem) bool { return it.Top && it.Creates() })
}

// movedSomething is whether the run moved a layer or the line.
func movedSomething(run *StackRun, head string) bool {
	return head != run.Report.Head || slices.ContainsFunc(run.Report.Layers, func(l StackLayer) bool { return l.Result != nil && *l.Result == "moved" })
}

// adoptOwing takes, for a wt sync steps run that moved nothing, the record of
// the run whose steps it ran as the one this run pushes and settles.
func (run *StackRun) adoptOwing(main string, targets []PushTarget) {
	if run.owing == 0 || !slices.ContainsFunc(targets, func(t PushTarget) bool { return t.Branch == run.Report.Branch }) {
		return
	}
	rec, ok, err := wtsync.ReadPushRecord(main, run.Report.Branch)
	if err == nil && ok && slices.ContainsFunc(rec.Runs(), func(r wtsync.PushRun) bool { return r.Epoch == run.owing }) {
		run.later.kept, run.later.adopted = rec, true
	}
}

// keptPush is what KeepStackPush keeps, nil for nothing.
func keptPush(run *StackRun, head string, targets []PushTarget) *wtsync.PushRecord {
	if !slices.ContainsFunc(targets, func(t PushTarget) bool { return t.Branch == run.Report.Branch }) ||
		run.declined != "" || !run.linePush.Pushes() {
		return nil
	}
	items := append(slices.Clone(run.layerPushes), stackItem{BranchPush: run.linePush, New: head, Top: true})
	if len(items) == 0 || len(run.layerPushes) == 0 && head == run.Report.Head {
		return nil
	}
	rec := &wtsync.PushRecord{Branch: run.Report.Branch, Work: run.work, Epoch: run.epoch, Written: time.Now(),
		Head: run.Report.Head, Base: run.Report.Base, Commits: run.Report.Top.Commits, Subject: run.Report.Top.Subject}
	if run.Report.Top.Worktree != nil {
		rec.Path = *run.Report.Top.Worktree
	}
	rec.LayersRead = true
	for _, l := range run.Report.Layers {
		pl := wtsync.PushLayer{Branch: l.Branch, Result: str(l.Result), Tip: l.OldTip}
		if pl.Result == wtsync.MoveMoved {
			pl.Tip = str(l.NewTip)
		}
		rec.Layers = append(rec.Layers, pl)
	}
	for _, it := range items {
		rec.Items = append(rec.Items, wtsync.PushRecordItem{BranchPush: it.BranchPush, New: it.New, Top: it.Top})
	}
	for _, l := range run.Report.Layers {
		switch {
		case l.Held != nil:
			rec.Left = append(rec.Left, wtsync.PushLeft{Branch: l.Branch, Tip: l.OldTip, Why: "held: " + *l.Held})
		case l.NoPushReason != nil && l.Result != nil && *l.Result == "moved":
			rec.Left = append(rec.Left, wtsync.PushLeft{Branch: l.Branch, Tip: str(l.NewTip), Why: wtsync.NoSafePush + *l.NoPushReason,
				Own: run.movedLayers[l.Branch].stood, Empty: run.movedLayers[l.Branch].empty})
		}
	}
	return rec
}

func str(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

// LaterOptions tunes PushRecorded.
type LaterOptions struct {
	PushOptions
	// DryRun says what would be pushed and moves nothing.
	DryRun bool
}

// PushRecorded is wt sync push <work> --stack: the push a --stack run left
// for later, from the record it kept for the line whose own branch is branch.
// Nothing is fetched: each branch goes over a lease a run took. A remote is
// read for a branch whose runs took different ones, and by a dry run, which
// holds every branch to what git will. It refuses, before anything is pushed, a line with no record, a branch that is no longer
// at the tip the run left it (somebody worked on it since), and a remote that
// no longer pushes where the run recorded. A record several unpushed runs kept
// is pushed as one: each branch to the newest run's tip over the oldest run's
// lease that moved it, or over the newest's where the leases differ and the
// remote is at it; any other branch whose runs disagree is refused with the
// whole push. The returned Stack carries the push, for --json.
func PushRecorded(ctx *kit.Context, w io.Writer, work, branch string, opts LaterOptions) (*Stack, error) {
	main := ctx.Repo.MainRoot
	rec, ok, err := wtsync.ReadPushRecord(main, branch)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, fmt.Errorf("nothing recorded to push for %s; rebase with wt sync rebase --stack first, or %s pushes a line moved outside a wt run, each branch over a lease on its remote branch as last fetched",
			work, stackPushCommand(work, "--unrecorded"))
	}
	s := recordedStack(rec)
	conflicted := []StackConflicted{}
	refuse := func(why string) (*Stack, error) {
		s.Refusal = jsonout.Strp(why)
		if len(conflicted) > 0 {
			// A refusal for conflicted branches says which, for --json.
			s.Push = &StackPush{Branches: []StackPushed{}, Conflicted: conflicted, Refused: []StackRefused{}}
		}
		fmt.Fprintf(w, "  ✗ not pushed: %s; nothing was pushed, and the record is kept\n", why)
		if len(conflicted) > 0 {
			return s, saidRefusal{why}
		}
		return s, errors.New("not pushed: " + why)
	}
	read := recordedItems(ctx, rec)
	for _, c := range read.conflicts {
		conflicted = append(conflicted, StackConflicted{Branch: c.Branch, Why: c.Why})
	}
	items, merged, why := read.items, read.merged, read.why
	// The line's own branch is left out when pushing it would create its
	// remote branch, unless asked for.
	isLeftOut := func(it stackItem) bool { return it.Top && it.Creates() && !opts.PushLine }
	pushing := slices.DeleteFunc(slices.Clone(items), isLeftOut)
	runs := rec.Runs()
	unfinished := slices.ContainsFunc(runs, func(r wtsync.PushRun) bool { return r.Unrecorded })
	switch {
	case len(runs) > 1 && unfinished:
		fmt.Fprintf(w, "  %s: the push %s and an --unrecorded push that did not finish left for later (%s to %s), %s\n", work, kit.Count(len(runs)-1, "unpushed run"), runLabel(runs[0].Written), runLabel(rec.Written), kit.Count(len(pushing), "branch", "branches"))
	case len(runs) > 1:
		fmt.Fprintf(w, "  %s: the push %d unpushed runs left for later (%s to %s), %s\n", work, len(runs), runLabel(runs[0].Written), runLabel(rec.Written), kit.Count(len(pushing), "branch", "branches"))
	case rec.Unrecorded:
		fmt.Fprintf(w, "  %s: the push an --unrecorded push of %s did not finish, %s\n", work, runLabel(rec.Written), kit.Count(len(pushing), "branch", "branches"))
	default:
		fmt.Fprintf(w, "  %s: the push the run of %s left for later, %s\n", work, rec.Written.Local().Format("2006-01-02 15:04"), kit.Count(len(pushing), "branch", "branches"))
	}
	awaited := rec.Awaiting()
	isAwaited := func(branch string) bool {
		return slices.ContainsFunc(awaited, func(a wtsync.AwaitedLayer) bool { return a.Branch == branch })
	}
	for _, l := range rec.LeftOut() {
		if !isAwaited(l.Branch) {
			fmt.Fprintf(w, "  = %s left out by the run: %s\n", l.Branch, l.Why)
		}
	}
	// What a layer is left out for now, not what the run found.
	s.Skipped = slices.DeleteFunc(s.Skipped, func(x StackSkipped) bool { return isAwaited(x.Branch) })
	for _, x := range read.waiting {
		fmt.Fprintf(w, "  = %s left out: %s\n", x.Branch, x.Reason)
		s.Skipped = append(s.Skipped, x)
	}
	read.sayKept(w)
	s.Skipped = append(s.Skipped, read.held...)
	var lineWhy *string
	if len(pushing) < len(items) {
		for _, it := range items {
			if isLeftOut(it) {
				why := LineLeftOutWhy(it.BranchPush, work)
				fmt.Fprintf(w, "  = %s left out: %s\n", it.Branch, why)
				lineWhy = jsonout.Strp(why)
			}
		}
	}
	if opts.DryRun {
		for _, c := range read.conflicts {
			fmt.Fprintf(w, "  ✗ %s: %s\n", c.Branch, c.Why)
		}
	}
	if why != "" {
		return refuse(why)
	}
	if opts.DryRun {
		going, _, err := predictPushes(w, main, byRemote(pushing))
		if notice := read.staleNotice(true, going); notice != "" {
			fmt.Fprintf(w, "  %s\n", notice)
		}
		printWouldPush(w, slices.DeleteFunc(slices.Clone(pushing), func(it stackItem) bool { return !going[it.Remote] }), func(it stackItem) string {
			m, ok := mergedBy(merged, it.Branch)
			switch {
			case !ok || len(runs) < 2:
				return ""
			case m.LeaseFrom == m.TipFrom:
				return m.TipFrom.Name() + ", " + runLabel(m.TipFrom.Time)
			}
			return fmt.Sprintf("lease from %s, %s; tip from %s, %s", m.LeaseFrom.Name(), runLabel(m.LeaseFrom.Time), m.TipFrom.Name(), runLabel(m.TipFrom.Time))
		})
		fmt.Fprintf(w, "  --dry-run: nothing pushed\n")
		return s, err
	}
	if len(pushing) == 0 {
		left := rec
		if len(read.done) > 0 {
			left = rec.Without(read.keepDone(ctx, w))
			if err := wtsync.ReplacePushRecord(main, rec, left); err != nil {
				fmt.Fprintf(w, "  note: the record could not be rewritten to what is left (%v)\n", err)
				left = rec
			}
		}
		if left == nil {
			fmt.Fprintf(w, "  nothing to push, and the record is removed\n")
		} else {
			fmt.Fprintf(w, "  nothing to push, and the record is kept\n")
		}
		return s, nil
	}
	remotes := byRemote(pushing)
	branches := make([]string, len(pushing))
	for i, it := range pushing {
		branches[i] = it.Branch
	}
	if opts.Push != PushAlways {
		if opts.ConfirmPush == nil {
			return refuse("nobody to ask: pass --yes to push")
		}
		if !opts.ConfirmPush(branches) {
			return refuse("not confirmed")
		}
		// The answer took time: the record is read and every tip checked
		// again, and a record that is not the one asked about is not pushed.
		now, ok, err := wtsync.ReadPushRecord(main, branch)
		if err != nil {
			return nil, err
		}
		if !ok || now.Rev != rec.Rev || now.Epoch != rec.Epoch || !now.Written.Equal(rec.Written) {
			return refuse("the record changed while the question waited")
		}
		again := recordedItems(ctx, rec)
		if again.why != "" {
			conflicted = conflicted[:0]
			for _, c := range again.conflicts {
				conflicted = append(conflicted, StackConflicted{Branch: c.Branch, Why: c.Why})
			}
			return refuse(again.why)
		}
		asked := pushing
		read, items, merged = again, again.items, again.merged
		pushing = slices.DeleteFunc(slices.Clone(items), isLeftOut)
		// A destination recorded or lost while the question waited, or a
		// remote that pushes elsewhere now, changes what is created and where.
		if !samePush(asked, pushing) {
			return refuse(changedWhileAsked)
		}
		remotes = byRemote(pushing)
	}
	if rec, err = saveCreations(main, rec, pushing); err != nil {
		return refuse("the layers to create could not be saved in the record (" + err.Error() + ")")
	}
	fmt.Fprintln(w)
	if notice := read.staleNotice(false, nil); notice != "" {
		fmt.Fprintf(w, "  %s\n", notice)
	}
	results, allIn := pushRemotes(ctx, w, remotes, afterRebase(work))
	s.Push = &StackPush{Branches: []StackPushed{}, LineLeftOut: lineWhy, Conflicted: []StackConflicted{}, Refused: []StackRefused{}}
	pushedOK, owed := read.keepDone(ctx, w), map[string]bool{}
	for _, it := range pushing {
		r := results[it.Branch]
		// What an --unrecorded push wrote of itself is no run's.
		if m, ok := mergedBy(merged, it.Branch); ok && !m.TipFrom.Unrecorded {
			r.From = &StackRunRef{Epoch: m.TipFrom.Epoch, Time: m.TipFrom.Time}
		}
		s.Push.Branches = append(s.Push.Branches, r)
		pushedOK[it.Branch] = r.Outcome == PushedOK && !r.markOwed
		owed[it.Branch] = r.markOwed
	}
	// Only the record that was pushed from is deleted or rewritten, and what
	// was sent is taken out of every run: a push supersedes what any run
	// recorded for the branch.
	left := rec.WithMarkOwed(owed).Without(pushedOK)
	sayMarkOwed(w, work, owed)
	switch err := wtsync.ReplacePushRecord(main, rec, left); {
	case err != nil && left == nil:
		fmt.Fprintf(w, "  note: everything was pushed, but the record could not be removed (%v)\n", err)
	case err != nil:
		fmt.Fprintf(w, "  note: the record could not be rewritten to what is left (%v)\n", err)
	}
	if !allIn {
		return s, errors.New(work + " (stack push failed)")
	}
	return s, nil
}

// pushVerdict is what git's dry run of a push says of a branch it would not
// take: the outcome the push would report for it, and why.
type pushVerdict struct{ outcome, why string }

// predictPushes asks git for a dry run of each remote's atomic push, over the
// leases and refspecs the push would carry. It says what stops each branch of
// one that would fail, and returns the remotes whose push would go and the
// verdict on each branch of the others, with an error for those.
func predictPushes(w io.Writer, main string, remotes map[string][]stackItem) (map[string]bool, map[string]pushVerdict, error) {
	going, stopped := map[string]bool{}, map[string]pushVerdict{}
	var failing []string
	for _, remote := range slices.Sorted(maps.Keys(remotes)) {
		group := remotes[remote]
		err := wtsync.PushAtomicDryRun(main, group[0].Endpoint, atomicRefs(group), kit.NetworkTimeout)
		if err == nil {
			going[remote] = true
			continue
		}
		reasons := refusals(err)
		why := pushReason(err)
		if strings.Contains(err.Error(), noAtomic) {
			why = "it " + noAtomic + " push"
		}
		for _, it := range group {
			v := pushVerdict{outcome: PushedNotSent}
			switch r := reasons[it.RemoteBranch]; {
			case len(reasons) == 0:
				v.why = "the push to " + remote + " would fail: " + why
			case r == "stale info":
				v = pushVerdict{PushedLeaseFailed, fmt.Sprintf("%s/%s is not at %s, the lease the push goes over (git: stale info)", remote, it.RemoteBranch, leaseWord(it.Lease))}
			case r == "" || r == "atomic push failed":
				v.why = "not pushed, as " + remote + " takes its branches in one atomic push"
			default:
				v.why = remote + " would refuse it: " + r
			}
			stopped[it.Branch] = v
			fmt.Fprintf(w, "  ✗ %s: %s\n", it.Branch, v.why)
		}
		if len(reasons) > 0 {
			why = "git rejects it"
		}
		failing = append(failing, "to "+remote+", "+why)
	}
	if len(failing) > 0 {
		return going, stopped, errors.New("the push would fail: " + strings.Join(failing, "; "))
	}
	return going, stopped, nil
}

// saidRefusal is a refusal PushRecorded has printed: it ends the command
// with a failure and is not printed a second time.
type saidRefusal struct{ why string }

func (e saidRefusal) Error() string { return "not pushed: " + e.why }
func (e saidRefusal) Unwrap() error { return kit.ExitError{Code: 1} }

// recordedPush is what a record comes to as a push, read now.
type recordedPush struct {
	items  []stackItem
	merged []wtsync.MergedItem
	// conflicts are the branches the push is refused for because the runs
	// disagree about them.
	conflicts []wtsync.PushConflict
	// stale are the branches whose push goes over a newer run's lease in place
	// of older ones, each remote read to be at it.
	stale []wtsync.MergedItem
	// why is why the push is refused, "" when it goes.
	why string
	// waiting is the layers left out that a push may still create but this one
	// does not; done the ones there is nothing left to push of.
	waiting []StackSkipped
	done    map[string]doneLayer
	// held is the pushes the record holds that are not made, as the remote
	// stands.
	held []StackSkipped
}

// doneLayer is why there is nothing left to push of a layer, and where it was
// found published, zero when nothing is to be noted.
type doneLayer struct {
	why string
	at  publication
}

// keepDone notes the publication of each layer of done found published, and
// returns the branches the record is finished with: all of done but one whose
// publication could not be noted.
func (p recordedPush) keepDone(ctx *kit.Context, w io.Writer) map[string]bool {
	out := map[string]bool{}
	for _, b := range slices.Sorted(maps.Keys(p.done)) {
		at := p.done[b].at
		out[b] = at == (publication{}) || keepPublished(ctx, w, b, at)
	}
	return out
}

// sayKept says why each push the record holds is not made.
func (p recordedPush) sayKept(w io.Writer) {
	for _, b := range slices.Sorted(maps.Keys(p.done)) {
		fmt.Fprintf(w, "  = %s %s: nothing of it is left to push\n", b, p.done[b].why)
	}
	for _, x := range p.held {
		fmt.Fprintf(w, "  = %s not pushed: %s\n", x.Branch, x.Reason)
	}
}

// saveCreations is rec, replaced on disk by one that also holds the push of
// each layer items creates for the first time, before any of it is sent: a push
// cut short is then taken up against the same destination and lease.
func saveCreations(main string, rec *wtsync.PushRecord, items []stackItem) (*wtsync.PushRecord, error) {
	next := rec
	for _, it := range items {
		if it.creates != 0 {
			next = next.WithItem(it.creates, wtsync.PushRecordItem{BranchPush: it.BranchPush, New: it.New})
		}
	}
	if next == rec {
		return rec, nil
	}
	if err := wtsync.ReplacePushRecord(main, rec, next); err != nil {
		return rec, err
	}
	return next, nil
}

// staleNotice says whose leases replace the stale ones, "" when none do. A
// remote goes marks out, when it is not nil, is one whose push does not go.
func (p recordedPush) staleNotice(dryRun bool, goes map[string]bool) string {
	var runs []int64
	for _, it := range p.stale {
		if (goes == nil || goes[it.Remote]) && !slices.Contains(runs, it.LeaseFrom.Epoch) {
			runs = append(runs, it.LeaseFrom.Epoch)
		}
	}
	slices.Sort(runs)
	if len(runs) == 0 {
		return ""
	}
	verb := "pushing over"
	if dryRun {
		verb = "would push over"
	}
	matched, whose := fmt.Sprintf("run %d", runs[0]), fmt.Sprintf("run %d's", runs[0])
	if n := len(runs); n > 1 {
		names := make([]string, n)
		for i, e := range runs {
			names[i] = fmt.Sprint(e)
		}
		matched, whose = "runs "+strings.Join(names[:n-1], ", ")+" and "+names[n-1], "their"
	}
	return fmt.Sprintf("older runs' leases are stale: the remote matches %s; %s %s leases", matched, verb, whose)
}

// recordedItems is the record's branches as a push takes them (see
// wtsync.PushRecord.Merged), each with the runs it came from, and why not when
// the push is refused: the runs push a branch to different places, a branch is
// no longer at the tip the newest run left it at, a remote no longer pushes
// where the leases were taken, or, for a branch whose runs took different
// leases, the remote cannot be read or is not at the newest run's.
func recordedItems(ctx *kit.Context, rec *wtsync.PushRecord) recordedPush {
	main := ctx.Repo.MainRoot
	merged, conflicts := rec.Merged()
	own := wtsync.ReadOwnOrUnknown(main, ctx.Config.MainBranch)
	out := recordedPush{conflicts: conflicts, done: map[string]doneLayer{}}
	// published is the branches the record holds a push of that is not to be
	// made: wt published them there already.
	published := map[string]bool{}
	for i, it := range merged {
		if out.alreadyPublished(ctx, own, it) {
			// Nothing of it goes, so its leases are not settled either.
			published[it.Branch], merged[i].LeasesDiffer = true, ""
		}
	}
	var moved movedBranches
	var reasons []string
	if why := owedWhy(main, rec); why != "" {
		reasons = append(reasons, why)
	}
	if n := len(conflicts); n > 0 {
		reasons = append(reasons, fmt.Sprintf("%s: the recorded runs push %s to different remote branches or endpoints; %s",
			kit.Count(n, "branch", "branches"), itOrThem(n), forgetAndRunAgain(rec.Work)))
	}
	for _, it := range merged {
		if published[it.Branch] {
			continue
		}
		tip, err := git.Run(main, "rev-parse", "--verify", "refs/heads/"+it.Branch)
		moved.add(it.Branch, tip, it.New, err)
	}
	if why := moved.why(rec); why != "" {
		reasons = append(reasons, why+"; "+undoCommand(rec.Work)+" puts the run back, or "+forgetAndRunAgain(rec.Work))
	}
	merged, creates := out.awaited(ctx, own, rec, merged)
	reasons = append(reasons, unsentLayers(ctx, own, rec, merged, conflicts)...)
	if unread := runsWithoutLayers(rec); len(unread) > 0 {
		reasons = append(reasons, "the record of "+strings.Join(unread, ", ")+" was written by a wt that did not keep the line's layers, so it cannot show that every moved layer is in it; push the layers it names by hand over the leases it recorded, or "+stackPushCommand(rec.Work, "--forget")+" drops the record, and a fresh --no-push run records the line again")
	}
	out.merged = merged
	for _, it := range merged {
		if !published[it.Branch] {
			out.items = append(out.items, stackItem{BranchPush: it.BranchPush, New: it.New, Top: it.Top, creates: creates[it.Branch]})
		}
	}
	if len(conflicts) > 0 {
		reasons = append(reasons, stackPushCommand(rec.Work, "--dry-run")+" lists them")
	}
	if len(reasons) > 0 {
		out.why = strings.Join(reasons, "; ")
		return out
	}
	if err := checkEndpoints(main, byRemote(out.items)); err != nil {
		out.items, out.why = nil, err.Error()
		return out
	}
	out.settleLeases(main, rec.Work)
	return out
}

// alreadyPublished reports a push the record holds that is not to be made, and
// notes in p what becomes of it: one that went through and owes only wt's note
// of it, or a creation of a layer wt has noted publishing there since, which
// is settled if the remote is at it and never sent again.
func (p *recordedPush) alreadyPublished(ctx *kit.Context, own *wtsync.Own, it wtsync.MergedItem) bool {
	if it.Top {
		return false
	}
	ref := it.Remote + "/" + it.RemoteBranch
	at := publication{it.Remote, it.RemoteBranch, it.Endpoint}
	if it.MarkOwed {
		p.done[it.Branch] = doneLayer{why: "was pushed to " + ref, at: at}
		return true
	}
	if it.Lease != "" || !own.Published(it.Branch, it.Endpoint, it.RemoteBranch) {
		return false
	}
	got, err := wtsync.RemoteRefs(ctx.Repo.MainRoot, it.Endpoint, []string{it.RemoteBranch}, kit.NetworkTimeout)
	switch {
	case err != nil:
		p.held = append(p.held, StackSkipped{Branch: it.Branch, Tip: it.New,
			Reason: "wt pushed it to " + ref + ", and the remote could not be read (" + pushReason(err) + ")"})
	case got[it.RemoteBranch] == it.New:
		p.done[it.Branch] = doneLayer{why: "is at " + ref + " already"}
	case got[it.RemoteBranch] == "":
		p.done[it.Branch] = doneLayer{why: "was pushed to " + ref + ", that branch is not there now, and it is not made again"}
	default:
		p.held = append(p.held, StackSkipped{Branch: it.Branch, Tip: it.New,
			Reason: "wt pushed it to " + ref + ", which is " + leaseWhere(got[it.RemoteBranch]) + " now, and the record holds no lease to push over it; push it by hand"})
	}
	return true
}

// awaited adds to merged, in the line's order, each layer the record may
// still create that this push can: still at the tip the run left it at, with
// commits of its own, a destination recorded for it and no remote branch
// there. Its push is over the lease that the branch does not exist. It returns
// the epoch of the run that left out each layer it added, and notes the others
// in p.
func (p *recordedPush) awaited(ctx *kit.Context, own *wtsync.Own, rec *wtsync.PushRecord, merged []wtsync.MergedItem) ([]wtsync.MergedItem, map[string]int64) {
	at := map[string]int{}
	var layers []string
	for _, run := range rec.Runs() {
		for i, l := range run.Layers {
			at[l.Branch] = i
			layers = append(layers, l.Branch)
		}
	}
	awaited := rec.Awaiting()
	slices.SortStableFunc(awaited, func(a, b wtsync.AwaitedLayer) int { return at[a.Branch] - at[b.Branch] })
	creates := map[string]int64{}
	inTrunk := sync.OnceValues(func() ([]string, error) { return mergedIntoTrunk(ctx) })
	for _, a := range awaited {
		bp, why := p.creation(ctx, own, rec, a, layers, inTrunk)
		if why != "" {
			p.waiting = append(p.waiting, StackSkipped{Branch: a.Branch, Tip: a.Tip, Reason: why})
		}
		if !bp.Pushes() {
			continue
		}
		i := slices.IndexFunc(merged, func(m wtsync.MergedItem) bool { return m.Top || at[m.Branch] > at[a.Branch] })
		if i < 0 {
			i = len(merged)
		}
		merged = slices.Insert(merged, i, wtsync.MergedItem{PushRecordItem: wtsync.PushRecordItem{BranchPush: bp, New: a.Tip}, LeaseFrom: a.From, TipFrom: a.From})
		creates[a.Branch] = a.From.Epoch
	}
	return merged, creates
}

// creation is the push that creates a's remote branch now; or why there is
// none; or neither, for a layer it noted in p as done. A read that fails keeps
// the layer.
func (p *recordedPush) creation(ctx *kit.Context, own *wtsync.Own, rec *wtsync.PushRecord, a wtsync.AwaitedLayer, layers []string,
	inTrunk func() ([]string, error)) (wtsync.BranchPush, string) {
	var none wtsync.BranchPush
	tip, there, err := ctx.Repo.ResolveRef("refs/heads/" + a.Branch)
	switch {
	case err != nil:
		return none, "its tip could not be read (" + err.Error() + ")"
	case !there:
		p.done[a.Branch] = doneLayer{why: "is gone"}
		return none, ""
	}
	bp := own.BranchPush(a.Branch, false)
	if bp.Pushes() && bp.Lease == tip {
		// The tracking ref says it is published; the remote has the say.
		ref := bp.Remote + "/" + bp.RemoteBranch
		got, err := wtsync.RemoteRefs(ctx.Repo.MainRoot, bp.Endpoint, []string{bp.RemoteBranch}, kit.NetworkTimeout)
		switch {
		case err != nil:
			return none, "whether " + ref + " is at it could not be read from the remote (" + pushReason(err) + ")"
		case got[bp.RemoteBranch] != tip:
			return none, ref + " was last fetched at it, but on the remote it is " + leaseWhere(got[bp.RemoteBranch]) + "; fetch, then push again"
		}
		p.done[a.Branch] = doneLayer{why: "is at " + ref + " already", at: publication{bp.Remote, bp.RemoteBranch, bp.Endpoint}}
		return none, ""
	}
	if tip != a.Tip {
		return none, fmt.Sprintf("it is at %s, the run left it at %s, so it is not created; a fresh --no-push run records it again", git.ShortID(tip, 7), git.ShortID(a.Tip, 7))
	}
	merged, err := inTrunk()
	switch {
	case err != nil:
		return none, "whether it has commits of its own could not be read (" + err.Error() + ")"
	case slices.Contains(merged, a.Branch):
		return none, noCommitsOfItsOwn
	case bp.Pushes() && bp.Lease != "":
		return none, bp.Remote + "/" + bp.RemoteBranch + " is there now, and the record holds no lease to push over it; push it by hand"
	case bp.Pushes():
		return bp, ""
	}
	why := bp.Why
	if bp.Own == wtsync.OwnNone && own.NowhereRecorded(a.Branch) {
		dest := anyDestination
		if to, ok := own.SiblingPushTo(a.Branch, layers); ok {
			dest = kit.ShellQuote(to.String())
		}
		why += fmt.Sprintf("; %s records where it pushes, and %s then creates it", recordCommand(a.Branch, dest), stackPushCommand(rec.Work))
	}
	return none, why
}

// mergedIntoTrunk is the local branches whose tips origin's trunk, as last
// fetched, already holds; none where there is no such ref.
func mergedIntoTrunk(ctx *kit.Context) ([]string, error) {
	trunk := "refs/remotes/origin/" + ctx.Config.MainBranch
	if _, there, err := ctx.Repo.ResolveRef(trunk); err != nil || !there {
		return nil, err
	}
	return ctx.Repo.MergedInto(trunk)
}

// settleLeases reads from their remotes the branches whose runs took
// different leases, all of them before anything is pushed: each must be at
// the newest run's, which a push made between the runs explains. The push is
// still leased on that commit, so git refuses a remote that moves after this.
func (p *recordedPush) settleLeases(main, work string) {
	disputed := map[string][]wtsync.MergedItem{}
	for _, it := range p.merged {
		if it.LeasesDiffer != "" {
			disputed[it.Remote] = append(disputed[it.Remote], it)
		}
	}
	var off, unread int
	var unreadWhy []string
	for _, remote := range slices.Sorted(maps.Keys(disputed)) {
		group := disputed[remote]
		names := make([]string, len(group))
		for i, it := range group {
			names[i] = it.RemoteBranch
		}
		at, err := wtsync.RemoteRefs(main, group[0].Endpoint, names, kit.NetworkTimeout)
		if err != nil {
			unreadWhy = append(unreadWhy, fmt.Sprintf("%s could not be read (%s)", remote, pushReason(err)))
		}
		for _, it := range group {
			switch {
			case err != nil:
				unread++
				p.conflicts = append(p.conflicts, wtsync.PushConflict{Branch: it.Branch,
					Why: fmt.Sprintf("the leases differ (%s), and %s could not be read", it.LeasesDiffer, remote)})
			case at[it.RemoteBranch] != it.Lease:
				off++
				p.conflicts = append(p.conflicts, wtsync.PushConflict{Branch: it.Branch,
					Why: fmt.Sprintf("the leases differ (%s), and %s/%s is %s", it.LeasesDiffer, remote, it.RemoteBranch, leaseWhere(at[it.RemoteBranch]))})
			default:
				p.stale = append(p.stale, it)
			}
		}
	}
	const differ = "the recorded runs' leases differ and"
	list := stackPushCommand(work, "--dry-run") + " lists them"
	switch {
	case off > 0:
		p.why = fmt.Sprintf("%s: %s the remote is not at the newest run's", kit.Count(off, "branch", "branches"), differ)
		if unread > 0 {
			p.why += fmt.Sprintf("; %d more could not be checked, as %s", unread, strings.Join(unreadWhy, " and "))
		}
		p.why += "; " + forgetAndRunAgain(work) + "; " + list
	case unread > 0:
		p.why = fmt.Sprintf("%s: %s %s; push again once it can be read; %s", kit.Count(unread, "branch", "branches"), differ, strings.Join(unreadWhy, " and "), list)
	}
	if p.why != "" {
		p.stale = nil
	}
}

func leaseWhere(at string) string {
	if at == "" {
		return "absent"
	}
	return "at " + git.ShortID(at, 7)
}

func forgetAndRunAgain(work string) string {
	return stackPushCommand(work, "--forget") + ", then a fresh --no-push run"
}

func itOrThem(n int) string {
	if n == 1 {
		return "it"
	}
	return "them"
}

// unsentLayers is why the layers the runs name that the push does not send
// stop it: each such layer, unchanged by the runs or sent by an earlier push
// of the record, must stand at the tip the newest run naming it left it at
// and level with its remote branch, or the layers pushed above it would leave
// the stack split on the remote. A layer a run left out is named by the push
// instead, and one with nowhere to push or no remote branch yet has nothing
// to be level with.
func unsentLayers(ctx *kit.Context, own *wtsync.Own, rec *wtsync.PushRecord, merged []wtsync.MergedItem, conflicts []wtsync.PushConflict) []string {
	var reasons []string
	seen := map[string]bool{}
	runs := rec.Runs()
	for i := len(runs) - 1; i >= 0; i-- {
		for _, l := range runs[i].Layers {
			if seen[l.Branch] {
				continue
			}
			seen[l.Branch] = true
			// A run that has sent all its pushes holds no layer to them any
			// more.
			if runs[i].SentAll() {
				continue
			}
			// Left out by the newest run that names it: held, or moved with no
			// safe push. What an older run left out does not count.
			leftNow := l.Result == wtsync.MoveHeld || slices.ContainsFunc(runs[i].Left, func(p wtsync.PushLeft) bool { return p.Branch == l.Branch })
			conflicted := slices.ContainsFunc(conflicts, func(c wtsync.PushConflict) bool { return c.Branch == l.Branch })
			if l.Branch == rec.Branch || leftNow || conflicted || slices.ContainsFunc(merged, func(m wtsync.MergedItem) bool { return m.Branch == l.Branch }) {
				continue
			}
			way := "push " + l.Branch + " first, then push again, or " + stackPushCommand(rec.Work, "--forget") + " drops the record"
			if why := unsentLayer(ctx, own, l, "where "+runOf(runs[i])+" left it",
				"the runs left it unchanged, so it was already off its remote branch before them", way); why != "" {
				reasons = append(reasons, why)
			}
		}
	}
	return reasons
}

// unsentLayer is why layer l, which a push of the layers above it does not
// send, stops that push, "" when it does not: it is no longer at its tip,
// which left says where it is from, or it differs from its remote branch, so
// the push would leave the stack split on the remote. A layer with nowhere to
// push, or no remote branch yet, has nothing on the remote to split; one whose
// remote branch cannot be read is refused. unchanged says why an unchanged
// layer is off its remote, and way how to go on.
func unsentLayer(ctx *kit.Context, own *wtsync.Own, l wtsync.PushLayer, left, unchanged, way string) string {
	local, err := git.Run(ctx.Repo.MainRoot, "rev-parse", "--verify", "refs/heads/"+l.Branch)
	if err != nil || local != l.Tip {
		return fmt.Sprintf("%s is no longer at %s, %s", l.Branch, git.ShortID(l.Tip, 7), left)
	}
	tracking, none, why := own.Destination(l.Branch)
	switch {
	case none:
		return ""
	case why != "":
		return fmt.Sprintf("%s cannot be compared with its remote branch (%s), so the push cannot show the stack stays whole on the remote", l.Branch, why)
	}
	remote, ok, rerr := ctx.Repo.ResolveRef(tracking)
	if rerr != nil {
		return fmt.Sprintf("%s cannot be compared with %s: %v", l.Branch, strings.TrimPrefix(tracking, "refs/remotes/"), rerr)
	}
	if !ok || remote == local {
		return ""
	}
	what := "a run moved it and the record holds no push for it"
	if l.Result == wtsync.MoveUnchanged {
		what = unchanged
	}
	return fmt.Sprintf("%s differs from %s, and the push does not send it (%s): pushing the layers above it would leave the stack split on the remote; %s",
		l.Branch, strings.TrimPrefix(tracking, "refs/remotes/"), what, way)
}

// runsWithoutLayers is the runs of the record, by label, that did not keep
// the line's layers.
func runsWithoutLayers(rec *wtsync.PushRecord) []string {
	var out []string
	for _, run := range rec.Runs() {
		if !run.LayersRead {
			out = append(out, "the run of "+runLabel(run.Written))
		}
	}
	return out
}

func mergedBy(merged []wtsync.MergedItem, branch string) (wtsync.MergedItem, bool) {
	i := slices.IndexFunc(merged, func(m wtsync.MergedItem) bool { return m.Branch == branch })
	if i < 0 {
		return wtsync.MergedItem{}, false
	}
	return merged[i], true
}

func runLabel(t time.Time) string { return t.Local().Format("2006-01-02 15:04") }

// runOf names r by when it wrote its entry: a run, or the --unrecorded push
// that wrote the entry of itself and did not finish.
func runOf(r wtsync.PushRun) string {
	if r.Unrecorded {
		return "the --unrecorded push of " + runLabel(r.Written)
	}
	return "the run of " + runLabel(r.Written)
}

// printWouldPush is --dry-run's line for each branch: where it pushes and by
// which rule, lease → new, and what from says of the lease, "" for nothing:
// for a record of several runs, the runs the lease and the tip are from.
func printWouldPush(w io.Writer, pushing []stackItem, from func(stackItem) string) {
	for _, it := range pushing {
		lease := "new on " + it.Remote
		if it.Lease != "" {
			lease = git.ShortID(it.Lease, 7)
		}
		fmt.Fprintf(w, "  would push %s  %s/%s (%s)  %s → %s", it.Branch, it.Remote, it.RemoteBranch, it.Rule, lease, git.ShortID(it.New, 7))
		if note := from(it); note != "" {
			fmt.Fprintf(w, "  [%s]", note)
		}
		fmt.Fprintln(w)
	}
}

// recordedStack is the stack a later push reports: the line as the run read
// it, no layers moved by this push, the ones left out named as skipped.
func recordedStack(rec *wtsync.PushRecord) *Stack {
	s := &Stack{Branch: rec.Branch, Base: rec.Base, Head: rec.Head,
		Layers: []StackLayer{}, Skipped: []StackSkipped{}, SideBranches: []StackSide{}, ContextGaps: []StackContextGap{}, ContextUnchecked: []string{},
		Top: &StackTop{Branch: rec.Branch, OldTip: rec.Head, Commits: rec.Commits, Subject: rec.Subject}}
	if rec.Path != "" {
		s.Top.Worktree = jsonout.Strp(rec.Path)
	}
	for _, l := range rec.LeftOut() {
		s.Skipped = append(s.Skipped, StackSkipped{Branch: l.Branch, Tip: l.Tip, Reason: l.Why})
	}
	return s
}

// unpushedLine is how many branches the record leaves for a later push, and
// how many of them an earlier run left there and this run did not move.
func (run *StackRun) unpushedLine(left []string) string {
	own := map[string]bool{}
	for _, it := range run.later.kept.Run().Items {
		own[it.Branch] = true
	}
	earlier := 0
	for _, b := range left {
		if !own[b] {
			earlier++
		}
	}
	line := kit.Count(len(left), "branch", "branches") + " left unpushed"
	switch {
	case earlier == 1 && len(left) == 1:
		line += " (from an earlier run)"
	case earlier == len(left) && earlier > 0:
		line += " (all from earlier runs)"
	case earlier > 0:
		line += fmt.Sprintf(" (%d of them from earlier runs)", earlier)
	}
	if len(left) == 1 {
		return line + ", with its lease"
	}
	return line + ", with their leases"
}
