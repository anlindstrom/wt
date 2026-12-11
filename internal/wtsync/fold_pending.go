package wtsync

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"github.com/anlindstrom/wt/internal/atomicfile"
	"github.com/anlindstrom/wt/internal/git"
)

// pendingFold is a layer whose steps have folded into it and are not all done:
// kept in the sequencer's directory, so that a resume of a run cut short there
// folds again from where the layer's steps started.
type pendingFold struct {
	// Head is HEAD as the layer's steps found it, and Made every commit a step
	// has made since.
	Head string   `json:"head"`
	Made []string `json:"made"`
	// Passed is the commits passed over as unchanged that the folds replace, as
	// the record keeps them.
	Passed []string `json:"passed,omitempty"`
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

// noteFolding records a fold about to move HEAD to the commits made, which
// replace the passed over ones of replaced.
func (d *driver) noteFolding(made, replaced []string) error {
	p, err := readPendingFold(d.req.Path)
	if err != nil {
		return err
	}
	if p == nil {
		p = &pendingFold{Head: d.layerHead}
	}
	p.Made = append(p.Made, made...)
	for _, sha := range replaced {
		p.Passed = append(p.Passed, d.passedOver[sha].line(sha))
	}
	return writePendingFold(d.req.Path, p)
}

// alsoFolding adds a step's own commit to a fold pending at the layer.
func (d *driver) alsoFolding(sha string) error {
	p, err := readPendingFold(d.req.Path)
	if err != nil || p == nil {
		return err
	}
	p.Made = append(p.Made, sha)
	return writePendingFold(d.req.Path, p)
}

// undoFolding puts a pending fold back: HEAD where the layer's steps started,
// and the commits it replaced passed over again. HEAD at a commit no step made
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
	if head != p.Head && !slices.Contains(p.Made, head) {
		return fmt.Errorf("a layer's fold was cut short, and HEAD %s is no commit of it: git reset --hard %s, where the layer's steps started, then resume", git.ShortID(head, 7), git.ShortID(p.Head, 7))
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
