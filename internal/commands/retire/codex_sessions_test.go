package retire

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"

	"github.com/anlindstrom/wt/internal/agents"
	"github.com/anlindstrom/wt/internal/commands/provision/provisiontest"
	"github.com/anlindstrom/wt/internal/commands/testkit"
	"github.com/anlindstrom/wt/internal/jsonout"
)

func TestRemovePlanJSONSaysWhoseEachSessionIs(t *testing.T) {
	t.Parallel()
	ctx, path := provisiontest.SafetyWorktree(t, "fix/codex-plan")
	resolved, _ := filepath.EvalSymlinks(path)
	p, err := RemovePlanOf(t, ctx, path, RemoveOptions{Agents: []agents.Agent{
		{ID: "s1", Name: "one", Cwd: resolved, Status: "idle"},
		testkit.CodexSession(path, "busy"),
		{Tool: agents.ToolCodex, ID: "01a0-thread", Name: "codex (Codex Desktop)", Cwd: resolved, Status: "busy"},
	}})
	if err == nil {
		t.Fatal("a plan with sessions in it refuses")
	}
	if len(p.Sessions) != 3 {
		t.Fatalf("sessions %+v", p.Sessions)
	}
	claude, codex, thread := p.Sessions[0], p.Sessions[1], p.Sessions[2]
	if claude.Kind != "claude" || claude.State != "idle" {
		t.Errorf("claude session %+v", claude)
	}
	if codex.Kind != "codex" || codex.State != "busy" || codex.ID != "codex-4242" || codex.PID == nil || *codex.PID != 4242 {
		t.Errorf("codex session %+v", codex)
	}
	if thread.Kind != "codex" || thread.PID != nil || thread.ID != "01a0-thread" {
		t.Errorf("app-server thread %+v", thread)
	}
	var force []string
	for _, pr := range p.Problems {
		if pr.Code == KeptSession {
			force = append(force, jsonout.Deref(pr.ForceWith))
		}
	}
	if strings.Join(force, " ") != "idle-sessions busy-sessions" {
		t.Errorf("session problems are forced by %v", force)
	}
}

// A refusal says that the session in the way is a T3 Code one: its window is
// there, not in a terminal.
func TestRemoveRefusalNamesAT3CodeSession(t *testing.T) {
	t.Parallel()
	ctx, path := provisiontest.SafetyWorktree(t, "fix/t3-thread")
	thread, other := AgentIn(t, path, "thread", true), AgentIn(t, path, "other", false)
	thread.Kind, thread.Entrypoint, other.Entrypoint = "interactive", "t3-code", "cli"
	var buf bytes.Buffer
	err := RemoveAt(ctx, path, RemoveOptions{Agents: []agents.Agent{thread, other}}, &buf)
	if err == nil {
		t.Fatal("a worktree with sessions in it is not removed")
	}
	said := err.Error() + buf.String()
	for _, want := range []string{"T3 Code session thread (idle) in it", "session other in it"} {
		if !strings.Contains(said, want) {
			t.Errorf("want %q in:\n%s", want, said)
		}
	}
	if strings.Contains(said, "T3 Code session other") {
		t.Errorf("the terminal's session is called T3 Code's:\n%s", said)
	}
}
