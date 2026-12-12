package syncfix

import (
	"strings"
	"testing"

	"github.com/anlindstrom/wt/internal/commands/testkit"
	"github.com/anlindstrom/wt/internal/gittest"
	"github.com/anlindstrom/wt/internal/wtsync"
)

// A record that does not name the fixups, as an older wt wrote it, closes
// nothing rather than guess.
func TestAResumeOfARecordThatNamesNoFixupClosesNothing(t *testing.T) {
	t.Parallel()
	skipClosing(t)
	check := "each_commit:\n  - run: test ! -e b.txt || test -e '$PASS'\n"
	l := newClosingLine(t, noopStep+check, twoTargets...)
	if out, err := l.run("", nil); err == nil {
		t.Fatalf("run: want the check handed over\n%s", out)
	}
	rec := l.record()
	if rec.Noted == nil || len(rec.Noted.Fixups) != 2 {
		t.Fatalf("record %+v, want both fixups named", rec.Noted)
	}
	testkit.OlderRecord(t, testkit.StackRecordPath(l.ctx.Repo.MainRoot, rec.Epoch), "noted")
	gittest.WriteFile(t, l.passWhen, "")
	out, err := l.resume()
	if err != nil {
		t.Fatalf("resume: %v\n%s", err, out)
	}
	wantClosing(t, out)
}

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
