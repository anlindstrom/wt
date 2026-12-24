// Package commands implements wt list and wt status, and holds the tests
// that cross the command packages.
package commands

import (
	"fmt"
	"io"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/anlindstrom/wt/internal/agents"
	"github.com/anlindstrom/wt/internal/commands/kit"
	"github.com/anlindstrom/wt/internal/commands/session"
	"github.com/anlindstrom/wt/internal/commands/synccmd"
	"github.com/anlindstrom/wt/internal/commands/syncrun"
	"github.com/anlindstrom/wt/internal/devports"
	"github.com/anlindstrom/wt/internal/naming"
	"github.com/anlindstrom/wt/internal/repo"
	"github.com/anlindstrom/wt/internal/wtsync"
)

// ListOptions tunes List.
type ListOptions struct {
	// NoPR leaves the pull requests out. The column costs one gh call on the
	// first listing — around 0.6s, against about 0.3s for the rest of a
	// listing of twenty worktrees, their git statuses included — and nothing
	// on the listings the cache answers.
	NoPR bool
	// Refresh asks GitHub even when the cached answer is still young.
	Refresh bool
	// NoSessions leaves the Claude sessions out. The column costs one
	// claude agents --json, around a quarter of a second, on every listing.
	NoSessions bool
	// Sessions is a read several listings share, whose caller prints its
	// Note once. Nil reads them here, and the note goes under this table.
	Sessions *session.ClaudeSessions
	// Wide prints the table as it is printed when piped, whatever the
	// terminal's width: the SESSION column in it, and nothing cut to fit.
	Wide bool
	// Routes is the live devports routes a listing shares with others, as
	// Sessions is; nil reads them here.
	Routes *devports.Snapshot
	// SortByChange orders the worktrees by when their HEAD commit was
	// written, newest first, under the main checkout.
	SortByChange bool
	// Now is the time the CHANGED column counts from; zero is the listing's.
	Now time.Time
}

// List prints every worktree of the repository, in whatever layout it is in.
// Anything not at the canonical path is marked, and the two marks mean
// different things: "s" is Superset's layout, "t" T3 Code's and "o" Orca's,
// which are deliberate and must be left alone, while "!" is a layout nothing
// owns and `wt migrate` can move.
// The PR and SESSION columns are printed only when a worktree has one, and
// on a terminal the SESSION column only when every row still fits its width:
// a listing never wraps a row for the column's sake.
func List(ctx *kit.Context, opts ListOptions, w io.Writer, width int) error {
	names, commits, err := listedWorktrees(ctx, opts.SortByChange)
	if err != nil {
		return err
	}
	now := opts.Now
	if now.IsZero() {
		now = time.Now()
	}
	sch := ctx.Scheme()
	paths := make([]string, len(names))
	for i, n := range names {
		paths[i] = n.Path
	}
	// The sessions and the statuses are started before the pull requests are
	// asked for, so the three waits overlap.
	read := opts.Sessions
	if read == nil && !opts.NoSessions {
		read = session.ReadClaudeSessions(ctx, session.SessionsDeadline)
	}
	checkoutsRead := make(chan []checkout, 1)
	go func() { checkoutsRead <- readCheckouts(paths) }()
	var prs map[string]string
	var cached time.Time
	if !opts.NoPR {
		prs, cached = listPRs(ctx, names, opts.Refresh)
	}
	checkouts := <-checkoutsRead
	var sessions map[string][]session.ClaudeSession
	if !opts.NoSessions {
		sessions = read.ByWorktree(paths)
	}
	addresses := liveAddresses(opts, paths)
	header := []string{"", "WORK", "BRANCH", "CHANGED", "PATH"}
	if len(prs) > 0 {
		header = []string{"", "WORK", "BRANCH", "CHANGED", "PR", "PATH"}
	}
	rows := [][]string{header}
	seen := map[naming.Layout]bool{}
	for i, n := range names {
		work, branch := "(main)", n.Branch
		if branch == "" {
			branch = "(detached)"
		}
		mark := ""
		if !n.IsMain {
			work = kit.Dash(n.Work)
			layout := layoutOf(sch, n)
			seen[layout] = true
			mark = layoutMark(layout)
		}
		row := []string{mark, work, branch, changedCell(commits[n.Head].Authored, now, checkouts[i])}
		if len(prs) > 0 {
			row = append(row, kit.Dash(prs[n.Branch]))
		}
		rows = append(rows, append(row, n.Path))
	}
	if opts.Wide {
		width = 0
	}
	// The ADDRESS column goes in before the path as the SESSION column does,
	// and like it only where every row still fits; a row is never wrapped for
	// either.
	addressesLeftOut := false
	if len(addresses) > 0 {
		with := withAddresses(rows, paths, addresses)
		if width <= 0 || kit.PathTableFits(with, width) {
			rows = with
		} else {
			addressesLeftOut = true
		}
	}
	leftOut := false
	if len(sessions) > 0 {
		if with := session.WithSessions(rows, paths, sessions); width <= 0 || kit.PathTableFits(with, width) {
			rows = with
		} else {
			leftOut = true
		}
	}
	if err := kit.PrintPathTable(w, rows, width); err != nil {
		return err
	}
	var legend []string
	if seen[naming.Superset] {
		legend = append(legend, "s  Superset's layout — its workspace holds this path; leave it where it is")
	}
	if seen[naming.T3] {
		legend = append(legend, "t  T3 Code's layout — its thread holds this path; leave it where it is")
	}
	if seen[naming.Orca] {
		legend = append(legend, "o  Orca's layout — its workspace holds this path, and Orca removes it; leave it to Orca")
	}
	if seen[naming.Foreign] {
		legend = append(legend,
			"!  not a layout wt recognises — `wt migrate <work|branch|path>` moves it to the",
			"   canonical path; add a destination to rename or retype it as it goes")
	}
	if line := prAgeLine(cached, now, "wt list"); line != "" {
		legend = append(legend, line)
	}
	if line := unknownCheckoutLine(checkouts); line != "" {
		legend = append(legend, line)
	}
	if addressesLeftOut {
		legend = append(legend, "   addresses left out at this width — `wt list --wide` shows them")
	}
	if leftOut {
		legend = append(legend, "   sessions left out at this width — `wt list --wide` shows them")
	}
	if opts.Sessions == nil && read != nil {
		if note := read.Note(); note != "" {
			legend = append(legend, note)
		}
	}
	if len(legend) > 0 {
		fmt.Fprintln(w, "")
		for _, line := range legend {
			fmt.Fprintln(w, line)
		}
	}
	return nil
}

