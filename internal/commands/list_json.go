package commands

import (
	"io"
	"slices"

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
	Work        *string          `json:"work"`
	Type        *string          `json:"type"`
	Branch      *string          `json:"branch"`
	Head        *string          `json:"head"`
	Subject     *string          `json:"subject"`
	Path        string           `json:"path"`
	IsMain      bool             `json:"isMain"`
	Layout      string           `json:"layout"`
	PullRequest *ListPullRequest `json:"pullRequest"`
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
	names, err := kit.WorkNames(ctx)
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
	var heads []string
	for _, n := range names {
		if n.Head != "" && !slices.Contains(heads, n.Head) {
			heads = append(heads, n.Head)
		}
	}
	// A commit git cannot read leaves every subject null; the rest stands.
	subjects, _ := ctx.Repo.Subjects(heads)
	sch, trunks := ctx.Scheme(), kit.Trunks(ctx)
	for _, n := range names {
		row := ListWorktree{
			Work:    jsonout.Strp(shownWork(ctx, n)),
			Type:    jsonout.Strp(n.Type),
			Branch:  jsonout.Strp(n.Branch),
			Head:    jsonout.Strp(n.Head),
			Subject: jsonout.Strp(subjects[n.Head]),
			Path:    n.Path,
			IsMain:  n.IsMain,
			Layout:  "main",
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
