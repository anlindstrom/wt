package jsonout

import (
	"bytes"
	"testing"
)

func written(t *testing.T, v any) string {
	t.Helper()
	var out bytes.Buffer
	if err := WriteJSON(&out, v); err != nil {
		t.Fatal(err)
	}
	return out.String()
}

func TestANilListPrintsAnEmptyArray(t *testing.T) {
	type result struct {
		Rows List[string] `json:"rows"`
	}
	if got, want := written(t, result{}), "{\n  \"rows\": []\n}\n"; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestAFilledListPrintsWhatItsSlicePrints(t *testing.T) {
	type row struct {
		Subject string   `json:"subject"`
		Paths   []string `json:"paths"`
	}
	rows := []row{{Subject: "a <b> &  ", Paths: []string{"x", "y"}}, {}}
	list := written(t, struct {
		Rows List[row] `json:"rows"`
	}{rows})
	slice := written(t, struct {
		Rows []row `json:"rows"`
	}{rows})
	if list != slice {
		t.Fatalf("a List prints\n%s\nits slice\n%s", list, slice)
	}
}
