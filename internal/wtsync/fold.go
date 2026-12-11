package wtsync

import (
	"bytes"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/anlindstrom/wt/internal/atomicfile"
	"github.com/anlindstrom/wt/internal/git"
)

// LayerStep is what one per-layer step came to at the end of one layer: why
// it ran or not, and what became of its output.
type LayerStep struct {
	Layer, Layers int // from 1, bottom first, of how many
	Branch        string
	Step          Deferred
	Ran           bool
	Why           string
	Result        string
	// Owner is the commit the output was folded into, as rewritten, with
	// its subject; Commit the step's own commit at the layer's tip.
	Owner, OwnerSubject string
	Commit              string
	// Proof is ProofHeld for a fold whose trees were proved, or why it was
	// not; empty when nothing was folded.
	Proof   string
	Err     error
	Output  string
	Elapsed time.Duration
}

// Owed is whether the step is owed for this layer.
func (s LayerStep) Owed() bool { return s.Result == LayerOwed || s.Result == LayerFailed }

// What a per-layer step came to.
const (
	LayerUnchanged = "unchanged" // ran, and changed nothing
	LayerFolded    = "folded"    // its output folded into the layer's owner
	LayerCommitted = "committed" // its output committed at the layer's tip
	LayerSkipped   = "skipped"   // not due: no listed path changed in the layer
	// LayerUntouched: the run left the layer's tip as it was; the step did not run.
	LayerUntouched = "untouched"
	LayerOwed      = "owed"   // not run: a need did not answer, or it failed below
	LayerFailed    = "failed" // ran and failed, or its output could not be kept
	ProofHeld      = "held"
)

// layerStops is how the run stops at the end of each layer: whether it
// does, and whether the list ends in a stop of its own.
func (d *driver) layerStops() (stops, tail bool) {
	if len(d.layerSteps()) == 0 {
		return false, false
	}
	if d.req.Stack == nil {
		return true, true
	}
	l := d.req.Stack.Line
	top := 0
	if n := len(l.Layers); n > 0 {
		top = l.Layers[n-1].Count
	}
	return true, len(l.Commits) > top
}

// layerSteps is the per-layer steps this rebase runs.
func (d *driver) layerSteps() []Deferred {
	var out []Deferred
	for _, s := range d.cfg.LayerSteps() {
		if d.req.Steps == nil || d.req.Steps[s.Run] {
			out = append(out, s)
		}
	}
	return out
}

// segments is how many layers the stops cover: the stack's layers and the
// line's own commits above them, or the one branch.
func (d *driver) segments() int {
	if d.req.Stack == nil {
		return 1
	}
	_, tail := d.layerStops()
	n := len(d.req.Stack.Line.Layers)
	if tail {
		n++
	}
	return n
}

// segment is layer n's branch and its tip before the rebase.
func (d *driver) segment(n int) (branch, old string) {
	if d.req.Stack == nil {
		return d.req.Branch, d.old
	}
	l := d.req.Stack.Line
	if n <= len(l.Layers) {
		return l.Layers[n-1].Branch, l.Layers[n-1].Tip
	}
	return l.Branch, l.Head
}

// layerAt reports whether the break the sequencer stopped at is the end of
// a layer, and which: the next command is that layer's update-ref, or, for
// the last layer of a list that ends in a stop, there is none.
func (d *driver) layerAt() (int, bool, error) {
	stops, tail := d.layerStops()
	if !stops {
		return 0, false, nil
	}
	dir, err := rebaseDir(d.req.Path)
	if err != nil {
		return 0, false, err
	}
	todo, err := readList(dir, "git-rebase-todo")
	if err != nil && !os.IsNotExist(err) {
		return 0, false, err
	}
	for _, line := range strings.Split(string(todo), "\n") {
		f := strings.Fields(line)
		if len(f) == 0 || strings.HasPrefix(f[0], "#") || isForkMark(f) {
			continue
		}
		if f[0] != "update-ref" || len(f) < 2 || d.req.Stack == nil {
			return 0, false, nil
		}
		prefix := StackMapPrefix + strconv.FormatInt(d.req.Epoch, 10) + "/"
		n, ok := layerNumber(f[1], prefix)
		return n, ok, nil
	}
	if !tail {
		return 0, false, nil
	}
	return d.segments(), true, nil
}

// layerNumber is the layer a marker ref of the run names, by its prefix.
func layerNumber(ref, prefix string) (int, bool) {
	if !strings.HasPrefix(ref, prefix) {
		return 0, false
	}
	n, err := strconv.Atoi(strings.TrimPrefix(ref, prefix))
	return n, err == nil && n > 0
}

