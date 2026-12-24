package wtsync

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/anlindstrom/wt/internal/git"
	"github.com/anlindstrom/wt/internal/repo"
)

// Check is one thing Doctor looked at.
type Check struct {
	Name   string
	OK     bool
	Detail string
	// Fix repairs what Detail describes; nil when there is nothing to fix,
	// or fixing it is not Doctor's place (a missing declaration, a live
	// lock held by someone else).
	Fix func() error
	// Blocking marks a check a run refuses over outright. One of these
	// failing with no Fix is what makes wt sync doctor exit non-zero; every
	// other finding is advisory.
	Blocking bool
	// Prune marks a check --prune clears up rather than --fix: it deletes
	// what an old run left behind rather than repairing a setting.
	Prune bool
	// Command settles what Detail describes, where it is a command of git's
	// for the person to run; "" for none.
	Command string
	// Unknown marks a check that could not tell: git or a tool gave no
	// answer.
	Unknown bool
	// Unused marks a check about something not in use here.
	Unused bool
}

// DoctorOptions tunes Doctor for callers and tests.
type DoctorOptions struct {
	Now  time.Time
	Keep time.Duration
	// Docker replaces the default `docker info` probe; nil runs it for real,
	// under a 10-second deadline.
	Docker func() error
}

// dockerDeadline bounds the default docker probe: doctor must return in a
// reasonable time even when the daemon is unreachable rather than merely
// slow to answer.
const dockerDeadline = 10 * time.Second

// Doctor checks what a run needs from a repository: a fetched trunk, a
// parseable declaration, the scripts and tools that declaration names, and
// nothing left behind by an earlier run. It never fixes anything itself;
// SyncRebase does not call it either, since the checks that would block a run
// (trunk, declaration, scripts) are the same refusals a run already makes on
// its own. Doctor is the thing to run once before the first run in a
// repository and after anything changes.
func Doctor(mainRoot, trunk string, worktrees []repo.Worktree, opts DoctorOptions) ([]Check, error) {
	onto := repo.OriginRef(trunk)
	// Whether onto resolves is asked once: the trunk, submodules and lfs
	// checks all need the answer, and it cannot change between them.
	state := ontoAt(mainRoot, onto)

	checks := []Check{trunkCheck(onto, state)}

	declCheck, cfg := declarationCheck(mainRoot, trunk, onto)
	checks = append(checks, declCheck)
	checks = append(checks, scriptsCheck(mainRoot, onto, cfg))
	checks = append(checks, rerereCheck(mainRoot))
	checks = append(checks, hooksCheck(mainRoot))
	checks = append(checks, treeFileCheck(mainRoot, onto, state, ".gitmodules", "submodules", "submodules are not handled by run"))
	checks = append(checks, lfsCheck(mainRoot, onto, state))
	if cfg.DeclaresNeed(NeedDocker) {
		checks = append(checks, dockerCheck(opts.Docker))
	}
	for _, n := range cfg.DeclaredNeeds() {
		if name, ok := envNeedName(n); ok {
			checks = append(checks, envCheck(n, name))
		}
	}

	safety, err := safetyCheck(mainRoot, opts)
	if err != nil {
		return nil, err
	}
	checks = append(checks, safety)

	// One git dir per worktree: the lock, rebase and old-records checks all
	// need them, and asking git twice per worktree is the same answer twice. Git
	// cannot be run in a worktree that is gone.
	worktrees, gone := SplitGone(worktrees)
	checks = append(checks, worktreesCheck(mainRoot, gone))
	dirs := WorktreeDirs(worktrees)
	gitDirs := make(map[string]string, len(worktrees))
	for _, d := range dirs {
		if d.Err != nil {
			return nil, d.Err
		}
		gitDirs[d.Path] = d.GitDir
	}

	locks, err := locksCheck(worktrees, gitDirs, opts.Now)
	if err != nil {
		return nil, err
	}
	checks = append(checks, locks)

	rebases, err := rebasesCheck(worktrees, gitDirs)
	if err != nil {
		return nil, err
	}
	checks = append(checks, rebases)

	checks = append(checks, stoppedCheck(mainRoot, cfg, worktrees))

	unread, err := UnreadRecords(mainRoot, dirs)
	if err != nil {
		return nil, err
	}
	checks = append(checks, Check{Name: "old-records", OK: len(unread) == 0, Detail: strings.Join(unread, "; ")})

	return checks, nil
}

