package wtsync

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/anlindstrom/wt/internal/git"
)

// commitTimeout is the deadline of the commit a fixup makes: signing may wait
// for a person.
const commitTimeout = 10 * time.Minute

// FixupSubject is the subject of a new fixup at the top of the line commits
// that a fold takes into commits[target] and no other commit: its subject
// when no other commit of the line has it, else an id of it. why is set when
// commits[target] takes no fixup, or no subject selects it. Revisions are
// read in dir, as the run reads them in the line's worktree.
func FixupSubject(dir string, commits []string, target int) (subject, why string, err error) {
	read, err := readMoveCommits(dir, commits)
	if err != nil {
		return "", "", err
	}
	all := make([]lineCommit, len(read))
	index := map[string]int{}
	shared := 0
	for i, c := range read {
		all[i] = lineCommit{c.sha, c.subject}
		index[c.sha] = i
		if c.subject == read[target].subject {
			shared++
		}
	}
	c := all[target]
	who := fmt.Sprintf("%s %q", git.ShortID(c.sha, 7), oneLinePlan(c.subject))
	switch {
	case isMove(c.subject):
		return "", who + " is a move! commit, which the fold drops: it takes no fixup", nil
	case isFold(c.subject):
		j, ok := foldTarget(dir, all[:target], c.subject, index)
		for ok && isFold(all[j].subject) {
			j, ok = foldTarget(dir, all[:j], all[j].subject, index)
		}
		if !ok {
			return "", who + " is itself folded into another commit, which its subject does not name alone: it takes no fixup", nil
		}
		return "", fmt.Sprintf("%s is itself folded into %s %q: name that commit", who, git.ShortID(all[j].sha, 7), oneLinePlan(all[j].subject)), nil
	}
	selects := func(name string) bool {
		j, ok := foldTarget(dir, all, "fixup! "+name, index)
		return ok && j == target
	}
	if shared == 1 && selects(c.subject) {
		return "fixup! " + c.subject, "", nil
	}
	if id := offeredID(dir, all, index, target); id != "" && selects(id) {
		return "fixup! " + id, "", nil
	}
	return "", "no fixup subject selects " + who + " alone: other commits' subjects spell its subject and every id of it", nil
}

// StagedFile is a path the index changes from HEAD, and git's status letter
// for the change: A, M, D or T.
type StagedFile struct {
	Status string `json:"status"`
	Path   string `json:"path"`
}

// IndexOverride is the environment variable that points git at another index
// or repository than the worktree's own, "" for none.
func IndexOverride() string {
	for _, name := range []string{"GIT_INDEX_FILE", "GIT_DIR", "GIT_WORK_TREE", "GIT_COMMON_DIR"} {
		if _, set := os.LookupEnv(name); set {
			return name
		}
	}
	return ""
}

// HeldIndex is a worktree's index held still: git's own index lock is taken,
// so no git command stages, merges, rebases or switches branches there until
// Release, and Copy is the index as it was then.
type HeldIndex struct {
	Copy    string
	index   string
	once    sync.Once
	release []func()
}

// install makes the held copy, with entries set in it, the worktree's index.
// The lock stays: the new index is written beside it and renamed over the old
// one. The held copy keeps the index as it was, and each entry its marks.
func (h *HeldIndex) install(wtPath string, entries []IndexEntry) error {
	next := h.Copy + ".next"
	if err := copyIndex(h.Copy, next); err != nil {
		return err
	}
	env := []string{"GIT_INDEX_FILE=" + next}
	if err := setEntries(wtPath, env, entries); err != nil {
		return err
	}
	var assumed, skipped []string
	for _, e := range entries {
		if e.mark.assumeUnchanged() {
			assumed = append(assumed, e.Path)
		}
		if e.mark.skipWorktree() {
			skipped = append(skipped, e.Path)
		}
	}
	if err := setMarks(wtPath, env, "--assume-unchanged", assumed); err != nil {
		return err
	}
	if err := setMarks(wtPath, env, "--skip-worktree", skipped); err != nil {
		return err
	}
	return h.replaceIndex(next)
}