// layerStartPath is where the run notes the commit each layer above the
// first starts from, in the sequencer's own directory, for a resume.
func layerStartPath(wtPath string) (string, error) {
	dir, err := rebaseDir(wtPath)
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "wt-sync-layer-start"), nil
}

// layerStarts is the note: the commit each layer noted so far starts after.
func layerStarts(wtPath string) (map[int]string, error) {
	path, err := layerStartPath(wtPath)
	if err != nil {
		return nil, err
	}
	b, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	starts := map[int]string{}
	for _, line := range strings.Split(string(b), "\n") {
		at, sha, ok := strings.Cut(strings.TrimSpace(line), " ")
		if n, err := strconv.Atoi(at); ok && err == nil {
			starts[n] = sha
		}
	}
	return starts, nil
}

// layerStart is the commit layer n's replayed commits start after: what the
// rebase is onto for the first layer, and for one above it where the layer
// below ended, as its stop noted it. A layer above the first with no note
// is an error: read as "onto", its commits would be every commit replayed
// so far.
func (d *driver) layerStart(n int) (string, error) {
	if n <= 1 {
		return d.git("rev-parse", "--verify", d.req.Onto+"^{commit}")
	}
	starts, err := layerStarts(d.req.Path)
	if err != nil {
		return "", fmt.Errorf("where layer %d starts could not be read: %w", n, err)
	}
	sha, ok := starts[n]
	if !ok {
		return "", fmt.Errorf("where layer %d starts was not noted: the end of layer %d did not run in this rebase", n, n-1)
	}
	return sha, nil
}

// noteLayerStart adds layer n's start to the note, keeping the layers
// below: a layer end run again after an interrupt reads its own.
func (d *driver) noteLayerStart(n int, sha string) error {
	path, err := layerStartPath(d.req.Path)
	if err != nil {
		return err
	}
	starts, err := layerStarts(d.req.Path)
	if err != nil {
		return err
	}
	starts[n] = sha
	var note strings.Builder
	for _, at := range slices.Sorted(maps.Keys(starts)) {
		fmt.Fprintf(&note, "%d %s\n", at, starts[at])
	}
	return atomicfile.WriteDurable(path, []byte(note.String()))
}

