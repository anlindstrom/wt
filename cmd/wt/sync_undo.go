package main

import (
	"github.com/anlindstrom/wt/internal/commands/kit"
	"github.com/anlindstrom/wt/internal/commands/syncfix"
	"github.com/anlindstrom/wt/internal/commands/syncrun"
	"github.com/spf13/cobra"
)

func newSyncUndoCmd() *cobra.Command {
	var force, yes bool
	var form jsonForm
	undo := &cobra.Command{
		Use:   "undo <work>",
		Short: "Put back every ref the last run on this worktree moved",
		Long: "Find the newest run that touched this worktree's branch and reset every\n" +
			"branch that run rewrote back to its safety ref, restoring a stack as a\n" +
			"whole rather than one branch at a time. A rebase wt sync rebase handed over\n" +
			"is aborted and its plan file removed, which puts that branch back. After\n" +
			"wt sync rebase --stack it puts back the line and every layer the run\n" +
			"moved, with the worktrees that moved with them; a layer the run held is\n" +
			"not part of it, whatever its worktree holds now. A branch of the run that\n" +
			"was deleted since stays deleted: undo puts back the others and prints the\n" +
			"git branch command that brings it back.\n\n" +
			"Refused, and nothing undone: a checkout involved is dirty, has a busy\n" +
			"agent session in it, or is mid-rebase with no handover from wt sync rebase; a\n" +
			"branch that has moved since the run, whose commits the reset would\n" +
			"discard (--force pins those at a fresh safety ref and rewinds anyway); a\n" +
			"branch with a later run, which --force does not override: the refusal says\n" +
			"how to finish the earlier run or give it up by hand. Nothing is aborted\n" +
			"until every branch has passed, and every abort runs before any branch is\n" +
			"reset. If it stops partway it reports what it did put back; a handover\n" +
			"aborted but not rewound says where the branch still is. The error then\n" +
			"names the command that goes on, and the plan file stays until every branch\n" +
			"is back. A branch already restored is reported at its old tip.\n\n" +
			"From a --stack --edit run's edit stop, or any stop after it, the commits\n" +
			"the abort discards are what you made of the edited commit and the line\n" +
			"replayed onto it: they are kept under a fresh safety ref, which the line\n" +
			"put back names, without --force. A commit made by hand at a later stop\n" +
			"is refused as at any other.\n\n" +
			"An agent session idle in a checkout is named and you are asked first\n" +
			"(--yes skips; with no terminal it goes ahead), and each branch put back\n" +
			"under one ends with a wt: line to pass on to it. The session wt itself\n" +
			"runs under is not counted.\n\n" +
			"--json prints one result object on stdout and the rest on stderr, as\n" +
			"wt sync rebase --json does: a summary, or every row with --full.",
		Example: "  wt sync undo login-crash            # back to the safety refs\n" +
			"  wt sync undo login-crash --force    # even if the branch moved since\n" +
			"  wt sync undo login-crash --yes      # without asking about an idle session\n" +
			"  wt sync undo login-crash --json     # the result as one JSON object",
		Args:              cobra.ExactArgs(1),
		ValidArgsFunction: completeWork,
		RunE: func(cmd *cobra.Command, args []string) error {
			return withVerbContext(cmd, args, undoVerb, form, func(ctx *kit.Context, j *syncrun.RunJournal) error {
				return syncUndo(cmd, args[0], ctx, force, yes, j)
			})
		},
	}
	undo.Flags().BoolVarP(&force, "force", "f", false, "undo a branch that has moved since the run, pinning its tip first")
	undo.Flags().BoolVarP(&yes, "yes", "y", false, "do not ask first when a session is idle in a checkout")
	form.addFlags(undo, "print one result object on stdout, the rest on stderr")
	return undo
}

// syncUndo is wt sync undo.
func syncUndo(cmd *cobra.Command, work string, ctx *kit.Context, force, yes bool, j *syncrun.RunJournal) error {
	opts := syncfix.UndoOptions{Force: force, Journal: j}
	if canAsk(cmd) && !yes {
		opts.Confirm = confirmAsk(newPrompter(cmd.InOrStdin(), cmd.OutOrStdout()), "undo")
	}
	return syncfix.SyncUndo(ctx, work, opts, cmd.OutOrStdout())
}
