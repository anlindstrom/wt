package wtsync

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/anlindstrom/wt/internal/git"
)

// What a LineLook step came to.
const (
	LookPass   = "pass"
	LookFail   = "fail"
	LookOwed   = "owed"
	LookNotRun = "notRun"
	// LookIndeterminate is a step run on a checkout the look could not put
	// back after an earlier failure.
	LookIndeterminate = "indeterminate"
)

// The kinds of a LookVisit.
const (
	// LookStop is a stop the rebase made to check.
	LookStop = "stop"
	// LookRecheck is a commit checked again after a per-layer step folded.
	LookRecheck = "recheck"
	// LookLayerStep is a per-layer step that failed or is owed.
	LookLayerStep = "layerStep"
)

// LineLook is what the checks of a rebase came to, run on a scratch copy of
// the repository.
type LineLook struct {
	// Visits is every stop that ran or owed a step, in the order the rebase
	// made them.
	Visits []*LookVisit
	// Conflict says where the replay stopped for a person; "" when it
	// finished.
	Conflict string
	// Hooks is the active hooks the rebase of the source would run, which the
	// look did not; Blocking is those of them that could refuse the rebase or
	// change what it makes.
	Hooks, Blocking []string
	// Unlogged says which failed steps' output could not be kept, and why.
	Unlogged []string
}

// LookVisit is one visit of the rebase.
type LookVisit struct {
	Kind string
	// Target is the commit of the line, as it is now, the visit is for; ""
	// for a per-layer step and for a commit such a step made.
	Target, TargetSubject string
	Layer                 string
	// Fixups is the fixup! and move! commits folded into Target.
	Fixups []string
	// AfterStep is the per-layer step a recheck follows.
	AfterStep string
	Steps     []LookStep
}

// LookStep is one step of a visit. Why is set for a step that failed, is owed
// or is indeterminate; Log, the file with its output, for one that failed.
type LookStep struct {
	Run, Result, Why, Log string
}

// LookRequest is the rebase LookAtChecks replays: Request as the run would
// make it, in the worktree of the line, and the line's folds as read there.
type LookRequest struct {
	Request Request
	Folds   Folds
	// Logs is told the directory of the failed steps' output, once there is
	// one.
	Logs func(dir string)
}

// LookAtChecks replays req on a scratch repository that reads the source's
// objects, running the each_commit checks and per-layer steps where the run
// would, and goes on past a check that fails. Nothing is written in the
// source. refusal is why nothing ran. An error leaves what was seen before it
// in the LineLook.
func LookAtChecks(cfg *Config, req LookRequest, progress io.Writer) (res *LineLook, refusal string, err error) {
	res = &LineLook{}
	r := req.Request
	source := r.Path
	hooks, err := rebaseHooks(source, cfg)
	if err != nil {
		return res, "the hooks the run would run could not be listed: " + kitOneLine(err.Error()), nil
	}
	if base := os.Getenv("GIT_REPLACE_REF_BASE"); base != "" && strings.TrimSuffix(base, "/") != "refs/replace" {
		return res, fmt.Sprintf("GIT_REPLACE_REF_BASE is %s: the replay copies the replacements under refs/replace only; unset it", base), nil
	}
	for _, h := range hooks {
		res.Hooks = append(res.Hooks, h.name)
	}
	made, cleanup, err := tempDir("wt-sync-look-*")
	if err != nil {
		return res, "", err
	}
	defer cleanup()
	root, err := filepath.EvalSymlinks(made)
	if err != nil {
		return res, "", err
	}
	defer git.Confine(root)()
	repo := filepath.Join(root, "repo")
	if refusal, err = buildScratch(source, repo, r); err != nil || refusal != "" {
		if err != nil {
			err = fmt.Errorf("the scratch repository could not be made: %w", err)
		}
		return res, refusal, err
	}
	if refusal, err = sameFolds(cfg, repo, r, req.Folds); err != nil || refusal != "" {
		return res, refusal, err
	}
	l := &checkLook{report: res, fixups: map[string][]string{}, folded: map[string]bool{}, root: root, made: made, origins: map[string]string{}, onLogs: req.Logs}
	l.readFolds(req.Folds)
	r.Path, r.look = repo, l
	if r.Epoch == 0 {
		r.Epoch = time.Now().Unix()
	}
	done, err := Rebase(repo, cfg, r, progress)
	for _, h := range hooks {
		if h.refuses || h.commits && l.committed {
			res.Blocking = append(res.Blocking, h.name)
		}
	}
	if err != nil {
		return res, "", err
	}
	if h := done.Left; h != nil {
		res.Conflict = fmt.Sprintf("the replay stopped at %s %q on a conflict that is yours (%s): the stops after it were not reached",
			git.ShortID(h.Commit, 7), h.Subject, strings.Join(h.Left, ", "))
	}
	return res, "", nil
}

