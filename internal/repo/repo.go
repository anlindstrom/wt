// Package repo discovers a repository and its worktrees. Every fact here comes
// from git, never from the shape of a path, which is why worktrees created by
// other tools in other layouts resolve just as well as wt's own.
package repo

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/anlindstrom/wt/internal/config"
	"github.com/anlindstrom/wt/internal/git"
)

// Worktree is one entry of `git worktree list --porcelain`.
type Worktree struct {
	Path     string
	Branch   string
	Detached bool
	Bare     bool
	IsMain   bool
	// Head is the commit checked out there, "" before its first commit.
	Head string
	// Rebasing is set when git reports the worktree as detached only
	// because a rebase is in progress. Branch then names the branch the
	// sequencer will put HEAD back on, read from its own head-name.
	Rebasing bool
	// Holds names the branches this worktree's git operations still hold
	// besides Branch: the branch a bisect started from, and the branches a
	// stopped rebase --update-refs will move. git refuses to delete them.
	Holds []Hold
	// Locked is git's own worktree lock, which stops it being removed.
	// LockReason is whatever text the locker left, empty when they left
	// none — Claude Code writes its session name and pid in there.
	Locked     bool
	LockReason string
	// Prunable is a worktree whose record git worktree prune would drop: its
	// folder is gone, or no longer a worktree. Never set for a locked one.
	Prunable bool
}

// Repo is the repository containing some directory.
type Repo struct {
	Name string
	// Root is the worktree the caller is standing in. Configuration is read
	// from here, matching the bash implementation's
	// BASE_DIR=$(git rev-parse --show-toplevel): a branch that changes
	// worktree.conf is honoured where it is checked out.
	Root string
	// MainRoot is the repository's primary checkout — the source of the repo
	// name, and where branch and worktree operations run.
	MainRoot string
	Parent   string
}

// Discover locates the repository containing cwd. It gives the same answer from
// the main checkout or any linked worktree.
func Discover(cwd string) (*Repo, error) {
	out, err := git.Run(cwd, "worktree", "list", "--porcelain")
	if err != nil {
		return nil, err
	}
	main := ""
	for _, line := range strings.Split(out, "\n") {
		if rest, ok := strings.CutPrefix(line, "worktree "); ok {
			main = rest
			break
		}
	}
	if main == "" {
		return nil, git.ErrNotRepo
	}
	root, err := git.Run(cwd, "rev-parse", "--show-toplevel")
	if err != nil || root == "" {
		root = main
	}
	return &Repo{
		Name:     filepath.Base(main),
		Root:     root,
		MainRoot: main,
		Parent:   filepath.Dir(main),
	}, nil
}

// Worktrees is every worktree of a repository, in the order git lists them.
type Worktrees []Worktree

// ByPath returns the worktree at p. Paths are compared with SamePath, because
// the path a user types comes from their shell and on macOS a checkout under
// /var is /private/var to git; git's own spelling is the one that comes back.
func (w Worktrees) ByPath(p string) (Worktree, bool) {
	for _, wt := range w {
		if SamePath(wt.Path, p) {
			return wt, true
		}
	}
	return Worktree{}, false
}

// ByBranch returns the worktree branch is checked out in, the branch a stopped
// rebase will return HEAD to included.
func (w Worktrees) ByBranch(branch string) (Worktree, bool) {
	for _, wt := range w {
		if wt.Branch == branch {
			return wt, true
		}
	}
	return Worktree{}, false
}

