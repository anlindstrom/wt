package wtsync

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/anlindstrom/wt/internal/atomicfile"
	"github.com/anlindstrom/wt/internal/git"
)

// layerEndNote is what the last layer end of a rebase left. It is kept in the
// sequencer's directory and replaced at each layer end, State being cumulative.
type layerEndNote struct {
	Format Format `json:"format"`
	Layer  int    `json:"layer"`
	// Start is the commit the layer's own start after, Head is HEAD as its
	// steps found it, and Tip is HEAD as they left it: the next layer's Start.
	Start string      `json:"start"`
	Head  string      `json:"head"`
	Tip   string      `json:"tip"`
	State *LayerState `json:"state"`
}

func layerEndPath(wtPath string) (string, error) {
	dir, err := rebaseDir(wtPath)
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "wt-sync-layer-end"), nil
}

// layerStartPath is the note an older wt kept, in a rebase it stopped, in
// place of the layer end's.
func layerStartPath(wtPath string) (string, error) {
	dir, err := rebaseDir(wtPath)
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "wt-sync-layer-start"), nil
}

// readLayerEnd reads the note; nil when no layer end of the rebase ran.
func readLayerEnd(wtPath string) (*layerEndNote, error) {
	path, err := layerEndPath(wtPath)
	if err != nil {
		return nil, err
	}
	b, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var note layerEndNote
	if err := json.Unmarshal(b, &note); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if err := refuseNewer(path, note.Format, layerEndFormat); err != nil {
		return nil, err
	}
	return &note, nil
}

// noteLayerEnd records a layer's end before the rebase goes on past it, with
// the driver's layer state. The stack record keeps that state past the
// rebase's end.
func (d *driver) noteLayerEnd(note layerEndNote) error {
	d.layerSeq++
	note.Format, note.State = layerEndFormat, d.layerState()
	path, err := layerEndPath(d.req.Path)
	if err != nil {
		return err
	}
	b, err := json.Marshal(note)
	if err != nil {
		return err
	}
	if err := atomicfile.WriteDurable(path, b); err != nil {
		return err
	}
	return d.updateStackRecord(func(rec *StackRecord) { rec.Layers = note.State })
}

// layerEndDone says layer n's end has run in this rebase and HEAD is still
// where it left it: a resume cut short before the rebase went on.
func (d *driver) layerEndDone(n int) (bool, error) {
	note, err := readLayerEnd(d.req.Path)
	if err != nil || note == nil || note.Layer != n {
		return false, err
	}
	head, err := d.git("rev-parse", "HEAD")
	return head == note.Tip, err
}

// headBeforeSteps is head, or HEAD as this rebase's layer steps found it where
// head is where they left it: a commit they made is the run's, not one a
// person made at a stop. A head the resume refuses is an error.
func headBeforeSteps(wtPath, head string) (string, error) {
	p, err := readPendingSteps(wtPath)
	if err != nil {
		return "", err
	}
	if p != nil {
		left, err := p.leftBySteps(wtPath, head)
		if err == nil && !left {
			err = notLeftBySteps(head, p.Head)
		}
		return p.Head, err
	}
	note, err := readLayerEnd(wtPath)
	if err != nil {
		return "", err
	}
	if note == nil {
		return head, nil
	}
	if note.Tip == head {
		return note.Head, nil
	}
	under, err := note.under(wtPath, head)
	if err == nil && !under {
		err = notLeftBySteps(head, note.Tip)
	}
	return head, err
}

// under says whether head still has what the layer end left.
func (n *layerEndNote) under(wtPath, head string) (bool, error) {
	return isAncestor(wtPath, n.Tip, head)
}

// notLeftBySteps refuses head, a person's commit in place of what a layer's
// steps left. back is the run's own commit to go on from.
func notLeftBySteps(head, back string) error {
	return fmt.Errorf("HEAD %s is not a commit the steps at this layer's end left: keep what you need of it on a branch, git reset --hard %s, and resume", git.ShortID(head, 7), git.ShortID(back, 7))
}

