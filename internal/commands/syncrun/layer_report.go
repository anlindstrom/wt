package syncrun

import (
	"cmp"
	"fmt"
	"io"
	"strings"

	"github.com/anlindstrom/wt/internal/commands/kit"
	"github.com/anlindstrom/wt/internal/git"
	"github.com/anlindstrom/wt/internal/jsonout"
	"github.com/anlindstrom/wt/internal/wtsync"
)

// reportLayers says what came of each layer and records it in the report.
// A move that stopped, or needs recovery, still reports every layer: what
// moved, what did not, and what to look at.
func (f *stackFinisher) reportLayers(tips []wtsync.LayerTip) (held, moved int) {
	w := f.w
	oldBase, newBase, below := f.rec.Line.Base, f.in.Onto, "the new base"
	for i, t := range tips {
		m, l := f.rec.Moves[i], &f.s.Layers[i]
		facts := f.readLayerFacts(t, oldBase, newBase)
		fillLayer(l, facts, m)
		switch m.Result {
		case wtsync.MoveMoved:
			moved++
			fmt.Fprintf(w, "  ✓ %s  %s → %s  %s%s; %s\n", m.Branch, git.ShortID(m.Old, 7), git.ShortID(m.New, 7),
				kit.Count(t.Expect, "commit"), f.endClause(facts, below), movedHow(m))
			f.offerLayerPush(l, m, m.New == newBase, layerBranches(tips))
		case wtsync.MoveUnchanged:
			fmt.Fprintf(w, "  = %s  %s unchanged%s\n", m.Branch, git.ShortID(m.Old, 7), f.endClause(facts, below))
		case wtsync.MoveHeld:
			held++
			fmt.Fprintf(w, "  ⏸ %s held: %s; to move it later: %s\n", m.Branch, m.Held, m.Command)
		case wtsync.MoveRecovery, wtsync.MovePlanned, wtsync.MoveMoving:
			sayUnfinishedMove(w, m)
		}
		if m.Note != "" {
			fmt.Fprintf(w, "      note: %s\n", m.Note)
		}
		oldBase, newBase, below = t.Old, t.New, t.Branch
	}
	return held, moved
}

// readLayerFacts reads what the row of the layer of t is decided from. The layer
// below it ended at oldBase before the run and ends at newBase now.
func (f *stackFinisher) readLayerFacts(t wtsync.LayerTip, oldBase, newBase string) layerFacts {
	rec := f.rec
	same, err := wtsync.SamePatch(f.main, oldBase, t.Old, newBase, t.New)
	return layerFacts{tip: t, samePatch: same, patchErr: err, edit: rec.Edit, reorder: reorderWhy(rec, t.Branch),
		autosquash: rec.Autosquash, upstream: rec.Upstream, carrier: cmp.Or(rec.OntoRef, "trunk")}
}

// fillLayer sets the run's fields of l, less its push, from what came of it.
func fillLayer(l *StackLayer, facts layerFacts, m wtsync.LayerMove) {
	t := facts.tip
	l.NewTip, l.CommitsAfter, l.Mapped, l.Result = jsonout.Strp(t.New), &t.Expect, jsonout.Strp(t.Mapped), jsonout.Strp(m.Result)
	patch, why := facts.patch()
	l.Patch = jsonout.Strp(patch)
	if why != "" {
		l.PatchWhy = jsonout.Strp(why)
	}
	if m.How != "" {
		l.How = jsonout.Strp(m.How)
	}
	if m.Path != "" {
		l.Worktree = jsonout.Strp(m.Path)
	}
	if m.Held != "" {
		l.Held = jsonout.Strp(m.Held)
	}
	if m.Command != "" {
		l.MoveCommand = jsonout.Strp(m.Command)
	}
	if m.Note != "" {
		l.Note = jsonout.Strp(m.Note)
	}
}

// movedHow is what a move that was made did, for its line.
func movedHow(m wtsync.LayerMove) string {
	if m.How == wtsync.MoveByWorktree {
		return "worktree reset"
	}
	return "branch moved"
}

// sayUnfinishedMove prints the line of a layer or a side branch whose move was
// cut short, or not reached.
func sayUnfinishedMove(w io.Writer, m wtsync.LayerMove) {
	if m.Result == wtsync.MoveRecovery {
		fmt.Fprintf(w, "  ✗ %s needs recovery: %s\n", m.Branch, m.Held)
		return
	}
	fmt.Fprintf(w, "  · %s not moved: the moves stopped before it\n", m.Branch)
}

