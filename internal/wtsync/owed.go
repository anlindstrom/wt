package wtsync

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"github.com/anlindstrom/wt/internal/atomicfile"
)

// Owed is what the last run of a branch left owed: the deferred steps that
// did not run or failed, for wt sync steps to run. It is kept under the
// common git dir, one file per branch, written by every run that finishes
// the branch's rebase, before its steps run, and removed once nothing is owed.
type Owed struct {
	Format Format `json:"format"`
	Branch string `json:"branch"`
	// Epoch is the run that owes the steps, and By the one that ran them last and
	// wrote this: another only for wt sync steps. By is 0 in a record of
	// v0.26.0 or before.
	Epoch int64      `json:"epoch"`
	By    int64      `json:"by,omitempty"`
	Steps []OwedStep `json:"steps"`
	// Unmoved is the branches in no worktree on the line below, until the run has
	// moved them: wt sync steps does not.
	Unmoved []string `json:"unmoved,omitempty"`
	// Committing is the commit a step is about to make, until the step is done.
	Committing *OwedCommit `json:"committing,omitempty"`
	// EachCommit is the --each-commit mode of the run that left these steps
	// owed, which wt sync steps keeps.
	EachCommit string `json:"eachCommit,omitempty"`
	// Base is the commit the owing run rebased the branch onto, as a full
	// SHA: the commits it replayed sit on it. Tip is the commit wt last left the
	// branch at. Both are empty when Unfinished.
	Base string `json:"base,omitempty"`
	Tip  string `json:"tip,omitempty"`
	// Checks is the each_commit checks owed of a finished --stack run, by name:
	// they block a push of the line. Until the run is over its handover has them.
	Checks []string `json:"checks,omitempty"`
	// Unfinished says no range is known to replay from, and Steps may lack some
	// that are due: the run could not read the branch it left, or was stopped before
	// it wrote this. wt sync steps refuses to guess unless --all asks for every step.
	Unfinished bool `json:"unfinished,omitempty"`
}

// OwedStep is one deferred step owed: at a layer of a stack, or for the
// branch itself when Layer is empty.
type OwedStep struct {
	Step  string `json:"step"`
	Layer string `json:"layer,omitempty"`
	Why   string `json:"why"`
}

// OwedCommit is a commit written down before a step makes it.
type OwedCommit struct {
	Step string `json:"step"`
	pendingCommit
}

// NotRunYet is why a step is owed from before the first step runs until it is
// that step's turn: in a record left on disk, the run was stopped there.
const NotRunYet = "the run was stopped before it was done"

// StoppedAt is the step that was running when the run that wrote o was stopped,
// "" when it was not stopped at one.
func (o *Owed) StoppedAt() string {
	if o == nil || o.By == 0 {
		return ""
	}
	for _, s := range o.Steps {
		if s.Layer == "" && s.Why == NotRunYet {
			return s.Step
		}
	}
	return ""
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

// nothing is whether o owes nothing, which no record says.
func (o *Owed) nothing() bool { return len(o.Steps) == 0 && len(o.Unmoved) == 0 && len(o.Checks) == 0 }

func owedPath(mainRoot, branch string) (string, error) {
	return recordPath(mainRoot, owedDir, branch)
}

// WriteOwed records o for its branch, atomically; with no step, no
// check and no branch left to move it removes the branch's record.
func WriteOwed(mainRoot string, o *Owed) error {
	path, err := owedPath(mainRoot, o.Branch)
	if err != nil {
		return err
	}
	if o.nothing() {
		return atomicfile.Remove(path)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	o.Format = owedFormat
	if len(o.Checks) > 0 {
		o.Format = checksFormat
	}
	b, err := json.MarshalIndent(o, "", "  ")
	if err != nil {
		return err
	}
	return atomicfile.WriteDurable(path, append(b, '\n'))
}

// OwedUnread is a record of what is owed that is there and is not one.
type OwedUnread struct{ Err error }

func (e *OwedUnread) Error() string { return e.Err.Error() }
func (e *OwedUnread) Unwrap() error { return e.Err }

// ReadOwed reads what the last run of branch left owed; nil when nothing. An undo
// stopped before it put that back is read as done.
func ReadOwed(mainRoot, branch string) (*Owed, error) {
	path, err := owedPath(mainRoot, branch)
	if err != nil {
		return nil, err
	}
	if r, err := undoneRun(mainRoot, branch); err != nil {
		return nil, err
	} else if r != nil {
		if r.Owed.nothing() {
			return nil, nil
		}
		return &r.Owed, nil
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
		return nil, &OwedUnread{fmt.Errorf("%s: %w", path, err)}
	}
	if o.Format == 0 {
		way := StepsCommand(branch) + " runs the steps it says are owed"
		if o.Unfinished {
			way = "check the branch, then " + everyStepCommand(branch) + " runs every step"
		}
		return nil, &OlderError{File: path, Branch: branch, Way: way}
	}
	if err := refuseNewer(path, o.Format, checksFormat); err != nil {
		return nil, err
	}
	if o.Branch != branch {
		return nil, &OwedUnread{fmt.Errorf("%s: it is of %q, not of %s", path, o.Branch, branch)}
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
