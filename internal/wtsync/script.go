package wtsync

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/anlindstrom/wt/internal/git"
)

// ScriptTimeout is the deadline a script gets when its rule sets no Timeout,
// for both --check and --resolve. A script that runs past it is treated as
// an error, never as a refusal: it did not answer the contract at all.
const ScriptTimeout = 60 * time.Second

// Script is the escape hatch: an executable in the repository answering the
// three-verb contract. Its directory is materialised from trunk into a
// temporary directory, never run from a working tree, because a feature
// branch must not be able to change what runs. At triage time it is asked
// --check against a temporary index holding the conflict's three stages: the
// script sees exactly those blobs and nothing else of a rebase (no HEAD, no
// other index entries, mode 100644), which is the contract's limit. Resolve
// therefore returns nil bytes on success: the content is produced by
// --resolve in the worktree during a real run (ResolveInWorktree), against
// the worktree's real index. Both --check and --resolve run under a
// deadline, through git.RunBounded, which kills the script's whole process
// group when it fires. A script is trusted code from trunk; nothing here
// sandboxes it.
type Script struct {
	Root    string        // the main checkout, where git runs
	Trunk   string        // the ref the script is read from, e.g. origin/main
	Run     string        // the executable's path inside the repository
	Timeout time.Duration // zero means ScriptTimeout
}

// Name identifies this strategy in errors and reports.
func (Script) Name() string { return "script" }

// timeout returns the deadline for a script invocation: the rule's Timeout
// if set, otherwise ScriptTimeout.
func (s Script) timeout() time.Duration {
	if s.Timeout > 0 {
		return s.Timeout
	}
	return ScriptTimeout
}

// timeoutError formats a deadline-exceeded error, appending the script's
// stderr captured before it was killed when there is any; the buffer is
// quiescent once Wait has returned, so reading it here is safe.
func timeoutError(run, verb, path string, d time.Duration, stderr string) error {
	msg := fmt.Sprintf("%s %s %s: timed out after %s", run, verb, path, d)
	if reason := strings.TrimSpace(stderr); reason != "" {
		msg += ": " + reason
	}
	return errors.New(msg)
}

// scriptRun is what one invocation of a script answered: its exit status,
// what it said on stderr, and what Wait reported, which is nil exactly when
// the script exited 0.
type scriptRun struct {
	code   int
	stderr string
	err    error
}

