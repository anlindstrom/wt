package agents

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/anlindstrom/wt/internal/gittest"
)

// fakeT3 puts a t3 on the PATH that runs script.
func fakeT3(t *testing.T, script string) {
	t.Helper()
	dir := t.TempDir()
	gittest.WriteExecutable(t, filepath.Join(dir, "t3"), "#!/bin/sh\n"+script+"\n")
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func TestReadT3Thread(t *testing.T) {
	const open = `{"thread":{"title":"Fix login","worktreePath":"/w/login","settled":false,"archived":false,"activeRunId":null,"providerInstanceId":"codex"}}`
	for name, c := range map[string]struct {
		script string
		want   T3Thread
		err    string
	}{
		"open":     {"echo '" + open + "'", T3Thread{Title: "Fix login", Worktree: "/w/login", Open: true, Provider: "codex"}, ""},
		"settled":  {"echo '" + strings.Replace(open, `"settled":false`, `"settled":true`, 1) + "'", T3Thread{Title: "Fix login", Worktree: "/w/login", Provider: "codex"}, ""},
		"archived": {"echo '" + strings.Replace(open, `"archived":false`, `"archived":true`, 1) + "'", T3Thread{Title: "Fix login", Worktree: "/w/login", Provider: "codex"}, ""},
		"running, in its project's folder": {`echo '{"thread":{"title":"a","worktreePath":null,"settled":false,"archived":false,"activeRunId":"r"}}'`,
			T3Thread{Title: "a", Open: true, Running: true}, ""},
		"deleted":          {"echo 'Thread x is no longer available. Thread ids belong to one environment' >&2; exit 1", T3Thread{}, "knows no such thread"},
		"T3 not running":   {"echo 'No running T3 Code server uses /home/.t3.' >&2; exit 1", T3Thread{}, "No running T3 Code server"},
		"no settled field": {`echo '{"thread":{"title":"a","archived":false}}'`, T3Thread{}, "does not say"},
		"not JSON":         {"echo hello", T3Thread{}, "cannot read t3's answer"},
	} {
		t.Run(name, func(t *testing.T) {
			fakeT3(t, c.script)
			got, err := ReadT3Thread("x")
			if got != c.want || (err == nil) != (c.err == "") || (err != nil && !strings.Contains(err.Error(), c.err)) {
				t.Errorf("got %+v, %v; want %+v, %q", got, err, c.want, c.err)
			}
		})
	}
	t.Run("asks about the id and nothing more", func(t *testing.T) {
		fakeT3(t, `[ "$*" = "thread show --messages 0 --json -- --x" ] || { echo "asked $*" >&2; exit 1; }; echo '`+open+`'`)
		if _, err := ReadT3Thread("--x"); err != nil {
			t.Error(err)
		}
	})
}

func TestAThreadIsASessionOfItsProvider(t *testing.T) {
	t.Parallel()
	idle := T3Thread{Title: "a", Worktree: "/w", Open: true, Provider: "claudeAgent"}.Session("id")
	if !idle.Idle() || idle.Program() != ToolClaude || idle.InT3() || idle.ID != "id" || idle.Cwd != "/w" {
		t.Errorf("idle = %+v", idle)
	}
	busy := T3Thread{Running: true, Provider: "codex_2"}.Session("id")
	if busy.Idle() || busy.Program() != ToolCodex {
		t.Errorf("busy = %+v", busy)
	}
}
