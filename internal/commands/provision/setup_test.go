package provision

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

func TestSetupCopiesConfigDirsAndFiles(t *testing.T) {
	t.Parallel()
	main := testkit.FixtureRepo(t, "MAIN_BRANCH=\"main\"\nBUILD_INIT_ENABLED=false\n"+
		"DEVELOPER_CONFIG_DIRS=(.vscode)\nDEVELOPER_CONFIG_FILES=(\"nested/app.env\")\n")
	testkit.MustMkdir(t, filepath.Join(main, ".vscode"))
	testkit.MustWrite(t, filepath.Join(main, ".vscode", "settings.json"), "{}")
	testkit.MustWrite(t, filepath.Join(main, "nested", "app.env"), "K=V")

	target := t.TempDir()
	ctx, err := kit.Open(main, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if err := Setup(ctx, target, SetupOptions{SourceDir: main}, &buf); err != nil {
		t.Fatalf("Setup: %v", err)
	}
	if _, err := os.Stat(filepath.Join(target, ".vscode", "settings.json")); err != nil {
		t.Errorf("config dir not copied: %v", err)
	}
	if got := testkit.MustRead(t, filepath.Join(target, "nested", "app.env")); got != "K=V" {
		t.Errorf("config file not copied: %q", got)
	}
}

func TestSetupNeverOverwritesExistingFiles(t *testing.T) {
	t.Parallel()
	main := testkit.FixtureRepo(t, "MAIN_BRANCH=\"main\"\nBUILD_INIT_ENABLED=false\n"+
		"DEVELOPER_CONFIG_FILES=(\"app.env\")\n")
	testkit.MustWrite(t, filepath.Join(main, "app.env"), "FROM=source")
	target := t.TempDir()
	testkit.MustWrite(t, filepath.Join(target, "app.env"), "MINE=keep")

	ctx, _ := kit.Open(main, io.Discard)
	var buf bytes.Buffer
	if err := Setup(ctx, target, SetupOptions{SourceDir: main}, &buf); err != nil {
		t.Fatal(err)
	}
	if got := testkit.MustRead(t, filepath.Join(target, "app.env")); got != "MINE=keep" {
		t.Errorf("existing file was overwritten: %q", got)
	}
}

func TestSetupRunsProvisionScript(t *testing.T) {
	t.Parallel()
	main := testkit.FixtureRepo(t, testkit.MinimalConf)
	p := filepath.Join(main, "bin", "worktree", "provision.sh")
	gittest.WriteExecutable(t, p, "#!/bin/sh\necho provisioned > provisioned.txt\n")
	target := t.TempDir()
	ctx, _ := kit.Open(main, io.Discard)
	var buf bytes.Buffer
	if err := Setup(ctx, target, SetupOptions{SourceDir: main}, &buf); err != nil {
		t.Fatalf("Setup: %v", err)
	}
	if got := testkit.MustRead(t, filepath.Join(target, "provisioned.txt")); !strings.Contains(got, "provisioned") {
		t.Errorf("provision.sh did not run in the target: %q", got)
	}
}

// A failing build is a warning in the bash implementation. Setup must not
// return an error for it, or every agent that provisions would start failing.
func TestSetupBuildFailureIsAWarningNotAnError(t *testing.T) {
	t.Parallel()
	main := testkit.FixtureRepo(t, "MAIN_BRANCH=\"main\"\nBUILD_INIT_COMMAND=\"exit 3\"\n")
	target := t.TempDir()
	ctx, _ := kit.Open(main, io.Discard)
	var buf bytes.Buffer
	if err := Setup(ctx, target, SetupOptions{SourceDir: main}, &buf); err != nil {
		t.Fatalf("build failure should not be fatal: %v", err)
	}
	if !strings.Contains(buf.String(), "Warning") {
		t.Errorf("want a warning in the output:\n%s", buf.String())
	}
}

func TestSetupSkipBuild(t *testing.T) {
	t.Parallel()
	main := testkit.FixtureRepo(t, "MAIN_BRANCH=\"main\"\nBUILD_INIT_COMMAND=\"touch built.txt\"\n")
	target := t.TempDir()
	ctx, _ := kit.Open(main, io.Discard)
	var buf bytes.Buffer
	if err := Setup(ctx, target, SetupOptions{SourceDir: main, SkipBuild: true}, &buf); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(target, "built.txt")); err == nil {
		t.Error("build ran despite --no-build")
	}
}