// Worktrees lists every worktree of the repository, main first.
func (r *Repo) Worktrees() (Worktrees, error) {
	// -z, so a path with a newline in it is read whole.
	out, err := git.Run(r.MainRoot, "worktree", "list", "--porcelain", "-z")
	if err != nil {
		return nil, err
	}

	var list Worktrees
	var cur *Worktree
	flush := func() {
		if cur != nil {
			cur.IsMain = len(list) == 0
			list = append(list, *cur)
			cur = nil
		}
	}
	for _, line := range strings.Split(out, "\x00") {
		switch {
		case strings.HasPrefix(line, "worktree "):
			flush()
			cur = &Worktree{Path: strings.TrimPrefix(line, "worktree ")}
		case cur == nil:
			// header noise before the first entry
		case strings.HasPrefix(line, "HEAD "):
			// An unborn branch is reported at the all-zero id: no commit.
			if head := strings.TrimPrefix(line, "HEAD "); strings.Trim(head, "0") != "" {
				cur.Head = head
			}
		case strings.HasPrefix(line, "branch "):
			cur.Branch = strings.TrimPrefix(
				strings.TrimPrefix(line, "branch "), "refs/heads/")
		case line == "detached":
			cur.Detached = true
		case line == "bare":
			cur.Bare = true
		case line == "prunable" || strings.HasPrefix(line, "prunable "):
			cur.Prunable = true
		case line == "locked":
			cur.Locked = true
		case strings.HasPrefix(line, "locked "):
			cur.Locked = true
			cur.LockReason = strings.TrimPrefix(line, "locked ")
		}
	}
	flush()

	for i := range list {
		if !list[i].Detached || list[i].Branch != "" {
			continue
		}
		if branch := rebaseHeadName(list[i].Path); branch != "" {
			list[i].Branch, list[i].Detached, list[i].Rebasing = branch, false, true
		}
	}
	for i := range list {
		list[i].Holds = heldBranches(list[i].Path)
	}

	return list, nil
}

// objectID matches a full SHA-1 or SHA-256 commit id.
var objectID = regexp.MustCompile(`^[0-9a-f]{40}([0-9a-f]{24})?$`)

// IsObjectID is whether s is a full commit id.
func IsObjectID(s string) bool { return objectID.MatchString(s) }

// Hold is a branch a git operation in progress holds, and which operation.
type Hold struct {
	Branch string
	By     string // "bisect" or "rebase"
}

// heldBranches reads, from a worktree's git dir, the branches an operation in
// progress still holds: BISECT_START names the branch a bisect started from
// (a commit id when it started detached, which holds no branch), and a
// stopped rebase --update-refs lists each branch it will move on a
// refs/heads/ line.
func heldBranches(wtPath string) []Hold {
	dir, err := gitDirOf(wtPath)
	if err != nil {
		return nil
	}
	var held []Hold
	if b, err := os.ReadFile(filepath.Join(dir, "BISECT_START")); err == nil {
		start := strings.TrimPrefix(strings.TrimSpace(string(b)), "refs/heads/")
		if start != "" && !objectID.MatchString(start) {
			held = append(held, Hold{Branch: start, By: "bisect"})
		}
	}
	if b, err := os.ReadFile(filepath.Join(dir, "rebase-merge", "update-refs")); err == nil {
		for _, line := range strings.Split(string(b), "\n") {
			if name, ok := strings.CutPrefix(strings.TrimSpace(line), "refs/heads/"); ok && name != "" {
				held = append(held, Hold{Branch: name, By: "rebase"})
			}
		}
	}
	return held
}

// rebaseHeadName reads the branch a stopped rebase will return HEAD to, from
// the sequencer's own bookkeeping. A rebase detaches HEAD, so git reports
// the worktree as detached while it runs; head-name is how git itself
// remembers where it came from. Empty when no rebase is in progress or the
// bookkeeping cannot be read.
func rebaseHeadName(wtPath string) string {
	dir, err := gitDirOf(wtPath)
	if err != nil {
		return ""
	}
	for _, name := range []string{"rebase-merge", "rebase-apply"} {
		b, err := os.ReadFile(filepath.Join(dir, name, "head-name"))
		if err != nil {
			continue
		}
		// A rebase started from an already-detached HEAD records the
		// literal "detached HEAD" here, not a ref: there is no branch to
		// name, and treating that string as one would invent a branch
		// called "detached HEAD" (verified against git 2.55).
		head := strings.TrimSpace(string(b))
		if !strings.HasPrefix(head, "refs/heads/") {
			continue
		}
		return strings.TrimPrefix(head, "refs/heads/")
	}
	return ""
}

// GitDir is the main checkout's git directory, where wt keeps the state that
// belongs to the repository rather than to one worktree.
func (r *Repo) GitDir() (string, error) { return gitDirOf(r.MainRoot) }

