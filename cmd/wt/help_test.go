package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/anlindstrom/wt/internal/git"
	"github.com/anlindstrom/wt/internal/gittest"
)

// reachable is every command a user can get help for: the whole tree minus
// cobra's own generated commands. Hidden ones are in it: someone who types
// `wt branch-strip --help` reads that help too.
func reachable(root *cobra.Command) []*cobra.Command {
	var out []*cobra.Command
	var walk func(*cobra.Command)
	walk = func(c *cobra.Command) {
		if c.Name() == "help" || c.Name() == "completion" {
			return
		}
		out = append(out, c)
		for _, sub := range c.Commands() {
			walk(sub)
		}
	}
	walk(root)
	return out
}

func exampleLines(c *cobra.Command) []string {
	var out []string
	for _, line := range strings.Split(c.Example, "\n") {
		if strings.TrimSpace(line) != "" {
			out = append(out, line)
		}
	}
	return out
}

// An example is a line you can paste into a shell, and its command and flags
// still exist: help that shows a flag the command no longer has is worse than
// no example. This reads each example back and parses it; it runs nothing.
func TestEveryExampleStillParses(t *testing.T) {
	root := newRootCmd()
	for _, c := range reachable(root) {
		for _, line := range exampleLines(c) {
			words := exampleWords(strings.TrimSpace(line))
			if len(words) < 2 || words[0] != "wt" {
				t.Errorf("%q: example is not a `wt` invocation: %q", c.CommandPath(), line)
				continue
			}
			found, rest, err := root.Find(words[1:])
			if err != nil {
				t.Errorf("%q: example %q: %v", c.CommandPath(), line, err)
				continue
			}
			if found.Name() == "exec" {
				continue // everything after the work is the command to run, flags and all
			}
			found.InitDefaultHelpFlag()
			found.InitDefaultVersionFlag()
			if err := found.ParseFlags(rest); err != nil {
				t.Errorf("%q: example %q: %v", c.CommandPath(), line, err)
			}
		}
	}
}

// exampleWords splits an example line into its words, honouring quotes, and
// stops at a comment, a pipe, a redirection or a `;`.
func exampleWords(line string) []string {
	var words []string
	var word strings.Builder
	var quote rune
	for i, r := range line {
		switch {
		case quote != 0:
			if r == quote {
				quote = 0
			} else {
				word.WriteRune(r)
			}
		case r == '"' || r == '\'':
			quote = r
		case r == ' ':
			if word.Len() > 0 {
				words = append(words, word.String())
				word.Reset()
			}
		case r == '#' && (i == 0 || line[i-1] == ' '), r == '>', r == '|', r == ';':
			if word.Len() > 0 {
				words = append(words, word.String())
			}
			return words
		default:
			word.WriteRune(r)
		}
	}
	if word.Len() > 0 {
		words = append(words, word.String())
	}
	return words
}

// fleetNames is names from a real fleet: worktrees, repositories, ids. They
// are private, so the test reads them from WT_FLEET_NAMES (comma-separated)
// on the machine that knows them, and the repository names none.
func fleetNames() []string {
	var out []string
	for _, n := range strings.Split(os.Getenv("WT_FLEET_NAMES"), ",") {
		if n = strings.ToLower(strings.TrimSpace(n)); n != "" {
			out = append(out, n)
		}
	}
	return out
}

// Help is read by people who have never seen this fleet. Names from it teach
// nothing and date badly.
func TestHelpUsesIllustrativeNames(t *testing.T) {
	fleet := fleetNames()
	if len(fleet) == 0 {
		t.Skip("WT_FLEET_NAMES is not set") //skip-ok: the names are private and live only on the machine that knows them
	}
	for _, c := range reachable(newRootCmd()) {
		if namesOne(c.Long+"\n"+c.Example+"\n"+c.Short, fleet) {
			t.Errorf("%q: help holds a name from WT_FLEET_NAMES", c.CommandPath())
		}
	}
}

