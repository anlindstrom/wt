package wtsync

import (
	"cmp"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// LeftReason is why a change of the worktree is committed to no commit of the
// line.
type LeftReason string

// The schema of wt sync fixup says what each reason means.
const (
	LeftMixed       LeftReason = "mixed"
	LeftUnowned     LeftReason = "unowned"
	LeftNoLines     LeftReason = "no-lines"
	LeftNewFile     LeftReason = "new-file"
	LeftDeletedFile LeftReason = "deleted-file"
	LeftBinary      LeftReason = "binary"
	LeftMode        LeftReason = "mode"
	LeftType        LeftReason = "type"
	LeftNoSubject   LeftReason = "no-subject"
	LeftDoesNotFold LeftReason = "does-not-fold"
	LeftMovingFold  LeftReason = "moving-fold"
)

// Hunk is a change of the worktree to a file: the lines of the tip it takes
// out and the lines of the worktree it puts in, each nil for none.
type Hunk struct {
	Path string    `json:"path"`
	Old  *LineSpan `json:"old"`
	New  *LineSpan `json:"new"`
}

// Left is a change that stays in the worktree. Owners is the places in the
// line of the commits that own its deciding lines. A change of a whole file
// has neither Old nor New.
type Left struct {
	Hunk
	Reason LeftReason
	Owners []int
	Why    string
}

// OwnedFixup is a fixup of the line's commit at Target holding Hunks, the
// subject that names it, and what a fold makes of it.
type OwnedFixup struct {
	Target  int
	Subject string
	Hunks   []Hunk
	Fold    Probe
	tree    string
}

// ownedHunk is a hunk and the splice that makes it: lines, with their
// newlines, in place of the tip's from at (0 based) to at+drop.
type ownedHunk struct {
	Hunk
	at, drop int
	lines    []string
	target   int
}

// Drift is what the worktree changes from the line's tip: the hunks with one
// owner on the line, by their owner, and what is left.
type Drift struct {
	line Line
	// marks is the marks the worktree's index had when it was read.
	marks map[string]indexMark
	// files is the lines at the tip of each file hunks are spliced into.
	files map[string][]string
	owned map[int][]ownedHunk
	Left  []Left
}

// Empty is whether the worktree changes nothing.
func (d *Drift) Empty() bool { return len(d.owned) == 0 && len(d.Left) == 0 }

// ReadDrift reads once, through a private copy of the index, what the worktree
// at wtPath changes from line's tip under paths, which are relative to cwd;
// none means every tracked file. A path also names the untracked files under
// it. why is set when the index differs from the tip, or a path names nothing.
// Nothing but objects in the store is written.
func ReadDrift(wtPath, cwd string, line Line, paths []string) (drift *Drift, why string, err error) {
	index, cleanup, why, err := privateIndex(wtPath)
	if err != nil || why != "" {
		return nil, why, err
	}
	defer cleanup()
	env := []string{"GIT_INDEX_FILE=" + index}
	marks, err := indexMarks(wtPath, env)
	if err != nil {
		return nil, "", err
	}
	staged, why, err := indexChanges(wtPath, env, line.Head)
	if err != nil || why != "" {
		return nil, why, err
	}
	if len(staged) > 0 {
		names := make([]string, len(staged))
		for i, f := range staged {
			names[i] = f.Path
		}
		return nil, fmt.Sprintf("the index differs from HEAD (%s): commit what is staged with wt sync fixup <rev>, or unstage it (git reset), first",
			strings.Join(names, ", ")), nil
	}
	nul := func(dir string, args ...string) ([]string, error) {
		out, err := runGit(dir, env, nil, args...)
		if err != nil || len(out) == 0 {
			return nil, err
		}
		return strings.Split(strings.TrimSuffix(string(out), "\x00"), "\x00"), nil
	}
	if err := unmark(wtPath, env, marks); err != nil {
		return nil, "", err
	}
	// An intent-to-add entry is listed here, as added. A submodule is listed
	// when its commit changed, whatever its ignore setting says.
	changed, err := nul(cwd, append([]string{"-c", noMonitor, "--literal-pathspecs", "diff-files", "--raw", "--no-renames",
		"--ignore-submodules=dirty", "-z", "--"}, paths...)...)
	if err != nil {
		return nil, "", err
	}
	var untracked []string
	for _, p := range paths {
		others, err := nul(cwd, "--literal-pathspecs", "ls-files", "--others", "--exclude-standard", "--full-name", "-z", "--", p)
		if err != nil {
			return nil, "", err
		}
		if len(others) == 0 {
			known, err := nul(cwd, "--literal-pathspecs", "ls-files", "-z", "--", p)
			if err != nil {
				return nil, "", err
			}
			if len(known) == 0 {
				return nil, p + " names no file of the worktree", nil
			}
		}
		untracked = append(untracked, others...)
	}
	slices.Sort(untracked)
	d := &Drift{line: line, marks: marks, files: map[string][]string{}, owned: map[int][]ownedHunk{}}
	for _, p := range slices.Compact(untracked) {
		d.leaveFile(p, LeftNewFile)
	}
	var tracked []string
	for i := 0; i+1 < len(changed); i += 2 {
		meta, path := strings.Fields(strings.TrimPrefix(changed[i], ":")), changed[i+1] // modes, ids, status
		// git add passes over a submodule it is told to ignore.
		if len(meta) == 5 && meta[4] != "D" && (meta[0] == gitlink || meta[1] == gitlink) {
			d.leaveFile(path, LeftType)
			continue
		}
		tracked = append(tracked, path)
	}
	if len(tracked) > 0 {
		if _, err := gitEnv(wtPath, env, strings.NewReader(strings.Join(tracked, "\x00")+"\x00"),
			"-c", noMonitor, "--literal-pathspecs", "add", "-u", "--sparse", "--pathspec-from-file=-", "--pathspec-file-nul"); err != nil {
			return nil, "", err
		}
		if err := d.read(wtPath, env); err != nil {
			return nil, "", err
		}
	}
	return d, "", nil
}

// gitlink is the mode of a submodule.
const gitlink = "160000"

// noMonitor keeps git from taking a filesystem monitor's word that a file did
// not change.
const noMonitor = "core.fsmonitor=false"

// unmark takes off, in the private index env names, the marks that would keep
// git from seeing what the worktree did: assume-unchanged from every file, so
// a removal is one too, and skip-worktree from a file that is there. A path a
// sparse checkout leaves out stays as it is.
func unmark(wtPath string, env []string, marks map[string]indexMark) error {
	var assumed, skipped []string
	for path, mark := range marks {
		if mark.skipWorktree() {
			if _, err := os.Lstat(filepath.Join(wtPath, path)); err != nil {
				continue
			}
			skipped = append(skipped, path)
		}
		if mark.assumeUnchanged() {
			assumed = append(assumed, path)
		}
	}
	if err := setMarks(wtPath, env, "--no-assume-unchanged", assumed); err != nil {
		return err
	}
	return setMarks(wtPath, env, "--no-skip-worktree", skipped)
}

func (d *Drift) leaveFile(path string, reason LeftReason) {
	d.Left = append(d.Left, Left{Hunk: Hunk{Path: path}, Reason: reason})
}

// read sorts the changes from the line's tip to the index env names.
func (d *Drift) read(wtPath string, env []string) error {
	tree, err := gitEnv(wtPath, env, nil, "write-tree")
	if err != nil {
		return err
	}
	out, err := runGit(wtPath, nil, nil, "diff-tree", "-r", "-z", "--raw", "--no-renames", "--no-abbrev",
		"--ignore-submodules=none", d.line.Head, tree)
	if err != nil {
		return err
	}
	pairs, err := FoldPairs(wtPath, d.line.Commits)
	if err != nil {
		return err
	}
	targetOf := map[int]int{}
	for _, p := range pairs {
		targetOf[p.FixupAt] = p.TargetAt
	}
	moving, err := movingFolds(wtPath, d.line.Branch, d.line.Commits)
	if err != nil {
		return err
	}
	fields := strings.Split(strings.TrimSuffix(string(out), "\x00"), "\x00")
	for i := 0; i+1 < len(fields); i += 2 {
		meta, path := strings.Fields(strings.TrimPrefix(fields[i], ":")), fields[i+1] // modes, ids, status
		if len(meta) != 5 {
			return fmt.Errorf("%s: a change git printed that does not read: %q", path, fields[i])
		}
		oldMode, newMode, oldID, newID := meta[0], meta[1], meta[2], meta[3]
		regular := func(mode string) bool { return strings.HasPrefix(mode, "100") }
		switch {
		case meta[4] == "A":
			d.leaveFile(path, LeftNewFile)
		case meta[4] == "D":
			d.leaveFile(path, LeftDeletedFile)
		case !regular(oldMode) || !regular(newMode):
			d.leaveFile(path, LeftType)
		default:
			if oldID == newID {
				d.leaveFile(path, LeftMode)
				continue
			}
			diff, err := diffContext(wtPath, d.line.Head, tree, path, 0)
			if err != nil {
				return err
			}
			if diff.binary {
				d.leaveFile(path, LeftBinary)
				continue
			}
			if oldMode != newMode {
				d.leaveFile(path, LeftMode)
			}
			if err := d.readFile(wtPath, path, oldID, newID, diff, targetOf, moving); err != nil {
				return err
			}
		}
	}
	return nil
}

func blobLines(dir, id string) ([]string, error) {
	data, err := runGit(dir, nil, nil, "cat-file", "blob", id)
	if err != nil {
		return nil, err
	}
	lines := strings.SplitAfter(string(data), "\n")
	if lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	return lines, nil
}

// readFile gives each hunk of diff, the change of path from the blob oldID to
// newID, its owner, or the reason it has none. moving is the folds of the line
// that a commit on top of it may re-aim, with why.
func (d *Drift) readFile(dir, path, oldID, newID string, diff fileDiff, targetOf map[int]int, moving map[int]string) error {
	before, err := blobLines(dir, oldID)
	if err != nil {
		return err
	}
	after, err := blobLines(dir, newID)
	if err != nil {
		return err
	}
	d.files[path] = before
	// owner is, per line of the tip, the commit a fold makes its owner part
	// of; a line with no entry is the base's.
	owner, reaimed := map[int]int{}, map[int]string{}
	if len(before) > 0 {
		owners, _, err := Owners(dir, d.line, path, LineSpan{1, len(before)})
		if err != nil {
			return err
		}
		for _, o := range owners {
			at, why := o.At, moving[o.At]
			for next, fold := targetOf[at]; fold; next, fold = targetOf[at] {
				at = next
				why = cmp.Or(why, moving[at])
			}
			for _, s := range o.Lines {
				for n := s.From; n <= s.To; n++ {
					owner[n] = at
					if why != "" {
						reaimed[n] = why
					}
				}
			}
		}
	}
	for _, h := range diff.hunks {
		o := ownedHunk{Hunk: Hunk{Path: path}, drop: h.oldLen}
		var deciding []int
		if h.oldLen > 0 {
			o.at = h.oldStart - 1
			o.Old = &LineSpan{h.oldStart, h.oldStart + h.oldLen - 1}
			for n := o.Old.From; n <= o.Old.To; n++ {
				deciding = append(deciding, n)
			}
		} else {
			// An insertion sits after line oldStart.
			o.at = h.oldStart
			for _, n := range []int{h.oldStart, h.oldStart + 1} {
				if n >= 1 && n <= len(before) {
					deciding = append(deciding, n)
				}
			}
		}
		if h.newLen > 0 {
			o.New = &LineSpan{h.newStart, h.newStart + h.newLen - 1}
			o.lines = after[h.newStart-1 : h.newStart-1+h.newLen]
		}
		var owners []int
		unowned, why := false, ""
		for _, n := range deciding {
			why = cmp.Or(why, reaimed[n])
			if at, ok := owner[n]; !ok {
				unowned = true
			} else if !slices.Contains(owners, at) {
				owners = append(owners, at)
			}
		}
		slices.Sort(owners)
		left := Left{Hunk: o.Hunk, Owners: owners}
		switch {
		case len(deciding) == 0:
			left.Reason = LeftNoLines
		case unowned:
			left.Reason, left.Why = LeftUnowned, "the line's base already has a line that decides it"
		case why != "":
			left.Reason, left.Why = LeftMovingFold, why
		case len(owners) > 1:
			left.Reason = LeftMixed
			if h.oldLen == 0 {
				left.Why = "it is between two commits' lines"
			}
		default:
			o.target = owners[0]
			d.owned[o.target] = append(d.owned[o.target], o)
			continue
		}
		d.Left = append(d.Left, left)
	}
	return nil
}

// tree is base, the line's tip with the hunks of chosen, with those of added
// too, written to the object store. Only the files added touches are read and
// written again.
func (d *Drift) tree(dir, base string, chosen, added []ownedHunk) (string, error) {
	byPath := map[string][]ownedHunk{}
	for _, h := range added {
		byPath[h.Path] = nil
	}
	for _, h := range append(slices.Clone(chosen), added...) {
		if of, touched := byPath[h.Path]; touched {
			byPath[h.Path] = append(of, h)
		}
	}
	contents := map[string][]byte{}
	for path, of := range byPath {
		slices.SortFunc(of, func(a, b ownedHunk) int { return cmp.Compare(a.at, b.at) })
		lines := d.files[path]
		var content strings.Builder
		at := 0
		for _, h := range of {
			content.WriteString(strings.Join(lines[at:h.at], ""))
			content.WriteString(strings.Join(h.lines, ""))
			at = h.at + h.drop
		}
		content.WriteString(strings.Join(lines[at:], ""))
		contents[path] = []byte(content.String())
	}
	return resolvedTree(dir, base, contents)
}

// Fixups is one fixup for each owner of the drift, in line order, each on top
// of the ones before it, in the object store only. probe says what a fold
// makes of each: a hunk whose context a later commit carries is moved to Left,
// as is every hunk of an owner no subject selects. A fixup is said to fold
// only when all of them, folded together, do.
func (d *Drift) Fixups(dir string, probe func(Prospect) (Probe, error)) ([]OwnedFixup, error) {
	revision, err := revisionFold(dir, d.line.Branch, d.line.Commits)
	if err != nil {
		return nil, err
	}
	line := d.line
	var out []OwnedFixup
	var chosen []ownedHunk
	base := line.Head
	targets := make([]int, 0, len(d.owned))
	for t := range d.owned {
		targets = append(targets, t)
	}
	slices.Sort(targets)
	for _, target := range targets {
		hunks := d.owned[target]
		subject, why, err := FixupSubject(dir, line.Commits, target)
		if err != nil {
			return nil, err
		}
		if why != "" {
			for _, h := range hunks {
				d.Left = append(d.Left, Left{Hunk: h.Hunk, Reason: LeftNoSubject, Owners: []int{target}, Why: why})
			}
			continue
		}
		try := func(of []ownedHunk) (Prospect, Probe, error) {
			tree, err := d.tree(dir, base, chosen, of)
			if err != nil {
				return Prospect{}, Probe{}, err
			}
			p, err := prospectOn(dir, line, target, tree, subject)
			if err != nil {
				return Prospect{}, Probe{}, err
			}
			answer, err := probe(p)
			return p, answer, err
		}
		kept := hunks
		p, answer, err := try(kept)
		if err != nil {
			return nil, err
		}
		if answer.Ahead {
			// Taken one at a time, to leave only the ones in the way.
			kept = nil
			for _, h := range hunks {
				next, said, err := try(append(slices.Clone(kept), h))
				if err != nil {
					return nil, err
				}
				if said.Ahead {
					d.Left = append(d.Left, Left{Hunk: h.Hunk, Reason: LeftDoesNotFold, Owners: []int{target}, Why: said.Why})
					continue
				}
				kept, p, answer = append(kept, h), next, said
			}
		}
		if len(kept) == 0 {
			continue
		}
		if revision != "" {
			answer = Probe{Verdict: ProbeCannotTell, Needs: -1, Why: revision}
		}
		f := OwnedFixup{Target: target, Subject: subject, Fold: answer, tree: p.tree}
		for _, h := range kept {
			f.Hunks = append(f.Hunks, h.Hunk)
		}
		out, chosen, line, base = append(out, f), append(chosen, kept...), p.Line, p.tree
	}
	// The last probe replayed the line with every fixup on it: what it could
	// not promise, none below it can.
	if n := len(out); n > 0 && out[n-1].Fold.Verdict != ProbeFolds {
		for i := range out[:n-1] {
			if out[i].Fold.Verdict == ProbeFolds {
				out[i].Fold = Probe{Verdict: ProbeCannotTell, Needs: -1,
					Why: "a fixup above it is not certain to fold: " + out[n-1].Fold.Why}
			}
		}
	}
	slices.SortStableFunc(d.Left, func(a, b Left) int {
		return cmp.Or(cmp.Compare(a.Path, b.Path), cmp.Compare(a.position(), b.position()))
	})
	return out, nil
}

// position orders the changes of one file as git prints them: a whole file
// first, then each hunk by where it is in the worktree's version, or was.
func (l Left) position() int {
	switch {
	case l.New != nil:
		return l.New.From
	case l.Old != nil:
		return l.Old.From
	}
	return 0
}

// CommitFixups commits fixups, as Fixups made them, one on another from tip,
// in the object store only, signed as commit.gpgSign says. No ref moves.
func CommitFixups(dir, tip string, fixups []OwnedFixup) ([]string, error) {
	if len(fixups) == 0 {
		return nil, errors.New("no fixup to commit")
	}
	shas := make([]string, len(fixups))
	for i, f := range fixups {
		var err error
		if tip, err = commitTree(dir, f.tree, tip, f.Subject); err != nil {
			return nil, err
		}
		shas[i] = tip
	}
	return shas, nil
}

// Entries is the index entries of the files fixups change, as the last of them
// leaves each.
func (d *Drift) Entries(dir string, fixups []OwnedFixup) ([]IndexEntry, error) {
	var paths []string
	for _, f := range fixups {
		for _, h := range f.Hunks {
			paths = append(paths, h.Path)
		}
	}
	slices.Sort(paths)
	var out []IndexEntry
	for _, path := range slices.Compact(paths) {
		e, err := entryAt(dir, fixups[len(fixups)-1].tree, path)
		if err != nil {
			return nil, err
		}
		out = append(out, IndexEntry{Mode: e.mode, ID: e.oid, Path: path, mark: d.marks[path]})
	}
	return out, nil
}
