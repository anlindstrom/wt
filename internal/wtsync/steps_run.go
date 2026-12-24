package wtsync

import (
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/anlindstrom/wt/internal/git"
	"github.com/anlindstrom/wt/internal/printable"
	"github.com/anlindstrom/wt/internal/repo"
)

// StepsEnd is what the steps after a rebase came to.
type StepsEnd struct {
	Ran []DeferredResult
	// Tip is where wt left the branch: the rebased tip, or the last commit it
	// made of a step's output.
	Tip string
	// Moved is why the branch is no longer at Tip, "" when it is: somebody
	// committed meanwhile, or a step did. Elsewhere is that the worktree is on
	// another branch, where no command finds it by its name.
	Moved     string
	Elsewhere bool
}

// RunAfterSteps runs the steps of after that are due, in order, in the worktree at
// wtPath, where wt left branch at tip. It commits a step's output when it changes
// tracked files and the step declares a message. rec, whose Begin wrote the steps
// down, is told of each one done; nil writes nothing.
//
// A failed step is owed, never undone, and stops the steps after it: its
// half-written files must not be swept into a later step's commit. One that cannot
// run for a need leaves nothing half-written, so the steps after it still run. A
// commit git or a hook refuses is a step failure too, not a returned error: the
// rebase stands and the output stays in the worktree. So is a commit or a staged
// file that is not wt's: what cannot be told from the step's output is not
// committed, and a commit wt did not make is never its tip.
//
// The error return is for a record that could not be written, or a commit it made
// that could not be read: the run stops there.
func RunAfterSteps(wtPath, branch, tip string, after []AfterStep, log io.Writer, rec *StepsRecord) (StepsEnd, error) {
	s := &stepsRun{path: wtPath, branch: branch, tip: tip, log: log, timeout: DeferTimeout, rec: rec}
	return s.runAll(after)
}

// stepsRun is RunAfterSteps at work; tip is StepsEnd.Tip as it goes.
type stepsRun struct {
	path, branch, tip string
	log               io.Writer
	timeout           time.Duration
	rec               *StepsRecord
}

func (s *stepsRun) runAll(after []AfterStep) (StepsEnd, error) {
	var ran []DeferredResult
	failed := ""
	for _, a := range after {
		r := DeferredResult{Step: a.Step}
		// The gate first: a step that is not due is skipped, and only one
		// that is due is owed behind an earlier failure.
		switch {
		case !a.Due:
			r.Why = "no listed path changed"
		case failed != "":
			r.Why, r.Blocked = "not run: an earlier step failed: "+failed, failed
		case a.Unavailable != "":
			r.Why, r.Err = a.Unavailable, errors.New(a.Unavailable)
		default:
			if err := s.run(&r); err != nil {
				return StepsEnd{Ran: append(ran, r), Tip: s.tip}, err
			}
			if r.Err != nil {
				failed = a.Step.Run
			}
		}
		ran = append(ran, r)
	}
	_, on := repo.OnBranch(s.path, s.branch)
	return StepsEnd{Ran: ran, Tip: s.tip, Moved: s.moved(), Elsewhere: !on}, s.rec.notDone(ran)
}

// run runs r's step, commits its output and tells rec. r.Err is why the step is
// owed; the error is of a record.
func (s *stepsRun) run(r *DeferredResult) error {
	found, why := s.ready()
	if why != "" {
		r.Why = "not run: " + why
		r.Err = errors.New(r.Why)
		return nil
	}
	r.Ran = true
	if s.log != nil {
		fmt.Fprintf(s.log, "  ▸ %s  (do not edit in this worktree until it is done)\n", r.Step.Run)
	}
	var changed []string
	r.Output, r.Elapsed, r.Err = runStep(s.path, r.Step.Run, s.timeout)
	if r.Err == nil {
		changed, r.Err = s.output(found)
	}
	if r.Err == nil && len(changed) > 0 && r.Step.Commit == "" {
		r.Err = errors.New("left tracked changes but declares no commit")
	}
	if r.Err == nil && len(changed) > 0 {
		return s.commit(r, found, changed)
	}
	if r.Err == nil {
		return s.rec.done(r.Step.Run)
	}
	return nil
}

// stepStart is the worktree as a step finds it.
type stepStart struct {
	index *indexCopy
	// behind is each submodule whose checkout is not at the commit the index names,
	// and the commit it is at. A rebase leaves it there, so that is no change of
	// anybody's until the step moves it.
	behind map[string]string
	// untracked is each file there that is not in index, ignored ones too.
	untracked map[string]bool
}

