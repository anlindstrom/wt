package wtsync

import (
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/anlindstrom/wt/internal/git"
	"github.com/anlindstrom/wt/internal/gittest"
	"github.com/anlindstrom/wt/internal/repo"
)

// madeCommit is one commit of an imported history: its parents, by their
// place in the history, and its date.
type madeCommit struct {
	parents []int
	date    int
}

// imported is a repository holding history, main at trunk and a branch at each
// of at, and the ids of the commits.
func imported(t *testing.T, history []madeCommit, trunk int, at map[string]int) (string, []string) {
	t.Helper()
	dir := t.TempDir()
	gitIn(t, dir, "init", "-q", "-b", "main")
	// The hint would land in what gitIn returns.
	gitIn(t, dir, "config", "advice.graftFileDeprecated", "false")
	var in strings.Builder
	for i, c := range history {
		// Reset first, or a commit with no from takes the ref's tip.
		fmt.Fprintf(&in, "reset refs/tmp/c\ncommit refs/tmp/c\nmark :%d\ncommitter a <a@example.com> %d +0000\n", i+1, c.date)
		msg := fmt.Sprintf("c%d", i)
		fmt.Fprintf(&in, "data %d\n%s\n", len(msg), msg)
		for n, p := range c.parents {
			word := "merge"
			if n == 0 {
				word = "from"
			}
			fmt.Fprintf(&in, "%s :%d\n", word, p+1)
		}
		in.WriteString("\n")
	}
	fmt.Fprintf(&in, "reset refs/heads/main\nfrom :%d\n\n", trunk+1)
	for name, i := range at {
		fmt.Fprintf(&in, "reset refs/heads/%s\nfrom :%d\n\n", name, i+1)
	}
	marks := filepath.Join(t.TempDir(), "marks")
	if _, err := git.Exec(git.Opts{Dir: dir, Stdin: strings.NewReader(in.String())},
		"fast-import", "--quiet", "--date-format=raw", "--export-marks="+marks); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(marks)
	if err != nil {
		t.Fatal(err)
	}
	ids := make([]string, len(history))
	for line := range strings.Lines(string(data)) {
		var mark int
		var id string
		if _, err := fmt.Sscanf(line, ":%d %s", &mark, &id); err != nil {
			t.Fatal(err)
		}
		ids[mark-1] = id
	}
	return dir, ids
}

// below asks the one question branchAncestry and tipAncestry replace.
func below(t *testing.T, dir, a, b string) bool {
	t.Helper()
	yes, err := isAncestor(dir, a, b)
	if err != nil {
		t.Fatal(err)
	}
	return yes
}

// sameAsPairwise checks the ancestry wt reads against git's answer for every
// pair, one merge-base at a time.
func sameAsPairwise(t *testing.T, dir, trunk string, branches []string) {
	t.Helper()
	tips, got, err := branchAncestry(dir, trunk, branches)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{}
	for _, b := range branches {
		tip := gitIn(t, dir, "rev-parse", "refs/heads/"+b)
		if !below(t, dir, tip, trunk) {
			want[b] = tip
		}
	}
	if !reflect.DeepEqual(tips, want) {
		t.Fatalf("branches off trunk:\n got %v\nwant %v", tips, want)
	}
	for a, at := range want {
		for b, bt := range want {
			if w := at != bt && below(t, dir, at, bt); got[bt][at] != w {
				t.Errorf("%s below %s: got %v, merge-base says %v", a, b, got[bt][at], w)
			}
		}
	}
}

// sameAsPairwiseAbove is sameAsPairwise for the branches that contain one
// commit, as a line's side branches do: its parents are what is excluded.
func sameAsPairwiseAbove(t *testing.T, dir, commit string) {
	t.Helper()
	tips := strings.Fields(gitIn(t, dir, "for-each-ref", "--contains", commit, "--format=%(objectname)", "refs/heads/"))
	got, err := tipAncestry(dir, commit+"^@", tips)
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range tips {
		for _, b := range tips {
			if w := a != b && below(t, dir, a, b); got[b][a] != w {
				t.Errorf("above %s, %s below %s: got %v, merge-base says %v", commit, a, b, got[b][a], w)
			}
		}
	}
}

