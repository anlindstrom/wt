package synccmd

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/anlindstrom/wt/internal/agents"
	"github.com/anlindstrom/wt/internal/commands/kit"
	"github.com/anlindstrom/wt/internal/commands/retire"
	"github.com/anlindstrom/wt/internal/commands/syncrun"
	"github.com/anlindstrom/wt/internal/git"
	"github.com/anlindstrom/wt/internal/wtsync"
)

// readSides reads the branches that hang off line, a backup known by the
// same patterns syncrun.ReadLine knows one by.
func readSides(ctx *kit.Context, line wtsync.Line, trunkSHA string, target *OntoTarget) ([]wtsync.SideBranch, error) {
	trunk := ctx.Config.MainBranch
	originHead, _, _ := ctx.Repo.OriginHead()
	guard := wtsync.SideGuard{History: []string{trunkSHA, "refs/heads/" + trunk, "refs/remotes/origin/" + trunk}}
	onto := ""
	if target != nil {
		guard.History = append(guard.History, target.SHA)
		onto = strings.TrimPrefix(target.Full, "refs/heads/")
	}
	guard.Protected = func(name string) bool {
		return (onto != "" && name == onto) || retire.ProtectedBranch(name, trunk, originHead)
	}
	return wtsync.ReadSides(ctx.Repo.MainRoot, line, backupPatterns(ctx), guard)
}

// aloneSides is why no side branch moves in a run with --alone, "" without.
func aloneSides(alone bool) string {
	if alone {
		return "--alone leaves every side branch on the old commits"
	}
	return ""
}

// backupPatterns is the names a --stack run takes for backups: wt refs
// sweep's and the ones it keeps.
func backupPatterns(ctx *kit.Context) []string { return ctx.UserConfig().BackupPatterns() }

// readLookLine reads the line of the worktree look names from base (trunk,
// or where a rebase onto target starts), and the path of that worktree. A
// target on the line is refused.
func readLookLine(ctx *kit.Context, base, trunkSHA string, target *OntoTarget, look *StackLook) (wtsync.Line, string, error) {
	wt, err := kit.Locate(ctx, look.Work)
	if err != nil {
		return wtsync.Line{}, "", err
	}
	line, err := syncrun.ReadLine(ctx, wt.Branch, base, look.Layers)
	if err != nil {
		return wtsync.Line{}, "", err
	}
	if target != nil {
		if err := target.refuseOnLine(ctx, line, trunkSHA, kit.WorktreeName(ctx, wt.Branch, wt.Path)); err != nil {
			return wtsync.Line{}, "", err
		}
	}
	return line, wt.Path, nil
}

// lookedStack is the look at a line's stack, with what was read to make it.
type lookedStack struct {
	// work is what a person calls the line's worktree.
	work  string
	stack *syncrun.Stack
	line  wtsync.Line
	sides []wtsync.SideBranch
	// fixups is nil for a look whose fixups were not analysed.
	fixups *syncrun.FixupsRead
}

// stackLookAt is the look at the stack held on the line of the worktree
// look names, read as readLookLine reads it: its layers, bottom first, and
// what holds each, with the side branches read with it.
func stackLookAt(ctx *kit.Context, base, trunkSHA string, cfg *wtsync.Config, target *OntoTarget, look *StackLook, listed []agents.Agent, progress lookProgress) (looked lookedStack, err error) {
	line, path, err := readLookLine(ctx, base, trunkSHA, target, look)
	if err != nil {
		return looked, err
	}
	holders, err := syncrun.ReadHolders(ctx, line, listed, time.Now())
	if err != nil {
		return looked, err
	}
	looked.line = line
	wt, err := kit.Locate(ctx, look.Work)
	if err != nil {
		return looked, err
	}
	looked.work = kit.WorktreeName(ctx, wt.Branch, wt.Path)
	s := syncrun.StackOf(line, look.Autosquash, holders, path)
	if !look.NoSideBranches {
		progress.phase("reading side branches")
		sides, err := readSides(ctx, line, trunkSHA, target)
		if err != nil {
			return looked, err
		}
		sideHolders, err := syncrun.ReadSideHolders(ctx, sides, listed, time.Now())
		if err != nil {
			return looked, err
		}
		syncrun.SetSides(s, sides, sideHolders, aloneSides(look.Alone))
		looked.sides = sides
	}
	if !look.Alone {
		if err := wtsync.RefuseOlderBeside(ctx.Repo.MainRoot, line, looked.sides); err != nil {
			return looked, err
		}
	}
	if look.Autosquash {
		progress.phase("analysing fixup context")
		looked.fixups = syncrun.ReadFixups(path, line.Commits, nil, cfg)
		syncrun.SetFixups(s, looked.fixups, target == nil)
	}
	looked.stack = s
	return looked, nil
}

// editOnLine resolves rev, what --edit names, to the one commit of line it
// must be: a commit, and one of the line's own, not of its base.
func editOnLine(main, rev string, line wtsync.Line, work string) (*wtsync.EditStop, error) {
	sha, err := git.Run(main, "rev-parse", "--verify", "--quiet", "--end-of-options", rev+"^{commit}")
	if err != nil || sha == "" {
		return nil, fmt.Errorf("--edit %s is not a commit here, or names more than one; nothing is rebased", rev)
	}
	if !slices.Contains(line.Commits, sha) {
		return nil, fmt.Errorf("--edit %s (%s) is not on the line of %s, from its base %s to its tip: name one of the line's own commits; nothing is rebased",
			rev, git.ShortID(sha, 7), work, git.ShortID(line.Base, 7))
	}
	subject, err := git.Run(main, "log", "-1", "--format=%s", sha)
	if err != nil {
		return nil, err
	}
	return &wtsync.EditStop{Commit: sha, Subject: subject}, nil
}
