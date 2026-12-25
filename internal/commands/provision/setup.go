package provision

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/anlindstrom/wt/internal/commands/kit"
	"github.com/anlindstrom/wt/internal/git"
	"github.com/anlindstrom/wt/internal/jsonout"
	"github.com/anlindstrom/wt/internal/naming"
	"github.com/anlindstrom/wt/internal/repo"
)

// SetupOptions controls provisioning.
type SetupOptions struct {
	// SourceDir is where developer config is copied from; empty means the
	// repository's main checkout.
	SourceDir string
	SkipBuild bool
	// NoCache skips cloning WORKTREE_CACHE_DIRS.
	NoCache bool
	// Source names what ran setup, such as "superset". It is printed, and
	// decides nothing.
	Source string
}

// Setup provisions a worktree: developer config, build caches, the repo's own
// provision.sh, submodules, then build initialisation. The caches come before
// provision.sh and the build so both find them warm.
//
// A build-init failure is reported as a warning and does not fail the command,
// because every agent that provisions a worktree would otherwise start failing
// on a transient dependency problem.
//
// The T3 Code thread it runs in is noted here and not in setup, which `wt new`
// runs for a worktree the thread does not work in.
func Setup(ctx *kit.Context, target string, opts SetupOptions, w io.Writer) error {
	kit.ExcludeFromTimeMachine(ctx, target, w)
	if err := kit.RecordThread(target); err != nil {
		fmt.Fprintf(w, " ! could not note the T3 Code thread this runs in: %v\n", err)
	}
	return setup(ctx, target, opts, w, nil)
}

// setup is Setup, recording each step in j for --json. What it prints does
// not depend on j.
func setup(ctx *kit.Context, target string, opts SetupOptions, w io.Writer, j *CreateJournal) error {
	if opts.Source != "" {
		fmt.Fprintf(w, "Setup run by %s\n", opts.Source)
	}
	src := opts.SourceDir
	if src == "" {
		src = ctx.Repo.MainRoot
	}

	j.start(jsonout.StepConfig)
	if _, err := os.Stat(src); err != nil {
		fmt.Fprintf(w, " - source %s not found; skipping config sync\n", src)
		j.finish(jsonout.StepConfig, jsonout.StepSkipped, "source "+src+" not found", "")
	} else {
		failed := copyConfig(ctx, src, target, w)
		j.finish(jsonout.StepConfig, failedResult(failed), strings.Join(failed, "; "), "")
	}
	j.start(jsonout.StepCache)
	result, reason := cloneCacheDirs(ctx, src, target, opts, w)
	j.finish(jsonout.StepCache, result, reason, "")

	// A failed provision step is reported but does not abort the rest: stopping
	// here would leave a worktree with no submodules and no dependencies
	// either, which is strictly less usable than one that merely lacks
	// secrets. The error still surfaces, so nothing treats this as success.
	j.start(jsonout.StepProvision)
	provisionErr := runProvision(ctx, target, w, j)
	result, reason = stepOutcome(ctx.HasProvisionScript(), "no bin/worktree/provision.sh", provisionErr)
	j.finish(jsonout.StepProvision, result, reason, "")
	j.start(jsonout.StepSubmodules)
	result, reason = stepOutcome(ctx.Repo.HasSubmodules(target), "no .gitmodules", initSubmodules(ctx, target, w))
	j.finish(jsonout.StepSubmodules, result, reason, "")
	j.start(jsonout.StepBuild)
	result, reason = runBuildInit(ctx, target, opts, w, j)
	j.finish(jsonout.StepBuild, result, reason, "")

	if provisionErr != nil {
		fmt.Fprintln(w, "")
		fmt.Fprintf(w, "! %v\n", provisionErr)
		fmt.Fprintln(w, "  The worktree is otherwise set up. Fix the cause and finish it with:")
		fmt.Fprintf(w, "      cd %s && wt setup\n", target)
		return provisionErr
	}
	fmt.Fprintln(w, "✓ Worktree setup complete")
	reportLayout(ctx, target, w)
	return nil
}

