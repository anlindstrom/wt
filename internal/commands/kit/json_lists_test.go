package kit

import (
	"testing"

	"github.com/anlindstrom/wt/internal/jsonout/jsonouttest"
)

func TestEveryJSONListPrintsAnArrayUnlessItsSchemaAllowsNull(t *testing.T) {
	roots := []any{doctorDocument{}}
	nullable := map[string]string{
		"kit.doctorDocument.Repos": "doctor.v1.json#/properties/repos",
	}
	for _, gap := range jsonouttest.ListGaps(roots, nullable, nil) {
		t.Error(gap)
	}
}
