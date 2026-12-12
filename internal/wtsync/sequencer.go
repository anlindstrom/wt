package wtsync

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// sequencerDirs resolves the sequencer's directories by name, in one git and
// in the order given, each made absolute. Where they live is git's to say, so
// they are asked for rather than built from the git dir: a worktree's
// sequencer state does not sit where a plain join would put it.
func sequencerDirs(wtPath string, names ...string) ([]string, error) {
	args := []string{"rev-parse"}
	for _, name := range names {
		args = append(args, "--git-path", name)
	}
	out, err := gitEnv(wtPath, nil, nil, args...)
	if err != nil {
		return nil, err
	}
	dirs := strings.Split(out, "\n")
	if len(dirs) != len(names) {
		return nil, fmt.Errorf("rev-parse --git-path: %d paths for %d names", len(dirs), len(names))
	}
	for i, dir := range dirs {
		if !filepath.IsAbs(dir) {
			dirs[i] = filepath.Join(wtPath, dir)
		}
	}
	return dirs, nil
}

// sequencerDir is sequencerDirs for one name.
func sequencerDir(wtPath, name string) (string, error) {
	dirs, err := sequencerDirs(wtPath, name)
	if err != nil {
		return "", err
	}
	return dirs[0], nil
}

func rebaseDir(wtPath string) (string, error) {
	return sequencerDir(wtPath, "rebase-merge")
}

// RebaseInProgress reports whether the worktree is mid-rebase under either
// backend: run forces the merge backend (rebase-merge), but a rebase someone
// started by hand with the apply backend (rebase-apply) must block too. The
// drive loop asks this at every stop, so both names are resolved in one git.
func RebaseInProgress(wtPath string) (bool, error) {
	dirs, err := sequencerDirs(wtPath, "rebase-merge", "rebase-apply")
	if err != nil {
		return false, err
	}
	for _, dir := range dirs {
		_, err := os.Stat(dir)
		if err == nil {
			return true, nil
		}
		if !os.IsNotExist(err) {
			return false, err
		}
	}
	return false, nil
}

// The sequencer's lists in the rebase's directory: the commands it has run, the
// stopped one last, and those it has left.
const (
	doneList = "done"
	todoList = "git-rebase-todo"
)

// readList is the sequencer's list name in dir, less the fixups of foldEnd's
// commit, which are no command of the line's.
func readList(dir, name string) ([]byte, error) {
	data, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		return nil, err
	}
	lines := strings.Split(string(data), "\n")
	return []byte(strings.Join(slices.DeleteFunc(lines, isFoldEnd), "\n")), nil
}

type seqCommand struct {
	// name is the command in full, also where the list has its letter.
	name string
	// id is the commit it names as the list abbreviates it, or the ref of an
	// update-ref; "" for a command that names nothing. git takes no pick or
	// fold without one.
	id string
	// sha is the full id of that commit, which readPicksAndFolds,
	// readKnownPicksAndFolds and readStackTodo look up; "" from any other.
	sha string
	// amend is a fold's -C or -c: the group takes this commit's message.
	amend bool
	line  string
}

// commandLetters is what git writes for a command under
// rebase.abbreviateCommands, and takes from a person whatever is set.
var commandLetters = map[string]string{
	"p": "pick", "r": "reword", "e": "edit", "s": "squash", "f": "fixup", "x": "exec",
	"b": "break", "d": "drop", "l": "label", "t": "reset", "m": "merge", "u": "update-ref",
}

func parseCommands(list []byte) []seqCommand {
	var cmds []seqCommand
	for _, line := range strings.Split(string(list), "\n") {
		f := strings.Fields(line)
		if len(f) == 0 || strings.HasPrefix(f[0], "#") {
			continue
		}
		c := seqCommand{name: cmp.Or(commandLetters[f[0]], f[0]), line: line}
		switch {
		case len(f) > 2 && strings.HasPrefix(f[1], "-"): // fixup -C <id>
			c.id, c.amend = f[2], true
		case len(f) > 1:
			c.id = f[1]
		}
		cmds = append(cmds, c)
	}
	return cmds
}

