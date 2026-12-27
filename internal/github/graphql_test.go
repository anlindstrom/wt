package github

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

var demo = Remote{Name: "origin", Host: "github.com", Slug: "t/demo"}

// The whole point of the branch query: the question names the branch, so an
// answer cannot depend on how recently the pull request was touched.
func TestPRsOnBranchesAsksByBranch(t *testing.T) {
	t.Parallel()
	c, log := fake(t, `echo '{"data":{"repository":{"b0":{"nodes":[{"number":7,"headRefName":"old-work","state":"OPEN"}]},"b1":{"nodes":[]}}}}'`)
	prs, err := c.PRsOnBranches(t.TempDir(), demo, []string{"old-work", "nothing-here"}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(prs) != 1 || prs[0].Number != 7 {
		t.Fatalf("prs = %+v", prs)
	}
	got := argv(t, log)
	if len(got) != 1 {
		t.Fatalf("argv = %q, want one call for both branches", got)
	}
	for _, want := range []string{"api graphql", "owner=t", "repo=demo",
		"b0=old-work", "b1=nothing-here", "headRefName:$b0", "headRefName:$b1",
		"UPDATED_AT", "baseRefName"} {
		if !strings.Contains(got[0], want) {
			t.Errorf("argv does not carry %q: %q", want, got[0])
		}
	}
	if strings.Contains(got[0], "--limit") {
		t.Errorf("the branch query still lists by recency: %q", got[0])
	}
}

// A branch name travels as a GraphQL variable, never spliced into the query,
// so nothing a branch is called can change what is asked.
func TestPRsOnBranchesSendsBranchesAsVariables(t *testing.T) {
	t.Parallel()
	c, log := fake(t, `echo '{"data":{"repository":{"b0":{"nodes":[]}}}}'`)
	nasty := `x"){nodes{number}} evil:pullRequests(headRefName:"y`
	if _, err := c.PRsOnBranches(t.TempDir(), demo, []string{nasty}, 0); err != nil {
		t.Fatal(err)
	}
	got := argv(t, log)[0]
	query := got[strings.Index(got, "query=query("):]
	if strings.Contains(query, "evil:") {
		t.Errorf("a branch name reached the query text: %q", query)
	}
}

// More branches than one call carries is several calls, and every branch is
// still asked about.
func TestPRsOnBranchesBatches(t *testing.T) {
	t.Parallel()
	c, log := fake(t, `echo '{"data":{"repository":{}}}'`)
	branches := make([]string, BranchBatch+3)
	for i := range branches {
		branches[i] = fmt.Sprintf("work-%d", i)
	}
	if _, err := c.PRsOnBranches(t.TempDir(), demo, branches, 0); err != nil {
		t.Fatal(err)
	}
	got := argv(t, log)
	if len(got) != 2 {
		t.Fatalf("argv = %d calls, want 2", len(got))
	}
	// The alias starts again at b0 in each call, and the whole argument is
	// compared: "=work-1" is also there in "=work-10".
	for i, b := range branches {
		want := fmt.Sprintf("b%d=%s", i%BranchBatch, b)
		if !slices.Contains(strings.Fields(got[i/BranchBatch]), want) {
			t.Errorf("branch %q was never asked about: no %q in call %d", b, want, i/BranchBatch+1)
		}
	}
}

// The answers come back in the order the branches were asked in, so which
// pull request wins a branch with several is the same on every run. GraphQL
// gives an object, and ranging a Go map would not be.
func TestPRsOnBranchesKeepsTheOrderAsked(t *testing.T) {
	t.Parallel()
	c, _ := fake(t, `echo '{"data":{"repository":{`+
		`"b0":{"nodes":[{"number":1},{"number":2}]},`+
		`"b1":{"nodes":[{"number":3}]},`+
		`"b2":{"nodes":[{"number":4}]}}}}'`)
	prs, err := c.PRsOnBranches(t.TempDir(), demo, []string{"a", "b", "c"}, 0)
	if err != nil {
		t.Fatal(err)
	}
	var numbers []int
	for _, p := range prs {
		numbers = append(numbers, p.Number)
	}
	if fmt.Sprint(numbers) != "[1 2 3 4]" {
		t.Errorf("numbers = %v", numbers)
	}
}

func TestPRsOnBranchesAsksNothingForNoBranches(t *testing.T) {
	t.Parallel()
	c, log := fake(t, `echo 'unexpected'`)
	prs, err := c.PRsOnBranches(t.TempDir(), demo, nil, 0)
	if err != nil || prs != nil {
		t.Fatalf("prs = %v, err = %v", prs, err)
	}
	if got := argv(t, log); len(got) != 0 {
		t.Errorf("gh ran for no branches: %q", got)
	}
}

func TestPRsOnBranchesRejectsRubbish(t *testing.T) {
	t.Parallel()
	c, _ := fake(t, `echo 'not json'`)
	if _, err := c.PRsOnBranches(t.TempDir(), demo, []string{"a"}, 0); err == nil {
		t.Error("rubbish parsed as an empty answer")
	}
}

// One call answers both halves of the picker's question: who gh is logged in
// as, and who has been asked to review what.
func TestOpenPRsAndViewer(t *testing.T) {
	t.Parallel()
	c, log := fake(t, `echo '{"data":{"viewer":{"login":"morgan"},"repository":{"pullRequests":{"nodes":[`+
		`{"number":9,"headRefName":"fix-login","state":"OPEN","reviewRequests":{"nodes":[{"requestedReviewer":{"login":"Morgan"}}]}},`+
		`{"number":8,"headRefName":"other","state":"OPEN","reviewRequests":{"nodes":[]}}]}}}}'`)
	viewer, prs, err := c.OpenPRsAndViewer(t.TempDir(), demo, 100, 0)
	if err != nil {
		t.Fatal(err)
	}
	if viewer != "morgan" {
		t.Errorf("viewer = %q", viewer)
	}
	if len(prs) != 2 {
		t.Fatalf("prs = %+v", prs)
	}
	if !prs[0].WantsReviewFrom("morgan") {
		t.Error("#9 asks morgan to review it and did not say so")
	}
	if prs[1].WantsReviewFrom("morgan") {
		t.Error("#8 asks nobody and said it did")
	}
	if got := argv(t, log); len(got) != 1 || !strings.Contains(got[0], "viewer{login}") {
		t.Errorf("argv = %q", got)
	}
}

// A login nobody is is nobody: an empty viewer must not match an empty
// requested reviewer.
func TestWantsReviewFromNobody(t *testing.T) {
	t.Parallel()
	var p PR
	p.ReviewRequests.Nodes = append(p.ReviewRequests.Nodes, struct {
		RequestedReviewer Account `json:"requestedReviewer"`
	}{})
	if p.WantsReviewFrom("") {
		t.Error("an empty login matched an empty reviewer")
	}
}

// gh checks a fork's branch out under its own name unless that name is
// trunk's, where it prefixes the owner. A local someone/main is therefore a
// pull request GitHub calls main, and both have to be asked about.
func TestHeadRefNames(t *testing.T) {
	t.Parallel()
	got := HeadRefNames([]string{"fix_wt/login", "someone/main", "main", "fix_wt/login"}, "main")
	want := "[fix_wt/login someone/main main]"
	if fmt.Sprint(got) != want {
		t.Errorf("HeadRefNames = %v, want %s", got, want)
	}
}

func TestPRsOnBranchesNeedsAnOwnerAndRepo(t *testing.T) {
	t.Parallel()
	c, _ := fake(t, `echo '{}'`)
	if _, err := c.PRsOnBranches(t.TempDir(), Remote{Slug: "nonsense"}, []string{"a"}, 0); err == nil {
		t.Error("a slug that is not owner/repo was accepted")
	}
}

// PRsOnBranchesWithChecks asks for the checks on each pull request's last
// commit in the same call, and reads the answer, so the PR column can say
// whether they pass without a gh call per worktree. A commit with no checks
// has no rollup at all.
func TestPRsOnBranchesWithChecksAsksForTheChecks(t *testing.T) {
	t.Parallel()
	c, log := fake(t, `echo '{"data":{"repository":{"b0":{"nodes":[`+
		`{"number":7,"headRefName":"a","state":"OPEN","headCommit":{"nodes":[{"commit":{"statusCheckRollup":{"state":"FAILURE"}}}]}},`+
		`{"number":6,"headRefName":"a","state":"CLOSED","headCommit":{"nodes":[{"commit":{"statusCheckRollup":null}}]}}]}}}}'`)
	prs, refused, err := c.PRsOnBranchesWithChecks(t.TempDir(), demo, []string{"a"}, 0)
	if err != nil || refused != nil {
		t.Fatal(err, refused)
	}
	got := argv(t, log)
	if len(got) != 1 || !strings.Contains(got[0], headRollup) {
		t.Errorf("argv = %q, want the head commit's rollup asked for", got)
	}
	if len(prs) != 2 || prs[0].CheckState != "FAILURE" || prs[1].CheckState != "" {
		t.Errorf("prs = %+v, want #7 FAILURE and #6 with none", prs)
	}
}

// Everything but wt list and wt status asks the question it asked before the
// checks existed: sweep, remove and refs sweep pay nothing for them.
func TestPRsOnBranchesLeavesTheChecksOut(t *testing.T) {
	t.Parallel()
	c, log := fake(t, `echo '{"data":{"repository":{"b0":{"nodes":[{"number":7,"headRefName":"a","state":"OPEN",`+
		`"headCommit":{"nodes":[{"commit":{"statusCheckRollup":{"state":"FAILURE"}}}]}}]}}}}'`)
	prs, err := c.PRsOnBranches(t.TempDir(), demo, []string{"a"}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if got := argv(t, log); len(got) != 1 || strings.Contains(got[0], "headCommit") || strings.Contains(got[0], "commits(") {
		t.Errorf("argv = %q, want no checks asked for", got)
	}
	if len(prs) != 1 || prs[0].CheckState != "" {
		t.Errorf("prs = %+v, want no check state", prs)
	}
}

// With the checks, a call carries ChecksBatch branches, not BranchBatch.
func TestPRsOnBranchesWithChecksBatchesSmaller(t *testing.T) {
	t.Parallel()
	c, log := fake(t, `echo '{"data":{"repository":{}}}'`)
	branches := make([]string, ChecksBatch+1)
	for i := range branches {
		branches[i] = fmt.Sprintf("work-%d", i)
	}
	if _, _, err := c.PRsOnBranchesWithChecks(t.TempDir(), demo, branches, 0); err != nil {
		t.Fatal(err)
	}
	if got := argv(t, log); len(got) != 2 {
		t.Errorf("argv = %d calls for %d branches, want 2", len(got), len(branches))
	}
}

// A token GitHub will not show the checks to still gets the pull requests:
// the call is made again without the checks, and what GitHub said comes back.
func TestPRsOnBranchesWithChecksAsksAgainWithoutThemWhenRefused(t *testing.T) {
	t.Parallel()
	c, log := fake(t, `case "$*" in *headCommit*)
  echo '{"data":{"repository":{"b0":{"nodes":[{"number":7,"headCommit":null}]}}},"errors":[{"type":"FORBIDDEN","path":["repository","b0","nodes",0,"headCommit"],"message":"Resource not accessible by personal access token"}]}'
  echo 'gh: Resource not accessible by personal access token' >&2
  exit 1 ;;
esac
echo '{"data":{"repository":{"b0":{"nodes":[{"number":7,"headRefName":"a","state":"OPEN"}]}}}}'`)
	prs, refused, err := c.PRsOnBranchesWithChecks(t.TempDir(), demo, []string{"a"}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if refused == nil || !strings.Contains(refused.Error(), "Resource not accessible") {
		t.Errorf("refused = %v, want what GitHub said", refused)
	}
	if len(prs) != 1 || prs[0].Number != 7 || prs[0].CheckState != "" {
		t.Errorf("prs = %+v, want #7 with no check state", prs)
	}
	if got := argv(t, log); len(got) != 2 || strings.Contains(got[1], "headCommit") {
		t.Errorf("argv = %q, want the second call without the checks", got)
	}
}

// Any other failure is the lookup's own, and is not asked again.
func TestPRsOnBranchesWithChecksFailsOnAnythingElse(t *testing.T) {
	t.Parallel()
	c, log := fake(t, `echo 'GraphQL: Could not resolve to a Repository with the name "t/demo". (repository)' >&2; exit 1`)
	_, refused, err := c.PRsOnBranchesWithChecks(t.TempDir(), demo, []string{"a"}, 0)
	if err == nil || refused != nil {
		t.Errorf("err = %v, refused = %v; want the failure as err", err, refused)
	}
	if got := argv(t, log); len(got) != 1 {
		t.Errorf("argv = %q, want one call", got)
	}
}