// isNew is whether path was not there, so that staging it adds a file of the step's.
func (f *stepStart) isNew(path string) bool {
	_, tracked := f.index.entries[path]
	return !tracked && !f.untracked[path]
}

// ready is the worktree as the step about to run finds it; why it is not to run, "".
func (s *stepsRun) ready() (found *stepStart, why string) {
	if moved := s.moved(); moved != "" {
		return nil, moved
	}
	// The index first: what is staged after it differs from it later.
	index, err := readIndex(s.path)
	if err != nil {
		return nil, "the index could not be read: " + err.Error()
	}
	changes, err := statusPaths(s.path)
	if err != nil {
		return nil, "status could not be read: " + err.Error()
	}
	untracked, err := index.untracked()
	if err != nil {
		return nil, "the untracked files could not be read: " + err.Error()
	}
	found = &stepStart{index: index, behind: map[string]string{}, untracked: untracked}
	for _, c := range changes {
		if c.staged || !found.index.isSubmodule(c.path) {
			return nil, "the worktree has changes that are not wt's"
		}
		if found.behind[c.path], err = s.submoduleHead(c.path); err != nil {
			return nil, "where " + c.path + " is could not be read: " + err.Error()
		}
	}
	return found, ""
}

func (s *stepsRun) submoduleHead(path string) (string, error) {
	return gitEnv(filepath.Join(s.path, filepath.FromSlash(path)), nil, nil, "rev-parse", "HEAD")
}

// output is the paths the step that has run changed: tracked ones, and new ones it
// staged, which found's index then holds too. The error is a sign that somebody else
// was in the worktree, or that nothing can be told.
func (s *stepsRun) output(found *stepStart) (changed []string, err error) {
	changes, err := statusPaths(s.path)
	if err != nil {
		return nil, fmt.Errorf("status could not be read: %w", err)
	}
	for _, c := range changes {
		if was, ok := found.behind[c.path]; ok {
			at, err := s.submoduleHead(c.path)
			if err != nil {
				return nil, fmt.Errorf("where %s is could not be read: %w", c.path, err)
			}
			if at == was {
				continue
			}
		}
		changed = append(changed, c.path)
	}
	if moved := s.moved(); moved != "" {
		left := "what the step changed is left uncommitted"
		if len(changed) == 0 {
			left = "a step that commits by itself has to declare commit: instead"
		}
		return nil, fmt.Errorf("%s; %s", moved, left)
	}
	now, err := readIndex(s.path)
	if err != nil {
		return nil, fmt.Errorf("the index could not be read: %w", err)
	}
	if staged := slices.DeleteFunc(now.differs(found.index), found.isNew); len(staged) > 0 {
		way := "a step adds its files with git add -N"
		if slices.ContainsFunc(staged, func(p string) bool { return found.untracked[p] }) {
			way = "a file an earlier try of the step left untracked has to be removed before the next"
		}
		return nil, fmt.Errorf("%s staged while it ran, by the step or somebody else: nothing is committed, and the index is as it was left; %s", pathsAre(staged), way)
	}
	found.index = now
	return changed, nil
}

// moved is why the branch is not where wt left it, "" when it is.
func (s *stepsRun) moved() string {
	if _, on := repo.OnBranch(s.path, s.branch); !on {
		return s.path + " is no longer on " + s.branch
	}
	head, err := gitEnv(s.path, nil, nil, "rev-parse", "HEAD")
	if err != nil {
		return "where " + s.branch + " is could not be read: " + err.Error()
	}
	if head == s.tip {
		return ""
	}
	on, err := git.IsAncestor(git.Opts{Dir: s.path}, s.tip, head)
	if err != nil || !on {
		return fmt.Sprintf("%s was moved to %s, not by wt", s.branch, git.ShortID(head, 7))
	}
	log, err := gitEnv(s.path, nil, nil, "log", "--format=%h %s", s.tip+".."+head)
	if err != nil {
		return fmt.Sprintf("%s has commits up to %s that are not wt's", s.branch, git.ShortID(head, 7))
	}
	commits := strings.Split(log, "\n")
	if len(commits) == 1 {
		return fmt.Sprintf("%s has a commit that is not wt's: %s", s.branch, commits[0])
	}
	return fmt.Sprintf("%s has %d commits that are not wt's: %s", s.branch, len(commits), strings.Join(commits, ", "))
}