// worktreesCheck names the worktrees that are gone. A locked one alone
// is no finding.
func worktreesCheck(mainRoot string, gone []repo.Worktree) Check {
	detail, fix, locked := GoneWorktrees(mainRoot, gone)
	c := Check{Name: "worktrees", OK: detail == "", Detail: detail, Command: fix}
	if locked != "" {
		c.Detail = strings.TrimPrefix(detail+"; "+locked, "; ")
	}
	return c
}

// WorktreeDir is a worktree and its own git dir, or why git could not name it.
type WorktreeDir struct {
	repo.Worktree
	GitDir string
	Err    error
}

// WorktreeDirs asks git once for the git dir of each worktree.
func WorktreeDirs(worktrees []repo.Worktree) []WorktreeDir {
	dirs := make([]WorktreeDir, 0, len(worktrees))
	for _, wt := range worktrees {
		dir, err := GitDir(wt.Path)
		dirs = append(dirs, WorktreeDir{Worktree: wt, GitDir: dir, Err: err})
	}
	return dirs
}

// rebasesCheck flags every worktree sitting mid-rebase: run refuses those,
// and one left behind by an interrupted run has to be finished or aborted
// by hand. The main checkout is not a rebase target, so it is not checked.
// Nor is a worktree holding a handover: git rebase --abort there would
// leave the handover behind and the branch reported as waiting forever, so
// the plan row SyncDoctor adds names those, with resume.
func rebasesCheck(worktrees []repo.Worktree, gitDirs map[string]string) (Check, error) {
	var stuck []string
	for _, wt := range worktrees {
		if wt.IsMain {
			continue
		}
		held, err := HasPlan(gitDirs[wt.Path])
		if err != nil {
			return Check{}, err
		}
		if held {
			continue
		}
		busy, err := RebaseInProgress(wt.Path)
		if err != nil {
			return Check{}, err
		}
		if busy {
			label := wt.Branch
			if label == "" {
				label = wt.Path
			}
			stuck = append(stuck, label+": "+WayOut(Way{Path: wt.Path, Rebasing: true}))
		}
	}
	if len(stuck) == 0 {
		return Check{Name: "rebases", OK: true}, nil
	}
	return Check{Name: "rebases", OK: false, Detail: strings.Join(stuck, "; ")}, nil
}

// stoppedCheck names every branch whose last run was stopped after its rebase
// where wt sync steps cannot take it up.
func stoppedCheck(mainRoot string, cfg *Config, worktrees []repo.Worktree) Check {
	c := Check{Name: "stopped", OK: true}
	var found []string
	for _, wt := range worktrees {
		if wt.IsMain || wt.Branch == "" {
			continue
		}
		why, err := StoppedAfterRebase(mainRoot, cfg, wt, wt.Branch, false)
		if err != nil {
			c.Unknown, why = true, wt.Branch+": "+err.Error()
		}
		if why != "" {
			found = append(found, why)
		}
	}
	c.OK, c.Detail = len(found) == 0, strings.Join(found, "; ")
	return c
}

