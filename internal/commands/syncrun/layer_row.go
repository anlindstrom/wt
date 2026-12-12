package syncrun

import (
	"fmt"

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
	case len(t.Emptied) > 0 && f.upstream == "" && t.Mapped == wtsync.MappedEmptied:
		return patchChanged, "every commit of it was dropped as empty"
	case len(t.Emptied) > 0 && f.upstream == "" && t.LeftOut == len(t.Emptied):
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
	end := map[string]layerEnd{wtsync.MappedTip: endsAtItsTip, wtsync.MappedTipDropped: endTipCarried, wtsync.MappedEmptied: endAllCarried}[t.Mapped]
	if t.Mapped == wtsync.MappedReordered {
		end = endReordered
	}
	if len(t.Emptied) > 0 && f.edit == nil && f.upstream == "" {
		end = endDroppedEmpty
	}
	if t.Mapped == wtsync.MappedTipDropped && t.TipFolded && f.edit == nil && t.LeftOut == 0 && len(t.Emptied) == 0 {
		end = endTipFolded
	}
	if f.allFolded() {
		end = endAllFolded
	}
	if f.edit != nil {
		end = map[string]layerEnd{wtsync.MappedTip: endsAtItsTip, wtsync.MappedTipDropped: endTipEmptiedByEdit, wtsync.MappedEmptied: endAllEmptiedByEdit}[t.Mapped]
	}
	return end
}

// allFolded is whether --autosquash folded the layer's every commit into an
// earlier one, with none left out or dropped.
func (f layerFacts) allFolded() bool {
	t := f.tip
	return f.edit == nil && f.autosquash && t.Mapped == wtsync.MappedEmptied && t.LeftOut == 0 && len(t.Emptied) == 0 && len(t.Picks) == 0
}
