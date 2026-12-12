package retire

import (
	"testing"

	"github.com/anlindstrom/wt/internal/jsonout/jsonouttest"
)

func TestEveryJSONListPrintsAnArrayUnlessItsSchemaAllowsNull(t *testing.T) {
	roots := []any{RemovePlanOutput{}, RemoveOutput{}, SweepPlanOutput{}, SweepResult{}}
	nullable := map[string]string{
		"retire.RemoveLost.RestoreCommand":      "remove-plan.v1.json#/$defs/lost/properties/restoreCommand",
		"retire.RemoveOutput.RestoreCommand":    "remove.v1.json#/properties/restoreCommand",
		"retire.SweepResultItem.RestoreCommand": "sweep.v1.json#/$defs/item/properties/restoreCommand",
	}
	for _, gap := range jsonouttest.ListGaps(roots, nullable, nil) {
		t.Error(gap)
	}
}
