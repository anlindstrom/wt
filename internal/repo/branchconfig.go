package repo

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/anlindstrom/wt/internal/git"
)

// ConfigEntry is one key and value of the local config, as git lists it.
type ConfigEntry struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

// BranchConfig is the branch's section of the local config file: every
// value in order, multi-valued keys kept, includes not followed — what git
// itself removes with the branch. Empty when there is none.
func (r *Repo) BranchConfig(name string) ([]ConfigEntry, error) {
	out, err := git.Exec(git.Opts{Dir: r.MainRoot}, "config", "--local", "-z", "--get-regexp",
		`^branch\.`+regexp.QuoteMeta(name)+`\.[^.]+$`)
	if _, aerr := git.Answer(err, 1); aerr != nil {
		return nil, aerr
	}
	var list []ConfigEntry
	for _, entry := range strings.Split(string(out), "\x00") {
		if entry == "" {
			continue
		}
		key, value, _ := strings.Cut(entry, "\n")
		list = append(list, ConfigEntry{Key: key, Value: value})
	}
	return list, nil
}

// AddConfig appends one value to the local config, as git config --add.
func (r *Repo) AddConfig(key, value string) error {
	_, err := git.Run(r.MainRoot, "config", "--local", "--add", key, value)
	return err
}

// SetBranchConfig gives branch name's key the one value.
func (r *Repo) SetBranchConfig(name, key, value string) error {
	_, err := git.Run(r.MainRoot, "config", "--local", "--replace-all", "branch."+name+"."+key, value)
	return err
}

// BranchConfigStayedError is a branch that was deleted while its config
// section could not be removed.
type BranchConfigStayedError struct {
	Branch string
	Cause  error
}

func (e *BranchConfigStayedError) Error() string {
	return fmt.Sprintf("branch %[1]s is deleted, but its config section could not be removed (%[2]s), and a new "+
		"branch of that name would inherit it: git config --remove-section branch.%[1]s clears it",
		e.Branch, git.Reason(e.Cause))
}

func (e *BranchConfigStayedError) Unwrap() error { return e.Cause }

// RestoreBranchConfig adds to branch name's section what it lacks of
// recorded, the section it had when it was deleted. A key holding a value
// the record does not have was set since: it is left as it is, and setSince
// is true. Run again after it stopped or failed, it adds the rest and
// nothing twice. made is PlanBranchConfig's. beforeAdd, when set, runs before
// each entry is written, and an error from it stands for the write failing;
// nil but in tests.
func (r *Repo) RestoreBranchConfig(name string, recorded []ConfigEntry, made bool, beforeAdd func(key, value string) error) (setSince bool, err error) {
	missing, _, err := r.PlanBranchConfig(name, recorded, made)
	if err != nil {
		return false, err
	}
	for _, e := range missing {
		var err error
		if beforeAdd != nil {
			err = beforeAdd(e.Key, e.Value)
		}
		if err == nil {
			err = r.AddConfig(e.Key, e.Value)
		}
		if err != nil {
			return false, fmt.Errorf("could not restore %s of branch %s: %s", e.Key, name, git.Reason(err))
		}
	}
	missing, setSince, err = r.PlanBranchConfig(name, recorded, made)
	if err != nil {
		return false, err
	}
	if len(missing) > 0 {
		return false, fmt.Errorf("%s of branch %s is not back", missing[0].Key, name)
	}
	return setSince, nil
}

// PlanBranchConfig is what RestoreBranchConfig would do: the recorded entries
// it would add, in order, and whether the section holds a value the record
// does not, which somebody set since. A branch the restore did not make keeps
// its section whole once anything in it was set since, since half of each
// would be a setting nobody made.
func (r *Repo) PlanBranchConfig(name string, recorded []ConfigEntry, made bool) (missing []ConfigEntry, setSince bool, err error) {
	now, err := r.BranchConfig(name)
	if err != nil {
		return nil, false, err
	}
	missing, setSince = compareConfig(recorded, now)
	if setSince && !made {
		missing = nil
	}
	return missing, setSince, nil
}

// compareConfig counts entries, since a key can hold one value twice.
func compareConfig(recorded, now []ConfigEntry) (missing []ConfigEntry, setSince bool) {
	unmatched := map[ConfigEntry]int{}
	for _, e := range recorded {
		unmatched[e]++
	}
	present, changedKey := map[ConfigEntry]int{}, map[string]bool{}
	for _, e := range now {
		if unmatched[e] == 0 {
			changedKey[e.Key] = true
			continue
		}
		unmatched[e]--
		present[e]++
	}
	for _, e := range recorded {
		switch {
		case changedKey[e.Key]:
		case present[e] > 0:
			present[e]--
		default:
			missing = append(missing, e)
		}
	}
	return missing, len(changedKey) > 0
}
