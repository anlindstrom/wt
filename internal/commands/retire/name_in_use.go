package retire

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"

	"github.com/anlindstrom/wt/internal/commands/kit"
	"github.com/anlindstrom/wt/internal/git"
	"github.com/anlindstrom/wt/internal/wtsync"
)

// ghStackFile is where gh stack keeps a repository's stacks, in its git dir.
// ghStacks is schemaVersion 1 of it, which gh stack describes in its own
// repository (internal/stack/schema.json), not in its manual.
const ghStackFile = "gh-stack"

type ghStacks struct {
	Stacks []struct {
		Trunk    ghStackBranch   `json:"trunk"`
		Branches []ghStackBranch `json:"branches"`
	} `json:"stacks"`
}

type ghStackBranch struct {
	Branch string `json:"branch"`
}

// nameInUse says why an unmerged branch wt made keeps its name, "" when
// nothing here knows it by that name and it may be renamed. Nothing is asked
// of a remote. What cannot be read keeps the name: a rename would break
// whatever does use it.
func nameInUse(ctx *kit.Context, branch string) string {
	for _, uses := range []func(*kit.Context, string) (string, error){usedByGitOrSync, usedByGHStack, usedByPR} {
		why, err := uses(ctx, branch)
		if err != nil {
			return "wt cannot tell what uses its name: " + kit.OneLine(git.Reason(err))
		}
		if why != "" {
			return why
		}
	}
	return ""
}

func usedByGitOrSync(ctx *kit.Context, branch string) (string, error) {
	return wtsync.NameInUse(ctx.Repo.MainRoot, ctx.Config.MainBranch, branch)
}

func usedByPR(ctx *kit.Context, branch string) (string, error) {
	n, err := kit.OpenPR(ctx, branch)
	if err != nil || n == 0 {
		return "", err
	}
	return fmt.Sprintf("#%d is open for it", n), nil
}

func usedByGHStack(ctx *kit.Context, branch string) (string, error) {
	dir, err := ctx.Repo.GitDir()
	if err != nil {
		return "", err
	}
	path := filepath.Join(dir, ghStackFile)
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	var f ghStacks
	if err := json.Unmarshal(data, &f); err != nil {
		return "", fmt.Errorf("%s: %w", path, err)
	}
	for _, s := range f.Stacks {
		if s.Trunk.Branch == branch || slices.Contains(s.Branches, ghStackBranch{branch}) {
			return "it is in a gh stack", nil
		}
	}
	return "", nil
}
