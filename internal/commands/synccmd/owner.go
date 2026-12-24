package synccmd

import (
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"time"

	"github.com/anlindstrom/wt/internal/commands/kit"
	"github.com/anlindstrom/wt/internal/commands/syncrun"
	"github.com/anlindstrom/wt/internal/git"
	"github.com/anlindstrom/wt/internal/jsonout"
	"github.com/anlindstrom/wt/internal/repo"
	"github.com/anlindstrom/wt/internal/wtsync"
	"github.com/anlindstrom/wt/schema"
)

// OwnerOptions is wt sync owner: the lines of a file, and the commit a change
// to them would fold into.
type OwnerOptions struct {
	// Work names the worktree whose line is read; "" is the one the caller
	// stands in.
	Work string
	// Lines is the file, relative to the caller's directory (to the worktree's
	// root with Work), and the lines of it; From 0 is the whole file.
	Lines wtsync.LineRange
	// Into is a commit of the line to ask about, "" for none.
	Into string
	// Probes replaces the probes of the needs a fold's steps declare, in a
	// test.
	Probes map[string]func() error
	// JSON prints one object on stdout, for an answer or a refusal, in place
	// of the lines for a person.
	JSON bool
}

// lineCommitRef is a commit of the line and the layer it is in.
type lineCommitRef struct {
	SHA     string `json:"sha"`
	Subject string `json:"subject"`
	Layer   string `json:"layer"`
}

// ownerResult is wt sync owner --json.
type ownerResult struct {
	Schema        int              `json:"schema"`
	SchemaVersion string           `json:"schemaVersion"`
	Command       string           `json:"command"`
	Work          *string          `json:"work"`
	Branch        *string          `json:"branch"`
	Tip           *string          `json:"tip"`
	Path          *string          `json:"path"`
	Lines         *wtsync.LineSpan `json:"lines"`
	Edited        bool             `json:"edited"`
	// Owners is newest first.
	Owners  jsonout.List[ownedLines]      `json:"owners"`
	Unowned jsonout.List[wtsync.LineSpan] `json:"unowned"`
	Into    *ownerInto                    `json:"into"`
	Refusal *string                       `json:"refusal"`
}

type ownedLines struct {
	lineCommitRef
	// FoldsInto is, for an owner that is itself a fixup, the commit the fold
	// makes it part of.
	FoldsInto *lineCommitRef                `json:"foldsInto"`
	Lines     jsonout.List[wtsync.LineSpan] `json:"lines"`
}

type ownerInto struct {
	lineCommitRef
	Verdict wtsync.ProbeVerdict `json:"verdict"`
	Needs   *lineCommitRef      `json:"needs"`
	Why     *string             `json:"why"`
}

// SyncOwner is wt sync owner: it says which commits of a worktree's line own
// some lines of a file as the line's tip has it, and with opts.Into whether a
// change to those lines folds into that commit. Nothing but objects in the
// store is written.
func SyncOwner(ctx *kit.Context, opts OwnerOptions, w io.Writer) error {
	res := newOwnerResult(opts)
	if err := readOwner(ctx, opts, &res); err != nil {
		return refuseOwner(w, opts, res, err)
	}
	if opts.JSON {
		return jsonout.WriteJSON(w, res)
	}
	printOwner(w, res)
	return nil
}

// RefuseOwner reports err, which kept wt sync owner from running at all, as
// SyncOwner reports a refusal.
func RefuseOwner(w io.Writer, opts OwnerOptions, err error) error {
	return refuseOwner(w, opts, newOwnerResult(opts), err)
}

func newOwnerResult(opts OwnerOptions) ownerResult {
	res := ownerResult{Schema: schema.MajorOf("sync-owner"), SchemaVersion: schema.VersionOf("sync-owner"), Command: "sync owner"}
	if opts.Work != "" {
		res.Work = &opts.Work
	}
	return res
}

func refuseOwner(w io.Writer, opts OwnerOptions, res ownerResult, refusal error) error {
	if opts.JSON {
		why := refusal.Error()
		res.Refusal = &why
		if err := jsonout.WriteJSON(w, res); err != nil {
			return errors.Join(refusal, err)
		}
	}
	return refusal
}

