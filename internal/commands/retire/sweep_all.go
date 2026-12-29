package retire

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/anlindstrom/wt/internal/agents"
	"github.com/anlindstrom/wt/internal/commands/kit"
	"github.com/anlindstrom/wt/internal/config"
	"github.com/anlindstrom/wt/internal/reposel"
)

// SweepAllOptions is a sweep across repositories: the one-repository options
// every repository is swept with, and the one question asked for all of them.
type SweepAllOptions struct {
	SweepOptions
	// Ask puts the question for the whole run, and nil means there is nobody
	// to ask: the plans are printed and nothing is swept, as with one
	// repository.
	Ask kit.Ask
}

// repoSweep is one repository's part of a sweep across many.
type repoSweep struct {
	target reposel.Target
	ctx    *kit.Context
	plan   SweepPlan
	log    bytes.Buffer // what fetching and planning printed, shown with its plan
	err    error
}

// quiet is a plan with nothing to show: nothing goes, and nothing is kept
// that would want a word.
func (s *repoSweep) quiet() bool {
	p := s.plan
	return s.err == nil && p.Empty() && len(p.CheckedOut) == 0 && len(p.Gone) == 0
}

// SweepAll sweeps every repository a selection names: fetch and plan each, a
// few at a time; print every plan with something in it, one section per
// repository; ask once for the lot; then carry out each repository's plan the
// way a sweep of it alone would, re-reading it first. A repository that
// cannot be swept is reported and the rest go ahead.
func SweepAll(u *config.User, sel reposel.Selection, opts SweepAllOptions, w io.Writer) error {
	var failed []string
	// The user file is one for every repository, so one refusal covers them.
	var unread, refused error
	return kit.Bulk[*repoSweep]{
		Watch: func(w io.Writer) func() { return kit.WatchSignals(w, nil) },
		Plan: func(repos []reposel.Target) ([]*repoSweep, error) {
			// The sessions are listed once for every repository's plan:
			// `claude agents` knows them all, and twenty listings would say
			// the same thing twenty times. Before anything goes, each
			// repository lists them again.
			listed, listErr := opts.listAgents(nil)
			one := opts.SweepOptions
			one.Agents, one.Relist = listed, nil
			if listed == nil {
				one.Agents = []agents.Agent{}
			}
			return reposel.Each(repos, reposel.Parallelism, func(t reposel.Target) *repoSweep {
				s := &repoSweep{target: t}
				s.ctx, s.plan, s.err = planRepoSweep(t, one, listErr, &s.log)
				return s
			}), nil
		},
		Report: func(w io.Writer, sweeps []*repoSweep) string {
			home, _ := os.UserHomeDir()
			var quiet []string
			branches, worktrees, repos := 0, 0, 0
			for _, s := range sweeps {
				if s.quiet() {
					quiet = append(quiet, s.target.Name)
					continue
				}
				fmt.Fprintf(w, "== %s  %s\n", s.target.Name, kit.AbbreviateHome(s.target.Path, home))
				if s.err != nil {
					fmt.Fprintf(w, "! %v\n\n", s.err)
					failed = append(failed, s.target.Name)
					continue
				}
				_, _ = w.Write(s.log.Bytes())
				s.plan.Render(w, opts.Width)
				if !s.plan.Empty() {
					unread = keepListUnread(s.ctx)
					branches += len(s.plan.Delete)
					worktrees += len(s.plan.Remove)
					repos++
				}
			}
			if len(quiet) > 0 {
				fmt.Fprintf(w, "Nothing to sweep in %s: %s\n", kit.Count(len(quiet), "repository", "repositories"), strings.Join(quiet, ", "))
			}
			if repos == 0 {
				return ""
			}
			return sweepCounts(branches, worktrees) + " across " + kit.Count(repos, "repository", "repositories")
		},
		Decide: func(w io.Writer, what string) bool {
			switch {
			case unread != nil && opts.DryRun:
				fmt.Fprintf(w, "A sweep would refuse: %v\n", unread)
			case unread != nil:
				refused = fmt.Errorf("nothing was swept: %w", unread)
				return false
			}
			return kit.Decision{DryRun: opts.DryRun, Yes: opts.Yes, Ask: opts.Ask}.Decide(w, "sweep", "swept", what)
		},
		// Each repository's apply lists the sessions again itself,
		// immediately before it removes anything, as a sweep of it alone
		// does: a session that arrived while the question was open, or while
		// the repositories before it were swept, keeps its worktree.
		Apply: func(w io.Writer, sweeps []*repoSweep) {
			for _, s := range sweeps {
				if s.err != nil || s.plan.Empty() {
					continue
				}
				fmt.Fprintf(w, "== %s\n", s.target.Name)
				if err := s.plan.apply(s.ctx, opts.SweepOptions, w); err != nil {
					fmt.Fprintf(w, "! %v\n", err)
					failed = append(failed, s.target.Name)
				}
			}
		},
		End: func(sweeps []*repoSweep) error {
			if refused != nil {
				return refused
			}
			return failures(failed, len(sweeps))
		},
	}.Run(u, sel, w)
}

// planRepoSweep is one repository's sweep up to the question: the checks a
// sweep of it alone makes, its fetch, and its plan. What the fetch prints goes
// to log, to be shown with the plan.
func planRepoSweep(t reposel.Target, opts SweepOptions, listErr error, log io.Writer) (*kit.Context, SweepPlan, error) {
	if t.Problem != "" {
		return nil, SweepPlan{}, fmt.Errorf("%s: %s", t.Path, t.Problem)
	}
	ctx, err := kit.Open(t.Path, io.Discard)
	if err != nil {
		return nil, SweepPlan{}, err
	}
	if err := sweepGuard(ctx); err != nil {
		return nil, SweepPlan{}, err
	}
	if err := SweepFetch(ctx, opts.NoFetch, log); err != nil {
		return nil, SweepPlan{}, err
	}
	bases, err := ctx.Repo.TrunkBases(ctx.Config.MainBranch)
	if err != nil {
		return nil, SweepPlan{}, err
	}
	list := func() ([]agents.Agent, error) { return opts.Agents, listErr }
	plan, err := PlanSweep(ctx, bases, list, opts.pullRequests(ctx), opts.Reap, opts.IdleFor)
	return ctx, plan, err
}

// sweepCounts is "3 branches and 2 worktrees", leaving out a zero.
func sweepCounts(branches, worktrees int) string {
	var parts []string
	if branches > 0 {
		parts = append(parts, kit.Count(branches, "branch", "branches"))
	}
	if worktrees > 0 {
		parts = append(parts, kit.Count(worktrees, "worktree"))
	}
	return strings.Join(parts, " and ")
}

// failures is the error a run across repositories ends with when any of them
// could not be swept, naming them; nil when every one could.
func failures(failed []string, of int) error {
	if len(failed) == 0 {
		return nil
	}
	return fmt.Errorf("%d of %s could not be swept in full: %s", len(failed), kit.Count(of, "repository", "repositories"), strings.Join(failed, ", "))
}