// prColumnAge is how old the oldest cached answer in the PR column is, and ""
// when the column is this listing's own work or fresh enough that its age is
// not worth a line.
func prColumnAge(cached, now time.Time) string {
	if cached.IsZero() || now.Sub(cached) < time.Minute {
		return ""
	}
	return kit.Ago(now.Sub(cached))
}

// prAgeLine is the legend line saying how old a cached PR column is, naming
// the command that asks again, and "" when prColumnAge has nothing to say.
func prAgeLine(cached, now time.Time, command string) string {
	age := prColumnAge(cached, now)
	if age == "" {
		return ""
	}
	return "   pull requests as of " + age + " — `" + command + " --refresh` asks GitHub again"
}

// listPRs is the PR column of `wt list`, keyed by branch, and when the oldest
// answer it took from the cache was read. Empty when GitHub is not in play
// (off, absent, offline, not this repository) or when no worktree here has a
// pull request, and empty means the column is not printed: `wt list` is then
// byte for byte what it was without it.
func listPRs(ctx *kit.Context, names []kit.WorkName, refresh bool) (map[string]string, time.Time) {
	a := linkedPRs(ctx, names, refresh, "no pull requests shown")
	if len(a.ByBranch) == 0 {
		return nil, time.Time{}
	}
	trunk := kit.Trunks(ctx)
	out := map[string]string{}
	for _, n := range names {
		if pr, ok := a.ByBranch[n.Branch]; ok && !n.IsMain {
			out[n.Branch] = kit.PRCell(pr, trunk)
		}
	}
	return out, a.Cached
}

// linkedPRs asks for the pull request, with its checks, on the branch of each
// linked worktree, as the PR column and wt list --json show them. warn is
// PRLookup's: "" leaves a failure to the caller.
func linkedPRs(ctx *kit.Context, names []kit.WorkName, refresh bool, warn string) kit.PRAnswers {
	var branches []string
	for _, n := range names {
		if !n.IsMain && n.Branch != "" {
			branches = append(branches, n.Branch)
		}
	}
	if len(branches) == 0 {
		return kit.PRAnswers{}
	}
	return kit.BranchPRs(ctx, branches, kit.PRLookup{
		Warn: warn, Refresh: refresh, Deadline: ctx.GitHubDeadline(), Checks: true,
	})
}

