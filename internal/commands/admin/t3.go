package admin

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/anlindstrom/wt/internal/atomicfile"
	"github.com/anlindstrom/wt/internal/commands/kit"
	"github.com/anlindstrom/wt/internal/git"
)

const (
	t3File = "t3.json"
	// T3CreateCommand is what T3 Code runs to make a thread's worktree. A
	// person approves this exact text in T3, once per project and machine, so
	// a change to it stops every project until it is approved again.
	T3CreateCommand = "wt hook t3-create"
	// t3Exclude is t3File's line in the repository's info/exclude, and
	// t3ExcludeBlock what T3Enable adds there, marked so T3Disable takes out
	// no line a person wrote.
	t3Exclude      = "/" + t3File
	t3ExcludeBlock = "# added by `wt t3 enable`\n" + t3Exclude + "\n"
	t3Content      = `{
  "$schema": "https://t3.codes/schema/t3.json",
  "worktreeLayout": {
    "create": "` + T3CreateCommand + `"
  }
}
`
)

// T3Enable has T3 Code make this repository's worktrees through wt: it writes
// t3.json in the main checkout, the only place T3 reads it. The file is kept
// out of git, because T3 makes no worktree at all where the command it names
// cannot run, which is everyone in the repository without wt.
func T3Enable(ctx *kit.Context, w io.Writer) error {
	path := filepath.Join(ctx.Repo.MainRoot, t3File)
	switch create, err := t3Layout(path); {
	case errors.Is(err, fs.ErrNotExist):
		// The exclusion goes first, so the file never shows as untracked.
		if err := excludeT3(ctx); err != nil {
			return err
		}
		if err := createT3File(path); err != nil {
			return err
		}
		fmt.Fprintf(w, "✓ wrote %s, kept out of git\n", path)
	case err != nil:
		return err
	case create != T3CreateCommand:
		return fmt.Errorf("%s is there already; add this to it yourself:\n"+
			"  \"worktreeLayout\": { \"create\": %q }", path, T3CreateCommand)
	default:
		fmt.Fprintf(w, "- %s already has T3 Code make worktrees through wt\n", path)
	}
	fmt.Fprintf(w, "Approve `%s` in T3 Code, once per machine: Settings → Projects → %s → Worktree layout,\n"+
		"or in the dialog a new worktree thread opens. Until then T3 makes no worktree here.\n",
		T3CreateCommand, ctx.Repo.Name)
	return nil
}

// T3Disable gives T3 Code its own worktrees back: it removes the t3.json
// T3Enable wrote, and no other.
func T3Disable(ctx *kit.Context, w io.Writer) error {
	path := filepath.Join(ctx.Repo.MainRoot, t3File)
	content, err := os.ReadFile(path) //nolint:gosec // the repository's own t3.json
	switch {
	case errors.Is(err, fs.ErrNotExist):
		fmt.Fprintf(w, "- no %s; T3 Code makes its own worktrees here\n", path)
		return nil
	case err != nil:
		return err
	case string(content) != t3Content:
		return fmt.Errorf("%s is not as wt wrote it; take worktreeLayout out of it yourself", path)
	}
	if err := atomicfile.Remove(path); err != nil {
		return err
	}
	if err := unexcludeT3(ctx); err != nil {
		return err
	}
	fmt.Fprintf(w, "✓ removed %s; T3 Code makes its own worktrees here\n", path)
	return nil
}

// t3Layout is the command the t3.json at path has T3 Code make worktrees
// with, "" when it names none.
func t3Layout(path string) (create string, err error) {
	raw, err := os.ReadFile(path) //nolint:gosec // the repository's own t3.json
	if err != nil {
		return "", err
	}
	var file struct {
		WorktreeLayout struct {
			Create string `json:"create"`
		} `json:"worktreeLayout"`
	}
	if err := json.Unmarshal(raw, &file); err != nil {
		return "", fmt.Errorf("%s does not parse: %w", path, err)
	}
	return strings.TrimSpace(file.WorktreeLayout.Create), nil
}

// createT3File writes t3.json where there is none. It never replaces one, and
// takes a half-written one with it.
func createT3File(path string) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644) //nolint:gosec // the repository's own t3.json, for T3 to read
	if err != nil {
		return err
	}
	_, err = f.WriteString(t3Content)
	if err = errors.Join(err, f.Close()); err != nil {
		return errors.Join(err, os.Remove(path))
	}
	return nil
}

// excludeT3 keeps t3.json out of git through the repository's info/exclude,
// which is this machine's alone, unless a line there does already.
func excludeT3(ctx *kit.Context) error {
	return editExclude(ctx, func(content string) string {
		if slices.Contains(strings.Split(content, "\n"), t3Exclude) {
			return content
		}
		if content != "" && !strings.HasSuffix(content, "\n") {
			content += "\n"
		}
		return content + t3ExcludeBlock
	})
}

// unexcludeT3 takes out what excludeT3 added.
func unexcludeT3(ctx *kit.Context) error {
	return editExclude(ctx, func(content string) string {
		return strings.Replace(content, t3ExcludeBlock, "", 1)
	})
}

// editExclude rewrites the repository's info/exclude where edit changes it.
func editExclude(ctx *kit.Context, edit func(content string) string) error {
	path, err := git.Run(ctx.Repo.MainRoot, "rev-parse", "--path-format=absolute", "--git-path", "info/exclude")
	if err != nil {
		return err
	}
	raw, err := os.ReadFile(path) //nolint:gosec // git's own path for it
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	content := edit(string(raw))
	if content == string(raw) {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return atomicfile.WriteDurable(path, []byte(content))
}

// doctorT3 reports who makes T3 Code's worktrees of this repository. Whether
// the command is approved is T3's to show: wt does not read its database.
func doctorT3(ctx *kit.Context, f *kit.Findings) {
	f.Printf("T3 Code:\n")
	if !kit.T3Installed() {
		f.Unused("not in use on this machine")
		return
	}
	switch create, err := t3Layout(filepath.Join(ctx.Repo.MainRoot, t3File)); {
	case err != nil && !errors.Is(err, fs.ErrNotExist):
		f.Note("t3.layout", kit.CheckWarn, "%v; T3 Code makes its own worktrees here", err)
	case create == "":
		f.Unused("T3 Code makes its own worktrees here; `wt t3 enable` has it make them through wt")
	case create != T3CreateCommand:
		f.Note("t3.layout", kit.CheckWarn, "T3 Code makes worktrees here with `%s`, not through wt", create)
	default:
		f.OK("t3.layout", "T3 Code makes worktrees here through wt, once `%s` is approved in its project settings", create)
	}
}
