package wtsync

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"

	"github.com/anlindstrom/wt/internal/git"
)

// unavailableWhy is why a step with needs cannot run: the first of them
// unavailable names, with its probe's answer; "" when none.
func unavailableWhy(needs []string, unavailable map[string]string) string {
	for _, n := range needs {
		if why, ok := unavailable[n]; ok {
			return n + " did not answer: " + why
		}
	}
	return ""
}

// DeferredResult is what one deferred step did. A step not run whose Err is
// set is owed without having run: a need of it did not answer.
type DeferredResult struct {
	Step   Deferred
	Ran    bool
	Why    string
	Output string
	Err    error
	Commit string
	// Blocked is the earlier step whose failure kept this one from
	// running: owed as well.
	Blocked string
	// Files is what its commit holds.
	Files                 []string
	Insertions, Deletions int
	Elapsed               time.Duration
}

// owedWhy is why the step is still owed, on one line.
func (d DeferredResult) owedWhy() string {
	if d.Err != nil {
		return oneLinePlan(d.Err.Error())
	}
	return d.Why
}

// ChangedPaths lists the paths that differ between two tips: what the rebase
// changed, conflicts or not.
func ChangedPaths(wtPath, oldTip, newTip string) ([]string, error) {
	out, err := gitEnv(wtPath, nil, nil, "diff", "--name-only", "-z", oldTip, newTip)
	if err != nil {
		return nil, err
	}
	var paths []string
	for _, p := range strings.Split(out, "\x00") {
		if p != "" {
			paths = append(paths, p)
		}
	}
	return paths, nil
}

// DeferTimeout bounds one deferred step.
const DeferTimeout = 30 * time.Minute

// AfterStep is a deferred step as a finished rebase finds it.
type AfterStep struct {
	Step Deferred
	// Due is whether it runs: a path it lists changed, or it is forced.
	Due bool
	// Unavailable is why a step that is due cannot run, "" when it can.
	Unavailable string
}

// StepsAfter is what the rebase from oldTip to newTip leaves to do of steps.
// unavailable is the needs that did not answer their probe; force makes every
// step due.
func StepsAfter(wtPath string, steps []Deferred, oldTip, newTip string, unavailable map[string]string, force bool) ([]AfterStep, error) {
	changed, err := ChangedPaths(wtPath, oldTip, newTip)
	if err != nil {
		return nil, err
	}
	var out []AfterStep
	for _, s := range steps {
		a := AfterStep{Step: s, Due: s.isDue(changed, force, false)}
		if why := unavailableWhy(s.Needs, unavailable); a.Due && why != "" {
			a.Unavailable = "not run: " + why
		}
		out = append(out, a)
	}
	return out, nil
}

// OwedAfter is the steps of after that are due, as they are owed before the
// first of them runs.
func OwedAfter(after []AfterStep) []OwedStep {
	var owed []OwedStep
	for _, a := range after {
		if a.Due {
			owed = append(owed, OwedStep{Step: a.Step.Run, Why: cmp.Or(a.Unavailable, NotRunYet)})
		}
	}
	return owed
}

// runStep runs one step in the worktree under timeout: its output, how
// long it took, and why it failed (nil for a pass).
func runStep(wtPath, run string, timeout time.Duration) (output string, elapsed time.Duration, failed error) {
	start := time.Now()
	cmd := exec.Command("sh", "-c", run)
	cmd.Dir = wtPath
	cmd.Env = stepEnvironIn(wtPath)
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	// timedOut wins over ErrWaitDelay: a step that finished cleanly but
	// left a child detached in its own process group holding stdio open
	// past the wait delay looks like success, yet ran past its deadline.
	timedOut, code, runErr := git.RunBounded(timeout, cmd)
	elapsed = time.Since(start)
	output = strings.TrimSpace(out.String())
	var exit *exec.ExitError
	switch {
	case timedOut:
		failed = fmt.Errorf("timed out after %s", timeout)
	case errors.Is(runErr, exec.ErrWaitDelay):
		// The step itself exited zero; only a background child it left
		// running kept stdio open past the wait delay. That is not a
		// failure of the step.
	case errors.As(runErr, &exit):
		failed = fmt.Errorf("exit %d", code)
	case runErr != nil:
		failed = runErr
	}
	return output, elapsed, failed
}
