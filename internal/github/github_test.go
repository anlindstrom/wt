package github

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/anlindstrom/wt/internal/gittest"
)

// fake writes a shell script as `gh` in its own directory and returns the CLI
// pointing at it. Every call to the real thing goes through argv, so a fake
// that records argv is what proves wt asks GitHub the right question.
func fake(t *testing.T, body string) (CLI, string) {
	t.Helper()
	dir := t.TempDir()
	log := filepath.Join(dir, "argv")
	exe := filepath.Join(dir, "gh")
	script := "#!/bin/sh\nprintf '%s\\n' \"$*\" >> " + log + "\n" + body + "\n"
	gittest.WriteExecutable(t, exe, script)
	return CLI{Exe: exe}, log
}

func argv(t *testing.T, log string) []string {
	t.Helper()
	b, err := os.ReadFile(log)
	if err != nil {
		return nil
	}
	return strings.Split(strings.TrimSpace(string(b)), "\n")
}

func TestFind(t *testing.T) {
	// Not parallel: sets environment variables for the whole test binary.
	onPath, _ := fake(t, "")
	t.Setenv("PATH", filepath.Dir(onPath.Exe))
	c, ok := Find()
	if !ok || c.Exe != onPath.Exe {
		t.Errorf("Find() = %q, %v; want the fake", c.Exe, ok)
	}

	t.Setenv("PATH", t.TempDir())
	if c, ok := Find(); ok {
		t.Errorf("Find() = %q on a PATH with no gh", c.Exe)
	}
}

// The version line carries the release date and a URL under it; the number
// alone is what a report wants.
func TestVersion(t *testing.T) {
	t.Parallel()
	c, _ := fake(t, `printf 'gh version 2.100.0 (2026-09-03)\nhttps://github.com/cli/cli\n'`)
	if got := c.Version(); got != "2.100.0" {
		t.Errorf("Version() = %q", got)
	}
	broken, _ := fake(t, `exit 1`)
	if got := broken.Version(); got != "" {
		t.Errorf("Version() = %q, want empty", got)
	}
}

func TestAuthenticated(t *testing.T) {
	t.Parallel()
	c, log := fake(t, `exit 0`)
	if err := c.Authenticated("github.com"); err != nil {
		t.Fatal(err)
	}
	if got := argv(t, log); len(got) != 1 || got[0] != "auth status --hostname github.com" {
		t.Errorf("argv = %q", got)
	}
	out, _ := fake(t, `echo "You are not logged into any GitHub hosts." >&2; exit 1`)
	if err := out.Authenticated("github.com"); err == nil {
		t.Error("a logged-out gh reported success")
	} else if !strings.Contains(err.Error(), "not logged into any GitHub hosts") {
		t.Errorf("err = %v, want gh's own complaint", err)
	}
}

// `wt pr list` is the one view that pays for the check rollup, and it is the
// only caller that does.
func TestOpenWithChecksArgv(t *testing.T) {
	t.Parallel()
	c, log := fake(t, `echo '[]'`)
	if _, err := c.OpenWithChecks(t.TempDir(), 100); err != nil {
		t.Fatal(err)
	}
	got := argv(t, log)
	if len(got) != 1 {
		t.Fatalf("argv = %q, want one call", got)
	}
	if !strings.HasPrefix(got[0], "pr list --state open --limit 100 --json ") {
		t.Errorf("argv = %q", got[0])
	}
	for _, field := range []string{"number", "headRefName", "baseRefName", "isDraft",
		"state", "reviewDecision", "isCrossRepository", "statusCheckRollup"} {
		if !strings.Contains(got[0], field) {
			t.Errorf("argv does not ask for %s: %q", field, got[0])
		}
	}
}

// Asking for the checks must not leave them in the shared field list, which
// `pr view` reads too: appending to it in place would poison it.
func TestOpenWithChecksDoesNotKeepTheChecksField(t *testing.T) {
	t.Parallel()
	c, log := fake(t, `case "$2" in list) echo '[]' ;; view) echo '{}' ;; esac`)
	if _, err := c.OpenWithChecks(t.TempDir(), 10); err != nil {
		t.Fatal(err)
	}
	if _, err := c.View(t.TempDir(), 7); err != nil {
		t.Fatal(err)
	}
	if got := argv(t, log); len(got) != 2 || strings.Contains(got[1], "statusCheckRollup") {
		t.Errorf("the second call asked for the checks: %q", got)
	}
}

