package git

import (
	"errors"
	"fmt"
	"strings"
)

// ErrBrokenRef is a ref whose file holds no id git can read.
var ErrBrokenRef = errors.New("is broken: git cannot read what it points at")

// Resolve is the id of the object rev names, and false when it names none. It
// is not peeled: an annotated tag gives the tag object, where repo.ResolveRef
// gives the commit.
//
// A ref git cannot read is an ErrBrokenRef: rev-parse exits 1 for it as for a
// missing one, and tells them apart only in a warning, so it runs untranslated.
func Resolve(dir, rev string) (id string, ok bool, err error) {
	out, err := Exec(Opts{Dir: dir, Env: []string{"LC_ALL=C", "LANG=C"}}, "rev-parse", "--verify", "--quiet", rev)
	var gerr *Error
	if errors.As(err, &gerr) {
		if _, ref, broken := strings.Cut(gerr.Stderr, "ignoring broken ref "); broken {
			ref, _, _ = strings.Cut(ref, "\n")
			return "", false, fmt.Errorf("%s %w", ref, ErrBrokenRef)
		}
	}
	code, err := Answer(err, 1)
	if err != nil || code == 1 {
		return "", false, err
	}
	return strings.TrimSpace(string(out)), true, nil
}

// IsAncestor reports whether ancestor is descendant or below it. Only git's
// exit 1 is "no"; a git that failed or did not answer is an error.
func IsAncestor(o Opts, ancestor, descendant string) (bool, error) {
	_, err := Exec(o, "merge-base", "--is-ancestor", ancestor, descendant)
	code, err := Answer(err, 1)
	return err == nil && code == 0, err
}

// CommonDir is the absolute path of the git dir the worktrees of the
// repository at dir share.
func CommonDir(dir string) (string, error) {
	return Run(dir, "rev-parse", "--path-format=absolute", "--git-common-dir")
}
