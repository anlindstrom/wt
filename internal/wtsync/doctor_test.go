package wtsync

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/anlindstrom/wt/internal/gittest"
	"github.com/anlindstrom/wt/internal/repo"
)

// findCheck fails the test if checks does not carry one named name.
func findCheck(t *testing.T, checks []Check, name string) Check {
	t.Helper()
	for _, c := range checks {
		if c.Name == name {
			return c
		}
	}
	t.Fatalf("no %s check among %v", name, checkNames(checks))
	return Check{}
}

func checkNames(checks []Check) []string {
	names := make([]string, len(checks))
	for i, c := range checks {
		names[i] = c.Name
	}
	return names
}

func TestDoctorOnAHealthyRepoIsAllOK(t *testing.T) {
	t.Parallel()
	dir, wt, _ := runRepo(t, nil, []map[string]string{{"b.txt": "b2\n"}})
	gitIn(t, dir, "config", "rerere.enabled", "true")
	// runRepo pins core.hooksPath to the repository's own hooks dir, so an
	// ambient global hooks path cannot make this test's hooks check fail.
	checks, err := Doctor(dir, "main", []repo.Worktree{{Path: wt, Branch: "feature"}}, DoctorOptions{Now: time.Now(), Keep: 30 * 24 * time.Hour, Docker: func() error { return nil }})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range checks {
		if !c.OK {
			t.Errorf("%s: %s", c.Name, c.Detail)
		}
	}
	names := []string{}
	for _, c := range checks {
		names = append(names, c.Name)
	}
	want := []string{"trunk", "declaration", "scripts", "rerere", "hooks", "submodules", "lfs", "safety-refs", "worktrees", "locks", "rebases", "stopped", "old-records"} // docker only with defer steps
	if !reflect.DeepEqual(names, want) {
		t.Fatalf("checks %v", names)
	}
}

func TestDoctorFlagsRerereOffWithAFix(t *testing.T) {
	t.Parallel()
	dir, wt, _ := runRepo(t, nil, nil)
	// Set explicitly, local: rerereCheck reads the effective config value
	// (what a rebase actually honours), so an ambient global
	// rerere.enabled=true on the developer's machine must not be able to
	// mask the "off" state this test asserts.
	gitIn(t, dir, "config", "rerere.enabled", "false")
	checks, err := Doctor(dir, "main", []repo.Worktree{{Path: wt, Branch: "feature"}}, DoctorOptions{Now: time.Now(), Keep: 30 * 24 * time.Hour, Docker: func() error { return nil }})
	if err != nil {
		t.Fatal(err)
	}
	c := findCheck(t, checks, "rerere")
	if c.OK {
		t.Fatal("expected rerere !OK")
	}
	if c.Fix == nil {
		t.Fatal("expected a fix")
	}
	if err := c.Fix(); err != nil {
		t.Fatal(err)
	}
	if got := gitIn(t, dir, "config", "--get", "rerere.enabled"); got != "true" {
		t.Fatalf("rerere.enabled = %q", got)
	}
}

func TestDoctorFlagsAnActivePreRebaseHook(t *testing.T) {
	t.Parallel()
	dir, wt, _ := runRepo(t, nil, nil)
	hooksPath := gitIn(t, dir, "config", "--get", "core.hooksPath")
	gittest.WriteExecutable(t, filepath.Join(hooksPath, "pre-rebase"), "#!/bin/sh\nexit 0\n")
	checks, err := Doctor(dir, "main", []repo.Worktree{{Path: wt, Branch: "feature"}}, DoctorOptions{Now: time.Now(), Keep: 30 * 24 * time.Hour, Docker: func() error { return nil }})
	if err != nil {
		t.Fatal(err)
	}
	c := findCheck(t, checks, "hooks")
	if c.OK {
		t.Fatal("expected hooks !OK")
	}
	if !strings.Contains(c.Detail, "pre-rebase") {
		t.Fatalf("detail %q does not name pre-rebase", c.Detail)
	}
}

func TestDoctorResolvesARelativeHooksPathAgainstTheMainRoot(t *testing.T) {
	t.Parallel()
	dir, wt, _ := runRepo(t, nil, nil)
	gitIn(t, dir, "config", "core.hooksPath", "myhooks")
	gittest.WriteExecutable(t, filepath.Join(dir, "myhooks", "post-rewrite"), "#!/bin/sh\nexit 0\n")
	checks, err := Doctor(dir, "main", []repo.Worktree{{Path: wt, Branch: "feature"}}, DoctorOptions{Now: time.Now(), Keep: 30 * 24 * time.Hour, Docker: func() error { return nil }})
	if err != nil {
		t.Fatal(err)
	}
	c := findCheck(t, checks, "hooks")
	if c.OK {
		t.Fatal("expected hooks !OK")
	}
	if !strings.Contains(c.Detail, "post-rewrite") {
		t.Fatalf("detail %q does not name post-rewrite", c.Detail)
	}
}