// trunkCheck reports whether origin/<trunk> resolves in the object store. A
// git that could not answer reads the same way as a ref that is not there:
// either way the next move is a fetch. A broken ref is named, since a fetch
// does not mend it.
func trunkCheck(onto repo.Ref, st ontoState) Check {
	if errors.Is(st.err, git.ErrBrokenRef) {
		return Check{Name: "trunk", OK: false, Blocking: true, Unknown: true, Detail: st.err.Error()}
	}
	if st.err != nil || !st.resolves {
		return Check{Name: "trunk", OK: false, Blocking: true, Unknown: st.err != nil, Detail: "run git fetch origin"}
	}
	return Check{Name: "trunk", OK: true, Blocking: true, Detail: onto.Short() + " resolves"}
}

// ReadDeclaration is LoadFromTrunk for a doctor: unreadable keeps apart a
// declaration git could not read, for want of origin/<trunk> or of an answer,
// from one that is not there (ErrUndeclared) or does not parse.
func ReadDeclaration(mainRoot, trunk string) (cfg *Config, unreadable bool, err error) {
	cfg, err = LoadFromTrunk(mainRoot, trunk)
	if err == nil || errors.Is(err, ErrUndeclared) {
		return cfg, false, err
	}
	var gitErr *git.Error
	if errors.As(err, &gitErr) || errors.Is(err, git.ErrNotRepo) {
		return nil, true, err
	}
	st := ontoAt(mainRoot, repo.OriginRef(trunk))
	return nil, st.err != nil || !st.resolves, err
}

// declarationCheck loads the declaration from trunk, returning it (nil on
// any error) so the scripts and docker checks can use it too.
func declarationCheck(mainRoot, trunk string, onto repo.Ref) (Check, *Config) {
	cfg, unreadable, err := ReadDeclaration(mainRoot, trunk)
	if err == nil {
		return Check{Name: "declaration", OK: true, Blocking: true, Detail: ConfigFile + " on " + onto.Short() + " parses"}, cfg
	}
	if errors.Is(err, ErrUndeclared) {
		return Check{Name: "declaration", OK: false, Blocking: true, Detail: "no " + ConfigFile + " on " + onto.Short() + ": reported only, never rebased"}, nil
	}
	return Check{Name: "declaration", OK: false, Blocking: true, Unknown: unreadable, Detail: err.Error()}, nil
}

// scriptsCheck confirms every script strategy's run exists on trunk with
// mode 100755. A declaration that failed to load has nothing to check here;
// the declaration check above already reports why.
func scriptsCheck(mainRoot string, onto repo.Ref, cfg *Config) Check {
	if cfg == nil {
		return Check{Name: "scripts", OK: true, Blocking: true, Unused: true}
	}
	var bad []string
	scripts, unread := 0, 0
	for _, r := range cfg.Conflicts {
		if r.Strategy != StrategyScript {
			continue
		}
		scripts++
		mode, found, err := lsTreeMode(mainRoot, onto, r.Run)
		switch {
		case err != nil:
			unread++
			bad = append(bad, r.Run+" ("+err.Error()+")")
		case !found:
			bad = append(bad, r.Run+" (missing)")
		case mode != "100755":
			bad = append(bad, r.Run+" (not executable)")
		}
	}
	if len(bad) > 0 {
		return Check{Name: "scripts", OK: false, Blocking: true, Unknown: unread == len(bad), Detail: strings.Join(bad, ", ")}
	}
	return Check{Name: "scripts", OK: true, Blocking: true, Unused: scripts == 0}
}

// lsTreeMode returns the mode `git ls-tree` reports for path at ref, and
// whether the path exists there at all. err is set only when ref itself
// could not be read: ls-tree exits 0 with empty output when ref resolves
// fine but path is simply not in it, so that case reports found=false with
// a nil error rather than being folded into "missing".
func lsTreeMode(mainRoot string, onto repo.Ref, path string) (mode string, found bool, err error) {
	out, err := git.Run(mainRoot, "ls-tree", string(onto), "--", path)
	if err != nil {
		return "", false, err
	}
	if out == "" {
		return "", false, nil
	}
	fields := strings.Fields(out)
	if len(fields) == 0 {
		return "", false, nil
	}
	return fields[0], true, nil
}

