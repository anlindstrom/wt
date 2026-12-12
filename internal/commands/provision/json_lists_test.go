package provision

import (
	"testing"

	"github.com/anlindstrom/wt/internal/jsonout/jsonouttest"
)

func TestEveryJSONListPrintsAnArrayUnlessItsSchemaAllowsNull(t *testing.T) {
	roots := []any{NewPlan{}, NewResult{}, CheckoutPlan{}, CheckoutResult{}, configResult{}}
	for _, gap := range jsonouttest.ListGaps(roots, nil, nil) {
		t.Error(gap)
	}
}
