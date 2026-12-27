package synccmdtest

import (
	"fmt"
	"path/filepath"
	"testing"

	"github.com/anlindstrom/wt/internal/commands/kit"
	"github.com/anlindstrom/wt/internal/gittest"
)

// LayerlessWork is the branch, and work name, of LayerlessLine.
const LayerlessWork = "tmp/line"

// Layerless is a line with no layer branch: 13 commits above trunk, the last
// two of them fixups of "feat: parse" and "feat: retry", with trunk one commit
// ahead and origin the main checkout.
type Layerless struct {
	Ctx        *kit.Context
	Main, Path string
}

// Commit writes content to file in the line's worktree and commits it.
func (l *Layerless) Commit(t *testing.T, subject, file, content string) {
	t.Helper()
	gittest.WriteFile(t, filepath.Join(l.Path, file), content)
	gittest.Git(t, l.Path, "add", "-A")
	gittest.Git(t, l.Path, "commit", "-q", "--no-verify", "-m", subject)
}

// LayerlessLine is a Layerless with yaml declared on trunk; fixups false
// leaves the two fixups out.
func LayerlessLine(t *testing.T, yaml string, fixups bool) *Layerless {
	t.Helper()
	if yaml == "" {
		yaml = "conflicts:\n  - paths: [v.txt]\n    strategy: owned-line\n    line: '^\\d'\n    rule: max-plus-patch\n"
	}
	ctx, path, move := LineTemplate(t, fmt.Sprintf("LayerlessLine %q %v", yaml, fixups), 0, func(main, wtDir string, _ []string) string {
		path := filepath.Join(wtDir, "tmp_line")
		write := func(file, content string) { gittest.WriteFile(t, filepath.Join(main, file), content) }
		commit := func(subject string) {
			gittest.Git(t, main, "add", "-A")
			gittest.Git(t, main, "commit", "-q", "--no-verify", "-m", subject)
		}
		write(".wt-sync.yaml", yaml)
		commit("base")
		gittest.Git(t, main, "checkout", "-q", "-b", LayerlessWork)
		write("parse.txt", "p1\n")
		commit("feat: parse")
		write("retry.txt", "r1\n")
		commit("feat: retry")
		for i := 1; i <= 9; i++ {
			write(fmt.Sprintf("f%d.txt", i), "x\n")
			commit(fmt.Sprintf("feat: filler %d", i))
		}
		if fixups {
			write("parse.txt", "p1\np2\n")
			commit("fixup! feat: parse")
			write("retry.txt", "r1\nr2\n")
			commit("fixup! feat: retry")
		}
		gittest.Git(t, main, "checkout", "-q", "main")
		write("trunk.txt", "t\n")
		commit("feat: trunk")
		gittest.Git(t, main, "remote", "add", "origin", main)
		gittest.Git(t, main, "fetch", "-q", "origin")
		gittest.Git(t, main, "worktree", "add", "-q", path, LayerlessWork)
		return path
	})
	return &Layerless{Ctx: ctx, Main: ctx.Repo.MainRoot, Path: move(path)}
}

// BareOrigin moves origin to a bare repository holding main and, with
// withLine, the line, and returns its path.
func (l *Layerless) BareOrigin(t *testing.T, withLine bool) string {
	t.Helper()
	bare := filepath.Join(t.TempDir(), "origin.git")
	gittest.Git(t, l.Main, "init", "-q", "--bare", bare)
	gittest.Git(t, l.Main, "remote", "set-url", "origin", bare)
	gittest.Git(t, l.Main, "push", "-q", "origin", "main")
	if withLine {
		gittest.Git(t, l.Path, "push", "-q", "-u", "origin", LayerlessWork)
	} else {
		// origin held it while origin was the main checkout.
		gittest.Git(t, l.Main, "update-ref", "-d", "refs/remotes/origin/"+LayerlessWork)
	}
	gittest.Git(t, l.Main, "fetch", "-q", "origin")
	return bare
}