// gitDirOf resolves a checkout's git dir without a subprocess: a linked
// worktree's .git is a file holding "gitdir: <path>", the main checkout's is
// the directory itself.
func gitDirOf(wtPath string) (string, error) {
	p := filepath.Join(wtPath, ".git")
	info, err := os.Stat(p)
	if err != nil {
		return "", err
	}
	if info.IsDir() {
		return p, nil
	}
	data, err := os.ReadFile(p)
	if err != nil {
		return "", err
	}
	dir := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(string(data)), "gitdir:"))
	if dir == "" {
		return "", fmt.Errorf("%s names no git dir", p)
	}
	// git worktree add --relative-paths writes it relative to the checkout.
	if !filepath.IsAbs(dir) {
		dir = filepath.Join(wtPath, dir)
	}
	return dir, nil
}

// conventionalTrunks are the names a trunk goes by, in the order detection
// prefers them.
var conventionalTrunks = []string{"development", "main", "master"}

// ErrNoTrunk is a repository whose refs name no trunk. The checked-out branch
// is no stand-in: a clone that never recorded origin/HEAD often has its main
// checkout on a feature branch, and remove and sweep judge "merged" against
// trunk.
var ErrNoTrunk = errors.New("cannot tell which branch is trunk: no origin/HEAD " +
	"and no development, main or master — run `wt init` (or set MAIN_BRANCH)")

// DetectTrunk names the branch the repository calls trunk, and how it knows:
// origin/HEAD; else the first of conventionalTrunks that exists here or on
// origin; else ErrNoTrunk. It runs on every command, so it reads local refs
// only and never asks origin.
func (r *Repo) DetectTrunk() (string, config.TrunkSource, error) {
	if branch, ok, err := r.OriginHead(); err != nil {
		return "", "", err
	} else if ok {
		return branch, config.TrunkFromOriginHead, nil
	}
	if branch, ok := r.conventionalTrunk(); ok {
		return branch, config.TrunkConventional, nil
	}
	return "", "", ErrNoTrunk
}

// conventionalTrunk is the first of conventionalTrunks that exists, locally or
// on origin, read with one git process.
func (r *Repo) conventionalTrunk() (string, bool) {
	args := []string{"for-each-ref", "--format=%(refname)"}
	for _, name := range conventionalTrunks {
		args = append(args, "refs/heads/"+name, "refs/remotes/origin/"+name)
	}
	out, err := git.Run(r.MainRoot, args...)
	if err != nil {
		return "", false
	}
	refs := map[string]bool{}
	for _, ref := range strings.Split(out, "\n") {
		refs[ref] = true
	}
	for _, name := range conventionalTrunks {
		if refs["refs/heads/"+name] || refs["refs/remotes/origin/"+name] {
			return name, true
		}
	}
	return "", false
}

// BranchAt reports the branch checked out at path, or "" when the worktree is
// detached or unreadable. remove reads the branch from the worktree rather than
// rebuilding it from the work name: once the type varies, the name no longer
// determines the branch, and a reconstructed name may belong to an unrelated
// branch that would then be deleted. The full ref is read and trimmed:
// --short prints heads/<name> when a tag shares the name.
func (r *Repo) BranchAt(path string) string {
	out, err := git.Run(path, "symbolic-ref", "HEAD")
	if err != nil {
		return ""
	}
	name, ok := strings.CutPrefix(out, "refs/heads/")
	if !ok {
		return ""
	}
	return name
}

// BranchExists reports whether a local branch of that name exists.
func (r *Repo) BranchExists(name string) bool {
	found, _ := r.LookupBranch(name)
	return found
}

// LookupBranch is BranchExists keeping apart a branch that is not there from
// a broken one and a git that could not say, which are the error.
func (r *Repo) LookupBranch(name string) (bool, error) {
	ref := "refs/heads/" + name
	_, err := git.Run(r.MainRoot, "show-ref", "--verify", "--quiet", ref)
	code, err := git.Answer(err, 1)
	if err == nil && code == 1 {
		// show-ref exits 1 for a broken ref too, and says nothing.
		_, _, err = git.Resolve(r.MainRoot, ref)
	}
	return err == nil && code == 0, err
}

// CommitsAhead counts the commits branch has that base does not. ok is false
// when either ref is unreadable, which is a different answer from zero.
func (r *Repo) CommitsAhead(branch, base string) (n int, ok bool) {
	out, err := git.Run(r.MainRoot, "rev-list", "--count", base+".."+branch)
	if err != nil {
		return 0, false
	}
	n, err = strconv.Atoi(strings.TrimSpace(out))
	if err != nil {
		return 0, false
	}
	return n, true
}

