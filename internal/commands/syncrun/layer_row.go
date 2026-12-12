package syncrun

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/anlindstrom/wt/internal/commands/kit"
	"github.com/anlindstrom/wt/internal/git"
	"github.com/anlindstrom/wt/internal/wtsync"
)

// layerFacts is what a run knows of one layer it rebased: all that its row of
// the report is decided from.
type layerFacts struct {
	tip       wtsync.LayerTip
	samePatch bool
	patchErr  error // why the patches could not be compared
	edit      *wtsync.EditStop
	// reorder is what the run's reorder did to the layer, "" for a run with none.
	reorder    string
	autosquash bool
	upstream   string // the record's
	carrier    string // what the line was rebased onto, as the rows name it
}

// The values of StackLayer.Patch.
const (
	patchSame    = "same"
	patchChanged = "changed"
	patchUnknown = "unknown"
)

// patch is whether the layer still brings the same patch, and why not.
func (f layerFacts) patch() (patch, why string) {
	t := f.tip
	switch {
	case f.patchErr != nil:
		return patchUnknown, f.patchErr.Error()
	case f.samePatch:
		return patchSame, ""
	case f.edit != nil && t.Mapped == wtsync.MappedEmptied:
		return patchChanged, "the edit emptied every commit of it"
	case f.edit != nil && t.LeftOut > 0:
		return patchChanged, fmt.Sprintf("the edit emptied %s of it", kit.Count(t.LeftOut, "commit"))
	case f.edit != nil:
		return patchChanged, "the edit of " + git.ShortID(f.edit.Commit, 7) + " changed it, or a stop after it was resolved"
	case f.allFolded():
		return patchChanged, "every commit of it was folded into an earlier commit"
	case f.droppedAsEmpty() && t.Mapped == wtsync.MappedEmptied:
		return patchChanged, "every commit of it was dropped as empty"
	case f.droppedAsEmpty() && t.LeftOut == len(t.Emptied):
		return patchChanged, kit.Count(len(t.Emptied), "commit") + " of it dropped as empty"
	case t.Mapped == wtsync.MappedEmptied:
		return patchChanged, f.carrier + " already carries all of its commits"
	case t.LeftOut > 0:
		return patchChanged, fmt.Sprintf("%s already carries %s of it", f.carrier, kit.Count(t.LeftOut, "commit"))
	case f.reorder != "":
		return patchChanged, f.reorder
	case f.autosquash:
		return patchChanged, "a fixup was folded into it"
	}
	return patchChanged, "the rebase changed it: a stop resolved, a version lifted, or " + f.carrier + "'s changes around it"
}

// reorderWhy is what a reorder did to the layer of branch, "" for a run
// with none.
func reorderWhy(rec *wtsync.StackRecord, branch string) string {
	if len(rec.Reorders) == 0 {
		return ""
	}
	var moved []string
	for _, r := range rec.Reorders {
		what := git.ShortID(r.Moved, 7) + " " + strconv.Quote(r.MovedSubject)
		switch {
		case r.Layer == r.FromLayer:
		case r.Layer == branch:
			moved = append(moved, "the reorder moved "+what+" into it")
		case r.FromLayer == branch:
			moved = append(moved, "the reorder moved "+what+" out of it")
		}
	}
	if len(moved) == 0 {
		return "the reorder changed the order of its commits"
	}
	return strings.Join(moved, "; ")
}

// layerEnd is how a layer came to end where it does.
type layerEnd int

const (
	endsAtItsTip layerEnd = iota
	endReordered
	endTipCarried
	endAllCarried
	endDroppedEmpty
	endTipFolded
	endAllFolded
	endTipEmptiedByEdit
	endAllEmptiedByEdit
)

// end is how the layer came to end where it does.
func (f layerFacts) end() layerEnd {
	t := f.tip
	tipDropped, emptied := t.Mapped == wtsync.MappedTipDropped, t.Mapped == wtsync.MappedEmptied
	switch {
	case f.edit != nil && emptied:
		return endAllEmptiedByEdit
	case f.edit != nil && tipDropped:
		return endTipEmptiedByEdit
	case f.edit != nil:
		return endsAtItsTip
	case f.allFolded():
		return endAllFolded
	case f.droppedAsEmpty():
		return endDroppedEmpty
	case emptied:
		return endAllCarried
	case tipDropped && t.TipFolded && t.LeftOut == 0 && len(t.Emptied) == 0:
		return endTipFolded
	case tipDropped:
		return endTipCarried
	case t.Mapped == wtsync.MappedReordered:
		return endReordered
	}
	return endsAtItsTip
}

// allFolded is whether --autosquash folded the layer's every commit into an
// earlier one, with none left out or dropped.
func (f layerFacts) allFolded() bool {
	t := f.tip
	return f.edit == nil && f.autosquash && t.Mapped == wtsync.MappedEmptied && t.LeftOut == 0 && len(t.Emptied) == 0 && len(t.Picks) == 0
}

// droppedAsEmpty is whether the rebase itself dropped commits of the layer.
// Above an upstream git empties the ones the target carries, and those are
// said to be carried.
func (f layerFacts) droppedAsEmpty() bool { return len(f.tip.Emptied) > 0 && f.upstream == "" }
