package wtsync

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/anlindstrom/wt/internal/atomicfile"
	"github.com/anlindstrom/wt/internal/git"
)

// EditStop is the commit a --stack --edit run stops at for a person to
// amend, and what they made of it.
type EditStop struct {
	// Commit is the commit as the line had it, full id.
	Commit  string `json:"commit"`
	Subject string `json:"subject"`
	// Parent is the commit below the one the run stopped at, once it has:
	// what is made at the stop has to sit on it.
	Parent string `json:"parent,omitempty"`
	// Amended is HEAD when the run went on from the edit stop: the amended
	// commit, or the last of the commits that replace it. Empty until then.
	Amended string `json:"amended,omitempty"`
}

// Added reads what the run went on from at the edit stop, which has to be a
// single line of commits on the stopped commit's parent: the commit or what
// replaced it, and whatever was committed on top, which it returns oldest
// first. why is why it is not that.
func (e EditStop) Added(dir string) (added []Commit, why string, err error) {
	parent := e.Parent
	if parent == "" {
		if parent, err = commitOf(dir, e.Commit+"^"); err != nil {
			return nil, "", err
		}
	}
	below := fmt.Sprintf("%s, the commit below the stop", git.ShortID(parent, 7))
	_, code, err := gitEnvAllow(dir, nil, nil, 1, "merge-base", "--is-ancestor", parent, e.Amended)
	if err != nil {
		return nil, "", err
	}
	if code != 0 {
		return nil, fmt.Sprintf("%s is not on top of %s", git.ShortID(e.Amended, 7), below), nil
	}
	merges, err := gitEnv(dir, nil, nil, "rev-list", "--merges", parent+".."+e.Amended)
	if err != nil {
		return nil, "", err
	}
	if merges != "" {
		return nil, "a merge commit is on top of " + below, nil
	}
	commits, err := commitsIn(dir, parent+".."+e.Amended)
	if err != nil {
		return nil, "", err
	}
	if len(commits) == 0 {
		return nil, "nothing is left on top of " + below, nil
	}
	return commits[1:], "", nil
}

// made is every commit made or taken over at the edit stop, oldest first:
// those from the commit below the stop to what the run went on from, whether
// or not Added accepts them. None before the run went on.
func (e EditStop) made(dir string) (parent string, commits []Commit, err error) {
	if parent = e.Parent; parent == "" {
		if parent, err = commitOf(dir, e.Commit+"^"); err != nil {
			return "", nil, err
		}
	}
	if e.Amended == "" {
		return parent, nil, nil
	}
	commits, err = commitsIn(dir, parent+".."+e.Amended)
	return parent, commits, err
}

// MadeOn is where each commit made at the edit stop is on the line from onto
// to head, oldest first: the commit itself, or what a later fold rewrote it
// to, known by its author, author date and subject, looked for in order from
// the commit below the stop, so that another commit of the line with the same
// ones is not taken for it. "" for one the line does not have.
func (e EditStop) MadeOn(dir, onto, head string) (made []Commit, at []string, err error) {
	parent, made, err := e.made(dir)
	if err != nil || len(made) == 0 {
		return nil, nil, err
	}
	const format = "--format=%H %ae %at %s"
	out, err := gitEnv(dir, nil, nil, "log", "--reverse", "--topo-order", format, onto+".."+head, "--")
	if err != nil {
		return nil, nil, err
	}
	line := strings.Split(out, "\n")
	after := func(from int, sha string) (int, error) {
		for i := from; i < len(line); i++ {
			if strings.HasPrefix(line[i], sha+" ") {
				return i, nil
			}
		}
		key, err := gitEnv(dir, nil, nil, "log", "-1", "--format=%ae %at %s", sha)
		if err != nil {
			return -1, err
		}
		for i := from; i < len(line); i++ {
			if _, k, _ := strings.Cut(line[i], " "); k == key {
				return i, nil
			}
		}
		return -1, nil
	}
	// A parent that is onto itself is below the range: nothing of the range
	// is taken for it.
	below, err := commitOf(dir, onto)
	if err != nil {
		return nil, nil, err
	}
	from := 0
	if parent != below {
		i, err := after(0, parent)
		if err != nil {
			return nil, nil, err
		}
		from = i + 1
	}
	for _, c := range made {
		i, err := after(from, c.SHA)
		if err != nil {
			return nil, nil, err
		}
		if i < 0 {
			at = append(at, "")
			continue
		}
		sha, _, _ := strings.Cut(line[i], " ")
		at, from = append(at, sha), i+1
	}
	return made, at, nil
}

