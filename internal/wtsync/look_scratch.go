package wtsync

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/anlindstrom/wt/internal/git"
)

// rebaseHook is an active hook a rebase would run: one that refuses can stop
// it, and one of commits runs only where a per-layer step commits, and can
// refuse that commit or change it.
type rebaseHook struct {
	name             string
	refuses, commits bool
}

// rebaseHooks is the active hooks a rebase in the worktree at path would run.
func rebaseHooks(path string, cfg *Config) ([]rebaseHook, error) {
	declared := slices.ContainsFunc(cfg.LayerSteps(), func(d Deferred) bool { return d.Commit != "" })
	candidates := []rebaseHook{{name: "pre-rebase", refuses: true}, {name: "prepare-commit-msg", commits: true}}
	if declared {
		candidates = append(candidates, rebaseHook{name: "pre-commit", commits: true}, rebaseHook{name: "commit-msg", commits: true})
	}
	for _, name := range []string{"post-checkout", "post-commit", "post-rewrite", "reference-transaction", "post-index-change"} {
		candidates = append(candidates, rebaseHook{name: name})
	}
	var out []rebaseHook
	for _, h := range candidates {
		active, err := hookRuns(path, h.name)
		if err != nil {
			return nil, err
		}
		if active {
			out = append(out, h)
		}
	}
	return out, nil
}

// hookRuns is whether git run in the worktree at path has a hook name to run:
// an enabled entry of git hook list, a file or a configured one. A git without
// that listing has files only.
func hookRuns(path, name string) (bool, error) {
	out, err := gitEnv(path, nil, nil, "hook", "list", name)
	if err == nil {
		return slices.ContainsFunc(strings.Split(out, "\n"), func(l string) bool {
			return l != "" && !strings.HasPrefix(l, "disabled\t")
		}), nil
	}
	var gerr *git.Error
	if !errors.As(err, &gerr) || gerr.TimedOut {
		return false, err
	}
	said := strings.TrimSpace(gerr.Stderr)
	switch {
	// How git says it has nothing to list.
	case gerr.Code == 1 && (said == "" || strings.HasPrefix(said, "warning: no hooks found")):
		return false, nil
	case !strings.Contains(said, "unknown subcommand") && !strings.Contains(said, "is not a git command"):
		return false, err
	}
	dir, err := gitEnv(path, nil, nil, "rev-parse", "--path-format=absolute", "--git-path", "hooks")
	if err != nil {
		return false, err
	}
	return activeHook(dir, name), nil
}

// buildScratch makes the repository at repo: the source's objects borrowed,
// its branches, remote-tracking refs, tags and replacements as they are, the line's branch
// checked out, and no remote. refusal is that the line is no longer the one
// r was read from.
func buildScratch(source, repo string, r Request) (refusal string, err error) {
	ask := func(args ...string) (string, error) { return gitEnv(source, nil, nil, args...) }
	common, err := commonDir(source)
	if err != nil {
		return "", err
	}
	objects, err := ask("rev-parse", "--path-format=absolute", "--git-path", "objects")
	if err != nil {
		return "", err
	}
	format, err := ask("rev-parse", "--show-object-format")
	if err != nil {
		return "", err
	}
	root := filepath.Dir(repo)
	if _, err := gitEnv(root, nil, nil, "init", "-q", "--template=", "--object-format="+format, repo); err != nil {
		return "", err
	}
	if err := writeIn(repo, ".git/objects/info/alternates", []byte(objects+"\n")); err != nil {
		return "", err
	}
	for _, name := range []string{"shallow", "info/attributes", "info/exclude"} {
		b, err := os.ReadFile(filepath.Join(common, name))
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err == nil {
			err = writeIn(repo, ".git/"+name, b)
		}
		if err != nil {
			return "", err
		}
	}
	in := func(args ...string) error {
		_, err := gitEnv(repo, nil, nil, args...)
		return err
	}
	listed, err := ask("config", "--list", "--includes", "-z")
	if err != nil {
		return "", err
	}
	for _, entry := range strings.Split(listed, "\x00") {
		key, value, valued := strings.Cut(entry, "\n")
		if !scratchConfig(key) {
			continue
		}
		if !valued {
			value = "true"
		}
		if err := in("config", "--add", key, value); err != nil {
			return "", err
		}
	}
	for _, kv := range [][2]string{{"core.hooksPath", os.DevNull}, {"commit.gpgsign", "false"}, {"gc.auto", "0"}, {"maintenance.auto", "false"}} {
		if err := in("config", kv[0], kv[1]); err != nil {
			return "", err
		}
	}
	refs, err := ask("for-each-ref", "--format=%(objectname) %(refname)", "refs/heads", "refs/remotes", "refs/tags", "refs/replace")
	if err != nil {
		return "", err
	}
	at := map[string]string{}
	var create strings.Builder
	for _, line := range strings.Split(refs, "\n") {
		if sha, ref, ok := strings.Cut(line, " "); ok {
			at[ref] = sha
			fmt.Fprintf(&create, "create %s %s\n", ref, sha)
		}
	}
	if r.Stack != nil {
		line := r.Stack.Line
		read := append([]LineLayer{{Branch: line.Branch, Tip: line.Head}}, line.Layers...)
		for _, l := range read {
			if now := at["refs/heads/"+l.Branch]; now != l.Tip {
				return fmt.Sprintf("%s moved since the line was read (%s then, %s now): look again",
					l.Branch, git.ShortID(l.Tip, 7), git.ShortID(now, 7)), nil
			}
		}
	}
	if _, err := gitEnv(repo, nil, strings.NewReader(create.String()), "update-ref", "--stdin"); err != nil {
		return "", err
	}
	if err := copyOwed(source, repo, r.Branch); err != nil {
		return "", err
	}
	if err := in("symbolic-ref", "HEAD", r.tip()); err != nil {
		return "", err
	}
	return "", in("reset", "-q", "--hard")
}