// Applied reports whether every commit branch has that base lacks is already
// on base as the same change under another id: what a rebase merge or a
// cherry-pick leaves, which git reads as unmerged for ever. A merge commit on
// the branch answers false, because git cherry never compares one and a merge
// can carry changes of its own. So does an empty commit: every empty commit
// has the same patch id, so git cherry pairs it with any empty commit on
// base. So does a branch base already contains, and one whose change base
// has only with other whitespace.
func (r *Repo) Applied(branch, base string) bool {
	merges, err := git.Run(r.MainRoot, "rev-list", "--count", "--merges", base+".."+branch)
	if err != nil || merges != "0" {
		return false
	}
	// A pathspec leaves out the commits that change nothing, so the two
	// counts differ exactly when the branch has an empty commit.
	all, err := git.Run(r.MainRoot, "rev-list", "--count", base+".."+branch)
	if err != nil {
		return false
	}
	changing, err := git.Run(r.MainRoot, "rev-list", "--count", base+".."+branch, "--", ":/")
	if err != nil || changing != all {
		return false
	}
	lines, err := git.Lines(r.MainRoot, "cherry", base, branch)
	if err != nil || len(lines) == 0 {
		return false
	}
	for _, l := range lines {
		if !strings.HasPrefix(l, "- ") {
			return false
		}
	}
	return r.appliedVerbatim(branch, base, all)
}

// appliedVerbatim confirms what git cherry found: its patch id ignores
// whitespace, so a trunk commit differing from the branch's only in
// indentation would count as the same change. Every commit of the branch
// must have a patch, byte for byte, that base's own side also has. Base's
// side is limited to the commits touching the branch's files, shown whole.
// count is how many commits the branch has that base lacks.
func (r *Repo) appliedVerbatim(branch, base, count string) bool {
	mine, err := r.verbatimPatchIDs(base + ".." + branch)
	if err != nil || len(mine) == 0 || strconv.Itoa(len(mine)) != count {
		return false
	}
	out, err := git.Run(r.MainRoot, "log", "--format=", "--name-only", "-z", "--no-renames", base+".."+branch)
	if err != nil {
		return false
	}
	paths := map[string]bool{}
	for _, p := range strings.Split(out, "\x00") {
		if p = strings.Trim(p, "\n"); p != "" {
			paths[p] = true
		}
	}
	upstream := []string{branch + ".." + base}
	if len(paths) <= maxPathspec {
		upstream = append(upstream, "--full-diff", "--")
		for p := range paths {
			upstream = append(upstream, p)
		}
	}
	theirs, err := r.verbatimPatchIDs(upstream...)
	if err != nil {
		return false
	}
	have := map[string]bool{}
	for _, id := range theirs {
		have[id] = true
	}
	for _, id := range mine {
		if !have[id] {
			return false
		}
	}
	return true
}

// maxPathspec is how many paths a lookup names before it reads every commit
// instead, which is slower but never too long a command line.
const maxPathspec = 500

// verbatimPatchIDs is the patch id of every non-merge commit the log
// arguments select, whitespace included, by commit.
func (r *Repo) verbatimPatchIDs(logArgs ...string) (map[string]string, error) {
	args := append([]string{"--literal-pathspecs", "log", "-p", "--no-color", "--no-ext-diff", "--no-textconv",
		"--binary", "--no-renames", "--no-merges", "--format=commit %H"}, logArgs...)
	patches, err := git.Exec(git.Opts{Dir: r.MainRoot}, args...)
	if err != nil {
		return nil, err
	}
	out, err := git.Exec(git.Opts{Dir: r.MainRoot, Stdin: bytes.NewReader(patches)}, "patch-id", "--verbatim")
	if err != nil {
		return nil, err
	}
	ids := map[string]string{}
	for _, l := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if f := strings.Fields(l); len(f) == 2 {
			ids[f[1]] = f[0]
		}
	}
	return ids, nil
}

// Branch is one local branch as for-each-ref reports it.
type Branch struct {
	Name     string
	Tip      string
	Upstream string // refs/remotes/..., "" when none is configured
	// Gone is an upstream that is configured but whose ref is missing: as of
	// the last fetch --prune, the remote branch was deleted.
	Gone    bool
	Date    string // the tip's committer date, relative
	Subject string
}

