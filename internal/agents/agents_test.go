package agents

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/anlindstrom/wt/internal/git"
	"github.com/anlindstrom/wt/internal/gittest"
)

// An interrupt takes down a claude agents still running: it is in the
// registry git.Interrupt signals, which is what wt's signal handler calls,
// and its caller does not come back to act on the failure.
func TestInterruptTakesDownARunningClaudeAgents(t *testing.T) {
	// In its own process: Interrupt stops every change of its process for good.
	if gittest.OwnProcess(t) {
		return
	}
	if testing.Short() {
		t.Skip("kills a running claude agents process")
	}
	stub := t.TempDir()
	started := filepath.Join(stub, "started")
	claude := filepath.Join(stub, "claude")
	script := "#!/bin/sh\n[ \"$1\" = warm ] && exit 0\ntouch " + started + "\nexec sleep 30\n"
	gittest.WriteExecutable(t, claude, script)
	if err := exec.Command(claude, "warm").Run(); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", stub+string(os.PathListSeparator)+os.Getenv("PATH"))
	old := Deadline
	Deadline = time.Minute
	t.Cleanup(func() { Deadline = old })
	before := gittest.Parked()
	done := make(chan error, 1)
	go func() {
		_, err := ListAgents()
		done <- err
	}()
	waitForFile(t, started)
	if n := git.Interrupt(); n < 1 {
		t.Fatal("Interrupt signalled nothing: claude agents was not registered")
	}
	// Parked once the killed claude is reaped.
	gittest.WaitParked(t, before, 1)
	select {
	case err := <-done:
		t.Fatalf("ListAgents came back after the interrupt: %v", err)
	default:
	}
}

// A claude that never answers must not hold a run hostage. The stub's sleep
// is a child of sh that holds the output pipe, so the deadline has to take
// down the whole process group, not just sh.
func TestListAgentsGivesUpOnAClaudeThatDoesNotAnswer(t *testing.T) {
	// Not parallel: swaps the package-level Deadline and sets PATH.
	if testing.Short() {
		t.Skip("waits out a real deadline")
	}
	stub := t.TempDir()
	pidFile := filepath.Join(stub, "sleep.pid")
	script := "#!/bin/sh\n[ \"$1\" = warm ] && exit 0\nsleep 30 &\necho $! > " + pidFile + "\nwait\necho '[]'\n"
	claude := filepath.Join(stub, "claude")
	gittest.WriteExecutable(t, claude, script)
	// The first exec of a new file can be slow (macOS vets it), and a stub
	// killed before it started proves nothing about the process group.
	if err := exec.Command(claude, "warm").Run(); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", stub+string(os.PathListSeparator)+os.Getenv("PATH"))
	old := Deadline
	Deadline = 500 * time.Millisecond
	t.Cleanup(func() { Deadline = old })
	start := time.Now()
	_, err := ListAgents()
	if err == nil || !strings.Contains(err.Error(), "did not answer within") {
		t.Fatalf("err = %v", err)
	}
	if took := time.Since(start); took > 5*time.Second {
		t.Fatalf("took %s; the deadline did not hold", took)
	}
	data, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatalf("the stub never started its sleep, so the group kill is unproven: %v", err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil {
		t.Fatal(err)
	}
	for gone := time.Now().Add(2 * time.Second); syscall.Kill(pid, 0) == nil; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(gone) {
			_ = syscall.Kill(pid, syscall.SIGKILL)
			t.Fatalf("sleep %d outlived the deadline: only sh was killed", pid)
		}
	}
}

const agentsJSON = `[
 {"id":"a1","pid":11,"cwd":"/repo_wt/feat_wt/one","kind":"background","name":"fix it","state":"blocked","status":"idle"},
 {"id":"a2","pid":12,"cwd":"/repo_wt/feat_wt/two","kind":"interactive","name":"two-3a","status":"idle"},
 {"id":"a3","pid":13,"cwd":"/repo_wt/feat_wt/three","kind":"background","name":"finished","state":"done","status":"idle"},
 {"id":"a4","pid":14,"cwd":"/repo_wt/feat_wt/two/sub/dir","kind":"interactive","name":"deep","status":"busy"}
]`

func TestParseAgentsDropsFinishedSessions(t *testing.T) {
	t.Parallel()
	agents, err := ParseAgents([]byte(agentsJSON))
	if err != nil {
		t.Fatal(err)
	}
	if len(agents) != 3 {
		t.Fatalf("agents = %+v", agents)
	}
	for _, a := range agents {
		if a.State == "done" {
			t.Errorf("finished session kept: %+v", a)
		}
	}
}

