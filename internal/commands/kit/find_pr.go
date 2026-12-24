package kit

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/anlindstrom/wt/internal/find"
	"github.com/anlindstrom/wt/internal/git"
	"github.com/anlindstrom/wt/internal/github"
	"github.com/anlindstrom/wt/internal/repo"
)

// ErrPRUnknown marks a pull request number wt could not settle: there may be a
// worktree for it, so nothing else the number could name should be taken.
var ErrPRUnknown = errors.New("pull request not looked up")

type unknownPR struct{ error }

func (e unknownPR) Is(target error) bool { return target == ErrPRUnknown }
func (e unknownPR) Unwrap() error        { return e.error }

// prPattern reads "56" or "#56" as a pull request number; explicit says it
// was the second, which means nothing else. number is 0 for digits that are
// no pull request number.
func prPattern(pattern string) (number int, explicit, ok bool) {
	digits, explicit := strings.CutPrefix(pattern, "#")
	if digits == "" || strings.Trim(digits, "0123456789") != "" {
		return 0, false, false
	}
	// GitHub numbers pull requests in 32 bits.
	n, err := strconv.ParseInt(digits, 10, 32)
	if err != nil {
		n = 0
	}
	return int(n), explicit, true
}

// findPR resolves a pull request number to the worktrees of ctx's repository
// on its head branch, and never to another repository's. The cache is read
// first, and gh asked only when it does not decide.
//
// A bare number falls back to the fuzzy match here only when GitHub is not
// available or says there is no such pull request: a call that failed leaves
// open that there is one.
func findPR(ctx *Context, pattern string, number int, explicit bool) ([]find.Scored, error) {
	if ctx == nil {
		return nil, errors.New("a PR number needs a repository: cd into one first")
	}
	local := func() ([]find.Scored, error) {
		cands, err := candidates(ctx.Repo, ctx.Scheme(), true)
		if err != nil {
			return nil, unknownPR{err}
		}
		return find.Best(scoreAll(cands, pattern)), nil
	}
	if number == 0 {
		if explicit {
			return nil, fmt.Errorf("%q is not a pull request number", pattern)
		}
		return local()
	}
	gh, err := OpenGitHub(ctx)
	if err != nil {
		if explicit {
			return nil, err
		}
		return local()
	}
	worktrees, err := ctx.Repo.Worktrees()
	if err != nil {
		return nil, unknownPR{err}
	}
	if pr, ok := ReadPRCache(ctx, gh.Remote).FreshNumber(number, time.Now()); ok {
		on, _, err := prHeadWorktrees(ctx, gh.Remote, worktrees, pr)
		if err != nil {
			return nil, unknownPR{err}
		}
		if len(on) > 0 {
			return on, nil
		}
	}
	pr, err := gh.CLI.ViewIn(ctx.Repo.MainRoot, gh.Remote, number)
	switch {
	case github.NoSuchPR(err):
		missing := fmt.Errorf("no pull request #%d in %s", number, gh.Remote.Slug)
		if explicit {
			return nil, missing
		}
		matches, err := local()
		if err == nil && len(matches) == 0 {
			err = fmt.Errorf("%w, and no worktree of %s matches %q", missing, ctx.Repo.Name, pattern)
		}
		return matches, err
	case err != nil:
		return nil, unknownPR{fmt.Errorf("could not look up pull request #%d: %w", number, gh.Fail(err))}
	}
	on, unsure, err := prHeadWorktrees(ctx, gh.Remote, worktrees, pr)
	switch {
	case err != nil:
		return nil, unknownPR{err}
	case len(on) > 0:
		return on, nil
	case unsure != "":
		return nil, unknownPR{fmt.Errorf("#%d comes from %s's %s, and wt cannot tell that the branch in %s is that one; "+
			"name the worktree instead", number, headOwner(gh.Remote, pr), pr.HeadRefName, unsure)}
	}
	// GH_REPO holds the checkout to the repository asked about here.
	return nil, fmt.Errorf("#%d (%s) has no worktree here; next: GH_REPO=%s/%s wt pr checkout %d",
		number, OneLine(pr.Title), gh.Remote.Host, gh.Remote.Slug, number)
}