// rerereCheck reports whether rerere.enabled is on. A run never passes
// --rerere-autoupdate and never consults a recorded resolution: it decides
// every stop from the conflict's three stages and the declaration. Turning
// rerere on is still worth it for what a person resolves by hand, at a
// handed-over stop or in a rebase of their own: git replays a recorded
// resolution into the working file at the next stop that matches, staged
// or not. That is why the failing case keeps a Fix, and why its detail
// reads as advice.
func rerereCheck(mainRoot string) Check {
	out, err := git.Run(mainRoot, "config", "--get", "rerere.enabled")
	on := err == nil && out == "true"
	if on {
		return Check{Name: "rerere", OK: true, Detail: "on; a run recomputes every stop from its three stages and does not pass --rerere-autoupdate, so recorded resolutions never decide a stop"}
	}
	var gitErr *git.Error
	return Check{
		Name: "rerere",
		OK:   false,
		// Exit 1 is git config's "not set"; anything else is no answer.
		Unknown: err != nil && (!errors.As(err, &gitErr) || gitErr.Code != 1),
		Detail:  "off; enable it to remember the conflicts you resolve by hand, so the next rebase that meets one has the resolution in the working file already",
		Fix: func() error {
			_, err := git.Run(mainRoot, "config", "rerere.enabled", "true")
			return err
		},
	}
}

// hooksCheck reports any active pre-rebase or post-rewrite hook, which a
// rebase would run unasked. commit-msg and pre-commit are noted, not
// blocking: the deferred commit must satisfy them, and a failure there
// leaves the step owed with its output unstaged in the worktree, never
// undoing the rebase — the run's business, not doctor's to refuse over.
func hooksCheck(mainRoot string) Check {
	dir, err := hooksDir(mainRoot)
	if err != nil {
		return Check{Name: "hooks", OK: false, Unknown: true, Detail: err.Error()}
	}
	var blocking, noted []string
	for _, name := range []string{"pre-rebase", "post-rewrite"} {
		if activeHook(dir, name) {
			blocking = append(blocking, name)
		}
	}
	for _, name := range []string{"commit-msg", "pre-commit"} {
		if activeHook(dir, name) {
			noted = append(noted, name)
		}
	}
	var parts []string
	if len(blocking) > 0 {
		parts = append(parts, "active: "+strings.Join(blocking, ", "))
	} else {
		parts = append(parts, "no active pre-rebase or post-rewrite hook")
	}
	if len(noted) > 0 {
		parts = append(parts, "note: "+strings.Join(noted, ", ")+" active; the deferred commit must satisfy them")
	}
	return Check{Name: "hooks", OK: len(blocking) == 0, Detail: strings.Join(parts, "; ")}
}

// hooksDir resolves the hooks directory a rebase in mainRoot would run:
// core.hooksPath when set (relative to mainRoot when it is a relative
// value), else the git dir's own hooks directory. Linked worktrees share
// the main repository's hooks, so this is always resolved against mainRoot.
func hooksDir(mainRoot string) (string, error) {
	if p, err := git.Run(mainRoot, "config", "--get", "core.hooksPath"); err == nil && p != "" {
		if filepath.IsAbs(p) {
			return p, nil
		}
		return filepath.Join(mainRoot, p), nil
	}
	rel, err := git.Run(mainRoot, "rev-parse", "--git-path", "hooks")
	if err != nil {
		return "", err
	}
	if filepath.IsAbs(rel) {
		return rel, nil
	}
	return filepath.Join(mainRoot, rel), nil
}

// activeHook reports whether dir/name is an executable file. Sample hooks
// ship as name.sample, so checking the exact name already excludes them.
func activeHook(dir, name string) bool {
	info, err := os.Stat(filepath.Join(dir, name))
	if err != nil || info.IsDir() {
		return false
	}
	return info.Mode()&0o111 != 0
}