// commit commits changed, what r's step changed. Hooks run: a repository's
// pre-commit and commit-msg apply to a deferred commit like any other, and one that
// refuses makes the step owed rather than failing the run.
func (s *stepsRun) commit(r *DeferredResult, found *stepStart, changed []string) error {
	staged, err := s.stage(r.Step, found, changed)
	var said string
	if err == nil {
		said, err = gitEnv(s.path, rebaseEnv, nil, "-c", "core.abbrev=no", "commit", "--no-gpg-sign", "-m", r.Step.Commit)
	}
	if err != nil {
		r.Err = fmt.Errorf("commit failed: %w", err)
		// With a commit of somebody's in between, the index from before the step
		// would undo that commit's changes in the next.
		if staged != nil && s.moved() == "" {
			if why := found.index.putOver(staged); why != "" {
				r.Err = fmt.Errorf("%w; %s", r.Err, why)
			}
		}
		return nil
	}
	parent := s.tip
	made, why, err := s.made(said, changed)
	if err != nil {
		return fmt.Errorf("%s: its commit could not be read: %w", r.Step.Run, err)
	}
	if why != "" {
		r.Err = fmt.Errorf("its commit %s: %s", why, s.moved())
		return nil
	}
	s.tip = made
	if err := s.rec.committed(r.Step.Run, made); err != nil {
		return err
	}
	return s.stat(r, parent)
}

// stage writes down the commit that changed is about to become, and stages it. staged
// is the index then, nil when it is as it was.
func (s *stepsRun) stage(step Deferred, found *stepStart, changed []string) (staged *indexCopy, err error) {
	staged, tree, err := found.index.stage(changed)
	if err != nil {
		return nil, err
	}
	if err := s.rec.committing(step.Run, pendingCommit{Parent: s.tip, Tree: tree, Message: step.Commit}); err != nil {
		return nil, fmt.Errorf("it could not be written down first: %w", err)
	}
	if moved := s.moved(); moved != "" {
		return nil, errors.New(moved)
	}
	if why := staged.putOver(found.index); why != "" {
		return nil, errors.New(why)
	}
	return staged, nil
}

// committedRE is what git commit says first: the branch and the commit it made.
var committedRE = regexp.MustCompile(`^\[.*? ([0-9a-f]{40,})\] `)

// made is the commit git says it made, and why it is not the step's, "" when it is:
// it is on another branch or on another parent than the tip, or holds more than
// changed. A hook may have changed the message, or the content of the step's files.
func (s *stepsRun) made(said string, changed []string) (id, why string, err error) {
	m := committedRE.FindStringSubmatch(said)
	if m == nil {
		return "", "", fmt.Errorf("git commit named none: %q", said)
	}
	id = m[1]
	on, err := git.IsAncestor(git.Opts{Dir: s.path}, id, "refs/heads/"+s.branch)
	if err != nil {
		return "", "", err
	}
	if !on {
		return "", "is not on " + s.branch, nil
	}
	parents, err := gitEnv(s.path, nil, nil, "log", "-1", "--format=%P", id)
	if err != nil {
		return "", "", err
	}
	if parents != s.tip {
		return "", "is on top of one that is not wt's", nil
	}
	files, err := changedFiles(s.path, s.tip, id)
	if err != nil {
		return "", "", err
	}
	if slices.ContainsFunc(files, func(p string) bool { return !slices.Contains(changed, p) }) {
		return "", "holds more than it changed, which a hook or somebody else staged", nil
	}
	return id, "", nil
}

// changedFiles is every path that differs between two trees, a rename at both.
func changedFiles(wtPath, a, b string) ([]string, error) {
	out, err := gitEnv(wtPath, nil, nil, "diff", "--name-only", "--no-renames", "-z", a, b)
	if err != nil {
		return nil, err
	}
	return strings.FieldsFunc(out, func(r rune) bool { return r == 0 }), nil
}

var shortstatRE = regexp.MustCompile(`(\d+) files? changed(?:, (\d+) insertions?\(\+\))?(?:, (\d+) deletions?\(-\))?`)

// stat fills in what of the commit at tip, on top of parent, the report says.
func (s *stepsRun) stat(r *DeferredResult, parent string) (err error) {
	if r.Commit, err = gitEnv(s.path, nil, nil, "rev-parse", "--short", s.tip); err != nil {
		return err
	}
	if r.Files, err = changedFiles(s.path, parent, s.tip); err != nil {
		return err
	}
	stat, err := gitEnv(s.path, nil, nil, "diff", "--shortstat", parent, s.tip)
	if err != nil {
		return err
	}
	if m := shortstatRE.FindStringSubmatch(stat); m != nil {
		r.Insertions, _ = strconv.Atoi(m[2])
		r.Deletions, _ = strconv.Atoi(m[3])
	}
	return nil
}

// pathsAre is paths and the verb that goes with their number.
func pathsAre(paths []string) string {
	if len(paths) == 1 {
		return paths[0] + " was"
	}
	return printable.Line(strings.Join(paths, ", ")) + " were"
}