// prHeadWorktrees is every worktree on pr's head: its branch tracks it,
// whatever the branch is called, or has pr's name for it and no upstream while
// the head is this repository's own. unsure is a worktree whose branch has the
// name, and too little to say whether it is the head.
func prHeadWorktrees(ctx *Context, base github.Remote, worktrees repo.Worktrees, pr github.PR) (on []find.Scored, unsure string, err error) {
	names := pr.Branches(ctx.Config.MainBranch)
	for _, wt := range worktrees {
		if wt.Branch == "" {
			continue
		}
		up, err := upstreamOf(base, wt, pr)
		if err != nil {
			return nil, "", err
		}
		named := slices.Contains(names, wt.Branch)
		switch {
		case up == upstreamHead, up == upstreamNone && named && !pr.IsCrossRepository:
			c := candidate(ctx.Repo, wt, ctx.Scheme(), true)
			c.PR = pr.Number
			on = append(on, find.Scored{Candidate: c, Tier: find.TierExactWork})
		case up != upstreamElsewhere && named:
			unsure = wt.Path
		}
	}
	return on, unsure, nil
}

// headOwner is who owns the repository pr's head branch is in.
func headOwner(base github.Remote, pr github.PR) string {
	if pr.IsCrossRepository {
		return pr.HeadRepositoryOwner.Login
	}
	owner, _, _ := strings.Cut(base.Slug, "/")
	return owner
}

// upstream is what a worktree's branch says about being a pull request's head.
type upstream int

const (
	upstreamUnreadable upstream = iota // it cannot be established
	upstreamNone                       // the branch has none
	upstreamHead
	upstreamElsewhere
)

// checkedOut reports whether a worktree's folder is there to be read.
func checkedOut(path string) bool {
	_, err := os.Stat(filepath.Join(path, ".git"))
	return err == nil
}

// upstreamOf reads the upstream of wt's branch, as that worktree's config has
// it. A checkout that is not there has a config nobody can read in full.
func upstreamOf(base github.Remote, wt repo.Worktree, pr github.PR) (upstream, error) {
	if !checkedOut(wt.Path) {
		return upstreamUnreadable, nil
	}
	opts := git.Opts{Dir: wt.Path}
	read := func(out []byte, err error) (string, error) {
		if _, err := git.Answer(err, 1); err != nil {
			return "", fmt.Errorf("reading the upstream of %s in %s: %w", wt.Branch, wt.Path, err)
		}
		return strings.TrimSpace(string(out)), nil
	}
	merge, err := read(git.Exec(opts, "config", "--get", "branch."+wt.Branch+".merge"))
	if err != nil {
		return upstreamUnreadable, err
	}
	var slug string
	switch merge {
	case "":
		return upstreamNone, nil
	case fmt.Sprintf("refs/pull/%d/head", pr.Number):
		slug = base.Slug
	case "refs/heads/" + pr.HeadRefName:
		slug = base.Slug
		if pr.IsCrossRepository {
			if pr.HeadRepository.Name == "" {
				return upstreamUnreadable, nil
			}
			slug = pr.HeadRepositoryOwner.Login + "/" + pr.HeadRepository.Name
		}
	default:
		return upstreamElsewhere, nil
	}
	// The remote is a configured name, or the URL itself for a fork.
	name, err := read(git.Exec(opts, "config", "--get", "branch."+wt.Branch+".remote"))
	if err != nil || name == "" {
		return upstreamUnreadable, err
	}
	if name == "." {
		return upstreamElsewhere, nil
	}
	// The URL git fetches from: the first, with insteadOf applied.
	url, err := read(git.Exec(opts, "ls-remote", "--get-url", name))
	if err != nil {
		return upstreamUnreadable, err
	}
	remote, ok := github.RemoteFromURL(name, url)
	switch {
	case !ok:
		return upstreamUnreadable, nil
	case strings.EqualFold(remote.Host, base.Host) && strings.EqualFold(remote.Slug, slug):
		return upstreamHead, nil
	}
	return upstreamElsewhere, nil
}