// scratchConfig says the setting key of the source decides what a rebase or a
// checkout of it produces, and names no other repository.
func scratchConfig(key string) bool {
	section, _, _ := strings.Cut(key, ".")
	switch section {
	case "merge", "diff", "filter", "i18n":
		return true
	}
	switch key {
	case "user.name", "user.email", "core.autocrlf", "core.eol", "core.safecrlf", "core.symlinks", "core.ignorecase",
		"core.precomposeunicode", "core.filemode", "core.attributesfile", "core.excludesfile", "core.quotepath",
		"core.abbrev", "core.usereplacerefs", "core.checkstat", "core.trustctime", "core.commentchar", "core.longpaths":
		return true
	}
	return false
}

// copyOwed gives the scratch the record of what the last run of branch left
// owed, which decides where the rebase stops. One that cannot be read there
// cannot be read here either, so every step runs, as in the run.
func copyOwed(source, repo, branch string) error {
	from, err := owedPath(source, branch)
	if err != nil {
		return err
	}
	b, err := os.ReadFile(from)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		b = []byte("unreadable")
	}
	to, err := owedPath(repo, branch)
	if err != nil {
		return err
	}
	name, err := filepath.Rel(repo, to)
	if err != nil {
		return err
	}
	return writeIn(repo, name, b)
}

// writeIn writes b to the file name under dir, never outside it.
func writeIn(dir, name string, b []byte) (err error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, root.Close()) }()
	if err := root.MkdirAll(filepath.Dir(name), 0o755); err != nil {
		return err
	}
	return root.WriteFile(name, b, 0o644)
}

// sameFolds refuses a line whose fixup! and move! commits name other commits
// in the scratch than in the source: a name may be a revision only the source
// resolves, a reflog entry or an upstream.
func sameFolds(cfg *Config, repo string, r Request, want Folds) (string, error) {
	if r.Stack == nil {
		return "", nil
	}
	commits := r.Stack.Line.Commits
	pairs, err := FoldPairs(repo, commits)
	if err != nil {
		return "", err
	}
	got := map[string]string{}
	for _, p := range pairs {
		got[p.Fixup] = p.Target
	}
	differs := func(sha, subject string) string {
		return fmt.Sprintf("%s %q names another commit in the look's scratch repository than here: name its target by its subject or full id",
			git.ShortID(sha, 7), subject)
	}
	for _, p := range want.Pairs {
		if got[p.Fixup] != p.Target {
			return differs(p.Fixup, p.FixupSubject), nil
		}
		delete(got, p.Fixup)
	}
	for _, p := range pairs {
		if _, extra := got[p.Fixup]; extra {
			return differs(p.Fixup, p.FixupSubject), nil
		}
	}
	if len(want.Moves) == 0 {
		return "", nil
	}
	moves, why, err := PlanMovesOnto(repo, cfg, commits, r.Onto, r.Upstream)
	if err != nil {
		return "", err
	}
	for _, m := range want.Moves {
		same := func(n PartMove) bool { return n.Commit == m.Commit && n.Target == m.Target && n.Source == m.Source }
		if why != "" || !slices.ContainsFunc(moves, same) {
			return differs(m.Commit, m.Subject), nil
		}
	}
	return "", nil
}
