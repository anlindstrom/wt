package synccmd

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"slices"
	"strings"
	"sync"

	"github.com/anlindstrom/wt/internal/wtsync"
)

// beyondDue is what the package's runs ran that wtsync.RewriteDue did not
// list for the same request, one line each.
var beyondDue struct {
	sync.Mutex
	lines []string
}

// rebaseWithinDue is wtsync.Rebase for a run that rewrites its branch (a
// fold, an edit, wt sync steps), read first by wtsync.RewriteDue: every
// per-layer step and check the run runs, and every commit it checks, must be
// among what that listed. The look, wt sync steps and the needs probe before
// a run all read RewriteDue. It asks the driver's own functions what a stop
// and a layer's end run, but predicts what those are asked with: the groups the
// list will have, what each changes in the end, the commits left as they were
// and where a layer ends. A request RewriteDue cannot read lists nothing: only
// a rebase that fails too, having run nothing, is within it.
func rebaseWithinDue(mainRoot string, cfg *wtsync.Config, req wtsync.Request, log io.Writer) (wtsync.Result, error) {
	if !req.ForceSteps && (req.Stack == nil || !req.Stack.Autosquash && req.Edit == nil) {
		return wtsync.Rebase(mainRoot, cfg, req, log)
	}
	due, _, derr := wtsync.RewriteDue(mainRoot, cfg, req, nil)
	reworded, lerr := amendSubjects(req)
	derr = errors.Join(derr, lerr)
	var said bytes.Buffer
	w := io.Writer(&said)
	if log != nil {
		w = io.MultiWriter(log, &said)
	}
	res, err := wtsync.Rebase(mainRoot, cfg, req, w)
	if derr != nil {
		due, reworded = wtsync.Due{}, nil
	}
	beyond := ranBeyond(due, reworded, res, said.String())
	if derr != nil && (err == nil || len(beyond) > 0) {
		beyond = append([]string{"RewriteDue could not be read: " + derr.Error()}, beyond...)
	}
	if len(beyond) > 0 {
		beyondDue.Lock()
		beyondDue.lines = append(beyondDue.lines, fmt.Sprintf("%s in %s (each-commit %q): %s", req.Branch, req.Path, req.EachCommit, strings.Join(beyond, "; ")))
		beyondDue.Unlock()
	}
	return res, err
}

// amendSubjects is the subject each amend! commit of req's line gives the
// commit it folds into: the first line of its own body.
func amendSubjects(req wtsync.Request) ([]string, error) {
	cmd := exec.Command("git", "log", "--format=%s%x00%b%x1e", cmp.Or(req.Upstream, req.Onto)+".."+req.Branch)
	cmd.Dir = req.Path
	out, err := cmd.Output()
	if err != nil {
		return nil, err
	}
	var subjects []string
	for _, c := range strings.Split(string(out), "\x1e") {
		subject, body, _ := strings.Cut(strings.TrimLeft(c, "\n"), "\x00")
		if strings.HasPrefix(subject, "amend! ") {
			first, _, _ := strings.Cut(strings.TrimSpace(body), "\n")
			subjects = append(subjects, first)
		}
	}
	return subjects, nil
}

// ranBeyond is what res ran that due does not list. said is what the rebase
// printed: its "▸ check" lines name each commit a check ran at, by the subject
// it has then, which is one of reworded for a commit an amend! folded into.
func ranBeyond(due wtsync.Due, reworded []string, res wtsync.Result, said string) []string {
	var beyond []string
	for _, ls := range res.LayerSteps {
		if ls.Ran && !slices.ContainsFunc(due.Deferred, func(d wtsync.Deferred) bool { return d.Run == ls.Step.Run }) {
			beyond = append(beyond, fmt.Sprintf("step %q ran at layer %d (%s)", ls.Step.Run, ls.Layer, ls.Branch))
		}
	}
	for _, row := range res.Timings.Summary().Rows {
		if row.Kind == wtsync.TimedCheck && !slices.ContainsFunc(due.Checks, func(s wtsync.EachCommit) bool { return s.Run == row.Run }) {
			beyond = append(beyond, fmt.Sprintf("check %q ran", row.Run))
		}
	}
	checked := 0
	for _, line := range strings.Split(said, "\n") {
		at, ok := strings.CutPrefix(line, "  ▸ check ")
		if !ok {
			continue
		}
		checked++
		f := strings.SplitN(at, " ", 3) // n/m, the short id, the subject
		if len(f) < 3 || !slices.Contains(reworded, f[2]) && !slices.ContainsFunc(due.CheckCommits, func(c wtsync.Commit) bool { return c.Subject == f[2] }) {
			beyond = append(beyond, fmt.Sprintf("checked %q", at))
		}
	}
	if checked > len(due.CheckCommits) {
		beyond = append(beyond, fmt.Sprintf("checked %d commits, %d listed", checked, len(due.CheckCommits)))
	}
	return beyond
}

// withinDue reports every run that ran beyond what RewriteDue listed.
func withinDue() error {
	beyondDue.Lock()
	defer beyondDue.Unlock()
	if len(beyondDue.lines) == 0 {
		return nil
	}
	return errors.New("a run ran what wtsync.RewriteDue did not list for its request:\n  " + strings.Join(beyondDue.lines, "\n  "))
}
