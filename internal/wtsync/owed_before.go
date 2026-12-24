package wtsync

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"github.com/anlindstrom/wt/internal/atomicfile"
)

// owedBefore is, for each run of a branch that wrote over what the branch owed,
// what that was: undo of the run puts it back. A run whose safety ref is gone, and
// with it the undo, is left out the next time a run is added.
type owedBefore struct {
	Format Format          `json:"format"`
	Branch string          `json:"branch"`
	Runs   []owedBeforeRun `json:"runs"`
}

type owedBeforeRun struct {
	Epoch int64 `json:"epoch"`
	// Owed has no step when the branch owed nothing.
	Owed Owed `json:"owed"`
	// Undoing is, for a run being undone, the tip that undo takes the branch from:
	// once it has, Owed is what the branch owes, whatever the owed record says.
	Undoing string `json:"undoing,omitempty"`
}

func readOwedBefore(mainRoot, branch string) (path string, b owedBefore, err error) {
	if path, err = recordPath(mainRoot, owedBeforeDir, branch); err != nil {
		return "", b, err
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return path, owedBefore{Branch: branch}, nil
	}
	if err != nil {
		return path, b, err
	}
	if err := json.Unmarshal(data, &b); err != nil {
		return path, b, &OwedUnread{fmt.Errorf("%s: %w", path, err)}
	}
	if err := refuseNewer(path, b.Format, owedBeforeFormat); err != nil {
		return path, b, err
	}
	for _, named := range append([]string{b.Branch}, b.branches()...) {
		if named != branch {
			return path, b, &OwedUnread{fmt.Errorf("%s: it is of %q, not of %s", path, named, branch)}
		}
	}
	return path, b, nil
}

func (b *owedBefore) branches() []string {
	var names []string
	for _, r := range b.Runs {
		names = append(names, r.Owed.Branch)
	}
	return names
}

// index is where the run of epoch is in b, -1 when it is not.
func (b *owedBefore) index(epoch int64) int {
	return slices.IndexFunc(b.Runs, func(r owedBeforeRun) bool { return r.Epoch == epoch })
}