// A background conversation opened in a terminal is listed twice under one
// session id: the terminal's row, with the process, and the background row,
// "blocked" with no process of its own. It is one session, the terminal's,
// so from inside it wt sees nobody else, and from outside it is as busy or
// idle as the terminal says.
func TestParseAgentsCountsAConversationOpenInATerminalOnce(t *testing.T) {
	t.Parallel()
	const listing = `[
 {"id":"3be7e2a1","cwd":"/repo_wt/fix_wt/one","kind":"background","sessionId":"3be7e2a1-854d","name":"one","state":"blocked"},
 {"pid":95554,"cwd":"/repo_wt/fix_wt/one","kind":"interactive","sessionId":"3be7e2a1-854d","name":"one","status":"idle"},
 {"id":"15fab73e","cwd":"/repo_wt/fix_wt/one","kind":"background","sessionId":"15fab73e-444d","name":"another conversation","state":"blocked"},
 {"id":"77aa","pid":300,"cwd":"/repo_wt/fix_wt/two","kind":"background","sessionId":"77aa-0001","name":"two","state":"working","status":"busy"},
 {"pid":301,"cwd":"/repo_wt/fix_wt/two","kind":"interactive","sessionId":"77aa-0001","name":"two","status":"idle"}
]`
	agents, err := ParseAgents([]byte(listing))
	if err != nil {
		t.Fatal(err)
	}
	one := SessionsAt(agents, "/repo_wt/fix_wt/one")
	if len(one) != 2 || one[0].PID != 95554 || one[0].ID != "3be7e2a1" || one[1].Name != "another conversation" {
		t.Fatalf("one = %+v, want the terminal's row under the background id, and the other conversation", one)
	}
	if !one[0].Idle() || !one[1].Idle() {
		t.Errorf("one = %+v, want the terminal's row idle, and the other conversation too: it is parked", one)
	}
	// From inside that terminal the conversation is the caller, and is gone.
	if rest := WithoutCaller(one, map[int]bool{95554: true}); len(rest) != 1 || rest[0].Name != "another conversation" {
		t.Errorf("from inside it wt still sees %+v", rest)
	}
	// A background row with a process of its own is somebody: both stay.
	if two := SessionsAt(agents, "/repo_wt/fix_wt/two"); len(two) != 2 {
		t.Errorf("two = %+v, want both rows of a conversation running twice", two)
	}
}

// A session id that is not text folds nothing and fails nothing: the listing
// the verbs act on does not depend on it.
func TestParseAgentsSurvivesASessionIDItCannotRead(t *testing.T) {
	t.Parallel()
	const listing = `[
 {"id":"a1","cwd":"/r","kind":"background","sessionId":7,"name":"one","state":"blocked"},
 {"pid":12,"cwd":"/r","kind":"interactive","sessionId":7,"name":"one","status":"idle"}
]`
	agents, err := ParseAgents([]byte(listing))
	if err != nil || len(agents) != 2 {
		t.Fatalf("agents = %+v, err = %v", agents, err)
	}
}

func TestSessionsAtMatchesTheWorktreeOrADirectoryInsideIt(t *testing.T) {
	t.Parallel()
	agents, _ := ParseAgents([]byte(agentsJSON))
	if a := SessionsAt(agents, "/repo_wt/feat_wt/one"); len(a) == 0 || a[0].Name != "fix it" {
		t.Errorf("one = %+v", a)
	}
	if a := SessionsAt(agents, "/repo_wt/feat_wt/two"); len(a) == 0 || a[0].Name != "two-3a" {
		t.Errorf("two = %+v", a)
	}
	if a := SessionsAt(agents, "/repo_wt/feat_wt/three"); len(a) != 0 {
		t.Errorf("three should be empty, got %+v", a)
	}
	if a := SessionsAt(agents, "/repo_wt/feat_wt/tw"); len(a) != 0 {
		t.Errorf("prefix of a path is not inside it, got %+v", a)
	}
}

func TestParseAgentsRejectsGarbage(t *testing.T) {
	t.Parallel()
	if _, err := ParseAgents([]byte("not json")); err == nil {
		t.Error("expected an error")
	}
}

func TestSessionsAtPutsFewerSegmentsFirstNotShorterStrings(t *testing.T) {
	t.Parallel()
	agents := []Agent{
		{Name: "shallow", Cwd: "/wt/aaaaaaaaaaaa", State: "blocked", Kind: "interactive"},
		{Name: "deep", Cwd: "/wt/a/b", State: "blocked", Kind: "interactive"},
	}
	a := SessionsAt(agents, "/wt")
	if len(a) == 0 || a[0].Name != "shallow" {
		t.Errorf("expected shallow (1 segment), got %+v", a)
	}
}