// atLayerEnd runs the per-layer steps at the end of layer n, HEAD that
// layer's new tip, and leaves HEAD at the tip the rest of the rebase
// replays onto: the folded one, or the step's commit, or as it was.
func (d *driver) atLayerEnd(n int) error {
	total := d.segments()
	branch, old := d.segment(n)
	start, err := d.layerStart(n)
	if err != nil {
		return err
	}
	head, err := d.git("rev-parse", "HEAD")
	if err != nil {
		return err
	}
	// The layer's commits are read again before each step: a fold rewrites
	// them, and the next step folds into them as rewritten.
	touched := map[string][]string{}
	layerCommits := func() ([]string, error) {
		out, err := d.git("rev-list", "--reverse", start+"..HEAD")
		if err != nil || out == "" {
			return nil, err
		}
		commits := strings.Fields(out)
		for _, c := range commits {
			if _, ok := touched[c]; ok {
				continue
			}
			paths, err := pathsOfCommit(d.req.Path, c)
			if err != nil {
				return nil, err
			}
			touched[c] = paths
		}
		return commits, nil
	}
	commits, err := layerCommits()
	if err != nil {
		return err
	}
	changed, err := ChangedPaths(d.req.Path, old, head)
	if err != nil {
		return err
	}
	for _, c := range commits {
		changed = append(changed, touched[c]...)
	}
	d.layerHead = head
	dropped, err := d.planEmptied(n, commits)
	if err != nil {
		return err
	}
	final := n == total
	sameTip := n <= d.unchangedLayers() && head == old && !d.layerDebt(n)
	skippedHere := false
	for _, step := range d.layerSteps() {
		if step.Each != EachLayer && !final {
			continue
		}
		r := LayerStep{Layer: n, Layers: total, Branch: branch, Step: step}
		// For a look, the checkout and HEAD ahead of a step that runs.
		var snap *snapshot
		var before string
		switch below, failed := d.stepFailed[step.Run]; {
		case sameTip:
			r.Result, r.Why = LayerUntouched, "the run left this layer's tip as it was; the step did not run"
			skippedHere = true
		case failed:
			r.Result, r.Why = LayerOwed, fmt.Sprintf("not run: it failed at layer %d (%s)", below, d.layerName(below))
		case !d.req.ForceSteps && len(step.Paths) > 0 && !anyMatches(step.Paths, changed) && !d.owedBefore(step.Run, branch):
			r.Result, r.Why = LayerSkipped, "no listed path changed in this layer"
		case d.unavailable(step.Needs) != "":
			r.Result, r.Why = LayerOwed, "not run: "+d.unavailable(step.Needs)
		default:
			now, err := layerCommits()
			if err != nil {
				return err
			}
			if l := d.req.look; l != nil {
				if before, err = d.git("rev-parse", "HEAD"); err != nil {
					return err
				}
				snap = l.before(d)
			}
			if err := d.runLayerStep(&r, now, touched); err != nil {
				if errors.Is(err, errUnsaved) {
					// The steps of this layer, and their checks, are run
					// again from where it started.
					uerr := d.undoFolding()
					_, rerr := d.git("reset", "-q", "--hard", head)
					return errors.Join(err, uerr, rerr)
				}
				// A look records a step that failed whatever cleaning
				// up after it came to, and puts the checkout back itself.
				if d.req.look == nil || r.Result != LayerFailed {
					return err
				}
			}
		}
		if r.Owed() {
			r.Err = cmpErr(r.Err, r.Why)
			if _, ok := d.stepFailed[step.Run]; !ok {
				d.stepFailed[step.Run] = n
			}
		}
		d.logLayerStep(r)
		d.res.LayerSteps = append(d.res.LayerSteps, r)
		if l := d.req.look; l != nil {
			l.layerStep(r)
			switch {
			case before == "":
			case r.Result == LayerFailed:
				l.restore(d, snap, before, step.Run)
			default:
				l.drop(snap)
			}
		}
	}
	if skippedHere {
		d.noteUntouched(n)
	}
	tip, err := d.git("rev-parse", "HEAD")
	if err != nil {
		return err
	}
	// Where the layer's tip is not the commit the plan named, the plan
	// follows it: the step committed there, the planned tip was left empty
	// by a fold below, or the layer has no commit of its own and ends on a
	// tip the layer below moved.
	moved := d.made[tip] || dropped > 0 || (len(commits) == 0 && d.subjectMoved)
	if moved && n <= len(d.res.Layers) {
		subject, err := d.git("log", "-1", "--format=%s", tip)
		if err != nil {
			return err
		}
		d.res.Layers[n-1].Subject = subject
		d.res.Layers[n-1].StepEnd, d.res.Layers[n-1].StepTip = true, tip
	}
	d.subjectMoved = moved
	if err := d.forgetFolding(); err != nil {
		return err
	}
	return d.noteLayerStart(n+1, tip)
}

// planEmptied takes out of the plan of layer n, and of every layer above,
// the picks of layer n that git dropped as empty because a fold below
// already carries them: as many as the layer's own commits that changed
// nothing but per-layer steps' paths. Any other shortfall is left for
// CheckLayers to refuse.
func (d *driver) planEmptied(n int, commits []string) (int, error) {
	if d.req.Stack == nil || n > len(d.res.Layers) {
		return 0, nil
	}
	if d.planned == nil {
		for _, p := range d.res.Layers {
			d.planned = append(d.planned, p.Expect)
		}
	}
	want := d.planned[n-1]
	if n > 1 {
		want -= d.planned[n-2]
	}
	dropped := want - len(commits)
	if dropped <= 0 {
		return 0, nil
	}
	l := d.req.Stack.Line
	from := 0
	if n > 1 {
		from = l.Layers[n-2].Count
	}
	var paths []string
	for _, s := range d.layerSteps() {
		paths = append(paths, s.Paths...)
	}
	only := 0
	for _, c := range l.Commits[from:l.Layers[n-1].Count] {
		touched, err := pathsOfCommit(d.req.Path, c)
		if err != nil {
			return 0, err
		}
		mine := len(touched) > 0
		for _, p := range touched {
			if !matchesAny(paths, p) {
				mine = false
			}
		}
		if mine {
			only++
		}
	}
	if only < dropped {
		return 0, nil
	}
	for i := n - 1; i < len(d.res.Layers); i++ {
		d.res.Layers[i].Expect -= dropped
	}
	d.res.Layers[n-1].Stepped += dropped
	if d.log != nil {
		fmt.Fprintf(d.log, "  · layer %d/%d %s: %s left empty: the folds below carry %s\n", n, d.segments(), d.layerName(n),
			plural(dropped, "commit"), map[bool]string{true: "it", false: "them"}[dropped == 1])
	}
	return dropped, nil
}

func plural(n int, what string) string {
	if n == 1 {
		return "1 " + what
	}
	return strconv.Itoa(n) + " " + what + "s"
}

func cmpErr(err error, why string) error {
	if err != nil {
		return err
	}
	return errors.New(why)
}

