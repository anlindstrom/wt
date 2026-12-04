package kit

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/anlindstrom/wt/internal/config"
	"github.com/anlindstrom/wt/internal/find"
	"github.com/anlindstrom/wt/internal/naming"
	"github.com/anlindstrom/wt/internal/repo"
	"github.com/anlindstrom/wt/internal/reposel"
)

// Roots returns the directories to scan for other repositories: the ones
// RootsFor resolves, from WT_ROOTS, the user file's [roots], or the defaults.
func Roots() []string {
	u, _ := config.LoadUser()
	roots, _ := reposel.RootsFor(u)
	out := make([]string, 0, len(roots))
	for _, r := range roots {
		out = append(out, r.Path)
	}
	return out
}

// scanned is the roots Find scans from c: its own, or Roots. c may be nil.
func (c *Context) scanned() []string {
	if c != nil && c.Roots != nil {
		return c.Roots
	}
	return Roots()
}

// ErrNotInRepo is the answer for a command that needs the repository the
// caller is standing in, from outside every repository.
var ErrNotInRepo = errors.New("not inside a git repository")

// Find resolves a fuzzy pattern to the best-matching worktrees.
//
// The current repository is searched first and wins ties, but only a strong hit
// — exact work name, exact branch or <type>/<work>, or a work-name prefix —
// ends the search there. A vaguer local hit also scans the roots and competes
// on merit, because otherwise an incidental substring beats a real match next
// desk: standing in one repo, "arch" matches wordsearch_ism and would
// quietly shadow the feat_wt/arch worktrees that actually exist elsewhere.
//
// A pattern that is a pull request number, "56" or "#56", is resolved by
// findPR within the current repository.
//
// ctx may be nil when the caller is not inside a repository.
func Find(ctx *Context, pattern string) ([]find.Scored, error) {
	var scored []find.Scored

	// "/" is the repository you are in — its main checkout — and so is nothing
	// at all, so `wt cd` with no argument has somewhere to go. "." is the
	// worktree you are standing in, the main checkout included, resolved the
	// way every other command resolves it. Neither searches anything, and
	// outside a repository neither names a place: that is the error, not
	// "no worktree matches".
	if IsRoot(pattern) || pattern == "" || IsDot(pattern) {
		if ctx == nil {
			return nil, ErrNotInRepo
		}
		wt := repo.Worktree{Path: ctx.Repo.MainRoot, Branch: ctx.Repo.BranchAt(ctx.Repo.MainRoot), IsMain: true}
		if IsDot(pattern) {
			names, err := WorkNames(ctx)
			if err != nil {
				return nil, err
			}
			if wt, _, err = StandingWorktree(ctx, names); err != nil {
				return nil, err
			}
		}
		return []find.Scored{{
			Candidate: candidate(ctx.Repo, wt, ctx.Scheme(), true),
			Tier:      find.TierExactWork,
		}}, nil
	}

	if number, explicit, ok := prPattern(pattern); ok {
		return findPR(ctx, pattern, number, explicit)
	}

	if ctx != nil {
		local, err := candidates(ctx.Repo, ctx.Scheme(), true)
		if err != nil {
			return nil, err
		}
		scored = scoreAll(local, pattern)
		if t := find.StrongestTier(scored); t > 0 && t <= find.TierWorkPrefix {
			return find.Best(scored), nil
		}
	}

	seen := map[string]bool{}
	for _, s := range scored {
		seen[s.Path] = true
	}
	for _, r := range scanRoots(ctx.scanned()) {
		if ctx != nil && r.MainRoot == ctx.Repo.MainRoot {
			continue
		}
		cands, err := candidates(r, schemeFor(r, ctx.UserConfig()), false)
		if err != nil {
			continue
		}
		for _, s := range scoreAll(cands, pattern) {
			if !seen[s.Path] {
				seen[s.Path] = true
				scored = append(scored, s)
			}
		}
	}
	return find.Best(scored), nil
}