// readOwner records in res what it learns on the way; an error is why there
// is no answer.
func readOwner(ctx *kit.Context, opts OwnerOptions, res *ownerResult) error {
	var wt repo.Worktree
	var err error
	if opts.Work != "" {
		wt, err = kit.LocateBranch(ctx, opts.Work)
	} else {
		wt, err = standingWorktree(ctx)
	}
	if err != nil {
		return err
	}
	line, err := heldLine(ctx, wt)
	if err != nil {
		return err
	}
	res.Branch, res.Tip = &line.Branch, &line.Head
	from := ctx.Cwd
	if opts.Work != "" {
		from = wt.Path
	}
	path, err := pathInWorktree(wt.Path, from, opts.Lines.Path)
	if err != nil {
		return err
	}
	res.Path = &path
	content, _, why, err := wtsync.LinesOf(wt.Path, line.Head, path)
	if err != nil {
		return err
	}
	if why != "" {
		return errors.New(why)
	}
	span := wtsync.LineSpan{From: opts.Lines.From, To: opts.Lines.To}
	if span.From == 0 {
		span = wtsync.LineSpan{From: 1, To: len(content)}
	}
	if span.To > len(content) {
		return fmt.Errorf("%s has %d lines at the line's tip: %s is not within them", path, len(content), span)
	}
	res.Lines = &span
	var into int
	if opts.Into != "" {
		if into, err = onLine(wt.Path, line, opts.Into); err != nil {
			return fmt.Errorf("--into %w", err)
		}
	}
	main := ctx.Repo.MainRoot
	ref := func(i int) (lineCommitRef, error) {
		subject, err := git.Run(main, "log", "-1", "--format=%s", line.Commits[i])
		return lineCommitRef{SHA: line.Commits[i], Subject: subject, Layer: line.LayerAt(i)}, err
	}
	if res.Edited, err = wtsync.Edited(wt.Path, path, span); err != nil {
		return err
	}
	owners, unowned, err := wtsync.Owners(wt.Path, line, path, span)
	if err != nil {
		return err
	}
	pairs, err := wtsync.FoldPairs(wt.Path, line.Commits)
	if err != nil {
		return err
	}
	targetOf := map[int]int{}
	for _, p := range pairs {
		targetOf[p.FixupAt] = p.TargetAt
	}
	for _, o := range owners {
		c, err := ref(o.At)
		if err != nil {
			return err
		}
		owned := ownedLines{lineCommitRef: c, Lines: o.Lines}
		if t, fold := targetOf[o.At]; fold {
			for next, more := targetOf[t]; more; next, more = targetOf[t] {
				t = next
			}
			target, err := ref(t)
			if err != nil {
				return err
			}
			owned.FoldsInto = &target
		}
		res.Owners = append(res.Owners, owned)
	}
	res.Unowned = unowned
	if opts.Into == "" {
		return nil
	}
	c, err := ref(into)
	if err != nil {
		return err
	}
	probe, err := probeInto(ctx, opts, wt, line, into, path, span)
	if err != nil {
		return err
	}
	res.Into = &ownerInto{lineCommitRef: c, Verdict: probe.Verdict}
	if probe.Why != "" {
		res.Into.Why = &probe.Why
	}
	if probe.Needs >= 0 {
		needs, err := ref(probe.Needs)
		if err != nil {
			return err
		}
		res.Into.Needs = &needs
	}
	return nil
}

// probeInto is whether a change to span of path folds into line.Commits[into]:
// refused first for what the look and the run refuse of the fold, on the line
// as it is and then with the change on top.
func probeInto(ctx *kit.Context, opts OwnerOptions, wt repo.Worktree, line wtsync.Line, into int, path string, span wtsync.LineSpan) (wtsync.Probe, error) {
	none := wtsync.Probe{Needs: -1}
	refused := func(why string) (wtsync.Probe, error) {
		return wtsync.Probe{Verdict: wtsync.ProbeRefused, Needs: -1, Why: why}, nil
	}
	run, err := newFoldRun(ctx, opts.Probes, wt, line, false)
	if err != nil {
		return none, err
	}
	if run.standing != "" {
		return refused(run.standing)
	}
	prospect, answer, err := wtsync.Propose(wt.Path, line, into, path, span)
	if err != nil || answer != nil {
		if answer != nil {
			return *answer, nil
		}
		return none, err
	}
	why, unrun, err := run.verdict(prospect)
	if err != nil {
		return none, err
	} else if why != "" {
		return refused(why)
	}
	probe, err := wtsync.ProbeFold(wt.Path, run.cfg, prospect)
	if err == nil && unrun != "" && probe.Verdict == wtsync.ProbeFolds {
		probe = wtsync.Probe{Verdict: wtsync.ProbeCannotTell, Needs: -1, Why: unrun}
	}
	return probe, err
}

// foldRun is what the look and the run make of a fold of one worktree's line.
type foldRun struct {
	main, path, work string
	cfg              *wtsync.Config
	probes           map[string]func() error
	// standing is why a run refuses the fold of the line as it is, "" when it
	// does not.
	standing string
}