func TestIdleIsAnInteractiveSessionWithAnIdleStatus(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		a    Agent
		want bool
	}{
		{"interactive idle", Agent{Kind: "interactive", Status: "idle"}, true},
		{"interactive busy", Agent{Kind: "interactive", Status: "busy"}, false},
		{"background working", Agent{Kind: "background", State: "working", Status: "busy"}, false},
		{"background blocked on a question", Agent{Kind: "background", State: "blocked", Status: "idle"}, false},
		{"background blocked, its process still there", Agent{Kind: "background", State: "blocked", Status: "idle", PID: 62401}, false},
		{"background parked: blocked, no status, no process", Agent{Kind: "background", State: "blocked"}, true},
		{"background working with no status", Agent{Kind: "background", State: "working"}, false},
		{"background with a process and no status", Agent{Kind: "background", State: "blocked", PID: 62401}, false},
		{"background with no state", Agent{Kind: "background", Status: "idle"}, false},
		{"interactive with a state nobody has seen", Agent{Kind: "interactive", State: "blocked", Status: "idle"}, false},
		{"no status from an older claude", Agent{Kind: "interactive"}, false},
		{"a status nobody has seen", Agent{Kind: "interactive", Status: "starting"}, false},
	} {
		if got := tc.a.Idle(); got != tc.want {
			t.Errorf("%s: Idle() = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestSessionsAtListsEverySessionInTheWorktreeShallowestFirst(t *testing.T) {
	t.Parallel()
	agents, err := ParseAgents([]byte(agentsJSON))
	if err != nil {
		t.Fatal(err)
	}
	s := SessionsAt(agents, "/repo_wt/feat_wt/two")
	if len(s) != 2 || s[0].Name != "two-3a" || s[1].Name != "deep" {
		t.Fatalf("sessions = %+v", s)
	}
	if busy := s.Busy(); len(busy) != 1 || busy[0].Name != "deep" {
		t.Errorf("busy = %+v", busy)
	}
	byName := func(a *Agent) string { return a.Name }
	if got := s.Label(byName); got != "deep +1" {
		t.Errorf("a busy session leads the label: got %q", got)
	}
	parked := Sessions{{Name: "old-1", Kind: "interactive", Status: "idle"}, {Name: "new-2", Kind: "interactive", Status: "idle"}}
	if got := parked.Label(byName); got != "old-1 (idle) +1" {
		t.Errorf("idle label = %q", got)
	}
	if got := (Sessions{}).Label(byName); got != "" || (Sessions{}).Lead() != nil {
		t.Errorf("empty label = %q", got)
	}
	if SessionsAt(agents, "/repo_wt/feat_wt/three") != nil {
		t.Error("a done session is nobody")
	}
}

func TestSessionsAtResolvesASymlinkedWorktreePath(t *testing.T) {
	t.Parallel()
	resolved, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(resolved, link); err != nil {
		t.Fatal(err)
	}
	if s := SessionsAt([]Agent{{Name: "in-1", Cwd: resolved}}, link); len(s) != 1 {
		t.Fatalf("sessions = %+v", s)
	}
}

func TestArrivedIsWhatNobodyWasToldAbout(t *testing.T) {
	t.Parallel()
	told := Sessions{{ID: "a1", Name: "parked-1", Cwd: "/w"}, {Name: "no-id", Cwd: "/w"}}
	now := Sessions{{ID: "a1", Name: "renamed", Cwd: "/w"}, {Name: "no-id", Cwd: "/w"}, {ID: "a9", Name: "new-9", Cwd: "/w"}}
	if got := now.Arrived(told); len(got) != 1 || got[0].Name != "new-9" {
		t.Errorf("arrived = %+v", got)
	}
}

func TestWithoutCallerDropsTheSessionWtRunsUnder(t *testing.T) {
	t.Parallel()
	agents := []Agent{{Name: "me", PID: 100}, {Name: "other", PID: 200}, {Name: "no-pid"}}
	got := WithoutCaller(agents, map[int]bool{100: true})
	if len(got) != 2 || got[0].Name != "other" || got[1].Name != "no-pid" {
		t.Fatalf("got %+v", got)
	}
}

func TestAncestorsIncludeTheParentButNotThisProcess(t *testing.T) {
	t.Parallel()
	a, err := Ancestors()
	if err != nil {
		t.Fatal(err)
	}
	if !a[os.Getppid()] || a[os.Getpid()] {
		t.Fatalf("ancestors %v; parent %d, self %d", a, os.Getppid(), os.Getpid())
	}
}

// The listing a person reads keeps what the acting one drops: a finished
// session is still one to attach to. A conversation resumed in a terminal
// is listed twice under one session id, and the terminal's row is the one
// that says where it is.
func TestParseClaudeSessionsKeepsFinishedAndFoldsAResumedOne(t *testing.T) {
	t.Parallel()
	got, err := ParseClaudeSessions([]byte(`[
		{"id":"3f9a1c20","sessionId":"3f9a1c20-aaaa","name":"finished","kind":"background","state":"done","cwd":"/w/a","startedAt":1791540505653},
		{"id":"7c2e5b11","sessionId":"7c2e5b11-bbbb","name":"resumed","kind":"background","state":"blocked","cwd":"/w/b"},
		{"pid":4242,"sessionId":"7c2e5b11-bbbb","name":"resumed","kind":"interactive","status":"idle","cwd":"/w/b"},
		{"pid":4243,"name":"unsaved","kind":"interactive","status":"busy","cwd":"/w/c"}
	]`))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 {
		t.Fatalf("want three sessions, got %+v", got)
	}
	if got[0].Name != "finished" || got[0].StartedAt != 1791540505653 || !got[0].Attachable() {
		t.Errorf("want the finished background session kept, attachable: %+v", got[0])
	}
	if got[1].Kind != "interactive" || got[1].PID != 4242 || got[1].Attachable() {
		t.Errorf("want the resumed conversation as its terminal's row: %+v", got[1])
	}
	if got[1].ID != "7c2e5b11" {
		t.Errorf("want the terminal's row to keep the attach id that names it, got %q", got[1].ID)
	}
	if got[2].Name != "unsaved" {
		t.Errorf("want a session with no session id left alone: %+v", got[2])
	}
}

func TestOnlyABackgroundClaudeSessionIsAttachable(t *testing.T) {
	t.Parallel()
	if a := (Agent{ID: "3f9a1c20", Kind: "background"}); !a.Attachable() {
		t.Errorf("%+v can be attached", a)
	}
	for _, a := range []Agent{
		{Kind: "interactive", PID: 7},
		{ID: "3f9a1c20", Kind: "interactive", PID: 7},
		{Kind: "background"},
		{ID: "codex-7", Kind: "background", Tool: ToolCodex},
	} {
		if a.Attachable() {
			t.Errorf("%+v cannot be attached", a)
		}
	}
}

// A listing gives claude its own, shorter wait, and tells no claude at all
// from a claude that did not answer.
func TestListClaudeSessionsWaitsOnlyAsLongAsItIsTold(t *testing.T) {
	// Not parallel: sets PATH for the whole test binary.
	stub := t.TempDir()
	claude := filepath.Join(stub, "claude")
	gittest.WriteExecutable(t, claude, "#!/bin/sh\n[ \"$1\" = warm ] && exit 0\nsleep 30\n")
	if err := exec.Command(claude, "warm").Run(); err != nil {
		t.Fatal(err)
	}
	path := os.Getenv("PATH")
	t.Setenv("PATH", stub+string(os.PathListSeparator)+path)
	start := time.Now()
	_, found, err := ListClaudeSessions(300 * time.Millisecond)
	if !found || err == nil || !strings.Contains(err.Error(), "did not answer within 300ms") {
		t.Fatalf("found %v, err %v", found, err)
	}
	if took := time.Since(start); took > 5*time.Second {
		t.Fatalf("took %s; the deadline did not hold", took)
	}

	t.Setenv("PATH", t.TempDir())
	if sessions, found, err := ListClaudeSessions(time.Second); found || err != nil || sessions != nil {
		t.Errorf("no claude is nobody to ask: %v, %v, %v", sessions, found, err)
	}
}

// The session wt runs under stays in the listing a person reads, marked.
func TestListClaudeSessionsMarksTheCallersOwnSession(t *testing.T) {
	// Not parallel: sets PATH for the whole test binary.
	stub := t.TempDir()
	listing := fmt.Sprintf(`[{"pid":%d,"name":"mine","kind":"interactive","status":"busy","cwd":"/w/a"},`+
		`{"pid":1,"name":"init","kind":"interactive","status":"idle","cwd":"/w/b"},`+
		`{"id":"3f9a1c20","name":"parked","kind":"background","state":"blocked","cwd":"/w/c"}]`, os.Getppid())
	if err := os.WriteFile(filepath.Join(stub, "agents.json"), []byte(listing), 0o644); err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\ncat '" + filepath.Join(stub, "agents.json") + "'\n"
	gittest.WriteExecutable(t, filepath.Join(stub, "claude"), script)
	t.Setenv("PATH", stub+string(os.PathListSeparator)+os.Getenv("PATH"))

	got, found, err := ListClaudeSessions(time.Minute)
	if err != nil || !found || len(got) != 3 {
		t.Fatalf("got %+v, found %v, err %v", got, found, err)
	}
	if !got[0].Own || got[1].Own || got[2].Own {
		t.Errorf("want only the caller's session marked: %+v", got)
	}
}

// What the listing for people reads must never fail the listing the verbs
// act on. A startedAt or sessionId of a type nobody expects is not read
// there at all, and the session is found as it always was.
func TestAnOddDisplayFieldDoesNotFailTheListingVerbsActOn(t *testing.T) {
	// Not parallel: sets PATH for the whole test binary.
	for _, odd := range []string{
		`"startedAt":"2026-10-09T10:00:00Z"`,
		`"startedAt":1790187208791.5`,
		`"startedAt":null,"sessionId":7`,
		`"sessionId":{"a":1}`,
	} {
		listing := `[{"id":"a1","pid":11,"cwd":"/repo_wt/feat_wt/one","kind":"background","name":"n","state":"working","status":"busy",` + odd + `}]`
		got, err := ParseAgents([]byte(listing))
		if err != nil || len(got) != 1 || got[0].Name != "n" || got[0].State != "working" {
			t.Errorf("%s: ParseAgents gave %+v, %v", odd, got, err)
		}

		stub := t.TempDir()
		if err := os.WriteFile(filepath.Join(stub, "agents.json"), []byte(listing), 0o644); err != nil {
			t.Fatal(err)
		}
		script := "#!/bin/sh\ncat '" + filepath.Join(stub, "agents.json") + "'\n"
		gittest.WriteExecutable(t, filepath.Join(stub, "claude"), script)
		t.Setenv("PATH", stub+string(os.PathListSeparator)+os.Getenv("PATH"))
		acting, err := ListAgents()
		if err != nil || len(SessionsAt(acting, "/repo_wt/feat_wt/one")) != 1 {
			t.Errorf("%s: the acting listing gave %+v, %v", odd, acting, err)
		}

		// The listing for people keeps the session and leaves the field empty.
		shown, err := ParseClaudeSessions([]byte(listing))
		if err != nil || len(shown) != 1 || shown[0].Name != "n" {
			t.Errorf("%s: ParseClaudeSessions gave %+v, %v", odd, shown, err)
		}
	}
	shown, err := ParseClaudeSessions([]byte(`[{"id":"a1","kind":"background","startedAt":1790187208791.5,"sessionId":"a1-b2"}]`))
	if err != nil || shown[0].StartedAt != 1790187208791 || shown[0].SessionID != "a1-b2" {
		t.Errorf("want the whole milliseconds and the session id read: %+v, %v", shown, err)
	}
}

// A listing wt cannot read is said in words, not as a decoder's error.
func TestParseClaudeSessionsSaysAnUnreadableListingInWords(t *testing.T) {
	t.Parallel()
	for _, junk := range []string{`{"not":"a list"}`, `[{"id":7}]`, `nonsense`} {
		if _, err := ParseClaudeSessions([]byte(junk)); !errors.Is(err, ErrUnreadableListing) {
			t.Errorf("%s: err = %v", junk, err)
		}
	}
}

// waitForFile polls until path exists: the stub under test has started, so
// a kill now proves something about it.
func waitForFile(t *testing.T, path string) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if _, err := os.Stat(path); err == nil {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s never appeared: the process under test did not start", path)
		}
	}
}

// git's helper for https has the remote's address, token included, among its
// arguments.
func TestAProcessShowsNoCredentials(t *testing.T) {
	p := Process{Argv: []string{"/usr/libexec/git-remote-https", "origin", "https://me:sEcReT@host.example/r", "\x1b[2J"}}
	if got, want := p.Command(), "/usr/libexec/git-remote-https origin https://host.example/r [2J"; got != want {
		t.Errorf("Command() = %q, want %q", got, want)
	}
	if got, want := p.Short(40), "git-remote-https origin https://host.ex…"; got != want {
		t.Errorf("Short(40) = %q, want %q", got, want)
	}
}