// layerName is layer n's branch, for a message.
func (d *driver) layerName(n int) string {
	b, _ := d.segment(n)
	return b
}

// runLayerStep runs step r.Step at HEAD, the end of a layer whose replayed
// commits are commits, and keeps its output: folded into the owner, or
// committed, or refused. Anything not kept is taken out of the worktree, so
// the rebase goes on from HEAD as it was. The error return is for git
// failing; a step's own failure is in r.
func (d *driver) runLayerStep(r *LayerStep, commits []string, touched map[string][]string) error {
	step := r.Step
	head, err := d.git("rev-parse", "HEAD")
	if err != nil {
		return err
	}
	if d.log != nil {
		fmt.Fprintf(d.log, "  ▸ step %s layer %d/%d %s\n", step.Run, r.Layer, r.Layers, r.Branch)
	}
	r.Ran = true
	if d.req.look != nil {
		d.req.look.step = step.Run
	}
	r.Why = "a listed path changed in this layer"
	if d.req.ForceSteps {
		r.Why = "asked for"
	}
	already, _, err := d.stepOutput(step.Paths, nil)
	if err != nil {
		return err
	}
	var failed error
	r.Output, r.Elapsed, failed = runStep(d.req.Path, step.Run, DeferTimeout)
	d.res.Timings.Add(TimedStep, step.Run, fmt.Sprintf("layer %d/%d %s", r.Layer, r.Layers, r.Branch), r.Elapsed)
	files, outside, err := d.stepOutput(step.Paths, already)
	if err != nil {
		return err
	}
	if failed != nil {
		return d.refuseStep(r, head, files, failed.Error())
	}
	if len(outside) > 0 {
		return d.refuseStep(r, head, files, "changed tracked files outside its paths: "+strings.Join(outside, ", "))
	}
	if len(files) == 0 {
		r.Result = LayerUnchanged
		return nil
	}
	owner := -1
	for i, c := range commits {
		if len(step.Paths) > 0 && anyMatches(step.Paths, touched[c]) {
			owner = i
		}
	}
	switch {
	case step.Fold == FoldOwner && owner >= 0:
		return d.foldInto(r, commits[owner:], files, head)
	case step.Commit != "":
		return d.commitStep(r, head, files)
	case step.Fold == FoldOwner:
		return d.refuseStep(r, head, files, "no commit of the layer changed its paths, and it declares no commit")
	default:
		return d.refuseStep(r, head, files, "left tracked changes but declares no commit")
	}
}

// refuseStep fails step r for why and takes its output, files, out of the
// worktree, with HEAD back at head.
func (d *driver) refuseStep(r *LayerStep, head string, files []string, why string) error {
	r.Result, r.Why = LayerFailed, why
	return d.backTo(head, files)
}

// commitStep commits files, the output of step r at HEAD head, and checks the
// commit again.
func (d *driver) commitStep(r *LayerStep, head string, files []string) error {
	if _, err := d.git(append([]string{"--literal-pathspecs", "add", "-A", "--"}, files...)...); err != nil {
		return err
	}
	if d.req.look != nil {
		d.req.look.committed = true
	}
	if err := d.noteCommitting(head, r.Step.Commit); err != nil {
		return err
	}
	if _, err := d.git("commit", "--no-gpg-sign", "-q", "-m", r.Step.Commit); err != nil {
		return errors.Join(d.refuseStep(r, head, files, "commit failed: "+kitOneLine(err.Error())), d.forgetCommitting())
	}
	sha, err := d.git("rev-parse", "HEAD")
	if err != nil {
		return err
	}
	if err := d.noteCommitted(sha); err != nil {
		return err
	}
	ran, f, err := d.recheckFold([]string{sha}, files, nil)
	if err != nil {
		return err
	} else if f != nil {
		return d.refuseStep(r, head, files, fmt.Sprintf("the check %q failed at the step's commit: %s", f.Step, f.Err))
	}
	for _, c := range ran {
		if err := d.noteCheck(c); err != nil {
			return err
		}
	}
	d.made[sha] = true
	r.Result, r.Commit = LayerCommitted, sha
	for i := r.Layer - 1; i < len(d.res.Layers); i++ {
		d.res.Layers[i].Expect++
	}
	return nil
}

func kitOneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

