package main

import (
	"fmt"

	"github.com/anlindstrom/wt/internal/commands/synccmd"
	"github.com/spf13/cobra"
)

func newSyncFixupCmd() *cobra.Command {
	var opts synccmd.FixupOptions
	fixup := &cobra.Command{
		Use:   "fixup (<rev> | --by-owner [<path>...])",
		Short: "Commit changes as fixups of commits of the line",
		Long: "Commit what is staged in the worktree you stand in as a fixup! of <rev>,\n" +
			"a commit of its line, with a subject that names that commit and no other:\n" +
			"its subject, or its id where other commits share the subject or the\n" +
			"subject selects something else. git commit --fixup writes the subject\n" +
			"even then, and the fold refuses it later.\n\n" +
			"<rev> is read as git reads it here: an id, a branch, a tag, HEAD~2. The\n" +
			"commit holds exactly the staged version; unstaged changes stay. No\n" +
			"commit hook runs: the commit is built from the staged tree, signed when\n" +
			"commit.gpgSign says so, and the branch moves to it in one ref\n" +
			"transaction, only from the commit that was its tip and while HEAD is\n" +
			"still on it, with git's index lock held. A signal ends the command with\n" +
			"the locks let go. Nothing is rebased: the fold is wt sync rebase <work>\n" +
			"--stack --autosquash, and wt sync owner --into says beforehand whether a\n" +
			"change folds.\n\n" +
			"Refused, with nothing committed: nothing staged or unmerged paths; a\n" +
			"rebase, merge, cherry-pick, revert or bisect under way; a run's lock on\n" +
			"the worktree, or git's index.lock; no index, or GIT_INDEX_FILE, GIT_DIR\n" +
			"or another override of it set; no branch checked out, or one that is a\n" +
			"symbolic ref; a <rev> that is not on the line or is\n" +
			"itself a fixup!, squash!, amend! or move! commit; and a commit no fixup\n" +
			"subject selects.\n\n" +
			"--by-owner takes no <rev>: it commits what the worktree changes from the\n" +
			"tip, one fixup! for each commit of the line that owns the changed lines,\n" +
			"in line order, all of them or none. The index must hold the tip's tree,\n" +
			"and takes what is committed. <path>... limits it to the changes under\n" +
			"them, read from the directory you are in, and lists the untracked files\n" +
			"there. A hunk has an owner when the lines it replaces, or for an\n" +
			"insertion the lines on both sides of it, are one commit's (a fixup's\n" +
			"lines are its target's). The rest stays in the worktree, listed with why:\n" +
			"mixed, unowned (trunk's lines), no-lines, new-file, deleted-file,\n" +
			"binary, mode, type, no-subject, does-not-fold, where a later commit\n" +
			"carries the hunk's context, and moving-fold, where a fixup that owns the\n" +
			"lines names its target by a revision from the tip, such as HEAD~2. Each\n" +
			"fixup says whether a fold takes it: folds, or cannot tell and why (a\n" +
			"per-layer step over the file, a check due in the fold, which is not run,\n" +
			"or a run that would refuse it); only folds is promised. Exits 0 when anything is committed, 1 when nothing\n" +
			"is. Refused too when the index differs from HEAD, or a file's\n" +
			"assume-unchanged or skip-worktree mark changes meanwhile. A Ctrl-C or\n" +
			"SIGTERM that comes while the index and the branch are written waits until\n" +
			"both are, and the run then reports what it committed.\n\n" +
			"--dry-run says what would be committed, or why not, and writes nothing\n" +
			"but objects in git's store. --json prints one object on stdout (wt\n" +
			"schema sync-fixup); a refusal exits 1.",
		Example: "  wt sync fixup 1a2b3c4            # after git add\n" +
			"  wt sync fixup HEAD~3 --dry-run    # the subject and the files, nothing written\n" +
			"  wt sync fixup --by-owner --dry-run  # which commit takes which hunk\n" +
			"  wt sync fixup --by-owner gen      # commit the changes under gen",
		Args: func(cmd *cobra.Command, args []string) error {
			if opts.ByOwner {
				return nil
			}
			return cobra.ExactArgs(1)(cmd, args)
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			if opts.ByOwner {
				opts.Paths = args
			} else {
				opts.Rev = args[0]
			}
			ctx, err := openContext(cmd.ErrOrStderr())
			if err != nil {
				return synccmd.RefuseFixup(cmd.OutOrStdout(), opts, err)
			}
			if rev, found := synccmd.RevAmong(ctx, opts.Paths); found {
				return usageError{fmt.Errorf("--by-owner takes paths, not a commit: %s names no file here", rev)}
			}
			opts.Progress = cmd.ErrOrStderr()
			return synccmd.SyncFixup(ctx, opts, cmd.OutOrStdout())
		},
	}
	fixup.Flags().BoolVar(&opts.ByOwner, "by-owner", false, "commit the worktree's changes, each hunk as a fixup of the commit that owns its lines")
	fixup.Flags().BoolVar(&opts.DryRun, "dry-run", false, "say what would be committed, and write nothing")
	fixup.Flags().BoolVar(&opts.JSON, "json", false, "print one result object on stdout")
	return fixup
}