// readCommands is the commands of the sequencer's list name in dir, less the
// fixups of foldEnd's commit.
func readCommands(dir, name string) ([]seqCommand, error) {
	list, err := readList(dir, name)
	return parseCommands(list), err
}

func readCommandsWithFoldEnd(dir, name string) ([]seqCommand, error) {
	list, err := os.ReadFile(filepath.Join(dir, name))
	return parseCommands(list), err
}

// as is the command's line with another command's name.
func (c seqCommand) as(name string) string {
	old := strings.Fields(c.line)[0]
	_, rest, _ := strings.Cut(c.line, old)
	return name + rest
}

// subject is what the list says behind the commit, "# subject" or "subject"
// by git's version.
func (c seqCommand) subject() string {
	_, rest, _ := strings.Cut(c.line, " "+c.id+" ")
	return strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(rest), "# "))
}

func (c seqCommand) isPick() bool {
	return c.name == "pick" || c.name == "edit" || c.name == "reword"
}

func (c seqCommand) isFold() bool {
	return c.name == "fixup" || c.name == "squash"
}

// startsGroup is whether the command opens a group, the commit that the folds
// behind it go into. wt's list editor writes a pick or an edit there; a
// reword, which only a person writes, opens none.
func (c seqCommand) startsGroup() bool { return c.name == "pick" || c.name == "edit" }

// takesCheck is whether the run can stop to check the command's commit: the
// list's editor writes its breaks behind the picks it knows.
func (c seqCommand) takesCheck() bool { return c.startsGroup() }

// names is whether commit, a full id, is the one the command abbreviates.
func (c seqCommand) names(commit string) bool { return strings.HasPrefix(commit, c.id) }

// forCommit is what byCommit, keyed by full ids, has for the commit c names.
func forCommit[V any](c seqCommand, byCommit map[string]V) (found V, ok bool) {
	for commit, v := range byCommit {
		if c.names(commit) {
			return v, true
		}
	}
	return found, false
}

// isForkMark is whether the command is a fork's marker, which nothing but the
// run's read of its forks looks at: it is no layer's end, and the stops of the
// layers and the checks pass over it.
func (c seqCommand) isForkMark() bool {
	return c.name == "update-ref" && strings.HasPrefix(c.id, ForkMapPrefix)
}

// isLayerEnd is whether the command is a layer's marker.
func (c seqCommand) isLayerEnd() bool { return c.name == "update-ref" && !c.isForkMark() }

// isFoldEnd says a line of a list is the fixup of foldEnd's commit.
func isFoldEnd(line string) bool {
	return strings.HasSuffix(strings.Join(strings.Fields(line), " "), " "+foldEndSubject)
}

func picksAndFolds(cmds []seqCommand) []seqCommand {
	return slices.DeleteFunc(cmds, func(c seqCommand) bool { return !c.isPick() && !c.isFold() })
}

// readPicksAndFolds is the picks and folds of a list, each with its sha, and
// an error when one names no commit here.
func readPicksAndFolds(wtPath, name string) ([]seqCommand, error) {
	cmds, err := lookUpPicksAndFolds(wtPath, name)
	if i := slices.IndexFunc(cmds, namesNoCommit); i >= 0 {
		return nil, fmt.Errorf("the rebase's list names %s, which is no commit here", cmds[i].id)
	}
	return cmds, err
}

// readKnownPicksAndFolds is readPicksAndFolds without those that name no
// commit here.
func readKnownPicksAndFolds(wtPath, name string) ([]seqCommand, error) {
	cmds, err := lookUpPicksAndFolds(wtPath, name)
	return slices.DeleteFunc(cmds, namesNoCommit), err
}

