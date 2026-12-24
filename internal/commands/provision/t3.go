package provision

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/anlindstrom/wt/internal/commands/kit"
	"github.com/anlindstrom/wt/internal/git"
	"github.com/anlindstrom/wt/internal/jsonout"
	"github.com/anlindstrom/wt/internal/repo"
)

// T3Request is what T3 Code asks of a project's worktreeLayout create
// command, in the T3_* variables it runs it with.
type T3Request struct {
	// ProjectRoot is the project's own checkout, Root the thread's folder and
	// ProjectPath where in it the project's checkout goes: Root itself, unless
	// the project takes in repositories beside its own.
	ProjectRoot, Root, ProjectPath string
	// Branch is the thread's branch.
	Branch string
	// Base is what the thread starts from, empty when T3 gave none.
	Base string
	// Repositories are the project's other repositories that get a checkout.
	Repositories []string
}

// mayBeRebuild reports whether T3 may be rebuilding a folder that went
// missing. It names no base then, and nothing else tells: an agent that
// started a thread without naming one looks the same, and gets what a rebuild
// needs, which does a new thread no harm.
func (r T3Request) mayBeRebuild() bool { return r.Base == "" }

// T3RequestFromEnv reads the request from the environment T3 Code sets.
func T3RequestFromEnv(getenv func(string) string) (T3Request, error) {
	r := T3Request{
		ProjectRoot: getenv("T3_PROJECT_ROOT"),
		Root:        getenv("T3_WORKTREE_ROOT"),
		ProjectPath: getenv("T3_WORKTREE_PROJECT_PATH"),
		Branch:      getenv("T3_WORKTREE_BRANCH"),
		Base:        getenv("T3_WORKTREE_BASE"),
	}
	for _, v := range []struct{ name, value string }{
		{"T3_PROJECT_ROOT", r.ProjectRoot},
		{"T3_WORKTREE_ROOT", r.Root},
		{"T3_WORKTREE_PROJECT_PATH", r.ProjectPath},
	} {
		if !filepath.IsAbs(v.value) {
			return r, fmt.Errorf("%s is %q, not an absolute path; T3 Code sets it when it runs this command", v.name, v.value)
		}
	}
	if r.Branch == "" {
		return r, errors.New("T3_WORKTREE_BRANCH is empty; T3 Code sets it when it runs this command")
	}
	for _, path := range strings.Split(getenv("T3_WORKTREE_REPOSITORIES"), "\n") {
		if path != "" {
			r.Repositories = append(r.Repositories, path)
		}
	}
	return r, nil
}

// T3Create makes a T3 Code thread's checkouts where T3 wants them, on the
// branch T3 chose. What wt decides is the rest: the commit a new branch is
// cut from, by wt new's rule, and the provisioning.
//
// T3 runs it again when the thread's folder went missing, so a checkout that
// is there is left alone and a branch that is there is checked out, never
// moved. Nothing is undone here when it fails: T3 removes the checkouts a
// failed command left, and the branches that were not there before it ran.
func T3Create(ctx *kit.Context, req T3Request, w io.Writer) error {
	if !repo.SamePath(ctx.Repo.Root, req.ProjectRoot) {
		return fmt.Errorf("T3_PROJECT_ROOT is %s, not the root of the repository this runs in, %s", req.ProjectRoot, ctx.Repo.Root)
	}
	if err := os.MkdirAll(req.Root, 0o755); err != nil {
		return err
	}
	made, err := t3Checkout(ctx, req.ProjectPath, req, w)
	if err != nil {
		return err
	}
	switch {
	case !made:
	case kit.T3RunsSetup() && !req.mayBeRebuild():
		// T3 runs its setup script after a new worktree, with the output in
		// the thread, and not after a rebuilt one.
		fmt.Fprintln(w, "provisioning is left to T3 Code's setup script")
	default:
		if err := setup(ctx, req.ProjectPath, SetupOptions{Source: "t3"}, w, nil); err != nil {
			return err
		}
	}

	// T3 lists them as they were picked. One inside another goes after it,
	// because git puts no worktree in a folder that holds something.
	for _, path := range slices.Sorted(slices.Values(req.Repositories)) {
		if err := t3Repository(path, req, w); err != nil {
			return fmt.Errorf("%s: %w\n  a repository inside the project that needs no worktree goes in ignoreRepositories in t3.json", path, err)
		}
	}
	return nil
}

