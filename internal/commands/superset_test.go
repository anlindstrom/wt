package commands

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/anders-lindstrom/wt/internal/commands/kit"
	"github.com/anders-lindstrom/wt/internal/commands/testkit"
	"github.com/anders-lindstrom/wt/internal/config"
	"github.com/anders-lindstrom/wt/internal/github"
	"github.com/anders-lindstrom/wt/internal/gittest"
	"github.com/anders-lindstrom/wt/internal/superset"
)

// TestMain keeps this package off the machine running it: gittest.Isolate,
// XDG_CONFIG_HOME a directory of this run's own, probeSuperset answering "no
// Superset here", findGitHub "no gh here" and supersetHostCommand reading no
// process, until a test asks for another state.
func TestMain(m *testing.M) {
	restore := gittest.Isolate()
	dir, err := os.MkdirTemp("", "wt-commands-test")
	if err != nil {
		panic(err)
	}
	if err := os.Setenv("XDG_CONFIG_HOME", dir); err != nil {
		panic(err)
	}
	probeSuperset = func() superset.Status { return superset.Status{} }
	kit.FindGitHub = func() (github.CLI, bool) { return github.CLI{}, false }
	supersetHostCommand = func(int) (string, error) { return "", errors.New("no ps in tests") }
	code := m.Run()
	_ = os.RemoveAll(dir)
	restore()
	os.Exit(code)
}

// fakeSuperset writes a `superset` that answers projects/ws create for one
// project rooted at repoRoot, and points probeSuperset at it for this test.
// It returns the file every invocation's argv is appended to.
func fakeSuperset(t *testing.T, repoRoot string, running bool) string {
	t.Helper()
	dir := t.TempDir()
	log := filepath.Join(dir, "argv")
	exe := filepath.Join(dir, "superset")
	script := "#!/bin/sh\n" +
		"printf '%s\\n' \"$*\" >> " + log + "\n" +
		"case \"$1 $2\" in\n" +
		"  'projects list') echo '[{\"id\":\"p1\",\"name\":\"demo\",\"path\":\"" + repoRoot + "\"}]' ;;\n" +
		"  'ws create') echo '{\"workspace\":{\"id\":\"w1\"},\"alreadyExists\":false}' ;;\n" +
		"esac\n"
	if err := os.WriteFile(exe, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	stub(t, superset.Status{Exe: exe, Running: running})
	return log
}

// stub replaces the Superset state for one test.
func stub(t *testing.T, s superset.Status) {
	t.Helper()
	old := probeSuperset
	probeSuperset = func() superset.Status { return s }
	t.Cleanup(func() { probeSuperset = old })
}

// The happy path: a repository Superset knows, a running host, and a worktree
// wt has just made. Superset is asked to adopt the branch — never to create a
// checkout, which it already has.
func TestNewRegistersTheWorktreeWithSuperset(t *testing.T) {
	ctx, err := kit.Open(testkit.CommittedRepo(t, testkit.MinimalConf))
	if err != nil {
		t.Fatal(err)
	}
	testkit.OptIn(ctx)
	log := fakeSuperset(t, ctx.Repo.MainRoot, true)

	var out, errs bytes.Buffer
	path, err := New(ctx, "fix/login-crash", NewOptions{}, &errs)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if out.Len() != 0 {
		t.Errorf("stdout written by the command itself: %q", out.String())
	}
	if !strings.Contains(errs.String(), "✓ registered with Superset as a workspace of project demo") {
		t.Errorf("stderr = %q", errs.String())
	}
	want := []string{
		"projects list --local --json",
		"ws create --local --project p1 --name fix_wt/login-crash --branch fix_wt/login-crash --skip-branch-prefix --json",
	}
	if got := testkit.ArgvOf(t, log); strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("argv =\n  %q\nwant\n  %q", got, want)
	}
	if _, err := os.Stat(path); err != nil {
		t.Errorf("worktree not created: %v", err)
	}
}