// stepOutput is what a step left in the worktree: the files it changed
// under its paths, tracked or new, and the tracked files it changed outside
// them. A step with no paths owns every file. A file in before was there
// before the step ran, a person's own untracked file, and is not its output.
func (d *driver) stepOutput(paths, before []string) (files, outside []string, err error) {
	out, err := gitEnv(d.req.Path, nil, nil, "--no-optional-locks", "status", "--porcelain=v1", "-z", "--untracked-files=all")
	if err != nil {
		return nil, nil, fmt.Errorf("status could not be read: %w", err)
	}
	// A rename or a copy is two paths, and both ends are the step's doing:
	// one outside its paths is output outside them, whichever end it is.
	type change struct{ code, path string }
	var changes []change
	entries := strings.Split(out, "\x00")
	for i := 0; i < len(entries); i++ {
		e := entries[i]
		if len(e) < 4 {
			continue
		}
		code := e[:2]
		changes = append(changes, change{code, e[3:]})
		if (code[0] == 'R' || code[0] == 'C') && i+1 < len(entries) {
			i++
			changes = append(changes, change{code, entries[i]})
		}
	}
	for _, c := range changes {
		mine := len(paths) == 0 || matchesAny(paths, c.path)
		switch {
		case slices.Contains(before, c.path):
		case mine:
			if !slices.Contains(files, c.path) {
				files = append(files, c.path)
			}
		case c.code != "??":
			outside = append(outside, c.path)
		}
	}
	return files, outside, nil
}

// backTo puts the worktree back at head as the stop found it: tracked
// files reset, and the new files the step wrote, files, removed. Nothing
// else untracked is touched.
func (d *driver) backTo(head string, files []string) error {
	if _, err := d.git("reset", "-q", "--hard", head); err != nil {
		return err
	}
	if len(files) == 0 {
		return nil
	}
	_, err := d.git(append([]string{"--literal-pathspecs", "clean", "-fq", "--"}, files...)...)
	return err
}

// foldInto rewrites run, the owner and every commit of the layer after it,
// with files taken from the worktree, and moves HEAD to the rewritten tip.
// No commit after the owner touched the step's paths, so each keeps its own
// tree with those files replaced, and nothing can conflict. The proof comes
// before HEAD moves: the rewritten tip's tree is the worktree's, and outside
// the step's paths every rewritten commit has the tree of the one it
// replaces. A proof that fails puts HEAD back as the stop found it.
func (d *driver) foldInto(r *LayerStep, run, files []string, head string) error {
	gitDir, err := GitDir(d.req.Path)
	if err != nil {
		return err
	}
	index := filepath.Join(gitDir, "wt-sync-fold-index")
	defer func() { _ = os.Remove(index) }()
	env := []string{"GIT_INDEX_FILE=" + index}
	ig := func(args ...string) (string, error) { return gitEnv(d.req.Path, env, nil, args...) }
	if _, err := ig("read-tree", head); err != nil {
		return err
	}
	if _, err := ig(append([]string{"--literal-pathspecs", "add", "-A", "--"}, files...)...); err != nil {
		return err
	}
	worktree, err := ig("write-tree")
	if err != nil {
		return err
	}
	var info strings.Builder
	listed, err := gitEnv(d.req.Path, nil, nil, append([]string{"--literal-pathspecs", "ls-tree", "-r", "-z", "--full-tree", worktree, "--"}, files...)...)
	if err != nil {
		return err
	}
	present := map[string]bool{}
	for _, e := range strings.Split(listed, "\x00") {
		meta, p, ok := strings.Cut(e, "\t")
		if !ok {
			continue
		}
		f := strings.Fields(meta) // mode type sha
		present[p] = true
		fmt.Fprintf(&info, "%s %s\t%s\x00", f[0], f[2], p)
	}
	for _, p := range files {
		if !present[p] {
			fmt.Fprintf(&info, "0 %s\t%s\x00", strings.Repeat("0", len(head)), p)
		}
	}
	parent, err := d.git("rev-parse", run[0]+"^")
	if err != nil {
		return err
	}
	rewritten := make([]string, len(run))
	for i, c := range run {
		if _, err := ig("read-tree", c); err != nil {
			return err
		}
		if _, err := gitEnv(d.req.Path, env, strings.NewReader(info.String()), "update-index", "-z", "--index-info"); err != nil {
			return err
		}
		tree, err := ig("write-tree")
		if err != nil {
			return err
		}
		sha, err := recommit(d.req.Path, c, tree, parent, true)
		if err != nil {
			return err
		}
		rewritten[i], parent = sha, sha
	}
	tip := rewritten[len(rewritten)-1]
	refuse := func(why string) error {
		r.Proof = why
		return d.refuseStep(r, head, files, "the fold was not proved: "+why)
	}
	if tree, err := d.git("rev-parse", tip+"^{tree}"); err != nil {
		return err
	} else if tree != worktree {
		return refuse(fmt.Sprintf("the folded tip's tree %s is not the worktree's %s", git.ShortID(tree, 7), git.ShortID(worktree, 7)))
	}
	for i, c := range run {
		diff, err := ChangedPaths(d.req.Path, c, rewritten[i])
		if err != nil {
			return err
		}
		for _, p := range diff {
			if !matchesAny(r.Step.Paths, p) {
				return refuse(fmt.Sprintf("%s changed %s, outside the step's paths", git.ShortID(c, 7), p))
			}
		}
	}
	// A commit passed over as unchanged is a new one after this, and gets the
	// checks that were due at it.
	var replaced []string
	own := map[string][]int{}
	for i, c := range run {
		if passed, ok := d.passedOver[c]; ok {
			replaced, own[rewritten[i]] = append(replaced, c), passed.decls
		}
	}
	// Before HEAD moves: a resume of a fold cut short puts it back.
	if err := d.noteFolding(rewritten, replaced); err != nil {
		return err
	}
	if _, err := d.git("reset", "-q", "--hard", tip); err != nil {
		return err
	}
	d.foldTargets = nil
	if d.req.EachCommit == EachTargets && !d.resumed {
		if d.foldTargets, err = d.targetsAmong(run); err != nil {
			return err
		}
	}
	if d.req.look != nil {
		if err := d.req.look.recommitted(d, rewritten, run); err != nil {
			return err
		}
	}
	ran, f, err := d.recheckFold(rewritten, files, own)
	if err != nil {
		return err
	} else if f != nil {
		return refuse(fmt.Sprintf("the check %q failed at the folded %s: %s", f.Step, git.ShortID(f.Commit, 7), f.Err))
	}
	if d.recordsChecks() {
		d.res.Replay.recommitted(run, rewritten, ran)
		if err := d.saveChecks(); err != nil {
			return err
		}
	}
	if err := d.forgetPassedOver(replaced); err != nil {
		return err
	}
	subject, err := d.git("log", "-1", "--format=%s", rewritten[0])
	if err != nil {
		return err
	}
	if d.req.EachCommit == EachTargets && d.foldTargets != nil {
		// The fold recommitted run: the targets and the owner, which is one
		// too, are known by their new ids to the folds that come after.
		if d.targetShas == nil {
			d.targetShas = map[string]bool{}
		}
		for i, c := range rewritten {
			if i == 0 || d.foldTargets[i] {
				d.targetShas[c] = true
			}
		}
	}
	// A reorder's finish proof matches a step's commit under its new id.
	// A line with no order! commit keeps the ids it had.
	for i, c := range run {
		if d.req.reorder() == nil || !d.made[c] {
			continue
		}
		d.made[rewritten[i]] = true
		for k := range d.res.LayerSteps {
			if d.res.LayerSteps[k].Commit == c {
				d.res.LayerSteps[k].Commit = rewritten[i]
			}
		}
	}
	r.Result, r.Owner, r.OwnerSubject, r.Proof = LayerFolded, rewritten[0], subject, ProofHeld
	return nil
}

