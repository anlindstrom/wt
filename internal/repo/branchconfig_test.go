package repo

import (
	"slices"
	"testing"
)

// The capture is the local file's section of exactly that branch, every
// value in order, and a name with regular expression characters in it
// matches only itself.
func TestBranchConfigIsExactlyThatSection(t *testing.T) {
	t.Parallel()
	_, main := fixture(t)
	r, _ := Discover(main)
	run(t, main, "config", "branch.a.b.merge", "refs/heads/x")
	run(t, main, "config", "--add", "branch.a.b.note", "one")
	run(t, main, "config", "--add", "branch.a.b.note", "two")
	run(t, main, "config", "branch.aXb.merge", "refs/heads/other")
	run(t, main, "config", "branch.a.b.c.merge", "refs/heads/other")
	got, err := r.BranchConfig("a.b")
	if err != nil {
		t.Fatal(err)
	}
	want := []ConfigEntry{{"branch.a.b.merge", "refs/heads/x"}, {"branch.a.b.note", "one"}, {"branch.a.b.note", "two"}}
	if len(got) != len(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("got %v, want %v", got, want)
		}
	}
	none, err := r.BranchConfig("nothing")
	if err != nil || len(none) != 0 {
		t.Errorf("a branch with no section: %v %v", none, err)
	}
}

// compareConfig decides which of a deleted branch's recorded config entries
// a restore adds back: each one counted as often as it was recorded, and a
// key holding a value the record does not have was set since, so it is left
// alone.
func TestCompareConfig(t *testing.T) {
	t.Parallel()
	remote, merge := ConfigEntry{"remote", "origin"}, ConfigEntry{"merge", "refs/heads/a"}
	mergeB, rebase := ConfigEntry{"merge", "refs/heads/b"}, ConfigEntry{"rebase", "true"}
	for _, c := range []struct {
		name     string
		recorded []ConfigEntry
		now      []ConfigEntry
		missing  []ConfigEntry
		setSince bool
	}{
		{"nothing there", []ConfigEntry{remote, merge}, nil, []ConfigEntry{remote, merge}, false},
		{"some there", []ConfigEntry{remote, merge}, []ConfigEntry{remote}, []ConfigEntry{merge}, false},
		{"all there", []ConfigEntry{remote, merge}, []ConfigEntry{merge, remote}, nil, false},
		{"a value set since", []ConfigEntry{remote, merge}, []ConfigEntry{mergeB}, []ConfigEntry{remote}, true},
		{"a multi-valued key in part", []ConfigEntry{merge, mergeB}, []ConfigEntry{mergeB}, []ConfigEntry{merge}, false},
		{"a value recorded twice, there once", []ConfigEntry{merge, merge}, []ConfigEntry{merge}, []ConfigEntry{merge}, false},
		{"a key the record never had", []ConfigEntry{remote}, []ConfigEntry{remote, rebase}, nil, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			missing, setSince := compareConfig(c.recorded, c.now)
			if !slices.Equal(missing, c.missing) || setSince != c.setSince {
				t.Errorf("missing %v, set since %v, want %v, %v", missing, setSince, c.missing, c.setSince)
			}
		})
	}
}
