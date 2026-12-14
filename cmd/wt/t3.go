package main

import (
	"github.com/spf13/cobra"

	"github.com/anlindstrom/wt/internal/commands/admin"
	"github.com/anlindstrom/wt/internal/commands/kit"
)

func newT3Cmd() *cobra.Command {
	t3 := &cobra.Command{
		Use:   "t3",
		Short: "Have T3 Code make this repository's worktrees through wt",
		Long: "T3 Code makes the worktree of a new thread itself, unless the project's\n" +
			"t3.json names a command for it. `wt t3 enable` names wt: the branch is\n" +
			"then cut from a fetched trunk as wt new cuts it, and the worktree is\n" +
			"provisioned. T3 still chooses the path and the branch name, and removes\n" +
			"the worktree; wt sweep clears the merged branches it leaves.\n\n" +
			"wt doctor says which of the two a repository has.",
		Example: "  wt t3 enable   # then approve the command in T3 Code\n" +
			"  wt t3 disable  # back to T3 Code's own worktrees",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error { return cmd.Help() },
	}
	t3.AddCommand(
		&cobra.Command{
			Use:   "enable",
			Short: "Write the t3.json that has T3 Code run wt",
			Long: "Write t3.json in the main checkout, naming `wt hook t3-create` as the\n" +
				"command that makes a thread's worktree. The file is kept out of git, in\n" +
				"the repository's own info/exclude: T3 makes no worktree at all where the\n" +
				"command cannot run, so a committed one would stop everyone without wt.\n" +
				"A t3.json that is there already is left alone, and what to add is said.\n\n" +
				"T3 Code runs the command only once you have approved it there, per\n" +
				"project and machine. An agent can have it run only from a thread in Full\n" +
				"access.",
			Example: "  wt t3 enable  # for the repository you are in",
			Args:    cobra.NoArgs,
			RunE: withContext(func(cmd *cobra.Command, _ []string, ctx *kit.Context) error {
				return admin.T3Enable(ctx, cmd.OutOrStdout())
			}),
		},
		&cobra.Command{
			Use:   "disable",
			Short: "Remove the t3.json wt wrote",
			Long: "Remove the t3.json `wt t3 enable` wrote, and its line in the\n" +
				"repository's info/exclude. One that was changed since is left alone.\n" +
				"Worktrees that exist stay.",
			Example: "  wt t3 disable  # T3 Code makes its own worktrees again",
			Args:    cobra.NoArgs,
			RunE: withContext(func(cmd *cobra.Command, _ []string, ctx *kit.Context) error {
				return admin.T3Disable(ctx, cmd.OutOrStdout())
			}),
		},
	)
	return t3
}
