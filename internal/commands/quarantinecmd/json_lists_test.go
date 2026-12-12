package quarantinecmd

import (
	"testing"

	"github.com/anlindstrom/wt/internal/jsonout/jsonouttest"
)

func TestEveryJSONListPrintsAnArrayUnlessItsSchemaAllowsNull(t *testing.T) {
	roots := []any{RestorePlanOutput{}, RestoreOutput{}, PurgePlanOutput{}, PurgeOutput{}}
	for _, gap := range jsonouttest.ListGaps(roots, nil, nil) {
		t.Error(gap)
	}
}
