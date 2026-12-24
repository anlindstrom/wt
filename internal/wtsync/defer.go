package wtsync

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"regexp"
	"strconv"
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
	Blocked                      string
	Files, Insertions, Deletions int
	Elapsed                      time.Duration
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

var shortstatRE = regexp.MustCompile(`(\d+) files? changed(?:, (\d+) insertions?\(\+\))?(?:, (\d+) deletions?\(-\))?`)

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

// RunAfterSteps runs the steps of after that are due, in order, and commits a
// step's output when it changes tracked files and the step declares a message.
// rec, whose Begin wrote the steps down, is told of each one done; nil writes
// nothing. A failed step is owed, never undone, and stops the
// steps after it: its half-written files must not be swept into a later
// step's commit. One that cannot run for a need leaves nothing half-written, so
// the steps after it still run. A commit git or a hook refuses is a step failure
// too, not a returned error: the rebase stands and the output stays in the
// worktree. The error return is for a record that could not be written, or a
// commit it made that could not be read: the run stops there.
func RunAfterSteps(wtPath string, after []AfterStep, log io.Writer, rec *StepsRecord) ([]DeferredResult, error) {
	return runAfterSteps(wtPath, after, log, DeferTimeout, rec)
}

func runAfterSteps(wtPath string, after []AfterStep, log io.Writer, timeout time.Duration, rec *StepsRecord) ([]DeferredResult, error) {
	var results []DeferredResult
	failed := ""
	for _, a := range after {
		r := DeferredResult{Step: a.Step}
		// The gate first: a step that is not due is skipped, and only one
		// that is due is owed behind an earlier failure.
		switch {
		case !a.Due:
			r.Why = "no listed path changed"
		case failed != "":
			r.Why, r.Blocked = "not run: an earlier step failed: "+failed, failed
		case a.Unavailable != "":
			r.Why, r.Err = a.Unavailable, errors.New(a.Unavailable)
		default:
			if err := runAfterStep(wtPath, &r, log, timeout, rec); err != nil {
				return append(results, r), err
			}
			if r.Err != nil {
				failed = a.Step.Run
			}
		}
		results = append(results, r)
	}
	return results, rec.notDone(results)
}

// runAfterStep runs r's step, commits its output and tells rec. r.Err is why the
// step is owed; the error is of a record.
func runAfterStep(wtPath string, r *DeferredResult, log io.Writer, timeout time.Duration, rec *StepsRecord) error {
	r.Ran = true
	step := r.Step
	if log != nil {
		fmt.Fprintf(log, "  ▸ %s\n", step.Run)
	}
	status, passed := stepStatus(wtPath, r, timeout)
	switch {
	case !passed:
		return nil
	case status == "":
		return rec.done(step.Run)
	case step.Commit == "":
		r.Err = errors.New("left tracked changes but declares no commit")
		return nil
	}
	if err := commitOutput(wtPath, step, rec); err != nil {
		// A hook refused, most likely. Unstage so the step's
		// output is left in the worktree exactly as it was
		// written: the step is owed, and the rebase stands.
		_, _ = gitEnv(wtPath, rebaseEnv, nil, "reset", "-q")
		r.Err = fmt.Errorf("commit failed: %w", err)
		return nil
	}
	tip, err := gitEnv(wtPath, nil, nil, "rev-parse", "HEAD")
	if err != nil {
		return fmt.Errorf("%s: its commit could not be read: %w", step.Run, err)
	}
	if err := rec.committed(step.Run, tip); err != nil {
		return err
	}
	return commitStat(wtPath, r)
}

// stepStatus runs r's step and reads what it changed of the tracked files;
// passed is false when either failed, with why in r.Err.
func stepStatus(wtPath string, r *DeferredResult, timeout time.Duration) (status string, passed bool) {
	if r.Output, r.Elapsed, r.Err = runStep(wtPath, r.Step.Run, timeout); r.Err != nil {
		return "", false
	}
	status, err := trackedStatus(wtPath)
	if err != nil {
		r.Err = fmt.Errorf("status could not be read: %w", err)
		return "", false
	}
	return status, true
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

// commitOutput stages what the step changed, writes down the commit it is about
// to make, and makes it. Hooks run: a repository's pre-commit and commit-msg
// apply to a deferred commit like any other, and one that refuses makes the step
// owed rather than failing the run.
func commitOutput(wtPath string, step Deferred, rec *StepsRecord) error {
	if _, err := gitEnv(wtPath, rebaseEnv, nil, "add", "-u"); err != nil {
		return err
	}
	parent, err := gitEnv(wtPath, nil, nil, "rev-parse", "HEAD")
	if err != nil {
		return err
	}
	tree, err := gitEnv(wtPath, rebaseEnv, nil, "write-tree")
	if err != nil {
		return err
	}
	if err := rec.committing(step.Run, pendingCommit{Parent: parent, Tree: tree, Message: step.Commit}); err != nil {
		return fmt.Errorf("it could not be written down first: %w", err)
	}
	_, err = gitEnv(wtPath, rebaseEnv, nil, "commit", "--no-gpg-sign", "-q", "-m", step.Commit)
	return err
}

// commitStat fills in the commit's short id and its shortstat.
func commitStat(wtPath string, r *DeferredResult) error {
	sha, err := gitEnv(wtPath, nil, nil, "rev-parse", "--short", "HEAD")
	if err != nil {
		return err
	}
	r.Commit = sha
	stat, err := gitEnv(wtPath, nil, nil, "diff", "--shortstat", "HEAD~1", "HEAD")
	if err != nil {
		return err
	}
	if m := shortstatRE.FindStringSubmatch(stat); m != nil {
		r.Files, _ = strconv.Atoi(m[1])
		r.Insertions, _ = strconv.Atoi(m[2])
		r.Deletions, _ = strconv.Atoi(m[3])
	}
	return nil
}
