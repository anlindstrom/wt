package gittest

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestMain(m *testing.M) {
	restore := Isolate()
	code := m.Run()
	restore()
	os.Exit(code)
}

// A directory holding a claude stays on the PATH for everything else in it.
func TestHideClaudeKeepsTheRestOfItsDirectory(t *testing.T) {
	bin := t.TempDir()
	for _, name := range []string{"claude", "tool"} {
		WriteExecutable(t, filepath.Join(bin, name), "#!/bin/sh\n")
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	hideClaude(t.TempDir())
	if p, err := exec.LookPath("claude"); err == nil {
		t.Errorf("claude is still found, at %s", p)
	}
	p, err := exec.LookPath("tool")
	if err != nil || realPath(p) != realPath(filepath.Join(bin, "tool")) {
		t.Errorf("tool is %q, %v; want the one in %s", p, err, bin)
	}
}

// A devports on the machine is no more a part of a test than its claude.
func TestHideClaudeHidesDevportsToo(t *testing.T) {
	bin := t.TempDir()
	for _, name := range []string{"devports", "tool"} {
		WriteExecutable(t, filepath.Join(bin, name), "#!/bin/sh\n")
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	hideClaude(t.TempDir())
	if p, err := exec.LookPath("devports"); err == nil {
		t.Errorf("devports is still found, at %s", p)
	}
	if _, err := exec.LookPath("tool"); err != nil {
		t.Errorf("tool is gone: %v", err)
	}
}

func TestOlderComparesMajorAndMinor(t *testing.T) {
	t.Parallel()
	for text, want := range map[string]bool{
		"git version 2.54.0 (Apple Git-157)": true,
		"git version 2.55.1":                 true,
		"git version 2.56.0":                 false,
		"git version 2.100.0":                false,
		"git version 3.0.0":                  false,
		"git version 1.9.9":                  true,
		"unreadable":                         false,
	} {
		if got := older(text, MinGit); got != want {
			t.Errorf("older(%q, %s) = %v, want %v", text, MinGit, got, want)
		}
	}
}

func TestNeedRefusesWhatItCannotRead(t *testing.T) {
	t.Parallel()
	if why := tooOld("", MinGit); !strings.Contains(why, "no version") {
		t.Errorf("empty output passed: %q", why)
	}
	if why := tooOld("git: command garbled", MinGit); !strings.Contains(why, "garbled") {
		t.Errorf("unparseable output passed or hid the output: %q", why)
	}
	if why := tooOld("git version 2.54.0 (Apple Git-157)", MinGit); !strings.Contains(why, "2.54.0") {
		t.Errorf("an old git passed: %q", why)
	}
	if why := tooOld("git version 2.56.0", MinGit); why != "" {
		t.Errorf("a new enough git failed: %q", why)
	}
}

// A test its own process skipped is skipped, not passed.
func TestATestSkippedInItsOwnProcessIsSkipped(t *testing.T) {
	if OwnProcess(t) {
		t.Fatal("the test passed, though its own process skipped it")
	}
	t.Skip("skipped where the test runs, to see it skipped where go test reads it") //skip-ok: the skip is what the test checks
}

// The test goes on only in a process started for it, where it may change
// what a process shares.
func TestOwnProcessRunsTheTestInAProcessOfItsOwn(t *testing.T) {
	if OwnProcess(t) {
		return
	}
	t.Setenv("WT_TEST_OWN", "1")
}

// A template's copy is a repository of its own: git's recorded paths point
// into it, its checkouts are clean as built, and a change in one copy is not
// in the next.
func TestTemplateGivesEachTestItsOwnCopy(t *testing.T) {
	builds := 0
	get := func() (string, []string, Move) {
		return Template(t, "copy", 2, func(dirs []string) string {
			builds++
			main := NewRepo(t, dirs[0], "demo")
			WriteFile(t, filepath.Join(main, "a.txt"), "a\n")
			Git(t, main, "add", "-A")
			Git(t, main, "commit", "-q", "-m", "a")
			Git(t, main, "remote", "add", "origin", main)
			Git(t, main, "fetch", "-q", "origin")
			wt := filepath.Join(dirs[1], "feature")
			Git(t, main, "worktree", "add", "-q", "-b", "feature", wt)
			return wt
		})
	}
	built, dirs, move := get()
	main, wt := filepath.Join(dirs[0], "demo"), move(built)
	if wt != filepath.Join(dirs[1], "feature") {
		t.Fatalf("the worktree moved to %s, want it under %s", wt, dirs[1])
	}
	if got := Git(t, main, "remote", "get-url", "origin"); got != main {
		t.Errorf("origin is %s, want the copy %s", got, main)
	}
	if got := Git(t, wt, "rev-parse", "--path-format=absolute", "--git-common-dir"); got != filepath.Join(main, ".git") {
		t.Errorf("the worktree belongs to %s, want the copy's %s", got, main)
	}
	for _, dir := range []string{main, wt} {
		if got := Git(t, dir, "diff-files", "--name-only"); got != "" {
			t.Errorf("%s has stale index entries: %s", dir, got)
		}
	}
	WriteFile(t, filepath.Join(wt, "a.txt"), "changed\n")
	Git(t, main, "branch", "only-here")
	before := builds
	built, dirs, move = get()
	if builds != before {
		t.Errorf("the second copy built the template again")
	}
	if got, _ := os.ReadFile(filepath.Join(move(built), "a.txt")); string(got) != "a\n" {
		t.Errorf("the second copy has the first one's change: %q", got)
	}
	if got := Git(t, filepath.Join(dirs[0], "demo"), "branch", "--list", "only-here"); got != "" {
		t.Errorf("the second copy has the first one's branch")
	}
}

// A copy is read as it was built from a subtest with no name, whose
// directory go test would name with a #, a comment in a git config.
func TestTemplateCopiesIntoADirectoryAGitConfigCanName(t *testing.T) {
	t.Run("", func(t *testing.T) {
		_, dirs, _ := Template(t, "named", 1, func(dirs []string) string {
			main := NewRepo(t, dirs[0], "demo")
			Git(t, main, "remote", "add", "origin", main)
			return main
		})
		main := filepath.Join(dirs[0], "demo")
		if got := Git(t, main, "remote", "get-url", "origin"); got != main {
			t.Errorf("origin is %s, want the copy %s", got, main)
		}
	})
}

// A fixture keyed by a path of the test, as a declaration naming the test's
// log is, is no template: it is built where the test gets it, and not kept.
func TestAKeyNamingAPathOfTheTestBuildsForThatTestAlone(t *testing.T) {
	key := "own " + filepath.Join(t.TempDir(), "checked.log")
	built, dirs, move := Template(t, key, 1, func(dirs []string) string {
		return NewRepo(t, dirs[0], "demo")
	})
	if want := filepath.Join(dirs[0], "demo"); built != want || move(built) != want {
		t.Errorf("built at %s and moved to %s, want both the test's own %s", built, move(built), want)
	}
	templates.Lock()
	_, kept := templates.byKey[key]
	templates.Unlock()
	if kept {
		t.Errorf("the fixture of one test was kept as a template")
	}
}

// A test that writes to the template itself, through a path it never mapped
// to its copy, is found when the tests end.
func TestAWriteToATemplateIsFound(t *testing.T) {
	const key = "written"
	var built string
	Template(t, key, 1, func(dirs []string) string {
		built = NewRepo(t, dirs[0], "demo")
		return built
	})
	if got := writtenTemplates(); len(got) != 0 {
		t.Fatalf("copying a template changed %q", got)
	}
	Git(t, built, "branch", "stray")
	if got := writtenTemplates(); !slices.Equal(got, []string{key}) {
		t.Errorf("written = %q, want %q", got, key)
	}
	// Dropped, or the restore in TestMain fails this binary for it.
	templates.Lock()
	delete(templates.byKey, key)
	templates.Unlock()
}