func TestDoctorFlagsAMissingScriptOnTrunk(t *testing.T) {
	t.Parallel()
	dir := repoWith(t, map[string]string{"a.txt": "a\n"}, nil, nil)
	yaml := "conflicts:\n  - paths: [a.txt]\n    strategy: script\n    run: bin/none\n"
	if err := os.WriteFile(filepath.Join(dir, ".wt-sync.yaml"), []byte(yaml), 0o644); err != nil {
		t.Fatal(err)
	}
	gitIn(t, dir, "add", "-A")
	gitIn(t, dir, "commit", "-q", "-m", "declare")
	gitIn(t, dir, "remote", "add", "origin", dir)
	gitIn(t, dir, "fetch", "-q", "origin")
	checks, err := Doctor(dir, "main", nil, DoctorOptions{Now: time.Now(), Keep: 30 * 24 * time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	c := findCheck(t, checks, "scripts")
	if c.OK {
		t.Fatal("expected scripts !OK")
	}
	if !strings.Contains(c.Detail, "bin/none") {
		t.Fatalf("detail %q does not name bin/none", c.Detail)
	}
}

func TestDoctorListsPrunableSafetyRefsWithAFix(t *testing.T) {
	t.Parallel()
	dir, wt, _ := runRepo(t, nil, nil)
	tip := gitIn(t, dir, "rev-parse", "HEAD")
	now := time.Now()
	epoch40 := now.Add(-40 * 24 * time.Hour).UnixNano()
	epoch50 := now.Add(-50 * 24 * time.Hour).UnixNano()
	if _, err := WriteSafety(dir, "feature", tip, epoch40); err != nil {
		t.Fatal(err)
	}
	if _, err := WriteSafety(dir, "feature", tip, epoch50); err != nil {
		t.Fatal(err)
	}
	checks, err := Doctor(dir, "main", []repo.Worktree{{Path: wt, Branch: "feature"}}, DoctorOptions{Now: now, Keep: 30 * 24 * time.Hour, Docker: func() error { return nil }})
	if err != nil {
		t.Fatal(err)
	}
	c := findCheck(t, checks, "safety-refs")
	if c.OK {
		t.Fatal("expected safety-refs !OK")
	}
	older := SafetyPrefix + "feature/" + strconv.FormatInt(epoch50, 10)
	if !strings.Contains(c.Detail, older) {
		t.Fatalf("detail %q does not name %s", c.Detail, older)
	}
	newer := SafetyPrefix + "feature/" + strconv.FormatInt(epoch40, 10)
	if strings.Contains(c.Detail, newer) {
		t.Fatalf("detail %q wrongly names the newest ref %s", c.Detail, newer)
	}
	if c.Fix == nil {
		t.Fatal("expected a fix")
	}
	if err := c.Fix(); err != nil {
		t.Fatal(err)
	}
	all, err := ListSafety(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 1 || all[0].Epoch != epoch40 {
		t.Fatalf("safety refs after fix: %+v", all)
	}
}

func TestDoctorFlagsAnExpiredLock(t *testing.T) {
	t.Parallel()
	dir, wt, _ := runRepo(t, nil, nil)
	gitDir, err := GitDir(wt)
	if err != nil {
		t.Fatal(err)
	}
	started := time.Now().Add(-31 * time.Minute)
	if _, err := Acquire(gitDir, started); err != nil {
		t.Fatal(err)
	}
	checks, err := Doctor(dir, "main", []repo.Worktree{{Path: wt, Branch: "feature"}}, DoctorOptions{Now: time.Now(), Keep: 30 * 24 * time.Hour, Docker: func() error { return nil }})
	if err != nil {
		t.Fatal(err)
	}
	c := findCheck(t, checks, "locks")
	if c.OK {
		t.Fatal("expected locks !OK")
	}
	if c.Fix == nil {
		t.Fatal("expected a fix")
	}
	if err := c.Fix(); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := ReadLock(gitDir); err != nil {
		t.Fatal(err)
	} else if ok {
		t.Fatal("lock still present after fix")
	}
}

func TestDoctorChecksDockerOnlyWhenAStepNeedsIt(t *testing.T) {
	t.Parallel()
	dir, wt, _ := runRepo(t, nil, nil)
	declare := func(steps string) []Check {
		t.Helper()
		yaml := "conflicts:\n  - paths: [v.txt]\n    strategy: owned-line\n    line: '^\\d'\n    rule: max-plus-patch\n" + steps
		if err := os.WriteFile(filepath.Join(dir, ".wt-sync.yaml"), []byte(yaml), 0o644); err != nil {
			t.Fatal(err)
		}
		gitIn(t, dir, "add", "-A")
		gitIn(t, dir, "commit", "-q", "--allow-empty", "-m", "declare")
		gitIn(t, dir, "fetch", "-q", "origin")
		checks, err := Doctor(dir, "main", []repo.Worktree{{Path: wt, Branch: "feature"}}, DoctorOptions{Now: time.Now(), Keep: 30 * 24 * time.Hour, Docker: func() error { return errors.New("no docker") }})
		if err != nil {
			t.Fatal(err)
		}
		return checks
	}
	for _, steps := range []string{"", "defer:\n  - run: echo hi\n", "each_commit:\n  - run: echo hi\n"} {
		for _, c := range declare(steps) {
			if c.Name == "docker" {
				t.Fatalf("docker check present with no step that needs it (%q): %+v", steps, c)
			}
		}
	}
	for _, steps := range []string{"defer:\n  - run: echo hi\n    needs: [docker]\n", "each_commit:\n  - run: echo hi\n    needs: [docker]\n"} {
		d := findCheck(t, declare(steps), "docker")
		if d.OK || !strings.Contains(d.Detail, "no docker") {
			t.Fatalf("%q: docker check %+v", steps, d)
		}
	}
}

func TestDoctorFlagsSubmodulesAndLFSOnTrunk(t *testing.T) {
	t.Parallel()
	dir, wt, _ := runRepo(t, nil, nil)
	if err := os.WriteFile(filepath.Join(dir, ".gitmodules"), []byte("[submodule \"x\"]\n\tpath = x\n\turl = https://example.com/x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "sub", ".gitattributes"), []byte("*.bin filter=lfs diff=lfs merge=lfs -text\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitIn(t, dir, "add", "-A")
	gitIn(t, dir, "commit", "-q", "-m", "add submodule and lfs attrs")
	gitIn(t, dir, "fetch", "-q", "origin")
	checks, err := Doctor(dir, "main", []repo.Worktree{{Path: wt, Branch: "feature"}}, DoctorOptions{Now: time.Now(), Keep: 30 * 24 * time.Hour, Docker: func() error { return nil }})
	if err != nil {
		t.Fatal(err)
	}
	sub := findCheck(t, checks, "submodules")
	if sub.OK {
		t.Fatal("expected submodules !OK")
	}
	lfs := findCheck(t, checks, "lfs")
	if lfs.OK {
		t.Fatal("expected lfs !OK")
	}
	if !strings.Contains(lfs.Detail, "sub/.gitattributes") {
		t.Fatalf("detail %q does not name sub/.gitattributes", lfs.Detail)
	}
}

// TestDoctorFlagsLFSAsAnErrorWhenTrunkDoesNotResolve pins down that an
// unresolvable origin/<trunk> is reported as a failure by the lfs check,
// not silently folded into "no LFS paths found". The trunk check is also
// !OK here; that is expected, not a competing assertion.
func TestDoctorFlagsLFSAsAnErrorWhenTrunkDoesNotResolve(t *testing.T) {
	t.Parallel()
	dir := repoWith(t, map[string]string{"a.txt": "a\n"}, nil, nil)
	// No origin remote at all, so origin/main cannot resolve.
	checks, err := Doctor(dir, "main", nil, DoctorOptions{Now: time.Now(), Keep: 30 * 24 * time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	lfs := findCheck(t, checks, "lfs")
	if lfs.OK {
		t.Fatal("expected lfs !OK when origin/main does not resolve")
	}
	if lfs.Detail == "" {
		t.Fatal("expected lfs detail to carry the error text")
	}
}

func TestDoctorNamesABrokenTrunkRef(t *testing.T) {
	t.Parallel()
	dir, _, _ := runRepo(t, nil, nil)
	gittestWrite(t, filepath.Join(dir, ".git", "refs", "remotes", "origin", "main"), "garbage\n")
	checks, err := Doctor(dir, "main", nil, DoctorOptions{Now: time.Now(), Keep: 30 * 24 * time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"trunk", "submodules", "lfs"} {
		if c := findCheck(t, checks, name); c.OK || !strings.Contains(c.Detail, "refs/remotes/origin/main is broken") {
			t.Errorf("%+v, want the broken ref named", c)
		}
	}
}

// A git that does not answer is reported as a failed check that says so,
// never read as a trunk that does not resolve or as a path that is absent.
func TestDoctorTreeChecksReportAGitThatDoesNotAnswer(t *testing.T) {
	// Not parallel: shortens git.GitTimeout and sets PATH.
	dir := repoWith(t, map[string]string{"a.txt": "a\n"}, nil, nil)
	for _, tc := range []struct {
		name        string
		passThrough []string
	}{
		{"the ref check hangs", nil},
		{"the lookup after it hangs", []string{"rev-parse"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			hangOnPath(t, "git", tc.passThrough...)
			for _, c := range []Check{
				treeFileCheck(dir, "main", ontoAt(dir, "main"), ".gitmodules", "submodules", "submodules are not handled by run"),
				lfsCheck(dir, "main", ontoAt(dir, "main")),
			} {
				if c.OK || !strings.Contains(c.Detail, "timed out") || strings.Contains(c.Detail, "does not resolve") {
					t.Errorf("%s: %+v, want a failure naming the deadline", c.Name, c)
				}
			}
		})
	}
}

func TestDoctorFlagsAWorktreeLeftMidRebase(t *testing.T) {
	t.Parallel()
	dir, wt, _ := runRepo(t, []map[string]string{{"a.txt": "a2\n"}}, []map[string]string{{"a.txt": "a3\n"}})
	if _, err := gittest.Try(t, wt, "rebase", "--no-update-refs", "--no-gpg-sign", "main"); err == nil {
		t.Fatal("rebase did not stop; the test is vacuous")
	}
	checks, err := Doctor(dir, "main", []repo.Worktree{{Path: dir, Branch: "main", IsMain: true}, {Path: wt, Branch: "feature"}}, DoctorOptions{Now: time.Now(), Keep: 30 * 24 * time.Hour, Docker: func() error { return nil }})
	if err != nil {
		t.Fatal(err)
	}
	c := findCheck(t, checks, "rebases")
	if c.OK {
		t.Fatal("expected rebases !OK")
	}
	if !strings.Contains(c.Detail, "feature") || !strings.Contains(c.Detail, "rebase --abort") {
		t.Fatalf("detail %q", c.Detail)
	}
	if c.Fix != nil {
		t.Fatal("rebases must not offer a fix")
	}
}

func TestDoctorLeavesAHandedOverRebaseToThePlanRow(t *testing.T) {
	t.Parallel()
	// git rebase --abort on a handover would leave its sidecar behind and the
	// branch reported as waiting forever; the plan row names resume instead.
	dir, wt, _, _ := handedOverRepo(t, 5, false)
	checks, err := Doctor(dir, "main", []repo.Worktree{{Path: dir, Branch: "main", IsMain: true}, {Path: wt, Branch: "feature", Rebasing: true}}, DoctorOptions{Now: time.Now(), Keep: 30 * 24 * time.Hour, Docker: func() error { return nil }})
	if err != nil {
		t.Fatal(err)
	}
	if c := findCheck(t, checks, "rebases"); !c.OK || strings.Contains(c.Detail, "rebase --abort") {
		t.Fatalf("rebases = %+v; a handed-over rebase is not stuck", c)
	}
}

// The fix runs after a person said yes, while a run may have broken the
// expired lock and taken a fresh one: the fix removes only the lock it was
// shown.
func TestDoctorFixLeavesAFreshLockTakenSinceTheCheck(t *testing.T) {
	t.Parallel()
	dir, wt, _ := runRepo(t, nil, nil)
	gitDir, err := GitDir(wt)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	if _, err := Acquire(gitDir, now.Add(-31*time.Minute)); err != nil {
		t.Fatal(err)
	}
	checks, err := Doctor(dir, "main", []repo.Worktree{{Path: wt, Branch: "feature"}}, DoctorOptions{Now: now, Keep: 30 * 24 * time.Hour, Docker: func() error { return nil }})
	if err != nil {
		t.Fatal(err)
	}
	c := findCheck(t, checks, "locks")
	if c.Fix == nil {
		t.Fatal("expected a fix")
	}
	fresh, err := Acquire(gitDir, now)
	if err != nil {
		t.Fatalf("a run could not take over the expired lock: %v", err)
	}
	if err := c.Fix(); err != nil {
		t.Fatal(err)
	}
	if got, ok, err := ReadLock(gitDir); err != nil || !ok || !got.Started.Equal(fresh.Started) {
		t.Fatalf("the fix removed the run's fresh lock: %+v ok=%v err=%v", got, ok, err)
	}
}
