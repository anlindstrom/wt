package jsonouttest

import (
	"strings"
	"testing"

	"github.com/anlindstrom/wt/internal/jsonout"
)

func TestListGapsNamesEachFieldThatMayNotPrintAnArray(t *testing.T) {
	type base struct {
		Inherited []string `json:"inherited"`
	}
	type row struct {
		Plain  []string             `json:"plain"`
		Always jsonout.List[string] `json:"always"`
	}
	type result struct {
		base
		Rows     jsonout.List[*row]   `json:"rows"`
		Later    []string             `json:"later"`
		Dropped  jsonout.List[string] `json:"dropped,omitempty"`
		Optional []string             `json:"optional,omitempty"`
		Hidden   []string             `json:"-"`
		internal []string
	}
	_ = result{}.internal
	wantGaps(t, ListGaps([]any{result{}},
		map[string]string{"jsonouttest.row.Always": "doctor.v1.json#/properties/repos"},
		[]string{"jsonouttest.result.Later", "jsonouttest.result.Gone"}),
		"jsonouttest.base.Inherited is a plain slice: make it a jsonout.List, or list it as nullable",
		"jsonouttest.result.Dropped is a List its tag omits when empty",
		"jsonouttest.result.Gone is listed as not yet converted, but is no plain slice",
		"jsonouttest.row.Always is listed as nullable, but is no plain slice",
		"jsonouttest.row.Plain is a plain slice: make it a jsonout.List, or list it as nullable")
}

func TestListGapsHoldsANullableFieldToItsSchema(t *testing.T) {
	type result struct {
		Repos       []string `json:"repos"`
		Checks      []string `json:"checks"`
		FixCommand  []string `json:"fixCommand"`
		PushCommand []string `json:"pushCommand"`
		UndoCommand []string `json:"undoCommand"`
	}
	wantGaps(t, ListGaps([]any{result{}}, map[string]string{
		"jsonouttest.result.Repos":       "doctor.v1.json#/properties/repos",
		"jsonouttest.result.Checks":      "doctor.v1.json#/properties/checks",
		"jsonouttest.result.FixCommand":  "doctor.v1.json#/properties/repos",
		"jsonouttest.result.PushCommand": "gone.v1.json#/properties/pushCommand",
		"jsonouttest.result.UndoCommand": "sync-run.v2.json#/$defs/participant/properties/undoCommand",
	}, nil),
		"jsonouttest.result.Checks is listed as nullable: doctor.v1.json#/properties/checks does not allow null",
		`jsonouttest.result.FixCommand is listed as nullable: doctor.v1.json#/properties/repos is not its property "fixCommand"`,
		"jsonouttest.result.PushCommand is listed as nullable: no current schema gone.v1.json")
}

func wantGaps(t *testing.T, got []string, want ...string) {
	t.Helper()
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("gaps:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}
