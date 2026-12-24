package git

import (
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// The shell functions run commands of their own, so they hold the list a
// second time.
func TestShellLeavesTheSameVariables(t *testing.T) {
	data, err := os.ReadFile("../../shell/wt.sh")
	if err != nil {
		t.Fatal(err)
	}
	body := regexp.MustCompile(`(?s)_wt_leave_callers_repo\(\) \{\s*unset (.*?)\n\}`).FindSubmatch(data)
	if body == nil {
		t.Fatal("shell/wt.sh has no _wt_leave_callers_repo that unsets variables")
	}
	got := strings.Fields(strings.ReplaceAll(string(body[1]), "\\\n", " "))
	want := slices.Clone(repositoryVars)
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("shell/wt.sh unsets %q, wt drops %q", got, want)
	}
}
