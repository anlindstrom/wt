package wtsync

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/anlindstrom/wt/internal/atomicfile"
)

// A commit the run leaves as the very commit it was needs no check: its
// content, and everything below it, is what the last run, or the person, left.
// A layer left that way as a whole needs no per-layer step either.
// unchangedLayers says from the plan which layers those are.

// unchangedLayers is how many layers, from the bottom, the rest of this
// rebase leaves as they are: the rebase goes onto the line's own base, and
// the sequencer's list (what it has done and what it has left) picks the
// line's commits one by one in their own order, each with nothing folded
// into it. Zero when that cannot be told.
func (d *driver) unchangedLayers() int {
	if d.req.Stack == nil || d.req.ForceSteps || d.req.Edit != nil {
		return 0
	}
	l := d.req.Stack.Line
	if len(l.Commits) == 0 || l.Base == "" {
		return 0
	}
	// Whatever cannot be read leaves every layer as one to check.
	onto, err := d.git("rev-parse", "--verify", d.req.Onto+"^{commit}")
	if err != nil || onto != l.Base {
		return 0
	}
	dir, err := rebaseDir(d.req.Path)
	if err != nil {
		return 0
	}
	var cmds [][]string
	for _, name := range []string{"done", "git-rebase-todo"} {
		b, err := readList(dir, name)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return 0 // unreadable: not known
		}
		for _, line := range strings.Split(string(b), "\n") {
			if f := strings.Fields(line); len(f) > 0 && !strings.HasPrefix(f[0], "#") {
				cmds = append(cmds, f)
			}
		}
	}
	transparent := func(c string) bool { return c == "update-ref" || c == "break" || c == "exec" }
	// The line of a reorder is in its new order: what it picks below the
	// first commit that moved is all that stays.
	most := len(l.Commits)
	if o := d.req.reorder(); o != nil {
		most = o.Prefix
	}
	kept := 0
scan:
	for i, c := range cmds {
		switch {
		case transparent(c[0]):
		case c[0] == "pick" && len(c) >= 2 && kept < most && strings.HasPrefix(l.Commits[kept], c[1]):
			for _, next := range cmds[i+1:] {
				if transparent(next[0]) {
					continue
				}
				if next[0] == "fixup" || next[0] == "squash" {
					break scan
				}
				break
			}
			kept++
		default:
			break scan
		}
	}
	n := 0
	for _, ly := range l.Layers {
		if ly.Count > kept {
			return n
		}
		n++
	}
	if len(l.Commits) <= kept {
		n++
	}
	return n
}

// layerOfCommit is the layer, from 1, the line's commit sha is in, 0 when it
// is not on the line.
func (d *driver) layerOfCommit(sha string) int {
	l := d.req.Stack.Line
	at := slices.Index(l.Commits, sha)
	if at < 0 {
		return 0
	}
	for i, ly := range l.Layers {
		if at < ly.Count {
			return i + 1
		}
	}
	return len(l.Layers) + 1
}