func namesNoCommit(c seqCommand) bool { return c.sha == "" }

// lookUpPicksAndFolds is what both read: sha is "" where the id is no commit.
func lookUpPicksAndFolds(wtPath, name string) ([]seqCommand, error) {
	dir, err := rebaseDir(wtPath)
	if err != nil {
		return nil, err
	}
	cmds, err := readCommands(dir, name)
	if err != nil {
		return nil, err
	}
	cmds = picksAndFolds(cmds)
	shas, err := commitIDs(wtPath, idsOf(cmds))
	if err != nil {
		return nil, err
	}
	for i := range cmds {
		cmds[i].sha = shas[i]
	}
	return cmds, nil
}

func idsOf(cmds []seqCommand) []string {
	ids := make([]string, len(cmds))
	for i, c := range cmds {
		ids[i] = c.id
	}
	return ids
}

// lastGroup is the group to check cmds end in, its pick with the folds behind
// it; ok is false where they end in anything else.
func lastGroup(cmds []seqCommand) (pick seqCommand, folds []seqCommand, ok bool) {
	at := len(cmds) - 1
	for at > 0 && cmds[at].isFold() {
		at--
	}
	if at < 0 || !cmds[at].takesCheck() {
		return seqCommand{}, nil, false
	}
	return cmds[at], cmds[at+1:], true
}

