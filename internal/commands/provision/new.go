// Package provision implements the commands that make a worktree and set it
// up: wt new, checkout, setup, init, config and port, and the Superset
// registration a new worktree gets.
package provision

import (
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/anlindstrom/wt/internal/commands/kit"
	"github.com/anlindstrom/wt/internal/commands/supersetws"
	"github.com/anlindstrom/wt/internal/devports"
	"github.com/anlindstrom/wt/internal/jsonout"
)

// NewOptions controls worktree creation.
type NewOptions struct {
	Base      string
	SkipBuild bool
	NoCache   bool
	NoSetup   bool
	// NoSuperset leaves the worktree out of the Superset desktop app for this
	// one invocation, whatever SUPERSET_REGISTER says.
	NoSuperset bool
	// NoFetch cuts from trunk as last fetched: wt new fetches trunk's remote
	// first unless this is set, or Base names what to cut from.
	NoFetch bool
}

// New creates a branch and its worktree at the canonical path, then provisions
// it. It returns the worktree path so a caller can cd there.
func New(ctx *kit.Context, spec string, opts NewOptions, w io.Writer) (string, error) {
	if err := dotOrRoot(spec); err != nil {
		return "", err
	}
	typ, work, branch, err := kit.ParseWork(ctx, spec)
	if err != nil {
		return "", err
	}
	if taken, err := ctx.Repo.LookupBranch(branch); err != nil {
		return "", fmt.Errorf("cannot tell whether branch %s exists: %w", branch, err)
	} else if taken {
		return "", fmt.Errorf("branch %s already exists", branch)
	}
	path := ctx.Scheme().Dir(typ, work)
	base, from := opts.Base, opts.Base
	if base == "" {
		if line := fetchTrunk(ctx, opts); line != "" {
			fmt.Fprintln(w, line)
		}
		c := chooseTrunkBase(ctx)
		base, from = c.Ref, c.cutFrom()
		if c.Note != "" {
			fmt.Fprintln(w, c.Note)
		}
		bringTrunkUp(ctx, c, w)
	}
	path, err = AddAndProvision(ctx, path, newAdd(ctx, path, branch, base, from, w), opts, w, nil)
	if path != "" {
		for _, a := range devports.Addresses(path) {
			fmt.Fprintln(w, a.URL)
		}
	}
	return path, err
}

// dotOrRoot refuses "." and "/" as a work name. They name a place that
// exists, as everywhere in wt; read as a work name they would make a branch
// called feat_wt/. or a worktree at <repo>_wt/<type>, and the error for
// either is about the wrong thing.
func dotOrRoot(spec string) error {
	switch {
	case kit.IsDot(spec):
		return errors.New(". names the worktree you are in; wt new takes a new <type>/<work>")
	case kit.IsRoot(spec):
		return errors.New("/ names the main checkout; wt new takes a new <type>/<work>")
	}
	return nil
}

// newAdd is wt new's add: the branch cut from from, and its worktree. base
// is what the line says it is cut from: for trunk, from is the commit chosen,
// so a ref of the same name as the shorthand cannot be cut from instead.
func newAdd(ctx *kit.Context, path, branch, base, from string, w io.Writer) func() error {
	return func() error {
		fmt.Fprintf(w, "Creating %s at %s (from %s)\n", branch, path, base)
		return ctx.Repo.AddWorktree(path, branch, from)
	}
}

// AddAndProvision is the tail every worktree-creating command shares: a path
// already taken is refused, add puts the worktree there, and it is provisioned
// unless the caller asked for the checkout alone. add announces what it is
// about to do, because only the caller knows what that is.
//
// Setup is left to default SourceDir to the main checkout, which is what these
// callers each passed it by hand.
//
// The folder is excluded from Time Machine as soon as the worktree is there,
// --no-setup or not: a checkout is rebuildable however far it was set up.
//
// Superset registration runs after Setup, and runs even when Setup reported a
// problem: the worktree is on disk and on its branch either way, which is all
// Superset is told. It cannot change what this returns.
//
// j records each step for --json; it is nil otherwise.
func AddAndProvision(ctx *kit.Context, path string, add func() error, opts NewOptions, w io.Writer, j *CreateJournal) (string, error) {
	// The one line a repository with no configuration gets: which trunk wt
	// took, since that decides what the worktree is cut from.
	if ctx.Config.Detected {
		ctx.Warnf(kit.WarnDetected, "no config file here; on detected defaults (trunk %s) — `wt init` writes one",
			ctx.Config.MainBranch)
	}
	j.start(jsonout.StepWorktree)
	if _, err := os.Stat(path); err == nil {
		err := fmt.Errorf("%s already exists", path)
		j.finish(jsonout.StepWorktree, jsonout.StepFailed, err.Error(), "")
		return "", err
	}
	if err := add(); err != nil {
		j.AddFailed(ctx, path, err)
		if all, listErr := ctx.Repo.Worktrees(); listErr == nil {
			if _, ok := all.ByPath(path); ok {
				kit.ExcludeFromTimeMachine(ctx, path, w)
			}
		}
		return "", err
	}
	j.created(ctx, path)
	kit.ExcludeFromTimeMachine(ctx, path, w)
	// --no-setup is "the checkout, nothing else", and Superset is one of the
	// else: it answers a new workspace by running the project's setup script.
	if opts.NoSetup {
		j.skipSetup("--no-setup")
		return path, nil
	}
	err := setup(ctx, path, SetupOptions{SkipBuild: opts.SkipBuild, NoCache: opts.NoCache}, w, j)
	if opts.NoSuperset {
		j.finish(jsonout.StepSuperset, jsonout.StepSkipped, "--no-superset", "")
		return path, err
	}
	j.start(jsonout.StepSuperset)
	result, reason := supersetws.Register(ctx, path, w)
	j.finish(jsonout.StepSuperset, result, reason, "")
	return path, err
}
