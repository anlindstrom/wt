package wtsync

import (
	"fmt"
	"slices"
	"strings"

	"github.com/anlindstrom/wt/internal/repo"
)

// NameInUse says what else in the repository knows branch by its name: an
// upstream, a push, or a record of wt sync, in words that follow "because".
// It is "" when nothing does. Nothing is fetched. trunk is trunk's name.
func NameInUse(mainRoot, trunk, branch string) (string, error) {
	own, err := ReadOwn(mainRoot, trunk)
	if err != nil {
		return "", err
	}
	if why := own.pushedOrTracking(branch); why != "" {
		if st := own.State(branch); st.Behind > 0 {
			why += fmt.Sprintf("; %s has %d commit%s it lacks", st.Ref, st.Behind, pluralPlan(st.Behind))
		}
		return why, nil
	}
	recorded, err := hasSyncRecord(mainRoot, branch)
	if err != nil || !recorded {
		return "", err
	}
	return "wt sync has a record of it", nil
}

// pushedOrTracking says which remote branch goes with branch, by its
// configuration or because a remote has one of its name; "" for none.
func (o *Own) pushedOrTracking(branch string) string {
	if merge := o.merge[branch]; merge != "" {
		up := strings.TrimPrefix(merge, "refs/heads/")
		if r := o.branchRemote[branch]; r != "" && r != "." {
			up = r + "/" + up
		}
		return "its upstream is " + up
	}
	if value, ok := o.pushTo[branch]; ok {
		if to, ok := repo.ParsePushTo(value); ok {
			return "wt pushes it to " + to.String()
		}
		return "it has a record of where wt pushes it"
	}
	if len(o.pushed[branch]) > 0 {
		return "wt has pushed it"
	}
	var on []string
	for remote := range o.remotes {
		if _, there := o.tracking["refs/remotes/"+remote+"/"+branch]; there {
			on = append(on, remote+"/"+branch)
		}
	}
	if len(on) == 0 {
		return ""
	}
	slices.Sort(on)
	return "it was pushed to " + strings.Join(on, " and ")
}

// hasSyncRecord is whether a run of wt sync left something under branch's
// name: a safety ref, a record of its own, or a place in another line's.
func hasSyncRecord(mainRoot, branch string) (bool, error) {
	safety, err := ListSafety(mainRoot)
	if err != nil {
		return false, err
	}
	if slices.ContainsFunc(safety, func(s Safety) bool { return s.Branch == branch }) {
		return true, nil
	}
	others := map[string][]string{}
	for _, dir := range []string{pushRecordDir, owedDir, owedBeforeDir} {
		names, err := recordNames(mainRoot, dir)
		if err != nil {
			return false, err
		}
		if slices.Contains(names, branch) {
			return true, nil
		}
		others[dir] = names
	}
	for _, line := range others[pushRecordDir] {
		if rec, _, err := ReadPushRecord(mainRoot, line); err != nil {
			return false, err
		} else if rec != nil && slices.Contains(rec.Owed(), branch) {
			return true, nil
		}
	}
	for _, line := range others[owedDir] {
		if owed, err := ReadOwed(mainRoot, line); err != nil {
			return false, err
		} else if owed != nil && slices.Contains(owed.Unmoved, branch) {
			return true, nil
		}
	}
	return inUnsettledStack(mainRoot, branch)
}

// inUnsettledStack is whether a stack run that is not over read branch as its
// line, a layer or a side branch: its resume and its undo go by the name.
func inUnsettledStack(mainRoot, branch string) (bool, error) {
	epochs, err := stackRecordEpochs(mainRoot)
	if err != nil {
		return false, err
	}
	for _, epoch := range epochs {
		rec, _, err := ReadStackRecord(mainRoot, epoch)
		if err != nil {
			return false, err
		}
		if rec == nil || rec.Settled {
			continue
		}
		if rec.Branch == branch ||
			slices.ContainsFunc(rec.Line.Layers, func(l LineLayer) bool { return l.Branch == branch }) ||
			slices.ContainsFunc(rec.Sides, func(s SideBranch) bool { return s.Branch == branch }) {
			return true, nil
		}
	}
	return false, nil
}