// skipUnchanged says the check stop for sha has HEAD at a commit the run left
// as it was, which gets no check, the tip of a layer an owed step runs at
// aside. It records the commit where a check was due, before the rebase goes
// on, and notes a layer left as it was for the line the run prints once. Only a
// --stack run skips; wt sync steps replays a line to check it, so nothing is
// skipped there.
func (d *driver) skipUnchanged(sha string) (bool, error) {
	if d.req.Stack == nil || d.req.ForceSteps {
		return false, nil
	}
	head, err := d.git("rev-parse", "HEAD")
	if err != nil {
		return false, err
	}
	n := d.layerOfCommit(sha)
	if d.tipStop {
		kept, err := d.keptAtTip()
		if err != nil || !kept || d.owedRunsAt(n) {
			return false, err
		}
	} else if head != sha {
		return false, nil
	}
	// A resume runs again a check that started at the stop: it failed, or was
	// cut short. A stop no check started at is judged as any other.
	if d.recheck && (head == d.req.HandedCheck || d.startedAt(sha)) {
		return false, nil
	}
	if n > 0 && n <= d.unchangedLayers() && !d.layerDebt(n) {
		if _, old := d.segment(n); !d.tipStop || head == old {
			d.noteUntouched(n)
		}
	}
	decls, err := d.dueAt(sha, false)
	if err != nil {
		return false, err
	}
	passed := passedUncounted
	for _, s := range d.cfg.declared(decls) {
		absent, err := scriptAbsent(d.req.Path, head, s.Run)
		if err != nil {
			return false, err
		}
		if absent {
			continue
		}
		switch NeedsKnown(s.Needs, d.req.Answered, slices.Collect(maps.Keys(d.req.Unavailable))) {
		case NeedsAnswered:
			passed = passedCounted
		case NeedsNotAsked:
			if passed != passedCounted {
				passed = passedUnknown
			}
		}
	}
	return true, d.notePassedOver(head, passedCommit{passed, decls})
}

// What is known of the needs of a step.
const (
	// NeedsAnswered is every need probed and there, or no need at all.
	NeedsAnswered = iota
	// NeedsMissing is a need that did not answer.
	NeedsMissing
	// NeedsNotAsked is a need nothing the run may do has, so none probed it.
	NeedsNotAsked
)

// NeedsKnown is what the probes that answered and those that did not say of
// needs.
func NeedsKnown(needs, answered, missing []string) int {
	known := NeedsAnswered
	for _, n := range needs {
		switch {
		case slices.Contains(missing, n):
			return NeedsMissing
		case !slices.Contains(answered, n):
			known = NeedsNotAsked
		}
	}
	return known
}

// keptAtTip says the layer ending at HEAD has a commit of its own there, one
// the branch already had before the run.
func (d *driver) keptAtTip() (bool, error) {
	survived, err := d.layerSurvived()
	if err != nil || !survived {
		return false, err
	}
	fresh, err := d.git("rev-list", "--max-count=1", "HEAD", "--not", d.old)
	return fresh == "", err
}

// owedRunsAt says a step the last run left owed at layer n's branch runs at
// the end of that layer in this one.
func (d *driver) owedRunsAt(n int) bool {
	if n == 0 {
		return false
	}
	branch, _ := d.segment(n)
	for _, s := range d.layerSteps() {
		if s.Each != EachLayer && n != d.segments() {
			continue
		}
		if _, failed := d.stepFailed[s.Run]; !failed && d.owedBefore(s.Run, branch) && d.unavailable(s.Needs) == "" {
			return true
		}
	}
	return false
}

// anyOwed says the last run left a step owed, or what it left cannot be read.
func (d *driver) anyOwed() bool {
	d.owedBefore("", "")
	return d.owedUnknown || len(d.owedSet) > 0
}

// startedPath names the last stop a check started at, in the sequencer's own
// directory.
func startedPath(wtPath string) (string, error) {
	dir, err := rebaseDir(wtPath)
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "wt-sync-checking"), nil
}

// noteStarted records it where a run reads it: one that may pass a commit over.
func (d *driver) noteStarted(sha string) error {
	if d.req.Stack == nil || d.req.ForceSteps {
		return nil
	}
	path, err := startedPath(d.req.Path)
	if err != nil {
		return err
	}
	return atomicfile.WriteDurable(path, []byte(sha+"\n"))
}

// startedAt says a check started at the stop for sha. What cannot be read may
// have, so the check runs.
func (d *driver) startedAt(sha string) bool {
	path, err := startedPath(d.req.Path)
	if err != nil {
		return true
	}
	b, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return false
	}
	return err != nil || strings.TrimSpace(string(b)) == sha
}

// passedCommit is a commit passed over as unchanged: what it counts as, and
// the each_commit declarations that were due at it.
type passedCommit struct {
	what  string
	decls []int
}

