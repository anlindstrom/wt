package git

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/anlindstrom/wt/internal/gittest"
)

func TestLsRemoteListsWhatTheRemoteHolds(t *testing.T) {
	origin := newRepo(t)
	gittest.Git(t, origin, "tag", "-a", "v1", "-m", "one")
	gittest.Git(t, origin, "symbolic-ref", "refs/heads/alias", "refs/heads/main")
	commit := strings.TrimSpace(gittest.Git(t, origin, "rev-parse", "main"))
	tag := strings.TrimSpace(gittest.Git(t, origin, "rev-parse", "refs/tags/v1"))
	dir := newRepo(t)

	head := RemoteRef{Name: "HEAD", ID: commit}
	alias := RemoteRef{Name: "refs/heads/alias", ID: commit}
	main := RemoteRef{Name: "refs/heads/main", ID: commit}
	for _, c := range []struct {
		name     string
		list     func(dir, target string, timeout time.Duration, patterns ...string) ([]RemoteRef, error)
		patterns []string
		want     []RemoteRef
	}{
		{"every ref, a symbolic one at its commit, a tag with its commit", LsRemote, nil,
			[]RemoteRef{head, alias, main, {Name: "refs/tags/v1", ID: tag, Peeled: commit}}},
		{"one ref", LsRemote, []string{"refs/heads/main"}, []RemoteRef{main}},
		{"no match", LsRemote, []string{"refs/heads/gone"}, nil},
		{"the branches only", LsRemoteHeads, nil, []RemoteRef{alias, main}},
	} {
		t.Run(c.name, func(t *testing.T) {
			got, err := c.list(dir, origin, time.Minute, c.patterns...)
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(got, c.want) {
				t.Errorf("got %v, want %v", got, c.want)
			}
		})
	}
}
