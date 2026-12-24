package syncfix

import (
	"strings"
	"testing"

	"github.com/anlindstrom/wt/internal/wtsync"
)

// A fixup ahead of its context is closed like one not analysed.
func TestAFixupAheadOfItsContextIsClosed(t *testing.T) {
	t.Parallel()
	skipClosing(t)
	l := newClosingLine(t, loggedCheck,
		[3]string{"feat: a", "a.txt", "a\n"},
		[3]string{"feat: b", "t.txt", "one\n"},
		[3]string{"fixup! feat: a", "t.txt", "one\ntwo\n"})
	out, err := l.run("", nil)
	if err == nil || !strings.Contains(err.Error(), "needs you") {
		t.Fatalf("run: err %v, want the fixup handed over\n%s", err, out)
	}
	fixup := l.commit["fixup! feat: a"]
	if n := l.record().Noted; n == nil || len(n.Fixups) != 1 || n.Fixups[0] != (wtsync.NotedFixup{Fixup: fixup, State: wtsync.FixupAheadOfContext}) {
		t.Errorf("noted %+v, want the fixup ahead of its context", n)
	}
	wantClosing(t, out, l.id("fixup! feat: a")+": still unverified: the run stopped for you; wt sync resume tmp/rev goes on")
}