// liveAddresses is the addresses devports routes to a server running in each
// worktree now, keyed by worktree path: from the routes the caller shares, else
// one call to devports. A route belongs to the worktree it names as its
// checkout, never to one that only shares its name. Empty means no column:
// with devports absent, failing, slow or routing nothing here, the listing is
// byte for byte what it was without it.
func liveAddresses(opts ListOptions, paths []string) map[string]string {
	routes := opts.Routes
	if routes == nil {
		routes = devports.Take()
	}
	out := map[string]string{}
	for _, p := range paths {
		if urls := routes.Of(p); len(urls) > 0 {
			out[p] = strings.Join(urls, ", ")
		}
	}
	return out
}

// withAddresses is rows with the ADDRESS column put in before the path. paths
// is the worktree of each row after the header.
func withAddresses(rows [][]string, paths []string, addresses map[string]string) [][]string {
	out := make([][]string, len(rows))
	for i, r := range rows {
		cell := "ADDRESS"
		if i > 0 {
			cell = kit.Dash(addresses[paths[i-1]])
		}
		out[i] = slices.Insert(slices.Clone(r), len(r)-1, cell)
	}
	return out
}

// listedWorktrees is every worktree in the order a listing shows them, and
// the subject and author date of each HEAD commit, from one git: git's order,
// or with sortByChange the newest first under the main checkout. Without the
// commits, as when git cannot read them, every worktree sorts as undated.
func listedWorktrees(ctx *kit.Context, sortByChange bool) ([]kit.WorkName, map[string]repo.Commit, error) {
	names, err := kit.WorkNames(ctx)
	if err != nil {
		return nil, nil, err
	}
	var heads []string
	for _, n := range names {
		if n.Head != "" && !slices.Contains(heads, n.Head) {
			heads = append(heads, n.Head)
		}
	}
	commits, _ := ctx.Repo.Commits(heads)
	if sortByChange {
		newestChangeFirst(names, commits)
	}
	return names, commits, nil
}

// newestChangeFirst orders names by when their HEAD commit was written,
// newest first. The main checkout stays on top, a worktree with no date goes
// to the bottom, and ties keep git's order.
func newestChangeFirst(names []kit.WorkName, commits map[string]repo.Commit) {
	slices.SortStableFunc(names, func(a, b kit.WorkName) int {
		switch {
		case a.IsMain:
			return -1
		case b.IsMain:
			return 1
		}
		return commits[b.Head].Authored.Compare(commits[a.Head].Authored)
	})
}

// layoutOf is the layout a linked worktree's path follows: wt's own for the
// path its work name gives it, else the layout of the tool whose directory
// holds it, else Foreign. wt list's mark and wt list --json's layout both
// come from it.
func layoutOf(sch naming.Scheme, n kit.WorkName) naming.Layout {
	if n.Work != "" {
		return sch.Classify(n.Path, n.Type, n.Work)
	}
	return sch.ToolLayout(n.Path)
}

func layoutMark(l naming.Layout) string {
	switch l {
	case naming.Superset:
		return "s"
	case naming.T3:
		return "t"
	case naming.Orca:
		return "o"
	case naming.Foreign:
		return "!"
	default:
		return ""
	}
}

// Status prints each worktree's branch, whether its checkout is clean, and
// where its branch stands against trunk: origin/<trunk> as last fetched, or
// the local trunk without one, the bases wt remove and wt sweep compare with.
// Nothing is fetched. The first line says which of the two it compared with
// and how old the fetch is. The PR column is `wt list`'s, from the same cache.
func Status(ctx *kit.Context, opts StatusOptions, w io.Writer, width int) error {
	worktrees, err := ctx.Repo.Worktrees()
	if err != nil {
		return err
	}
	var prs map[string]string
	var cached time.Time
	if !opts.NoPR {
		names := make([]kit.WorkName, len(worktrees))
		for i, wt := range worktrees {
			names[i] = kit.WorkName{Worktree: wt}
		}
		prs, cached = listPRs(ctx, names, opts.Refresh)
	}
	base, ok := statusBase(ctx)
	fmt.Fprintf(w, "%s\n\n", statusHeader(ctx, base, ok))
	header := []string{"BRANCH", "STATE", "TRUNK", "PATH"}
	if len(prs) > 0 {
		header = []string{"BRANCH", "STATE", "TRUNK", "PR", "PATH"}
	}
	rows := [][]string{header}
	for _, wt := range worktrees {
		branch := wt.Branch
		if branch == "" {
			branch = "(detached)"
		}
		trunk := "-"
		if !wt.IsMain && wt.Branch != "" {
			trunk = standingLabel(trunkStanding(ctx, base, ok, wt.Branch))
		}
		row := []string{branch, checkoutState(wt.Path), trunk}
		if len(prs) > 0 {
			row = append(row, kit.Dash(prs[wt.Branch]))
		}
		rows = append(rows, append(row, wt.Path))
	}
	if err := kit.PrintPathTable(w, rows, width); err != nil {
		return err
	}
	if line := prAgeLine(cached, time.Now(), "wt status"); line != "" {
		fmt.Fprintf(w, "\n%s\n", line)
	}
	return nil
}

