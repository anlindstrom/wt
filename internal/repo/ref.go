package repo

import (
	"strings"

	"github.com/anlindstrom/wt/internal/git"
)

// Ref is a ref by its full name, which is what git is given: for a shorter one
// git looks among the tags and the local branches first, and takes one that has
// it.
type Ref string

// OriginRef is origin's branch, as last fetched.
func OriginRef(branch string) Ref { return Ref("refs/remotes/origin/" + branch) }

// BranchRef is the local branch.
func BranchRef(branch string) Ref { return Ref("refs/heads/" + branch) }

// Short is the name people read: origin/main, main. A whole commit id is cut
// short.
func (r Ref) Short() string {
	if IsObjectID(string(r)) {
		return git.ShortID(string(r), 10)
	}
	s := strings.TrimPrefix(string(r), "refs/remotes/")
	return strings.TrimPrefix(s, "refs/heads/")
}

// TypedBranch is branch as a command wt prints names it: by its full name where
// a tag has the short one, which git takes for the tag.
func (r *Repo) TypedBranch(branch string) string {
	if _, tag, err := git.Resolve(r.MainRoot, "refs/tags/"+branch); err == nil && !tag {
		return branch
	}
	return string(BranchRef(branch))
}
