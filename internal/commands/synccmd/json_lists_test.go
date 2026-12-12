package synccmd

import (
	"testing"

	"github.com/anlindstrom/wt/internal/commands/syncrun"
	"github.com/anlindstrom/wt/internal/jsonout/jsonouttest"
)

func TestEveryJSONListPrintsAnArrayUnlessItsSchemaAllowsNull(t *testing.T) {
	roots := []any{SyncOverview{}, UpPlan{}, fixupResult{}, moveResult{}, orderResult{}, ownerResult{}, syncrun.RunResult{}, syncrun.UpResult{}}
	nullable := map[string]string{
		"synccmd.FoldLook.Checks":                  "sync.v1.json#/$defs/foldLook/properties/checks",
		"synccmd.FoldLook.HooksNotRun":             "sync.v1.json#/$defs/foldLook/properties/hooksNotRun",
		"syncrun.OwnRemote.FixCommand":             "sync.v1.json#/$defs/ownRemote/properties/fixCommand",
		"syncrun.StackLayer.PushCommand":           "sync-run.v2.json#/$defs/stackLayer/properties/pushCommand",
		"syncrun.StackReport.PushLaterCommand":     "sync-run.v2.json#/$defs/stack/properties/pushLaterCommand",
		"syncrun.StackReport.StepsCommand":         "sync-run.v2.json#/$defs/stack/properties/stepsCommand",
		"syncrun.SyncParticipant.OwedStepsCommand": "sync-run.v2.json#/$defs/participant/properties/owedStepsCommand",
		"syncrun.SyncParticipant.UndoCommand":      "sync-run.v2.json#/$defs/participant/properties/undoCommand",
		"syncrun.UpParticipant.FixCommand":         "up.v1.json#/$defs/participant/properties/fixCommand",
		"syncrun.UpParticipant.PushCommand":        "up.v1.json#/$defs/participant/properties/pushCommand",
	}
	// syncrun writes an empty slice into each of these by hand.
	notYetConverted := []string{
		"syncrun.AdoptedJSON.Commits",
		"syncrun.DroppedRecordJSON.Branches",
		"syncrun.DroppedRecordJSON.LayersToCreate",
		"syncrun.DroppedRecordJSON.Runs",
		"syncrun.FoldGuard.ConflictAllowed",
		"syncrun.FoldGuard.ExcludedGlobs",
		"syncrun.FoldMove.Lines",
		"syncrun.FoldMove.Paths",
		"syncrun.RunResult.LeftAlone",
		"syncrun.RunResult.Worktrees",
		"syncrun.Stack.ContextGaps",
		"syncrun.Stack.ContextUnchecked",
		"syncrun.Stack.Layers",
		"syncrun.Stack.SideBranches",
		"syncrun.Stack.Skipped",
		"syncrun.StackEdit.Emptied",
		"syncrun.StackEdit.Paths",
		"syncrun.StackFold.Moves",
		"syncrun.StackFold.Reorders",
		"syncrun.StackPush.Branches",
		"syncrun.StackPush.Conflicted",
		"syncrun.StackPush.Refused",
		"syncrun.StackSide.SameTip",
		"syncrun.SyncParticipant.Deferred",
		"syncrun.SyncParticipant.Emptied",
		"syncrun.SyncParticipant.LayerSteps",
		"syncrun.SyncParticipant.TestsOnly",
		"syncrun.TimingsJSON.Runs",
		"syncrun.TimingsJSON.Slowest",
		"syncrun.UpParticipant.FailedSteps",
		"syncrun.UpParticipant.Layers",
		"syncrun.UpResult.Worktrees",
	}
	for _, gap := range jsonouttest.ListGaps(roots, nullable, notYetConverted) {
		t.Error(gap)
	}
}
