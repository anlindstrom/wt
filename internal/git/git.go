// Package git is a thin wrapper over the git CLI. Every worktree fact wt
// relies on comes from git itself rather than from the shape of a path.
package git

import (
	"errors"
	"strings"
	"time"
)

// ErrNotRepo is returned when a command runs outside a git repository.
var ErrNotRepo = errors.New("not a git repository")

// GitTimeout is the deadline every git invocation gets when the caller names
// none. Nothing here is interactive, so a git that has not answered by then
// is stuck rather than slow, and wt must not sit on it forever. A variable
// for the test that proves a git given up on is reported as that.
var GitTimeout = 10 * time.Minute

// Run executes git in dir under GitTimeout and returns trimmed stdout.
func Run(dir string, args ...string) (string, error) {
	return RunTimeout(dir, GitTimeout, args...)
}

// RunTimeout is Run with an explicit deadline, for the calls that reach a
// network (a fetch) or that a caller wants bounded tighter. git runs through
// Exec; one outside a repository fails with ErrNotRepo.
func RunTimeout(dir string, d time.Duration, args ...string) (string, error) {
	out, err := Exec(Opts{Dir: dir, Timeout: d}, args...)
	if err != nil {
		var gerr *Error
		if errors.As(err, &gerr) && gerr.Code == 128 && outsideRepo(dir, d) {
			return "", ErrNotRepo
		}
		return "", err
	}
	return strings.TrimRight(string(out), "\n"), nil
}

// untranslated is the environment of a git whose message wt reads. It is for
// a question of wt's own: hooks and what a person reads keep their language.
var untranslated = []string{"LC_ALL=C", "LANG=C"}

// outsideRepo reports whether git finds no repository at dir. Its exit status
// is the same for one git cannot open, so the message says which.
func outsideRepo(dir string, d time.Duration) bool {
	_, err := Exec(Opts{Dir: dir, Timeout: d, Env: untranslated}, "rev-parse", "--git-dir")
	var gerr *Error
	return errors.As(err, &gerr) && strings.Contains(gerr.Stderr, "not a git repository")
}

// inNoRepository says neither dir nor a folder above it is a repository. It is
// stricter than outsideRepo, which also says so of a .git file that leads
// nowhere: wt must not go on in another repository instead of that one.
func inNoRepository(dir string) bool {
	_, err := Exec(Opts{Dir: dir, Env: untranslated}, "rev-parse", "--git-dir")
	var gerr *Error
	return errors.As(err, &gerr) && strings.Contains(gerr.Stderr, "not a git repository (or any")
}

// ShortID is a commit id as a person reads it: its first n characters, or
// the whole thing when it is already shorter.
func ShortID(sha string, n int) string {
	if len(sha) > n {
		return sha[:n]
	}
	return sha
}

// Lines runs git and splits stdout into lines, dropping a trailing blank.
func Lines(dir string, args ...string) ([]string, error) {
	out, err := Run(dir, args...)
	if err != nil {
		return nil, err
	}
	if out == "" {
		return nil, nil
	}
	return strings.Split(out, "\n"), nil
}

// NoAnswer is a command other than git given up on at its deadline, in the
// words to report it with.
type NoAnswer string

func (e NoAnswer) Error() string { return string(e) }
