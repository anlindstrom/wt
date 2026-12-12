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
			"(wt-sync-logs/), and each worktree it locks points at it: wt up and wt\n" +
			"sync rebase, steps and resume write one, a look and a refusal before\n" +
			"any lock do not, and nor does a rebase across repositories. A wait only\n" +
			"reads: it takes no lock and writes nothing, and ending it leaves the run\n" +
			"as it is.\n\n" +
			"A run that ended before the wait began is not followed: it is the last\n" +
			"run the worktree saw, and the one you started fetches and asks before\n" +
			"its first lock. The wait says when that run ended and with what code,\n" +
			"or that <work> has seen none, and holds on for a run to take a lock\n" +
			"there: for as long as --timeout allows, for a minute without one. With\n" +
			"none by then (the run ended before any lock, or keeps no log: wt sync\n" +
			"undo, push and fixup, the keeper), it exits 1. --last prints the\n" +
			"ended run's log at once and exits with its code.\n\n" +
			"Exit: the run's code (0, or 1 for a handover or a failure, with a line\n" +
			"pointing at wt sync resume when it left a plan; 130 for Ctrl-C, 143 for\n" +
			"SIGTERM); 124 when --timeout passed with the run still going (a run that\n" +
			"has ended always exits with its own code: when the timeout passes while\n" +
			"the last of its log is still printing, the rest is left unprinted); 1\n" +
			"when no run took a lock in <work> while the wait held on (--last for\n" +
			"the one that ended before), when a\n" +
			"newer run holds it that wait cannot follow, or when the run ended without\n" +
			"saying how (killed, or a crash: wt sync doctor).",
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
	wait.Flags().StringVar(&timeout, "timeout", "", "stop waiting after this long (a Go duration, 9m) and exit 124, the run untouched; none waits for the end, and a minute for a run to take its first lock")
	wait.Flags().BoolVar(&last, "last", false, "follow the last run even though it ended before this wait began: print its log, exit with its code")
	return wait
}