func TestSetupPrintsItsSourceOnlyWhenGiven(t *testing.T) {
	t.Parallel()
	main := testkit.FixtureRepo(t, testkit.MinimalConf)
	ctx, _ := kit.Open(main, io.Discard)

	var named bytes.Buffer
	if err := Setup(ctx, t.TempDir(), SetupOptions{SourceDir: main, Source: "superset"}, &named); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(named.String(), "Setup run by superset") {
		t.Errorf("source not printed:\n%s", named.String())
	}

	var bare bytes.Buffer
	if err := Setup(ctx, t.TempDir(), SetupOptions{SourceDir: main}, &bare); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(bare.String(), "run by") {
		t.Errorf("no source given, yet one was printed:\n%s", bare.String())
	}
}

// Superset runs `wt setup "$SUPERSET_ROOT_PATH"` from the workspace it has
// already created, one segment off the canonical path. Setup provisions it
// where it stands — and has to say so, because a silent success there reads as
// a worktree that ended up somewhere nobody chose.
func TestSetupProvisionsASupersetWorktreeWhereItStands(t *testing.T) {
	t.Parallel()
	main := testkit.CommittedRepo(t, testkit.MinimalConf)
	ctx, _ := kit.Open(main, io.Discard)
	superset := filepath.Join(ctx.Repo.Parent, "demo_wt", "demo", "feat_wt", "thing")
	testkit.GitIn(t, main, "worktree", "add", "-q", "-b", "feat_wt/thing", superset)

	var buf bytes.Buffer
	if err := Setup(ctx, superset, SetupOptions{SourceDir: main}, &buf); err != nil {
		t.Fatalf("Setup: %v", err)
	}
	if _, err := os.Stat(superset); err != nil {
		t.Fatalf("setup moved the worktree: %v", err)
	}
	out := buf.String()
	if !strings.Contains(out, superset) {
		t.Errorf("setup does not say where it provisioned:\n%s", out)
	}
	if !strings.Contains(out, "Superset") {
		t.Errorf("want the layout named, so the path is not a surprise:\n%s", out)
	}
}

func TestSetupNamesTheWorktreeItProvisioned(t *testing.T) {
	t.Parallel()
	main := testkit.CommittedRepo(t, testkit.MinimalConf)
	ctx, _ := kit.Open(main, io.Discard)
	var buf bytes.Buffer
	path, err := New(ctx, "feat/thing", NewOptions{}, &buf)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(buf.String(), path) {
		t.Errorf("want the provisioned path reported:\n%s", buf.String())
	}
	if strings.Contains(buf.String(), "Superset") {
		t.Errorf("a canonical worktree needs no layout note:\n%s", buf.String())
	}
}

// A config entry that escapes the worktree must be refused, not silently
// written outside it.
func TestSetupRefusesConfigEntriesThatEscapeTheWorktree(t *testing.T) {
	t.Parallel()
	main := testkit.FixtureRepo(t, "MAIN_BRANCH=\"main\"\nBUILD_INIT_ENABLED=false\n"+
		"DEVELOPER_CONFIG_FILES=(\"../escaped.env\")\n")
	testkit.MustWrite(t, filepath.Join(filepath.Dir(main), "escaped.env"), "SECRET=1")

	target := filepath.Join(t.TempDir(), "wt")
	testkit.MustMkdir(t, target)
	ctx, _ := kit.Open(main, io.Discard)
	var buf bytes.Buffer
	if err := Setup(ctx, target, SetupOptions{SourceDir: main}, &buf); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(target), "escaped.env")); err == nil {
		t.Error("Setup wrote outside the worktree")
	}
	if !strings.Contains(buf.String(), "escapes the worktree") {
		t.Errorf("want a refusal message:\n%s", buf.String())
	}
}