func (c passedCommit) line(sha string) string {
	decls := make([]string, len(c.decls))
	for i, j := range c.decls {
		decls[i] = strconv.Itoa(j)
	}
	return sha + " " + c.what + " " + strings.Join(decls, ",")
}

// readPassed is the commit and what a line says of it.
func readPassed(line string) (string, passedCommit, bool) {
	f := strings.Fields(line)
	if len(f) < 2 {
		return "", passedCommit{}, false
	}
	c := passedCommit{what: f[1]}
	if len(f) > 2 {
		for _, s := range strings.Split(f[2], ",") {
			if j, err := strconv.Atoi(s); err == nil {
				c.decls = append(c.decls, j)
			}
		}
	}
	return f[0], c, true
}

// What a commit passed over as unchanged counts as.
const (
	// passedCounted would have been checked had the run changed it.
	passedCounted = "counted"
	// passedUnknown would have been, if a need nobody probed is there.
	passedUnknown = "unknown"
	// passedUncounted has no check that could have run.
	passedUncounted = "uncounted"
)

// passedOverPath is where the run keeps the commits it passed over as
// unchanged, in the sequencer's own directory, so that they outlive a
// handover or an interrupt of the first run. A resume keeps them in the run's
// record as well, which outlives the rebase.
func passedOverPath(wtPath string) (string, error) {
	dir, err := rebaseDir(wtPath)
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "wt-sync-unchanged"), nil
}

// loadPassedOver reads what an earlier run of this rebase passed over: with
// busy from the rebase in progress, otherwise from the run's record, the rebase
// being over.
func (d *driver) loadPassedOver(busy bool) error {
	var lines []string
	if busy {
		path, err := passedOverPath(d.req.Path)
		if err != nil {
			return err
		}
		b, err := os.ReadFile(path)
		if err != nil && !os.IsNotExist(err) {
			return err
		}
		lines = strings.Split(string(b), "\n")
	} else if d.req.Epoch != 0 {
		rec, ok, err := ReadStackRecord(d.mainRoot, d.req.Epoch)
		if err != nil {
			return err
		}
		if ok {
			lines = rec.PassedOver
		}
	}
	for _, line := range lines {
		if sha, c, ok := readPassed(line); ok {
			d.keepPassedOver(sha, c)
		}
	}
	if !busy || len(d.passedOver) == 0 {
		return nil
	}
	// The record has them before this resume can finish the rebase.
	return d.savePassedOver()
}

func (d *driver) keepPassedOver(sha string, c passedCommit) {
	if d.passedOver == nil {
		d.passedOver = map[string]passedCommit{}
	}
	d.passedOver[sha] = c
	d.res.PassedOver = d.passedLines()
}

func (d *driver) passedLines() []string {
	lines := []string{}
	for _, sha := range slices.Sorted(maps.Keys(d.passedOver)) {
		lines = append(lines, d.passedOver[sha].line(sha))
	}
	return lines
}

// notePassedOver records sha before the rebase goes on past it.
func (d *driver) notePassedOver(sha string, c passedCommit) error {
	if had, ok := d.passedOver[sha]; ok && had.line(sha) == c.line(sha) {
		return nil
	}
	d.keepPassedOver(sha, c)
	return d.savePassedOver()
}

// forgetPassedOver takes out the commits of shas, which the run has rewritten
// since it passed them over.
func (d *driver) forgetPassedOver(shas []string) error {
	n := len(d.passedOver)
	for _, sha := range shas {
		delete(d.passedOver, sha)
	}
	if len(d.passedOver) == n {
		return nil
	}
	return d.savePassedOver()
}