func TestOpenWithChecksParsesPullRequests(t *testing.T) {
	t.Parallel()
	c, _ := fake(t, `echo '[{"number":12,"title":"Tidy","headRefName":"fix_wt/tidy","isDraft":false,`+
		`"state":"OPEN","reviewDecision":"APPROVED","isCrossRepository":false,`+
		`"author":{"login":"someone"},"headRepositoryOwner":{"login":"acme"},"url":"u"}]'`)
	prs, err := c.OpenWithChecks(t.TempDir(), 5)
	if err != nil {
		t.Fatal(err)
	}
	if len(prs) != 1 {
		t.Fatalf("got %d pull requests", len(prs))
	}
	p := prs[0]
	if p.Number != 12 || p.HeadRefName != "fix_wt/tidy" || p.AuthorLogin() != "someone" {
		t.Errorf("PR = %+v", p)
	}
	if p.StateLabel() != "approved" {
		t.Errorf("StateLabel() = %q", p.StateLabel())
	}
}

func TestViewArgv(t *testing.T) {
	t.Parallel()
	c, log := fake(t, `echo '{"number":7,"headRefName":"b","state":"MERGED"}'`)
	pr, err := c.View(t.TempDir(), 7)
	if err != nil {
		t.Fatal(err)
	}
	if pr.Number != 7 || pr.StateLabel() != "merged" {
		t.Errorf("PR = %+v", pr)
	}
	if got := argv(t, log); len(got) != 1 || !strings.HasPrefix(got[0], "pr view 7 --json ") {
		t.Errorf("argv = %q", got)
	}
}

// gh runs with the worktree as its working directory, because that is what
// makes it set the branch up there and nowhere else.
func TestCheckoutIntoRunsInTheWorktree(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	c, log := fake(t, `pwd >> `+filepath.Join(dir, "cwd"))
	if err := c.CheckoutInto(dir, 12); err != nil {
		t.Fatal(err)
	}
	if got := argv(t, log); len(got) != 1 || got[0] != "pr checkout 12" {
		t.Errorf("argv = %q", got)
	}
	b, err := os.ReadFile(filepath.Join(dir, "cwd"))
	if err != nil {
		t.Fatal(err)
	}
	// macOS spells a temporary directory two ways; the tail is the answer.
	if got := strings.TrimSpace(string(b)); !strings.HasSuffix(got, filepath.Base(dir)) {
		t.Errorf("gh ran in %q, want %q", got, dir)
	}
}

// gh's own complaint is what a person needs to see, not "exit status 1".
func TestRunQuotesGitHubsComplaint(t *testing.T) {
	t.Parallel()
	c, _ := fake(t, `echo "could not determine base repository" >&2; exit 1`)
	_, err := c.OpenWithChecks(t.TempDir(), 5)
	if err == nil || !strings.Contains(err.Error(), "could not determine base repository") {
		t.Errorf("err = %v", err)
	}
}

// A gh that never answers must not hold wt open. This is what makes the
// column in `wt list` safe: the deadline is the whole of the guarantee.
func TestRunDeadline(t *testing.T) {
	// Not parallel: bounds wall time against a real deadline.
	c, _ := fake(t, `sleep 30`)
	start := time.Now()
	_, err := c.PRsOnBranches(t.TempDir(), Remote{Slug: "t/demo"}, []string{"b"}, 200*time.Millisecond)
	if err == nil || !strings.Contains(err.Error(), "did not answer within") {
		t.Fatalf("err = %v, want a deadline", err)
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Errorf("waited %s, want the deadline to have cut it short", elapsed)
	}
}

// Broken JSON is an error, not an empty list that would read as "no pull
// requests".
func TestOpenWithChecksRejectsRubbish(t *testing.T) {
	t.Parallel()
	c, _ := fake(t, `echo 'not json'`)
	if _, err := c.OpenWithChecks(t.TempDir(), 5); err == nil {
		t.Error("rubbish parsed as an empty list")
	}
}