// checkLook is what a look does differently from a run. The methods the driver
// calls are safe on a nil one, a run's: they do nothing and decide as a run.
type checkLook struct {
	report *LineLook
	fixups map[string][]string
	// folded is the commits of the line a fold takes into another.
	folded map[string]bool
	// root holds the scratch repository and the snapshots; made is its name
	// as registered for removal.
	root, made string
	snapshots  int
	// origins names the commit of the line each recommitted one was.
	origins map[string]string
	// committed is whether a per-layer step came to commit, which would run
	// the hooks of a commit.
	committed bool
	// layerStep is the checkout as it was before the per-layer step running.
	layerStep *snapshot
	// output is what the check running has printed.
	output bytes.Buffer
	logs   string
	logged int
	onLogs func(string)
	// dirty is why a later step runs on a checkout that was not put back.
	dirty string
}

// stopsAtFailedCheck is whether the rebase ends at a check that failed. A look
// goes on, to find the stops after it.
func (l *checkLook) stopsAtFailedCheck() bool { return l == nil }

// stopsAtFailedCleanup is whether the rebase ends where a failed step's output
// could not be taken out of the worktree. A look goes on: it puts the checkout
// back from its snapshot.
func (l *checkLook) stopsAtFailedCleanup() bool { return l == nil }

// keepMergesInScratch has the merges of conflicts make their directories under
// the scratch root.
func (l *checkLook) keepMergesInScratch(conflicts []Conflict) {
	if l == nil {
		return
	}
	for i := range conflicts {
		conflicts[i].helpers = l.root
	}
}

// visit records a visit for the commit of the line target, every step of
// steps not run yet; nil with no step.
func (l *checkLook) visit(d *driver, kind, target, layer string, steps []EachCommit) (*LookVisit, error) {
	if l == nil || len(steps) == 0 {
		return nil, nil
	}
	v := &LookVisit{Kind: kind, Target: target, Layer: layer}
	if target != "" {
		v.Fixups = l.fixups[target]
		if n := d.layerOfCommit(target); n > 0 {
			v.Layer = d.layerName(n)
		}
		var err error
		if v.TargetSubject, err = d.git("log", "-1", "--format=%s", target); err != nil {
			return nil, err
		}
	}
	for _, s := range steps {
		v.Steps = append(v.Steps, LookStep{Run: s.Run, Result: LookNotRun})
	}
	l.report.Visits = append(l.report.Visits, v)
	return v, nil
}

// visitRecheck is visit for the replayed commit c, checked again after the
// running per-layer step folded.
func (l *checkLook) visitRecheck(d *driver, c string, steps []EachCommit) (*LookVisit, error) {
	if l == nil {
		return nil, nil
	}
	target, err := l.original(d, c)
	if err != nil {
		return nil, err
	}
	branch := ""
	if n, _, err := d.layerAt(); err == nil && n > 0 {
		branch = d.layerName(n)
	}
	v, err := l.visit(d, LookRecheck, target, branch, steps)
	if err != nil || v == nil {
		return v, err
	}
	v.AfterStep = l.layerStep.run
	if target == "" {
		v.TargetSubject, err = d.git("log", "-1", "--format=%s", c)
	}
	return v, err
}

// owed records that step i of v is owed for why.
func (l *checkLook) owed(v *LookVisit, i int, why string) {
	if l != nil {
		l.result(&v.Steps[i], LookOwed, why)
	}
}

// checkOutput is where the check about to run writes the whole of what it
// prints; nil for a run.
func (l *checkLook) checkOutput() io.Writer {
	if l == nil {
		return nil
	}
	l.output.Reset()
	return &l.output
}

// stepRan records what step i of v came to, which wrote to checkOutput.
func (l *checkLook) stepRan(v *LookVisit, i int, why string) {
	if l == nil {
		return
	}
	s := &v.Steps[i]
	result := LookPass
	if why != "" {
		result = LookFail
	}
	l.result(s, result, why)
	if s.Result == LookFail {
		s.Log = l.log(v.Target, s.Run, l.output.Bytes())
	}
}

// startLayerStep snapshots the checkout ahead of the per-layer step run, which
// a recheck then names as the step it follows.
func (l *checkLook) startLayerStep(d *driver, head, run string) {
	if l != nil {
		l.layerStep = l.snapshotCheckout(d, head, run)
	}
}

