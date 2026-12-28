package wtsync

import (
	"maps"
	"slices"
	"sort"
	"strings"

	"github.com/anlindstrom/wt/internal/git"
	"github.com/anlindstrom/wt/internal/repo"
)

// Parents computes the stack relation across branch-attached worktrees: for
// each branch, the nearest other worktree branch that is its ancestor. A
// branch at the very same commit as another is neither parent nor child of
// it. A branch trunk already contains is left out: every branch cut from
// trunk after it contains it too, without being built on it. A branch whose
// ancestors do not form a chain is ambiguous and gets no parent.
// --update-refs cannot do this for branches checked out in worktrees,
// which is every branch here, so the relation is explicit.
func Parents(mainRoot, trunk string, worktrees []repo.Worktree) (map[string]string, map[string][]string, error) {
	var branches []string
	for _, wt := range worktrees {
		if wt.IsMain || wt.Detached || wt.Branch == "" {
			continue
		}
		branches = append(branches, wt.Branch)
	}
	tips, below, err := branchAncestry(mainRoot, trunk, branches)
	if err != nil {
		return nil, nil, err
	}
	branches = slices.Sorted(maps.Keys(tips))
	parents := map[string]string{}
	ambiguous := map[string][]string{}
	for _, b := range branches {
		var ancestors []string
		for _, a := range branches {
			if below[tips[b]][tips[a]] {
				ancestors = append(ancestors, a)
			}
		}
		if len(ancestors) == 0 {
			continue
		}
		// The nearest ancestor descends from every other ancestor, or shares
		// its tip with it; the first qualifying name in sorted order wins.
		found := false
		for _, cand := range ancestors {
			nearest := true
			for _, other := range ancestors {
				if tips[other] != tips[cand] && !below[tips[cand]][tips[other]] {
					nearest = false
					break
				}
			}
			if nearest {
				parents[b] = cand
				found = true
				break
			}
		}
		if !found {
			ambiguous[b] = ancestors
		}
	}
	return parents, ambiguous, nil
}

// commitID is the for-each-ref atom for the commit a ref names. %(objectname)
// is a tag's id for a symbolic ref to an annotated tag, which rev-list never
// lists.
const commitID = "%(if)%(*objectname)%(then)%(*objectname)%(else)%(objectname)%(end)"

// branchAncestry is the tips of those of branches that trunk does not contain,
// and which of those tips are below which, in as many gits for any number of
// branches.
func branchAncestry(mainRoot, trunk string, branches []string) (map[string]string, ancestry, error) {
	if len(branches) == 0 {
		return nil, nil, nil
	}
	// Asked apart from the walk below: rev-list stops early on commit dates,
	// and after a skewed clock can list a commit trunk has as one it has not.
	merged, err := walk(mainRoot, []string{trunk}, nil, "for-each-ref", "--merged="+trunk, "--format=%(refname)", "refs/heads/")
	if err != nil {
		return nil, nil, err
	}
	onTrunk := map[string]bool{}
	for ref := range strings.SplitSeq(merged, "\n") {
		onTrunk[ref] = true
	}
	// A tip comes with trunk's answer about it: a branch that moves meanwhile
	// is never taken at one commit and judged at another.
	unmerged, err := walk(mainRoot, []string{trunk}, nil, "for-each-ref", "--no-merged="+trunk, "--format="+commitID+" %(refname)", "refs/heads/")
	if err != nil {
		return nil, nil, err
	}
	off := map[string]string{}
	for line := range strings.SplitSeq(unmerged, "\n") {
		tip, ref, _ := strings.Cut(line, " ")
		off[ref] = tip
	}
	tips := map[string]string{}
	for _, b := range branches {
		ref := string(repo.BranchRef(b))
		tip, ok := off[ref]
		if !ok {
			if onTrunk[ref] {
				continue
			}
			// In neither: missing, broken, at no commit, or moved between the
			// two reads. It is asked about alone.
			if tip, err = git.Tip(mainRoot, ref); err != nil {
				return nil, nil, err
			}
			under, err := isAncestor(mainRoot, tip, trunk)
			if err != nil {
				return nil, nil, err
			}
			if under {
				continue
			}
		}
		tips[b] = tip
	}
	below, err := tipAncestry(mainRoot, trunk, slices.Collect(maps.Values(tips)))
	return tips, below, err
}

