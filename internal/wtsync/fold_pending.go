package wtsync

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/anlindstrom/wt/internal/atomicfile"
	"github.com/anlindstrom/wt/internal/git"
)

// pendingFold is what a layer's steps have done to HEAD while they are not
// all done: kept in the sequencer's directory, so that a resume of a run cut
// short there runs them again from where they started.
type pendingFold struct {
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

func pendingFoldPath(wtPath string) (string, error) {
	dir, err := rebaseDir(wtPath)
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "wt-sync-folding"), nil
}

func readPendingFold(wtPath string) (*pendingFold, error) {
	path, err := pendingFoldPath(wtPath)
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
	var p pendingFold
	if err := json.Unmarshal(b, &p); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return &p, nil
}

func writePendingFold(wtPath string, p *pendingFold) error {
	path, err := pendingFoldPath(wtPath)
	if err != nil {
		return err
	}
	b, err := json.Marshal(p)
	if err != nil {
		return err
	}
	return atomicfile.WriteDurable(path, b)
}

// changePendingFold applies change to the layer's record, begun at the
// layer's start when there is none.
func (d *driver) changePendingFold(change func(p *pendingFold)) error {
	p, err := readPendingFold(d.req.Path)
	if err != nil {
		return err
	}
	if p == nil {
		p = &pendingFold{Head: d.layerHead}
	}
	change(p)
	return writePendingFold(d.req.Path, p)
}

// noteFolding records a fold about to move HEAD to the commits made, which
// replace the passed over ones of replaced.
func (d *driver) noteFolding(made, replaced []string) error {
	return d.changePendingFold(func(p *pendingFold) {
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
	return d.changePendingFold(func(p *pendingFold) {
		p.Committing = &pendingCommit{Parent: head, Tree: tree, Message: message}
	})
}

func (d *driver) noteCommitted(sha string) error {
	return d.changePendingFold(func(p *pendingFold) {
		p.Made, p.Committing = append(p.Made, sha), nil
	})
}

func (d *driver) forgetCommitting() error {
	return d.changePendingFold(func(p *pendingFold) { p.Committing = nil })
}

// undoFolding puts back what a layer's steps did: HEAD where they started, and
// the commits a fold replaced passed over again. HEAD at a commit no step made
// is a person's, and is left.
func (d *driver) undoFolding() error {
	p, err := readPendingFold(d.req.Path)
	if err != nil || p == nil {
		return err
	}
	head, err := d.git("rev-parse", "HEAD")
	if err != nil {
		return err
	}
	made, err := p.leftBySteps(d.req.Path, head)
	if err != nil {
		return err
	}
	if !made {
		return fmt.Errorf("the steps at a layer's end were cut short, and HEAD %s is a commit none of them made: keep what you need of it on a branch, git reset --hard %s, where the steps started, and resume", git.ShortID(head, 7), git.ShortID(p.Head, 7))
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
	return d.forgetFolding()
}

// leftBySteps says whether head is where the layer's steps left HEAD in the
// worktree at wtPath: where they started, or a commit they made.
func (p *pendingFold) leftBySteps(wtPath, head string) (bool, error) {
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

func (d *driver) forgetFolding() error {
	path, err := pendingFoldPath(d.req.Path)
	if err != nil {
		return err
	}
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}
