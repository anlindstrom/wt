package wtsync

import "testing"

const (
	fullA = "aaa1111111111111111111111111111111111111"
	fullB = "bbb2222222222222222222222222222222222222"
	fullC = "ccc3333333333333333333333333333333333333"
	fullD = "ddd4444444444444444444444444444444444444"
	fullE = "eee5555555555555555555555555555555555555"
)

// Each layer's marker goes after the last line of the layers up to it, a
// layer none of whose commits is in the list gets its marker beside the one
// below it, and the line's own commits above every layer come after them all.
func TestTodoPlanPutsALayerMarkerAfterEachLayersLastPick(t *testing.T) {
	t.Parallel()
	// Layers: 1 = A B, 2 = C (left out by git), 3 = D, then E above them all.
	list := "pick aaa1111 one\npick bbb2222 two\npick ddd4444 four\npick eee5555 five\n# Rebase\n"
	got, _ := editList(todoPlan{stack: stackMarks{prefix: "refs/wt-stack-map/7/", top: 3,
		layerOf: map[string]int{fullA: 1, fullB: 1, fullC: 2, fullD: 3, fullE: 4}}}, list)
	want := "pick aaa1111 one\npick bbb2222 two\n" +
		"update-ref refs/wt-stack-map/7/1\nupdate-ref refs/wt-stack-map/7/2\n" +
		"pick ddd4444 four\nupdate-ref refs/wt-stack-map/7/3\npick eee5555 five\n"
	if got != want {
		t.Errorf("list:\n%s\nwant:\n%s", got, want)
	}
	// The plain list a person continues keeps the markers.
	if again := plainList(got, ""); again != got {
		t.Errorf("plain list:\n%s", again)
	}
}

// In a fold, a check stop and a marker go after the group's last fixup, so
// the check sees the folded commit and the layer carries the fix.
func TestTodoPlanPutsTheCheckAndTheMarkerAfterAFoldGroup(t *testing.T) {
	t.Parallel()
	list := "pick aaa1111 one\nfixup eee5555 fixup! one\npick bbb2222 two\n"
	got, _ := editList(todoPlan{calls: checkCalls{commits: []string{fullA}}, stack: stackMarks{prefix: "refs/m/", top: 2,
		layerOf: map[string]int{fullA: 1, fullB: 2, fullE: 3}}}, list)
	want := "pick aaa1111 one\nfixup eee5555 fixup! one\nbreak\nupdate-ref refs/m/1\npick bbb2222 two\nupdate-ref refs/m/2\n"
	if got != want {
		t.Errorf("list:\n%s\nwant:\n%s", got, want)
	}
}

// A lift's break before a marked pick comes after the markers of the
// layers below it: it belongs to the pick, not to the layer before.
func TestTodoPlanPutsALiftsBreakAfterTheMarkersBelowIt(t *testing.T) {
	t.Parallel()
	list := "pick aaa1111 one\npick bbb2222 two\n"
	got, _ := editList(todoPlan{liftPlan: liftPlan{marks: []string{fullB}}, stack: stackMarks{prefix: "refs/m/", top: 2,
		layerOf: map[string]int{fullA: 1, fullB: 2}}}, list)
	want := "pick aaa1111 one\nupdate-ref refs/m/1\nbreak\nedit bbb2222 two\nupdate-ref refs/m/2\n"
	if got != want {
		t.Errorf("list:\n%s\nwant:\n%s", got, want)
	}
}

// On a resume the list already carries the layer markers: a check break
// still goes straight after its group, before a marker.
func TestTodoPlanClosesACheckBeforeAMarkerAlreadyInTheList(t *testing.T) {
	t.Parallel()
	list := "pick aaa1111 one\nupdate-ref refs/m/1\npick bbb2222 two\n"
	got, _ := editList(todoPlan{calls: checkCalls{commits: []string{fullA}}}, list)
	want := "pick aaa1111 one\nbreak\nupdate-ref refs/m/1\npick bbb2222 two\n"
	if got != want {
		t.Errorf("list:\n%s\nwant:\n%s", got, want)
	}
}

// A fold group is checked when any of its commits is to be checked: a
// fixup's paths count as well as its target's.
func TestTodoPlanChecksAGroupWhoseFixupIsToBeChecked(t *testing.T) {
	t.Parallel()
	list := "pick aaa1111 one\nfixup eee5555 fixup! one\npick bbb2222 two\n"
	got, _ := editList(todoPlan{calls: checkCalls{commits: []string{fullE}}}, list)
	want := "pick aaa1111 one\nfixup eee5555 fixup! one\nbreak\npick bbb2222 two\n"
	if got != want {
		t.Errorf("list:\n%s\nwant:\n%s", got, want)
	}
}

// With an edit, the pick of that commit becomes an edit, its check break
// follows it, and with final the list ends in a break; the plain list a
// person continues keeps that one edit and drops every other mark.
func TestTodoPlanStopsAtTheEditAndThePlainListKeepsIt(t *testing.T) {
	t.Parallel()
	list := "pick aaa1111 one\npick bbb2222 two\npick ccc3333 three\n# Rebase\n"
	got, _ := editList(todoPlan{calls: checkCalls{commits: []string{fullB}}, edit: fullB, final: true, liftPlan: liftPlan{marks: []string{fullC}}}, list)
	want := "pick aaa1111 one\nedit bbb2222 two\nbreak\nbreak\nedit ccc3333 three\nbreak\n"
	if got != want {
		t.Errorf("list:\n%s\nwant:\n%s", got, want)
	}
	if plain := plainList(got, fullB); plain != "pick aaa1111 one\nedit bbb2222 two\npick ccc3333 three\n" {
		t.Errorf("plain list:\n%s", plain)
	}
	// Resumed, a list whose edit was kept gets its check break back.
	if again, _ := editList(todoPlan{calls: checkCalls{commits: []string{fullB}}, edit: fullB, final: true}, "edit bbb2222 two\npick ccc3333 three\n"); again != "edit bbb2222 two\nbreak\npick ccc3333 three\nbreak\n" {
		t.Errorf("resumed list:\n%s", again)
	}
}