// t3Repository checks out one of the project's other repositories, at the
// place it has beside or inside the project, and provisions it: T3's setup
// script covers the project's own checkout alone.
func t3Repository(path string, req T3Request, w io.Writer) error {
	// The thread's folder mirrors the one that holds the project and its
	// repositories, so what leads from project to repository there leads from
	// checkout to checkout here.
	rel, err := filepath.Rel(req.ProjectRoot, path)
	if err != nil {
		return err
	}
	target := filepath.Join(req.ProjectPath, rel)
	ctx, err := kit.Open(path, w)
	if err != nil {
		return err
	}
	made, err := t3Checkout(ctx, target, req, w)
	if err != nil || !made {
		return err
	}
	return setup(ctx, target, SetupOptions{Source: "t3"}, w, nil)
}

// t3Checkout puts the thread's branch at path, and reports whether it had to.
func t3Checkout(ctx *kit.Context, path string, req T3Request, w io.Writer) (made bool, err error) {
	// git takes an empty folder for a new worktree, and a folder that exists
	// compares by its real path with what git lists. The project's checkout
	// may hold a symlink where another repository goes.
	if _, err := makeParents(req.Root, filepath.Join(path, ".git")); errors.Is(err, errEscapes) {
		return false, fmt.Errorf("its checkout would be %s, outside the thread's folder %s", path, req.Root)
	} else if err != nil {
		return false, err
	}
	entries, err := os.ReadDir(path)
	if err != nil {
		return false, err
	}
	worktrees, err := ctx.Repo.Worktrees()
	if err != nil {
		return false, err
	}
	registered, listed := worktrees.ByPath(path)
	switch {
	case listed && len(entries) == 0 && req.mayBeRebuild():
		err = ctx.Repo.ReplaceMissingWorktree(path, req.Branch)
	case listed && len(entries) > 0:
		return false, t3CheckoutStands(registered, req.Branch, w)
	default:
		err = t3Add(ctx, path, req, w)
	}
	if err != nil {
		return false, err
	}
	kit.ExcludeFromTimeMachine(ctx, path, w)
	return true, nil
}

// t3CheckoutStands refuses a worktree that is there and not the thread's.
func t3CheckoutStands(wt repo.Worktree, branch string, w io.Writer) error {
	if _, err := os.Stat(filepath.Join(wt.Path, ".git")); err != nil {
		return fmt.Errorf("%s holds files that are no checkout; move them away", wt.Path)
	}
	if wt.Branch != branch {
		return fmt.Errorf("%s is already a worktree, on %q and not on %s", wt.Path, wt.Branch, branch)
	}
	fmt.Fprintf(w, "%s is there already, on %s\n", wt.Path, branch)
	return nil
}

// t3Add makes a checkout that is not there yet, on a new branch cut from the
// base. A branch that is there is checked out when this may be a rebuild. Else
// git refuses it: T3 chose a free name, so it is somebody's who took it since,
// and T3 deletes the branch of a thread that is cancelled.
func t3Add(ctx *kit.Context, path string, req T3Request, w io.Writer) error {
	if req.mayBeRebuild() {
		target, problem := ResolveCheckout(ctx, req.Branch)
		switch {
		case problem == nil && target.Branch == req.Branch:
			return CheckoutAdd(ctx, path, target, nil, w)()
		case problem == nil:
			// Such as origin/topic, gone here: wt reads that as origin's topic.
			return fmt.Errorf("branch %s is not here, and wt would check out %s for it", req.Branch, target.Branch)
		case problem.Code != jsonout.ProblemBranchMissing && problem.Code != jsonout.ProblemRemoteBranchMissing:
			// The branch is somewhere: cut from trunk it would lose its work.
			return errors.New(problem.Message)
		}
	}
	base, err := t3Base(ctx, req.Base, w)
	if errors.Is(err, errNoBase) && baseIsElsewhere(req) {
		// As in T3's own worktrees.
		fmt.Fprintf(w, "%v; starting from %s\n", err, ctx.Config.MainBranch)
		base, err = t3Base(ctx, "", w)
	}
	if err != nil {
		return err
	}
	if base.Note != "" {
		fmt.Fprintln(w, base.Note)
	}
	if base.Branch == ctx.Config.MainBranch {
		bringTrunkUp(ctx, base, w)
	}
	if err := newAdd(ctx, path, req.Branch, base, w)(); err != nil {
		return err
	}
	recordT3Base(ctx, req.Branch, base, w)
	return nil
}

// baseIsElsewhere reports whether the project or one of its repositories has
// the thread's base: then the ones without it start from their trunk, and a
// base none of them has is a mistake.
func baseIsElsewhere(req T3Request) bool {
	if len(req.Repositories) == 0 {
		return false
	}
	return slices.ContainsFunc(append([]string{req.ProjectRoot}, req.Repositories...), func(path string) bool {
		ctx, err := kit.Open(path, io.Discard)
		if err != nil {
			return false
		}
		_, err = t3Base(ctx, req.Base, io.Discard)
		return err == nil
	})
}

