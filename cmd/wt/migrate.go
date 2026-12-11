package main

import (
	"fmt"
	"io"

	"github.com/spf13/cobra"

	"github.com/anlindstrom/wt/internal/commands/admin"
	"github.com/anlindstrom/wt/internal/commands/kit"
)

func newMigrateCmd() *cobra.Command {
	var opts admin.MigrateOptions
	cmd := &cobra.Command{
		Use:     "migrate <work> [<type>/<name>]",
		Aliases: []string{"move"},
		Short:   "Move a worktree where it belongs, renaming it if you like",
		Long: "Move a worktree to the path this repository's layout gives it.\n\n" +
			"<work> is any of the three things `wt list` prints for it: the work\n" +
			"name, the branch, or the path. Add a destination to change the type, the\n" +
			"name, or both — the branch is renamed to match, because in this layout the\n" +
			"path and the branch are the same words.\n\n" +
			"With no destination the branch decides: one already in the convention\n" +
			"keeps its name, and one outside it (fix/login-crash, or a bare\n" +
			"login-crash) is fitted to the convention.\n\n" +
			"The move is git's own, so commits, stashes, uncommitted changes and\n" +
			"ignored files all travel with it — but tools holding the old absolute\n" +
			"path will not. Use --dry-run first on a worktree carrying work that\n" +
			"matters.\n\n" +
			"A worktree an agent session is working in, idle or busy, is not moved,\n" +
			"nor one whose sessions cannot be listed; the session running wt migrate\n" +
			"does not count. --force moves it anyway. A worktree a wt sync run holds\n" +
			"(its wt-sync.lock is live) is never moved: let the run finish.\n\n" +
			"On macOS the folder it lands in is excluded from Time Machine, as wt\n" +
			"new does.",
		Example: "  wt migrate login-crash                # fit it to the layout\n" +
			"  wt migrate ../myrepo-login-crash      # name it by path instead\n" +
			"  wt migrate fix/login-crash chore/tidy # rename and retype as it moves\n" +
			"  wt migrate login-crash --dry-run      # look first, change nothing\n" +
			"  wt migrate login-crash --force        # move it past an agent session",
		Args:              migrateArgs,
		ValidArgsFunction: completeMigrate,
		RunE: withContext(func(cmd *cobra.Command, args []string, ctx *kit.Context) error {
			dest := ""
			if len(args) > 1 {
				dest = args[1]
			}
			path, err := admin.Migrate(ctx, args[0], dest, opts, cmd.ErrOrStderr())
			return printLine(cmd, path, err)
		}),
	}
	cmd.Flags().BoolVar(&opts.DryRun, "dry-run", false, "show what would happen, change nothing")
	cmd.Flags().BoolVarP(&opts.Force, "force", "f", false, "move it past a session, or sessions that cannot be listed")
	return cmd
}

// migrateArgs takes one worktree and an optional destination, and says so in
// the terms the command's own help uses.
func migrateArgs(_ *cobra.Command, args []string) error {
	switch {
	case len(args) == 0:
		return fmt.Errorf("needs a worktree — for example: wt migrate login-crash, " +
			"or wt migrate fix/login-crash chore/tidy")
	case len(args) > 2:
		return fmt.Errorf("takes a worktree and at most one destination, got %d arguments — "+
			"for example: wt migrate fix/login-crash chore/tidy", len(args))
	}
	return nil
}

// completeMigrate offers the worktrees for the first argument — by work name,
// or by branch for the ones outside the convention, which are the whole point
// of this command — and this repository's types for the second.
func completeMigrate(_ *cobra.Command, args []string, _ string) ([]string, cobra.ShellCompDirective) {
	if len(args) > 1 {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	ctx, err := openContext(io.Discard) // completion says nothing but its candidates
	if err != nil {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	names, err := kit.WorkNames(ctx)
	if err != nil {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	var out []string
	for _, n := range names {
		if n.IsMain || n.Branch == "" {
			continue
		}
		name, work := n.Branch, n.Branch
		if n.Work != "" {
			name, work = n.Type+"/"+n.Work, n.Work
		}
		if len(args) == 0 {
			out = append(out, name)
			continue
		}
		if name != args[0] && n.Branch != args[0] {
			continue
		}
		for _, t := range ctx.Vocab().Words() {
			out = append(out, t+"/"+work)
		}
	}
	return out, cobra.ShellCompDirectiveNoFileComp
}
