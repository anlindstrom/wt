package gittest

import (
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// MoveLine is a stack held on one line with a move! commit at its top: part
// of a feature commit belongs two layers down.
//
//	l1  feat(l1): desk (desk/desk.go): the target
//	l2  feat(l2): other (other.txt); with between, it also changes line 3 of
//	    desk/refuse.go, the context of the part
//	l3  feat(l3): feature (feature.txt, and line 2 of desk/refuse.go): the source
//	tmp/move  l3 plus "move! feat(l1): desk", moving desk/refuse.go from the source
//
// desk/refuse.go is on the base. Trunk has only the declaration after the
// base; origin is the repository itself, and tmp/move has a worktree.
type MoveLine struct {
	Dir    string
	Base   string
	Layers []string          // bottom first
	Tips   map[string]string // each layer's tip, and tmp/move's
	Path   string            // tmp/move's worktree
}

// The branch MoveLine's top is on, and the subjects of its commits.
const (
	MoveTmp     = "tmp/move"
	MoveTarget  = "feat(l1): desk"
	MoveBetween = "feat(l2): other"
	MoveSource  = "feat(l3): feature"
	MovePath    = "desk/refuse.go"
)

// CopyAt is the line for a test whose directories are a copy of the ones s
// was built in, as a Template's are.
func (s *MoveLine) CopyAt(move Move) *MoveLine {
	return &MoveLine{Dir: move(s.Dir), Base: s.Base, Layers: slices.Clone(s.Layers), Tips: maps.Clone(s.Tips),
		Path: move(s.Path)}
}

// MoveBody is the body of a move! commit that moves paths from source.
func MoveBody(source string, paths ...string) string {
	body := "Move-From: " + source + "\n"
	for _, p := range paths {
		body += "Move-Path: " + p + "\n"
	}
	return body
}

// MoveLinesBody is the body of a move! commit that moves the line ranges,
// each "<path>:<from>-<to>", from source.
func MoveLinesBody(source string, ranges ...string) string {
	body := "Move-From: " + source + "\n"
	for _, r := range ranges {
		body += "Move-Lines: " + r + "\n"
	}
	return body
}

// refuseGo is desk/refuse.go with line n changed to with, for each pair.
func refuseGo(changes map[int]string) string {
	var b strings.Builder
	for n := 1; n <= 10; n++ {
		if c, ok := changes[n]; ok {
			b.WriteString(c + "\n")
			continue
		}
		fmt.Fprintf(&b, "line %d\n", n)
	}
	return b.String()
}

// MoveShape is what NewMoveLineShaped adds to the plain MoveLine.
type MoveShape struct {
	// Between makes l2 change line 3 of desk/refuse.go, the part's context.
	Between bool
	// Move puts the move! commit at the top.
	Move bool
	// Interior puts "feat(l3): after" (after.txt) above the source in l3,
	// so the source is not its layer's tip.
	Interior bool
	// TargetFixup puts "fixup! feat(l1): desk" in l2, below the source,
	// changing line 3 of desk/refuse.go: context the part needs that the
	// target has only once its fixup is folded in.
	TargetFixup bool
	// SourceFixup puts "fixup! feat(l3): feature" at the top, below the
	// move! commit, changing line 9 of desk/refuse.go, far from the part.
	SourceFixup bool
	// Below puts a layer l0 under l1, "feat(l0): base" (base.txt), and
	// "fixup! feat(l0): base" at the top, below the move! commit, changing
	// line 9 of desk/refuse.go: a fold target below the move's.
	Below bool
	// LiftAtSource gives the base a version file, v.txt, that the source
	// bumps, and puts "fixup! feat(l1): desk" at the top, below the move!
	// commit, adding a second version line at its end: the fold's side of
	// v.txt then has more owned lines than the source's, and an owned-line
	// lift refuses at the source's own stop.
	LiftAtSource bool
	// TwoHunks makes the source change line 10 of desk/refuse.go too, a hunk
	// of its own beside line 2's.
	TwoHunks bool
	// Lines, with Move, makes the move! commit move these ranges
	// ("<path>:<from>-<to>") in place of MovePath whole.
	Lines []string
}

// NewMoveLine builds a MoveLine in dir, a repository on main with at least
// one commit. yaml is committed on trunk after the base; between makes l2
// change the context of the part. With move false the line has no move!
// commit, for a test that writes its own.
func NewMoveLine(t testing.TB, dir, wtDir, yaml string, between, move bool) *MoveLine {
	t.Helper()
	return NewMoveLineShaped(t, dir, wtDir, yaml, MoveShape{Between: between, Move: move})
}

// The subjects the shapes add.
const (
	MoveAfter = "feat(l3): after"
	MoveBelow = "feat(l0): base"
)

// NewMoveLineShaped is NewMoveLine with the shape's additions.
func NewMoveLineShaped(t testing.TB, dir, wtDir, yaml string, shape MoveShape) *MoveLine {
	t.Helper()
	s := &MoveLine{Dir: dir, Layers: []string{"l1", "l2", "l3"}, Tips: map[string]string{}}
	if shape.Below {
		s.Layers = append([]string{"l0"}, s.Layers...)
	}
	write := func(rel, content string) { WriteFile(t, filepath.Join(dir, rel), content) }
	commit := func(msg ...string) {
		Git(t, dir, "add", "-A")
		args := []string{"commit", "-q", "--no-verify", "--allow-empty"}
		for _, m := range msg {
			args = append(args, "-m", m)
		}
		Git(t, dir, args...)
	}
	lines := map[int]string{}
	refuse := func(n int, with string) {
		lines[n] = with
		write(MovePath, refuseGo(lines))
	}
	write(MovePath, refuseGo(nil))
	notes := strings.Repeat("notes\n", 6)
	if shape.LiftAtSource {
		write("v.txt", "1.0.0\n"+notes)
	}
	commit("base")
	s.Base = Git(t, dir, "rev-parse", "HEAD")
	Git(t, dir, "checkout", "-q", "-b", MoveTmp)
	branch := func(name string) {
		s.Tips[name] = Git(t, dir, "rev-parse", "HEAD")
		Git(t, dir, "branch", name)
	}
	if shape.Below {
		write("base.txt", "base\n")
		commit(MoveBelow)
		branch("l0")
	}
	write("desk/desk.go", "package desk\n")
	commit(MoveTarget)
	branch("l1")
	write("other.txt", "other\n")
	if shape.Between {
		refuse(3, "line 3, from l2")
	}
	commit(MoveBetween)
	if shape.TargetFixup {
		refuse(3, "line 3, fixed for the desk")
		commit("fixup! " + MoveTarget)
	}
	branch("l2")
	write("feature.txt", "feature\n")
	refuse(2, "line 2, refused at the desk")
	if shape.TwoHunks {
		refuse(10, "line 10, refused at the desk too")
	}
	if shape.LiftAtSource {
		write("v.txt", "1.0.1\n"+notes)
	}
	commit(MoveSource)
	if shape.Interior {
		write("after.txt", "after\n")
		commit(MoveAfter)
	}
	branch("l3")
	if shape.SourceFixup {
		refuse(9, "line 9, tidied")
		commit("fixup! " + MoveSource)
	}
	if shape.Below {
		refuse(9, "line 9, from below")
		commit("fixup! " + MoveBelow)
	}
	if shape.LiftAtSource {
		write("v.txt", "1.0.1\n"+notes+"2.0.0\n")
		commit("fixup! " + MoveTarget)
	}
	if shape.Move {
		body := MoveBody(MoveSource, MovePath)
		if len(shape.Lines) > 0 {
			body = MoveLinesBody(MoveSource, shape.Lines...)
		}
		commit("move! "+MoveTarget, body)
	}
	s.Tips[MoveTmp] = Git(t, dir, "rev-parse", "HEAD")
	Git(t, dir, "checkout", "-q", "main")
	if yaml != "" {
		write(".wt-sync.yaml", yaml)
		commit("chore: declare")
	}
	Git(t, dir, "remote", "add", "origin", dir)
	Git(t, dir, "fetch", "-q", "origin")
	s.Path = filepath.Join(wtDir, strings.ReplaceAll(MoveTmp, "/", "_"))
	Git(t, dir, "worktree", "add", "-q", s.Path, MoveTmp)
	return s
}