// Every way Superset can be unusable leaves `wt new` doing exactly what it did
// before, saying at most one line about it — and saying nothing at all on a
// machine that has no Superset.
func TestNewSurvivesEverySupersetState(t *testing.T) {
	for name, tc := range map[string]struct {
		mode   config.SupersetMode
		status superset.Status
		want   string
	}{
		"not installed": {config.SupersetAuto, superset.Status{}, ""},
		"host stopped": {
			config.SupersetAuto, superset.Status{Exe: "/nope/superset"},
			"- Superset's host service is not running; not registered",
		},
		"status unreadable": {
			config.SupersetAuto, superset.Status{Exe: "/nope/superset", Err: testkit.ErrBoom},
			"- boom; not registered",
		},
		"running but no such binary": {
			config.SupersetAuto, superset.Status{Exe: "/nope/superset", Running: true},
			"- superset projects list --local --json failed",
		},
		"off": {config.SupersetOff, superset.Status{Exe: "/nope/superset"}, ""},
		"on and absent": {
			config.SupersetOn, superset.Status{},
			"! SUPERSET_REGISTER=on but no superset",
		},
		"on and stopped": {
			config.SupersetOn, superset.Status{Exe: "/nope/superset"},
			"! Superset's host service is not running",
		},
	} {
		t.Run(name, func(t *testing.T) {
			ctx, err := kit.Open(testkit.CommittedRepo(t, testkit.MinimalConf))
			if err != nil {
				t.Fatal(err)
			}
			testkit.OptIn(ctx)
			ctx.Config.SupersetRegister = tc.mode
			stub(t, tc.status)

			var errs bytes.Buffer
			path, err := New(ctx, "fix/login-crash", NewOptions{}, &errs)
			if err != nil {
				t.Fatalf("New: %v", err)
			}
			if _, err := os.Stat(path); err != nil {
				t.Errorf("worktree not created: %v", err)
			}
			if tc.want == "" {
				if line := supersetLine(errs.String()); line != "" {
					t.Errorf("stderr mentions Superset: %q", line)
				}
				return
			}
			if !strings.Contains(errs.String(), tc.want) {
				t.Errorf("stderr = %q, want it to contain %q", errs.String(), tc.want)
			}
		})
	}
}

// supersetLine is the first output line about Superset, ignoring worktree
// paths, which carry the test's own name and so the word.
func supersetLine(out string) string {
	for _, line := range strings.Split(out, "\n") {
		for _, marker := range []string{"- Superset", "! Superset", "! SUPERSET_REGISTER", "- SUPERSET_REGISTER", "registered with Superset"} {
			if strings.Contains(line, marker) {
				return line
			}
		}
	}
	return ""
}