// reportLayout names the directory that was provisioned, and the layout it is
// in when that is not wt's own, so a person who did not choose the path
// learns who did. Setup never moves a worktree.
func reportLayout(ctx *kit.Context, target string, w io.Writer) {
	fmt.Fprintf(w, "  %s\n", target)
	sch := ctx.Scheme()
	typ, work, layout, ok := sch.ClassifyBranch(target, ctx.Repo.BranchAt(target))
	switch owner := layout.Owner(); {
	case owner != "":
		fmt.Fprintf(w, "  %[1]s's layout — provisioned where %[1]s put it; setup never moves a worktree\n", owner)
	case layout == naming.Foreign && ok:
		fmt.Fprintf(w, "  not a layout wt recognises — provisioned where it is; `wt migrate %s/%s` moves it\n",
			typ, work)
	}
}

// within reports whether candidate stays inside base. A config entry like
// "../../etc/thing" would otherwise have Setup write outside the worktree it
// is provisioning — a typo in worktree.conf silently escaping is a real bug,
// not merely a lint finding.
func within(base, candidate string) bool {
	return repo.Inside(base, candidate, false)
}

// copyConfig copies the declared developer directories and files that are not
// in target yet, and returns a line for each it could not. It writes through an
// os.Root on target: a branch may have made a folder on the way a symlink, and
// a copy through one that is absolute or leaves the worktree is refused.
func copyConfig(ctx *kit.Context, src, target string, w io.Writer) (failed []string) {
	root, err := os.OpenRoot(target)
	if err != nil {
		fmt.Fprintf(w, " ! cannot copy developer config: %v\n", err)
		return []string{err.Error()}
	}
	defer func() { _ = root.Close() }()
	entry := func(name string, inSource bool, copyInto func(from string, root *os.Root, to string) error) {
		switch copied, whyNot, err := copyEntry(root, src, name, inSource, copyInto); {
		case err != nil:
			fmt.Fprintf(w, " ! failed to copy %s: %v\n", name, err)
			failed = append(failed, fmt.Sprintf("%s: %v", name, err))
		case copied:
			fmt.Fprintf(w, " ✓ copied %s\n", name)
		default:
			fmt.Fprintf(w, " - %s %s, skipping\n", name, whyNot)
		}
	}
	for _, d := range ctx.Config.DeveloperConfigDirs {
		_, err := os.Stat(filepath.Join(src, d))
		entry(d, err == nil, copyTree)
	}
	for _, f := range ctx.Config.DeveloperConfigFiles {
		st, err := os.Stat(filepath.Join(src, f))
		entry(f, err == nil && !st.IsDir(), copyFile)
	}
	return failed
}

// copyEntry copies one declared entry with copyInto, or says why there is
// nothing to copy. inSource says src has it.
func copyEntry(root *os.Root, src, entry string, inSource bool, copyInto func(from string, root *os.Root, to string) error) (copied bool, whyNot string, err error) {
	to := filepath.Join(".", entry)
	if !filepath.IsLocal(to) {
		return false, "", errors.New("it escapes the worktree")
	}
	if !inSource {
		return false, "not in source", nil
	}
	if _, err := os.Stat(filepath.Join(root.Name(), to)); err == nil {
		return false, "already exists", nil
	}
	if err := git.UnlessInterrupted(func() error { return root.MkdirAll(filepath.Dir(to), 0o755) }); err != nil {
		return false, "", err
	}
	return true, "", copyInto(filepath.Join(src, entry), root, to)
}

// runProvision executes the repository's own setup step, if it declares one.
// This is what AWS_SETUP_ENABLED became: repo-declared behaviour rather than a
// one-company flag in a generic tool. Its failure IS fatal — a worktree
// without decrypted secrets is not usable.
func runProvision(ctx *kit.Context, target string, w io.Writer, j *CreateJournal) error {
	if !ctx.HasProvisionScript() {
		return nil
	}
	script := filepath.Join(ctx.Repo.Root, "bin", "worktree", "provision.sh")
	fmt.Fprintln(w, "Running bin/worktree/provision.sh...")
	cmd := exec.Command(script)
	cmd.Dir = target
	cmd.Env = append(os.Environ(), worktreeEnv(ctx, target)...)
	cmd.Stdout, cmd.Stderr = w, w
	if err := runTracked(cmd, j); err != nil {
		return fmt.Errorf("provision.sh failed: %w", err)
	}
	fmt.Fprintln(w, "✓ provision.sh complete")
	return nil
}

