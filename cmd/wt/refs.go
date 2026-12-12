package main

import (
	"github.com/spf13/cobra"

	"github.com/anlindstrom/wt/internal/commands/refs"
)

func newRefsCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "refs",
		Short: "Sweep backup branches and tags aside, and bring them back",
		Long: "Backup branches and tags pile up: git branch backup/x before a rebase,\n" +
			"a safety tag before a risky merge. wt refs sweep moves the ones nothing\n" +
			"needs any more to pins under refs/wt-swept/<run>/, one run at a time;\n" +
			"wt refs swept lists the runs, wt refs restore <run> puts one back, and\n" +
			"wt refs purge deletes a run's pins for good. Until then nothing is\n" +
			"lost: a pin holds the commits exactly as the ref did.",
		Example: "  wt refs sweep --dry-run       # what would go, and why the rest stays\n" +
			"  wt refs swept                 # the runs there are\n" +
			"  wt refs restore 20260930T091500Z-3f2a  # put one run back",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return cmd.Help()
		},
	}
	cmd.AddCommand(newRefsSweepCmd(), newRefsSweptCmd(), newRefsRestoreCmd(), newRefsPurgeCmd())
	return cmd
}

func newRefsSweepCmd() *cobra.Command {
	var remote, noFetch, yes, dryRun, asJSON bool
	var expect, runID string
	var only []string
	cmd := &cobra.Command{
		Use:   "sweep",
		Short: "Move backup branches and tags nothing needs to pins",
		Long: "Move the backup branches and tags nothing needs any more out of the\n" +
			"way: each goes to a pin under refs/wt-swept/<run>/ and is deleted in\n" +
			"the same step, so it can be put back until wt refs purge deletes it.\n\n" +
			"A backup is a branch or tag whose name matches a pattern. Transient\n" +
			"safety copies are swept: by default safe/* safety/* safe-* safety-*\n" +
			"*-safe *-safety and prefold/* (* matches slashes too);\n" +
			"wt config set ref_sweep_patterns \"...\" replaces them. Deliberate\n" +
			"backups are kept: backup/* backup-* *-backup by default, set with\n" +
			"ref_keep_patterns. Kept ones are listed and never swept, not by age,\n" +
			"not for being contained, not by --only; a name both lists match is\n" +
			"kept, also when your file sets ref_sweep_patterns. Every other\n" +
			"branch, tag and origin/* ref is a container. The plan sorts each\n" +
			"backup:\n" +
			"  contained  a container has its commit: nothing is only on it. Swept\n" +
			"  old        it has commits no container has, and is older than\n" +
			"             ref_sweep_age (14d unless set). Swept\n" +
			"  young      the same, and younger. Left, unless --only names it\n" +
			"  kept       a deliberate backup (ref_keep_patterns), checked out in a\n" +
			"             worktree, held by a rebase or bisect, the branch of a\n" +
			"             worktree moved to a folder, trunk or a long-lived branch\n\n" +
			"Age is when the branch was made, from the first entry of its reflog:\n" +
			"a backup of a three-week-old branch taken this morning is young. An\n" +
			"annotated tag's age is its tagger date; anything else, its commit's.\n\n" +
			"--remote also sweeps origin's backups (from ls-remote), and only the\n" +
			"ones origin's own branches and tags contain. A branch with an open pull\n" +
			"request is kept, since deleting it closes the pull request, and so is\n" +
			"every branch when GitHub cannot be asked. Each is fetched into its pin\n" +
			"first and deleted with a push leased on the commit the plan read. All\n" +
			"of it goes through one URL: origin must fetch from and push to the\n" +
			"same one, with no password or token in it.\n\n" +
			"Before anything moves, the run records its id, time and origin in\n" +
			"refs/wt-swept/<run>/meta. --run-id <id> names the run instead of the\n" +
			"id wt would mint; one that has refs already refuses.\n\n" +
			"It fetches origin first; --no-fetch uses origin as last fetched. Each\n" +
			"ref is read again right before it moves, and one that moved is kept.\n" +
			"A branch's config is pinned with it. In a terminal it asks once; --yes\n" +
			"skips the question; without a terminal it prints the plan and changes\n" +
			"nothing.\n\n" +
			"--only <id> replaces the selection with the rows named, one id per\n" +
			"flag, as the plan names them: refs/heads/<name>, refs/tags/<name>, or\n" +
			"origin:refs/heads/<name> for origin's. A kept or unknown id refuses\n" +
			"the whole sweep.\n\n" +
			"--json is for a tool. With --dry-run, or without --yes, it prints the\n" +
			"plan as one object on stdout, with a token; with --yes it sweeps and\n" +
			"prints one result object, also when interrupted. --expect <token>\n" +
			"refuses the sweep unless the plan made now has that token; --only does\n" +
			"not change the token. wt schema refs-sweep-plan and wt schema\n" +
			"refs-sweep print the schemas; docs/json.md explains them.",
		Example: "  wt refs sweep --dry-run      # the plan; change nothing\n" +
			"  wt refs sweep --remote --no-fetch --yes  # origin's too, no question\n" +
			"  wt refs sweep --only refs/heads/safe/x --only refs/tags/safe-1\n" +
			"  wt refs sweep --yes --json --expect rs1-0a1b --run-id 20260930T091500Z-3f2a",
		Args:              cobra.NoArgs,
		ValidArgsFunction: cobra.NoFileCompletions,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if expect != "" && (!asJSON || !yes) {
				return usagef("--expect holds a sweep to the plan a tool read: pass it with --yes --json")
			}
			if runID != "" && !yes {
				return usagef("--run-id names a run that moves refs: pass it with --yes")
			}
			opts := refs.Options{Remote: remote, NoFetch: noFetch, DryRun: dryRun, Yes: yes, Expect: expect,
				RunID: runID}
			if cmd.Flags().Changed("only") {
				opts.Only = append([]string{}, only...)
			}
			out, progress := cmd.OutOrStdout(), cmd.ErrOrStderr()
			ctx, err := openContext(progress)
			if asJSON && !yes {
				if err != nil {
					refs.SweepPlanFailed(out, err)
					return err
				}
				return refs.SweepPlanJSON(ctx, opts, out, progress)
			}
			if asJSON {
				opts.Journal = refs.NewRefsJournal(out)
				if err != nil {
					opts.Journal.Fail(err)
					return err
				}
				return refs.Sweep(ctx, opts, progress)
			}
			if err != nil {
				return err
			}
			if !yes && !dryRun && canAsk(cmd) {
				p := newPrompter(cmd.InOrStdin(), out)
				opts.Confirm = func(refs.Plan) bool { return p.yesNo("Sweep these refs?", false) }
			}
			return refs.Sweep(ctx, opts, out)
		},
	}
	cmd.Flags().BoolVar(&remote, "remote", false, "sweep origin's backups too")
	cmd.Flags().StringArrayVar(&only, "only", nil, "sweep only this id (repeat for more)")
	cmd.Flags().BoolVar(&noFetch, "no-fetch", false, "compare with origin as last fetched")
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "sweep without asking")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "print the plan and change nothing")
	cmd.Flags().BoolVar(&asJSON, "json", false, "print the plan, or with --yes the result, as JSON")
	cmd.Flags().StringVar(&expect, "expect", "", "sweep only if the plan still has this token")
	cmd.Flags().StringVar(&runID, "run-id", "", "name the run this id instead of minting one")
	cmd.MarkFlagsMutuallyExclusive("yes", "dry-run")
	return cmd
}

