package synccmd

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/anlindstrom/wt/internal/commands/provision/provisiontest"
	"github.com/anlindstrom/wt/internal/commands/syncrun"
	"github.com/anlindstrom/wt/internal/commands/testkit"
	"github.com/anlindstrom/wt/internal/gittest"
)

// failGit puts a git on the PATH that fails the one command whose arguments
// contain match and runs the real git for everything else, so a test can
// break a single call in the middle of a sequence that must otherwise work.
func failGit(t *testing.T, match string) {
	t.Helper()
	gitPath, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	stub := t.TempDir()
	body := "#!/bin/sh\ncase \"$*\" in\n*'" + match + "'*) echo 'fatal: boom' >&2; exit 128 ;;\nesac\nexec " + gitPath + " \"$@\"\n"
	path := filepath.Join(stub, "git")
	gittest.WriteExecutable(t, path, body)
	// The first exec of a new file can be slow (macOS vets it); warm it so
	// no deadline under test is spent on that.
	if err := exec.Command(path, "--version").Run(); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", stub+string(os.PathListSeparator)+os.Getenv("PATH"))
}

// Reading the tip of a branch about to be pushed can fail. Returning there
// would take the run's whole report with it: the worktrees that did not
// finish would never be printed. It is named as a push that did not come off,
// and a branch whose tip is unread is not pushed.
func TestOfferPushKeepsTheReportWhenTheTipCannotBeRead(t *testing.T) {
	// In its own process: puts a fake git on the process-wide PATH.
	if gittest.OwnProcess(t) {
		return
	}
	if testing.Short() {
		t.Skip("integration: real repositories with an origin to push to")
	}
	ctx, bump := provisiontest.RunFixture(t, false)
	bare := testkit.PushOrigin(t, ctx)
	// Something for a push to carry: the fixture's origin already holds the
	// branch as it is.
	testkit.WriteFile(t, bump, "p.txt", "push me\n")
	testkit.GitOut(t, bump, "add", "-A")
	testkit.GitOut(t, bump, "commit", "-q", "-m", "ahead of origin")
	tip := testkit.GitOut(t, bump, "rev-parse", "HEAD")
	failGit(t, "rev-parse --verify --quiet refs/heads/feat_wt/bump^{commit}")

	var out bytes.Buffer
	_, failed, err := syncrun.OfferPush(ctx, &out, syncrun.PushAlways, syncrun.PushOptions{},
		[]syncrun.PushTarget{{Work: "bump", Branch: "feat_wt/bump", Path: bump, Tip: tip}})
	if err != nil {
		t.Fatalf("a tip that could not be read ended the run: %v\n%s", err, out.String())
	}
	if len(failed) != 1 || !strings.Contains(failed[0], "bump") {
		t.Fatalf("failed %v; the run's report must still name it", failed)
	}
	if !strings.Contains(out.String(), "not pushed: its tip could not be read") {
		t.Fatalf("out %s", out.String())
	}
	if testkit.Pushed(t, bare, bump) {
		t.Fatal("a branch whose tip could not be read was pushed")
	}
}
