package main

import (
	"os"

	"github.com/spf13/cobra"

	"github.com/anlindstrom/wt/internal/commands/admin"
	"github.com/anlindstrom/wt/internal/commands/kit"
	"github.com/anlindstrom/wt/internal/commands/provision"
)

func newHookCmd() *cobra.Command {
	hook := &cobra.Command{
		Use:   "hook",
		Short: "Event handlers for editors and agents",
		Long: "Handlers a harness calls, not a person: they go through the same steps\n" +
			"as wt new and wt remove, so a worktree an agent makes is provisioned\n" +
			"and one it drops keeps its unmerged branch. Claude Code's read one JSON\n" +
			"object on stdin; T3 Code's reads the T3_* variables T3 sets.",
		Example: "  wt hook claude-create <<< '{\"name\":\"fix/login-crash\"}'\n" +
			"  wt hook claude-remove <<< '{\"name\":\"login-crash\"}'",
		Hidden: true,
	}
	hook.AddCommand(
		&cobra.Command{
			Use:   "claude-create",
			Short: "Claude Code WorktreeCreate handler (JSON on stdin)",
			Long: "Create and provision a worktree for a harness. Reads {\"name\": ...}\n" +
				"on stdin and prints the absolute path, and nothing else, on stdout.",
			Example: "  wt hook claude-create <<< '{\"name\":\"fix/login-crash\"}'",
			Args:    cobra.NoArgs,
			RunE: withContext(func(cmd *cobra.Command, _ []string, ctx *kit.Context) error {
				return admin.HookCreate(ctx, cmd.InOrStdin(), cmd.OutOrStdout(), cmd.ErrOrStderr())
			}),
		},
		&cobra.Command{
			Use:   "claude-remove",
			Short: "Claude Code WorktreeRemove handler (JSON on stdin)",
			Long: "Remove a worktree for a harness, through the same merge check as\n" +
				"`wt remove`. Reads {\"path\": ...} or {\"name\": ...} on stdin, never\n" +
				"asks, and writes nothing to stdout.",
			Example: "  wt hook claude-remove <<< '{\"path\":\"/abs/path/to/worktree\"}'\n" +
				"  wt hook claude-remove <<< '{\"name\":\"login-crash\"}'",
			Args: cobra.NoArgs,
			RunE: withContext(func(cmd *cobra.Command, _ []string, ctx *kit.Context) error {
				return admin.HookRemove(ctx, cmd.InOrStdin(), cmd.ErrOrStderr())
			}),
		},
		&cobra.Command{
			Use:   "t3-create",
			Short: "T3 Code worktreeLayout create command (T3_* environment)",
			Long: "Make the checkout of a T3 Code worktree thread, at the path and on the\n" +
				"branch T3 names in T3_WORKTREE_PROJECT_PATH and T3_WORKTREE_BRANCH. A\n" +
				"new branch is cut from T3_WORKTREE_BASE as wt new cuts from trunk: the\n" +
				"branch is fetched, and the newer of the local one and origin's is taken.\n" +
				"A branch that exists is checked out as it is, so T3 can run this again\n" +
				"when the folder went missing.\n\n" +
				"Provisioning is left to T3's setup script when that is `wt setup`, and\n" +
				"done here otherwise, and whenever T3 rebuilds a folder.\n\n" +
				"`wt t3 enable` puts this command in the repository's t3.json.",
			Example: "  wt hook t3-create  # T3 Code runs it, in the project's folder",
			Args:    cobra.NoArgs,
			RunE: withContext(func(cmd *cobra.Command, _ []string, ctx *kit.Context) error {
				req, err := provision.T3RequestFromEnv(os.Getenv)
				if err != nil {
					return err
				}
				return provision.T3Create(ctx, req, cmd.ErrOrStderr())
			}),
		},
	)
	return hook
}