func newRefsSweptCmd() *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "swept",
		Short: "List the runs of wt refs sweep whose pins are still there",
		Long: "List every run of wt refs sweep whose pins are still under\n" +
			"refs/wt-swept/, oldest first, with each ref it moved and the object\n" +
			"its pin holds. It changes nothing. --json prints one object; wt schema\n" +
			"refs-swept prints its schema.",
		Example: "  wt refs swept         # the runs, and what each moved\n" +
			"  wt refs swept --json  # the same, for a tool",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx, err := openContext(cmd.ErrOrStderr())
			if err != nil && !asJSON {
				return err
			}
			return refs.Swept(ctx, asJSON, cmd.OutOrStdout())
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "print the runs as JSON")
	return cmd
}

func newRefsRestoreCmd() *cobra.Command {
	var yes, dryRun, asJSON bool
	var expect string
	var only []string
	cmd := &cobra.Command{
		Use:   "restore <runId>",
		Short: "Put back what one run of wt refs sweep moved",
		Long: "Put back the refs one run of wt refs sweep moved: each is made again at\n" +
			"the object its pin holds, a branch with the config it had (upstream,\n" +
			"push destination), and then the pin goes. Config set for the branch\n" +
			"since the sweep stays. A name that holds something else now, or whose\n" +
			"ref is broken, is left alone and the plan says so; one already back at\n" +
			"that object loses its pin. origin's refs are pushed back, leased on\n" +
			"the name being free there, and the pin goes only once origin is read\n" +
			"back holding it; a remote ref goes back only while origin resolves to\n" +
			"the URL the run recorded. Once every pin of a run is restored, nothing\n" +
			"of it is left under refs/wt-swept/.\n\n" +
			"--only <id> restores just the rows named, one id per flag; an id the\n" +
			"run does not have, or one the plan leaves alone, refuses the lot. In a\n" +
			"terminal it asks once; --yes skips the question.\n\n" +
			"--json is for a tool: without --yes it prints the plan and a token,\n" +
			"with --yes the result, one object on stdout; --expect <token> refuses\n" +
			"unless the plan made now has that token. wt schema refs-restore-plan\n" +
			"and wt schema refs-restore print the schemas.",
		Example: "  wt refs restore 20260930T091500Z-3f2a --dry-run  # what goes back\n" +
			"  wt refs restore 20260930T091500Z-3f2a --yes\n" +
			"  wt refs restore 20260930T091500Z-3f2a --only refs/heads/backup/x --yes\n" +
			"  wt refs restore 20260930T091500Z-3f2a --yes --json --expect rr1-0123abcd",
		Args: needArgs(1, "<runId>", "wt refs restore 20260930T091500Z-3f2a"),
		RunE: func(cmd *cobra.Command, args []string) error {
			if expect != "" && (!asJSON || !yes) {
				return usagef("--expect holds a restore to the plan a tool read: pass it with --yes --json")
			}
			opts := refs.RestoreRefsOptions{DryRun: dryRun, Yes: yes, Expect: expect}
			if cmd.Flags().Changed("only") {
				opts.Only = append([]string{}, only...)
			}
			out, progress := cmd.OutOrStdout(), cmd.ErrOrStderr()
			ctx, err := openContext(progress)
			if asJSON && !yes {
				if err != nil {
					ctx = nil
				}
				return refs.RestoreRefsPlanJSON(ctx, args[0], opts.Only, out, progress)
			}
			if asJSON {
				opts.Journal = refs.NewRefsRestoreJournal(out, args[0])
				if err != nil {
					opts.Journal.Fail(err)
					return err
				}
				return refs.RestoreRefs(ctx, args[0], opts, progress)
			}
			if err != nil {
				return err
			}
			if !yes && !dryRun && canAsk(cmd) {
				p := newPrompter(cmd.InOrStdin(), out)
				opts.Confirm = func(refs.RestoreRefsPlan) bool { return p.yesNo("Restore these refs?", false) }
			}
			return refs.RestoreRefs(ctx, args[0], opts, out)
		},
	}
	cmd.Flags().StringArrayVar(&only, "only", nil, "restore only this id (repeat for more)")
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "restore without asking")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "print the plan and change nothing")
	cmd.Flags().BoolVar(&asJSON, "json", false, "print the plan, or with --yes the result, as JSON")
	cmd.Flags().StringVar(&expect, "expect", "", "restore only if the plan still has this token")
	cmd.MarkFlagsMutuallyExclusive("yes", "dry-run")
	return cmd
}

