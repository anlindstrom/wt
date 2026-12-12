package git

import (
	"strings"
	"time"
)

// RemoteRef is one ref as a remote lists it.
type RemoteRef struct {
	Name string
	// ID is what the ref holds: an annotated tag's is the tag object.
	ID string
	// Peeled is the commit an annotated tag leads to, "" for any other ref
	// and for a list narrowed by patterns that name the tag alone.
	Peeled string
}

// LsRemote lists the refs of target, a remote's name or a URL, narrowed to
// those that match a pattern when there are any. git matches a pattern to
// the end of a name too, so refs/heads/x also lists refs/heads/refs/heads/x:
// a caller after one ref compares the names. It gives up after timeout; zero
// is GitTimeout.
func LsRemote(dir, target string, timeout time.Duration, patterns ...string) ([]RemoteRef, error) {
	return lsRemote(dir, timeout, append([]string{target}, patterns...))
}

// LsRemoteHeads is LsRemote of target's branches. The remote sends nothing
// else, where patterns alone narrow the list only once all of it has come.
func LsRemoteHeads(dir, target string, timeout time.Duration, patterns ...string) ([]RemoteRef, error) {
	return lsRemote(dir, timeout, append([]string{"--heads", target}, patterns...))
}

func lsRemote(dir string, timeout time.Duration, args []string) ([]RemoteRef, error) {
	out, err := RunTimeout(dir, timeout, append([]string{"ls-remote"}, args...)...)
	if err != nil {
		return nil, err
	}
	var refs []RemoteRef
	for _, line := range strings.Split(out, "\n") {
		id, name, ok := strings.Cut(line, "\t")
		if !ok {
			continue
		}
		// A tag's peeled line, <name>^{}, follows its own.
		if last := len(refs) - 1; last >= 0 && name == refs[last].Name+"^{}" {
			refs[last].Peeled = id
			continue
		}
		refs = append(refs, RemoteRef{Name: name, ID: id})
	}
	return refs, nil
}
