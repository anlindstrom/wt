package wtsync

import "testing"

// A pick to check gets a break after it, after its edit when it is also
// marked, and none when it is dropped; the plain list is without them again.
func TestTodoPlanPutsABreakAfterEachPickToCheck(t *testing.T) {
	t.Parallel()
	list := "pick aaa1111 one\npick bbb2222 two\npick ccc3333 three\n"
	got, _ := editList(todoPlan{calls: checkCalls{commits: []string{fullA, fullB, fullC}}, liftPlan: liftPlan{marks: []string{fullC}, drops: []string{fullB}}}, list)
	want := "pick aaa1111 one\nbreak\nbreak\nedit ccc3333 three\nbreak\n"
	if got != want {
		t.Errorf("list:\n%s\nwant:\n%s", got, want)
	}
	if got := plainList(got, ""); got != "pick aaa1111 one\npick ccc3333 three\n" {
		t.Errorf("plain list:\n%s", got)
	}
}

// The list is one git would write, its ids abbreviated. A marked pick gets a
// break and becomes an edit, a dropped pick goes, every other command is left,
// and the plain list undoes exactly the marks.
func TestTodoPlanMarksAndDropsTheGivenPicks(t *testing.T) {
	t.Parallel()
	list := "pick aaa1111 one\npick bbb2222 two\npick ccc3333 three\n# a comment\n\nexec true\n"
	got, _ := editList(todoPlan{liftPlan: liftPlan{marks: []string{fullA, fullC}, drops: []string{fullB}}}, list)
	want := "break\nedit aaa1111 one\nbreak\nedit ccc3333 three\nexec true\n"
	if got != want {
		t.Errorf("marked list:\n%s\nwant:\n%s", got, want)
	}
	if got := plainList(got, ""); got != "pick aaa1111 one\npick ccc3333 three\nexec true\n" {
		t.Errorf("plain list:\n%s", got)
	}
	// A pick with no subject after its id, and an id that is a prefix of
	// another's full id but of a commit not in the list.
	if got, _ := editList(todoPlan{liftPlan: liftPlan{marks: []string{fullA}}}, "pick aaa1111\npick aaa2222 other\n"); got != "break\nedit aaa1111\npick aaa2222 other\n" {
		t.Errorf("bare and near ids:\n%s", got)
	}
}