// invoke runs `<script> <verb> <path>` in dir, with env set over the
// environment, under the script's deadline and in its own process group. The
// returned error is for the invocation never happening at all — the script
// could not be read from trunk, or the deadline killed it — which is never a
// refusal: the script did not answer the contract. How it exited when it did
// answer is the caller's to read, since the verbs do not agree on what each
// status means.
func (s Script) invoke(dir string, env []string, verb, path string) (scriptRun, error) {
	exe, cleanup, err := materialise(s.Root, s.Trunk, s.Run)
	if err != nil {
		return scriptRun{}, err
	}
	defer cleanup()
	cmd := exec.Command(exe, verb, path)
	cmd.Dir = dir
	cmd.Env = git.EnvironIn(cmd.Dir, append([]string{"NO_COLOR=1"}, env...)...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	timedOut, code, runErr := git.RunBounded(s.timeout(), cmd)
	if timedOut {
		return scriptRun{}, timeoutError(s.Run, verb, path, s.timeout(), stderr.String())
	}
	if errors.Is(runErr, exec.ErrWaitDelay) {
		// The script itself exited 0; only a background child it left
		// running kept stderr open past git.WaitDelay. That is not a failure.
		runErr = nil
	}
	return scriptRun{code: code, stderr: strings.TrimSpace(stderr.String()), err: runErr}, nil
}

// refusedBy is a script's exit 2: it read the conflict and declined it, with
// its stderr as the reason.
func refusedBy(path, stderr string) error {
	reason := stderr
	if reason == "" {
		reason = "refused without a reason"
	}
	return Refuse(path, "%s", reason)
}

// Resolve checks the conflict against the script, through a temporary index
// holding only the conflict's three stages. See the type comment.
func (s Script) Resolve(c Conflict) ([]byte, error) {
	index, cleanup, err := tempIndex(s.Root, c)
	if err != nil {
		return nil, err
	}
	defer cleanup()
	r, err := s.invoke(s.Root, []string{"GIT_INDEX_FILE=" + index}, "--check", c.Path)
	if err != nil {
		return nil, err
	}
	switch {
	case r.err == nil:
		return nil, nil
	case r.code == 1:
		return nil, Refuse(c.Path, "%s does not claim it", s.Run)
	case r.code == 2:
		return nil, refusedBy(c.Path, r.stderr)
	default:
		return nil, fmt.Errorf("%s --check %s: %w: %s", s.Run, c.Path, r.err, r.stderr)
	}
}

// ResolveInWorktree runs `<script> --resolve <path>` in the worktree, against
// its real index, for a stopped rebase. The script is still read from trunk.
// Exit 0 means the script wrote and staged the file, which is verified; exit
// 2 is a refusal carrying stderr; anything else is an error.
func (s Script) ResolveInWorktree(wtPath, path string) error {
	r, err := s.invoke(wtPath, []string{"GIT_EDITOR=true"}, "--resolve", path)
	if err != nil {
		return err
	}
	switch {
	case r.err == nil:
		// Exit 0 is a claim, not proof: the index says whether --resolve
		// actually did its job.
		out, lerr := gitEnv(wtPath, nil, nil, "ls-files", "-u", "--", path)
		if lerr != nil {
			return lerr
		}
		if out != "" {
			return fmt.Errorf("%s --resolve exited 0 but left %s unmerged", s.Run, path)
		}
		return nil
	case r.code == 2:
		return refusedBy(path, r.stderr)
	default:
		return fmt.Errorf("%s --resolve %s: %w: %s", s.Run, path, r.err, r.stderr)
	}
}

// materialise extracts the directory holding run from trunk into a temporary
// directory with git archive, so the script and any sibling it sources come
// from trunk. It returns the executable's path.
//
// The archive goes to a file and tar extracts that file, one after the
// other, so each runs under git.GitTimeout in its own process group the way
// every git here does. A deadline that fires is reported as one, never as a
// script missing from trunk.
func materialise(root, trunk, run string) (exe string, cleanup func(), err error) {
	dir, cleanup, err := tempDir("wtsync-script-")
	if err != nil {
		return "", nil, err
	}
	scriptDir := filepath.Dir(run)
	archive, tree := filepath.Join(dir, "script.tar"), filepath.Join(dir, "tree")
	if err := os.Mkdir(tree, 0o700); err != nil {
		cleanup()
		return "", nil, err
	}
	if _, err := gitEnv(root, nil, nil, "archive", "--format=tar", "-o", archive, trunk, scriptDir); err != nil {
		cleanup()
		// A git that ran and exited, rather than one the deadline cut off.
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			return "", nil, fmt.Errorf("script %s is not on trunk: %w", run, err)
		}
		return "", nil, fmt.Errorf("reading script %s from trunk: %w", run, err)
	}
	tar := exec.Command("tar", "-x", "-f", archive, "-C", tree)
	var tarErr bytes.Buffer
	tar.Stderr = &tarErr
	timedOut, _, runErr := git.RunBounded(git.GitTimeout, tar)
	if timedOut {
		cleanup()
		return "", nil, fmt.Errorf("extracting %s from %s: tar timed out after %s", scriptDir, trunk, git.GitTimeout)
	}
	if runErr != nil {
		cleanup()
		return "", nil, fmt.Errorf("extracting %s from %s: %w: %s", scriptDir, trunk, runErr, strings.TrimSpace(tarErr.String()))
	}
	exe = filepath.Join(tree, run)
	if info, err := os.Stat(exe); err != nil || info.IsDir() || info.Mode()&0o111 == 0 {
		cleanup()
		return "", nil, fmt.Errorf("script %s is not an executable on %s", run, trunk)
	}
	return exe, cleanup, nil
}

// tempIndex writes a private index holding the three stages of the conflict
// and nothing else. The blobs are written to the object store, which is the
// only side effect, and one git already tolerates.
func tempIndex(root string, c Conflict) (index string, cleanup func(), err error) {
	dir, cleanup, err := tempDir("wtsync-index-")
	if err != nil {
		return "", nil, err
	}
	index = filepath.Join(dir, "index")
	var info strings.Builder
	for i, side := range [3]struct {
		data []byte
		oid  string
	}{{c.Base, c.BaseOID}, {c.Trunk, c.TrunkOID}, {c.Branch, c.BranchOID}} {
		oid, err := blobID(root, side.data, side.oid)
		if err != nil {
			cleanup()
			return "", nil, err
		}
		fmt.Fprintf(&info, "100644 %s %d\t%s\n", oid, i+1, c.Path)
	}
	if _, err := gitEnv(root, []string{"GIT_INDEX_FILE=" + index}, strings.NewReader(info.String()), "update-index", "--index-info"); err != nil {
		cleanup()
		return "", nil, err
	}
	return index, cleanup, nil
}

