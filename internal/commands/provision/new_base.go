package provision

import (
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/anlindstrom/wt/internal/commands/kit"
	"github.com/anlindstrom/wt/internal/git"
	"github.com/anlindstrom/wt/internal/repo"
)

// Where a new branch's base commit comes from, as the plan and the result say it.
const (
	// BaseLocal is the local branch.
	BaseLocal = "local"
	// BaseRemote is origin/<branch>, because the local one is behind it.
	BaseRemote = "remote"
	// BaseGiven is what --base named.
	BaseGiven = "base"
)

// baseFetchTimeout bounds the fetch of a base. It is wt sync's for trunk.
const baseFetchTimeout = 45 * time.Second

// baseChoice is what a new branch is cut from.
type baseChoice struct {
	// Ref is what a person calls the base, Source where it comes from.
	Ref, Source string
	// Branch is the branch Ref is, here or on origin; empty when Ref is
	// another kind of commit.
	Branch string
	// Note is the line that names the base, with the reason when it is not
	// the local branch, and Commit the commit the worktree is cut from.
	Note, Commit string
	// local is the local branch's commit as it was compared, the old value
	// trunk's fast-forward is guarded by; empty when there is no local one.
	local string
	// behind is set when Ref is origin/<branch> and the local branch exists,
	// an ancestor of it: it could be brought up to it.
	behind bool
}

// fetchTrunk fetches trunk for wt new. It does nothing for --base or
// --no-fetch, and returns the line to print when the fetch failed.
func fetchTrunk(ctx *kit.Context, opts NewOptions) string {
	if opts.Base != "" || opts.NoFetch {
		return ""
	}
	return fetchBranch(ctx, ctx.Config.MainBranch)
}

// fetchBranch fetches one branch of origin's. The refspec is explicit and the
// refmap empty, as SweepFetch's, so origin/<branch> is the only branch it
// writes whatever remote.origin.fetch maps; tags come along as git has them. It does nothing in a repository with no
// origin, and it returns the line to print when the fetch failed, which stops
// nobody: the caller goes on with what was last fetched.
func fetchBranch(ctx *kit.Context, branch string) string {
	if branch == "" || !ctx.Repo.HasRemote("origin") {
		return ""
	}
	if _, err := git.RunTimeout(ctx.Repo.MainRoot, baseFetchTimeout, "fetch", "--quiet", "--refmap=",
		"origin", "+refs/heads/"+branch+":refs/remotes/origin/"+branch); err != nil {
		return fmt.Sprintf("fetch of origin %s failed (%s); going on with origin/%s as last fetched",
			branch, kit.FetchReason(err), branch)
	}
	return ""
}

// chooseBase is what wt new cuts from: the commit --base names now, or trunk.
// A base that names no commit is an error, and so is trunk when it is not
// here; no trunk at all is neither, and leaves Ref empty.
func chooseBase(ctx *kit.Context, opts NewOptions) (baseChoice, error) {
	c := baseChoice{Ref: opts.Base, Source: BaseGiven}
	var err error
	if opts.Base == "" {
		if c = chooseNewer(ctx, ctx.Config.MainBranch); c.Commit != "" || c.Ref == "" {
			return c, nil
		}
		_, _, err = ctx.Repo.ResolveRef(string(repo.BranchRef(c.Ref)))
	} else {
		c.Commit, err = commitNamed(ctx, opts.Base)
	}
	if err != nil {
		return c, fmt.Errorf("git could not read %q: %s", c.Ref, git.Reason(err))
	}
	if c.Commit == "" {
		return c, fmt.Errorf("%q is not a commit here", c.Ref)
	}
	return c, nil
}

// commitNamed is the commit base stands for, "" when it is none here. A full ref
// name and a whole commit id are what they say; else it is origin's branch for
// origin/<branch>, then the local branch, then what git takes it for, such as a
// tag or a short id. A suffix, ~1 or ^2 or @{1}, is read on that same ref;
// @{upstream} and @{push} git reads on the branch of that name alone.
func commitNamed(ctx *kit.Context, base string) (string, error) {
	if strings.HasPrefix(base, "-") || strings.HasPrefix(base, "^") {
		return "", nil // git would read it as an option, or as all but that commit
	}
	name, suffix := base, ""
	if at := revSuffix.FindStringIndex(base); at != nil && at[0] > 0 {
		name, suffix = base[:at[0]], base[at[0]:]
	}
	if ofBranch.MatchString(suffix) {
		id, _, err := ctx.Repo.ResolveRef(base)
		return id, err
	}
	refs := []repo.Ref{repo.Ref(name)}
	if !namedInFull(name) && canNameABranch(ctx, name) {
		refs = []repo.Ref{repo.BranchRef(name), repo.Ref(name)}
		if branch, ok := strings.CutPrefix(name, "origin/"); ok {
			refs = append([]repo.Ref{repo.OriginRef(branch)}, refs...)
		}
	}
	for _, ref := range refs {
		id, ok, err := ctx.Repo.ResolveRef(string(ref))
		if ok && suffix != "" {
			id, _, err = ctx.Repo.ResolveRef(string(ref) + suffix)
		}
		if ok || err != nil {
			return id, err
		}
	}
	return "", nil
}