// The line between "no GitHub is set up here", which is silence, and "GitHub
// was supposed to answer and did not", which is a warning.
func TestNotLoggedIn(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		err  error
		want bool
	}{
		"gh's own advice": {
			errors.New("gh pr list failed: To get started with GitHub CLI, please run:  gh auth login"), true},
		"auth status's wording": {
			errors.New("gh auth status failed: You are not logged into any GitHub hosts"), true},
		// "authentication token" is not a phrase this matches on: gh writes it
		// about a token that is there and short of a scope as well, and
		// silencing that hides a 401 on a machine that is logged in. A gh
		// with no token at all says so in the same breath as `gh auth login`.
		"a token short of a scope": {
			errors.New("gh api graphql failed: HTTP 401: Bad credentials; " +
				"the authentication token is missing required scopes [read:org]"), false},
		"no token, with gh's advice": {
			errors.New("gh api graphql failed: authentication token not found for host " +
				"github.com. Try authenticating with: gh auth login"), true},
		"offline":  {errors.New("gh pr list failed: dial tcp: no route to host"), false},
		"a stall":  {errors.New("gh pr list did not answer within 2s"), false},
		"no error": {nil, false},
	} {
		t.Run(name, func(t *testing.T) {
			if got := NotLoggedIn(tc.err); got != tc.want {
				t.Errorf("NotLoggedIn(%v) = %v, want %v", tc.err, got, tc.want)
			}
		})
	}
}

// divergedStderr is what gh 2.100.0 wrote, on git 2.55, for `gh pr checkout`
// of a same-repository pull request whose head branch existed locally and had
// diverged: git's notices, its advice, its error, then gh's own last word.
const divergedStderr = `Previous HEAD position was b6b69e2 Merge pull request #66 from anders-lindstrom/feat_wt/sweep-pins
Switched to branch 'ci_wt/test-timeout'
hint: Diverging branches can't be fast-forwarded, you need to either:
hint:
hint: 	git merge --no-ff
hint:
hint: or:
hint:
hint: 	git rebase
hint:
hint: Disable this message with "git config set advice.diverging false"
fatal: Not possible to fast-forward, aborting.
failed to run git: exit status 128
`

// The line that says what went wrong is the one reported, wherever gh and
// git put it.
func TestRunReportsTheLineThatSaysWhatWentWrong(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct{ stderr, want string }{
		"git's error under its notices": {divergedStderr,
			"gh pr checkout 12 failed: fatal: Not possible to fast-forward, aborting."},
		"the last of several errors": {"error: first\nfatal: second\nfailed to run git: exit status 128\n",
			"gh pr checkout 12 failed: fatal: second"},
		"a fetch's rejected ref": {"From github.com:t/demo\n" +
			" ! [rejected]        refs/pull/12/head -> fixes  (non-fast-forward)\n" +
			"failed to run git: exit status 1\n",
			"gh pr checkout 12 failed: ! [rejected] refs/pull/12/head -> fixes (non-fast-forward)"},
		"gh's own complaint, on its first line": {"could not determine base repository\nsecond line\n",
			"gh pr checkout 12 failed: could not determine base repository"},
		"nothing on stderr": {"", "gh pr checkout 12 failed: exit status 1"},
	} {
		t.Run(name, func(t *testing.T) {
			said := filepath.Join(t.TempDir(), "stderr")
			if err := os.WriteFile(said, []byte(tc.stderr), 0o644); err != nil {
				t.Fatal(err)
			}
			c, _ := fake(t, `cat `+said+` >&2; exit 1`)
			err := c.CheckoutInto(t.TempDir(), 12)
			if err == nil || err.Error() != tc.want {
				t.Errorf("err = %v\nwant  %s", err, tc.want)
			}
		})
	}
}

// gh asks for a login on its first line. A reason taken from further down
// must not turn "not logged in" into a fault, wrapped or not.
func TestNotLoggedInReadsTheFirstLineOfAFailedCall(t *testing.T) {
	t.Parallel()
	c, _ := fake(t, `printf '%s\n' 'To get started with GitHub CLI, please run:  gh auth login' `+
		`'error: something further down' >&2; exit 1`)
	_, err := c.OpenWithChecks(t.TempDir(), 5)
	if err == nil || !strings.Contains(err.Error(), "error: something further down") {
		t.Fatalf("err = %v", err)
	}
	if !NotLoggedIn(err) {
		t.Errorf("NotLoggedIn(%v) = false", err)
	}
	if wrapped := fmt.Errorf("%w\n  and a second line", err); !NotLoggedIn(wrapped) {
		t.Errorf("NotLoggedIn(%v) = false once wrapped", wrapped)
	}
}

// gh passes on what the git it ran said, an address with its token included.
func TestAFailedCallShowsNoCredentials(t *testing.T) {
	c, _ := fake(t, `printf "fatal: \033[2Jcould not read Password for 'https://sEcReT@github.com'\n" >&2; exit 1`)
	_, err := c.run(t.TempDir(), time.Minute, "pr", "checkout", "12")
	if err == nil || !strings.HasSuffix(err.Error(), "[2Jcould not read Password for 'https://github.com'") {
		t.Errorf("err %v, want git's words without the token", err)
	}
}
