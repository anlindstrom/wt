package syncrun

import (
	"cmp"
	"fmt"

	"github.com/anlindstrom/wt/internal/commands/kit"
	"github.com/anlindstrom/wt/internal/jsonout"
	"github.com/anlindstrom/wt/internal/wtsync"
)

// LayerStepJSON is what one per-layer step came to at one layer, for --json.
type LayerStepJSON struct {
	Layer  int    `json:"layer"`
	Layers int    `json:"layers"`
	Branch string `json:"branch"`
	Step   string `json:"step"`
	Ran    bool   `json:"ran"`
	// Result is wtsync's: unchanged, folded, committed, skipped, owed,
	// failed.
	Result string  `json:"result"`
	Reason *string `json:"reason"`
	// Owner is the commit the output was folded into, as rewritten.
	Owner        *string `json:"owner"`
	OwnerSubject *string `json:"ownerSubject"`
	Commit       *string `json:"commit"`
	Proof        *string `json:"proof"`
	// ElapsedMs is how long the step took, in milliseconds; 0 when it did
	// not run.
	ElapsedMs int64 `json:"elapsedMs"`
}

// LayerStepsOf is steps for --json, each reason on one line.
func LayerStepsOf(steps []wtsync.LayerStep) []LayerStepJSON {
	var out []LayerStepJSON
	for _, s := range steps {
		j := LayerStepJSON{Layer: s.Layer, Layers: s.Layers, Branch: s.Branch, Step: s.Step.Run, Ran: s.Ran, Result: s.Result,
			Reason: jsonout.Strp(kit.OneLine(s.Why)), ElapsedMs: s.Elapsed.Milliseconds()}
		if s.Owner != "" {
			j.Owner, j.OwnerSubject = jsonout.Strp(s.Owner), jsonout.Strp(s.OwnerSubject)
		}
		if s.Commit != "" {
			j.Commit = jsonout.Strp(s.Commit)
		}
		if s.Proof != "" {
			j.Proof = jsonout.Strp(s.Proof)
		}
		out = append(out, j)
	}
	return out
}

// owedLayerSteps is the per-layer steps owed, named with their layer the
// way the closing error names owed steps.
func owedLayerSteps(steps []wtsync.LayerStep) []string {
	var owed []string
	for _, s := range steps {
		if s.Owed() {
			owed = append(owed, fmt.Sprintf("%s at %s (layer %d/%d)", s.Step.Run, s.Branch, s.Layer, s.Layers))
		}
	}
	return owed
}

// FoldPaths is the paths of the declaration's per-layer steps.
func FoldPaths(cfg *wtsync.Config) []string {
	var paths []string
	for _, s := range cfg.LayerSteps() {
		paths = append(paths, s.Paths...)
	}
	return paths
}

// RecordOwed records, for wt sync steps, what a finished rebase of branch
// left owed of its deferred steps; nothing owed removes the record. onto is
// the commit the run rebased it onto and tip the one it left the branch at
// (both full SHAs the run already holds), so that wt sync steps replays only
// the commits after onto.
func RecordOwed(mainRoot, branch string, epoch int64, onto, tip string, res wtsync.Result, ran []wtsync.DeferredResult) error {
	o := &wtsync.Owed{Branch: branch, Epoch: epoch, EachCommit: cmp.Or(res.EachCommit, wtsync.EachAll), Base: onto, Tip: tip}
	if tip == "" {
		o.Base, o.Unfinished = "", true
	}
	for _, s := range res.LayerSteps {
		if s.Owed() {
			o.Steps = append(o.Steps, wtsync.OwedStep{Step: s.Step.Run, Layer: s.Branch, Why: kit.OneLine(s.Why)})
		}
	}
	for _, d := range ran {
		switch {
		case d.Err != nil:
			o.Steps = append(o.Steps, wtsync.OwedStep{Step: d.Step.Run, Why: kit.OneLine(d.Err.Error())})
		case d.Blocked != "":
			o.Steps = append(o.Steps, wtsync.OwedStep{Step: d.Step.Run, Why: d.Why})
		}
	}
	return wtsync.WriteOwed(mainRoot, o)
}