// replaceIndex renames a copy of from over the worktree's index, whose lock h
// holds.
func (h *HeldIndex) replaceIndex(from string) error {
	info, err := os.Stat(h.index)
	if err != nil {
		return err
	}
	beside, err := os.CreateTemp(filepath.Dir(h.index), "wt-index-*")
	if err != nil {
		return err
	}
	defer os.Remove(beside.Name()) //nolint:errcheck // gone once renamed
	if err := beside.Close(); err != nil {
		return err
	}
	if err := copyIndex(from, beside.Name()); err != nil {
		return err
	}
	if err := os.Chmod(beside.Name(), info.Mode().Perm()); err != nil {
		return err
	}
	return os.Rename(beside.Name(), h.index)
}

// indexMark is the letter ls-files -v gives an entry git is told not to look
// at, "" for one it looks at.
type indexMark string

// A lowercase letter is assume-unchanged; S and s are skip-worktree.
func (m indexMark) assumeUnchanged() bool { return m != "" && string(m) == strings.ToLower(string(m)) }

func (m indexMark) skipWorktree() bool { return m == "S" || m == "s" }

// indexMarks is the marked paths of the index env names.
func indexMarks(wtPath string, env []string) (map[string]indexMark, error) {
	out, err := runGit(wtPath, env, nil, "ls-files", "-v", "-z")
	if err != nil {
		return nil, err
	}
	marks := map[string]indexMark{}
	for _, e := range strings.Split(string(out), "\x00") {
		if tag, path, ok := strings.Cut(e, " "); ok && (tag != strings.ToUpper(tag) || tag == "S") {
			marks[path] = indexMark(tag)
		}
	}
	return marks, nil
}

// setMarks runs update-index's flag, a mark or its undoing, on paths in the
// index env names.
func setMarks(wtPath string, env []string, flag string, paths []string) error {
	if len(paths) == 0 {
		return nil
	}
	_, err := gitEnv(wtPath, env, strings.NewReader(strings.Join(paths, "\x00")+"\x00"), "update-index", flag, "-z", "--stdin")
	return err
}

// copyIndex writes the index at from to to, with its time of writing: git
// reads a file as unchanged by its stat data only when the file is older than
// the index.
func copyIndex(from, to string) error {
	info, err := os.Stat(from)
	if err != nil {
		return err
	}
	data, err := os.ReadFile(from)
	if err != nil {
		return err
	}
	if err := os.WriteFile(to, data, 0o600); err != nil { //nolint:gosec // wt's own temporary copy, or the index lock it holds
		return err
	}
	return os.Chtimes(to, info.ModTime(), info.ModTime())
}

// privateIndex is a copy of the index of the worktree at wtPath for git to
// write in its stead. why is set when there is no index.
func privateIndex(wtPath string) (path string, cleanup func(), why string, err error) {
	index, _, why, err := indexFiles(wtPath)
	if err != nil || why != "" {
		return "", nil, why, err
	}
	path, cleanup, err = scratchIndex()
	if err != nil {
		return "", nil, "", err
	}
	if err := copyIndex(index, path); err != nil {
		cleanup()
		return "", nil, "", err
	}
	return path, cleanup, "", nil
}

// IndexEntry is a file as an index or a tree holds it, with the mark the
// worktree's index had on it when it was read.
type IndexEntry struct {
	Mode, ID, Path string
	mark           indexMark
}

// setEntries sets entries in the index env names.
func setEntries(dir string, env []string, entries []IndexEntry) error {
	var info strings.Builder
	for _, e := range entries {
		fmt.Fprintf(&info, "%s %s\t%s\x00", e.Mode, e.ID, e.Path)
	}
	_, err := gitEnv(dir, env, strings.NewReader(info.String()), "update-index", "-z", "--index-info")
	return err
}

// Release lets go of the index. Only the first call does anything: a second
// would remove a lock another git has taken since.
func (h *HeldIndex) Release() {
	h.once.Do(func() {
		for i := len(h.release) - 1; i >= 0; i-- {
			h.release[i]()
		}
	})
}

// indexFiles is the worktree's index and its lock, and why no commit can be
// made of it: there is no index.
func indexFiles(wtPath string) (index, lock, why string, err error) {
	paths, err := sequencerDirs(wtPath, "index", "index.lock")
	if err != nil {
		return "", "", "", err
	}
	if _, err := os.Stat(paths[0]); errors.Is(err, os.ErrNotExist) {
		why = "there is no index at " + paths[0] + " (no index; nothing is staged)"
	} else if err != nil {
		return "", "", "", err
	}
	return paths[0], paths[1], why, nil
}