// Branches lists every local branch. Names are read with lstrip=2 because
// refname:short turns into heads/<name> when a tag shares the name.
func (r *Repo) Branches() ([]Branch, error) {
	lines, err := git.Lines(r.MainRoot, "for-each-ref",
		"--format=%(refname:lstrip=2)%00%(objectname)%00%(upstream)%00%(upstream:track)%00%(committerdate:relative)%00%(contents:subject)",
		"refs/heads")
	if err != nil {
		return nil, err
	}
	var out []Branch
	for _, line := range lines {
		f := strings.Split(line, "\x00")
		if len(f) != 6 {
			continue
		}
		out = append(out, Branch{Name: f[0], Tip: f[1], Upstream: f[2],
			Gone: f[3] == "[gone]", Date: f[4], Subject: f[5]})
	}
	return out, nil
}

// MergedInto lists the local branches whose tips are reachable from commit.
func (r *Repo) MergedInto(commit string) ([]string, error) {
	return git.Lines(r.MainRoot, "for-each-ref", "--merged="+commit,
		"--format=%(refname:lstrip=2)", "refs/heads")
}

// ResolveRef returns the commit a ref names, and false when it names none. A
// git that could not say, or a broken ref, is an error.
func (r *Repo) ResolveRef(ref string) (sha string, ok bool, err error) {
	return git.Resolve(r.MainRoot, ref+"^{commit}")
}

// Commit is what a listing shows of a commit.
type Commit struct {
	Subject string
	// Authored is its author date, which a rebase keeps.
	Authored time.Time
}

// Commits is the subject and author date of each of ids, keyed by commit,
// from one git. A commit missing from the repository is left out, and the rest stand.
func (r *Repo) Commits(ids []string) (map[string]Commit, error) {
	out := map[string]Commit{}
	if len(ids) == 0 {
		return out, nil
	}
	args := append([]string{"log", "--no-walk=unsorted", "--ignore-missing", "--no-show-signature",
		"--format=%H%x00%at%x00%s"}, ids...)
	lines, err := git.Lines(r.MainRoot, append(args, "--")...)
	if err != nil {
		return nil, err
	}
	for _, l := range lines {
		f := strings.SplitN(l, "\x00", 3)
		if len(f) < 3 {
			continue
		}
		if seconds, err := strconv.ParseInt(f[1], 10, 64); err == nil {
			out[f[0]] = Commit{Subject: f[2], Authored: time.Unix(seconds, 0)}
		}
	}
	return out, nil
}

// HasRemote reports whether a remote of that name is configured.
func (r *Repo) HasRemote(name string) bool {
	_, err := git.Run(r.MainRoot, "remote", "get-url", name)
	return err == nil
}

// OriginHead names the branch origin's HEAD points at. It reads the symref
// without resolving it, so a HEAD whose target has been pruned still says
// which branch is trunk, and reads the full ref name, which a local branch or
// tag called origin/<x> cannot make ambiguous the way --short's can. ok is
// false for git's exit 1, no such symref; any other failure is an error.
func (r *Repo) OriginHead() (branch string, ok bool, err error) {
	out, err := git.Run(r.MainRoot, "symbolic-ref", "--quiet", "refs/remotes/origin/HEAD")
	if code, err := git.Answer(err, 1); err != nil {
		return "", false, err
	} else if code == 1 {
		return "", false, nil
	}
	branch, ok = strings.CutPrefix(out, "refs/remotes/origin/")
	return branch, ok && branch != "", nil
}

// DeleteBranchAt deletes a branch only while it still points at tip: git's
// own compare-and-delete, so a commit that lands after the caller last looked
// is never deleted with it.
//
// The rest is RetireBranch's.
func (r *Repo) DeleteBranchAt(name, tip string, afterRef func(name string) error) error {
	return r.RetireBranch(name, func([]ConfigEntry) error {
		_, err := git.Run(r.MainRoot, "update-ref", "-d", "refs/heads/"+name, tip)
		return err
	}, afterRef)
}