// passed says the run has gone on from the edit stop.
func (e *EditStop) passed() bool { return e != nil && e.Amended != "" }

// EditKeptPrefix is where a --stack --edit run whose content was refused
// keeps the line as it was rebased, amend and resolutions included, before
// it puts the rebase back: refs/wt-sync-kept/<branch>/<epoch>.
const EditKeptPrefix = "refs/wt-sync-kept/"

// EditKeptRef names that ref for one branch in one run.
func EditKeptRef(branch string, epoch int64) string {
	return fmt.Sprintf("%s%s/%d", EditKeptPrefix, branch, epoch)
}

// editMarkerPath is where the sequence editor notes the commit of the edit,
// in the sequencer's own directory, so that git's abort or finish removes it
// with the rest and StripMarks keeps that one edit in the list.
func editMarkerPath(wtPath string) (string, error) {
	dir, err := rebaseDir(wtPath)
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "wt-sync-edit"), nil
}

func readEditMarker(wtPath string) (string, error) {
	path, err := editMarkerPath(wtPath)
	if err != nil {
		return "", err
	}
	b, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return "", nil
	}
	return strings.TrimSpace(string(b)), err
}

// isEdit says whether the stop p is the run's edit stop, not yet passed.
func (d *driver) isEdit(p Progress) (bool, error) {
	if d.req.Edit.passed() {
		return false, nil
	}
	return d.atEditStop(p)
}

// atEditStop says whether the sequencer sits at the edit stop, gone on from or
// not: git stopped after applying the commit the edit names.
func (d *driver) atEditStop(p Progress) (bool, error) {
	e := d.req.Edit
	if e == nil || p.Command != "edit" || !p.Applied {
		return false, nil
	}
	full, err := commitOf(d.req.Path, p.done)
	if err != nil {
		return false, fmt.Errorf("the commit of the edit the rebase stopped at, %q, could not be read: %w", p.done, err)
	}
	return full == e.Commit, nil
}

// liftMarked says whether a lifting rule marked sha, so its pick has the
// lift's break before it and the lift runs at its edit stop.
func (d *driver) liftMarked(sha string) bool {
	for _, m := range d.liftMarks {
		if m == sha {
			return true
		}
	}
	return false
}

// editStop hands the edit stop over to a person: HEAD is the commit, nothing
// is unmerged. What a lift staged there is amended in first, as git's own
// continue would.
func (d *driver) editStop(p Progress) (Result, error) {
	if staged, err := d.git("diff", "--cached", "--name-only"); err != nil {
		return d.fail(err)
	} else if staged != "" {
		if _, err := d.git("commit", "--quiet", "--amend", "--no-edit", "--no-verify", "--no-gpg-sign"); err != nil {
			return d.fail(fmt.Errorf("amending the lift into %q: %w", p.Subject, err))
		}
	}
	parent, err := d.git("rev-parse", "HEAD^")
	if err != nil {
		return d.fail(err)
	}
	stop := *d.req.Edit
	stop.Parent = parent
	d.req.Edit, d.res.Edit = &stop, &stop
	h := &Handover{Index: p.Index, Total: p.Total, Commit: d.req.Edit.Commit, Subject: d.req.Edit.Subject,
		Staged: map[string]string{}, Edit: true}
	d.res.LayerState = d.layerState()
	if err := StripMarks(d.req.Path); err != nil {
		return d.fail(err)
	}
	d.res.Left = h
	return d.res, nil
}

// todoLeft says whether the sequencer's list still has a command to run.
func (d *driver) todoLeft() (bool, error) {
	dir, err := rebaseDir(d.req.Path)
	if err != nil {
		return false, err
	}
	b, err := readList(dir, "git-rebase-todo")
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	for _, line := range strings.Split(string(b), "\n") {
		if f := strings.Fields(line); len(f) > 0 && !strings.HasPrefix(f[0], "#") {
			return true, nil
		}
	}
	return false, nil
}

