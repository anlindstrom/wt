package syncrun

import (
	"slices"
	"strings"
	"time"

	"github.com/anlindstrom/wt/internal/commands/kit"
	"github.com/anlindstrom/wt/internal/wtsync"
)

// ReadLine reads the stack held on the line of branch against trunk: the
// layers named, or every local branch whose tip is on it but the backups and
// the strays (SkipStrays).
func ReadLine(ctx *kit.Context, branch, trunkSHA string, layers []string) (wtsync.Line, error) {
	line, err := wtsync.ReadLine(ctx.Repo.MainRoot, branch, trunkSHA, layers, ctx.UserConfig().BackupPatterns())
	if err != nil || len(layers) > 0 {
		return line, err
	}
	return SkipStrays(ctx, line)
}

// SkipStrays lists under Skipped the found branches that are strays and
// leaves them out of the layers: a branch with no commits of its own that has
// uncommitted tracked changes in a worktree other than the line's own. A
// branch has no commits of its own when its tip is the line's tip or the tip
// of a branch that stays a layer. A branch with uncommitted changes (as
// wtsync.ReadHolder reads them) is not one that stays, so two dirty branches
// at one commit no other layer has are not judged against each other, and
// nothing depends on the order of the names. A line that would be left with
// no layer keeps all of them: it keeps at least the layers it has without
// this rule. --layer never reaches here: it takes the branch it names.
func SkipStrays(ctx *kit.Context, line wtsync.Line) (wtsync.Line, error) {
	if len(line.Layers) < 2 {
		return line, nil
	}
	worktrees, err := ctx.Repo.Worktrees()
	if err != nil {
		return line, err
	}
	top, _ := worktrees.ByBranch(line.Branch)
	dirty := map[string]string{}
	stays := map[string]bool{line.Head: true}
	for _, l := range line.Layers {
		h := wtsync.ReadHolder(l.Branch, worktrees, nil, nil, nil, time.Now())
		if h.State == wtsync.HolderDirty && h.Path != top.Path {
			dirty[l.Branch] = h.Path
			continue
		}
		stays[l.Tip] = true
	}
	var kept []wtsync.LineLayer
	var strays []wtsync.SkippedBranch
	for _, l := range line.Layers {
		if path, ok := dirty[l.Branch]; ok && stays[l.Tip] {
			why := "no commits of its own, with uncommitted changes in " + path + "; name it with --layer to move it"
			strays = append(strays, wtsync.SkippedBranch{Branch: l.Branch, Tip: l.Tip, Why: why})
			continue
		}
		kept = append(kept, l)
	}
	if len(kept) == 0 || len(strays) == 0 {
		return line, nil
	}
	line.Layers = kept
	line.Skipped = append(line.Skipped, strays...)
	slices.SortFunc(line.Skipped, func(a, b wtsync.SkippedBranch) int { return strings.Compare(a.Branch, b.Branch) })
	return line, nil
}
