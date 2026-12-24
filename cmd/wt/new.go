package main

import (
	"io"

	"github.com/spf13/cobra"

	"github.com/anlindstrom/wt/internal/commands/kit"
	"github.com/anlindstrom/wt/internal/commands/provision"
	"github.com/anlindstrom/wt/internal/git"
)

func newNewCmd() *cobra.Command {
	var opts provision.NewOptions
	var asJSON, dryRun bool
	var expect string
	cmd := &cobra.Command{
		Use:   "new <type>/<work>",
		Short: "Create a worktree and its branch, then provision it",
		Long: "Create the branch <type>_wt/<work> from the repository's trunk,\n" +
			"put its worktree at the canonical path, and provision it: developer\n" +
			"config copied in, the repository's provision.sh run, submodules\n" +
			"initialised, build initialised.\n\n" +
			"A bare <work> takes the repository's default type, and a name that\n" +
			"starts with a type carries it: `wt new fix_login-crash` also creates\n" +
			"fix_wt/login-crash.\n\n" +
			"Trunk is fetched from origin first, as wt sync does (--no-fetch cuts\n" +
			"from it as last fetched; --base cuts from what it names, a branch\n" +
			"before a tag of the same name, and fetches nothing). The branch is cut\n" +
			"from whichever of local trunk and origin/<trunk> is newer: local trunk\n" +
			"when it is equal, ahead or diverged (diverged warns, with both counts),\n" +
			"origin/<trunk> when local trunk is behind it. Local trunk is then\n" +
			"fast-forwarded to origin's when no worktree has it checked out, and\n" +
			"left alone, with a line saying so, when one does. A fetch that fails or takes over 45 seconds is said in\n" +
			"one line, and wt new goes on with what was last fetched. A line names\n" +
			"the commit it cut from, and why when that is not local trunk.\n\n" +
			"The path alone goes to stdout, so `cd \"$(wt new fix/login-crash)\"`\n" +
			"works.\n\n" +
			"Where devports is installed and `devports config --json` gives an app a\n" +
			"domain, one line per such app, on stderr, says where its dev\n" +
			"server will be reached once it runs: https://<name>.<domain>, with the\n" +
			"name `devports route name` gives the folder. wt adds no route; the\n" +
			"server's start does. Nothing is printed when devports is missing, fails\n" +
			"or takes over two seconds, or is too old to report domains, and nothing\n" +
			"else about the run changes.\n" +
			"--json carries them as `addresses`.\n\n" +
			"Once you have opted in with `wt config set superset true`, and this\n" +
			"repository is a Superset project with the app running, the new\n" +
			"worktree is also registered there as a workspace. `--no-superset`\n" +
			"skips that once; SUPERSET_REGISTER=off skips it for the repository;\n" +
			"and `--no-setup` skips it too, because registering a new workspace\n" +
			"makes Superset run the project's setup step.\n\n" +
			"On macOS the <repo>_wt folder is excluded from Time Machine, which\n" +
			"covers every worktree in it; `wt config set timemachine false` stops\n" +
			"future exclusions. Folders already excluded stay excluded; to back\n" +
			"them up again, run `tmutil removeexclusion <folder>`.\n" +
			"wt checkout, wt pr checkout, wt adopt, wt setup, wt migrate and\n" +
			"wt restore do the same for the worktree they leave somewhere.\n\n" +
			"--dry-run says what would be created, or why not, and creates nothing;\n" +
			"it fetches trunk too, unless --no-fetch is given, and moves no branch.\n" +
			"For a tool driving wt, --dry-run --json prints that plan as one JSON\n" +
			"object with a token; --json prints one result object on stdout, every\n" +
			"side effect with its own outcome, and the progress on stderr; and\n" +
			"--expect <token> refuses, creating nothing, when the base commit, the\n" +
			"name or the configuration is no longer what the plan showed. wt schema\n" +
			"new-plan and wt schema new print their JSON Schemas; docs/json.md\n" +
			"explains them.",
		Example: "  wt new fix/login-crash                # branch, worktree, provisioning\n" +
			"  wt new login-crash --base v2.1        # default type, cut from a tag\n" +
			"  wt new spike/idea --no-setup --dry-run  # say what it would make\n" +
			"  wt new fix/x --no-fetch               # trunk as last fetched, offline\n" +
			"  wt new spike/idea --no-build --no-cache --no-superset  # skip all three\n" +
			"  wt new fix/x --json --expect 1:0123abcd  # only if the plan still holds",
		Args: needArgs(1, "<type>/<work>", "wt new fix/login-crash"),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runCreate(cmd, args, "new", create{json: asJSON, dryRun: dryRun, expect: expect},
				func(ctx *kit.Context) (string, error) {
					return provision.New(ctx, args[0], opts, cmd.ErrOrStderr())
				},
				func(ctx *kit.Context, w io.Writer) error {
					return provision.NewDryRun(ctx, args[0], opts, w)
				},
				func(ctx *kit.Context, w io.Writer) error {
					return provision.NewPlanJSON(ctx, args[0], opts, w)
				},
				func(ctx *kit.Context, j *provision.CreateJournal, w io.Writer) error {
					return provision.NewJSON(ctx, args[0], opts, expect, j, w)
				})
		},
	}
	cmd.Flags().StringVar(&opts.Base, "base", "", "branch or commit to cut from (default: trunk, or origin/<trunk> when local trunk is behind it)")
	cmd.Flags().BoolVar(&opts.NoFetch, "no-fetch", false, "cut from trunk as last fetched: fetch nothing")
	addProvisionFlags(cmd, &opts.SkipBuild, &opts.NoCache, &opts.NoSetup, &opts.NoSuperset)
	addCreateFlags(cmd, &asJSON, &dryRun, &expect)
	return cmd
}