// offerLayerPush says how a moved layer is pushed, or why nothing pushes it.
// empty is a layer left with no commits of its own, and layers every layer's
// branch.
func (f *stackFinisher) offerLayerPush(l *StackLayer, m wtsync.LayerMove, empty bool, layers []string) {
	s, rec := f.s, f.rec
	bp := pushOf(rec, m.Branch)
	if s.stood == nil {
		s.stood, s.empty = map[string]wtsync.OwnState{}, map[string]bool{}
	}
	s.stood[m.Branch], s.empty[m.Branch] = bp.Own, empty
	// The command comes from the destination and lease the push itself goes
	// over, never from a reading made since.
	var noPush string
	switch {
	case len(rec.Pushes) == 0:
		l.PushCommand, noPush = layerPush(f.in.Own, m.Branch, m.Path, f.main)
	case empty && (bp.Pushes() && bp.Lease == "" || bp.Own == wtsync.OwnNone):
		noPush = noCommitsOfItsOwn
	case bp.Pushes():
		s.items = append(s.items, stackItem{BranchPush: bp, New: m.New})
		l.PushCommand = pushArgv(m.Branch, m.Path, f.main, bp.Remote, bp.RemoteBranch, bp.Lease, bp.SetUpstream && bp.Lease == "")
	default:
		noPush = bp.Why
	}
	if noPush == "" {
		fmt.Fprintf(f.w, "      push: %s\n", strings.Join(l.PushCommand, " "))
		return
	}
	l.NoPushReason = jsonout.Strp(noPush)
	fmt.Fprintf(f.w, "      not pushed by this run, and no safe push: %s\n", noPush)
	f.sayHowToRecordPush(bp, empty, layers)
}

// sayHowToRecordPush names, for a moved layer nothing says where to push, the
// command that records it.
func (f *stackFinisher) sayHowToRecordPush(bp wtsync.BranchPush, empty bool, layers []string) {
	own, branch := f.in.Own, bp.Branch
	if !own.NowhereRecorded(branch) {
		return
	}
	record := branch + " (wt sync " + PushToName + " records where)"
	if to, ok := own.SiblingPushTo(branch, layers); ok {
		record = recordCommand(branch, kit.ShellQuote(to.String()))
		fmt.Fprintf(f.w, "      its siblings' records give %s; to record that: %s\n", to, record)
	} else if bp.Own == wtsync.OwnNone && !empty {
		fmt.Fprintf(f.w, "      to record where it pushes: %s\n", recordCommand(branch, anyDestination))
	}
	f.s.nowhere = append(f.s.nowhere, record)
}

func layerBranches(tips []wtsync.LayerTip) []string {
	out := make([]string, len(tips))
	for i, t := range tips {
		out[i] = t.Branch
	}
	return out
}

// endClause says, on a layer's line, how it came to end where it does, ""
// when it ends at its own tip. below is the layer under it.
func (f *stackFinisher) endClause(facts layerFacts, below string) string {
	t := facts.tip
	switch facts.end() {
	case endReordered:
		return ", reordered: another commit ends it"
	case endTipCarried:
		return ", tip dropped: " + facts.carrier + " carries it"
	case endAllCarried:
		return ", emptied: " + facts.carrier + " carries every commit of it"
	case endDroppedEmpty:
		dropped := make([]string, len(t.Emptied))
		for i, sha := range t.Emptied {
			dropped[i] = cmp.Or(nameCommit(f.main, sha), git.ShortID(sha, 7))
		}
		clause := ", dropped as empty: " + strings.Join(dropped, ", ")
		switch t.Mapped {
		case wtsync.MappedEmptied:
			return clause + "; ends where " + below + " ends"
		case wtsync.MappedTipDropped:
			return clause + f.endsAt(t.New)
		}
		return clause
	case endTipFolded:
		return ", tip folded: the fixup went into an earlier commit" + f.endsAt(t.New)
	case endAllFolded:
		return ", folded: every commit of it went into an earlier commit; ends where " + below + " ends"
	case endTipEmptiedByEdit:
		return ", tip dropped: the edit emptied it"
	case endAllEmptiedByEdit:
		return ", emptied: the edit emptied every commit of it"
	}
	return ""
}

// endsAt names the commit a layer now ends at, "" when it cannot be read.
func (f *stackFinisher) endsAt(sha string) string {
	if name := nameCommit(f.main, sha); name != "" {
		return "; ends at " + name
	}
	return ""
}

// nameCommit is sha's short id and subject, "" when it cannot be read.
func nameCommit(main, sha string) string {
	out, err := git.Run(main, "log", "-1", "--format=%h %s", sha)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(out)
}