// atFinal is the content check of a --stack --edit run at the break that
// ends its list, before git finishes and moves the line's branch. A line
// whose content is refused is kept under EditKeptRef and the rebase put
// back: nothing moved, nothing is lost.
func (d *driver) atFinal() (refused bool, res Result, err error) {
	if d.req.Edit == nil || d.req.Content == nil {
		return false, d.res, nil
	}
	left, err := d.todoLeft()
	if err != nil || left {
		return false, d.res, err
	}
	head, err := d.git("rev-parse", "HEAD")
	if err != nil {
		return false, d.res, err
	}
	why := "the run never went on from the edit stop, so the line has nothing to be held to"
	if d.req.Edit.passed() {
		why = d.req.Content(head, *d.req.Edit, append(StopPaths(d.res.Stops), d.res.ByHand...))
	}
	if why == "" {
		return false, d.res, nil
	}
	res, err = d.refuseEdit(head, why)
	return true, res, err
}

// refuseEdit keeps head under EditKeptRef with the line's layer map, aborts
// the rebase, which puts the line's branch back where it never moved from,
// and removes the handover and the stack's record: nothing of the run is left
// but its safety refs and what was kept.
func (d *driver) refuseEdit(head, why string) (Result, error) {
	ref, err := KeepEditSnapshot(d.mainRoot, d.req.Branch, d.req.Epoch, head)
	if err != nil {
		return d.fail(fmt.Errorf("%s; and what it came to could not be kept (%w), so the rebase is left as it is", why, err))
	}
	kept := fmt.Sprintf("the line as rebased, %s kept under %s, holds the amend and every resolution", git.ShortID(head, 7), ref)
	// Before the abort, which takes the marks git has not yet written.
	layers, err := d.keepPendingLayers(ref, head)
	if err != nil {
		return d.fail(fmt.Errorf("%s; and the layer map of what it came to could not be kept (%w), so the rebase is left as it is; %s", why, err, kept))
	}
	// What is said of the map when the rebase is not put back.
	notBack := func(what string) (Result, error) {
		msg := fmt.Sprintf("%s; %s; %s", why, what, kept)
		if layers != nil {
			msg += layers.instructions(d.mainRoot)
		}
		return d.res, errors.New(msg)
	}
	if _, err := d.git("rebase", "--abort"); err != nil {
		return notBack(fmt.Sprintf("the rebase could not be put back (%v)", err))
	}
	if busy, _ := RebaseInProgress(d.req.Path); busy {
		return notBack("a rebase is still in progress after the abort")
	}
	if now, err := d.git("rev-parse", "HEAD"); err != nil || now != d.old {
		return notBack(fmt.Sprintf("after the abort HEAD is %s, not %s", git.ShortID(now, 7), git.ShortID(d.old, 7)))
	}
	d.res.Restored = true
	var notes []string
	if gitDir, err := GitDir(d.req.Path); err == nil {
		if err := RemovePlan(gitDir); err != nil {
			notes = append(notes, "its handover could not be removed: "+err.Error())
		}
	}
	if err := ForgetStack(d.mainRoot, d.req.Epoch); err != nil {
		notes = append(notes, "the stack's record could not be removed: "+err.Error())
	}
	msg := fmt.Sprintf("%s; no layer moved and the rebase is put back, %s at %s as before; %s", why, d.req.Branch, git.ShortID(d.old, 7), kept)
	if len(notes) > 0 {
		msg += "; " + strings.Join(notes, "; ")
	}
	if layers != nil {
		msg += layers.instructions(d.mainRoot)
	}
	return d.res, fmt.Errorf("%s", msg)
}

// keepPendingLayers keeps the layer map of the rebase still stopped, whose
// line head is kept under ref; nil for a run with no record of its stack.
func (d *driver) keepPendingLayers(ref, head string) (*keptMap, error) {
	rec, ok, err := ReadStackRecord(d.mainRoot, d.req.Epoch)
	if err != nil || !ok {
		return nil, err
	}
	marks, err := pendingMarks(d.req.Path)
	if err != nil {
		return nil, err
	}
	plans := d.res.Layers
	if plans == nil {
		plans = rec.Plans
	}
	m, err := keepLayerMap(d.mainRoot, ref, head, rec, plans, d.req.Edit, func(p LayerPlan) (string, error) { return marks[p.Ref], nil })
	return &m, err
}

