package provision

import (
	"bytes"
	"io"
	"path/filepath"
	"strings"
	"testing"

	"github.com/anlindstrom/wt/internal/commands/kit"
	"github.com/anlindstrom/wt/internal/commands/testkit"
	"github.com/anlindstrom/wt/internal/jsonout"
)

func TestWorkNameFromBranch(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{
		"feature/pr-123":     "feature-pr-123",
		"fix_wt/login-crash": "login-crash",
		"main":               "main",
		"a//b":               "a-b",
		"--weird--":          "weird",
	} {
		if got := WorkNameFromBranch(in, "_wt"); got != want {
			t.Errorf("WorkNameFromBranch(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestCheckoutPutsAWorktreeOnAnExistingBranch(t *testing.T) {
	t.Parallel()
	ctx, _ := kit.Open(testkit.CommittedRepo(t, testkit.MinimalConf), io.Discard)
	testkit.GitIn(t, ctx.Repo.MainRoot, "branch", "feature/pr-123")

	var buf bytes.Buffer
	path, err := Checkout(ctx, "feature/pr-123", "", NewOptions{NoSetup: true}, &buf)
	if err != nil {
		t.Fatalf("Checkout: %v", err)
	}
	want := filepath.Join(ctx.Repo.Parent, "demo_wt", "feat_wt", "feature-pr-123")
	if path != want {
		t.Errorf("path = %q, want %q", path, want)
	}
	if got := ctx.Repo.BranchAt(path); got != "feature/pr-123" {
		t.Errorf("branch = %q, want the existing branch untouched", got)
	}
}

// A branch of one of the repository's types goes in that type's folder, where
// wt new would have put it, under a name of its own too; any other goes under
// the default type. The plan says the same, and nothing calls the folder
// unknown.
func TestCheckoutPutsABranchInItsTypesFolder(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ branch, work, want, conf string }{
		{"fix_wt/login", "", "fix_wt/login", ""},
		{"fix_wt/login", "again", "fix_wt/again", ""},
		{"fix_wt/api/login", "", "fix_wt/api-login", ""},
		{"feat_wt/login", "", "feat_wt/login", ""},
		{"nosuchtype_wt/login", "", "feat_wt/login", ""},
		{"fix/login", "", "feat_wt/fix-login", ""},
		{"fix/login", "", "fix_wt/login", "WORKTREE_BRANCH_SUFFIX=\"\"\n"},
		{"bugfix_wt/login", "", "fix_wt/login", "WORKTREE_TYPE_NAMES=(fix=bugfix)\n"},
	} {
		t.Run(tc.branch+" "+tc.work+tc.conf, func(t *testing.T) {
			t.Parallel()
			ctx, _ := kit.Open(testkit.CommittedRepo(t, testkit.MinimalConf+tc.conf), io.Discard)
			testkit.GitIn(t, ctx.Repo.MainRoot, "branch", tc.branch)
			want := filepath.Join(ctx.Repo.Parent, "demo_wt", filepath.FromSlash(tc.want))
			p := PlanCheckout(ctx, tc.branch, tc.work, NewOptions{NoSetup: true})
			if typ, _, _ := strings.Cut(tc.want, "_wt/"); jsonout.Deref(p.Path) != want || jsonout.Deref(p.Type) != typ {
				t.Errorf("the plan has type %q at %q, want %q at %q", jsonout.Deref(p.Type), jsonout.Deref(p.Path), typ, want)
			}
			var buf bytes.Buffer
			path, err := Checkout(ctx, tc.branch, tc.work, NewOptions{}, &buf)
			if err != nil || path != want {
				t.Fatalf("path %q, err %v; want %q", path, err, want)
			}
			if strings.Contains(buf.String(), "not a layout wt recognises") {
				t.Errorf("wt chose the folder and calls it unknown:\n%s", buf.String())
			}
		})
	}
}

func TestCheckoutHonoursAnExplicitWorkName(t *testing.T) {
	t.Parallel()
	ctx, _ := kit.Open(testkit.CommittedRepo(t, testkit.MinimalConf), io.Discard)
	testkit.GitIn(t, ctx.Repo.MainRoot, "branch", "feature/pr-123")

	var buf bytes.Buffer
	path, err := Checkout(ctx, "feature/pr-123", "review", NewOptions{NoSetup: true}, &buf)
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(path) != "review" {
		t.Errorf("path = %q, want it to end in review", path)
	}
}

// Checkout must never create a branch: it exists to work on one that is there.
func TestCheckoutRefusesAMissingBranch(t *testing.T) {
	t.Parallel()
	ctx, _ := kit.Open(testkit.CommittedRepo(t, testkit.MinimalConf), io.Discard)
	var buf bytes.Buffer
	if _, err := Checkout(ctx, "no-such-branch", "", NewOptions{NoSetup: true}, &buf); err == nil {
		t.Fatal("want a refusal for a branch that does not exist")
	}
	if ctx.Repo.BranchExists("no-such-branch") {
		t.Error("checkout must not create the branch")
	}
}

func TestCheckoutRefusesAnOccupiedPath(t *testing.T) {
	t.Parallel()
	ctx, _ := kit.Open(testkit.CommittedRepo(t, testkit.MinimalConf), io.Discard)
	testkit.GitIn(t, ctx.Repo.MainRoot, "branch", "dup")
	var buf bytes.Buffer
	if _, err := Checkout(ctx, "dup", "", NewOptions{NoSetup: true}, &buf); err != nil {
		t.Fatal(err)
	}
	if _, err := Checkout(ctx, "dup", "", NewOptions{NoSetup: true}, &buf); err == nil || !strings.Contains(err.Error(), "branch dup is checked out at ") {
		t.Errorf("want a refusal that says where dup is checked out: %v", err)
	}
}

// A folder taken by another branch's worktree is refused with that branch and
// a command that works as printed, in the plan too.
func TestCheckoutIntoATakenFolderNamesWhatIsThereAndTheWayOut(t *testing.T) {
	t.Parallel()
	ctx, _ := kit.Open(testkit.CommittedRepo(t, testkit.MinimalConf), io.Discard)
	main := ctx.Repo.MainRoot
	for _, b := range []string{"feat_wt/layer-a", "feat_wt/layer-b", "feat_wt/layer-c"} {
		testkit.GitIn(t, main, "branch", b)
	}
	var buf bytes.Buffer
	opts := NewOptions{NoSetup: true}
	for work, b := range map[string]string{"layer-a": "feat_wt/layer-b", "layer-a-2": "feat_wt/layer-c"} {
		if _, err := Checkout(ctx, b, work, opts, &buf); err != nil {
			t.Fatal(err)
		}
	}
	_, err := Checkout(ctx, "feat_wt/layer-a", "", opts, &buf)
	if err == nil {
		t.Fatal("want a refusal")
	}
	_, command, ok := strings.Cut(err.Error(), " holds feat_wt/layer-b; to check out feat_wt/layer-a in another folder: wt checkout ")
	if !ok {
		t.Fatalf("the refusal should name the branch there and the command: %v", err)
	}
	if ps := PlanCheckout(ctx, "feat_wt/layer-a", "", opts).Problems; len(ps) != 1 || ps[0].Message != err.Error() {
		t.Errorf("the plan says %+v, want %q", ps, err)
	}
	args := strings.Fields(command)
	if len(args) != 2 {
		t.Fatalf("command %q", command)
	}
	if path, err := Checkout(ctx, args[0], args[1], opts, &buf); err != nil || filepath.Base(path) != "layer-a-3" {
		t.Errorf("the command it names should work: %q %v", path, err)
	}
	// No other folder helps a branch that has a worktree elsewhere.
	if _, err := Checkout(ctx, "feat_wt/layer-a", "", opts, &buf); err == nil || strings.Contains(err.Error(), "wt checkout") ||
		!strings.Contains(err.Error(), "branch feat_wt/layer-a is checked out at ") {
		t.Errorf("want the worktree it has: %v", err)
	}
}

// The command names the branch as it was asked for: of two remotes that have
// it, the one named, quoted for a shell. No command is named for a branch that
// is not there.
func TestCheckoutIntoATakenFolderKeepsTheRemoteThatWasNamed(t *testing.T) {
	t.Parallel()
	ctx, _ := kit.Open(testkit.CommittedRepo(t, testkit.MinimalConf), io.Discard)
	main := ctx.Repo.MainRoot
	tip := testkit.GitOut(t, main, "rev-parse", "HEAD")
	testkit.GitIn(t, main, "commit", "-q", "--allow-empty", "-m", "later")
	const branch = "topic$(id)"
	for remote, at := range map[string]string{"origin": "HEAD", "fork": tip} {
		testkit.GitIn(t, main, "remote", "add", remote, "https://git.example.localhost/"+remote)
		testkit.GitIn(t, main, "update-ref", "refs/remotes/"+remote+"/"+branch, at)
	}
	testkit.GitIn(t, main, "config", "checkout.defaultRemote", "origin")
	testkit.GitIn(t, main, "branch", "other")
	var buf bytes.Buffer
	opts := NewOptions{NoSetup: true}
	if _, err := Checkout(ctx, "other", "review", opts, &buf); err != nil {
		t.Fatal(err)
	}
	_, err := Checkout(ctx, "fork/"+branch, "review", opts, &buf)
	if err == nil || !strings.HasSuffix(err.Error(), "wt checkout 'fork/"+branch+"' review-2") {
		t.Errorf("want the branch as it was named, quoted: %v", err)
	}
	testkit.GitIn(t, main, "branch", "third")
	if _, err := Checkout(ctx, "third", "-dash", opts, &buf); err != nil {
		t.Fatal(err)
	}
	if _, err := Checkout(ctx, "fork/"+branch, "-dash", opts, &buf); err == nil || !strings.HasSuffix(err.Error(), "wt checkout -- 'fork/"+branch+"' -dash-2") {
		t.Errorf("want -- before a work name that reads as a flag: %v", err)
	}
	for _, p := range PlanCheckout(ctx, "missing", "review", opts).Problems {
		if strings.Contains(p.Message, "wt checkout") {
			t.Errorf("no folder helps a branch that is not there: %s", p.Message)
		}
	}
}
