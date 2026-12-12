package synccmd

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/anlindstrom/wt/internal/commands/kit"
	"github.com/anlindstrom/wt/internal/git"
	"github.com/anlindstrom/wt/internal/jsonout"
	"github.com/anlindstrom/wt/internal/repo"
	"github.com/anlindstrom/wt/internal/wtsync"
)

// ownedCommit is a fixup --by-owner committed, or would.
type ownedCommit struct {
	// SHA is null for a dry run.
	SHA     *string                   `json:"sha"`
	Subject string                    `json:"subject"`
	Target  lineCommitRef             `json:"target"`
	Hunks   jsonout.List[wtsync.Hunk] `json:"hunks"`
	Fold    fixupFold                 `json:"fold"`
}

type fixupFold struct {
	Verdict wtsync.ProbeVerdict `json:"verdict"`
	Why     *string             `json:"why"`
}

// unassignedHunk is a change --by-owner leaves in the worktree.
type unassignedHunk struct {
	wtsync.Hunk
	Reason wtsync.LeftReason           `json:"reason"`
	Owners jsonout.List[lineCommitRef] `json:"owners"`
	Why    *string                     `json:"why"`
}

// RevAmong is the first of paths that names no file here but a commit: what
// --by-owner takes is paths, and without it fixup takes a commit.
func RevAmong(ctx *kit.Context, paths []string) (string, bool) {
	for _, p := range paths {
		at := p
		if !filepath.IsAbs(at) {
			at = filepath.Join(ctx.Cwd, at)
		}
		if _, err := os.Lstat(at); err == nil {
			continue
		}
		if known, err := git.Run(ctx.Cwd, "--literal-pathspecs", "ls-files", "--", p); err != nil || known != "" {
			continue
		}
		if _, ok := commitNamed(ctx.Cwd, p); ok {
			return p, true
		}
	}
	return "", false
}

// syncByOwner is wt sync fixup --by-owner: it commits the changes of the
// worktree the caller stands in as fixups of the commits of its line that own
// the changed lines, and leaves the rest.
func syncByOwner(ctx *kit.Context, opts FixupOptions, w io.Writer) error {
	res := newFixupResult(opts)
	fold, err := writeByOwner(ctx, opts, &res, w)
	if !opts.JSON {
		printByOwner(w, res, fold)
	}
	if err != nil {
		return refuseFixup(w, opts, res, err)
	}
	if opts.JSON {
		return jsonout.WriteJSON(w, res)
	}
	return nil
}

// writeByOwner commits, unless opts.DryRun, and records in res what it learns
// on the way. res.Commits holds what is on the branch, or would be; fold is as
// for writeFixup.
func writeByOwner(ctx *kit.Context, opts FixupOptions, res *fixupResult, w io.Writer) (fold string, err error) {
	wt, guard, done, err := fixupStart(ctx, opts, w)
	if err != nil {
		return "", err
	}
	defer done()
	if locked, err := wtsync.IndexBlocked(wt.Path); err != nil {
		return "", err
	} else if locked != "" {
		return "", nothingCommitted(locked)
	}
	// Ahead of the branch: a rebase leaves none checked out.
	if err := notMidOperation(wt.Path); err != nil {
		return "", err
	}
	line, err := heldLine(ctx, wt)
	if err != nil {
		return "", nothingCommitted(err.Error())
	}
	res.Branch, res.Tip = &line.Branch, &line.Head
	drift, why, err := wtsync.ReadDrift(wt.Path, ctx.Cwd, line, opts.Paths)
	if err != nil {
		return "", err
	}
	if why != "" {
		return "", nothingCommitted(why)
	}
	if drift.Empty() {
		return "", errors.New("nothing to commit")
	}
	fixups, err := ownedFixups(ctx, wt, line, drift)
	if err != nil {
		return "", err
	}
	ref := refsOf(ctx, line)
	for _, l := range drift.Left {
		left := unassignedHunk{Hunk: l.Hunk, Reason: l.Reason}
		if l.Why != "" {
			left.Why = &l.Why
		}
		for _, at := range l.Owners {
			c, err := ref(at)
			if err != nil {
				return "", err
			}
			left.Owners = append(left.Owners, c)
		}
		res.Unassigned = append(res.Unassigned, left)
	}
	if len(fixups) == 0 {
		return "", errors.New("no change has an owner on the line: nothing is committed")
	}
	commits := make([]ownedCommit, len(fixups))
	for i, f := range fixups {
		target, err := ref(f.Target)
		if err != nil {
			return "", err
		}
		commits[i] = ownedCommit{Subject: f.Subject, Target: target, Hunks: f.Hunks, Fold: fixupFold{Verdict: f.Fold.Verdict}}
		if f.Fold.Why != "" {
			commits[i].Fold.Why = &f.Fold.Why
		}
	}
	fold = foldHint(ctx, wt, line)
	if opts.DryRun {
		res.Commits = commits
		return fold, nil
	}
	published, err := publishFixups(wt.Path, guard, line, drift, fixups)
	if published != nil {
		for i := range commits {
			commits[i].SHA = &published[i]
		}
		res.Commits, res.Head = commits, &published[len(published)-1]
	}
	return fold, err
}

