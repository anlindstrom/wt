package synccmd

import (
	"testing"

	"github.com/anlindstrom/wt/internal/commands/supersetws"
	"github.com/anlindstrom/wt/internal/commands/testkit"
)

// TestMain runs the tests off the machine: testkit.Main's fakes, and no
// Superset and no process read for its host, until a test asks for another
// state. Every run that rewrites its branch is held to what RewriteDue listed
// for its request.
func TestMain(m *testing.M) {
	testkit.Main(m, func() {
		supersetws.Probe = testkit.NoSuperset
		supersetws.HostCommand = testkit.NoHostCommand
		rebase = rebaseWithinDue
		testkit.AfterTests(withinDue)
	})
}
