package provision

import (
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"slices"
	"strings"

	"github.com/anlindstrom/wt/internal/commands/kit"
	"github.com/anlindstrom/wt/internal/git"
	"github.com/anlindstrom/wt/internal/jsonout"
	"github.com/anlindstrom/wt/internal/naming"
	"github.com/anlindstrom/wt/internal/repo"
	"github.com/anlindstrom/wt/internal/wtsync"
)

var unsafeInWorkName = regexp.MustCompile(`[^a-zA-Z0-9._-]+`)

// WorkNameFromBranch derives a directory-safe work name from a branch name.
// A worktree branch loses its type prefix — fix_wt/login-crash becomes
// login-crash rather than fix_wt-login-crash — and anything else has unsafe
// runs collapsed to a single dash.
func WorkNameFromBranch(branch, suffix string) string {
	work := naming.StripPrefix(branch, suffix)
	work = unsafeInWorkName.ReplaceAllString(work, "-")
	return strings.Trim(work, "-")
}

// Where the branch wt checkout puts a worktree on comes from.
const (
	// SourceLocal is a local branch, checked out as it is.
	SourceLocal = "local"
	// SourceRemote is a remote-tracking ref: the local branch is created at
	// its commit, tracking it.
	SourceRemote = "remote"
)

// CheckoutTarget is what wt checkout's argument names.
type CheckoutTarget struct {
	// Branch is the local branch the worktree goes on.
	Branch string
	Source string
	// Commit is the local branch's tip, or the remote-tracking ref's.
	Commit string
	// Remote and RemoteRef are the remote and its remote-tracking ref,
	// refs/remotes/<remote>/<branch>, for SourceRemote.
	Remote, RemoteRef string
}

// upstream is RemoteRef as a person writes it: origin/topic.
func (t CheckoutTarget) upstream() string {
	return strings.TrimPrefix(t.RemoteRef, "refs/remotes/")
}

// ResolveCheckout reads what arg names, from local state alone: the
// remote-tracking refs are as the last fetch left them. In order: a local
// branch of exactly that name; <remote>/<branch> for a configured remote
// that has the branch; a bare <branch> exactly one remote has, or
// checkout.defaultRemote's when several do. A branch wt would create from a
// remote must not exist locally. Branch is arg when nothing matched.
func ResolveCheckout(ctx *kit.Context, arg string) (CheckoutTarget, *Problem) {
	t := CheckoutTarget{Branch: arg}
	if arg == "" {
		return t, &Problem{Code: jsonout.ProblemInvalidName, Message: "no branch given"}
	}
	oid, ok, err := ctx.Repo.ResolveRef("refs/heads/" + arg)
	if err != nil {
		// No code says "git failed"; refusing beats reading it as no local
		// branch and creating one from a remote.
		return t, &Problem{Code: jsonout.ProblemBranchMissing, Message: fmt.Sprintf(
			"git could not say whether branch %s is here: %s", arg, git.Reason(err))}
	}
	if ok && ctx.Repo.BranchExists(arg) {
		t.Source, t.Commit = SourceLocal, oid
		return t, nil
	}
	remotes, _ := ctx.Repo.Remotes()
	tracking, _ := ctx.Repo.RemoteTrackingRefs()
	candidate := func(remote, branch string) (CheckoutTarget, bool) {
		ref := "refs/remotes/" + remote + "/" + branch
		oid, ok := tracking[ref]
		if !ok || branch == "HEAD" {
			return CheckoutTarget{}, false
		}
		return CheckoutTarget{Branch: branch, Source: SourceRemote, Commit: oid, Remote: remote, RemoteRef: ref}, true
	}
	found := func(c CheckoutTarget) (CheckoutTarget, *Problem) {
		if taken, err := ctx.Repo.LookupBranch(c.Branch); err != nil {
			return c, &Problem{Code: jsonout.ProblemBranchExists, Message: fmt.Sprintf(
				"cannot tell whether branch %s exists: %s", c.Branch, git.Reason(err))}
		} else if taken {
			return c, &Problem{Code: jsonout.ProblemBranchExists, Message: fmt.Sprintf(
				"branch %s already exists here; `wt checkout %s` puts a worktree on it", c.Branch, c.Branch)}
		}
		return c, nil
	}

	// <remote>/<branch>; of two remotes that both prefix it, the longer.
	prefixed := ""
	for _, remote := range remotes {
		if rest, ok := strings.CutPrefix(arg, remote+"/"); ok && rest != "" && len(remote) > len(prefixed) {
			prefixed = remote
		}
	}
	if prefixed != "" {
		if c, ok := candidate(prefixed, strings.TrimPrefix(arg, prefixed+"/")); ok {
			return found(c)
		}
	}

	var hits []CheckoutTarget
	for _, remote := range remotes {
		if c, ok := candidate(remote, arg); ok {
			hits = append(hits, c)
		}
	}
	if len(hits) > 1 {
		def, _ := git.Run(ctx.Repo.MainRoot, "config", "--get", "checkout.defaultRemote")
		for _, c := range hits {
			if c.Remote == strings.TrimSpace(def) {
				return found(c)
			}
		}
		var names []string
		for _, c := range hits {
			names = append(names, c.upstream())
		}
		return t, &Problem{Code: jsonout.ProblemBranchAmbiguous, Message: fmt.Sprintf(
			"%s is on more than one remote: %s; name one, as `wt checkout %s`, or set checkout.defaultRemote",
			arg, strings.Join(names, ", "), names[0])}
	}
	if len(hits) == 1 {
		return found(hits[0])
	}
	if prefixed != "" {
		return t, &Problem{Code: jsonout.ProblemRemoteBranchMissing, Message: fmt.Sprintf(
			"%s has no branch %s as last fetched; `git fetch %s` if it is new",
			prefixed, strings.TrimPrefix(arg, prefixed+"/"), prefixed)}
	}
	return t, &Problem{Code: jsonout.ProblemBranchMissing, Message: fmt.Sprintf(
		"branch %s does not exist here or on a remote as last fetched; `git fetch` if it is new, `wt new` creates one", arg)}
}

