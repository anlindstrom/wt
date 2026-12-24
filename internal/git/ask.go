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
// A full name, refs/..., is that ref alone, where rev-parse goes on to a tag or
// a branch that has the whole of it for its name.
//
// A ref git cannot read is an ErrBrokenRef: git exits as for a missing one, and
// tells them apart only in a warning, so it runs untranslated.
func Resolve(dir, rev string) (id string, ok bool, err error) {
	ref, commit := strings.CutSuffix(rev, "^{commit}")
	if !strings.HasPrefix(ref, "refs/") || strings.ContainsAny(ref, "^~:") || strings.Contains(ref, "@{") {
		return revParse(dir, rev)
	}
	format := "--format=%(refname) %(objectname)"
	if commit {
		format += " %(objecttype)"
	}
	out, err := Exec(Opts{Dir: dir}, "for-each-ref", format, ref)
	if err != nil {
		return "", false, err
	}
	// Where ref is a folder, the refs in it are listed.
	for line := range strings.Lines(string(out)) {
		f := strings.Split(strings.TrimSuffix(line, "\n"), " ") // a ref's name can hold a no-break space
		if f[0] != ref {
			continue
		}
		if commit && f[2] != "commit" {
			return revParse(dir, f[1]+"^{commit}")
		}
		return f[1], true, nil
	}
	// Not there, or broken: what else rev-parse finds by that name is not it.
	if _, _, err = revParse(dir, rev); errors.Is(err, ErrBrokenRef) && !strings.HasPrefix(err.Error(), ref+" ") {
		err = nil
	}
	return "", false, err
}

// Tip is Resolve of a full ref name that is to be there: a missing one is an
// error.
func Tip(dir, ref string) (string, error) {
	id, ok, err := Resolve(dir, ref)
	if err == nil && !ok {
		err = fmt.Errorf("there is no %s", ref)
	}
	return id, err
}

func revParse(dir, rev string) (id string, ok bool, err error) {
	out, err := Exec(Opts{Dir: dir, Env: untranslated}, "rev-parse", "--verify", "--quiet", rev)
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
