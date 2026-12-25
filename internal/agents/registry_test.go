package agents

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/anlindstrom/wt/internal/gittest"
)

// The registry file is claude's own and may change: what is not there or is
// of another type is left empty, and a file of a reused pid says nothing.
func TestReadRegistry(t *testing.T) {
	t.Parallel()
	const sid = "aaaaaaaa-0000-4000-8000-000000000000"
	for name, c := range map[string]struct {
		file  string
		want  RegistryEntry
		state RegistryState
	}{
		"whole": {`{"pid":41,"sessionId":"AAAAAAAA-0000-4000-8000-000000000000","messagingSocketPath":"/s","statusUpdatedAt":7,"entrypoint":"t3-code"}`,
			RegistryEntry{Socket: "/s", StatusUpdated: 7, Entrypoint: "t3-code"}, RegistryOK},
		"no entrypoint":            {`{"pid":41,"sessionId":"` + sid + `"}`, RegistryEntry{}, RegistryOK},
		"entrypoint of a new type": {`{"pid":41,"sessionId":"` + sid + `","messagingSocketPath":"/s","entrypoint":{"x":1}}`, RegistryEntry{Socket: "/s"}, RegistryOK},
		"a reused pid":             {`{"pid":41,"sessionId":"bbbbbbbb-0000-4000-8000-000000000000","entrypoint":"t3-code"}`, RegistryEntry{}, RegistryBad},
		"another pid":              {`{"pid":42,"sessionId":"` + sid + `","entrypoint":"t3-code"}`, RegistryEntry{}, RegistryBad},
		"cut off":                  {`{"pid":41`, RegistryEntry{}, RegistryBad},
		"no file":                  {"", RegistryEntry{}, RegistryMissing},
	} {
		dir := t.TempDir()
		if c.file != "" {
			register(t, dir, "41", c.file)
		}
		if got, state := ReadRegistry(dir, 41, sid); got != c.want || state != c.state {
			t.Errorf("%s: got %+v, %v; want %+v, %v", name, got, state, c.want, c.state)
		}
	}
}

func register(t *testing.T, dir, pid, file string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(dir, "sessions"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "sessions", pid+".json"), []byte(file), 0o600); err != nil {
		t.Fatal(err)
	}
}

// Both listings say what started a session: the one a person reads, and the
// one a verb refuses by, which gives the conversation's id away otherwise.
func TestBothListingsSayWhatStartedASession(t *testing.T) {
	// Not parallel: sets PATH and CLAUDE_CONFIG_DIR for the whole test binary.
	stub, cfg := t.TempDir(), t.TempDir()
	listing := `[{"pid":41,"sessionId":"s-thread","name":"thread","kind":"interactive","status":"idle","cwd":"/w/a"},` +
		`{"pid":42,"sessionId":"s-reused","name":"reused","kind":"interactive","status":"idle","cwd":"/w/b"},` +
		`{"id":"3f9a1c20","sessionId":"s-parked","name":"parked","kind":"background","state":"blocked","cwd":"/w/c"}]`
	if err := os.WriteFile(filepath.Join(stub, "agents.json"), []byte(listing), 0o600); err != nil {
		t.Fatal(err)
	}
	gittest.WriteExecutable(t, filepath.Join(stub, "claude"), "#!/bin/sh\ncat '"+filepath.Join(stub, "agents.json")+"'\n")
	t.Setenv("PATH", stub+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("CLAUDE_CONFIG_DIR", cfg)
	register(t, cfg, "41", `{"pid":41,"sessionId":"s-thread","entrypoint":"t3-code"}`)
	register(t, cfg, "42", `{"pid":42,"sessionId":"s-before","entrypoint":"t3-code"}`)

	acted, err := ListAgents()
	if err != nil {
		t.Fatal(err)
	}
	read, _, err := ListClaudeSessions(Deadline)
	if err != nil {
		t.Fatal(err)
	}
	for name, got := range map[string][]Agent{"acted on": acted, "read": read} {
		if len(got) != 3 || !got[0].InT3() || got[0].Place() != "T3 Code" {
			t.Errorf("%s: want the thread in T3 Code: %+v", name, got)
			continue
		}
		for _, a := range got[1:] {
			if a.InT3() || a.Entrypoint != "" || a.Place() != "a terminal" {
				t.Errorf("%s: want nothing said of %s: %+v", name, a.Name, a)
			}
		}
	}
	if background := (Agent{Kind: "background", Entrypoint: "t3-code"}); background.InT3() {
		t.Error("a background session has no window in T3 Code")
	}
	if acted[0].SessionID != "" {
		t.Errorf("the listing a verb acts on carries the conversation's id: %+v", acted[0])
	}
}