// initSubmodules initialises the worktree's submodules, if it declares any.
// A failure is a warning here and an error for the caller to record: the
// command's exit code does not depend on it.
func initSubmodules(ctx *kit.Context, target string, w io.Writer) error {
	if !ctx.Repo.HasSubmodules(target) {
		return nil
	}
	fmt.Fprintln(w, "Initializing git submodules...")
	if _, err := git.Run(target, "submodule", "update", "--init", "--recursive"); err != nil {
		fmt.Fprintf(w, " ! Warning: failed to initialise submodules: %v\n", err)
		return fmt.Errorf("git submodule update --init --recursive failed: %w", err)
	}
	fmt.Fprintln(w, "✓ submodules initialised")
	return nil
}

// runBuildInit runs the build command, and returns what came of it as a step
// result. A failure is a warning, as for submodules.
func runBuildInit(ctx *kit.Context, target string, opts SetupOptions, w io.Writer, j *CreateJournal) (result, reason string) {
	switch {
	case opts.SkipBuild:
		fmt.Fprintln(w, "⏭ build initialisation skipped (--no-build)")
		return jsonout.StepSkipped, "--no-build"
	case !ctx.Config.BuildInitEnabled:
		fmt.Fprintln(w, "- build initialisation disabled in configuration")
		return jsonout.StepSkipped, "build initialisation disabled in configuration"
	}
	fmt.Fprintf(w, "Running: %s\n", ctx.Config.BuildInitCommand)
	cmd := exec.Command("sh", "-c", ctx.Config.BuildInitCommand)
	cmd.Dir = target
	cmd.Env = append(os.Environ(), worktreeEnv(ctx, target)...)
	cmd.Stdout, cmd.Stderr = w, w
	if err := runTracked(cmd, j); err != nil {
		fmt.Fprintf(w, " ! Warning: build initialisation failed: %v\n", err)
		fmt.Fprintf(w, "   Try running it by hand: %s\n", ctx.Config.BuildInitCommand)
		return jsonout.StepFailed, fmt.Sprintf("%s failed: %v", ctx.Config.BuildInitCommand, err)
	}
	fmt.Fprintln(w, "✓ build dependencies downloaded")
	return jsonout.StepDone, ""
}

// runTracked is cmd.Run. In a --json run the command runs in a process
// group of its own that a signal's handler stops, and the run parks rather
// than act on the failure; without --json it runs as it always has.
func runTracked(cmd *exec.Cmd, j *CreateJournal) error {
	if j == nil {
		return cmd.Run()
	}
	_, _, err := git.RunBounded(0, cmd)
	j.Park()
	return err
}

// stepOutcome is a step's result: skipped, with why, when it had nothing to
// do; failed with the error; done.
func stepOutcome(applies bool, whyNot string, err error) (result, reason string) {
	switch {
	case !applies:
		return jsonout.StepSkipped, whyNot
	case err != nil:
		return jsonout.StepFailed, kit.OneLine(err.Error())
	}
	return jsonout.StepDone, ""
}

func failedResult(failed []string) string {
	if len(failed) > 0 {
		return jsonout.StepFailed
	}
	return jsonout.StepDone
}

// copyFile copies the file from to the path to in root.
func copyFile(from string, root *os.Root, to string) error {
	b, err := os.ReadFile(from)
	if err != nil {
		return err
	}
	st, err := os.Stat(from)
	if err != nil {
		return err
	}
	return git.UnlessInterrupted(func() error { return root.WriteFile(to, b, st.Mode().Perm()) })
}

// copyTree copies from, symlinks as they are, to the path to in root.
func copyTree(from string, root *os.Root, to string) error {
	return filepath.Walk(from, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(from, path)
		if err != nil {
			return err
		}
		dst := filepath.Join(to, rel)
		if info.IsDir() {
			return git.UnlessInterrupted(func() error { return root.MkdirAll(dst, 0o755) })
		}
		if info.Mode()&os.ModeSymlink != 0 {
			target, err := os.Readlink(path)
			if err != nil {
				return err
			}
			return git.UnlessInterrupted(func() error { return root.Symlink(target, dst) })
		}
		return copyFile(path, root, dst)
	})
}