// A branch that already has a workspace is Superset's answer, not wt's
// problem: nothing is duplicated and nothing fails.
func TestRegisterSupersetIsIdempotent(t *testing.T) {
	ctx, err := kit.Open(testkit.CommittedRepo(t, testkit.MinimalConf))
	if err != nil {
		t.Fatal(err)
	}
	testkit.OptIn(ctx)
	dir := t.TempDir()
	exe := filepath.Join(dir, "superset")
	script := "#!/bin/sh\n" +
		"case \"$1 $2\" in\n" +
		"  'projects list') echo '[{\"id\":\"p1\",\"name\":\"demo\",\"path\":\"" + ctx.Repo.MainRoot + "\"}]' ;;\n" +
		"  'ws create') echo '{\"workspace\":{\"id\":\"w1\"},\"alreadyExists\":true}' ;;\n" +
		"esac\n"
	if err := os.WriteFile(exe, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	stub(t, superset.Status{Exe: exe, Running: true})

	var errs bytes.Buffer
	if _, err := New(ctx, "fix/login-crash", NewOptions{}, &errs); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(errs.String(), "- Superset already had a workspace for fix_wt/login-crash") {
		t.Errorf("stderr = %q", errs.String())
	}
}

// --no-superset and --no-setup both keep Superset out of it: the second means
// "the checkout, nothing else", and a workspace is one of the else — Superset
// answers a new one by running the project's setup script.
func TestNewSkipsSupersetWhenAsked(t *testing.T) {
	for name, opts := range map[string]NewOptions{
		"--no-superset": {NoSuperset: true},
		"--no-setup":    {NoSetup: true},
	} {
		t.Run(name, func(t *testing.T) {
			ctx, err := kit.Open(testkit.CommittedRepo(t, testkit.MinimalConf))
			if err != nil {
				t.Fatal(err)
			}
			testkit.OptIn(ctx)
			log := fakeSuperset(t, ctx.Repo.MainRoot, true)
			var errs bytes.Buffer
			if _, err := New(ctx, "fix/login-crash", opts, &errs); err != nil {
				t.Fatal(err)
			}
			if got := testkit.ArgvOf(t, log); got != nil {
				t.Errorf("superset was run: %q", got)
			}
		})
	}
}

// Checkout goes through the same tail as New, so a branch someone else pushed
// reaches Superset the same way.
func TestCheckoutRegistersToo(t *testing.T) {
	main := testkit.CommittedRepo(t, testkit.MinimalConf)
	ctx, err := kit.Open(main)
	if err != nil {
		t.Fatal(err)
	}
	testkit.OptIn(ctx)
	testkit.GitIn(t, main, "branch", "fix_wt/from-elsewhere")
	log := fakeSuperset(t, ctx.Repo.MainRoot, true)

	var errs bytes.Buffer
	if _, err := Checkout(ctx, "fix_wt/from-elsewhere", "", NewOptions{}, &errs); err != nil {
		t.Fatal(err)
	}
	got := testkit.ArgvOf(t, log)
	if len(got) != 2 || !strings.Contains(got[1], "--branch fix_wt/from-elsewhere") {
		t.Errorf("argv = %q", got)
	}
}

// Doctor's Superset section: what state it found, and whether that state is a
// problem — which only SUPERSET_REGISTER=on makes it.
func TestDoctorReportsSupersetState(t *testing.T) {
	for name, tc := range map[string]struct {
		mode        config.SupersetMode
		status      superset.Status
		want        string
		wantProblem bool
	}{
		"absent under auto": {
			config.SupersetAuto, superset.Status{},
			"  - no superset on the PATH or at ~/.superset/bin", false,
		},
		"absent under on": {
			config.SupersetOn, superset.Status{},
			"  ! no superset on the PATH or at ~/.superset/bin", true,
		},
		"off": {
			config.SupersetOff, superset.Status{Exe: "/nope/superset", Running: true},
			"  - SUPERSET_REGISTER=off", false,
		},
		"stopped": {
			config.SupersetAuto, superset.Status{Exe: "/nope/superset"},
			"  - /nope/superset (version unknown) is installed but its host service is not running; start the Superset app", false,
		},
		// WORKAROUND(superset-stale-status): stale and nothing answered is a
		// stopped host, in the same words.
		"stale and silent": {
			config.SupersetOn, superset.Status{Exe: "/nope/superset", Stale: true, PID: 96249},
			"  ! /nope/superset (version unknown) is installed but its host service is not running; start the Superset app", true,
		},
	} {
		t.Run(name, func(t *testing.T) {
			ctx, err := kit.Open(testkit.CommittedRepo(t, testkit.MinimalConf))
			if err != nil {
				t.Fatal(err)
			}
			testkit.OptIn(ctx)
			ctx.Config.SupersetRegister = tc.mode
			stub(t, tc.status)

			var out bytes.Buffer
			problems, err := Doctor(ctx, &out)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(out.String(), tc.want) {
				t.Errorf("doctor said\n%s\nwant a line %q", out.String(), tc.want)
			}
			if (problems > 0) != tc.wantProblem {
				t.Errorf("problems = %d, want problem = %v", problems, tc.wantProblem)
			}
		})
	}
}

// The full report, when Superset is running and knows this repository.
func TestDoctorReportsAUsableSuperset(t *testing.T) {
	ctx, err := kit.Open(testkit.CommittedRepo(t, testkit.MinimalConf))
	if err != nil {
		t.Fatal(err)
	}
	testkit.OptIn(ctx)
	dir := t.TempDir()
	exe := filepath.Join(dir, "superset")
	script := "#!/bin/sh\n" +
		"case \"$1 $2\" in\n" +
		"  '--version ') echo 1.29.0 ;;\n" +
		"  'projects list') echo '[{\"id\":\"p1\",\"name\":\"demo\",\"path\":\"" + ctx.Repo.MainRoot + "\"}]' ;;\n" +
		"esac\n"
	if err := os.WriteFile(exe, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	stub(t, superset.Status{Exe: exe, Running: true})

	var out bytes.Buffer
	problems, err := Doctor(ctx, &out)
	if err != nil {
		t.Fatal(err)
	}
	if problems != 0 {
		t.Errorf("problems = %d, want 0:\n%s", problems, out.String())
	}
	for _, want := range []string{"(1.29.0), host service running", `✓ project "demo"`} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("doctor said\n%s\nwant %q", out.String(), want)
		}
	}
}

