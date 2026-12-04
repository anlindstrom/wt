package main

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/anlindstrom/wt/internal/commands/kit"
)

func newFindCmd() *cobra.Command {
	var all, forShell bool
	cmd := &cobra.Command{
		Use:   "find <pattern>",
		Short: "Resolve a worktree by fuzzy name, across repositories",
		Long: "Resolve a fuzzy pattern to a worktree path. The current repository is\n" +
			"searched first and wins ties, but a weak local match still lets other\n" +
			"repositories under your roots compete (wt repos lists them).\n\n" +
			"find is the fuzzy one, for a person typing part of a name; wt cd and wt\n" +
			"exec go through it. wt path is exact and stays in this repository, for\n" +
			"a script, and also says where work that does not exist yet would go.\n\n" +
			"Prints one path. When several candidates tie, exits non-zero and lists\n" +
			"them on stderr, so nothing runs in a worktree you did not mean.\n\n" +
			"A number, 56 or '#56', is first a pull request of the repository you\n" +
			"are in: the worktree on its head branch, found with gh when wt's cache\n" +
			"does not say. One with no worktree fails and names wt pr checkout. A\n" +
			"bare number matches this repository's worktrees by name when there is\n" +
			"no such pull request or GitHub is off or unavailable; '#56' fails\n" +
			"then. A lookup that failed is an error, and no number is ever searched\n" +
			"for in other repositories. Quote '#56': bash reads #56 as a comment.\n\n" +
			"A pattern of \".\" is the worktree you are standing in, the main checkout\n" +
			"included; \"/\" is this repository's main checkout.",
		Example: "  wt find login              # fuzzy match; prints one path\n" +
			"  wt find 56                 # the worktree on pull request 56\n" +
			"  wt find .                  # the worktree you are standing in\n" +
			"  wt find /                  # this repository's main checkout\n" +
			"  wt find login --candidates # every tied candidate, one per line",
		Args: needArgs(1, "<pattern>", "wt find login-crash"),
		RunE: func(cmd *cobra.Command, args []string) error {
			// Not being in a repository is fine: the search falls back to roots.
			// A repository with a broken config is also fine, but must not
			// silently lose repo-first — OpenLenient reports the problem.
			ctx, err := openLenient(cmd.ErrOrStderr())
			if err != nil {
				return err
			}
			matches, err := kit.Find(ctx, args[0])
			if err != nil {
				return err
			}
			switch {
			case len(matches) == 0:
				return fmt.Errorf("no worktree matches %q", args[0])
			case forShell:
				// The count first: a path may hold a newline, or name a
				// folder that is gone, so the shell cannot count for itself.
				// The last line keeps a newline ending a path through the
				// shell's $(…). Among several, one would split a choice.
				for _, m := range matches {
					if len(matches) > 1 && strings.Contains(m.Path, "\n") {
						return fmt.Errorf("%d candidates, and %q holds a newline; name one exactly", len(matches), m.Path)
					}
				}
				fmt.Fprintln(cmd.OutOrStdout(), len(matches))
				for _, m := range matches {
					fmt.Fprintln(cmd.OutOrStdout(), m.Path)
				}
				fmt.Fprintln(cmd.OutOrStdout(), "end")
				return nil
			case all:
				for _, m := range matches {
					fmt.Fprintln(cmd.OutOrStdout(), m.Path)
				}
				return nil
			case len(matches) == 1:
				fmt.Fprintln(cmd.OutOrStdout(), matches[0].Path)
				return nil
			}
			errw := cmd.ErrOrStderr()
			fmt.Fprintf(errw, "wt: %q is ambiguous:\n", args[0])
			for _, m := range matches {
				fmt.Fprintf(errw, "  %-24s %-28s %s\n", m.Work, m.Repo, m.Path)
			}
			return fmt.Errorf("%d candidates", len(matches))
		},
	}
	cmd.Flags().BoolVar(&all, "candidates", false, "print every tied candidate, one per line")
	cmd.Flags().BoolVar(&forShell, "for-shell", false, "print the count, the candidates, then end")
	_ = cmd.Flags().MarkHidden("for-shell")
	return cmd
}