// RetireBranch deletes branch name with del, which deletes its ref only at
// the tip the caller read, and then removes the branch's config section, as
// `git branch -D` would. del is given that section, to pin it. A section
// that could not be removed is a *BranchConfigStayedError.
//
// A branch a worktree is using is refused with a *BranchInUseError before del
// runs: del is an update-ref, which unlike `git branch -D` will take a branch
// out from under a checkout, a bisect or a stopped rebase. A worktree list
// that cannot be read is ErrWorktreesUnknown — not knowing is not the same
// answer as nobody using it. afterRef, when set, runs between the ref and the
// config, and an error from it ends the delete there, as a crash would; nil
// but in tests.
func (r *Repo) RetireBranch(name string, del func(section []ConfigEntry) error, afterRef func(name string) error) error {
	users, err := r.BranchUsers()
	if err != nil {
		return err
	}
	if use, ok := users[name]; ok {
		return &BranchInUseError{Path: use.Path, By: use.By}
	}
	section, err := r.BranchConfig(name)
	if err != nil {
		return fmt.Errorf("could not read the config of branch %s: %s", name, git.Reason(err))
	}
	if err := del(section); err != nil {
		return err
	}
	if afterRef != nil {
		if err := afterRef(name); err != nil {
			return err
		}
	}
	if len(section) == 0 {
		return nil
	}
	if _, err := git.Run(r.MainRoot, "config", "--remove-section", "branch."+name); err != nil {
		return &BranchConfigStayedError{Branch: name, Cause: err}
	}
	return nil
}

// AddWorktree creates a worktree at path on a new branch cut from commit, a
// full id: a name would be resolved again, and could be another ref's by now.
func (r *Repo) AddWorktree(path, branch, commit string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	// With ^0, or git takes a branch that has the id for its name.
	_, err := git.Run(r.MainRoot, "worktree", "add", "--no-track", "-b", branch, path, commit+"^0")
	return err
}

// RemoveWorktree deletes a worktree checkout and its registration. git
// refuses a worktree holding submodules unless forced, and forcing is safe
// only because every caller has read the checkout with DirtyStrict first.
// Only this worktree's registration goes: nothing here prunes the others.
func (r *Repo) RemoveWorktree(path string) error {
	args := []string{"worktree", "remove", path}
	if r.HasSubmodules(path) {
		args = []string{"worktree", "remove", "--force", path}
	}
	if _, err := git.Run(r.MainRoot, args...); err != nil {
		return fmt.Errorf("%w (uncommitted changes? try removing it by hand)", err)
	}
	return nil
}

// UnlockWorktree releases git's lock on a worktree. Removing a locked
// worktree means releasing the lock first: `git worktree remove -f -f` does
// both in one step, and one step is exactly what should not happen to a lock
// somebody took on purpose.
func (r *Repo) UnlockWorktree(path string) error {
	_, err := git.Run(r.MainRoot, "worktree", "unlock", path)
	return err
}

// Prune clears stale worktree registrations.
func (r *Repo) Prune() error {
	_, err := git.Run(r.MainRoot, "worktree", "prune")
	return err
}

// MoveWorktree relocates a worktree checkout.
//
// `git worktree move` behaves like mv: given a destination that already exists
// it moves the worktree *inside* it, so the checkout lands one level deeper
// than asked. A non-empty destination is refused, since something is already
// there, and an empty directory is removed first, so the worktree lands at
// the path asked for.
func (r *Repo) MoveWorktree(from, to string) error {
	if entries, err := os.ReadDir(to); err == nil && len(entries) > 0 {
		return fmt.Errorf("%s already exists and is not empty; refusing to move %s into it", to, from)
	}
	if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
		return err
	}
	// rmdir takes an empty directory and nothing else.
	if err := syscall.Rmdir(to); err != nil && !errors.Is(err, fs.ErrNotExist) && !errors.Is(err, syscall.ENOTDIR) {
		return fmt.Errorf("%s already exists and could not be cleared for the move: %w", to, err)
	}
	if _, err := git.Run(r.MainRoot, "worktree", "move", from, to); err != nil {
		return err
	}
	return nil
}

// RenameBranch renames a branch.
func (r *Repo) RenameBranch(from, to string) error {
	_, err := git.Run(r.MainRoot, "branch", "-m", from, to)
	return err
}

// HasSubmodules reports whether the checkout at path declares submodules.
func (r *Repo) HasSubmodules(path string) bool {
	_, err := os.Stat(filepath.Join(path, ".gitmodules"))
	return err == nil
}