// create is how a worktree-creating command was asked to report.
type create struct {
	json, dryRun bool
	expect       string
}

// addCreateFlags declares --dry-run, --json and --expect for `wt new` and
// `wt checkout`.
func addCreateFlags(cmd *cobra.Command, asJSON, dryRun *bool, expect *string) {
	cmd.Flags().BoolVar(dryRun, "dry-run", false, "say what would be created, and create nothing")
	cmd.Flags().BoolVar(asJSON, "json", false, "print one JSON object on stdout, the progress on stderr")
	cmd.Flags().StringVar(expect, "expect", "", "refuse unless the plan still matches this token from --dry-run --json")
}

// runCreate routes `wt new` and `wt checkout` by how they were asked to
// report. Without --json and --dry-run the run is exactly what it always was,
// and its path alone goes to stdout so `cd "$(wt new ...)"` works. With
// --json the repository is opened leniently, so a missing configuration is a
// problem the plan names rather than an error with no object.
func runCreate(cmd *cobra.Command, args []string, command string, how create,
	run func(*kit.Context) (string, error),
	dry func(*kit.Context, io.Writer) error,
	plan func(*kit.Context, io.Writer) error,
	result func(*kit.Context, *provision.CreateJournal, io.Writer) error,
) error {
	switch {
	case cmd.Flags().Changed("expect") && (!how.json || how.dryRun):
		return usagef("--expect goes with --json, on the run that creates the worktree")
	case !how.json && how.dryRun:
		return withContext(func(cmd *cobra.Command, _ []string, ctx *kit.Context) error {
			return dry(ctx, cmd.OutOrStdout())
		})(cmd, args)
	case !how.json:
		return withContext(func(cmd *cobra.Command, _ []string, ctx *kit.Context) error {
			path, err := run(ctx)
			return printLine(cmd, path, err)
		})(cmd, args)
	}
	stdout, stderr := cmd.OutOrStdout(), cmd.ErrOrStderr()
	var j *provision.CreateJournal
	if !how.dryRun {
		j = provision.NewCreateJournal(stdout, command)
		defer kit.WatchJournal(j, stderr)()
	}
	cwd, err := git.StartDir()
	if err == nil && cmd.Flags().Changed("expect") && how.expect == "" {
		err = usagef("--expect needs the token from --dry-run --json")
	}
	var ctx *kit.Context
	if err == nil {
		if ctx = kit.OpenLenient(cwd, stderr); ctx == nil {
			err = kit.ErrNotInRepo
		}
	}
	if err != nil {
		if j != nil {
			j.Fail(err)
		}
		return err
	}
	ctx.WarnTo(stderr)
	if how.dryRun {
		return plan(ctx, stdout)
	}
	return result(ctx, j, stderr)
}
