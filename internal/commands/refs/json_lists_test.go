package refs

import (
	"testing"

	"github.com/anlindstrom/wt/internal/jsonout/jsonouttest"
)

func TestEveryJSONListPrintsAnArrayUnlessItsSchemaAllowsNull(t *testing.T) {
	roots := []any{PlanOutput{}, Result{}, SweptOutput{}, RestoreRefsPlanOutput{}, RestoreRefsResult{}, PurgePlanOutput{}, PurgeResult{}}
	nullable := map[string]string{
		"refs.RefResultItem.RestoreCommand": "refs-sweep.v1.json#/properties/items/items/properties/restoreCommand",
	}
	for _, gap := range jsonouttest.ListGaps(roots, nullable, nil) {
		t.Error(gap)
	}
}