// recommit commits tree on parent with c's message, author and author date.
// keepCommitter keeps c's committer and its date too; without it the
// committer is whoever runs it, as in a rebase.
func recommit(dir, c, tree, parent string, keepCommitter bool) (string, error) {
	raw, err := gitEnv(dir, nil, nil, "cat-file", "commit", c)
	if err != nil {
		return "", err
	}
	_, message, _ := strings.Cut(raw, "\n\n")
	who, err := gitEnv(dir, nil, nil, "log", "-1", "--format=%an%x00%ae%x00%ad%x00%cn%x00%ce%x00%cd", "--date=raw", c)
	if err != nil {
		return "", err
	}
	f := strings.Split(who, "\x00")
	if len(f) != 6 {
		return "", fmt.Errorf("the author of %s could not be read", git.ShortID(c, 7))
	}
	env := []string{"GIT_AUTHOR_NAME=" + f[0], "GIT_AUTHOR_EMAIL=" + f[1], "GIT_AUTHOR_DATE=" + f[2]}
	if keepCommitter {
		env = append(env, "GIT_COMMITTER_NAME="+f[3], "GIT_COMMITTER_EMAIL="+f[4], "GIT_COMMITTER_DATE="+f[5])
	}
	return gitEnv(dir, env, strings.NewReader(message+"\n"), "commit-tree", "--no-gpg-sign", tree, "-p", parent, "-F", "-")
}

