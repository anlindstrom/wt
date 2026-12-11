package commands

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// A ref, a checkout or a worktree is moved by wtsync, behind its guards: the
// lock, the safety ref, the compare-and-swap on the old tip, the check that
// HEAD is still on the branch. The command packages decide and report; they
// do not write. This test turns that convention into a check: a non-test
// file under internal/commands that runs git fails it unless the call is a
// read (readVerbs, readForms) or is on the list below, which names each site
// (the file and its function), its subcommand, how many calls it holds and
// why each is guarded where it stands. A second call in a listed function
// fails too.
//
// A call whose subcommand cannot be read as a literal (a slice built
// elsewhere, args...) is unknown, and unknown is not passed: it fails unless
// it is listed with the kind "unread" and the reason it was reviewed.
//
// What is looked at is the calls of internal/git. The packages that exist
// for tests are not looked at.
var gitWriteAllowlist = []struct {
	file, fn, kind string
	count          int
	why            string
}{
	{"syncrun/own_remote.go", "FastForwardOwn", "merge", 1, "merge --ff-only in the branch's own checkout, with the run's lock held, after repo.OnBranch confirmed HEAD is on the branch; git touches nothing when it cannot fast-forward"},
	{"syncrun/trunk_sync.go", "SyncLocalTrunk", "update-ref", 1, "trunk with no checkout: update-ref with the old value as the guard, only after trunkOwners found no checkout and no operation holding it"},
	{"syncrun/trunk_sync.go", "SyncLocalTrunk", "merge", 1, "trunk checked out in one worktree: merge --ff-only after repo.OnBranch confirmed that checkout is still on trunk"},
	{"provision/new_base.go", "bringTrunkUp", "update-ref", 1, "wt new, trunk behind origin and checked out in no worktree (Worktrees.ByBranch found none): update-ref with the old value as the guard, a pure fast-forward to the commit the base was cut from"},
	{"refs/refs_sweep.go", "contain", "unread", 1, "git for-each-ref --merged with the refs as arguments: a read"},
	{"syncrun/own_remote.go", "FetchOwn", "unread", 1, "git fetch of the remote and its refspecs: writes remote-tracking refs, no local branch and no checkout"},
	{"syncrun/own_remote.go", "onRemote", "unread", 1, "git ls-remote --heads: a read"},
	{"syncrun/own_remote.go", "OwnCandidates", "unread", 1, "git for-each-ref with the patterns as arguments: a read"},
	{"syncrun/sync_push.go", "OfferPush", "unread", 1, "git push built by wtsync.Push.ArgsAt, of the commit the finish left, force-with-lease and force-if-includes: writes the remote's ref only, no local branch and no checkout"},
	{"admin/pr.go", "checkoutPullRef", "checkout", 1, "git checkout <branch> in a worktree wt created a moment before, so it holds nothing to lose"},
	{"admin/pr.go", "checkoutPullRef", "fetch", 1, "fetch of refs/pull/<n>/head into the pull request's local branch, not forced: git creates the branch or fast-forwards it, and refuses one that diverged or is checked out, as the gh checkout it stands in for does"},
	{"admin/pr.go", "divergedFromPR", "fetch", 1, "fetch of refs/pull/<n>/head with no destination, --refmap= and --no-write-fetch-head: it brings commits and writes no ref"},
	{"provision/new_base.go", "fetchTrunk", "fetch", 1, "fetch of origin's trunk: writes its remote-tracking ref and FETCH_HEAD, no local branch and no checkout"},
	{"retire/sweep.go", "SweepFetch", "fetch", 1, "fetch --prune of origin's branches into refs/remotes/origin/ only (--refmap=, --no-tags): no local branch and no checkout"},
	{"synccmd/onto.go", "fetchOnto", "fetch", 1, "forced fetch into one ref remoteSource found under refs/remotes/, by the remote's own refspec: a remote-tracking ref, which a fetch overwrites anyway"},
	{"refs/refs_sweep.go", "sweepRemoteRef", "fetch", 1, "fetch of one of origin's refs into its pin under the run's own refs/wt-swept/<run>/, a name minted for this run; no local branch and no checkout"},
	{"refs/refs_sweep.go", "sweepRemoteRef", "push", 1, "delete of origin's ref with --force-with-lease on the planned object, only after the pin was read back holding that object: origin's ref only"},
	{"refs/refs_restore.go", "RestoreRef", "push", 1, "push of a pin to origin's ref with --force-with-lease expecting no ref there: it creates origin's ref or is refused; no local ref moves"},
	{"retire/remove_stale_push.go", "dropPush", "config", 1, "config --local --unset-all of the push settings of the kept copy wt remove renamed a moment before: no ref and no checkout, and the plan showed the settings it drops"},
	{"provision/setup.go", "initSubmodules", "submodule", 1, "submodule update --init in the worktree wt new created a moment before, so it holds nothing to lose"},
}

