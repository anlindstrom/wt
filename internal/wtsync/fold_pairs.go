package wtsync

import "strings"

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
	if len(commits) == 0 {
		return nil, nil
	}
	out, err := gitEnv(dir, nil, nil, append([]string{"log", "--no-walk=unsorted", "--format=%H%x00%s"}, commits...)...)
	if err != nil {
		return nil, err
	}
	var all []lineCommit
	for _, l := range strings.Split(out, "\n") {
		if sha, subject, ok := strings.Cut(l, "\x00"); ok {
			all = append(all, lineCommit{sha, subject})
		}
	}
	index := map[string]int{}
	for i, c := range all {
		index[c.sha] = i
	}
	var pairs []FoldPair
	for i, c := range all {
		j, ok := foldTarget(dir, all[:i], c.subject, index)
		if !ok {
			continue
		}
		pairs = append(pairs, FoldPair{Fixup: c.sha, FixupSubject: c.subject, Target: all[j].sha, TargetSubject: all[j].subject, FixupAt: i, TargetAt: j})
	}
	return pairs, nil
}