// recheckFold runs again, at every rewritten commit, the each_commit checks
// that read what the fold changed: one with no paths, or with one of files
// among them, and those own names for the commit. HEAD is the folded tip before
// and after. ran is what passed or is owed, for the caller to record once it
// keeps the rewrite.
func (d *driver) recheckFold(rewritten, files []string, own map[string][]int) (ran []FoldCheck, failed *CheckFailure, err error) {
	changed := d.cfg.calledBy(files)
	if len(changed) == 0 && len(own) == 0 || d.req.EachCommit == EachOff {
		return nil, nil, nil
	}
	switch d.req.EachCommit {
	case EachTips:
		// Only the layer's tip is a place a run under tips checks.
		rewritten = rewritten[len(rewritten)-1:]
	case EachTargets:
		// The places a run under targets checks: the fold targets (a commit a
		// fixup folded into, and the owner a step folded its output into) and
		// the tip.
		rewritten = d.targetsOf(rewritten)
	}
	tip := rewritten[len(rewritten)-1]
	defer func() {
		if _, rerr := d.git("reset", "-q", "--hard", tip); rerr != nil {
			ran, failed, err = nil, nil, errors.Join(err, fmt.Errorf("HEAD was not put back at the folded tip %s: %w", git.ShortID(tip, 7), rerr))
		}
	}()
	for _, c := range rewritten {
		decls := slices.Concat(changed, own[c])
		slices.Sort(decls)
		decls = slices.Compact(decls)
		steps := d.cfg.declared(decls)
		if len(steps) == 0 {
			continue
		}
		if _, err := d.git("reset", "-q", "--hard", c); err != nil {
			return nil, nil, err
		}
		var visit *LookVisit
		if l := d.req.look; l != nil {
			v, err := l.rechecked(d, c, steps)
			if err != nil {
				return nil, nil, err
			}
			visit = v
		}
		announced := false
		for i, s := range steps {
			note := FoldCheck{At: c, Decl: decls[i], Step: s.Run, Result: CheckPassed, Tip: atTips(d.req.EachCommit) && c == tip}
			why := d.unavailable(s.Needs)
			if why == "" {
				// A commit that predates the script owes the check.
				if why, err = d.scriptMissing(s.Run, c); err != nil {
					return nil, nil, err
				}
				if why != "" {
					d.uncheck(s.Run, why)
				}
			}
			if why != "" {
				d.lookOwed(visit, i, why)
				note.Result, note.Why = CheckOwed, why
				ran = append(ran, note)
				continue
			}
			if !announced && d.log != nil {
				announced = true
				fmt.Fprintf(d.log, "  ▸ recheck %s\n", git.ShortID(c, 7))
			}
			var full bytes.Buffer
			var snap *snapshot
			if l := d.req.look; l != nil {
				snap = l.before(d)
				s.full = &full
			}
			why, output, retried, took := runTimed(d.res.Timings, git.ShortID(c, 7)+" (recheck)", d.req.Path, s, EachCommitTimeout)
			logCheck(d.log, d.cfg, s, why, retried, took)
			if l := d.req.look; l != nil {
				l.ran(visit, i, why, full.Bytes())
				if why != "" {
					l.restore(d, snap, c, s.Run)
				} else {
					l.drop(snap)
				}
			}
			if why != "" {
				if d.log != nil {
					for _, line := range lastOutputLines(output, 5) {
						fmt.Fprintf(d.log, "    %s\n", line)
					}
				}
				return nil, &CheckFailure{Step: s.Run, Commit: c, Err: why, Output: output, Retried: retried}, nil
			}
			ran = append(ran, note)
		}
		d.res.Rechecked++
	}
	return ran, nil, nil
}