// A branch that made a folder of the declared paths a symlink out of the
// worktree gets no copy through it, at the start of the path or halfway down;
// one that stays inside is followed, and what is there already is left alone.
func TestSetupCopiesNoConfigThroughASymlinkOutOfTheWorktree(t *testing.T) {
	t.Parallel()
	main := testkit.FixtureRepo(t, "MAIN_BRANCH=main\nBUILD_INIT_ENABLED=false\n"+
		"DEVELOPER_CONFIG_DIRS=(out/.idea a/b/out/.idea in/.idea)\n"+
		"DEVELOPER_CONFIG_FILES=(out/app.env a/b/out/deep/app.env in/app.env dangling.env inside.env there/app.env)\n")
	for _, f := range []string{"out/.idea/x", "a/b/out/.idea/x", "in/.idea/x", "out/app.env", "a/b/out/deep/app.env", "in/app.env", "dangling.env", "inside.env", "there/app.env"} {
		testkit.MustWrite(t, filepath.Join(main, f), "SECRET=1")
	}
	target, outside, there := t.TempDir(), t.TempDir(), t.TempDir()
	testkit.MustWrite(t, filepath.Join(there, "app.env"), "MINE=1")
	testkit.MustMkdir(t, filepath.Join(target, "a", "b"))
	testkit.MustMkdir(t, filepath.Join(target, "real"))
	for link, to := range map[string]string{"out": outside, "a/b/out": outside, "in": "real", "there": there,
		"dangling.env": filepath.Join(outside, "made.env"), "inside.env": "real/made.env"} {
		if err := os.Symlink(to, filepath.Join(target, link)); err != nil {
			t.Fatal(err)
		}
	}
	ctx, _ := kit.Open(main, io.Discard)
	var buf bytes.Buffer
	if err := Setup(ctx, target, SetupOptions{SourceDir: main}, &buf); err != nil {
		t.Fatal(err)
	}
	if entries, err := os.ReadDir(outside); err != nil || len(entries) != 0 {
		t.Errorf("made outside the worktree: %v, %v\n%s", entries, err, buf.String())
	}
	for _, entry := range []string{"out/.idea", "a/b/out/.idea", "out/app.env", "a/b/out/deep/app.env", "dangling.env"} {
		if !strings.Contains(buf.String(), " ! failed to copy "+entry+": ") {
			t.Errorf("%s is not refused by name\n%s", entry, buf.String())
		}
	}
	if b, err := os.ReadFile(filepath.Join(there, "app.env")); err != nil || string(b) != "MINE=1" || !strings.Contains(buf.String(), " - there/app.env already exists, skipping") {
		t.Errorf("there/app.env holds %q, %v\n%s", b, err, buf.String())
	}
	for _, f := range []string{"real/.idea/x", "real/app.env", "real/made.env"} {
		if _, err := os.Stat(filepath.Join(target, f)); err != nil {
			t.Errorf("%v\n%s", err, buf.String())
		}
	}
}

// Modelled on a real configuration: nested paths, and declared files
// that do not exist in the source. Everything present must arrive; everything
// absent must be skipped without failing the setup.
func TestSetupCopiesServerShapedConfig(t *testing.T) {
	t.Parallel()
	main := testkit.CommittedRepo(t, `MAIN_BRANCH="main"
BUILD_INIT_ENABLED=false
DEVELOPER_CONFIG_DIRS=(.cursor .claude .run .vscode .idea)
DEVELOPER_CONFIG_FILES=(
    "override.properties"
    "app/override.properties"
    "web/override.properties"
    "etc/tooling/local-overrides/config.yaml"
    "app/src/main/resources/application-local-secret.yaml"
)
`)
	// Present in the source — must be copied, including four levels deep.
	present := []string{
		"app/override.properties",
		"web/override.properties",
		"etc/tooling/local-overrides/config.yaml",
		"app/src/main/resources/application-local-secret.yaml",
	}
	for _, f := range present {
		testkit.MustWrite(t, filepath.Join(main, f), "value-of-"+f)
	}
	testkit.MustWrite(t, filepath.Join(main, ".claude", "settings.json"), "{}")
	// "override.properties" is deliberately absent, as it is in the real repo.

	target := t.TempDir()
	ctx, err := kit.Open(main, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if err := Setup(ctx, target, SetupOptions{SourceDir: main}, &buf); err != nil {
		t.Fatalf("a declared-but-absent file must not fail setup: %v", err)
	}
	for _, f := range present {
		if got := testkit.MustRead(t, filepath.Join(target, f)); got != "value-of-"+f {
			t.Errorf("%s: got %q", f, got)
		}
	}
	if _, err := os.Stat(filepath.Join(target, "override.properties")); err == nil {
		t.Error("a file absent from the source must not be invented")
	}
	if _, err := os.Stat(filepath.Join(target, ".claude", "settings.json")); err != nil {
		t.Errorf("config dir not copied: %v", err)
	}
}

// A failing provision step must not cost you the rest of the provisioning.
// Stopping early leaves a worktree with no dependencies either, which is
// strictly less usable than one that merely lacks secrets.
func TestSetupContinuesAfterProvisionFailure(t *testing.T) {
	t.Parallel()
	main := testkit.CommittedRepo(t, "MAIN_BRANCH=\"main\"\nBUILD_INIT_COMMAND=\"touch built.txt\"\n")
	p := filepath.Join(main, "bin", "worktree", "provision.sh")
	gittest.WriteExecutable(t, p, "#!/bin/sh\necho 'no AWS credentials' >&2\nexit 1\n")
	target := t.TempDir()
	ctx, _ := kit.Open(main, io.Discard)

	var buf bytes.Buffer
	err := Setup(ctx, target, SetupOptions{SourceDir: main}, &buf)
	if err == nil {
		t.Fatal("a failed provision must still be reported as an error")
	}
	if _, statErr := os.Stat(filepath.Join(target, "built.txt")); statErr != nil {
		t.Error("build initialisation should still have run")
	}
	out := buf.String()
	if !strings.Contains(out, "wt setup") {
		t.Errorf("output must say how to finish provisioning:\n%s", out)
	}
}