// recordLayerStep records a per-layer step that failed or is owed.
func (l *checkLook) recordLayerStep(r LayerStep) {
	if l == nil || !r.Owed() {
		return
	}
	result := LookOwed
	if r.Result == LayerFailed {
		result = LookFail
	}
	s := LookStep{Run: r.Step.Run}
	l.result(&s, result, r.Why)
	v := &LookVisit{Kind: LookLayerStep, Layer: r.Branch, Steps: []LookStep{s}}
	l.report.Visits = append(l.report.Visits, v)
	if s.Result == LookFail {
		v.Steps[0].Log = l.log("", r.Step.Run, []byte(strings.TrimSpace(r.Output+"\n"+r.Why)+"\n"))
	}
}

// endLayerStep puts the checkout back as it was before the per-layer step r
// where r failed, and drops the snapshot of one that did not.
func (l *checkLook) endLayerStep(d *driver, r LayerStep) {
	switch {
	case l == nil || !r.Ran:
	case r.Result == LayerFailed:
		l.putBackCheckout(d, l.layerStep)
	default:
		l.dropSnapshot(l.layerStep)
	}
}

// committing notes that a per-layer step came to commit.
func (l *checkLook) committing() {
	if l != nil {
		l.committed = true
	}
}

// recommitted notes that each of now is the commit of the same place in was.
func (l *checkLook) recommitted(d *driver, now, was []string) error {
	if l == nil {
		return nil
	}
	origins := make([]string, len(was))
	for i, c := range was {
		var err error
		if origins[i], err = l.original(d, c); err != nil {
			return err
		}
	}
	for i, c := range now {
		l.origins[c] = origins[i]
	}
	return nil
}

func (l *checkLook) readFolds(f Folds) {
	into := map[string]string{}
	for _, p := range f.Pairs {
		into[p.Fixup], l.folded[p.Fixup] = p.Target, true
	}
	for _, p := range f.Pairs {
		target := p.Target
		for into[target] != "" {
			target = into[target]
		}
		l.fixups[target] = append(l.fixups[target], p.Fixup)
	}
	for _, m := range f.Moves {
		l.folded[m.Commit] = true
		l.fixups[m.Target] = append(l.fixups[m.Target], m.Commit)
	}
}

// result sets what step s came to, unless the checkout it ran on says nothing.
func (l *checkLook) result(s *LookStep, result, why string) {
	if l.dirty != "" {
		result, why = LookIndeterminate, l.dirty
	}
	s.Result, s.Why = result, why
}

// log keeps output in a file of its own, outside the scratch, and returns
// its path; "" where it could not, which the LineLook says.
func (l *checkLook) log(target, run string, output []byte) string {
	path, err := l.writeLog(target, run, output)
	if err != nil {
		l.report.Unlogged = append(l.report.Unlogged, fmt.Sprintf("the output of %q could not be kept: %v", run, err))
		return ""
	}
	return path
}

func (l *checkLook) writeLog(target, run string, output []byte) (string, error) {
	if l.logs == "" {
		dir, err := os.MkdirTemp("", "wt-sync-checks-*")
		if err != nil {
			return "", err
		}
		l.logs = dir
		if l.onLogs != nil {
			l.onLogs(dir)
		}
	}
	l.logged++
	label := strings.Map(func(r rune) rune {
		if r == '-' || r == '.' || r == '_' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' {
			return r
		}
		return '-'
	}, checkLabel(nil, EachCommit{Run: run}))
	if len(label) > 40 {
		label = label[:40]
	}
	name := fmt.Sprintf("%02d-%s.log", l.logged, label)
	if target != "" {
		name = fmt.Sprintf("%02d-%s-%s.log", l.logged, git.ShortID(target, 7), label)
	}
	path := filepath.Join(l.logs, name)
	return path, os.WriteFile(path, output, 0o644)
}

// original is the commit of the line the replayed commit c was; "" for one a
// per-layer step made.
func (l *checkLook) original(d *driver, c string) (string, error) {
	if o, ok := l.origins[c]; ok {
		return o, nil
	}
	dir, err := rebaseDir(d.req.Path)
	if err != nil {
		return "", err
	}
	rewritten, err := readRewritten(dir)
	if err != nil {
		return "", err
	}
	line := d.req.Stack.Line.Commits
	for _, r := range rewritten {
		if r.to == c && !l.folded[r.from] && slices.Contains(line, r.from) {
			return r.from, nil
		}
	}
	if slices.Contains(line, c) {
		return c, nil
	}
	return "", nil
}