// hashObject writes data to the object store and returns its id.
func hashObject(root string, data []byte) (string, error) {
	return gitEnv(root, nil, bytes.NewReader(data), "hash-object", "-w", "--stdin")
}

// blobID is git's id for these bytes: the one the index already printed when
// there is one, and a hash-object otherwise, which is what a Conflict built
// by hand — a test fixture — needs.
func blobID(root string, data []byte, oid string) (string, error) {
	if oid != "" {
		return oid, nil
	}
	return hashObject(root, data)
}

// gitError is how a failed git reads in wtsync: what git said with how it
// exited in parentheses, or only how it exited when it said nothing. A
// deadline reads as git.Error words it. errors.As still reaches the
// *git.Error underneath.
type gitError struct{ err *git.Error }

func (e gitError) Error() string {
	if e.err.TimedOut {
		return e.err.Error()
	}
	if strings.TrimSpace(e.err.Stderr) != "" {
		return e.err.Error() + " (" + e.err.Err.Error() + ")"
	}
	return e.err.Err.Error()
}

func (e gitError) Unwrap() error { return e.err }

// worded is err as a gitError when git's failure is in it, and err otherwise.
func worded(err error) error {
	var gerr *git.Error
	if errors.As(err, &gerr) {
		return gitError{gerr}
	}
	return err
}

// runGit runs git in dir with extra environment and optional stdin, and
// returns stdout untrimmed: a blob's trailing newline is content.
func runGit(dir string, env []string, stdin io.Reader, args ...string) ([]byte, error) {
	// An index of wt's own runs no hooks: they are the repository's, and a
	// post-index-change hook would act on the real worktree.
	if slices.ContainsFunc(env, func(e string) bool { return strings.HasPrefix(e, "GIT_INDEX_FILE=") }) {
		args = append([]string{"-c", "core.hooksPath=" + os.DevNull}, args...)
	}
	return execGit(git.Opts{Dir: dir, Env: env, Stdin: stdin}, args...)
}

// execGit is git.Exec, its failure as a gitError. A failure
// keeps the stdout git wrote before it, for merge-file, whose exit status
// counts conflicts.
func execGit(o git.Opts, args ...string) ([]byte, error) {
	out, err := git.Exec(o, args...)
	return out, worded(err)
}

// walk is git.Walk with runGit's wording, its output as gitEnv gives it.
func walk(dir string, from []string, stdin io.Reader, args ...string) (string, error) {
	out, err := git.Walk(git.Opts{Dir: dir, Stdin: stdin}, from, args...)
	if err != nil {
		return "", worded(err)
	}
	return strings.TrimRight(string(out), "\n"), nil
}

// isAncestor is git.IsAncestor with runGit's wording.
func isAncestor(dir, ancestor, descendant string) (bool, error) {
	yes, err := git.IsAncestor(git.Opts{Dir: dir}, ancestor, descendant)
	return yes, worded(err)
}

// resolveRev is git.Resolve with runGit's wording.
func resolveRev(dir, rev string) (id string, ok bool, err error) {
	id, ok, err = git.Resolve(dir, rev)
	return id, ok, worded(err)
}

// commonDir is git.CommonDir with runGit's wording.
func commonDir(dir string) (string, error) {
	common, err := git.CommonDir(dir)
	return common, worded(err)
}

// gitEnvAllow runs git in dir with extra environment and optional stdin,
// returning trimmed stdout and the exit status. A status equal to allow is
// an answer, not a failure, as merge-tree's 1 is. Every other non-zero status
// is an error. allow < 0 allows none.
func gitEnvAllow(dir string, env []string, stdin io.Reader, allow int, args ...string) (string, int, error) {
	out, err := runGit(dir, env, stdin, args...)
	code, err := git.Answer(err, allow)
	if err != nil {
		return "", 0, err
	}
	return strings.TrimRight(string(out), "\n"), code, nil
}

// gitEnv runs git and treats every non-zero status as a failure.
func gitEnv(dir string, env []string, stdin io.Reader, args ...string) (string, error) {
	out, _, err := gitEnvAllow(dir, env, stdin, -1, args...)
	return out, err
}