// refsOf reads the commit at a place in line.
func refsOf(ctx *kit.Context, line wtsync.Line) func(int) (lineCommitRef, error) {
	return func(at int) (lineCommitRef, error) {
		subject, err := git.Run(ctx.Repo.MainRoot, "log", "-1", "--format=%s", line.Commits[at])
		return lineCommitRef{SHA: line.Commits[at], Subject: subject, Layer: line.LayerAt(at)}, err
	}
}

// ownedFixups is the fixups of drift, each with what a fold makes of it:
// folds only where the run would take the fold too.
func ownedFixups(ctx *kit.Context, wt repo.Worktree, line wtsync.Line, drift *wtsync.Drift) ([]wtsync.OwnedFixup, error) {
	// The lock is the caller's to have judged: fixupStart refused a live one.
	run, err := newFoldRun(ctx, nil, wt, line, true)
	if err != nil {
		return nil, err
	}
	return drift.Fixups(wt.Path, func(p wtsync.Prospect) (wtsync.Probe, error) {
		answer, err := wtsync.ProbeFold(wt.Path, run.cfg, p)
		if err != nil {
			return answer, err
		}
		if answer.Ahead {
			if answer.Needs >= 0 {
				needs := p.Line.Commits[answer.Needs]
				subject, err := git.Run(wt.Path, "log", "-1", "--format=%s", needs)
				if err != nil {
					return answer, err
				}
				answer.Why = fmt.Sprintf("%s %q carries its context", git.ShortID(needs, 7), kit.OneLine(subject))
			}
			return answer, nil
		}
		if answer.Verdict != wtsync.ProbeFolds {
			return answer, nil
		}
		why, unrun := run.standing, ""
		if why == "" {
			if why, unrun, err = run.verdict(p); err != nil {
				return answer, err
			}
		}
		if why != "" {
			unrun = "the run would refuse the fold: " + why
		}
		if unrun != "" {
			answer = wtsync.Probe{Verdict: wtsync.ProbeCannotTell, Needs: -1, Why: unrun}
		}
		return answer, nil
	})
}

// publishFixups commits fixups on line's tip and moves its branch to the last,
// with the index set to match. The commits returned are on the branch; an
// error without them says what became of it.
func publishFixups(wtPath string, guard *fixupGuard, line wtsync.Line, drift *wtsync.Drift, fixups []wtsync.OwnedFixup) ([]string, error) {
	shas, err := wtsync.CommitFixups(wtPath, line.Head, fixups)
	if err != nil {
		return nil, nothingCommitted(err.Error())
	}
	entries, err := drift.Entries(wtPath, fixups)
	if err != nil {
		return nil, err
	}
	held, locked, err := wtsync.HoldIndex(wtPath, guard.index.Store)
	if err != nil {
		return nil, err
	}
	if locked != "" {
		return nil, nothingCommitted(locked)
	}
	defer held.Release()
	if err := notMidOperation(wtPath); err != nil {
		return nil, err
	}
	if why, err := wtsync.StaleFixups(wtPath, held, line.Branch, line.Head, entries); err != nil {
		return nil, err
	} else if why != "" {
		return nil, nothingCommitted(why)
	}
	// From here a signal waits: what follows is two writes that belong
	// together.
	guard.holdOff()
	committed, err := wtsync.PublishFixups(wtPath, held, line.Branch, line.Head, shas[len(shas)-1], entries)
	if !committed {
		return nil, err
	}
	return shas, err
}

func printByOwner(w io.Writer, res fixupResult, fold string) {
	for _, c := range res.Commits {
		if c.SHA != nil {
			fmt.Fprintf(w, "committed %s %s\n", git.ShortID(*c.SHA, 7), kit.OneLine(c.Subject))
		} else {
			fmt.Fprintf(w, "would commit %s\n", kit.OneLine(c.Subject))
		}
		fmt.Fprintf(w, "  a fixup of %s\n", refLine(c.Target))
		for _, h := range c.Hunks {
			fmt.Fprintf(w, "  %s\n", hunkName(h))
		}
		if c.Fold.Verdict == wtsync.ProbeFolds {
			fmt.Fprintf(w, "  folds\n")
		} else {
			fmt.Fprintf(w, "  cannot tell whether it folds: %s\n", kit.OneLine(*c.Fold.Why))
		}
	}
	if len(res.Unassigned) > 0 {
		fmt.Fprintf(w, "left in the worktree:\n")
	}
	for _, u := range res.Unassigned {
		fmt.Fprintf(w, "  %s  %s", hunkName(u.Hunk), u.Reason)
		if u.Why != nil {
			fmt.Fprintf(w, ": %s", kit.OneLine(*u.Why))
		}
		fmt.Fprintln(w)
		for _, o := range u.Owners {
			fmt.Fprintf(w, "    owned by %s\n", refLine(o))
		}
	}
	if fold != "" && res.Head != nil {
		first := ""
		if len(res.Unassigned) > 0 {
			first = "commit or set aside what is left, then "
		}
		fmt.Fprintf(w, "nothing is folded yet: %s%s\n", first, fold)
	}
}

// hunkName is a change as path:lines of the worktree's version, of the tip's
// for one that only takes lines out.
func hunkName(h wtsync.Hunk) string {
	switch {
	case h.New != nil:
		return kit.OneLine(h.Path) + ":" + h.New.String()
	case h.Old != nil:
		return kit.OneLine(h.Path) + " (removes " + h.Old.String() + ")"
	}
	return kit.OneLine(h.Path)
}
