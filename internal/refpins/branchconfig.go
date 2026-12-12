package refpins

import (
	"fmt"
	"strings"

	"github.com/anlindstrom/wt/internal/git"
	"github.com/anlindstrom/wt/internal/repo"
)

// ConfigRef is where a run pins the config section of a branch it deleted:
// a blob beside the branch's pin, made and deleted with it.
func ConfigRef(runID, branch string) string { return SweptPrefix + runID + "/config/" + branch }

// RestoringRef marks a branch a restore made again and has not finished, so
// the next restore knows it from one somebody else made.
func RestoringRef(runID, branch string) string { return SweptPrefix + runID + "/restoring/" + branch }

// pinConfig stores section and returns the update-ref command that pins it.
func pinConfig(mainRoot, runID, branch string, section []repo.ConfigEntry) (string, error) {
	blob, err := writeBlob(mainRoot, section)
	if err != nil {
		return "", fmt.Errorf("could not pin the config of branch %s: %s", branch, git.Reason(err))
	}
	return "create " + ConfigRef(runID, branch) + " " + blob, nil
}

// PinnedConfig is the config section pinned with the branch. Only a pin with
// a ConfigOID has one.
func (s SweptRef) PinnedConfig(mainRoot string) ([]repo.ConfigEntry, error) {
	var section []repo.ConfigEntry
	if err := readBlob(mainRoot, s.ConfigOID, &section); err != nil {
		return nil, fmt.Errorf("could not read the config pinned at %s: %s", ConfigRef(s.RunID, s.Name), git.Reason(err))
	}
	return section, nil
}

// RemakeBranch makes a branch with pinned config again. Its pin stays, and
// the branch is marked at RestoringRef until DeletePin.
func (s SweptRef) RemakeBranch(mainRoot string) error {
	return UpdateRefs(mainRoot, "wt refs restore", "create "+s.Ref()+" "+s.Object, "verify "+s.Pin+" "+s.Object,
		"update "+RestoringRef(s.RunID, s.Name)+" "+s.ConfigOID)
}

// StrayRef is a config or restoring ref whose branch pin is gone.
type StrayRef struct{ Ref, OID string }

// configRun is the run a config or restoring ref belongs to.
func configRun(ref string) (string, bool) {
	rest, _ := strings.CutPrefix(ref, SweptPrefix)
	id, rest, _ := strings.Cut(rest, "/")
	space, _, ok := strings.Cut(rest, "/")
	return id, ok && RunIDPattern.MatchString(id) && (space == "config" || space == "restoring")
}

// attachConfig puts each of beside, the run's config and restoring refs, on
// the branch pin it belongs to, or in Strays when that pin is gone.
func (r *SweptRun) attachConfig(beside []StrayRef) {
	pinOf := map[string]*SweptRef{}
	for i := range r.Refs {
		if s := &r.Refs[i]; s.Kind == RefBranch {
			pinOf[ConfigRef(s.RunID, s.Name)], pinOf[RestoringRef(s.RunID, s.Name)] = s, s
		}
	}
	for _, b := range beside {
		s := pinOf[b.Ref]
		switch {
		case s == nil:
			r.Strays = append(r.Strays, b)
		case b.Ref == ConfigRef(s.RunID, s.Name):
			s.ConfigOID = b.OID
		default:
			s.Restoring = true
		}
	}
}
