package testkit

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/anlindstrom/wt/internal/agents"
	"github.com/anlindstrom/wt/internal/commands/kit"
	"github.com/anlindstrom/wt/internal/github"
	"github.com/anlindstrom/wt/internal/gittest"
)

var afterTests []func() error

// AfterTests adds a check of the whole run, made once every test has
// finished: an error fails the package. Call it from the fakes of Main.
func AfterTests(check func() error) { afterTests = append(afterTests, check) }

// Main runs a command package's tests off the machine running them:
// gittest.Isolate, XDG_CONFIG_HOME a directory of this run's own,
// kit.FindGitHub "no gh here", kit.FindTmutil "no tmutil here" and
// kit.MachineAgents NoAgents, then fakes,
// which put the hooks the package's tests reach in a state that reaches
// nothing real, until a test asks for another. It does not return. Keep it
// in step with TestMain in kit, which repeats these steps because kit cannot
// import testkit.
func Main(m *testing.M, fakes ...func()) {
	restore := gittest.Isolate()
	dir, err := os.MkdirTemp("", "wt-"+filepath.Base(os.Args[0])+"-")
	if err != nil {
		panic(err)
	}
	if err := os.Setenv("XDG_CONFIG_HOME", dir); err != nil {
		panic(err)
	}
	kit.FindGitHub = func() (github.CLI, bool) { return github.CLI{}, false }
	kit.MachineAgents = NoAgents
	kit.FindTmutil = NoTmutil
	kit.OrcaDataDir = NoOrca
	// A test that reads the real process table waits a minute for ps: it
	// answers in well under a second, but a machine running several test
	// suites at once has taken more than the 10 s wt gives it.
	agents.Deadline = time.Minute
	for _, fake := range fakes {
		fake()
	}
	code := m.Run()
	for _, check := range afterTests {
		if err := check(); err != nil {
			fmt.Fprintln(os.Stderr, "FAIL:", err)
			code = max(code, 1)
		}
	}
	if err := os.RemoveAll(dir); err != nil {
		fmt.Fprintln(os.Stderr, "testkit: leaked", dir+":", err)
	}
	restore()
	os.Exit(code)
}