// schemeFor is how another repository spells its worktrees, falling back to
// the defaults when it has no readable configuration — a repo wt does not
// manage still has worktrees worth finding. The person's own branch suffix
// travels with them, since it is the same person reading these names.
func schemeFor(r *repo.Repo, u *config.User) naming.Scheme {
	c, _, err := loadFor(r)
	if err != nil {
		c = &config.Config{TypeSuffix: config.DefaultTypeSuffix, BranchSuffix: config.DefaultTypeSuffix}
	}
	return scheme(r, c, u)
}

func candidates(r *repo.Repo, sch naming.Scheme, local bool) ([]find.Candidate, error) {
	worktrees, err := r.Worktrees()
	if err != nil {
		return nil, err
	}
	out := make([]find.Candidate, 0, len(worktrees))
	for _, wt := range worktrees {
		out = append(out, candidate(r, wt, sch, local))
	}
	return out, nil
}

// candidate is a worktree as the matcher sees it: the main checkout goes by
// the repository's name, a linked worktree by the work name its branch
// carries, and failing that by its directory. That is the same name `wt list`
// prints for it. One that follows the convention also goes by <type>/<work>,
// which is what completion offers.
func candidate(r *repo.Repo, wt repo.Worktree, sch naming.Scheme, local bool) find.Candidate {
	work, spec := r.Name, ""
	if !wt.IsMain {
		switch t, w, ok := sch.Parse(wt.Branch); {
		case ok:
			work, spec = w, t+"/"+w
		default:
			if t, w, ok := sch.ClassifyPath(wt.Path); ok {
				work, spec = w, t+"/"+w
			} else if work = wt.Branch; work == "" {
				work = filepath.Base(wt.Path)
			}
		}
	}
	return find.Candidate{
		Work:   work,
		Branch: wt.Branch,
		Spec:   spec,
		Repo:   r.Name,
		Path:   wt.Path,
		Local:  local,
	}
}

// scoreAll scores every candidate. A pattern containing "/" is tried whole
// first, so a full branch name or <type>/<work> works; only if nothing matches
// is it split into repo/work, so "personal/arch" disambiguates across
// repositories. The start of a <type>/<work> does not count as a match for
// that: it is scored beside the split, each candidate keeping the better of
// its two tiers, so it cannot hide the worktree the split names outright.
func scoreAll(cands []find.Candidate, pattern string) []find.Scored {
	var out []find.Scored
	for _, c := range cands {
		if s, ok := find.Score(c, pattern, ""); ok {
			out = append(out, s)
		}
	}
	if !strings.Contains(pattern, "/") {
		return out
	}
	for _, s := range out {
		if s.Tier != find.TierTypedPrefix {
			return out
		}
	}
	at := make(map[string]int, len(out))
	for i, s := range out {
		at[s.Path] = i
	}
	cut := strings.LastIndex(pattern, "/")
	repoPat, workPat := pattern[:cut], pattern[cut+1:]
	for _, c := range cands {
		s, ok := find.Score(c, workPat, repoPat)
		if !ok {
			continue
		}
		if i, seen := at[s.Path]; !seen {
			out = append(out, s)
		} else if s.Tier < out[i].Tier {
			out[i] = s
		}
	}
	return out
}

// scanRoots finds repositories one level under each root, or the root itself
// when it is one. A linked worktree
// that happens to sit at that depth reports its whole repository, so results
// are deduplicated by main-worktree path.
func scanRoots(roots []string) []*repo.Repo {
	seen := map[string]bool{}
	var out []*repo.Repo
	add := func(dir string) {
		r, err := repo.Discover(dir)
		if err != nil || seen[r.MainRoot] {
			return
		}
		seen[r.MainRoot] = true
		out = append(out, r)
	}
	for _, root := range roots {
		// A root that is a checkout is that one repository, and what is
		// under it is its own business.
		if reposel.IsCheckout(root) {
			add(root)
			continue
		}
		entries, err := os.ReadDir(root)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if dir := filepath.Join(root, e.Name()); reposel.IsCheckout(dir) {
				add(dir)
			}
		}
	}
	return out
}
