package wtsync

import (
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"slices"

	"github.com/anlindstrom/wt/internal/atomicfile"
)

// Owed is what the last run of a branch left owed: the deferred steps that
// did not run or failed, for wt sync steps to run. It is kept under the
// common git dir, one file per branch, written by every run that finishes
// the branch's rebase and removed once nothing is owed.
type Owed struct {
	Format Format     `json:"format"`
	Branch string     `json:"branch"`
	Epoch  int64      `json:"epoch"`
	Steps  []OwedStep `json:"steps"`
	// EachCommit is the --each-commit mode of the run that left these steps
	// owed, which wt sync steps keeps. Empty for a record an older build wrote.
	EachCommit string `json:"eachCommit,omitempty"`
	// Base is the commit the owing run rebased the branch onto, as a full
	// SHA: the commits it replayed sit on it. Tip is the commit that run left
	// the branch at. Both are empty for a record an older build wrote.
	Base string `json:"base,omitempty"`
	Tip  string `json:"tip,omitempty"`
	// Unfinished says the run that wrote this could not read the branch it
	// left, so no range is known to replay from: wt sync steps refuses to
	// guess one unless --all asks for every step.
	Unfinished bool `json:"unfinished,omitempty"`
}

// OwedStep is one deferred step owed: at a layer of a stack, or for the
// branch itself when Layer is empty.
type OwedStep struct {
	Step  string `json:"step"`
	Layer string `json:"layer,omitempty"`
	Why   string `json:"why"`
}

// StepSet is the owed steps by their run line.
func (o *Owed) StepSet() map[string]bool {
	set := map[string]bool{}
	if o == nil {
		return set
	}
	for _, s := range o.Steps {
		set[s.Step] = true
	}
	return set
}

func owedPath(mainRoot, branch string) (string, error) {
	common, err := gitEnv(mainRoot, nil, nil, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return "", err
	}
	return filepath.Join(common, "wt-sync-owed", url.PathEscape(branch)+".json"), nil
}

// WriteOwed records o for its branch, atomically; with no steps it removes
// the branch's record.
func WriteOwed(mainRoot string, o *Owed) error {
	path, err := owedPath(mainRoot, o.Branch)
	if err != nil {
		return err
	}
	if len(o.Steps) == 0 {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	o.Format = owedFormat
	b, err := json.MarshalIndent(o, "", "  ")
	if err != nil {
		return err
	}
	return atomicfile.WriteDurable(path, append(b, '\n'))
}

// ReadOwed reads what the last run of branch left owed; nil when nothing.
func ReadOwed(mainRoot, branch string) (*Owed, error) {
	path, err := owedPath(mainRoot, branch)
	if err != nil {
		return nil, err
	}
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var o Owed
	if err := json.Unmarshal(b, &o); err != nil {
		return nil, err
	}
	if err := refuseNewer(path, o.Format, owedFormat); err != nil {
		return nil, err
	}
	return &o, nil
}

// owedRecord is what the last run of a branch left owed, as the next run and
// its look take it: a record that cannot be read may hold any step.
type owedRecord struct {
	steps  []OwedStep
	unread bool
}

func readOwedRecord(mainRoot, branch string) owedRecord {
	o, err := ReadOwed(mainRoot, branch)
	if err != nil || o == nil {
		return owedRecord{unread: err != nil}
	}
	return owedRecord{steps: o.Steps}
}

func (o owedRecord) empty() bool { return !o.unread && len(o.steps) == 0 }

func (o owedRecord) holds(step, branch string) bool {
	return o.unread || slices.ContainsFunc(o.steps, func(s OwedStep) bool { return s.Step == step && s.Layer == branch })
}

func (o owedRecord) holdsStep(step string) bool {
	return o.unread || slices.ContainsFunc(o.steps, func(s OwedStep) bool { return s.Step == step })
}

func (o owedRecord) holdsAny(steps []Deferred, branch string) bool {
	return slices.ContainsFunc(steps, func(s Deferred) bool { return o.holds(s.Run, branch) })
}

// MayCommitOwed says, for the layers of the line of branch, whether a step the
// last run left owed there may leave the layer on another commit: the next run
// runs its per-layer steps at such a layer though nothing changed it, and one
// that commits or folds can move it. A record that cannot be read owes every
// step at every layer.
func MayCommitOwed(mainRoot string, cfg *Config, branch string) func(layer string) bool {
	steps := cfg.LayerSteps()
	if !slices.ContainsFunc(steps, func(d Deferred) bool { return d.Commit != "" || d.Fold != "" }) {
		return func(string) bool { return false }
	}
	owed := readOwedRecord(mainRoot, branch)
	return func(layer string) bool { return owed.holdsAny(steps, layer) }
}