// resumeLayersInRebase puts back what the layer ends before this resume did:
// the handover's layer state, or the newer one of a layer end since.
func (d *driver) resumeLayersInRebase() error {
	note, err := readLayerEnd(d.req.Path)
	if err != nil {
		return err
	}
	if note == nil || !note.State.newerThan(d.req.Handed.Layers) {
		d.restoreLayers(d.req.Handed.Layers)
		return nil
	}
	if err := d.refuseLostLayerEnd(note); err != nil {
		return err
	}
	d.restoreLayers(note.State)
	return d.updateStackRecord(func(rec *StackRecord) { rec.Layers = note.State })
}

// refuseLostLayerEnd refuses a HEAD that no longer has what the layer end left.
func (d *driver) refuseLostLayerEnd(note *layerEndNote) error {
	head, err := d.git("rev-parse", "HEAD")
	if err != nil {
		return err
	}
	if under, err := note.under(d.req.Path, head); err != nil || under {
		return err
	}
	n, at, err := d.layerAt()
	if err != nil {
		return err
	}
	if at && n == note.Layer {
		return notLeftBySteps(head, note.Tip)
	}
	// Going back to the layer end would lose the commits replayed since.
	return fmt.Errorf("the run's last layer end left HEAD at %s, and HEAD %s no longer has it: %s", git.ShortID(note.Tip, 7), git.ShortID(head, 7), WayOut(Way{Work: d.work(), Plan: true, Moved: true}))
}

// resumeLayersAfterRebase is resumeLayersInRebase once git has finished the
// rebase and taken the note away.
func (d *driver) resumeLayersAfterRebase() error {
	last, err := layersAfterRebase(d.mainRoot, d.req.Epoch, d.req.Handed.Layers)
	if err != nil {
		return err
	}
	d.restoreLayers(last)
	return nil
}

// layersAfterRebase is the newer of handed, a handover's layer state, and the
// one the stack record of the run of epoch keeps. dir is any worktree of the
// repository.
func layersAfterRebase(dir string, epoch int64, handed *LayerState) (*LayerState, error) {
	if epoch == 0 {
		return handed, nil
	}
	rec, ok, err := ReadStackRecord(dir, epoch)
	if err != nil || !ok || !rec.Layers.newerThan(handed) {
		return handed, err
	}
	return rec.Layers, nil
}

func (s *LayerState) newerThan(other *LayerState) bool {
	return s != nil && (other == nil || s.Seq > other.Seq)
}

// layerStart is the commit layer n's replayed commits start after: what the
// rebase is onto for the first layer, and for one above it where the layer
// below ended. A layer above the first whose start was not noted is an error:
// read as "onto", its commits would be every commit replayed so far.
func (d *driver) layerStart(n int) (string, error) {
	if n <= 1 {
		return d.git("rev-parse", "--verify", d.req.Onto+"^{commit}")
	}
	note, err := readLayerEnd(d.req.Path)
	if err != nil {
		return "", fmt.Errorf("where layer %d starts could not be read: %w", n, err)
	}
	if note != nil && note.Layer == n {
		// The layer's end is run again: its note has replaced the one below.
		return note.Start, nil
	}
	if note != nil && note.Layer == n-1 {
		return note.Tip, nil
	}
	starts, err := olderLayerStarts(d.req.Path)
	if err != nil {
		return "", fmt.Errorf("where layer %d starts could not be read: %w", n, err)
	}
	sha, ok := starts[n]
	if !ok {
		return "", fmt.Errorf("where layer %d starts was not noted: the end of layer %d did not run in this rebase", n, n-1)
	}
	return sha, nil
}

// olderLayerStarts is the note of where each layer starts that a rebase an
// older wt stopped keeps in place of the layer end's note.
func olderLayerStarts(wtPath string) (map[int]string, error) {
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
