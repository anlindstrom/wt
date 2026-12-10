package gittest

import (
	"flag"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"testing"
)

// ownProcess names, in the environment of a test binary OwnProcess started,
// the one test it is there to run.
const ownProcess = "WT_TEST_OWN_PROCESS"

// OwnProcess runs the calling test in a process of its own, so a test that
// changes what a process shares (its environment, its PATH, a package
// variable, the signals it sends its children) runs beside the package's
// parallel tests instead of holding them up. It is the test's first
// statement:
//
//	if gittest.OwnProcess(t) {
//		return
//	}
//
// In the test binary go test started it marks the test parallel, runs the
// binary again for this test alone, fails the test with what that printed
// when it failed, skips it when it was skipped there, and reports true. In
// that second process it reports false, and the test goes on as the only one
// there, free to call t.Setenv.
func OwnProcess(t *testing.T) (ran bool) {
	t.Helper()
	name := t.Name()
	if strings.Contains(name, "/") {
		t.Fatal("gittest.OwnProcess: call it from the test, not from a subtest")
	}
	if os.Getenv(ownProcess) == name {
		return false
	}
	t.Parallel()
	args := []string{"-test.run=^" + regexp.QuoteMeta(name) + "$", "-test.count=1", "-test.v"}
	if testing.Short() {
		args = append(args, "-test.short")
	}
	if timeout := flag.Lookup("test.timeout"); timeout != nil {
		args = append(args, "-test.timeout="+timeout.Value.String())
	}
	cmd := exec.Command(os.Args[0], args...) //nolint:gosec // G204: re-runs this test binary with its own test name
	cmd.Env = append(os.Environ(), ownProcess+"="+name)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("in its own process: %v\n%s", err, out)
	}
	if strings.Contains(string(out), "--- SKIP: "+name+" ") {
		t.Skipf("skipped in its own process:\n%s", out)
	}
	if !strings.Contains(string(out), "--- PASS: "+name+" ") {
		t.Fatalf("its own process did not run the test:\n%s", out)
	}
	return true
}