// pathsOfCommit is the paths commit c changes against its parent.
func pathsOfCommit(dir, c string) ([]string, error) {
	out, err := gitEnv(dir, nil, nil, "diff-tree", "--no-commit-id", "--name-only", "-r", "-z", "--root", c)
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

func (d *driver) logLayerStep(r LayerStep) {
	if d.log == nil {
		return
	}
	switch r.Result {
	case LayerSkipped:
		fmt.Fprintf(d.log, "  ⏭ step %s layer %d/%d %s: %s\n", r.Step.Run, r.Layer, r.Layers, r.Branch, r.Why)
	case LayerOwed:
		fmt.Fprintf(d.log, "  ✗ step %s layer %d/%d %s owed: %s\n", r.Step.Run, r.Layer, r.Layers, r.Branch, r.Why)
	case LayerFailed:
		fmt.Fprintf(d.log, "    ✗ owed: %s  %s\n", r.Why, FormatDuration(r.Elapsed))
		for _, l := range lastOutputLines(r.Output, 20) {
			fmt.Fprintf(d.log, "      %s\n", l)
		}
	case LayerUnchanged:
		fmt.Fprintf(d.log, "    ✓ nothing to fold  %s\n", FormatDuration(r.Elapsed))
	case LayerFolded:
		fmt.Fprintf(d.log, "    ✓ folded into %s %s  %s\n", git.ShortID(r.Owner, 7), r.OwnerSubject, FormatDuration(r.Elapsed))
	case LayerCommitted:
		fmt.Fprintf(d.log, "    ✓ no commit of the layer owns it: committed %s %s  %s\n", git.ShortID(r.Commit, 7), r.Step.Commit, FormatDuration(r.Elapsed))
	}
}

func lastOutputLines(s string, n int) []string {
	if s == "" {
		return nil
	}
	return strings.Split(tailLines(s, n), "\n")
}

// LayerState is what a rebase with per-layer steps has done at the layer
// stops so far, kept in the handover so that wt sync resume goes on from
// it: which steps the run takes and whether it gates them, the plan of each
// layer as the stops changed it, what each step came to at each layer, the
// layer each owed step failed at, and the commits the steps made.
type LayerState struct {
	Only         bool              `json:"only,omitempty"`
	Steps        []string          `json:"steps,omitempty"`
	ForceSteps   bool              `json:"forceSteps,omitempty"`
	Plans        []LayerPlan       `json:"plans,omitempty"`
	Planned      []int             `json:"planned,omitempty"`
	Results      []LayerStepRecord `json:"results,omitempty"`
	Failed       map[string]int    `json:"failed,omitempty"`
	Made         []string          `json:"made,omitempty"`
	SubjectMoved bool              `json:"subjectMoved,omitempty"`
}

// LayerStepRecord is a LayerStep as the handover keeps it.
type LayerStepRecord struct {
	Layer, Layers                            int
	Branch                                   string
	Step                                     Deferred
	Ran                                      bool
	Why, Result, Owner, OwnerSubject, Commit string
	Proof, Err, Output                       string
	Elapsed                                  time.Duration
}

// layerState is the driver's per-layer state, for a handover; nil when the
// rebase has no per-layer step and runs every step as a rebase does. The
// step selection and ForceSteps are kept for the steps after the rebase too.
func (d *driver) layerState() *LayerState {
	if stops, _ := d.layerStops(); !stops && d.req.Steps == nil && !d.req.ForceSteps {
		return nil
	}
	st := &LayerState{ForceSteps: d.req.ForceSteps, Plans: d.res.Layers, Planned: d.planned, Failed: d.stepFailed,
		SubjectMoved: d.subjectMoved}
	if d.req.Steps != nil {
		st.Only = true
		for s := range d.req.Steps {
			st.Steps = append(st.Steps, s)
		}
		slices.Sort(st.Steps)
	}
	for sha := range d.made {
		st.Made = append(st.Made, sha)
	}
	slices.Sort(st.Made)
	for _, r := range d.res.LayerSteps {
		rec := LayerStepRecord{Layer: r.Layer, Layers: r.Layers, Branch: r.Branch, Step: r.Step, Ran: r.Ran, Why: r.Why,
			Result: r.Result, Owner: r.Owner, OwnerSubject: r.OwnerSubject, Commit: r.Commit, Proof: r.Proof, Output: r.Output, Elapsed: r.Elapsed}
		if r.Err != nil {
			rec.Err = r.Err.Error()
		}
		st.Results = append(st.Results, rec)
	}
	return st
}

// StepSelection is the steps a resumed run takes, as Request.Steps names
// them: nil for every one.
func (s *LayerState) StepSelection() map[string]bool {
	if s == nil || !s.Only {
		return nil
	}
	set := map[string]bool{}
	for _, r := range s.Steps {
		set[r] = true
	}
	return set
}

// restoreLayers puts back what the stops before a handover did.
func (d *driver) restoreLayers(st *LayerState) {
	if st == nil {
		return
	}
	if st.Plans != nil {
		d.res.Layers = st.Plans
	}
	d.planned, d.subjectMoved = st.Planned, st.SubjectMoved
	for k, v := range st.Failed {
		d.stepFailed[k] = v
	}
	for _, sha := range st.Made {
		d.made[sha] = true
	}
	for _, r := range st.Results {
		s := LayerStep{Layer: r.Layer, Layers: r.Layers, Branch: r.Branch, Step: r.Step, Ran: r.Ran, Why: r.Why, Result: r.Result,
			Owner: r.Owner, OwnerSubject: r.OwnerSubject, Commit: r.Commit, Proof: r.Proof, Output: r.Output, Elapsed: r.Elapsed}
		if r.Err != "" {
			s.Err = errors.New(r.Err)
		}
		d.res.LayerSteps = append(d.res.LayerSteps, s)
	}
}
