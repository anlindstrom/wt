package testkit

import (
	"bytes"
	"encoding/json"
	"os"
	"testing"

	"github.com/anlindstrom/wt/internal/gittest"
)

// OlderRecord rewrites the sync record at path as a wt from before formats
// and fields were kept wrote it. The fields go at any depth, and each must be
// there to take out.
func OlderRecord(t *testing.T, path string, fields ...string) {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var rec any
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber() // a float would round an epoch
	if err := dec.Decode(&rec); err != nil {
		t.Fatal(err)
	}
	for _, f := range append([]string{"format"}, fields...) {
		if !dropField(rec, f) {
			t.Fatalf("%s holds no %q to take out:\n%s", path, f, b)
		}
	}
	if b, err = json.Marshal(rec); err != nil {
		t.Fatal(err)
	}
	gittest.WriteFile(t, path, string(b))
}

// dropField deletes field from every object in v, and reports whether any
// had it.
func dropField(v any, field string) bool {
	found := false
	switch v := v.(type) {
	case map[string]any:
		_, found = v[field]
		delete(v, field)
		for _, x := range v {
			found = dropField(x, field) || found
		}
	case []any:
		for _, x := range v {
			found = dropField(x, field) || found
		}
	}
	return found
}
