package commands

import (
	"io"
	"time"

	"github.com/anlindstrom/wt/internal/commands/kit"
	"github.com/anlindstrom/wt/internal/github"
	"github.com/anlindstrom/wt/internal/jsonout"
	"github.com/anlindstrom/wt/internal/naming"
	"github.com/anlindstrom/wt/schema"
)

// ListDocument is `wt list --json`.
type ListDocument struct {
	Schema        int                        `json:"schema"`
	SchemaVersion string                     `json:"schemaVersion"`
	Command       string                     `json:"command"`
	Repo          *string                    `json:"repo"`
	Worktrees     jsonout.List[ListWorktree] `json:"worktrees"`
	// PullRequestsError is why GitHub could not answer; the worktrees are
	// listed regardless.
	PullRequestsError *string `json:"pullRequestsError"`
	// ChecksError is why GitHub showed the pull requests but not their checks.
	ChecksError *string `json:"checksError"`
	Error       *string `json:"error"`
}

// ListWorktree is one worktree in `wt list --json`.
type ListWorktree struct {
	Work       *string  `json:"work"`
	Type       *string  `json:"type"`
	Branch     *string  `json:"branch"`
	Head       *string  `json:"head"`
	Subject    *string  `json:"subject"`
	AuthoredAt *string  `json:"authoredAt"`
	Checkout   checkout `json:"checkout"`
	Path       string   `json:"path"`
	IsMain     bool     `json:"isMain"`
	Layout     string   `json:"layout"`
	// Threads are the T3 Code threads that ran wt setup there, open or not.
	Threads     jsonout.List[string] `json:"t3Threads"`
	PullRequest *ListPullRequest     `json:"pullRequest"`
}

// ListPullRequest is the pull request on a worktree's branch, as the PR column
// shows it.
type ListPullRequest struct {
	Number     int     `json:"number"`
	State      string  `json:"state"`
	Draft      bool    `json:"draft"`
	Base       *string `json:"base"`
	URL        *string `json:"url"`
	Checks     *string `json:"checks"`
	MergedInto *string `json:"mergedInto"`
}

// ListJSON writes `wt list --json` for the repository ctx opened. openErr is
// why it did not open, and a nil ctx with none means there is no repository.
// It returns the error the object carries, so the exit status says it.
func ListJSON(ctx *kit.Context, openErr error, opts ListOptions, w io.Writer) error {
	doc := ListDocument{Schema: schema.MajorOf("list"), SchemaVersion: schema.VersionOf("list"), Command: "list"}
	err := openErr
	switch {
	case err == nil && ctx == nil:
		err = kit.ErrNotInRepo
	case err == nil:
		err = fillList(ctx, opts, &doc)
	}
	if err != nil {
		doc.Error = jsonout.Strp(kit.OneLine(err.Error()))
	}
	if werr := jsonout.WriteJSON(w, doc); werr != nil {
		return werr
	}
	return err
}

func fillList(ctx *kit.Context, opts ListOptions, doc *ListDocument) error {
	doc.Repo = jsonout.Strp(ctx.Repo.MainRoot)
	names, commits, err := listedWorktrees(ctx, opts.SortByChange)
	if err != nil {
		return err
	}
	var prs map[string]github.PR
	if !opts.NoPR {
		a := linkedPRs(ctx, names, opts.Refresh, "")
		prs = a.ByBranch
		if a.Err != nil {
			doc.PullRequestsError = jsonout.Strp(kit.OneLine(a.Err.Error()))
		}
		if a.ChecksRefused != nil {
			doc.ChecksError = jsonout.Strp(kit.OneLine(a.ChecksRefused.Error()))
		}
	}
	paths := make([]string, len(names))
	for i, n := range names {
		paths[i] = n.Path
	}
	checkouts := readCheckouts(paths)
	sch, trunks := ctx.Scheme(), kit.Trunks(ctx)
	for i, n := range names {
		// The main checkout has no record, and a list decides nothing by one.
		threads, _ := kit.RecordedThreads(n.Path)
		row := ListWorktree{
			Work:       jsonout.Strp(shownWork(ctx, n)),
			Type:       jsonout.Strp(n.Type),
			Branch:     jsonout.Strp(n.Branch),
			Head:       jsonout.Strp(n.Head),
			Subject:    jsonout.Strp(commits[n.Head].Subject),
			AuthoredAt: rfc3339OrNull(commits[n.Head].Authored),
			Checkout:   checkouts[i],
			Path:       n.Path,
			IsMain:     n.IsMain,
			Layout:     "main",
			Threads:    threads,
		}
		if !n.IsMain {
			row.Layout = layoutWord(layoutOf(sch, n))
		}
		if pr, ok := prs[n.Branch]; ok && !n.IsMain {
			row.PullRequest = listPullRequest(pr, trunks)
		}
		doc.Worktrees = append(doc.Worktrees, row)
	}
	return nil
}

// rfc3339OrNull is t in RFC 3339, UTC, and null for the zero time.
func rfc3339OrNull(t time.Time) *string {
	if t.IsZero() {
		return nil
	}
	return jsonout.Strp(t.UTC().Format(time.RFC3339))
}

// shownWork is the name to show a worktree by: its work name, else the
// branch it is on, else nothing for a detached one whose path names no work.
func shownWork(ctx *kit.Context, n kit.WorkName) string {
	if n.Work != "" {
		return n.Work
	}
	if n.Branch == "" {
		return ""
	}
	return kit.BranchWorkName(ctx, n.Branch)
}

// layoutWord is a layout as --json names it: wt for wt's own, the tool's name
// for a tool's.
func layoutWord(l naming.Layout) string {
	if l == naming.Canonical {
		return "wt"
	}
	return l.String()
}

func listPullRequest(pr github.PR, trunks []string) *ListPullRequest {
	return &ListPullRequest{
		Number:     pr.Number,
		State:      pr.State,
		Draft:      pr.IsDraft,
		Base:       jsonout.Strp(pr.BaseRefName),
		URL:        jsonout.Strp(pr.URL),
		Checks:     jsonout.Strp(pr.ChecksLabel()),
		MergedInto: jsonout.Strp(kit.MergedInto(pr, trunks)),
	}
}
