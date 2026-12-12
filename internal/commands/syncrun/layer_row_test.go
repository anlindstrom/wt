package syncrun

import (
	"errors"
	"testing"

	"github.com/anlindstrom/wt/internal/wtsync"
)

// Each case holds what would give a later answer too, so the order of the
// answers is pinned with them.
func TestALayersRowSaysWhatTheRunDidToItInThisOrder(t *testing.T) {
	t.Parallel()
	edit := &wtsync.EditStop{Commit: "0123456789abcdef"}
	const reorder = "the reorder changed the order of its commits"
	plan := func(mapped string, leftOut int, emptied ...string) wtsync.LayerTip {
		return wtsync.LayerTip{LayerPlan: wtsync.LayerPlan{Mapped: mapped, LeftOut: leftOut, Emptied: emptied}}
	}
	tipFolded := func(tip wtsync.LayerTip) wtsync.LayerTip {
		tip.TipFolded = true
		return tip
	}
	withPicks := func(tip wtsync.LayerTip) wtsync.LayerTip {
		tip.Picks = []string{"c1"}
		return tip
	}
	for _, c := range []struct {
		name  string
		facts layerFacts
		patch string
		why   string
		end   layerEnd
	}{
		{"unreadable patch", layerFacts{tip: plan(wtsync.MappedTip, 0), patchErr: errors.New("no patch-id"), edit: edit},
			patchUnknown, "no patch-id", endsAtItsTip},
		{"same patch", layerFacts{tip: plan(wtsync.MappedTip, 0), samePatch: true, edit: edit},
			patchSame, "", endsAtItsTip},

		{"edit emptied all", layerFacts{tip: plan(wtsync.MappedEmptied, 2, "c1", "c2"), edit: edit, reorder: reorder, autosquash: true},
			patchChanged, "the edit emptied every commit of it", endAllEmptiedByEdit},
		{"edit emptied the tip", layerFacts{tip: tipFolded(plan(wtsync.MappedTipDropped, 1, "c1")), edit: edit, reorder: reorder, autosquash: true},
			patchChanged, "the edit emptied 1 commit of it", endTipEmptiedByEdit},
		{"edit changed it", layerFacts{tip: plan(wtsync.MappedTip, 0), edit: edit, autosquash: true},
			patchChanged, "the edit of 0123456 changed it, or a stop after it was resolved", endsAtItsTip},
		{"edit under a reordered end", layerFacts{tip: plan(wtsync.MappedReordered, 0), edit: edit, reorder: reorder},
			patchChanged, "the edit of 0123456 changed it, or a stop after it was resolved", endsAtItsTip},

		{"all folded", layerFacts{tip: plan(wtsync.MappedEmptied, 0), reorder: reorder, autosquash: true},
			patchChanged, "every commit of it was folded into an earlier commit", endAllFolded},
		{"emptied, not by the fold alone: a pick", layerFacts{tip: withPicks(plan(wtsync.MappedEmptied, 0)), reorder: reorder, autosquash: true},
			patchChanged, "trunk already carries all of its commits", endAllCarried},
		{"emptied, not by the fold alone: one left out", layerFacts{tip: plan(wtsync.MappedEmptied, 1), reorder: reorder, autosquash: true},
			patchChanged, "trunk already carries all of its commits", endAllCarried},

		{"dropped all as empty", layerFacts{tip: plan(wtsync.MappedEmptied, 1, "c1"), reorder: reorder, autosquash: true},
			patchChanged, "every commit of it was dropped as empty", endDroppedEmpty},
		{"dropped some as empty", layerFacts{tip: tipFolded(plan(wtsync.MappedTipDropped, 1, "c1")), reorder: reorder, autosquash: true},
			patchChanged, "1 commit of it dropped as empty", endDroppedEmpty},
		{"dropped one as empty, left one out", layerFacts{tip: plan(wtsync.MappedTip, 2, "c1"), reorder: reorder, autosquash: true},
			patchChanged, "trunk already carries 2 commits of it", endDroppedEmpty},

		{"dropped all above an upstream", layerFacts{tip: plan(wtsync.MappedEmptied, 1, "c1"), upstream: "u1", reorder: reorder, autosquash: true},
			patchChanged, "trunk already carries all of its commits", endAllCarried},
		{"dropped the tip above an upstream", layerFacts{tip: tipFolded(plan(wtsync.MappedTipDropped, 1, "c1")), upstream: "u1", reorder: reorder, autosquash: true},
			patchChanged, "trunk already carries 1 commit of it", endTipCarried},
		{"tip folded, one left out", layerFacts{tip: tipFolded(plan(wtsync.MappedTipDropped, 1)), reorder: reorder, autosquash: true},
			patchChanged, "trunk already carries 1 commit of it", endTipCarried},

		{"reordered", layerFacts{tip: plan(wtsync.MappedReordered, 0), reorder: reorder, autosquash: true},
			patchChanged, reorder, endReordered},
		{"tip folded", layerFacts{tip: tipFolded(plan(wtsync.MappedTipDropped, 0)), autosquash: true},
			patchChanged, "a fixup was folded into it", endTipFolded},
		{"rebased", layerFacts{tip: plan(wtsync.MappedTip, 0)},
			patchChanged, "the rebase changed it: a stop resolved, a version lifted, or trunk's changes around it", endsAtItsTip},
	} {
		c.facts.carrier = "trunk"
		if patch, why := c.facts.patch(); patch != c.patch || why != c.why {
			t.Errorf("%s: patch %s (%s), want %s (%s)", c.name, patch, why, c.patch, c.why)
		}
		if end := c.facts.end(); end != c.end {
			t.Errorf("%s: end %d, want %d", c.name, end, c.end)
		}
	}
}
