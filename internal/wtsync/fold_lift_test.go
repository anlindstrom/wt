package wtsync

import (
	"bytes"
	"testing"
)

// A version lift has git list the commits the target carries. A carried commit
// the run leaves out takes its folds with it: none lands on the pick before.
func TestALiftDropsACarriedTargetTogetherWithItsFold(t *testing.T) {
	t.Parallel()
	dir, _, sha := foldPreviewLine(t, [][]string{{"base", "base.txt", "base\n"}})
	gitIn(t, dir, "checkout", "-q", "-b", "line")
	commitLine(t, dir, "feat: p", "p.txt", "p\n")
	carried := []string{
		commitLine(t, dir, "feat: t", "t.txt", "one\n"),
		commitLine(t, dir, "fixup! feat: t", "t.txt", "two\n"),
		commitLine(t, dir, "feat: v", "v.txt", "1\n"),
	}
	// Trunk takes them after a commit of its own, so none is an ancestor, and
	// changes the file again.
	gitIn(t, dir, "checkout", "-q", "main")
	commitLine(t, dir, "trunk: z", "z.txt", "z\n")
	gitIn(t, dir, append([]string{"cherry-pick"}, carried...)...)
	commitLine(t, dir, "trunk: three", "t.txt", "three\n")
	gitIn(t, dir, "checkout", "-q", "line")
	cfg, err := Parse([]byte("conflicts:\n  - paths: [v.txt]\n    strategy: owned-line\n    line: '^\\d'\n    rule: max-plus-patch\n"))
	if err != nil {
		t.Fatal(err)
	}
	line, err := ReadLine(dir, "line", sha["base"], nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	pairs, err := FoldPairs(dir, line.Commits)
	if err != nil {
		t.Fatal(err)
	}
	req := Request{Path: dir, Branch: "line", Trunk: "main", Onto: "main", Epoch: 41,
		Stack: &StackRequest{Line: line, Autosquash: true, Folds: TargetsOf(pairs)}}
	var log bytes.Buffer
	res, err := Rebase(dir, cfg, req, &log)
	if err != nil || res.Left != nil {
		t.Fatalf("err %v left %+v\n%s", err, res.Left, log.String())
	}
	if got := gitIn(t, dir, "log", "--format=%s", "main..HEAD"); got != "feat: p" {
		t.Errorf("the line above trunk is %q", got)
	}
	if got := gitIn(t, dir, "show", "--format=", "--name-only", "HEAD"); got != "p.txt" {
		t.Errorf("feat: p changes %q", got)
	}
}