// ancestry is which commits are below which: a[x][y] says y is below x. No
// commit is below itself.
type ancestry map[string]map[string]bool

// tipAncestry is the ancestry among tips, from one rev-list of what they have
// that exclude does not. A tip exclude contains is below none and has none
// below it, so exclude must not contain a commit between two tips that are to
// be related.
func tipAncestry(dir, exclude string, tips []string) (ancestry, error) {
	isTip := map[string]bool{}
	for _, t := range tips {
		isTip[t] = true
	}
	if len(isTip) < 2 {
		return nil, nil
	}
	// On stdin: any number of tips fits there.
	from := slices.Sorted(maps.Keys(isTip))
	revs := strings.Join(from, "\n") + "\n^" + exclude + "\n"
	out, err := walk(dir, append(from, exclude), strings.NewReader(revs), "rev-list", "--parents", "--stdin")
	if err != nil {
		return nil, err
	}
	parents := map[string][]string{}
	for line := range strings.SplitSeq(out, "\n") {
		if ids := strings.Fields(line); len(ids) > 0 {
			parents[ids[0]] = ids[1:]
		}
	}
	below := ancestry{}
	for tip := range isTip {
		under := map[string]bool{}
		seen := map[string]bool{tip: true}
		for next := []string{tip}; len(next) > 0; {
			c := next[len(next)-1]
			next = next[:len(next)-1]
			for _, p := range parents[c] {
				// A parent rev-list did not list is one exclude contains.
				if _, listed := parents[p]; !listed || seen[p] {
					continue
				}
				seen[p] = true
				if isTip[p] {
					under[p] = true
				}
				next = append(next, p)
			}
		}
		below[tip] = under
	}
	return below, nil
}

// Members is the stack a branch belongs to, root first, then descendants in
// name order at each depth.
func Members(parents map[string]string, branch string) []string {
	root := branch
	seen := map[string]bool{root: true}
	for p, ok := parents[root]; ok && !seen[p]; p, ok = parents[root] {
		seen[p] = true
		root = p
	}
	children := map[string][]string{}
	for c, p := range parents {
		children[p] = append(children[p], c)
	}
	var out []string
	var walk func(string)
	walk = func(b string) {
		out = append(out, b)
		kids := children[b]
		sort.Strings(kids)
		for _, k := range kids {
			walk(k)
		}
	}
	walk(root)
	return out
}

// Order sorts branches so every parent precedes its children; branches that
// are not in a stack keep their relative input order.
func Order(parents map[string]string, branches []string) []string {
	index := map[string]int{}
	for i, b := range branches {
		index[b] = i
	}
	depth := func(b string) int {
		d := 0
		seen := map[string]bool{}
		for p, ok := parents[b]; ok && !seen[p]; p, ok = parents[p] {
			seen[p] = true
			d++
		}
		return d
	}
	out := append([]string(nil), branches...)
	sort.SliceStable(out, func(i, j int) bool {
		di, dj := depth(out[i]), depth(out[j])
		if di != dj {
			return di < dj
		}
		return index[out[i]] < index[out[j]]
	})
	return out
}

// Descendants is everything above a branch in its stack — its children,
// their children, and so on — in the order Members uses, without the branch
// itself. A rebase that failed or was restored invalidates only what sits on
// top of it: its parent and its siblings are untouched and still rebase.
func Descendants(parents map[string]string, branch string) []string {
	children := map[string][]string{}
	for c, p := range parents {
		children[p] = append(children[p], c)
	}
	var out []string
	seen := map[string]bool{branch: true}
	var walk func(string)
	walk = func(b string) {
		kids := children[b]
		sort.Strings(kids)
		for _, k := range kids {
			if seen[k] {
				continue
			}
			seen[k] = true
			out = append(out, k)
			walk(k)
		}
	}
	walk(branch)
	return out
}