func (b *owedBefore) write(path string) error {
	if len(b.Runs) == 0 {
		return atomicfile.Remove(path)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	b.Format = owedBeforeFormat
	data, err := json.MarshalIndent(b, "", "  ")
	if err != nil {
		return err
	}
	return atomicfile.WriteDurable(path, append(data, '\n'))
}

// keepOwedBefore keeps was, which the run of epoch is about to write over.
func keepOwedBefore(mainRoot string, was *Owed, epoch int64) error {
	path, b, err := readOwedBefore(mainRoot, was.Branch)
	if err != nil || b.index(epoch) >= 0 {
		return err
	}
	var runs []owedBeforeRun
	for _, r := range b.Runs {
		_, ok, err := resolveRev(mainRoot, SafetyRef(was.Branch, r.Epoch))
		if err != nil {
			return err
		}
		if ok {
			runs = append(runs, r)
		}
	}
	b.Runs = append(runs, owedBeforeRun{Epoch: epoch, Owed: *was})
	return b.write(path)
}

// startOwedUndo writes down, before anything is put back, that the run of s is
// being undone, which takes its branch from the tip from. forced is the epoch a
// forced undo pins what it discards under, 0 for a plain one: undo of that brings
// back what the branch owes now, the layers of its stack still to move included.
func startOwedUndo(mainRoot string, s Safety, from string, forced int64) error {
	if err := settleUndo(mainRoot, s.Branch); err != nil {
		return err
	}
	was, err := ReadOwed(mainRoot, s.Branch)
	if err != nil {
		return err
	}
	path, b, err := readOwedBefore(mainRoot, s.Branch)
	if err != nil {
		return err
	}
	i := b.index(s.Epoch)
	if i < 0 && was != nil && was.Epoch == s.Epoch {
		i = len(b.Runs)
		b.Runs = append(b.Runs, owedBeforeRun{Epoch: s.Epoch, Owed: Owed{Branch: s.Branch}})
	}
	if i >= 0 {
		b.Runs[i].Undoing = from
	}
	if forced != 0 {
		now, err := owedWithLayers(mainRoot, s, was)
		if err != nil {
			return err
		}
		if i >= 0 || now != was {
			if now == nil {
				now = &Owed{Branch: s.Branch}
			}
			b.Runs = append(b.Runs, owedBeforeRun{Epoch: forced, Owed: *now})
		}
	}
	return b.write(path)
}

// owedWithLayers is o with the layers the run of s was to move and had not, which
// only the stack's record names and undo removes; o itself when there are none.
func owedWithLayers(mainRoot string, s Safety, o *Owed) (*Owed, error) {
	rec, ok, err := unsettledStack(mainRoot, s)
	if err != nil || !ok {
		return o, err
	}
	// Stopped before it wrote down its own steps, the run has no range to run them
	// over, nor any for those of an earlier one.
	with := Owed{Branch: s.Branch, Epoch: s.Epoch, Unfinished: true}
	if o != nil && o.By == s.Epoch {
		with = *o
	} else if o != nil {
		with.Steps = o.Steps
	}
	with.By, with.Unmoved = s.Epoch, nil
	for _, l := range rec.Line.Layers {
		with.Unmoved = append(with.Unmoved, l.Branch)
	}
	return &with, nil
}

// undoneRun is the run of branch whose undo had put the branch back and was
// stopped before it put back what the branch owes; nil for none.
func undoneRun(mainRoot, branch string) (*owedBeforeRun, error) {
	path, b, err := readOwedBefore(mainRoot, branch)
	if err != nil {
		return nil, err
	}
	for i := range b.Runs {
		if done, err := b.Runs[i].undone(mainRoot, branch, path); err != nil || done {
			return &b.Runs[i], err
		}
	}
	return nil, nil
}

// undone is whether an undo of r has put branch back. Commits may have been made
// since, on the tip it was to leave or on the one it was to put back; a branch at
// neither is an *OwedUnread of the file at path.
func (r *owedBeforeRun) undone(mainRoot, branch, path string) (bool, error) {
	if r.Undoing == "" {
		return false, nil
	}
	found, ok, err := resolveRev(mainRoot, SafetyRef(branch, r.Epoch))
	if err != nil || !ok {
		return false, err
	}
	tip, ok, err := resolveRev(mainRoot, "refs/heads/"+branch)
	if err != nil || !ok || tip == found {
		return ok && tip == found, err
	}
	onLeft, lerr := isAncestor(mainRoot, r.Undoing, tip)
	onFound, ferr := isAncestor(mainRoot, found, tip)
	if err := errors.Join(lerr, ferr); err != nil {
		return false, err
	}
	if onFound && r.Undoing == found {
		return true, nil // it had no commit to take back
	}
	if onLeft && onFound {
		// One of the two is on the other, and the branch is built on that one.
		if onFound, err = isAncestor(mainRoot, r.Undoing, found); err != nil {
			return false, err
		}
		if onLeft, err = isAncestor(mainRoot, found, r.Undoing); err != nil {
			return false, err
		}
	}
	if onLeft != onFound {
		return onFound, nil
	}
	return false, &OwedUnread{fmt.Errorf("%s: an undo of %s was stopped, and the branch has been rewritten since, so whether it owes what that undo was to put back cannot be told", path, branch)}
}

// settleUndo finishes what an undo of branch was stopped before, or takes its mark
// away when it had not put the branch back.
func settleUndo(mainRoot, branch string) error {
	r, err := undoneRun(mainRoot, branch)
	if err != nil {
		return err
	}
	if r != nil {
		if err := ForgetOwedOfRun(mainRoot, branch, r.Epoch); err != nil {
			return err
		}
	}
	path, b, err := readOwedBefore(mainRoot, branch)
	if err != nil {
		return err
	}
	marked := false
	for i := range b.Runs {
		marked = marked || b.Runs[i].Undoing != ""
		b.Runs[i].Undoing = ""
	}
	if !marked {
		return nil
	}
	return b.write(path)
}

// ForgetOwedOfRun takes back what the run of epoch wrote of what branch owes:
// the record it wrote over is there again, and without one its own goes. What an
// earlier run owes and this one left alone stays.
func ForgetOwedOfRun(mainRoot, branch string, epoch int64) error {
	path, b, err := readOwedBefore(mainRoot, branch)
	if err != nil {
		return err
	}
	if i := b.index(epoch); i >= 0 {
		if err := WriteOwed(mainRoot, &b.Runs[i].Owed); err != nil {
			return err
		}
		b.Runs = slices.Delete(b.Runs, i, i+1)
		return b.write(path)
	}
	o, err := ReadOwed(mainRoot, branch)
	if err != nil || o == nil || o.Epoch != epoch {
		return err
	}
	return WriteOwed(mainRoot, &Owed{Branch: branch})
}
