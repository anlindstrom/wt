package wtsync

import (
	"maps"
	"slices"
	"strings"
)

// FoldPair is a fixup!, squash! or amend! commit of a line and the commit
// git's autosquash folds it into. FixupAt and TargetAt are their places in
// the commits the pairs were read from, oldest first.
type FoldPair struct {
	Fixup, FixupSubject   string
	Target, TargetSubject string
	FixupAt, TargetAt     int
}

// FoldTargets is the commit each fold commit of a line names, by full ids:
// its direct target, which for a fixup of a fixup is that fixup. A fold whose
// name finds no one commit has none.
type FoldTargets map[string]string

// TargetsOf is the targets pairs name, never nil.
func TargetsOf(pairs []FoldPair) FoldTargets {
	targets := FoldTargets{}
	for _, p := range pairs {
		targets[p.Fixup] = p.Target
	}
	return targets
}

// listedAfter is where git's autosquash lists each fold of commits, a line
// oldest first, as the commit it comes right after, with the commits of skip
// taken out: a fold goes behind the last fold already put on its target, or
// behind the target, ahead of whatever followed there.
func (t FoldTargets) listedAfter(commits []string, skip map[string]bool) map[string]string {
	next, last := map[string]string{}, map[string]string{}
	for _, c := range commits {
		target, ok := t[c]
		if !ok || skip[c] {
			continue
		}
		at, ok := last[target]
		if !ok {
			at = target
		}
		if n, ok := next[at]; ok {
			next[c] = n
		}
		next[at], last[target] = c, c
	}
	after := map[string]string{}
	for before, c := range next {
		after[c] = before
	}
	return after
}

// FoldPairs is every fold commit among commits, oldest first, with the
// commit a fold of the line makes it part of. A fold whose name finds no
// commit, or more than one, has no pair: the run refuses those itself.
// Nothing is written.
func FoldPairs(dir string, commits []string) ([]FoldPair, error) {
	all, err := readLineCommits(dir, commits)
	if err != nil {
		return nil, err
	}
	targetOf := foldTargetsOf(dir, all, nil)
	var pairs []FoldPair
	for i, c := range all {
		if j, ok := targetOf[i]; ok {
			pairs = append(pairs, FoldPair{Fixup: c.sha, FixupSubject: c.subject, Target: all[j].sha, TargetSubject: all[j].subject, FixupAt: i, TargetAt: j})
		}
	}
	return pairs, nil
}

// foldTargetsOf is the commit each fold of all folds into, both by their place
// in all. targets says what each names; nil resolves the names in dir. A fold
// that names no one commit before it has none.
func foldTargetsOf(dir string, all []lineCommit, targets FoldTargets) map[int]int {
	index := placesOf(all)
	targetOf := map[int]int{}
	for i, c := range all {
		var j int
		var ok bool
		if targets == nil {
			j, ok = foldTarget(dir, all[:i], c.subject, index)
		} else {
			j, ok = index[targets[c.sha]]
		}
		if ok && j < i {
			targetOf[i] = j
		}
	}
	return targetOf
}

// foldTarget is the commit of earlier a fold subject names, as git's
// autosquash finds it (foldMatches). ok is false for a commit that is no
// fold, and for a name that finds no commit or more than one: the run
// refuses those itself.
func foldTarget(dir string, earlier []lineCommit, subject string, index map[string]int) (int, bool) {
	name, ok := foldName(subject)
	if !ok {
		return 0, false
	}
	found := foldMatches(dir, earlier, name, index)
	if len(found) != 1 {
		return 0, false
	}
	return found[0], true
}

// foldName is what a fold subject names, after its prefixes and their
// whitespace; false for a subject that is no fold, or names nothing.
func foldName(subject string) (string, bool) {
	name, folding := subject, false
	for {
		rest, ok := cutFoldPrefix(name)
		if !ok {
			return name, folding && name != ""
		}
		name, folding = strings.TrimSpace(rest), true
	}
}

// foldMatches is the commits of earlier a fold's name may mean, looked for in
// autosquash's order: those with that subject; else the one the name, with no
// space in it, is a revision of; else those whose subject begins with it.
// index places each commit of the line.
func foldMatches(dir string, earlier []lineCommit, name string, index map[string]int) []int {
	var exact, prefix []int
	for j, c := range earlier {
		switch {
		case c.subject == name:
			exact = append(exact, j)
		case strings.HasPrefix(c.subject, name):
			prefix = append(prefix, j)
		}
	}
	if len(exact) > 0 {
		return exact
	}
	if !strings.Contains(name, " ") {
		if sha, err := gitEnv(dir, nil, nil, "rev-parse", "--verify", "--quiet", "--end-of-options", name+"^{commit}"); err == nil {
			if j, ok := index[strings.TrimSpace(sha)]; ok && j < len(earlier) {
				return []int{j}
			}
		}
	}
	return prefix
}

// foldsByTarget is the folds of targetOf (foldTargetsOf) into each commit, in
// line order.
func foldsByTarget(targetOf map[int]int) map[int][]int {
	folds := map[int][]int{}
	for _, i := range slices.Sorted(maps.Keys(targetOf)) {
		folds[targetOf[i]] = append(folds[targetOf[i]], i)
	}
	return folds
}