// AddExistingWorktree puts a worktree at path on a branch that already exists.
// Unlike AddWorktree it never creates a branch.
func (r *Repo) AddExistingWorktree(path, branch string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	_, err := git.Run(r.MainRoot, "worktree", "add", path, branch)
	return err
}

// ReplaceMissingWorktree is AddExistingWorktree where git still lists a
// worktree at path whose folder is gone or empty. That takes --force, which
// would also make up for a branch that is gone or check one out a second time,
// so both are refused first. git itself refuses a locked worktree.
func (r *Repo) ReplaceMissingWorktree(path, branch string) error {
	if exists, err := r.LookupBranch(branch); err != nil {
		return err
	} else if !exists {
		return fmt.Errorf("git still lists a worktree at %s, and branch %s is gone; `git worktree prune` clears it", path, branch)
	}
	all, err := r.Worktrees()
	if err != nil {
		return err
	}
	others := slices.DeleteFunc(all, func(wt Worktree) bool { return SamePath(wt.Path, path) })
	if use, held := others.Users()[branch]; held {
		return fmt.Errorf("branch %s is %w", branch, &BranchInUseError{Path: use.Path, By: use.By})
	}
	_, err = git.Run(r.MainRoot, "worktree", "add", "--force", path, branch)
	return err
}

// ErrBranchExists is CreateTrackingBranch finding the branch already there.
var ErrBranchExists = errors.New("branch exists")

// CreateTrackingBranch makes branch at commit, its upstream merge (a
// refs/heads/ name) on remote. It never moves a branch that is there: the
// ref is created only if it does not exist, and one that does fails with
// ErrBranchExists, nothing changed. The upstream is written as config, not
// through git branch --set-upstream-to, which refuses a remote-tracking ref
// two remotes' refspecs both map to (remotes team and team/origin).
func (r *Repo) CreateTrackingBranch(branch, commit, remote, merge string) error {
	ref := "refs/heads/" + branch
	if _, err := git.Run(r.MainRoot, "update-ref", "-m", "wt checkout: from "+remote, ref, commit, ""); err != nil {
		if r.BranchExists(branch) {
			return fmt.Errorf("%w: %s", ErrBranchExists, branch)
		}
		return err
	}
	if _, err := git.Run(r.MainRoot, "config", "branch."+branch+".remote", remote); err != nil {
		return err
	}
	_, err := git.Run(r.MainRoot, "config", "branch."+branch+".merge", merge)
	return err
}

// Upstream is the full name of branch's upstream ref, "" when it has none.
func (r *Repo) Upstream(branch string) string {
	out, _ := git.Run(r.MainRoot, "for-each-ref", "--format=%(upstream)", "refs/heads/"+branch)
	return strings.TrimSpace(out)
}

// Remotes names the configured remotes.
func (r *Repo) Remotes() ([]string, error) {
	return git.Lines(r.MainRoot, "remote")
}

// RemoteTrackingRefs maps every ref under refs/remotes/ to its commit, as
// the last fetch left them. A symbolic ref, such as refs/remotes/origin/HEAD,
// names another ref rather than a branch and is left out.
func (r *Repo) RemoteTrackingRefs() (map[string]string, error) {
	lines, err := git.Lines(r.MainRoot, "for-each-ref", "--format=%(refname)%00%(objectname)%00%(symref)", "refs/remotes/")
	if err != nil {
		return nil, err
	}
	refs := map[string]string{}
	for _, line := range lines {
		f := strings.Split(line, "\x00")
		if len(f) == 3 && f[2] == "" {
			refs[f[0]] = f[1]
		}
	}
	return refs, nil
}

// AddDetachedWorktree puts a worktree at path with HEAD detached at ref and
// no files checked out, for a caller about to switch it to a branch itself.
// The tree is then populated once, by that switch.
func (r *Repo) AddDetachedWorktree(path, ref string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	_, err := git.Run(r.MainRoot, "worktree", "add", "--detach", "--no-checkout", path, ref)
	return err
}

// DiscardWorktree deletes a worktree wt has just created and nothing has
// written to. It forces, which RemoveWorktree will not: a worktree added with
// --no-checkout reads to git as one whose every tracked file was deleted, so
// an unforced remove refuses it.
func (r *Repo) DiscardWorktree(path string) error {
	if _, err := git.Run(r.MainRoot, "worktree", "remove", "--force", path); err != nil {
		return err
	}
	return nil
}
