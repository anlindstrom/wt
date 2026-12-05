package main

import (
	"github.com/anlindstrom/wt/internal/commands/synccmd"
	"github.com/anlindstrom/wt/internal/wtsync"
	"github.com/spf13/cobra"
)

func newSyncOrderCmd() *cobra.Command {
	var opts synccmd.OrderOptions
	var before, after string
	order := &cobra.Command{
		Use:   "order <work> <commit> (--before | --after) <commit>",
		Short: "Write an order! commit: move a whole commit of a line",
		Long: "Write the order! commit that moves one whole commit of the line before\n" +
			"or after another, at the top of the line, and nothing else: no file, no\n" +
			"index and no other branch changes, and nothing is rebased. The moved\n" +
			"commit joins the layer of the commit it is moved next to; a line needs no\n" +
			"layer branch. The fold makes\n" +
			"the move, in place on the line's own base: wt sync <work> --stack\n" +
			"--autosquash shows it, and the run it prints makes it.\n\n" +
			"The commit is an empty one, which can also be written by hand:\n\n" +
			"  order! <commit>\n\n" +
			"  Before: <commit>      (or After:)\n\n" +
			"A commit is named by its full id or its whole subject, which must name\n" +
			"one commit of the line.\n\n" +
			"Before the branch moves the line is checked as the fold would take it,\n" +
			"and a move the fold would refuse is not written: one that changes\n" +
			"nothing, leaves a layer with no commit of its own, overlaps another\n" +
			"order! commit, does not merge clean or would end in another tree, or\n" +
			"rewrites commits another branch forks from; or a line with fixup! or\n" +
			"move! commits still to fold.\n\n" +
			"--json prints one object on stdout, for a commit written or refused\n" +
			"(wt schema sync-order); a refusal still exits non-zero.",
		Example: "  wt sync order login 'chore: bump version' --before 'feat: the desk'\n" +
			"  wt sync order login 'feat: refusals' --after 'feat: the desk' --json",
		Args:              cobra.ExactArgs(2),
		ValidArgsFunction: completeWork,
		RunE: func(cmd *cobra.Command, args []string) error {
			switch {
			case (before == "") == (after == ""):
				return usagef("wt sync order needs one of --before and --after, such as: wt sync order %s <commit> --before <commit>", args[0])
			case before != "":
				opts.Place, opts.Anchor = wtsync.PlaceBefore, before
			default:
				opts.Place, opts.Anchor = wtsync.PlaceAfter, after
			}
			opts.Moved = args[1]
			ctx, err := openContext(cmd.ErrOrStderr())
			if err != nil {
				return synccmd.RefuseOrder(cmd.OutOrStdout(), args[0], opts, err)
			}
			return synccmd.SyncOrder(ctx, args[0], opts, cmd.OutOrStdout())
		},
	}
	order.Flags().StringVar(&before, "before", "", "move it before this commit: a full id or its whole subject")
	order.Flags().StringVar(&after, "after", "", "move it after this commit: a full id or its whole subject")
	order.Flags().BoolVar(&opts.JSON, "json", false, "print one result object on stdout")
	return order
}