// gitPath is the import the scan follows.
const gitPath = "github.com/anlindstrom/wt/internal/git"

// gitCalls are the functions of internal/git that run git with its
// arguments, and the index of the first of those arguments.
var gitCalls = map[string]int{"Run": 1, "RunTimeout": 2, "Exec": 1, "Lines": 1}

// readVerbs are the subcommands that write no ref, no checkout, no worktree
// and no config, whatever their arguments: a call of one is a read. Nothing
// else is, so a subcommand this list does not know fails until it is reviewed
// onto gitWriteAllowlist or onto this list.
var readVerbs = []string{"rev-parse", "rev-list", "log", "show", "for-each-ref", "diff", "diff-tree", "status",
	"ls-files", "ls-tree", "ls-remote", "merge-base", "cat-file", "check-ref-format", "check-ignore"}

// readForms are, for a subcommand that reads or writes by its flag or
// sub-verb, the literals that make it a read. A call with none of them is a
// write: a flag that is not a literal is not taken for a read.
var readForms = map[string][]string{
	"config":   {"--get", "--get-all", "--get-regexp", "--list"},
	"branch":   {"--show-current", "--list", "--contains", "--merged", "--no-merged", "--points-at"},
	"tag":      {"--list", "--points-at", "--contains", "--merged"},
	"worktree": {"list"},
	"reflog":   {"show"},
}

// bareReads are the subcommands that list when given nothing more.
var bareReads = []string{"remote"}

// globalFlags are the options of git itself that a call may put before its
// subcommand; they change no answer here.
var globalFlags = []string{"--literal-pathspecs", "--no-optional-locks", "--no-pager"}

// writeVerb is the subcommand of a git call that is not known to be a read,
// "" for a read. lits are the call's literal arguments, the subcommand
// first, and bare says the subcommand is all there is.
func writeVerb(lits []string, bare bool) string {
	verb := lits[0]
	switch {
	case slices.Contains(readVerbs, verb), bare && slices.Contains(bareReads, verb):
		return ""
	case slices.ContainsFunc(lits[1:], func(l string) bool { return slices.Contains(readForms[verb], l) }):
		return ""
	}
	return verb
}

// gitWrites is every git write, and every call it cannot read, in the
// non-test Go files under root, as "file function kind" with file relative to
// root, once per call.
func gitWrites(t *testing.T, root string) []string {
	t.Helper()
	var found []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		name := d.Name()
		if d.IsDir() {
			if name == "testkit" || strings.HasSuffix(name, "test") || name == "testdata" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			return nil
		}
		file, perr := parser.ParseFile(token.NewFileSet(), path, nil, 0)
		if perr != nil {
			return perr
		}
		locals := map[string]bool{}
		for _, imp := range file.Imports {
			if p, _ := strconv.Unquote(imp.Path.Value); p == gitPath {
				local := "git"
				if imp.Name != nil {
					local = imp.Name.Name
				}
				locals[local] = true
			}
		}
		if len(locals) == 0 {
			return nil
		}
		rel, _ := filepath.Rel(root, path)
		rel = filepath.ToSlash(rel)
		for _, decl := range file.Decls {
			var root ast.Node
			var fn string
			switch d := decl.(type) {
			case *ast.FuncDecl:
				if d.Body == nil {
					continue
				}
				root, fn = d.Body, d.Name.Name
			case *ast.GenDecl:
				// A package-level initializer runs at start-up: its site is
				// "var" and the names it declares.
				if d.Tok != token.VAR {
					continue
				}
				root, fn = d, "var"
				for _, sp := range d.Specs {
					for _, n := range sp.(*ast.ValueSpec).Names {
						fn += " " + n.Name
					}
				}
			default:
				continue
			}
			ast.Inspect(root, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				sel, ok := call.Fun.(*ast.SelectorExpr)
				if !ok {
					return true
				}
				pkg, ok := sel.X.(*ast.Ident)
				first, known := gitCalls[sel.Sel.Name]
				if !ok || !locals[pkg.Name] || !known {
					return true
				}
				if kind := callKind(call, first); kind != "" {
					found = append(found, rel+" "+fn+" "+kind)
				}
				return true
			})
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return found
}