// A worktree moved to a folder is "a removed worktree" in "its folder" to a
// person; quarantine is what the JSON, the refs and the code call it. Only
// wt schema's help says the word, in the names of two schemas.
func TestHelpNeverSaysQuarantine(t *testing.T) {
	for _, c := range reachable(newRootCmd()) {
		text := c.Short + "\n" + c.Example + "\n" + c.Flags().FlagUsages()
		if c.Name() != "schema" {
			text += "\n" + c.Long
		}
		for _, line := range strings.Split(text, "\n") {
			if strings.Contains(strings.ToLower(line), "quarantin") {
				t.Errorf("%q: help says %q", c.CommandPath(), strings.TrimSpace(line))
			}
		}
	}
}

// --move-to moves a worktree out of the repository; wt move, the alias of wt
// migrate, moves one within it. Completion keeps the flag and the command
// apart.
func TestMoveToIsNotTheMoveCommand(t *testing.T) {
	t.Chdir(t.TempDir())
	if words, _ := complete(t, "remove", "--move"); len(words) != 1 || !strings.HasPrefix(words[0], "--move-to") {
		t.Errorf("wt remove --move completes to %q", words)
	}
	if words, _ := complete(t, "migrate", "--move"); len(words) != 0 {
		t.Errorf("wt migrate --move completes to %q", words)
	}
}

// The repository is public: no tracked file, a fixture and a file's own path
// included, and no commit still to be pushed may hold a name from
// WT_FLEET_NAMES.
func TestNothingToPublishHoldsAFleetName(t *testing.T) {
	fleet := fleetNames()
	if len(fleet) == 0 {
		t.Skip("WT_FLEET_NAMES is not set") //skip-ok: the names are private and live only on the machine that knows them
	}
	root := filepath.Join("..", "..")
	found, err := trackedNaming(root, fleet)
	if err != nil {
		t.Fatal(err)
	}
	commits, err := commitsNaming(root, "refs/remotes/origin/main..HEAD", fleet)
	if err != nil {
		t.Fatal(err)
	}
	for _, at := range append(found, commits...) {
		t.Errorf("%s holds a name from WT_FLEET_NAMES", at)
	}
}

func TestTrackedNamingFindsANameInAnyTrackedFile(t *testing.T) {
	root := gittest.NewRepo(t, t.TempDir(), "r")
	gittest.WriteFile(t, filepath.Join(root, "docs", "guide.md"), "neutral\n")
	gittest.WriteFile(t, filepath.Join(root, "testdata", "a b.conf"), "MAIN=main\nREPO=Invented-Name\n")
	gittest.WriteFile(t, filepath.Join(root, "testdata", "invented-name.txt"), "neutral\n")
	if err := os.Symlink("../invented-name", filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}
	gittest.Git(t, root, "add", ".")
	gittest.WriteFile(t, filepath.Join(root, "untracked.txt"), "invented-name\n")
	gittest.WriteFile(t, filepath.Join(root, "staged.txt"), "neutral\ninvented-name\n")
	gittest.Git(t, root, "add", "staged.txt")
	gittest.WriteFile(t, filepath.Join(root, "staged.txt"), "neutral\n")
	if err := os.Remove(filepath.Join(root, "docs", "guide.md")); err != nil {
		t.Fatal(err)
	}
	found, err := trackedNaming(root, []string{"invented-name"})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"link:1", "staged.txt:2 as staged", "testdata/a b.conf:2", "the path `git ls-files | sed -n 5p` prints"}
	if !slices.Equal(found, want) {
		t.Errorf("found %q, want %q", found, want)
	}
}

func TestCommitsNamingFindsWhatALaterCommitTookOut(t *testing.T) {
	root := gittest.NewRepo(t, t.TempDir(), "r")
	from := gittest.Git(t, root, "rev-parse", "HEAD")
	commit := func(message, file, text string) string {
		gittest.WriteFile(t, filepath.Join(root, file), text)
		gittest.Git(t, root, "add", "--all")
		gittest.Git(t, root, "commit", "-q", "--allow-empty", "-m", message)
		return gittest.Git(t, root, "rev-parse", "HEAD")
	}
	text := commit("text", "a.txt", "Invented-Name\n")
	commit("taken out", "a.txt", "neutral\n")
	path := commit("path", "å-invented-name.txt", "")
	if err := os.Remove(filepath.Join(root, "å-invented-name.txt")); err != nil {
		t.Fatal(err)
	}
	commit("renamed", "b.txt", "neutral\n")
	message := commit("name the invented-name", "c.txt", "neutral\n")
	found, err := commitsNaming(root, from+"..HEAD", []string{"invented-name"})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"commit " + message, "commit " + path, "commit " + text}
	if !slices.Equal(found, want) {
		t.Errorf("found %q, want %q", found, want)
	}
}

