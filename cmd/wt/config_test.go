package main

import (
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/anlindstrom/wt/internal/agents"
	"github.com/anlindstrom/wt/internal/commands/kit"
	"github.com/anlindstrom/wt/internal/commands/session"
	"github.com/anlindstrom/wt/internal/commands/testkit"
)

// TestMain runs the tests off the machine with testkit.Main. `wt config set`
// writes a real file under its XDG_CONFIG_HOME; the settings put there turn
// both integrations off, so a test running `wt list` cannot reach the gh or
// the Superset of whoever is running it. A test that wants one back writes
// its own file through userConfigIn.
func TestMain(m *testing.M) {
	testkit.Main(m, func() {
		settings := filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "wt", "config.toml")
		if err := os.MkdirAll(filepath.Dir(settings), 0o755); err != nil { //nolint:gosec // G703: under the XDG_CONFIG_HOME testkit.Main just made
			panic(err)
		}
		if err := os.WriteFile(settings, []byte("github = false\nsuperset = false\n"), 0o644); err != nil { //nolint:gosec // G703: as above
			panic(err)
		}
		if os.Getenv(builtDir) == "" {
			if err := os.Setenv(builtDir, filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "wt-bin")); err != nil {
				panic(err)
			}
		}
		session.SessionsDeadline = testkit.FakeClaudeDeadline
		// No session listed and no process read, but the claude listing a
		// person reads, which the tests answer with a fake claude on the PATH.
		machine := testkit.NoAgents
		machine.Claude = func(deadline time.Duration) ([]agents.Agent, bool, error) {
			return agents.ListClaudeSessionsWith(deadline, testkit.NoAncestors)
		}
		kit.MachineAgents = machine
	})
}

// userConfigIn gives one test its own XDG_CONFIG_HOME and returns the path
// the user file would have.
func userConfigIn(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	return filepath.Join(dir, "wt", "config.toml")
}

// The settings are per machine, not per repository, so every one of these has
// to answer from a directory that is not a checkout at all.
func TestUserConfigSubcommandsWorkOutsideARepository(t *testing.T) {
	want := userConfigIn(t)
	t.Chdir(t.TempDir())

	out, err := runCmd(t, "config", "path")
	if err != nil {
		t.Fatalf("config path: %v", err)
	}
	if strings.TrimSpace(out) != want {
		t.Errorf("config path = %q, want %q", strings.TrimSpace(out), want)
	}

	if _, err := os.Stat(want); err == nil {
		t.Error("printing the path created the file")
	}

	if out, err = runCmd(t, "config", "get", "github"); err != nil {
		t.Fatalf("config get: %v", err)
	}
	if strings.TrimSpace(out) != "true" {
		t.Errorf("config get github = %q, want the default true", out)
	}

	if out, err = runCmd(t, "config", "get", "superset"); err != nil || strings.TrimSpace(out) != "false" {
		t.Fatalf("config get superset = %q, %v; want the default false", out, err)
	}
	if out, err = runCmd(t, "config", "set", "superset", "true"); err != nil {
		t.Fatalf("config set: %v", err)
	} else if strings.TrimSpace(out) != "superset = true in "+want {
		t.Errorf("config set said %q, want %q", strings.TrimSpace(out), "superset = true in "+want)
	}
	if out, err = runCmd(t, "config", "get", "superset"); err != nil {
		t.Fatalf("config get: %v", err)
	}
	if strings.TrimSpace(out) != "true" {
		t.Errorf("config get superset = %q after setting it", out)
	}

	if _, err = runCmd(t, "config", "unset", "superset"); err != nil {
		t.Fatalf("config unset: %v", err)
	}
	if out, err = runCmd(t, "config", "get", "superset"); err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(out) != "false" {
		t.Errorf("config get superset = %q after unsetting it", out)
	}
}

func TestConfigSetRejectsAnUnknownKey(t *testing.T) {
	path := userConfigIn(t)
	t.Chdir(t.TempDir())

	out, err := runCmd(t, "config", "set", "superst", "true")
	if err == nil {
		t.Fatalf("accepted; it said %q", out)
	}
	if !strings.Contains(err.Error(), `unknown key "superst"`) {
		t.Errorf("err = %v", err)
	}
	if _, err := os.Stat(path); err == nil {
		t.Error("a rejected set wrote the file")
	}
}

func TestConfigSetRejectsANonBooleanValue(t *testing.T) {
	userConfigIn(t)
	t.Chdir(t.TempDir())

	if _, err := runCmd(t, "config", "set", "superset", "sometimes"); err == nil {
		t.Fatal("accepted a value that is not a boolean")
	} else if !strings.Contains(err.Error(), "true or false") {
		t.Errorf("err = %v, want it to say what a value looks like", err)
	}
}

// timemachine is a user key like the others: set, read back, listed by
// `wt config`, and refused when it is not a boolean.
func TestConfigHandlesTimeMachine(t *testing.T) {
	userConfigIn(t)
	t.Chdir(t.TempDir())

	if _, err := runCmd(t, "config", "set", "timemachine", "maybe"); err == nil {
		t.Fatal("accepted timemachine=maybe")
	}
	if _, err := runCmd(t, "config", "set", "timemachine", "false"); err != nil {
		t.Fatalf("config set: %v", err)
	}
	out, err := runCmd(t, "config", "get", "timemachine")
	if err != nil || strings.TrimSpace(out) != "false" {
		t.Errorf("config get timemachine = %q, %v after setting it false", out, err)
	}
	if out, err = runCmd(t, "config", "set", "--help"); err != nil || !strings.Contains(out, "timemachine — ") {
		t.Errorf("config set --help does not list timemachine: %q, %v", out, err)
	}
}

func TestConfigTimeMachineDefaultAndListing(t *testing.T) {
	// Not parallel: user config and cwd are shared.
	userConfigIn(t)
	t.Chdir(testkit.CommittedRepo(t, testkit.MinimalConf))
	want := strconv.FormatBool(runtime.GOOS == "darwin")
	checkDefault := func() {
		t.Helper()
		if out, err := runCmd(t, "config", "get", "timemachine"); err != nil || strings.TrimSpace(out) != want {
			t.Errorf("default timemachine = %q, %v; want %s", out, err, want)
		}
		out, err := runCmd(t, "config")
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, line := range strings.Split(out, "\n") {
			fields := strings.Fields(line)
			if len(fields) > 0 && fields[0] == "timemachine:" {
				found = true
				if len(fields) != 3 || fields[1] != want || fields[2] != "(default)" {
					t.Errorf("config listing line = %q, want %s (default)", line, want)
				}
			}
		}
		if !found {
			t.Error("config listing omits timemachine")
		}
	}
	checkDefault()
	if _, err := runCmd(t, "config", "set", "timemachine", "true"); err != nil {
		t.Fatal(err)
	}
	if out, err := runCmd(t, "config", "get", "timemachine"); err != nil || strings.TrimSpace(out) != "true" {
		t.Errorf("explicit timemachine = %q, %v; want true on every platform", out, err)
	}
	if out, err := runCmd(t, "config", "unset", "timemachine"); err != nil || !strings.Contains(out, "; back to "+want) {
		t.Errorf("unset = %q, %v; want default %s", out, err, want)
	}
	checkDefault()
	if out, err := runCmd(t, "config", "unset", "timemachine"); err != nil || !strings.Contains(out, "; it is "+want) {
		t.Errorf("unset absent = %q, %v; want default %s", out, err, want)
	}
}