// callKind is the subcommand of a git call that is not known to be a read
// ("update-ref", "push", ...), "unread" when the subcommand is not a literal
// or the arguments are not there to read, "" for a read.
func callKind(call *ast.CallExpr, first int) string {
	if call.Ellipsis.IsValid() {
		return "unread"
	}
	args := call.Args[min(first, len(call.Args)):]
	given := len(args) // without git's own options
	var lits []string
	for _, a := range args {
		lit, ok := a.(*ast.BasicLit)
		if !ok || lit.Kind != token.STRING {
			if len(lits) == 0 {
				return "unread" // the subcommand itself is not a literal
			}
			continue
		}
		s, err := strconv.Unquote(lit.Value)
		if err != nil || len(lits) == 0 && slices.Contains(globalFlags, s) {
			given--
			continue
		}
		lits = append(lits, s)
	}
	if len(lits) == 0 {
		return "unread"
	}
	return writeVerb(lits, given == 1)
}

func TestCommandsWriteGitOnlyThroughTheAllowlist(t *testing.T) {
	t.Parallel()
	count := map[string]int{}
	for _, f := range gitWrites(t, ".") {
		count[f]++
	}
	listed := map[string]bool{}
	for _, a := range gitWriteAllowlist {
		key := a.file + " " + a.fn + " " + a.kind
		listed[key] = true
		if a.why == "" || a.count < 1 {
			t.Errorf("%s is listed without a reason or a count", key)
		}
		if count[key] != a.count {
			t.Errorf("%s: the list says %d, the code has %d: review the difference, then fix the list", key, a.count, count[key])
		}
	}
	for key, n := range count {
		if !listed[key] {
			t.Errorf("%s (%d): a git call in the command layer that is not known to be a read. Moves of refs, checkouts and worktrees go through wtsync, behind its guards; if this is guarded where it stands, list it in gitWriteAllowlist with the guard, and if its subcommand only reads, add it to readVerbs or readForms", key, n)
		}
	}
}

// The scan finds a write, a second write in a function, an aliased import, a
// subcommand it was never told of and a call it cannot read, and does not
// take a read or a word for one.
func TestGitWritesFindsWhatItShould(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	src := `package x
import (
	g "github.com/anlindstrom/wt/internal/git"
	"github.com/anlindstrom/wt/internal/git"
)
func f(p string, args []string) {
	git.Run(p, "branch", "-D", "old")
	git.Run(p, "worktree", "remove", p)
	git.Run(p, "worktree", "remove", p)
	git.Run(p, "rev-parse", "HEAD")
	git.Run(p, "branch", "--show-current")
	other.Run(p, "reset", "--hard")
	count(3, "checkout")
	g.Run(p, "reset", "--hard")
	git.Run(p, args...)
	git.Exec(opts, cmd, "status")
	git.Run(p, "branch", flag, b)
	git.Run(p, "worktree", op, p)
	git.Run(p, "branch", "-D", b)
	git.Run(p, "tag", "-d", b)
	git.Run(p, "rev-parse", ref)
	git.Run(p, "commit", "--amend")
	git.Run(p, "symbolic-ref", "HEAD", ref)
	git.Run(p, "push", remote, ref)
	git.Run(p, "config", "--unset-all", key)
	git.Run(p, "config", "--get", key)
	git.Run(p, "remote")
	git.Run(p, "remote", "remove", name)
	git.Run(p, "--no-optional-locks", "status", "--porcelain")
	git.Run(p, "--no-optional-locks", "reset", "--hard")
	git.Run(p, "--no-optional-locks", verb)
	git.Run(p)
}

var _, _ = git.Run(".", "reset", "--hard")
`
	if err := os.WriteFile(filepath.Join(dir, "x.go"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	got := gitWrites(t, dir)
	slices.Sort(got)
	want := []string{"x.go f branch", "x.go f branch", "x.go f branch", "x.go f commit", "x.go f config", "x.go f push",
		"x.go f remote", "x.go f reset", "x.go f reset", "x.go f symbolic-ref", "x.go f tag", "x.go f unread", "x.go f unread",
		"x.go f unread", "x.go f unread", "x.go f worktree", "x.go f worktree", "x.go f worktree", "x.go var _ _ reset"}
	if !slices.Equal(got, want) {
		t.Fatalf("found %v, want %v", got, want)
	}
}