func newRefsPurgeCmd() *cobra.Command {
	var yes, dryRun, asJSON bool
	var expect, olderThan string
	cmd := &cobra.Command{
		Use:   "purge (<runId>... | --older-than <age>)",
		Short: "Delete the pins of runs of wt refs sweep for good",
		Long: "Delete, for good, the pins of the runs named, or of every run older\n" +
			"than --older-than (14d, 2w, 36h), by when the run began. Each\n" +
			"pin goes only while it holds the object the plan read. Once a pin is\n" +
			"gone, the commits nothing else holds are unreachable and git gc takes\n" +
			"them; the plan counts them.\n\n" +
			"A run is named by its id, as wt refs swept lists it. A worktree that\n" +
			"wt remove --move-to moved into a folder is not a run: wt purge <dir>\n" +
			"deletes that.\n\n" +
			"What it would delete is printed first. In a terminal you are asked\n" +
			"once; --yes skips the question, and with no terminal and no --yes it\n" +
			"refuses. --dry-run prints the plan and stops.\n\n" +
			"--json is for a tool: without --yes it prints the plan and a token,\n" +
			"with --yes the result, one object on stdout; --expect <token> refuses\n" +
			"unless the plan made now has that token. wt schema refs-purge-plan and\n" +
			"wt schema refs-purge print the schemas.",
		Example: "  wt refs purge --older-than 30d --dry-run  # what a month's runs hold\n" +
			"  wt refs purge 20260930T091500Z-3f2a --yes\n" +
			"  wt refs purge --older-than 30d --yes --json --expect rp1-0123abcd",
		RunE: func(cmd *cobra.Command, args []string) error {
			if expect != "" && (!asJSON || !yes) {
				return usagef("--expect holds a purge to the plan a tool read: pass it with --yes --json")
			}
			opts := refs.PurgeOptions{RunIDs: args, OlderThan: olderThan, DryRun: dryRun, Yes: yes, Expect: expect}
			out, progress := cmd.OutOrStdout(), cmd.ErrOrStderr()
			ctx, err := openContext(progress)
			if asJSON && !yes {
				if err != nil {
					ctx = nil
				}
				return refs.PurgePlanJSON(ctx, opts, out, progress)
			}
			if asJSON {
				opts.Journal = refs.NewRefsPurgeJournal(out)
				if err != nil {
					opts.Journal.Fail(err)
					return err
				}
				return refs.Purge(ctx, opts, progress)
			}
			if err != nil {
				return err
			}
			if !yes && !dryRun {
				if canAsk(cmd) {
					p := newPrompter(cmd.InOrStdin(), out)
					opts.Confirm = func(refs.PurgePlan) bool { return p.yesNo("Delete them for good?", false) }
				} else {
					opts.NoTerminal = true
				}
			}
			return refs.Purge(ctx, opts, out)
		},
	}
	cmd.Flags().StringVar(&olderThan, "older-than", "", "purge every run older than this age")
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "do not ask for confirmation")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "print what the purge would delete and delete nothing")
	cmd.Flags().BoolVar(&asJSON, "json", false, "print the plan, or with --yes the result, as JSON")
	cmd.Flags().StringVar(&expect, "expect", "", "purge only if the plan still has this token")
	cmd.MarkFlagsMutuallyExclusive("yes", "dry-run")
	return cmd
}