// Histories with merges, several roots, twins and dates in any order, plain
// and under each way git has of changing what a commit's parents are.
func TestAncestryIsWhatMergeBaseSaysPairByPair(t *testing.T) {
	t.Parallel()
	const commits, branches = 30, 9
	for _, kind := range []string{"plain", "commit-graph", "grafts", "replace", "shallow"} {
		for seed := range uint64(4) {
			t.Run(fmt.Sprintf("%s/%d", kind, seed), func(t *testing.T) {
				t.Parallel()
				rnd := rand.New(rand.NewPCG(seed, uint64(len(kind)))) //nolint:gosec // the same histories on every run
				history := []madeCommit{{date: 1_000_000_000}}
				for i := 1; i < commits; i++ {
					c := madeCommit{date: 1_000_000_000 + rnd.IntN(100_000_000)}
					// Mostly near the end, so that the lines grow long.
					near := func() int { return max(0, i-1-rnd.IntN(6)) }
					switch n := rnd.IntN(20); {
					case n == 0: // a root
					case n < 5:
						c.parents = []int{near(), rnd.IntN(i)}
					default:
						c.parents = []int{near()}
					}
					history = append(history, c)
				}
				at := map[string]int{}
				var names []string
				for i := range branches {
					name := fmt.Sprintf("b%d", i)
					names = append(names, name)
					at[name] = commits/3 + rnd.IntN(commits*2/3)
				}
				at["b0"] = at["b1"] // twins
				dir, ids := imported(t, history, commits/4+rnd.IntN(commits/2), at)
				// Three commits past the first third, each given an older
				// one for a parent, so that no cycle comes of it.
				for _, n := range rnd.Perm(commits * 2 / 3)[:3] {
					c := commits/3 + n
					older := ids[rnd.IntN(commits/3)]
					switch kind {
					case "grafts":
						appendTo(t, filepath.Join(dir, ".git", "info", "grafts"), ids[c]+" "+older+"\n")
					case "replace":
						gitIn(t, dir, "replace", "-f", "--graft", ids[c], older)
					case "shallow":
						appendTo(t, filepath.Join(dir, ".git", "shallow"), ids[c]+"\n")
					}
				}
				if kind == "commit-graph" {
					gitIn(t, dir, "commit-graph", "write", "--reachable")
				}
				sameAsPairwise(t, dir, gitIn(t, dir, "rev-parse", "main"), names)
				sameAsPairwiseAbove(t, dir, ids[at["b1"]])
			})
		}
	}
}

func appendTo(t *testing.T, path, text string) {
	t.Helper()
	was, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	gittest.WriteFile(t, path, string(was)+text)
}

// skewed is trunk with old on it and new cut from old, dated so that rev-list
// lists old as a commit trunk does not have: it stops a few commits after what
// is left to walk is older than what it has.
func skewed(t *testing.T) (string, []repo.Worktree) {
	t.Helper()
	const late, early = 2_000_000_000, 1_000_000_000
	history := []madeCommit{{date: late}, {parents: []int{0}, date: late + 1}}
	const old = 1
	for i := 2; i < 30; i++ {
		history = append(history, madeCommit{parents: []int{i - 1}, date: early + i})
	}
	trunk := len(history) - 1
	history = append(history, madeCommit{parents: []int{old}, date: late + 2})
	dir, _ := imported(t, history, trunk, map[string]int{"old": old, "new": len(history) - 1})
	listed := gitIn(t, dir, "rev-list", "old", "^main")
	if !strings.Contains(listed, gitIn(t, dir, "rev-parse", "old")) {
		t.Fatalf("rev-list does not stop early here, so the test proves nothing:\n%s", listed)
	}
	return dir, []repo.Worktree{{Branch: "old"}, {Branch: "new"}}
}

func TestAncestryOnASkewedClockLeavesOutWhatTrunkHas(t *testing.T) {
	t.Parallel()
	dir, _ := skewed(t)
	sameAsPairwise(t, dir, "main", []string{"old", "new"})
}

// Not parallel: sets PATH for the whole test binary.
func TestParentsRunsNoMoreGitsForMoreBranches(t *testing.T) {
	stack := func(n int) []string {
		history := []madeCommit{{date: 1}}
		at := map[string]int{}
		for i := 1; i <= n; i++ {
			history = append(history, madeCommit{parents: []int{i - 1}, date: i + 1})
			at[fmt.Sprintf("b%02d", i)] = i
		}
		dir, _ := imported(t, history, 0, at)
		var wts []repo.Worktree
		for name := range at {
			wts = append(wts, repo.Worktree{Branch: name})
		}
		ran := gitLoggedIn(t, dir)
		parents, _, err := Parents(dir, "main", wts)
		if err != nil {
			t.Fatal(err)
		}
		if len(parents) != n-1 {
			t.Fatalf("parents of a stack of %d: %v", n, parents)
		}
		return ran()
	}
	few, many := stack(3), stack(12)
	if len(many) != len(few) || len(many) > 3 {
		t.Fatalf("gits for 3 branches: %d, for 12: %d:\n%s", len(few), len(many), strings.Join(many, "\n"))
	}
}