// newFoldRun reads what a fold of wt's line is refused for before any change
// is put on it. locked is that the caller has judged the run's lock itself.
func newFoldRun(ctx *kit.Context, probes map[string]func() error, wt repo.Worktree, line wtsync.Line, locked bool) (foldRun, error) {
	run := foldRun{main: ctx.Repo.MainRoot, path: wt.Path, work: kit.WorktreeName(ctx, wt.Branch, wt.Path), probes: probes}
	refused := func(why string) (foldRun, error) {
		run.standing = why
		return run, nil
	}
	onto, trunkSHA, cfg, err := SyncDeclaration(ctx)
	run.cfg = cfg
	switch {
	case wt.IsMain:
		return refused(kit.ErrMainCheckout.Error())
	case err != nil:
		return refused(err.Error())
	case cfg == nil:
		return refused(fmt.Sprintf("%s declares no %s: wt sync rebase rebases nothing here", onto.Short(), wtsync.ConfigFile))
	}
	listed, err := syncrun.VerbOptions{}.SessionsNow(ctx, syncrun.RebasedNothing)
	if err != nil {
		return refused(err.Error())
	}
	work := run.work
	if !locked {
		gitDir, err := wtsync.GitDir(wt.Path)
		if err != nil {
			return run, err
		}
		var held *wtsync.LockHeld
		if err := wtsync.Held(gitDir, time.Now()); errors.As(err, &held) {
			return refused(work + ": locked: " + held.Error())
		} else if err != nil {
			return run, err
		}
	}
	if len(line.Layers) == 0 {
		if why, err := layerlessRefusal(wt.Path, cfg, work, line, nil, false); err != nil {
			return run, err
		} else if why != "" {
			return refused(why)
		}
	}
	if moves, err := wtsync.HasMoves(run.main, line.Commits); err != nil {
		return run, err
	} else if moves {
		return refused(wtsync.MoveRunRefusal(false, wtsync.EachAll))
	}
	own := wtsync.ReadOwnOrUnknown(run.main, ctx.Config.MainBranch)
	a := wtsync.AssessTo(run.main, wtsync.Target{Onto: trunkSHA, InPlace: true}, cfg, wt, listed, syncrun.OwnStateOf(own, wt.Branch))
	// The change asked about is yet to be committed: that the worktree holds
	// uncommitted changes now is no refusal of it.
	a.Dirty = false
	return refused(stackRefusal(cfg, syncrun.StackOf(line, true, nil, wt.Path), a))
}

// verdict is what keeps a fold of p's line, the one read with a change on top
// of it, from being promised: refused is why a run refuses it, and unrun the
// checks the run stops for, which may stop it and are not run here. "" for
// neither.
func (r foldRun) verdict(p wtsync.Prospect) (refused, unrun string, err error) {
	stack := syncrun.StackOf(p.Line, true, nil, r.path)
	fl, err := foldLookOf(r.main, r.cfg, lookedStack{stack: stack, line: p.Line, work: r.work}, nil, false)
	if err != nil {
		return "", "", err
	}
	if fl.Refusal != nil {
		return *fl.Refusal, "", nil
	}
	due, _, _, err := foldDue(r.main, r.path, r.cfg, stack, nil, fl)
	if err != nil {
		return "", "", err
	}
	if len(due.Checks) > 0 && len(due.CheckCommits) > 0 {
		c := due.CheckCommits[0]
		unrun = fmt.Sprintf("checks due at %s %q were not run", git.ShortID(c.SHA, 7), kit.OneLine(c.Subject))
	}
	return needRefusal(syncrun.StepOptions{Probes: r.probes}.Prober(), due), unrun, nil
}

// standingWorktree is the worktree the caller stands in, the main checkout
// included.
func standingWorktree(ctx *kit.Context) (repo.Worktree, error) {
	names, err := kit.WorkNames(ctx)
	if err != nil {
		return repo.Worktree{}, err
	}
	wt, _, err := kit.StandingWorktree(ctx, names)
	return wt, err
}

// heldLine reads the line of the branch wt has checked out, as a --stack run
// reads it, against trunk as last fetched, or local trunk without an origin.
func heldLine(ctx *kit.Context, wt repo.Worktree) (wtsync.Line, error) {
	if _, on := repo.OnBranch(wt.Path, wt.Branch); wt.Branch == "" || !on {
		return wtsync.Line{}, fmt.Errorf("%s has no branch checked out, so there is no line to read", wt.Path)
	}
	trunk, err := trunkHere(ctx)
	if err != nil {
		return wtsync.Line{}, err
	}
	return syncrun.ReadLine(ctx, wt.Branch, trunk, nil)
}