// IndexBlocked is why the index of the worktree at wtPath cannot be held, ""
// when it can: what HoldIndex would say, read without writing anything.
func IndexBlocked(wtPath string) (string, error) {
	_, lock, why, err := indexFiles(wtPath)
	if err != nil {
		return "", err
	}
	if _, err := os.Lstat(lock); errors.Is(err, os.ErrNotExist) {
		return why, nil
	} else if err != nil {
		return "", err
	}
	return indexLockedBy(lock), nil
}

func indexLockedBy(lock string) string {
	return lock + " exists: another git is writing the index, or one was killed and left it"
}

// HoldIndex takes the index lock of the worktree at wtPath. why is set when
// someone else holds it, or there is no index. A caller that a signal may end
// releases it then too.
func HoldIndex(wtPath string) (held *HeldIndex, why string, err error) {
	index, lock, why, err := indexFiles(wtPath)
	if err != nil {
		return nil, "", err
	}
	h := &HeldIndex{index: index}
	f, err := os.OpenFile(lock, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if errors.Is(err, os.ErrExist) {
		return nil, indexLockedBy(lock), nil
	} else if err != nil {
		return nil, "", err
	}
	h.release = append(h.release, func() { _ = os.Remove(lock) })
	defer func() {
		if held == nil {
			h.Release()
		}
	}()
	if err := f.Close(); err != nil || why != "" {
		return nil, why, err
	}
	copied, cleanup, err := scratchIndex()
	if err != nil {
		return nil, "", err
	}
	h.release = append(h.release, cleanup)
	if err := copyIndex(index, copied); err != nil {
		return nil, "", err
	}
	h.Copy = copied
	return h, "", nil
}

// Staged is what a commit of an index of the worktree at wtPath would change:
// the worktree's own, or the copy index names when not "". why is set when
// there is nothing to commit, or a path is unmerged.
func Staged(wtPath, index string) (files []StagedFile, why string, err error) {
	var env []string
	if index != "" {
		env = []string{"GIT_INDEX_FILE=" + index}
	}
	files, why, err = indexChanges(wtPath, env, "HEAD")
	if err == nil && why == "" && len(files) == 0 {
		why = "nothing is staged: stage what the fixup holds (git add) first"
	}
	return files, why, err
}

// indexChanges is what the index env names changes from the commit from. why
// is set when a path is unmerged. An intent-to-add entry is no change.
func indexChanges(wtPath string, env []string, from string) (files []StagedFile, why string, err error) {
	unmerged, err := gitEnv(wtPath, env, nil, "ls-files", "--unmerged")
	if err != nil {
		return nil, "", err
	}
	if unmerged != "" {
		return nil, "the index has unmerged paths: resolve them first", nil
	}
	out, err := gitEnv(wtPath, env, nil, "diff-index", "--cached", "--name-status", "-z", "--no-renames",
		"--ignore-submodules=none", "--ita-invisible-in-index", from, "--")
	if err != nil {
		return nil, "", err
	}
	f := strings.Split(strings.TrimSuffix(out, "\x00"), "\x00")
	for i := 0; i+1 < len(f); i += 2 {
		files = append(files, StagedFile{Status: f[i], Path: f[i+1]})
	}
	return files, "", nil
}

// CommitStaged commits the tree of the held index on tip, the commit branch is
// at, with the subject, and moves branch to it, only from tip. The commit is
// built in the object store, signed when commit.gpgSign says so, and checked
// before the branch moves: no commit hook runs. proceed is asked last, with
// the branch ready to move, and false leaves it. The index is not written: it
// holds what was committed. A commit returned with an error is on the branch;
// an error alone says what became of the branch.
func CommitStaged(wtPath string, held *HeldIndex, branch, tip, subject string, proceed func() bool) (string, error) {
	nothing := func(format string, a ...any) (string, error) {
		return "", fmt.Errorf(format+"; nothing is committed", a...)
	}
	tree, err := gitEnv(wtPath, []string{"GIT_INDEX_FILE=" + held.Copy}, nil, "write-tree")
	if err != nil {
		return nothing("the staged tree could not be written: %s", git.Reason(err))
	}
	commit, err := commitTree(wtPath, tree, tip, subject)
	if err != nil {
		return nothing("%s", err)
	}
	ref := "refs/heads/" + branch
	moveErr := publish(wtPath, ref, tip, commit, proceed)
	if moveErr == nil {
		return commit, nil
	}
	// A git that failed or timed out may have moved the branch all the same.
	switch at, err := gitEnv(wtPath, nil, nil, "rev-parse", "--verify", ref); {
	case err != nil:
		return "", fmt.Errorf("moving %s failed (%s), and where it is now could not be read: look before trying again", branch, git.Reason(moveErr))
	case at == commit:
		return commit, fmt.Errorf("%s is committed, but git update-ref reported a failure: %s", git.ShortID(commit, 7), git.Reason(moveErr))
	case at != tip:
		return nothing("%s moved to %s meanwhile", branch, git.ShortID(at, 7))
	}
	return nothing("%s", git.Reason(moveErr))
}

// commitTree commits tree on parent with the subject, in the object store
// only, signed when commit.gpgSign says so, and checks what it built. No
// commit hook runs.
func commitTree(wtPath, tree, parent, subject string) (string, error) {
	sign, code, err := gitEnvAllow(wtPath, nil, nil, 1, "config", "--type=bool", "--get", "commit.gpgsign")
	if err != nil {
		return "", fmt.Errorf("commit.gpgsign could not be read: %s", git.Reason(err))
	}
	args := []string{"commit-tree", tree, "-p", parent, "-F", "-"}
	if code == 0 && sign == "true" {
		args = append(args, "-S")
	}
	out, err := git.Exec(git.Opts{Dir: wtPath, Stdin: strings.NewReader(subject + "\n"), Timeout: commitTimeout}, args...)
	if err != nil {
		return "", fmt.Errorf("git commit-tree failed: %s", git.Reason(err))
	}
	commit := strings.TrimSpace(string(out))
	made, err := gitEnv(wtPath, nil, nil, "log", "-1", "--format=%T%x00%P%x00%s", commit)
	if err != nil {
		return "", fmt.Errorf("the commit built could not be read: %s", git.Reason(err))
	}
	if made != tree+"\x00"+parent+"\x00"+subject {
		return "", errors.New("the commit built is not the one asked for")
	}
	return commit, nil
}

// StaleFixups is why fixups built on tip, which set entries, cannot be
// published to the worktree whose index is held: branch, the index or a mark
// on one of those files has changed since they were read.
func StaleFixups(wtPath string, held *HeldIndex, branch, tip string, entries []IndexEntry) (string, error) {
	ref := "refs/heads/" + branch
	if head, code, err := gitEnvAllow(wtPath, nil, nil, 1, "symbolic-ref", "--quiet", "HEAD"); err != nil {
		return "", err
	} else if code != 0 || head != ref {
		return branch + " is no longer checked out here", nil
	}
	if at, err := gitEnv(wtPath, nil, nil, "rev-parse", "--verify", ref); err != nil {
		return "", err
	} else if at != tip {
		return fmt.Sprintf("%s moved to %s meanwhile", branch, git.ShortID(at, 7)), nil
	}
	env := []string{"GIT_INDEX_FILE=" + held.Copy}
	staged, why, err := indexChanges(wtPath, env, tip)
	if err != nil || why != "" {
		return why, err
	}
	if len(staged) > 0 {
		return "the index changed meanwhile: " + staged[0].Path + " is staged", nil
	}
	marks, err := indexMarks(wtPath, env)
	if err != nil {
		return "", err
	}
	for _, e := range entries {
		if marks[e.Path] != e.mark {
			return "the assume-unchanged or skip-worktree mark of " + e.Path + " changed meanwhile", nil
		}
	}
	return "", nil
}

// PublishFixups sets entries, what the commits up to final change, in the held
// index and then moves branch from tip to final, only from tip: written in the
// other order, an interruption would leave an index that undoes the commits.
// The lock on the index is held across both, so no git stages anything between
// them, and a branch that does not move leaves the index as it was. committed
// is whether branch took the commits; with an error it says what became of
// the branch and the index. A caller lets no signal end the process before
// this returns.
func PublishFixups(wtPath string, held *HeldIndex, branch, tip, final string, entries []IndexEntry) (committed bool, err error) {
	if err := held.install(wtPath, entries); err != nil {
		return false, fmt.Errorf("the index could not be written: %s; nothing is committed", git.Reason(err))
	}
	ref := "refs/heads/" + branch
	moveErr := publish(wtPath, ref, tip, final, func() bool { return true })
	if moveErr == nil {
		return true, nil
	}
	// A git that failed or timed out may have moved the branch all the same.
	at, gone, err := refAt(wtPath, ref)
	why := git.Reason(moveErr)
	switch {
	case gone:
		why = branch + " was deleted meanwhile"
	case err != nil:
		return false, fmt.Errorf("moving %s failed (%s), and where it is now could not be read: the index holds the changes staged; look at the branch before git reset", branch, why)
	case at == final:
		return true, fmt.Errorf("%s is committed, but git update-ref reported a failure: %s", git.ShortID(final, 7), why)
	case at != tip:
		why = fmt.Sprintf("%s moved to %s meanwhile", branch, git.ShortID(at, 7))
	}
	if err := held.replaceIndex(held.Copy); err != nil {
		return false, fmt.Errorf("%s; nothing is committed, and the changes are left staged (%s): git reset unstages them", why, git.Reason(err))
	}
	return false, fmt.Errorf("%s; nothing is committed", why)
}

// refAt is the commit ref is at. gone is that there is no such ref, which git
// says apart from a ref it cannot read.
func refAt(wtPath, ref string) (commit string, gone bool, err error) {
	if _, code, err := gitEnvAllow(wtPath, nil, nil, 2, "show-ref", "--exists", ref); err != nil || code == 2 {
		return "", code == 2, err
	}
	commit, err = gitEnv(wtPath, nil, nil, "rev-parse", "--verify", ref)
	return commit, false, err
}

// publish moves ref, which HEAD is bound to, from tip to commit in one
// transaction of git update-ref. Prepared, git holds the locks of ref and of
// HEAD, so neither binding can change: both are read then, and the
// transaction is committed only when they hold and proceed agrees.
func publish(wtPath, ref, tip, commit string, proceed func() bool) error {
	cmd := exec.Command("git", "update-ref", "--no-deref", "-m", "wt sync fixup", "--stdin")
	cmd.Dir = wtPath
	cmd.Env = git.Environ("GIT_TERMINAL_PROMPT=0")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	in, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	ran := make(chan error, 1)
	go func() {
		timedOut, _, err := git.RunBounded(gitDeadline, cmd)
		switch {
		case timedOut:
			err = fmt.Errorf("git update-ref did not answer in %s", gitDeadline)
		case err != nil:
			err = fmt.Errorf("git update-ref: %s (%w)", strings.TrimSpace(stderr.String()), err)
		}
		ran <- err
	}()
	// end sends the transaction's last word and waits for git to leave.
	end := func(word string) error {
		_, werr := io.WriteString(in, word)
		cerr := in.Close()
		if err := <-ran; err != nil {
			return err
		}
		return errors.Join(werr, cerr)
	}
	if _, err := fmt.Fprintf(in, "start\nupdate %s %s %s\nprepare\n", ref, commit, tip); err != nil {
		return errors.Join(end(""), err)
	}
	for answers := bufio.NewScanner(out); ; {
		if !answers.Scan() {
			if err := end(""); err != nil {
				return err
			}
			return errors.New("git update-ref did not prepare the move")
		}
		if answers.Text() == "prepare: ok" {
			break
		}
	}
	refused := func(why string) error {
		return errors.Join(errors.New(why), end("abort\n"))
	}
	if _, code, err := gitEnvAllow(wtPath, nil, nil, 1, "symbolic-ref", "--quiet", ref); err != nil {
		return errors.Join(err, end("abort\n"))
	} else if code == 0 {
		return refused(ref + " is a symbolic ref now, not a branch of its own")
	}
	if head, err := gitEnv(wtPath, nil, nil, "symbolic-ref", "--quiet", "HEAD"); err != nil || head != ref {
		return refused(strings.TrimPrefix(ref, "refs/heads/") + " is no longer checked out here")
	}
	if !proceed() {
		return refused("interrupted")
	}
	return end("commit\n")
}

// Locked is why a run holds the worktree whose git dir is gitDir, "" when
// none does: what Acquire would refuse with, read without writing anything.
func Locked(gitDir string, now time.Time) (string, error) {
	l, ok, err := ReadLock(gitDir)
	if err != nil || !ok || !LockLive(l, now) {
		return "", err
	}
	return lockHeld(l, now).Error(), nil
}