// revSuffix starts what git reads on a ref: main~1, main^2, main@{1}.
var revSuffix = regexp.MustCompile(`[~^]|@\{`)

// ofBranch starts the suffixes git takes a branch's own name before, and no ref.
var ofBranch = regexp.MustCompile(`(?i)^@\{(u|upstream|push)\}`)

func canNameABranch(ctx *kit.Context, name string) bool {
	_, err := git.Run(ctx.Repo.MainRoot, "check-ref-format", string(repo.BranchRef(name)))
	return err == nil
}

// namedInFull is whether name is a full ref name or a whole commit id, in
// either case, which a local branch can have for its name too.
func namedInFull(name string) bool {
	return strings.HasPrefix(name, "refs/") || repo.IsObjectID(strings.ToLower(name))
}

// chooseNewer picks the newer of the local branch and origin/<branch>, as
// last fetched: the local one unless it is behind. A ref git cannot read
// leaves the local one, for the caller's own check of it to refuse.
func chooseNewer(ctx *kit.Context, branch string) baseChoice {
	c := baseChoice{Ref: branch, Source: BaseLocal, Branch: branch}
	if branch == "" {
		return c
	}
	local, lok, lerr := ctx.Repo.ResolveRef("refs/heads/" + branch)
	remote, rok, rerr := ctx.Repo.ResolveRef("refs/remotes/origin/" + branch)
	c.local = local
	if lerr != nil || rerr != nil || (!rok && !lok) {
		c.Commit = local
		return c
	}
	if !rok {
		c.Commit = local
		c.Note = fmt.Sprintf("cut from %s @ %s", branch, git.ShortID(local, 10))
		return c
	}
	remoteRef := "origin/" + branch
	short := git.ShortID
	if !lok {
		return baseChoice{Ref: remoteRef, Source: BaseRemote, Branch: branch, Commit: remote,
			Note: fmt.Sprintf("there is no local %s; cut from %s @ %s", branch, remoteRef, short(remote, 10))}
	}
	c.Commit = local
	if local == remote {
		c.Note = fmt.Sprintf("cut from %s @ %s", branch, short(local, 10))
		return c
	}
	ahead, behind, ok := countsBetween(ctx, local, remote)
	switch {
	case !ok || behind == 0:
		c.Note = fmt.Sprintf("cut from %s @ %s", branch, short(local, 10))
	case ahead == 0:
		return baseChoice{Ref: remoteRef, Source: BaseRemote, Branch: branch, Commit: remote, behind: true, local: local,
			Note: fmt.Sprintf("local %s is %d behind %s; cut from %s @ %s", branch, behind, remoteRef, remoteRef, short(remote, 10))}
	default:
		c.Note = fmt.Sprintf("warning: local %s is %d ahead and %d behind %s; cut from %s @ %s",
			branch, ahead, behind, remoteRef, branch, short(local, 10))
	}
	return c
}

// countsBetween is how many commits local has that remote lacks, and the
// other way round.
func countsBetween(ctx *kit.Context, local, remote string) (ahead, behind int, ok bool) {
	out, err := git.Run(ctx.Repo.MainRoot, "rev-list", "--left-right", "--count", local+"..."+remote)
	f := strings.Fields(out)
	if err != nil || len(f) != 2 {
		return 0, 0, false
	}
	a, aerr := strconv.Atoi(f[0])
	b, berr := strconv.Atoi(f[1])
	return a, b, aerr == nil && berr == nil
}

// bringTrunkUp moves local trunk to origin's when it is behind and no worktree
// is using it. It says what it did, or why not, in one line.
func bringTrunkUp(ctx *kit.Context, c baseChoice, w io.Writer) {
	if !c.behind || c.local == "" {
		return
	}
	trunk := ctx.Config.MainBranch
	ff := ctx.Repo.FastForwardBranch(trunk, c.local, c.Commit, repo.FastForwardOptions{
		Apply:   true,
		Message: "wt: fast-forward to " + c.Ref,
	})
	switch {
	case ff.Moved:
		fmt.Fprintf(w, "fast-forwarded local %s to %s\n", trunk, c.Ref)
	case ff.Skip == repo.SkipInUse && ff.Use.By != "":
		fmt.Fprintf(w, "local %s is held by the %s in %s and left where it is\n", trunk, ff.Use.By, ff.Use.Path)
	case ff.Skip == repo.SkipInUse:
		fmt.Fprintf(w, "local %s is checked out at %s and left where it is\n", trunk, ff.Use.Path)
	default:
		fmt.Fprintf(w, "local %s left where it is: it could not be fast-forwarded (%s)\n", trunk, ff.Detail)
	}
}
