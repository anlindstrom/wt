package wtsync

import (
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/anlindstrom/wt/internal/gittest"
)

// stackLine is gittest's StackLine declaring yaml on trunk: a template, and
// a copy of it for the test.
func stackLine(t *testing.T, yaml string) *gittest.StackLine {
	t.Helper()
	s, _, move := gittest.Template(t, "wtsync stackLine "+yaml, 1, func(dirs []string) *gittest.StackLine {
		dir := gittest.NewRepo(t, dirs[0], "repo")
		gitIn(t, dir, "config", "core.hooksPath", filepath.Join(dir, ".git", "hooks"))
		return gittest.BuildStackLine(t, dir, dirs[0], yaml)
	})
	return s.CopyAt(t, move)
}

func TestReadLineFindsTheLayerBranchesBottomFirst(t *testing.T) {
	t.Parallel()
	s := stackLine(t, "")
	gitIn(t, s.Dir, "branch", "backup/s3", s.Tips["s3"])
	line, err := ReadLine(s.Dir, gittest.StackTmp, "origin/main", nil, []string{"backup/*"})
	if err != nil {
		t.Fatal(err)
	}
	if line.Base != s.Base || line.Head != s.Tips[gittest.StackTmp] || len(line.Commits) != 12 {
		t.Fatalf("line %+v", line)
	}
	var got []string
	for _, l := range line.Layers {
		got = append(got, l.Branch+"="+strconv.Itoa(l.Count)+" "+l.Subject)
	}
	want := []string{"s1=2 feat(s1): a2.txt", "s2=5 feat(s2): b3.txt", "s3=7 chore(s3): bump to 1.0.1",
		"s4=9 feat(s4): d2.txt", "s5=12 feat(s5): e3.txt"}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("layers:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if len(line.Skipped) != 1 || line.Skipped[0].Branch != "backup/s3" {
		t.Fatalf("skipped %+v", line.Skipped)
	}
}

func TestReadLineTakesOnlyTheNamedLayers(t *testing.T) {
	t.Parallel()
	s := stackLine(t, "")
	gitIn(t, s.Dir, "branch", "backup/s3", s.Tips["s3"])
	line, err := ReadLine(s.Dir, gittest.StackTmp, "origin/main", []string{"s4", "backup/s3"}, []string{"backup/*"})
	if err != nil {
		t.Fatal(err)
	}
	if len(line.Layers) != 2 || line.Layers[0].Branch != "backup/s3" || line.Layers[1].Branch != "s4" || !line.Layers[0].Named {
		t.Fatalf("layers %+v", line.Layers)
	}
	gitIn(t, s.Dir, "branch", "elsewhere", s.Base)
	if _, err := ReadLine(s.Dir, gittest.StackTmp, "origin/main", []string{"elsewhere"}, nil); err == nil ||
		!strings.Contains(err.Error(), "elsewhere") || !strings.Contains(err.Error(), "not on the line") {
		t.Fatalf("err %v, want a named branch off the line refused", err)
	}
}

func TestReadLineTakesTheTopNamedAsALayer(t *testing.T) {
	t.Parallel()
	s := stackLine(t, "")
	gitIn(t, s.Dir, "branch", "scratch", s.Tips["s4"])
	line, err := ReadLine(s.Dir, gittest.StackTmp, "origin/main", []string{"s4", gittest.StackTmp}, nil)
	if err != nil {
		t.Fatalf("err %v, want the top accepted among the named layers", err)
	}
	if len(line.Layers) != 1 || line.Layers[0].Branch != "s4" {
		t.Fatalf("layers %+v, want only s4: the top is the line's own branch, and scratch is not named", line.Layers)
	}
}

func TestReadLineRefusesAMergeCommitOnTheLine(t *testing.T) {
	t.Parallel()
	s := stackLine(t, "")
	tmp := s.Paths[gittest.StackTmp]
	gitIn(t, s.Dir, "branch", "side", s.Tips["s1"])
	gitIn(t, s.Dir, "worktree", "add", "-q", s.Dir+"-side", "side")
	gittest.WriteFile(t, filepath.Join(s.Dir+"-side", "side.txt"), "side\n")
	gitIn(t, s.Dir+"-side", "add", "-A")
	gitIn(t, s.Dir+"-side", "commit", "-q", "-m", "side")
	gitIn(t, tmp, "merge", "-q", "--no-edit", "side")
	_, err := ReadLine(s.Dir, gittest.StackTmp, "origin/main", nil, nil)
	if err == nil || !strings.Contains(err.Error(), "merge commit") {
		t.Fatalf("err %v, want the merge refused", err)
	}
}

// A layer whose tip is a fixup! is a layer like any other: a fold ends it at
// the rewrite of its last commit that stands on its own.
func TestReadLineTakesALayerWhoseTipIsAFixup(t *testing.T) {
	t.Parallel()
	s := stackLine(t, "")
	tmp := s.Paths[gittest.StackTmp]
	gittest.WriteFile(t, filepath.Join(tmp, "a1.txt"), "fixed\n")
	gitIn(t, tmp, "commit", "-q", "-am", "fixup! feat(s1): a1.txt")
	gitIn(t, s.Dir, "branch", "s6", gittest.StackTmp)
	line, err := ReadLine(s.Dir, gittest.StackTmp, "origin/main", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	top := line.Layers[len(line.Layers)-1]
	if top.Branch != "s6" || top.Subject != "fixup! feat(s1): a1.txt" {
		t.Errorf("top layer %+v, want s6 on its fixup", top)
	}
}
