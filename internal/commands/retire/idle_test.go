package retire

import (
	"testing"
	"time"
)

// Not knowing when it was last used is not knowing it is idle.
func TestAWorktreeWhoseLastUseCannotBeReadIsKept(t *testing.T) {
	t.Parallel()
	idle := readIdle(t.TempDir(), time.Hour)
	if code, why := idle.kept(); code != KeptLastUseUnknown || why == "" || !idle.LastUsed.IsZero() {
		t.Errorf("got %q %q", code, why)
	}
	if code, why := readIdle(t.TempDir(), 0).kept(); code != "" || why != "" {
		t.Errorf("nobody asked, and got %q %q", code, why)
	}
}