func TestParentsSaysWhichBranchIsNotThere(t *testing.T) {
	t.Parallel()
	dir, wts := stackRepo(t)
	_, _, err := Parents(dir, "main", slices.Concat(wts, []repo.Worktree{{Branch: "gone"}}))
	if err == nil || !strings.Contains(err.Error(), "there is no refs/heads/gone") {
		t.Fatalf("err %v", err)
	}
}

// merge-base says trunk has old both before it moves and, the clock being
// skewed, never that new is above it. A look that read the tips in one git and
// trunk's answer in another would pair old's first commit with the answer
// about its next, and stack new on it.
//
// Not parallel: sets PATH for the whole test binary.
func TestParentsInventsNothingWhileABranchMoves(t *testing.T) {
	for call := 1; call <= 3; call++ {
		t.Run(fmt.Sprintf("before git %d", call), func(t *testing.T) {
			dir, wts := skewed(t)
			next := gitIn(t, dir, "commit-tree", "-p", "old", "-m", "next", "old^{tree}")
			count := filepath.Join(t.TempDir(), "count")
			gittest.FakeGit(t, fmt.Sprintf(`case "$1" in for-each-ref|rev-list)
  n=$(($(cat '%[1]s' 2>/dev/null || echo 0)+1)); echo $n > '%[1]s'
  [ $n = %[2]d ] && "$real" update-ref refs/heads/old %[3]s
esac`, count, call, next))
			parents, _, err := Parents(dir, "main", wts)
			if err != nil {
				t.Fatal(err)
			}
			if len(parents) != 0 {
				t.Errorf("parents %v, want none", parents)
			}
		})
	}
}

// A symbolic ref to an annotated tag names the commit the tag does.
func TestParentsReadsABranchThatIsATagAsItsCommit(t *testing.T) {
	t.Parallel()
	dir, _ := stackRepo(t)
	gitIn(t, dir, "tag", "-a", "-m", "v", "v-p", "p")
	gitIn(t, dir, "symbolic-ref", "refs/heads/tagged", "refs/tags/v-p")
	got, _, err := Parents(dir, "main", []repo.Worktree{{Branch: "tagged"}, {Branch: "c"}})
	if err != nil {
		t.Fatal(err)
	}
	if got["c"] != "tagged" {
		t.Errorf("parents %v, want c on tagged", got)
	}
}

// A walk goes past a commit git cannot read and exits 0, where merge-base
// fails: so Parents fails. It does not where git says error: and answers right.
func TestParentsFailsOnAHistoryItCannotRead(t *testing.T) {
	t.Parallel()
	missing := strings.Repeat("1", 40)
	graft := func(t *testing.T, dir, line string) {
		gittest.WriteFile(t, filepath.Join(dir, ".git", "info", "grafts"), line+"\n")
	}
	for _, c := range []struct {
		name   string
		damage func(t *testing.T, dir, main string) (named string)
	}{
		{"missing parent", func(t *testing.T, dir, main string) string {
			graft(t, dir, main+" "+missing)
			return missing
		}},
		{"blob parent", func(t *testing.T, dir, main string) string {
			blob := gitIn(t, dir, "rev-parse", "main:a.txt")
			graft(t, dir, main+" "+blob)
			return blob
		}},
		{"graft line twice", func(t *testing.T, dir, main string) string {
			line := gitIn(t, dir, "rev-parse", "p") + " " + main
			graft(t, dir, line+"\n"+line)
			return ""
		}},
		{"stale alternate", func(t *testing.T, dir, _ string) string {
			gittest.WriteFile(t, filepath.Join(dir, ".git", "objects", "info", "alternates"), filepath.Join(dir, "gone")+"\n")
			return ""
		}},
		{"bad graft line", func(t *testing.T, dir, _ string) string {
			graft(t, dir, "nonsense")
			return ""
		}},
		{"damaged commit-graph", func(t *testing.T, dir, _ string) string {
			gitIn(t, dir, "commit-graph", "write", "--reachable")
			path := filepath.Join(dir, ".git", "objects", "info", "commit-graph")
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			copy(data[8:], "junk") // the first chunk's name
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
			gittest.WriteFile(t, path, string(data))
			return ""
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			dir, wts := stackRepo(t)
			gitIn(t, dir, "config", "advice.graftFileDeprecated", "false")
			named := c.damage(t, dir, gitIn(t, dir, "rev-parse", "main"))
			got, _, err := Parents(dir, "main", wts)
			switch {
			case named != "" && (err == nil || !strings.Contains(err.Error(), named)):
				t.Errorf("parents %v, err %v: want %s, which cannot be read", got, err, named)
			case named == "" && (err != nil || !reflect.DeepEqual(got, map[string]string{"c": "p", "d": "c"})):
				t.Errorf("parents %v, err %v: want the stack, as merge-base still answers", got, err)
			}
		})
	}
}
