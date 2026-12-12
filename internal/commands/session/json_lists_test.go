package session

import (
	"testing"

	"github.com/anlindstrom/wt/internal/jsonout/jsonouttest"
)

func TestEveryJSONListPrintsAnArrayUnlessItsSchemaAllowsNull(t *testing.T) {
	roots := []any{List{}, Send{}, Stop{}}
	for _, gap := range jsonouttest.ListGaps(roots, nil, nil) {
		t.Error(gap)
	}
}