// commitIDs is the full id of the commit each of ids names, "" where it names
// none, read with one git call: a list is read at every stop.
func commitIDs(wtPath string, ids []string) ([]string, error) {
	out := make([]string, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	var in strings.Builder
	for _, id := range ids {
		in.WriteString(id + "^{commit}\n")
	}
	answers, err := gitEnv(wtPath, nil, strings.NewReader(in.String()), "cat-file", "--batch-check=%(objectname) %(objecttype)")
	if err != nil {
		return nil, err
	}
	for i, line := range strings.Split(answers, "\n") {
		if sha, kind, _ := strings.Cut(line, " "); i < len(out) && kind == "commit" {
			out[i] = sha
		}
	}
	return out, nil
}

// TodoHash is a hash of the sequencer's list of what is still to replay in
// the rebase in wtPath, "" when it cannot be read.
func TodoHash(wtPath string) string {
	file, err := sequencerDir(wtPath, "rebase-merge/"+todoList)
	if err != nil {
		return ""
	}
	b, err := os.ReadFile(file)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// rewrittenCommit is a commit the rebase replayed, from, and the one it made of it.
type rewrittenCommit struct{ from, to string }

// readRewritten is git's own record, in the rebase's directory dir, of what it
// has rewritten so far.
func readRewritten(dir string) ([]rewrittenCommit, error) {
	b, err := os.ReadFile(filepath.Join(dir, "rewritten-list"))
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	var rewritten []rewrittenCommit
	for _, line := range strings.Split(string(b), "\n") {
		if f := strings.Fields(line); len(f) >= 2 {
			rewritten = append(rewritten, rewrittenCommit{from: f[0], to: f[1]})
		}
	}
	return rewritten, nil
}

// Progress is where a stopped rebase is: the pick it is at among the picks,
// and the last command the sequencer ran, which is what stopped it — pick
// for a conflict, and the edit or break a run puts in the list around a pick
// that may need a version lift.
type Progress struct {
	Index   int
	Total   int
	Commit  string
	Subject string
	Command string
	// Applied says the sequencer stopped after applying the pick, for an
	// edit: HEAD is past the pick (or, when git dropped the pick as empty,
	// unmoved), and there is nothing unmerged. git marks the first with
	// amend; from 2.56 it does not mark the second, so an edit stop without
	// MERGE_MSG, which git writes at a conflict and keeps until the commit,
	// is applied too. A fixup or squash that conflicts leaves amend as well,
	// since its result is to be folded into HEAD, but it also leaves
	// MERGE_MSG: that is a conflict, not an applied pick.
	Applied bool
	// done is the commit the last command the sequencer ran names, "" for
	// none: unlike Commit it is there after a person's own cherry-pick of
	// several commits at the stop.
	done string
}

// RebaseProgress reads the sequencer's own bookkeeping: the commands done
// and the commands left for the position, stopped-sha for the commit,
// message for its subject. The position counts picks, not lines: msgnum and
// end count every line of the list, and a run's list carries a break before
// each pick that may need a version lift, which would put every stop after
// it one line further along than the commit it is at.
func RebaseProgress(wtPath string) (Progress, error) {
	dirs, err := sequencerDirs(wtPath, "rebase-merge", "MERGE_MSG")
	if err != nil {
		return Progress{}, err
	}
	dir, mergeMsg := dirs[0], dirs[1]
	var p Progress
	done, err := readList(dir, doneList)
	if err != nil {
		return p, fmt.Errorf("rebase progress: %w", err)
	}
	todo, err := readList(dir, todoList)
	if err != nil {
		return p, fmt.Errorf("rebase progress: %w", err)
	}
	ran := parseCommands(done)
	p.Index = countPicks(ran)
	p.Total = p.Index + countPicks(parseCommands(todo))
	var last seqCommand
	if len(ran) > 0 {
		last = ran[len(ran)-1]
	}
	p.Command, p.done = last.name, last.id
	if b, err := os.ReadFile(filepath.Join(dir, "stopped-sha")); err == nil {
		p.Commit = strings.TrimSpace(string(b))
	}
	if b, err := os.ReadFile(filepath.Join(dir, "message")); err == nil {
		p.Subject, _, _ = strings.Cut(strings.TrimSpace(string(b)), "\n")
	}
	// A fixup or squash's message is the combined one, headed by a comment
	// line; the commit it is applying is the last line of done.
	if strings.HasPrefix(p.Subject, "#") {
		p.Subject = last.subject()
	}
	_, mergeErr := os.Stat(mergeMsg)
	conflicted := mergeErr == nil
	if _, err := os.Stat(filepath.Join(dir, "amend")); err == nil {
		p.Applied = !conflicted
	} else if p.Command == "edit" && os.IsNotExist(mergeErr) {
		p.Applied = true
	}
	return p, nil
}

// countPicks counts the commands of cmds that apply a commit.
func countPicks(cmds []seqCommand) (picks int) {
	for _, c := range cmds {
		if c.isPick() || c.isFold() || c.name == "merge" {
			picks++
		}
	}
	return picks
}

// RebaseTarget is what a merge-backend rebase in progress was started with,
// as the sequencer recorded it: the ref it moves when it finishes
// (head-name), the commit it replays onto (onto), and the tip it started
// from (orig-head).
type RebaseTarget struct {
	HeadName string
	Onto     string
	OrigHead string
}

// ReadRebaseTarget reads a merge-backend rebase's head-name, onto and
// orig-head. ok is false when there is no rebase-merge directory: no rebase
// at all, or one on the apply backend, which no run ever starts.
func ReadRebaseTarget(wtPath string) (RebaseTarget, bool, error) {
	dir, err := rebaseDir(wtPath)
	if err != nil {
		return RebaseTarget{}, false, err
	}
	if _, err := os.Stat(dir); os.IsNotExist(err) {
		return RebaseTarget{}, false, nil
	} else if err != nil {
		return RebaseTarget{}, false, err
	}
	read := func(name string) (string, error) {
		b, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			return "", fmt.Errorf("rebase %s: %w", name, err)
		}
		return strings.TrimSpace(string(b)), nil
	}
	var t RebaseTarget
	if t.HeadName, err = read("head-name"); err != nil {
		return t, true, err
	}
	if t.Onto, err = read("onto"); err != nil {
		return t, true, err
	}
	if t.OrigHead, err = read("orig-head"); err != nil {
		return t, true, err
	}
	return t, true, nil
}