// commitsNaming is the commits of the range that hold one of names in their
// message, in a line they add or in the path of a file they add or change.
func commitsNaming(root, commits string, names []string) ([]string, error) {
	ids, err := git.Run(root, "rev-list", commits)
	if err != nil {
		return nil, err
	}
	var found []string
	for _, id := range strings.Fields(ids) {
		message, err := git.Run(root, "show", "--no-patch", "--format=%B", id)
		if err != nil {
			return nil, err
		}
		paths, err := git.Run(root, "diff-tree", "--root", "-m", "-r", "-z", "--no-commit-id", "--name-only", "--no-renames", "--diff-filter=d", id)
		if err != nil {
			return nil, err
		}
		patch, err := git.Run(root, "show", "-m", "--format=", "--no-renames", "--text", "--unified=0", id)
		if err != nil {
			return nil, err
		}
		added := slices.DeleteFunc(strings.Split(patch, "\n"), func(line string) bool { return !strings.HasPrefix(line, "+") })
		if namesOne(message, names) || namesOne(paths, names) || namesOne(strings.Join(added, "\n"), names) {
			found = append(found, "commit "+id)
		}
	}
	return found, nil
}

// trackedNaming is where the files git tracks under root hold one of names, in
// their text or their own path. It never says the name: CI's log is public.
func trackedNaming(root string, names []string) ([]string, error) {
	files, err := git.Run(root, "ls-files", "-z")
	if err != nil {
		return nil, err
	}
	unstaged, err := git.Run(root, "diff", "--name-only", "-z")
	if err != nil {
		return nil, err
	}
	var found []string
	search := func(file, text, as string) {
		for n, line := range strings.Split(text, "\n") {
			if namesOne(line, names) {
				found = append(found, fmt.Sprintf("%s:%d%s", file, n+1, as))
			}
		}
	}
	for i, file := range strings.Split(strings.TrimSuffix(files, "\x00"), "\x00") {
		if namesOne(file, names) {
			found = append(found, fmt.Sprintf("the path `git ls-files | sed -n %dp` prints", i+1))
			continue
		}
		if slices.Contains(strings.Split(unstaged, "\x00"), file) {
			staged, err := git.Run(root, "cat-file", "blob", ":"+file)
			if err != nil {
				return nil, err
			}
			search(file, staged, " as staged")
		}
		text, err := trackedText(filepath.Join(root, file))
		if errors.Is(err, fs.ErrNotExist) {
			continue // deleted here and not committed yet
		}
		if err != nil {
			return nil, err
		}
		search(file, text, "")
	}
	return found, nil
}

// trackedText is what git keeps of the file: a symlink's target, not the file
// it points to.
func trackedText(path string) (string, error) {
	if to, err := os.Readlink(path); err == nil {
		return to, nil
	}
	data, err := os.ReadFile(path)
	return string(data), err
}

func namesOne(text string, names []string) bool {
	text = strings.ToLower(text)
	return slices.ContainsFunc(names, func(name string) bool { return strings.Contains(text, name) })
}

// Twenty commands in one flat list is a list nobody reads. Cobra groups them
// if every command says which group it is in.
func TestEveryCommandIsInAGroup(t *testing.T) {
	root := newRootCmd()
	groups := map[string]bool{}
	for _, g := range root.Groups() {
		groups[g.ID] = true
	}
	if len(groups) == 0 {
		t.Fatal("the root command declares no groups")
	}
	for _, c := range root.Commands() {
		if c.Hidden || c.Name() == "help" || c.Name() == "completion" {
			continue
		}
		if c.GroupID == "" {
			t.Errorf("%q is in no group", c.CommandPath())
			continue
		}
		if !groups[c.GroupID] {
			t.Errorf("%q is in group %q, which the root does not declare",
				c.CommandPath(), c.GroupID)
		}
	}
}