// editChecks keeps, of the commits to check, the edit's commit and those
// above it: nothing below the edit is replayed.
func (d *driver) editChecks(commits []string) ([]string, error) {
	e := d.req.Edit
	if e == nil || len(commits) == 0 {
		return commits, nil
	}
	out, err := d.git("rev-list", e.Commit+"^.."+d.req.Branch)
	if err != nil {
		return nil, err
	}
	from := map[string]bool{}
	for _, c := range strings.Fields(out) {
		from[c] = true
	}
	var kept []string
	for _, c := range commits {
		if from[c] {
			kept = append(kept, c)
		}
	}
	return kept, nil
}

// editMarks is what an edit run puts in the list: the edit of its commit,
// until the run has gone on from it, and the break that ends the list.
func (d *driver) editMarks() (edit string, final bool) {
	e := d.req.Edit
	if e == nil {
		return "", false
	}
	if !e.passed() {
		edit = e.Commit
	}
	return edit, true
}

// amendedPath is where a resume notes, before it goes on from the edit stop,
// what HEAD was there, so that a resume interrupted past it still knows
// what the commit was amended to. Kept in the sequencer's own directory.
func amendedPath(wtPath string) (string, error) {
	dir, err := rebaseDir(wtPath)
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "wt-sync-amended"), nil
}

func noteAmended(wtPath, head string) error {
	path, err := amendedPath(wtPath)
	if err != nil {
		return err
	}
	if err := atomicfile.WriteDurable(path, []byte(head+"\n")); err != nil {
		return err
	}
	// The handover too: git removes the sequencer's directory when the
	// rebase finishes, and a resume cut short after that still has to know.
	gitDir, err := GitDir(wtPath)
	if err != nil {
		return err
	}
	st, ok, err := ReadState(gitDir)
	if err != nil || !ok || st.Edit == nil {
		return err
	}
	edit := *st.Edit
	edit.Amended = head
	st.Edit = &edit
	return WriteState(gitDir, st)
}

func readAmended(wtPath string) (string, error) {
	path, err := amendedPath(wtPath)
	if err != nil {
		return "", err
	}
	b, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return "", nil
	}
	return strings.TrimSpace(string(b)), err
}

// refreshAmend takes HEAD as what the edited commit was amended to when a
// resume finds the rebase at that commit's own check stop: the check that
// failed there is fixed by amending the commit again, and the line is then
// held to that amend, not to the one the run first went on from.
func (d *driver) refreshAmend() error {
	e := d.req.Edit
	if !e.passed() {
		return nil
	}
	sha, _, err := d.checkAt()
	if err != nil || sha != e.Commit {
		return err
	}
	head, err := d.git("rev-parse", "HEAD")
	if err != nil || head == e.Amended {
		return err
	}
	if err := noteAmended(d.req.Path, head); err != nil {
		return err
	}
	again := *e
	again.Amended = head
	d.req.Edit, d.res.Edit = &again, &again
	return nil
}

// KeepEditSnapshot keeps sha under a kept ref of the edit run and returns
// it: EditKeptRef, or the first of its -2, -3, ... that is free. A ref is
// only ever created, never moved: one that already pins sha is reused, and
// one that pins anything else is left alone, so no snapshot a refusal
// promised is ever overwritten.
func KeepEditSnapshot(mainRoot, branch string, epoch int64, sha string) (string, error) {
	return keepSnapshot(mainRoot, EditKeptRef(branch, epoch), sha, "wt sync: the refused edit")
}

// keepSnapshot keeps sha under base, or the first of its -2, -3, ... that
// is free, with msg in the ref's log, and returns the ref. A ref is only
// ever created, never moved.
func keepSnapshot(mainRoot, base, sha, msg string) (string, error) {
	for n := 1; n <= 100; n++ {
		ref := base
		if n > 1 {
			ref = fmt.Sprintf("%s-%d", base, n)
		}
		tip, ok, err := refTip(mainRoot, ref)
		if err != nil {
			return "", err
		}
		if ok {
			if tip == sha {
				return ref, nil
			}
			continue
		}
		if _, err := gitEnv(mainRoot, nil, nil, "update-ref", "-m", msg, ref, sha, ""); err != nil {
			return "", fmt.Errorf("keeping %s under %s: %w", git.ShortID(sha, 7), ref, err)
		}
		return ref, nil
	}
	return "", fmt.Errorf("every kept ref of %s up to %s-100 pins another commit", base, base)
}
