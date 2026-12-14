package admin

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/anlindstrom/wt/internal/commands/kit"
	"github.com/anlindstrom/wt/internal/commands/testkit"
	"github.com/anlindstrom/wt/internal/gittest"
)

func t3Repo(t *testing.T) (*kit.Context, string) {
	t.Helper()
	main := testkit.CommittedRepo(t, testkit.MinimalConf)
	ctx, err := kit.Open(main, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	return ctx, main
}

func TestT3EnableKeepsT3JSONOutOfGit(t *testing.T) {
	t.Parallel()
	ctx, main := t3Repo(t)
	for range 2 {
		if err := T3Enable(ctx, io.Discard); err != nil {
			t.Fatal(err)
		}
	}
	if create, err := t3Layout(filepath.Join(main, "t3.json")); err != nil || create != T3CreateCommand {
		t.Errorf("t3.json names %q, %v", create, err)
	}
	if got := gittest.Git(t, main, "status", "--porcelain", "t3.json"); got != "" {
		t.Errorf("t3.json shows in git status: %s", got)
	}
}

func TestT3DisableLeavesTheRepositoryAsItWas(t *testing.T) {
	t.Parallel()
	ctx, main := t3Repo(t)
	before := testkit.RepoState(t, main)
	if err := T3Enable(ctx, io.Discard); err != nil {
		t.Fatal(err)
	}
	if err := T3Disable(ctx, io.Discard); err != nil {
		t.Fatal(err)
	}
	if diff := testkit.StateDiff(before, testkit.RepoState(t, main)); diff != "" {
		t.Errorf("disable left something behind:\n%s", diff)
	}
}

// An exclusion a person wrote is theirs, and so is a file beside t3.json.
func TestT3EnableAndDisableLeaveWhatIsAPersons(t *testing.T) {
	t.Parallel()
	ctx, main := t3Repo(t)
	exclude := filepath.Join(main, ".git", "info", "exclude")
	testkit.WriteFile(t, main, ".git/info/exclude", "/t3.json\n")
	testkit.WriteFile(t, main, "t3.json.tmp", "mine\n")
	if err := T3Enable(ctx, io.Discard); err != nil {
		t.Fatal(err)
	}
	if err := T3Disable(ctx, io.Discard); err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]string{exclude: "/t3.json\n", filepath.Join(main, "t3.json.tmp"): "mine\n"} {
		if got, err := os.ReadFile(path); err != nil || string(got) != want {
			t.Errorf("%s holds %q, %v", path, got, err)
		}
	}
}

func TestDoctorSaysWhoMakesT3Worktrees(t *testing.T) {
	ctx, _ := t3Repo(t)
	t3 := t.TempDir()
	t.Setenv("T3CODE_HOME", t3)
	doctor := func() string {
		var out bytes.Buffer
		doctorT3(ctx, kit.NewFindings(&out))
		return out.String()
	}
	if got := doctor(); !strings.Contains(got, "not in use") {
		t.Errorf("without T3 Code: %s", got)
	}
	if err := os.Mkdir(filepath.Join(t3, "userdata"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got := doctor(); !strings.Contains(got, "wt t3 enable") {
		t.Errorf("before enable: %s", got)
	}
	if err := T3Enable(ctx, io.Discard); err != nil {
		t.Fatal(err)
	}
	if got := doctor(); !strings.Contains(got, "through wt") {
		t.Errorf("after enable: %s", got)
	}
}

// A t3.json wt did not write is the repository's: neither command touches it.
func TestT3LeavesAnotherT3JSONAlone(t *testing.T) {
	t.Parallel()
	ctx, main := t3Repo(t)
	testkit.WriteFile(t, main, "t3.json", `{"iconPath": "logo.svg"}`)
	before := testkit.RepoState(t, main)
	if err := T3Enable(ctx, io.Discard); err == nil || !strings.Contains(err.Error(), "worktreeLayout") {
		t.Errorf("enable: %v", err)
	}
	if err := T3Disable(ctx, io.Discard); err == nil {
		t.Error("disable took a file wt did not write")
	}
	if diff := testkit.StateDiff(before, testkit.RepoState(t, main)); diff != "" {
		t.Errorf("changed:\n%s", diff)
	}
}
