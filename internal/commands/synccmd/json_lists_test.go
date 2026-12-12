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
	for _, gap := range jsonouttest.ListGaps(roots, nullable, nil) {
		t.Error(gap)
	}
}
