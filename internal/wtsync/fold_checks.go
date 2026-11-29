package wtsync

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
)

// What a check recorded for a fold came to.
const (
	CheckPassed = "passed"
	CheckFailed = "failed"
	CheckOwed   = "owed"
	// CheckSuperseded is a step that passed at a commit a step's fold then
	// recommitted, and was not run at the new one.
	CheckSuperseded = "superseded"
)

// FoldCheck is what one each_commit step came to at a commit of a fold.
type FoldCheck struct {
	// At is the commit it ran at, or, owed or superseded, is not verified at.
	At string `json:"at"`
	// Decl is which each_commit declaration it is, in the order declared: two
	// may share a command.
	Decl   int    `json:"decl"`
	Step   string `json:"step"`
	Result string `json:"result"`
	// Why is why it is owed or superseded, or how it failed.
	Why string `json:"why,omitempty"`
	// Ran is the commit it ran at, where that is not At: a step's fold has
	// since made At of it.
	Ran string `json:"ran,omitempty"`
	// Tip says At was the end of a layer, checked under tips or targets for
	// the layer's commits.
	Tip bool `json:"tip,omitempty"`
}

func (c FoldCheck) sameCheck(o FoldCheck) bool {
	return c.At == o.At && c.Decl == o.Decl && c.Step == o.Step
}

// noteCheck keeps c in place of what was recorded of its step at its commit.
func (p *ReplayPlan) noteCheck(c FoldCheck) {
	p.Checks = append(slices.DeleteFunc(p.Checks, c.sameCheck), c)
}

// recommitted records a step's fold that made the commits to of the commits
// from, in order, and ran, what was run again at the new ones. Nothing passes
// at a new commit that did not run there: a pass before is superseded, and
// what failed or is owed still stands, a failure with where it ran.
func (p *ReplayPlan) recommitted(from, to []string, ran []FoldCheck) {
	for _, c := range ran {
		p.noteCheck(c)
	}
	before := slices.Clone(p.Checks)
	for i, old := range from {
		for _, c := range before {
			if c.At != old || to[i] == old {
				continue
			}
			if c.Result != CheckOwed {
				c.Ran = cmp.Or(c.Ran, c.At)
			}
			c.At = to[i]
			if slices.ContainsFunc(p.Checks, c.sameCheck) {
				continue
			}
			if c.Result == CheckPassed {
				c.Result, c.Why = CheckSuperseded, "a step recommitted the commit after it passed"
			}
			p.noteCheck(c)
		}
	}
}

var errUnsaved = errors.New("the record of the checks could not be saved")

// noteCheck records what a check of a fold came to as soon as it is known, so
// a handover or an interrupt leaves the record with it. A run that closes no
// fixup records none. An error is a record that could not be saved, past
// which the rebase must not go on.
func (d *driver) noteCheck(c FoldCheck) error {
	if !d.recordsChecks() {
		return nil
	}
	d.res.Replay.noteCheck(c)
	return d.saveChecks()
}

// recordsChecks is whether the run keeps what its checks come to.
func (d *driver) recordsChecks() bool {
	return d.req.Closes && d.res.Replay != nil
}

func (d *driver) saveChecks() error {
	if err := d.saveFolds(); err != nil {
		return fmt.Errorf("%w: %w", errUnsaved, err)
	}
	return nil
}
