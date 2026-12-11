package synccmd

import (
	"os/exec"
	"strings"
	"testing"
)

// The printed fold command is read by a shell as the arguments it was built
// from, whatever the names hold.
func TestFoldCommandQuotesForAShell(t *testing.T) {
	t.Parallel()
	for _, work := range []string{"tmp/line", "it's$HOME", "-x", "=y"} {
		command := foldCommand(work, &OntoTarget{Ref: "v$1"}, &StackLook{Autosquash: true}, false)
		out, err := exec.Command("sh", "-c", "printf '%s\\n' "+command).Output()
		if err != nil {
			t.Fatalf("%s: %v", command, err)
		}
		got := strings.Split(strings.TrimSuffix(string(out), "\n"), "\n")
		want := []string{"wt", "sync", "rebase", work, "--stack", "--autosquash", "--onto", "v$1"}
		if strings.HasPrefix(work, "-") {
			want = []string{"wt", "sync", "rebase", "--stack", "--autosquash", "--onto", "v$1", "--", work}
		}
		if strings.Join(got, "\x00") != strings.Join(want, "\x00") {
			t.Errorf("%s reads as %q", command, got)
		}
	}
}
