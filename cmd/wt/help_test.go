package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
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

// Examples are the fastest way to learn what a command can do, so every
// command has some — between two and five, because a wall of them is a manual
// again.
func TestEveryCommandShowsExamples(t *testing.T) {
	for _, c := range reachable(newRootCmd()) {
		lines := exampleLines(c)
		// A command that takes something — an argument or a flag — has more
		// than one way to be used, and help has to show more than one.
		want := 1
		if strings.ContainsAny(c.Use, "<[") || c.Flags().HasAvailableFlags() {
			want = 2
		}
		switch {
		case len(lines) == 0:
			t.Errorf("%q has no Example block", c.CommandPath())
		case len(lines) < want:
			t.Errorf("%q shows %d example(s); show at least %d",
				c.CommandPath(), len(lines), want)
		case len(lines) > 5:
			t.Errorf("%q shows %d examples; keep it to 5", c.CommandPath(), len(lines))
		}
	}
}

// An example is a line you can paste into a shell, indented the way cobra
// indents everything else, and short enough not to wrap in an 80-column
// terminal.
func TestEveryExampleIsAPastableLine(t *testing.T) {
	for _, c := range reachable(newRootCmd()) {
		for _, line := range exampleLines(c) {
			if !strings.HasPrefix(line, "  wt ") {
				t.Errorf("%q: example is not a `wt` invocation: %q", c.CommandPath(), line)
			}
			if len(line) > 79 {
				t.Errorf("%q: example wraps at 80 columns (%d): %q",
					c.CommandPath(), len(line), line)
			}
		}
	}
}

// A flag nobody shows in use is a flag nobody finds. The flag list says what
// exists; the examples say what it is for. A flag named after a subcommand, or
// one a subcommand declares too, is that verb spelled on the parent
// (wt sync <work> --rebase --push), and the verb's examples may show it, but only
// on a line spelled the parent's way: wt sync undo login-crash --force shows
// undo's --force, not wt sync's.
func TestEveryFlagAppearsInAnExample(t *testing.T) {
	for _, c := range reachable(newRootCmd()) {
		c.Flags().VisitAll(func(f *pflag.Flag) {
			if f.Hidden || f.Name == "help" {
				return
			}
			shown := strings.Contains(c.Example, "--"+f.Name)
			for _, sub := range c.Commands() {
				if sub.Name() != f.Name && sub.Flags().Lookup(f.Name) == nil {
					continue
				}
				for _, line := range exampleLines(sub) {
					line = strings.TrimSpace(line)
					if !strings.HasPrefix(line, sub.CommandPath()+" ") && strings.Contains(line, "--"+f.Name) {
						shown = true
					}
				}
			}
			if !shown {
				t.Errorf("%q: no example uses --%s", c.CommandPath(), f.Name)
			}
		})
	}
}

// fleet is names from the real fleet: worktrees, repositories, a Superset id.
var fleet = []string{"apikey", "sidething", "local-otter", "service_stats",
	"cam_acc", "new_client", "jobpush", "work", "a1b2c3d4", "backend_wt",
	"web", "mobile"}

// Help is read by people who have never seen this fleet. Names from it teach
// nothing and date badly.
func TestHelpUsesIllustrativeNames(t *testing.T) {
	for _, c := range reachable(newRootCmd()) {
		text := strings.ToLower(c.Long + "\n" + c.Example + "\n" + c.Short)
		for _, name := range fleet {
			if strings.Contains(text, name) {
				t.Errorf("%q: help names %q from the real fleet", c.CommandPath(), name)
			}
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

// The README and the docs beside it are read by the same people, and their
// examples date the same way.
func TestDocsUseIllustrativeNames(t *testing.T) {
	root := filepath.Join("..", "..")
	docs, err := filepath.Glob(filepath.Join(root, "docs", "*.md"))
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range append([]string{filepath.Join(root, "README.md")}, docs...) {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		rel, _ := filepath.Rel(root, path)
		for i, line := range strings.Split(strings.ToLower(string(data)), "\n") {
			for _, name := range fleet {
				if strings.Contains(line, name) {
					t.Errorf("%s:%d names %q from the real fleet", rel, i+1, name)
				}
			}
		}
	}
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

// Help is read in an 80-column terminal as often as not, and a line that wraps
// there breaks a table or strands a word. Every line --help prints — the
// description, the flag list, the examples — fits in 79.
func TestEveryHelpLineFitsIn79Columns(t *testing.T) {
	for _, c := range reachable(newRootCmd()) {
		var buf bytes.Buffer
		c.SetOut(&buf)
		c.SetErr(&buf)
		if err := c.Help(); err != nil {
			t.Fatalf("%q: %v", c.CommandPath(), err)
		}
		for _, line := range strings.Split(buf.String(), "\n") {
			if n := utf8.RuneCountInString(line); n > 79 {
				t.Errorf("%q: help line is %d columns: %q", c.CommandPath(), n, line)
			}
		}
	}
}
