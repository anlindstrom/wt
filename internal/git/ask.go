package git

import (
	"errors"
	"fmt"
	"strings"
)

// Resolve is the id of the object rev names, and false when it names none. A
// ref git cannot read is an error: rev-parse exits 1 for it as for a missing
// one, and tells them apart only in a warning, so it runs untranslated.
func Resolve(dir, rev string) (id string, ok bool, err error) {
	out, err := Exec(Opts{Dir: dir, Env: []string{"LC_ALL=C", "LANG=C"}}, "rev-parse", "--verify", "--quiet", rev)
	var gerr *Error
	if errors.As(err, &gerr) {
		if _, ref, broken := strings.Cut(gerr.Stderr, "ignoring broken ref "); broken {
			ref, _, _ = strings.Cut(ref, "\n")
			return "", false, fmt.Errorf("%s is broken: git cannot read what it points at", ref)
		}
	}
	code, err := Answer(err, 1)
	if err != nil || code == 1 {
		return "", false, err
	}
	return strings.TrimSpace(string(out)), true, nil
}