// errNoBase is a base the repository does not have.
var errNoBase = errors.New("no such branch or commit to start from, here or on origin")

// t3Base is what a thread's new branch is cut from. origin/<branch> is origin's
// where origin has it; a branch that is here is the newer of it and origin's, as
// wt new takes trunk; a branch only origin has is origin's; anything else is the
// commit it names (commitNamed), a short tag name too unless origin has a branch
// of that name. No base, or the HEAD a client sends for none, is trunk.
func t3Base(ctx *kit.Context, name string, w io.Writer) (baseChoice, error) {
	noBase := fmt.Errorf("%s has %w: %q", ctx.Repo.Name, errNoBase, name)
	if strings.HasPrefix(name, "-") {
		return baseChoice{}, noBase // git fetch would read it as an option
	}
	branch, wantsBranch := strings.CutPrefix(name, "refs/heads/")
	if wantsBranch = wantsBranch && (branch == "" || canNameABranch(ctx, branch)); wantsBranch {
		name = branch
	}
	if name == "" || name == "HEAD" {
		name, wantsBranch = ctx.Config.MainBranch, true
	}
	fetch := func(branch string) {
		if line := fetchBranch(ctx, branch); line != "" {
			fmt.Fprintln(w, line)
		}
	}
	// ofOrigin is origin's branch, fetched, and nothing when it has none.
	ofOrigin := func(branch string) (baseChoice, error) {
		// topic~1 is a commit and no branch, though git reads it behind any prefix.
		if !canNameABranch(ctx, branch) {
			return baseChoice{}, nil
		}
		fetch(branch)
		id, ok, err := ctx.Repo.ResolveRef("refs/remotes/origin/" + branch)
		if err != nil || !ok {
			return baseChoice{}, err
		}
		return baseChoice{Ref: "origin/" + branch, Source: BaseRemote, Branch: branch, Commit: id,
			Note: fmt.Sprintf("cut from origin/%s @ %s", branch, git.ShortID(id, 10))}, nil
	}

	theirs, origins := strings.CutPrefix(strings.TrimPrefix(name, "refs/remotes/"), "origin/")
	if origins && !wantsBranch {
		if c, err := ofOrigin(theirs); err != nil || c.Commit != "" {
			return c, err
		}
	}
	if wantsBranch || !namedInFull(name) {
		if here, err := ctx.Repo.LookupBranch(name); err != nil {
			return baseChoice{}, err
		} else if here {
			fetch(name)
			if c := chooseNewer(ctx, name); c.Commit != "" {
				return c, nil
			}
			return baseChoice{}, noBase
		}
	}
	commit := ""
	if !wantsBranch {
		var err error
		if commit, err = commitNamed(ctx, name); err != nil {
			return baseChoice{}, err
		}
	}
	if !origins || wantsBranch {
		_, tracked, _ := ctx.Repo.ResolveRef("refs/remotes/origin/" + name)
		if wantsBranch || !namedInFull(name) && (commit == "" || tracked) {
			if c, err := ofOrigin(name); err != nil || c.Commit != "" {
				return c, err
			}
		}
	}
	if commit == "" {
		return baseChoice{}, noBase
	}
	return baseChoice{Ref: name, Source: BaseGiven, Commit: commit,
		Note: fmt.Sprintf("cut from %s @ %s", name, git.ShortID(commit, 10))}, nil
}

// recordT3Base notes the branch a thread's branch was cut from where T3 Code
// keeps that for the worktrees it makes itself: its diffs and the base of its
// pull requests come from there, and it records nothing for a checkout a
// command made. The ref is the one whose commit the branch was cut from, or
// trunk's unpushed commits would count as the thread's. A failure costs T3 its guess, not the worktree.
func recordT3Base(ctx *kit.Context, branch string, base baseChoice, w io.Writer) {
	if base.Branch == "" {
		return
	}
	ref := "refs/remotes/origin/" + base.Branch
	if id, _, _ := ctx.Repo.ResolveRef(ref); id != base.Commit {
		ref = "refs/heads/" + base.Branch
	}
	if err := errors.Join(
		ctx.Repo.SetBranchConfig(branch, "t3-merge-base", base.Branch),
		ctx.Repo.SetBranchConfig(branch, "t3-merge-base-ref", ref),
	); err != nil {
		fmt.Fprintf(w, "T3 Code will not know %s was cut from %s: %v\n", branch, base.Branch, err)
	}
}