// Checkout puts a worktree on a branch that exists — for reviewing a pull
// request or picking up work that already has a branch — locally, or on a
// remote as last fetched, in which case the local branch is created at the
// remote-tracking commit, tracking it. It never invents a branch no one has:
// that is a mistake worth reporting.
func Checkout(ctx *kit.Context, arg, work string, opts NewOptions, w io.Writer) (string, error) {
	t, prob := ResolveCheckout(ctx, arg)
	if prob != nil {
		return "", errors.New(prob.Message)
	}
	if work == "" {
		work = WorkNameFromBranch(t.Branch, ctx.Scheme().Suffix)
		if work == "" {
			return "", fmt.Errorf("could not derive a work name from branch %q", t.Branch)
		}
		if work != t.Branch {
			fmt.Fprintf(w, "Using work name %q for branch %s\n", work, t.Branch)
		}
	}

	typ := checkoutType(ctx, t.Branch)
	path := ctx.Scheme().Dir(typ, work)
	if why := checkedOut(ctx, t); why != "" {
		return "", errors.New(why)
	}
	if why := folderTaken(ctx, path, arg, typ, work); why != "" {
		return "", errors.New(why)
	}
	return AddAndProvision(ctx, path, CheckoutAdd(ctx, path, t, nil, w), opts, w, nil)
}

// checkoutType is the type whose folder branch's worktree goes in: its own for
// a branch named as `wt new` names them, of one of the repository's types, else
// the default.
func checkoutType(ctx *kit.Context, branch string) string {
	if typ, _, ok := ctx.Scheme().Parse(branch); ok && slices.Contains(ctx.Config.Types, typ) {
		return typ
	}
	return ctx.Config.DefaultType
}

// checkedOut is where t's branch has its worktree, as a refusal; "" when it
// has none.
func checkedOut(ctx *kit.Context, t CheckoutTarget) string {
	if t.Source != SourceLocal {
		return ""
	}
	if all, err := ctx.Repo.Worktrees(); err == nil {
		if wt, ok := all.ByBranch(t.Branch); ok {
			return fmt.Sprintf("branch %s is checked out at %s; git gives a branch only one worktree", t.Branch, wt.Path)
		}
	}
	return ""
}

// folderTaken is why no worktree can go at path, typ's folder of work; "" when
// nothing is there. It says what is, and the wt checkout of arg into a free
// folder; arg is "" where no folder would help.
func folderTaken(ctx *kit.Context, path, arg, typ, work string) string {
	if _, err := os.Stat(path); err != nil {
		return ""
	}
	why := path + " already exists"
	if all, err := ctx.Repo.Worktrees(); err == nil {
		if wt, ok := all.ByPath(path); ok && wt.Branch != "" {
			why = path + " holds " + wt.Branch
		} else if ok {
			why = path + " holds a worktree on no branch"
		}
	}
	if arg == "" {
		return why
	}
	var free string
	for n := 2; ; n++ {
		free = fmt.Sprintf("%s-%d", work, n)
		if _, err := os.Stat(ctx.Scheme().Dir(typ, free)); err != nil {
			break
		}
	}
	command := "wt checkout "
	if strings.HasPrefix(arg, "-") || strings.HasPrefix(free, "-") {
		command += "-- "
	}
	return fmt.Sprintf("%s; to check out %s in another folder: %s%s %s", why, arg, command, wtsync.ShellArg(arg), wtsync.ShellArg(free))
}

// CheckoutAdd is wt checkout's add: a worktree on the local branch as it is,
// or on one created from the remote-tracking ref first, which j records
// before the worktree is added. A local branch that
// appeared since the plan is never moved: that fails with
// repo.ErrBranchExists, nothing changed.
func CheckoutAdd(ctx *kit.Context, path string, t CheckoutTarget, j *CreateJournal, w io.Writer) func() error {
	return func() error {
		if t.Source != SourceRemote {
			fmt.Fprintf(w, "Checking out %s at %s\n", t.Branch, path)
			return ctx.Repo.AddExistingWorktree(path, t.Branch)
		}
		fmt.Fprintf(w, "Creating %s at %s (from %s, tracking it)\n", t.Branch, path, t.upstream())
		if err := ctx.Repo.CreateTrackingBranch(t.Branch, t.Commit, t.Remote, "refs/heads/"+t.Branch); err != nil {
			if errors.Is(err, repo.ErrBranchExists) {
				return fmt.Errorf("%w; branch %s appeared here since the plan and was left as it is; "+
					"`wt checkout %s` puts a worktree on it", err, t.Branch, t.Branch)
			}
			return err
		}
		j.branchMade(ctx)
		return ctx.Repo.AddExistingWorktree(path, t.Branch)
	}
}
