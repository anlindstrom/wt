package synccmd

import (
	"errors"
	"fmt"
	"io"
	"slices"
	"time"

	"github.com/anlindstrom/wt/internal/commands/kit"
	"github.com/anlindstrom/wt/internal/commands/syncrun"
	"github.com/anlindstrom/wt/internal/git"
	"github.com/anlindstrom/wt/internal/jsonout"
	"github.com/anlindstrom/wt/internal/repo"
	"github.com/anlindstrom/wt/internal/wtsync"
	"github.com/anlindstrom/wt/schema"
)

// OrderOptions is wt sync order: the commit that moves and the one it moves
// next to, each by full id or whole subject, and on which side of it.
type OrderOptions struct {
	Moved, Anchor string
	// Place is wtsync.PlaceBefore or wtsync.PlaceAfter.
	Place string
	// JSON prints one object on stdout, for a commit written or refused, in
	// place of the lines for a person.
	JSON bool
}

// orderResult is wt sync order --json.
type orderResult struct {
	Schema        int    `json:"schema"`
	SchemaVersion string `json:"schemaVersion"`
	Command       string `json:"command"`
	Work          string `json:"work"`
	// Branch is the worktree's branch, null when it was not found.
	Branch *string `json:"branch"`
	// Commit is the order! commit written; null when none was.
	Commit *moveWritten `json:"commit"`
	// Moved and Anchor are the commits named on the line; null for one that
	// was not found.
	Moved   *moveEnd `json:"moved"`
	Anchor  *moveEnd `json:"anchor"`
	Place   string   `json:"place"`
	Refusal *string  `json:"refusal"`
}

// SyncOrder is wt sync order: it writes the order! commit that moves a whole
// commit of work's line, at its top, and nothing else. The line is checked
// with it as a fold would take it before the branch moves; one the fold would
// refuse is not written.
func SyncOrder(ctx *kit.Context, work string, opts OrderOptions, w io.Writer) error {
	res := newOrderResult(work, opts)
	r, err := writeOrder(ctx, work, opts, &res)
	if err != nil {
		return refuseOrder(w, opts, res, err)
	}
	if opts.JSON {
		return jsonout.WriteJSON(w, res)
	}
	fmt.Fprintf(w, "✓ order! commit %s on %s: %s\n", git.ShortID(r.Commit, 7), *res.Branch, reorderLine(r))
	fmt.Fprintf(w, "  nothing moves until the fold; next: wt sync %s --stack --autosquash\n", work)
	return nil
}

// reorderLine is what a person is told about one move.
func reorderLine(r wtsync.Reorder) string {
	arrow, layer := "↑", r.Layer
	if r.Place == wtsync.PlaceBefore {
		arrow = "↓"
	}
	if r.FromLayer != r.Layer {
		layer = "joins " + r.Layer + ", from " + r.FromLayer
	}
	return fmt.Sprintf("%s %s  %s %s %s %s  (%s)", git.ShortID(r.Moved, 7), kit.OneLine(r.MovedSubject),
		arrow, r.Place, git.ShortID(r.Anchor, 7), kit.OneLine(r.AnchorSubject), layer)
}

// RefuseOrder reports err, which kept wt sync order from running at all, as
// SyncOrder reports a refusal.
func RefuseOrder(w io.Writer, work string, opts OrderOptions, err error) error {
	return refuseOrder(w, opts, newOrderResult(work, opts), err)
}

func newOrderResult(work string, opts OrderOptions) orderResult {
	return orderResult{Schema: schema.MajorOf("sync-order"), SchemaVersion: schema.VersionOf("sync-order"), Command: "sync order", Work: work, Place: opts.Place}
}

func refuseOrder(w io.Writer, opts OrderOptions, res orderResult, refusal error) error {
	if opts.JSON {
		why := refusal.Error()
		res.Refusal = &why
		if err := jsonout.WriteJSON(w, res); err != nil {
			return errors.Join(refusal, err)
		}
	}
	return refusal
}