// ontoState is whether onto resolves in the object store, read once and
// handed to every check that needs it. A git that gave no answer keeps its
// error, which is not the same finding as a ref that is not there.
type ontoState struct {
	resolves bool
	err      error
}

// ontoAt asks once whether onto resolves. A check of a path in it needs to
// know: git cat-file -e <onto>:<path> exits 128 both for a path that is not
// there and for an onto that is not.
func ontoAt(mainRoot string, onto repo.Ref) ontoState {
	_, resolves, err := resolveRev(mainRoot, string(onto))
	return ontoState{resolves: resolves, err: err}
}

// ontoFailure is the failed check for an onto that does not resolve, or that
// git could not be asked about; ok is false when onto resolves.
func ontoFailure(onto repo.Ref, name string, st ontoState) (c Check, ok bool) {
	if st.err != nil {
		return Check{Name: name, OK: false, Unknown: true, Detail: st.err.Error()}, true
	}
	if !st.resolves {
		return Check{Name: name, OK: false, Unknown: true, Detail: onto.Short() + " does not resolve; run git fetch origin"}, true
	}
	return Check{}, false
}

// treeFileCheck fails when path exists on trunk, for checks (like
// submodules) that are pass/fail on presence alone. onto not resolving is
// reported as its own failure rather than as "path absent".
func treeFileCheck(mainRoot string, onto repo.Ref, st ontoState, path, name, detail string) Check {
	if c, failed := ontoFailure(onto, name, st); failed {
		return c
	}
	_, err := gitEnv(mainRoot, nil, nil, "cat-file", "-e", string(onto)+":"+path)
	var gerr *git.Error
	switch {
	case err == nil:
		return Check{Name: name, OK: false, Detail: detail}
	case errors.As(err, &gerr) && gerr.Code > 0:
		// onto is known good, so git answering no means path is absent from it.
		return Check{Name: name, OK: true}
	default:
		// No answer at all, such as a deadline that fired: that is not "absent".
		return Check{Name: name, OK: false, Unknown: true, Detail: err.Error()}
	}
}

// lfsCheck flags any .gitattributes on trunk (root or nested) that declares
// an LFS filter: run does not handle LFS-tracked content. onto not
// resolving is reported as its own failure rather than as "no match".
func lfsCheck(mainRoot string, onto repo.Ref, st ontoState) Check {
	if c, failed := ontoFailure(onto, "lfs", st); failed {
		return c
	}
	out, code, err := gitEnvAllow(mainRoot, nil, nil, 1, "grep", "-l", "-e", "filter=lfs", string(onto), "--", ".gitattributes", "**/.gitattributes")
	if err != nil {
		// onto is known good and exit 1 is grep's "no match", so this is a real
		// failure (a bad pathspec, a git the deadline cut off), not silence.
		return Check{Name: "lfs", OK: false, Unknown: true, Detail: err.Error()}
	}
	text := strings.TrimSpace(out)
	if code == 1 || text == "" {
		return Check{Name: "lfs", OK: true}
	}
	var files []string
	for _, line := range strings.Split(text, "\n") {
		_, path, ok := strings.Cut(line, ":")
		if !ok {
			path = line
		}
		files = append(files, path)
	}
	return Check{Name: "lfs", OK: false, Detail: "LFS paths are not handled by run: " + strings.Join(files, ", ")}
}

// dockerCheck runs probe (or the docker need's own probe, by default) and
// reports whether it succeeded. Only called when a step declares
// needs: [docker]: nothing else in run touches Docker.
func dockerCheck(probe func() error) Check {
	if probe == nil {
		probe = probeDocker
	}
	if err := probe(); err != nil {
		var none git.NoAnswer
		return Check{Name: "docker", OK: false, Unknown: errors.As(err, &none), Detail: "a run refuses the worktrees whose steps need Docker, or owes those steps with --allow-owed: " + err.Error()}
	}
	return Check{Name: "docker", OK: true}
}

