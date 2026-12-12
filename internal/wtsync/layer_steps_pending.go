package wtsync

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/anlindstrom/wt/internal/atomicfile"
)

// pendingSteps is what a layer's steps have done to HEAD while they are not
// all done: kept in the sequencer's directory, so that a resume of a run cut
// short there runs them again from where they started.
type pendingSteps struct {
	// Head is HEAD as the layer's steps found it, and Made every commit a step
	// has made since.
	Head string   `json:"head"`
	Made []string `json:"made"`
	// Passed is the commits passed over as unchanged that the folds replace, as
	// the record keeps them.
	Passed []string `json:"passed,omitempty"`
	// Committing is the commit a step is about to make, until Made has its id.
	Committing *pendingCommit `json:"committing,omitempty"`
}

// pendingCommit is what is known of a commit before it is made.
type pendingCommit struct {
	Parent  string `json:"parent"`
	Tree    string `json:"tree"`
	Message string `json:"message"`
}

func pendingStepsPath(wtPath string) (string, error) {
	dir, err := rebaseDir(wtPath)
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "wt-sync-folding"), nil
}

func readPendingSteps(wtPath string) (*pendingSteps, error) {
	path, err := pendingStepsPath(wtPath)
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
	var p pendingSteps
	if err := json.Unmarshal(b, &p); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return &p, nil
}

func writePendingSteps(wtPath string, p *pendingSteps) error {
	path, err := pendingStepsPath(wtPath)
	if err != nil {
		return err
	}
	b, err := json.Marshal(p)
	if err != nil {
		return err
	}
	return atomicfile.WriteDurable(path, b)
}

// changePendingSteps applies change to the layer's record, begun at the
// layer's start when there is none.
func (d *driver) changePendingSteps(change func(p *pendingSteps)) error {
	p, err := readPendingSteps(d.req.Path)
	if err != nil {
		return err
	}
	if p == nil {
		p = &pendingSteps{Head: d.layerHead}
	}
	change(p)
	return writePendingSteps(d.req.Path, p)
}

// noteFolding records a fold about to move HEAD to the commits made, which
// replace the passed over ones of replaced.
func (d *driver) noteFolding(made, replaced []string) error {
	return d.changePendingSteps(func(p *pendingSteps) {
		p.Made = append(p.Made, made...)
		for _, sha := range replaced {
			p.Passed = append(p.Passed, d.passedOver[sha].line(sha))
		}
	})
}

// noteCommitting records the commit of the index a step is about to make.
func (d *driver) noteCommitting(head, message string) error {
	tree, err := d.git("write-tree")
	if err != nil {
		return err
	}
	return d.changePendingSteps(func(p *pendingSteps) {
		p.Committing = &pendingCommit{Parent: head, Tree: tree, Message: message}
	})
}

func (d *driver) noteCommitted(sha string) error {
	return d.changePendingSteps(func(p *pendingSteps) {
		p.Made, p.Committing = append(p.Made, sha), nil
	})
}

func (d *driver) forgetCommitting() error {
	return d.changePendingSteps(func(p *pendingSteps) { p.Committing = nil })
}

// undoLayerSteps puts back what a layer's steps did: HEAD where they started, and
// the commits a fold replaced passed over again. HEAD at a commit no step made
// is a person's, and is left.
func (d *driver) undoLayerSteps() error {
	p, err := readPendingSteps(d.req.Path)
	if err != nil || p == nil {
		return err
	}
	head, err := d.git("rev-parse", "HEAD")
	if err != nil {
		return err
	}
	note, err := readLayerEnd(d.req.Path)
	if err != nil {
		return err
	}
	if note != nil && head != p.Head && note.Head == p.Head && note.Tip == head {
		// The steps were all done.
		return d.forgetPendingSteps()
	}
	made, err := p.leftBySteps(d.req.Path, head)
	if err != nil {
		return err
	}
	if !made {
		return notLeftBySteps(head, p.Head)
	}
	for _, line := range p.Passed {
		if sha, c, ok := readPassed(line); ok {
			if err := d.notePassedOver(sha, c); err != nil {
				return err
			}
		}
	}
	if _, err := d.git("reset", "-q", "--hard", p.Head); err != nil {
		return err
	}
	return d.forgetPendingSteps()
}

// leftBySteps says whether head is where the layer's steps left HEAD in the
// worktree at wtPath: where they started, or a commit they made.
func (p *pendingSteps) leftBySteps(wtPath, head string) (bool, error) {
	if head == p.Head || slices.Contains(p.Made, head) {
		return true, nil
	}
	if p.Committing == nil {
		return false, nil
	}
	return p.Committing.is(wtPath, head)
}

// is says whether sha is the commit c became. One a hook changed is not told
// from a person's, so it is not.
func (c *pendingCommit) is(wtPath, sha string) (bool, error) {
	out, err := gitEnv(wtPath, nil, nil, "log", "-1", "--format=%P%n%T%n%B", sha)
	return strings.TrimSpace(out) == c.Parent+"\n"+c.Tree+"\n"+strings.TrimSpace(c.Message), err
}

func (d *driver) forgetPendingSteps() error {
	path, err := pendingStepsPath(d.req.Path)
	if err != nil {
		return err
	}
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}