// checkoutState is what wt status says of a checkout: clean, dirty with
// untracked files counted, or unreadable, which here includes a git that did
// not answer in time, as wt status --json says.
func checkoutState(path string) string {
	c := checkoutOf(repo.Dirty(path, false))
	if c == checkoutUnknown {
		c = checkoutUnreadable
	}
	return string(c)
}

// statusBase is the trunk status compares with: the first of Repo.TrunkBases,
// origin/<trunk> as last fetched when it is there. ok is false when neither
// it nor the local trunk exists.
func statusBase(ctx *kit.Context) (repo.TrunkBase, bool) {
	bases, err := ctx.Repo.TrunkBases(ctx.Config.MainBranch)
	if err != nil {
		return repo.TrunkBase{}, false
	}
	return bases[0], true
}

// statusHeader is the first line of wt status: the ref compared with, and
// for origin/<trunk> how long ago it was fetched, as wt sync --no-fetch says
// it.
func statusHeader(ctx *kit.Context, base repo.TrunkBase, ok bool) string {
	switch {
	case !ok:
		return repo.NoTrunkHere(ctx.Config.MainBranch) + " to compare with"
	case strings.HasPrefix(base.Name, "origin/"):
		return "against " + base.Name + ", " + synccmd.LastFetched(ctx.Repo.MainRoot, time.Now())
	}
	return "against " + base.Name
}

// trunkStanding counts what branch and base have that the other does not,
// with one rev-list, the count every sync verb reads. ok is false when the
// count cannot be read, or there is no base to count against.
func trunkStanding(ctx *kit.Context, base repo.TrunkBase, ok bool, branch string) (behind, ahead int, counted bool) {
	if !ok {
		return 0, 0, false
	}
	behind, ahead, err := wtsync.BehindAhead(ctx.Repo.MainRoot, base.Tip, "refs/heads/"+branch)
	if err != nil {
		return 0, 0, false
	}
	return behind, ahead, true
}

// standingLabel is the TRUNK column: on trunk, the two counts, or ? when they
// could not be read.
func standingLabel(behind, ahead int, counted bool) string {
	switch {
	case !counted:
		return "?"
	case behind == 0 && ahead == 0:
		return "on trunk"
	}
	return fmt.Sprintf("%d behind · %d ahead", behind, ahead)
}

// StatusOptions tunes Status and StatusWorktree.
type StatusOptions struct {
	// NoPR and Refresh are ListOptions' own, for the PR column of Status and
	// the pr line of StatusWorktree.
	NoPR, Refresh bool
	// Agents are the sessions StatusWorktree looks for in the worktree. Nil
	// lists them; an empty slice means there are none.
	Agents []agents.Agent
}

// StatusWorktree prints one worktree in full, one fact per line, then what
// wt sync would make of it: the same assessment the overview runs, against
// origin/<trunk> as last fetched, without fetching. The verdict is a
// simulation of the rebase, and the line says so.
func StatusWorktree(ctx *kit.Context, arg string, opts StatusOptions, w io.Writer) error {
	wt, err := kit.Locate(ctx, arg)
	if err != nil {
		return err
	}
	branch := wt.Branch
	if branch == "" {
		branch = "(detached)"
	}
	base, ok := statusBase(ctx)
	rows := [][]string{
		{"  branch", branch},
		{"  path", wt.Path},
		{"  state", checkoutState(wt.Path)},
		{"  trunk", trunkFact(ctx, base, ok, wt)},
	}
	if !opts.NoPR {
		if pr := kit.PRFact(ctx, wt.Branch, opts.Refresh); pr != "" {
			rows = append(rows, []string{"  pr", pr})
		}
	}
	listed := opts.Agents
	if listed == nil {
		var aerr error
		if listed, aerr = ctx.ListAgents(); aerr != nil {
			fmt.Fprintf(w, "note: %v\n", aerr)
		}
	}
	if s := agents.SessionsAt(listed, wt.Path); len(s) > 0 {
		rows = append(rows, []string{"  sessions", kit.WhoLabel(s)})
	}
	// The branch against its own remote, as last fetched like the rest.
	own := syncrun.OwnStateOf(wtsync.ReadOwnOrUnknown(ctx.Repo.MainRoot, ctx.Config.MainBranch), wt.Branch)
	work := kit.WorktreeName(ctx, wt.Branch, wt.Path)
	verdict, under, a := syncVerdict(ctx, work, wt, listed, own)
	if line := syncrun.OwnLineOf(a); line != "" {
		rows = append(rows, []string{"  remote", line})
		// Said once: the row has it.
		under = slices.DeleteFunc(under, func(l string) bool { return l == "  "+line })
	}
	if line := syncrun.OwnElsewhere(a.Own); line != "" {
		rows = append(rows, []string{"  push", strings.TrimPrefix(line, "pushes ")})
		under = slices.DeleteFunc(under, func(l string) bool { return l == "  "+line })
	}
	if line := syncrun.OwnStray(a.Own); line != "" {
		rows = append(rows, []string{"  also", line})
	}
	rows = append(rows, []string{"  sync", verdict})

	fmt.Fprintln(w, work)
	if err := kit.PrintTable(w, rows); err != nil {
		return err
	}
	indent := strings.Repeat(" ", keyWidth(rows)+kit.ListPadding)
	for _, line := range under {
		fmt.Fprintf(w, "%s%s\n", indent, line)
	}
	return nil
}