// staleSuperset is a `superset` the way 1.36.0 is beside the desktop app: its
// status calls the manifest stale while the host answers everything else.
// WORKAROUND(superset-stale-status), with every test that uses it.
func staleSuperset(t *testing.T, repoRoot string) string {
	t.Helper()
	return supersetSaying(t, repoRoot, `{"running":false,"stale":true,"pid":96249}`)
}

// supersetSaying is a 1.36.0 `superset` whose `status --json` prints status
// and whose host answers everything else. The real Probe is put in front of
// it, and it is first on the PATH. WORKAROUND(superset-stale-status)
func supersetSaying(t *testing.T, repoRoot, status string) string {
	t.Helper()
	dir := t.TempDir()
	log := filepath.Join(dir, "argv")
	script := "#!/bin/sh\n" +
		"printf '%s\\n' \"$*\" >> " + log + "\n" +
		"case \"$1 $2\" in\n" +
		"  'status --json') echo '" + status + "' ;;\n" +
		"  '--version ') echo 1.36.0 ;;\n" +
		"  'projects list') echo '[{\"id\":\"p1\",\"name\":\"demo\",\"path\":\"" + repoRoot + "\"}]' ;;\n" +
		"  'ws create') echo '{\"workspace\":{\"id\":\"w1\"},\"alreadyExists\":false}' ;;\n" +
		"esac\n"
	if err := os.WriteFile(filepath.Join(dir, "superset"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	old := probeSuperset
	probeSuperset = superset.Probe
	t.Cleanup(func() { probeSuperset = old })
	return log
}

// hostCommand answers for `ps` in this test, and returns the pids it was
// asked about. WORKAROUND(superset-stale-status)
func hostCommand(t *testing.T, line string, err error) *[]int {
	t.Helper()
	var asked []int
	old := supersetHostCommand
	supersetHostCommand = func(pid int) (string, error) {
		asked = append(asked, pid)
		return line, err
	}
	t.Cleanup(func() { supersetHostCommand = old })
	return &asked
}

// Superset's status calling a serving host stale does not stop a registration:
// the host is asked, answers, and the worktree is registered with no remark.
func TestNewRegistersThoughStatusCallsTheHostStale(t *testing.T) {
	ctx, err := kit.Open(testkit.CommittedRepo(t, testkit.MinimalConf))
	if err != nil {
		t.Fatal(err)
	}
	testkit.OptIn(ctx)
	log := staleSuperset(t, ctx.Repo.MainRoot)
	asked := hostCommand(t, "", nil)

	var errs bytes.Buffer
	if _, err := New(ctx, "fix/login-crash", NewOptions{}, &errs); err != nil {
		t.Fatalf("New: %v", err)
	}
	if !strings.Contains(errs.String(), "✓ registered with Superset as a workspace of project demo") {
		t.Errorf("stderr = %q", errs.String())
	}
	if strings.Contains(errs.String(), "not running") || strings.Contains(errs.String(), "stale") {
		t.Errorf("stderr remarks on Superset's state: %q", errs.String())
	}
	got := testkit.ArgvOf(t, log)
	if len(got) != 4 || got[0] != "status --json" || !strings.HasPrefix(got[3], "ws create --local --project p1 ") {
		t.Errorf("argv = %q, want status, the probe's read, the projects and ws create", got)
	}
	if len(*asked) != 0 {
		t.Errorf("ps was asked about %v; only doctor inspects a process", *asked)
	}
}

// Doctor says the host is running and that the stale manifest is Superset's
// own report, in one line, and never tells the person to start an app that is
// already up. It is no problem even for a repository that asked for Superset.
func TestDoctorSaysStatusIsWrongAboutARunningHost(t *testing.T) {
	ctx, err := kit.Open(testkit.CommittedRepo(t, testkit.MinimalConf))
	if err != nil {
		t.Fatal(err)
	}
	testkit.OptIn(ctx)
	ctx.Config.SupersetRegister = config.SupersetOn
	staleSuperset(t, ctx.Repo.MainRoot)

	var out bytes.Buffer
	problems, err := Doctor(ctx, &out)
	if err != nil {
		t.Fatal(err)
	}
	if problems != 0 {
		t.Errorf("problems = %d, want 0:\n%s", problems, out.String())
	}
	for _, want := range []string{
		"(1.36.0), host service running; `superset status` reports a stale manifest for pid 96249, which is Superset's bug — nothing to start\n",
		`✓ project "demo"`,
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("doctor said\n%s\nwant %q", out.String(), want)
		}
	}
	if strings.Contains(out.String(), "start the Superset app") {
		t.Errorf("doctor tells the person to start a running app:\n%s", out.String())
	}
}

// Doctor notices by itself when Superset has fixed its status: it calls a host
// running whose command line 1.36.0 would have refused. That is one line and
// never a problem. A host `status` always vouched for, one it still calls
// stale, one that is stopped and a pid that cannot be read say nothing.
// WORKAROUND(superset-stale-status)
func TestDoctorSaysWhenTheStaleWorkaroundCanGo(t *testing.T) {
	const (
		running = `{"running":true,"healthy":true,"pid":4242,"port":51234,"endpoint":"http://127.0.0.1:51234","uptimeSec":60}`
		desktop = "/Applications/Superset.app/Contents/MacOS/Superset /Applications/Superset.app/Contents/Resources/app.asar/dist/main/host-service.js"
		note    = "  - `superset status` now reports this host correctly (running, pid 4242, not a \"superset-host\" process); wt's stale-status workaround can be removed: grep wt's source for WORKAROUND(superset-stale-status)\n"
		plain   = "(1.36.0), host service running\n"
	)
	for name, tc := range map[string]struct {
		status       string
		command      string
		commandErr   error
		wantNote     bool
		wantLine     string
		wantProblems int
		wantAsked    int
	}{
		"running, the desktop app's host": {status: running, command: desktop, wantNote: true, wantLine: plain, wantAsked: 1},
		"running, a superset-host":        {status: running, command: "/usr/local/bin/superset-host", wantLine: plain, wantAsked: 1},
		"running, the pid cannot be read": {status: running, commandErr: errors.New("exit status 1"), wantLine: plain, wantAsked: 1},
		"running, no pid":                 {status: `{"running":true}`, command: desktop, wantLine: plain},
		"stale and answering": {
			status: `{"running":false,"stale":true,"pid":4242}`, command: desktop,
			wantLine: "host service running; `superset status` reports a stale manifest for pid 4242, which is Superset's bug — nothing to start\n",
		},
		"not running": {
			status: `{"running":false}`, command: desktop,
			wantLine: "its host service is not running; start the Superset app\n", wantProblems: 1,
		},
	} {
		t.Run(name, func(t *testing.T) {
			ctx, err := kit.Open(testkit.CommittedRepo(t, testkit.MinimalConf))
			if err != nil {
				t.Fatal(err)
			}
			testkit.OptIn(ctx)
			ctx.Config.SupersetRegister = config.SupersetOn
			supersetSaying(t, ctx.Repo.MainRoot, tc.status)
			asked := hostCommand(t, tc.command, tc.commandErr)

			var out bytes.Buffer
			problems, err := Doctor(ctx, &out)
			if err != nil {
				t.Fatal(err)
			}
			if got := strings.Contains(out.String(), note); got != tc.wantNote {
				t.Errorf("the note is there = %v, want %v:\n%s", got, tc.wantNote, out.String())
			}
			if !tc.wantNote && strings.Contains(out.String(), "workaround") {
				t.Errorf("doctor speaks of the workaround:\n%s", out.String())
			}
			if !strings.Contains(out.String(), tc.wantLine) {
				t.Errorf("doctor said\n%s\nwant %q", out.String(), tc.wantLine)
			}
			if problems != tc.wantProblems {
				t.Errorf("problems = %d, want %d:\n%s", problems, tc.wantProblems, out.String())
			}
			if len(*asked) != tc.wantAsked {
				t.Errorf("ps was asked about %v, want %d question(s)", *asked, tc.wantAsked)
			}
		})
	}
}

// supersetWithoutProject is a `superset` that knows some other repository, so
// the one under test is not one of its projects.
func supersetWithoutProject(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	log := filepath.Join(dir, "argv")
	exe := filepath.Join(dir, "superset")
	script := "#!/bin/sh\n" +
		"printf '%s\\n' \"$*\" >> " + log + "\n" +
		"case \"$1 $2\" in\n" +
		"  'projects list') echo '[{\"id\":\"p9\",\"name\":\"somewhere-else\",\"path\":\"/somewhere/else\"}]' ;;\n" +
		"  '--version ') echo 1.29.0 ;;\n" +
		"esac\n"
	if err := os.WriteFile(exe, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	stub(t, superset.Status{Exe: exe, Running: true})
	return log
}

// Most repositories are not Superset projects, and an integration that does
// not apply here says nothing. Under auto that is silence; a repository that
// asked for registration with SUPERSET_REGISTER=on is told.
func TestNewSaysNothingAboutARepositorySupersetDoesNotTrack(t *testing.T) {
	for name, tc := range map[string]struct {
		mode config.SupersetMode
		want string
	}{
		"auto": {config.SupersetAuto, ""},
		"on":   {config.SupersetOn, "! Superset has no project for "},
	} {
		t.Run(name, func(t *testing.T) {
			ctx, err := kit.Open(testkit.CommittedRepo(t, testkit.MinimalConf))
			if err != nil {
				t.Fatal(err)
			}
			testkit.OptIn(ctx)
			ctx.Config.SupersetRegister = tc.mode
			log := supersetWithoutProject(t)

			var errs bytes.Buffer
			if _, err := New(ctx, "fix/login-crash", NewOptions{}, &errs); err != nil {
				t.Fatal(err)
			}
			if tc.want == "" {
				if line := supersetLine(errs.String()); line != "" {
					t.Errorf("stderr mentions Superset: %q", line)
				}
			} else if !strings.Contains(errs.String(), tc.want) {
				t.Errorf("stderr = %q, want it to contain %q", errs.String(), tc.want)
			}
			// Either way the projects were read: the silence is about what
			// was found, not about wt declining to look.
			if got := testkit.ArgvOf(t, log); len(got) != 1 || !strings.HasPrefix(got[0], "projects list") {
				t.Errorf("argv = %q, want the project listing alone", got)
			}
		})
	}
}

// `wt doctor` names the state whatever the mode: it is where you go to read
// why nothing is being registered.
func TestDoctorAlwaysNamesAMissingSupersetProject(t *testing.T) {
	for name, mode := range map[string]config.SupersetMode{
		"auto": config.SupersetAuto,
		"on":   config.SupersetOn,
	} {
		t.Run(name, func(t *testing.T) {
			ctx, err := kit.Open(testkit.CommittedRepo(t, testkit.MinimalConf))
			if err != nil {
				t.Fatal(err)
			}
			testkit.OptIn(ctx)
			ctx.Config.SupersetRegister = mode
			supersetWithoutProject(t)

			var out bytes.Buffer
			problems, err := Doctor(ctx, &out)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(out.String(), "no Superset project for "+ctx.Repo.MainRoot) {
				t.Errorf("doctor said\n%s", out.String())
			}
			if want := mode == config.SupersetOn; (problems > 0) != want {
				t.Errorf("problems = %d, want problem = %v", problems, want)
			}
		})
	}
}

// A worktree with no branch has nothing Superset can adopt: Superset takes the
// checkout git already has for a named branch.
func TestRegisterSupersetNeedsABranch(t *testing.T) {
	main := testkit.CommittedRepo(t, testkit.MinimalConf)
	ctx, err := kit.Open(main)
	if err != nil {
		t.Fatal(err)
	}
	testkit.OptIn(ctx)
	log := fakeSuperset(t, ctx.Repo.MainRoot, true)
	path := ctx.Scheme().Dir("fix", "detached")
	testkit.GitIn(t, main, "worktree", "add", "--detach", path, "HEAD")

	var errs bytes.Buffer
	registerSuperset(ctx, path, &errs)
	if !strings.Contains(errs.String(), path+" is not on a branch; not registered with Superset") {
		t.Errorf("stderr = %q", errs.String())
	}
	if got := testkit.ArgvOf(t, log); got != nil {
		t.Errorf("superset was asked to adopt a worktree with no branch: %q", got)
	}
}

// Provisioning that failed does not cost the registration: the worktree is on
// disk and on its branch, which is all Superset is told.
func TestRegisterSupersetRunsEvenWhenSetupFailed(t *testing.T) {
	main := testkit.CommittedRepo(t, testkit.MinimalConf)
	// A provision.sh that fails is the one thing Setup reports and carries on
	// from; the worktree is made either way.
	dir := filepath.Join(main, "bin", "worktree")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "provision.sh"),
		[]byte("#!/bin/sh\necho 'provisioning broke' >&2\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	testkit.GitIn(t, main, "add", "-A")
	testkit.GitIn(t, main, "commit", "-qm", "provision")
	ctx, err := kit.Open(main)
	if err != nil {
		t.Fatal(err)
	}
	testkit.OptIn(ctx)
	log := fakeSuperset(t, ctx.Repo.MainRoot, true)

	var errs bytes.Buffer
	if _, err := New(ctx, "fix/login-crash", NewOptions{}, &errs); err == nil {
		t.Fatal("a provision.sh that failed was not reported")
	}
	if !strings.Contains(errs.String(), "✓ registered with Superset") {
		t.Errorf("stderr = %q, want the registration to have gone ahead", errs.String())
	}
	if got := testkit.ArgvOf(t, log); len(got) != 2 {
		t.Errorf("argv = %q, want the listing and the create", got)
	}
}

// `wt pr checkout` is the third creating command, and goes through the same
// tail: its worktree is registered too.
func TestPRCheckoutRegistersWithSuperset(t *testing.T) {
	ctx, err := kit.Open(testkit.CommittedRepo(t, testkit.MinimalConf))
	if err != nil {
		t.Fatal(err)
	}
	testkit.OptIn(ctx)
	testkit.FakeGitHub(t, testkit.OpenPR(12, "portal_fixes", "Invoices keep their totals"))
	log := fakeSuperset(t, ctx.Repo.MainRoot, true)

	var errs bytes.Buffer
	if _, err := PRCheckout(ctx, 12, PROptions{}, &errs); err != nil {
		t.Fatalf("PRCheckout: %v", err)
	}
	got := testkit.ArgvOf(t, log)
	if len(got) != 2 || !strings.Contains(got[1], "--branch portal_fixes") {
		t.Errorf("argv = %q, want the pull request's own branch registered", got)
	}
}