// envCheck is the `needs` row of an env:<NAME> need: set or not set, never
// the value.
func envCheck(need, name string) Check {
	if err := probeEnv(name); err != nil {
		return Check{Name: need, OK: false, Detail: "not set: a run refuses the worktrees whose steps need it, or owes those steps with --allow-owed"}
	}
	return Check{Name: need, OK: true, Detail: "set"}
}

// safetyCheck flags every safety ref Prunable would delete: they pin old
// history a run has already superseded and block garbage collection.
func safetyCheck(mainRoot string, opts DoctorOptions) (Check, error) {
	all, err := ListSafety(mainRoot)
	if err != nil {
		return Check{}, err
	}
	prunable := Prunable(all, opts.Now, opts.Keep)
	if len(prunable) == 0 {
		return Check{Name: "safety-refs", OK: true, Prune: true}, nil
	}
	var refs []string
	for _, s := range prunable {
		refs = append(refs, s.Ref)
	}
	fix := func() error {
		for _, s := range prunable {
			if err := DeleteSafety(mainRoot, s); err != nil {
				return err
			}
		}
		return nil
	}
	suffix := "s"
	if len(prunable) == 1 {
		suffix = ""
	}
	detail := fmt.Sprintf("%d ref%s pin old history (%s)", len(prunable), suffix, strings.Join(refs, ", "))
	return Check{Name: "safety-refs", OK: false, Prune: true, Detail: detail, Fix: fix}, nil
}

// readLockHeld is ReadLock under the git dir's flock, which every move or
// removal of a lock takes: what doctor reports is a lock as it stood, not
// one half-way through being broken. A git dir that is gone has no lock.
func readLockHeld(gitDir string) (*Lock, bool, error) {
	unlock, err := LockGitDir(gitDir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	defer unlock()
	return ReadLock(gitDir)
}

// locksCheck flags every wt-sync.lock found in any worktree's git dir: an
// expired one (not LockLive) gets a Fix that removes it; a live one is only
// named, since what took it may still be at work.
func locksCheck(worktrees []repo.Worktree, gitDirs map[string]string, now time.Time) (Check, error) {
	type held struct {
		label   string
		gitDir  string
		lock    *Lock
		expired bool
		running bool // old, held only by its process
	}
	var found []held
	for _, wt := range worktrees {
		gitDir := gitDirs[wt.Path]
		lock, ok, err := readLockHeld(gitDir)
		if err != nil {
			return Check{}, err
		}
		if !ok {
			continue
		}
		label := wt.Branch
		if label == "" {
			label = wt.Path
		}
		found = append(found, held{label: label, gitDir: gitDir, lock: lock, expired: !LockLive(lock, now), running: now.Sub(lock.Started) >= LockExpiry && LockLive(lock, now)})
	}
	if len(found) == 0 {
		return Check{Name: "locks", OK: true}, nil
	}
	var parts []string
	var expired []held
	for _, h := range found {
		state := "live"
		if h.expired {
			state = "expired"
			expired = append(expired, h)
		}
		note := ""
		if h.running {
			note = "; the process is still running, and stopping it frees the worktree"
		}
		parts = append(parts, fmt.Sprintf("%s (%s, pid %d since %s%s)", h.label, state, h.lock.PID, h.lock.Started.Format(time.RFC3339), note))
	}
	var fix func() error
	if len(expired) > 0 {
		fix = func() error {
			// Only the lock the check read: a run may have broken it since
			// and taken a fresh one, which is not this fix's to remove.
			for _, h := range expired {
				if _, err := breakLock(h.gitDir, func(cur *Lock) bool {
					return cur.PID == h.lock.PID && cur.Started.Equal(h.lock.Started) && !LockLive(cur, now)
				}); err != nil {
					return err
				}
			}
			return nil
		}
	}
	return Check{Name: "locks", OK: false, Detail: strings.Join(parts, "; "), Fix: fix}, nil
}