// keyWidth is the width of a two-column table's first column, where the
// second column starts less the padding.
func keyWidth(rows [][]string) int {
	widest := 0
	for _, r := range rows {
		widest = max(widest, utf8.RuneCountInString(r[0]))
	}
	return widest
}

// trunkFact is the trunk line of one worktree: the counts, the ref they are
// against, and for origin/<trunk> how old the fetch is.
func trunkFact(ctx *kit.Context, base repo.TrunkBase, ok bool, wt repo.Worktree) string {
	if wt.Branch == "" {
		return "-"
	}
	if !ok {
		return repo.NoTrunkHere(ctx.Config.MainBranch) + " to compare with"
	}
	behind, ahead, counted := trunkStanding(ctx, base, ok, wt.Branch)
	if !counted {
		return "?"
	}
	fact := standingLabel(behind, ahead, counted)
	if fact == "on trunk" {
		fact = "on " + base.Name
	} else {
		fact += " of " + base.Name
	}
	if strings.HasPrefix(base.Name, "origin/") {
		fact += " " + synccmd.LastFetchedParen(ctx.Repo.MainRoot, time.Now())
	}
	return fact
}

// syncVerdict assesses one worktree the way the overview does and returns
// its verdict in the overview's words: the class with what holds it, then
// the advice the overview's heading gives for its group, and under it the
// overview's summary lines, ending with the reminder that it was simulated
// against trunk as last fetched. A trunk the overview cannot assess against
// gives its reason instead.
func syncVerdict(ctx *kit.Context, work string, wt repo.Worktree, listed []agents.Agent, own wtsync.OwnRemote) (line string, under []string, a wtsync.Assessment) {
	a.Own = own
	onto, sha, cfg, err := synccmd.SyncDeclaration(ctx)
	if err != nil {
		return err.Error(), nil, a
	}
	a = wtsync.AssessOwn(ctx.Repo.MainRoot, sha, cfg, wt, listed, own)
	parts := []string{synccmd.ClassLabel(a)}
	if a.Dirty && len(a.Sessions.Busy()) == 0 {
		parts = append(parts, "dirty")
	}
	if a.Paused {
		parts = append(parts, synccmd.HandoverLabel(a))
	}
	line = strings.Join(parts, ", ")
	if advice := syncAdvice(work, cfg != nil, a); advice != "" {
		line += " · " + advice
	}
	if cfg == nil {
		under = append(under, synccmd.UndeclaredNotice(ctx, onto))
	}
	for _, l := range synccmd.SummaryLines(a) {
		under = append(under, "  "+l)
	}
	under = append(under, "simulated against "+onto.Short()+" as last fetched; wt sync fetches first")
	return line, under, a
}

// syncAdvice is what the overview's heading tells you to do with a worktree
// of this group: run it, look at its detail, or nothing for one the overview
// skips or leaves out.
func syncAdvice(work string, declared bool, a wtsync.Assessment) string {
	if syncrun.LeftOut(a) {
		return ""
	}
	switch synccmd.SectionOf(a) {
	case synccmd.SectionReady:
		if !declared {
			return synccmd.SectionHeading(synccmd.SectionReady, false)
		}
		return "wt sync rebase " + work
	case synccmd.SectionNeedsYou:
		return "wt sync " + work + " for the detail"
	}
	return ""
}