func (d *driver) savePassedOver() error {
	lines := d.passedLines()
	d.res.PassedOver = lines
	path, err := passedOverPath(d.req.Path)
	if err != nil {
		return err
	}
	if err := atomicfile.WriteDurable(path, []byte(strings.Join(lines, "\n")+"\n")); err != nil {
		return err
	}
	if !d.keep || d.req.Epoch == 0 {
		// The first run's record is its caller's to write.
		return nil
	}
	rec, ok, err := ReadStackRecord(d.mainRoot, d.req.Epoch)
	if err != nil || !ok {
		return err
	}
	rec.PassedOver = lines
	return WriteStackRecord(d.mainRoot, rec)
}

// UncheckedLine is the look's and the run's line for n commits that would have
// been checked had the run changed them; atLeast where there may be more.
func UncheckedLine(n int, atLeast bool) string {
	switch {
	case !atLeast:
		return plural(n, "unchanged commit") + " not checked"
	case n == 0:
		return "unchanged commits not checked, none counted: their needs were not probed"
	}
	return "at least " + plural(n, "unchanged commit") + " not checked"
}

func (d *driver) noteUntouched(n int) {
	if d.untouched == nil {
		d.untouched = map[int]bool{}
	}
	d.untouched[n] = true
}

// sayUnchanged prints, as the run ends or hands over, the layers noted as left
// as they were, with nothing run at them, and how many unchanged commits of the
// whole run went unchecked.
func (d *driver) sayUnchanged() {
	d.sayUntouched()
	counted, unknown := 0, false
	for _, c := range d.passedOver {
		switch c.what {
		case passedCounted:
			counted++
		case passedUnknown:
			unknown = true
		}
	}
	if d.log != nil && (counted > 0 || unknown) {
		fmt.Fprintf(d.log, "  ⏭ %s\n", UncheckedLine(counted, unknown))
	}
}

// sayUntouched names the layers noted.
func (d *driver) sayUntouched() {
	if len(d.untouched) == 0 {
		return
	}
	var layers []int
	for n := range d.untouched {
		layers = append(layers, n)
	}
	slices.Sort(layers)
	d.untouched = nil
	if d.log == nil {
		return
	}
	var runs []string
	for i := 0; i < len(layers); {
		j := i
		for j+1 < len(layers) && layers[j+1] == layers[j]+1 {
			j++
		}
		if i == j {
			runs = append(runs, strconv.Itoa(layers[i]))
		} else {
			runs = append(runs, fmt.Sprintf("%d-%d", layers[i], layers[j]))
		}
		i = j + 1
	}
	what, its := "layer", "its"
	if len(layers) > 1 {
		what, its = "layers", "their"
	}
	fmt.Fprintf(d.log, "  ⏭ %s %s unchanged: %s checks and steps skipped\n", what, strings.Join(runs, ", "), its)
}

// owedBefore says the step was left owed at the layer's branch by the last
// run of this branch: it runs there whether or not the layer changed, so the
// record is settled by this run and not dropped by it.
func (d *driver) owedBefore(step, branch string) bool {
	if !d.owedRead {
		d.owedRead = true
		d.owedSet = map[string]bool{}
		if o, err := ReadOwed(d.mainRoot, d.req.Branch); err == nil && o != nil {
			for _, s := range o.Steps {
				d.owedSet[s.Step+"\x00"+s.Layer] = true
			}
		} else if err != nil {
			// A record that cannot be read is not known to be empty: every
			// step runs.
			d.owedUnknown = true
		}
	}
	return d.owedUnknown || d.owedSet[step+"\x00"+branch]
}

// layerDebt says layer n has work owed: a step the last run left owed at its
// branch, or a step that failed or was owed at a layer below in this run. Such
// a step runs, may change the layer, and settles the debt only by running, so
// nothing at the layer is skipped.
func (d *driver) layerDebt(n int) bool {
	if len(d.stepFailed) > 0 {
		return true
	}
	branch, _ := d.segment(n)
	for _, s := range d.layerSteps() {
		if d.owedBefore(s.Run, branch) {
			return true
		}
	}
	return false
}