// writeOrder writes the commit and records in res what it learns on the way.
// An error means no commit was written.
func writeOrder(ctx *kit.Context, work string, opts OrderOptions, res *orderResult) (wtsync.Reorder, error) {
	var none wtsync.Reorder
	wt, err := kit.LocateBranch(ctx, work)
	if err != nil {
		return none, err
	}
	res.Branch = &wt.Branch
	main := ctx.Repo.MainRoot
	gitDir, err := wtsync.GitDir(wt.Path)
	if err != nil {
		return none, err
	}
	lock, err := wtsync.Acquire(gitDir, time.Now())
	if err != nil {
		return none, fmt.Errorf("%s: locked: %w; nothing is written", work, err)
	}
	defer func() { _ = lock.Release() }()
	// Read under the lock: a switch or a rebase may have started since.
	if _, on := repo.OnBranch(wt.Path, wt.Branch); !on {
		return none, fmt.Errorf("%s is not on %s: nothing is written", work, wt.Branch)
	}
	if busy, err := wtsync.RebaseInProgress(wt.Path); err != nil {
		return none, err
	} else if busy {
		return none, fmt.Errorf("%s is in the middle of a rebase: finish it (wt sync resume %s) or put it back (wt sync undo %s) first; nothing is written", work, work, work)
	}
	onto, trunkSHA, cfg, err := SyncDeclaration(ctx)
	if err != nil {
		return none, err
	}
	if cfg == nil {
		return none, fmt.Errorf("%s declares no %s: wt sync rebase rebases nothing here; nothing is written", onto.Short(), wtsync.ConfigFile)
	}
	line, err := wtsync.ReadLine(main, wt.Branch, trunkSHA, nil, backupPatterns(ctx))
	if err != nil {
		return none, err
	}
	var ids, subjects [2]string
	var unnamed string
	for i, end := range []struct {
		what, name string
		into       **moveEnd
	}{{"the commit to move", opts.Moved, &res.Moved}, {"--" + opts.Place, opts.Anchor, &res.Anchor}} {
		sha, subject, why, err := wtsync.OrderName(main, line.Commits, end.name)
		if err != nil {
			return none, err
		}
		if why != "" {
			if unnamed == "" {
				unnamed = end.what + " " + why
			}
			continue
		}
		ids[i], subjects[i], *end.into = sha, subject, &moveEnd{SHA: sha, Subject: subject}
	}
	if unnamed != "" {
		return none, fmt.Errorf("%s; nothing is written", unnamed)
	}

	msg := wtsync.OrderMessage(ids[0], subjects[0], opts.Place, ids[1])
	commit, err := wtsync.NewOrderCommit(main, line.Head, msg)
	if err != nil {
		return none, err
	}
	// Read as the run will find it: with the new commit on top, a branch at
	// the old tip is a layer.
	with, err := wtsync.ReadLineAt(main, wt.Branch, commit, trunkSHA, nil, backupPatterns(ctx))
	if err == nil {
		with, err = syncrun.SkipStrays(ctx, with)
	}
	if err != nil {
		return none, err
	}
	// The rule the run will apply, which depends on whether the line it will
	// read has a layer.
	var refusal string
	if len(with.Layers) > 0 {
		refusal = cfg.StackFoldRefusal()
	} else {
		var found wtsync.Markers
		if refusal, found, err = layerlessMarked(wt.Path, cfg, work, with, nil, true); err != nil {
			return none, err
		}
		// The mix may come of this marker beside a move! already there: then
		// the way out is the move's, not dropping an order! never written.
		var had wtsync.Markers
		if refusal != "" && found.Move && found.Order {
			if had, err = wtsync.LineMarkers(wt.Path, line.Commits); err != nil {
				return none, err
			}
		}
		if had.Move && !had.Order {
			refusal = "a move! commit is on the line of " + work + ", and an order! commit is not folded beside it: " +
				"fold the move first (it needs a layer: mark one with a branch on the line), or drop it"
		}
	}
	if refusal != "" {
		return none, fmt.Errorf("%s; nothing is written", refusal)
	}
	sides, err := readSides(ctx, with, trunkSHA, nil)
	if err != nil {
		return none, err
	}
	o, why, err := wtsync.PlanReorder(main, with, wtsync.ReorderContext{Sides: sides})
	if err != nil {
		return none, err
	}
	if why != "" {
		return none, fmt.Errorf("%s; nothing is written", why)
	}
	i := -1
	if o != nil {
		i = slices.IndexFunc(o.Moves, func(r wtsync.Reorder) bool { return r.Commit == commit })
	}
	if i < 0 {
		return none, errors.New("the order! commit written is not among the line's reorders; nothing is written")
	}
	if err := wtsync.KeepOrderCommit(main, wt.Branch, commit, line.Head); err != nil {
		return none, fmt.Errorf("%w; nothing is written", err)
	}
	res.Commit = &moveWritten{SHA: commit, Message: msg}
	return o.Moves[i], nil
}
