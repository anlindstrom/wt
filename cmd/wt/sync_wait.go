package main

import (
	"time"

	"github.com/anlindstrom/wt/internal/commands/kit"
	"github.com/anlindstrom/wt/internal/commands/syncwait"
	"github.com/spf13/cobra"
)

func newSyncWaitCmd() *cobra.Command {
	var timeout string
	var last bool
	wait := &cobra.Command{
		Use:   "wait [<work>]",
		Short: "Wait for the run in a worktree to end, showing what it prints",
		Long: "Follow the run in <work> (the worktree you are in by default) until it\n" +
			"ends: print what it printed, from its start and then as it goes (the\n" +
			"checks, the steps, the stops, the timing summary), and exit with the\n" +
			"code the run exits with. For a run in the background: a command in an\n" +
			"agent's shell is cut off after about ten minutes, and a rebase takes longer.\n\n" +
			"A run keeps a copy of what it prints under the repository's .git\n" +
			"(wt-sync-logs/), and each worktree it works in names that copy: one given\n" +
			"on the command line from before the fetch, one a run with nothing named\n" +
			"picks from before its question. wt up and wt sync rebase, steps and\n" +
			"resume keep one; a look, wt sync undo, push and fixup, the keeper and a\n" +
			"rebase across repositories do not. A wait only reads: it takes no lock\n" +
			"and writes nothing, and ending it leaves the run as it is.\n\n" +
			"The wait follows the run that holds the worktree's lock; with none, the\n" +
			"run about to take it, so a run refused before its lock ends the wait\n" +
			"with its own refusal; else the one that let it go and still runs, at\n" +
			"another worktree or its push question. When another run takes the lock\n" +
			"meanwhile, the wait says so and follows that one.\n\n" +
			"A run that ended before the wait began is not followed: it is the last\n" +
			"run the worktree saw, not the one you started. The wait says when that\n" +
			"run ended and with what code, or that <work> has seen none, and holds on\n" +
			"for a run to start there: for as long as --timeout allows, for a minute\n" +
			"without one. With none by then it exits 1. --last prints the ended\n" +
			"run's log at once and exits with its code.\n\n" +
			"Exit: the run's code (0, or 1 for a refusal, a handover or a failure,\n" +
			"with a line pointing at wt sync resume when it left a plan; 130 for\n" +
			"Ctrl-C, 143 for SIGTERM); 124 when --timeout passed with the run still\n" +
			"going (a run that has ended always exits with its own code: when the\n" +
			"timeout passes while the last of its log is still printing, the rest is\n" +
			"left unprinted); 1 when no run started in <work> while the wait held on\n" +
			"(--last for the one that ended before), when a newer run holds it that\n" +
			"wait cannot follow, or when the run ended without saying how (killed, or\n" +
			"a crash: wt sync doctor).",
		Example: "  wt sync rebase tmp/stack --stack --yes > run.log 2>&1 &  # in the background\n" +
			"  wt sync wait tmp/stack --timeout 9m   # shows progress; 124: run again\n" +
			"  wt sync wait                          # the worktree you are in\n" +
			"  wt sync wait tmp/stack && wt sync tmp/stack  # then look at the line\n" +
			"  wt sync wait tmp/stack --last         # the run that already ended: its log, its code",
		Args:              cobra.MaximumNArgs(1),
		ValidArgsFunction: completeWork,
		RunE: func(cmd *cobra.Command, args []string) error {
			opts := syncwait.Options{Last: last}
			if timeout != "" {
				d, err := time.ParseDuration(timeout)
				if err != nil || d <= 0 {
					return usagef("--timeout takes a Go duration such as 9m or 90s, not %q", timeout)
				}
				opts.Timeout, opts.TimeoutLabel = d, timeout
			}
			work := ""
			if len(args) == 1 {
				work = args[0]
			}
			return withContext(func(cmd *cobra.Command, _ []string, ctx *kit.Context) error {
				return syncwait.Wait(ctx, work, opts, cmd.OutOrStdout())
			})(cmd, args)
		},
	}
	wait.Flags().StringVar(&timeout, "timeout", "", "stop waiting after this long (a Go duration, 9m) and exit 124, the run untouched; none waits for the end, and a minute for a run to start")
	wait.Flags().BoolVar(&last, "last", false, "follow the last run even though it ended before this wait began: print its log, exit with its code")
	return wait
}