// trunkHere is the commit of trunk as last fetched, or of local trunk where
// there is no origin.
func trunkHere(ctx *kit.Context) (string, error) {
	for _, ref := range []repo.Ref{repo.OriginRef(ctx.Config.MainBranch), repo.BranchRef(ctx.Config.MainBranch)} {
		if id, ok, err := ctx.Repo.ResolveRef(string(ref)); ok || err != nil {
			return id, err
		}
	}
	return "", fmt.Errorf("trunk is not here: there is no origin/%s and no branch %s", ctx.Config.MainBranch, ctx.Config.MainBranch)
}

// onLine is the place in line of the commit rev names, as git reads it in the
// line's worktree.
func onLine(wtPath string, line wtsync.Line, rev string) (int, error) {
	sha, ok := commitNamed(wtPath, rev)
	if !ok {
		return 0, fmt.Errorf("%s is not a commit here, or names more than one", rev)
	}
	for i, c := range line.Commits {
		if c == sha {
			return i, nil
		}
	}
	return 0, fmt.Errorf("%s (%s) is not a commit of the line of %s, from its base %s to its tip",
		rev, git.ShortID(sha, 7), line.Branch, git.ShortID(line.Base, 7))
}

// commitNamed is the commit rev names, as git reads it in dir.
func commitNamed(dir, rev string) (string, bool) {
	// Resolved, then peeled: a suffix on rev itself would become part of a
	// :/<text> search.
	sha, err := git.Run(dir, "rev-parse", "--verify", "--quiet", "--end-of-options", rev)
	if err == nil && sha != "" {
		sha, err = git.Run(dir, "rev-parse", "--verify", "--quiet", sha+"^{commit}")
	}
	return sha, err == nil && sha != ""
}

// pathInWorktree is p, relative to the directory from unless absolute, as a
// path of the worktree at root. Only the way to the worktree is resolved: what
// p says inside it is taken as written, the name a commit has it under, not
// where a symlink in the checkout leads.
func pathInWorktree(root, from, p string) (string, error) {
	resolved := func(path string) string {
		if r, err := filepath.EvalSymlinks(path); err == nil {
			return r
		}
		return path
	}
	top := resolved(root)
	rel := ""
	if filepath.IsAbs(p) {
		clean := filepath.Clean(p)
		// The highest directory of p that is the worktree, however it is
		// spelled.
		for dir := filepath.Dir(clean); dir != filepath.Dir(dir); dir = filepath.Dir(dir) {
			if resolved(dir) == top {
				rel, _ = filepath.Rel(dir, clean)
			}
		}
	} else if base, err := filepath.Rel(top, resolved(from)); err == nil {
		rel = filepath.Join(base, p)
	}
	if rel == "" || rel == "." || !filepath.IsLocal(rel) {
		return "", fmt.Errorf("%s is not a file inside the worktree %s", p, root)
	}
	return filepath.ToSlash(rel), nil
}

func refLine(c lineCommitRef) string {
	return fmt.Sprintf("%s %s  (layer %s)", git.ShortID(c.SHA, 7), kit.OneLine(c.Subject), c.Layer)
}

func spanList(spans []wtsync.LineSpan) string {
	s := make([]string, len(spans))
	for i, span := range spans {
		s[i] = span.String()
	}
	return strings.Join(s, ", ")
}

func printOwner(w io.Writer, res ownerResult) {
	fmt.Fprintf(w, "%s:%s on %s at %s\n", kit.OneLine(*res.Path), res.Lines, *res.Branch, git.ShortID(*res.Tip, 7))
	for _, o := range res.Owners {
		fmt.Fprintf(w, "  %s  owns lines %s\n", refLine(o.lineCommitRef), spanList(o.Lines))
		if o.FoldsInto != nil {
			fmt.Fprintf(w, "    a fold makes it part of %s\n", refLine(*o.FoldsInto))
		}
	}
	if len(res.Unowned) > 0 {
		fmt.Fprintf(w, "  no commit on the line owns lines %s: its base already has them\n", spanList(res.Unowned))
	}
	if res.Edited {
		fmt.Fprintf(w, "  uncommitted changes are in or beside these lines: this answers for the committed ones\n")
	}
	if in := res.Into; in != nil {
		fmt.Fprintf(w, "  into %s: ", refLine(in.lineCommitRef))
		switch in.Verdict {
		case wtsync.ProbeFolds:
			fmt.Fprintf(w, "folds\n")
		case wtsync.ProbeDoesNotFold:
			fmt.Fprintf(w, "does not fold: %s carries its context\n", refLine(*in.Needs))
		case wtsync.ProbeRefused:
			fmt.Fprintf(w, "refused: %s\n", kit.OneLine(*in.Why))
		default:
			fmt.Fprintf(w, "cannot tell: %s\n", kit.OneLine(*in.Why))
		}
	}
}
