package agents

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// entrypointT3 is how claude spells a session that T3 Code started.
const entrypointT3 = "t3-code"

// RegistryEntry is what claude's registry file for a running session says.
type RegistryEntry struct {
	// Socket is the session's inbox.
	Socket string
	// StatusUpdated is when the session's status last changed, in Unix
	// milliseconds, or 0.
	StatusUpdated int64
	// Entrypoint is what started the session, as claude spells it.
	Entrypoint string
}

// RegistryState is whether a session's registry file could be used.
type RegistryState int

// The registry file is the session's, is not there, or cannot be read or
// names another session.
const (
	RegistryOK RegistryState = iota
	RegistryMissing
	RegistryBad
)

// ClaudeConfigDir is claude's configuration directory.
func ClaudeConfigDir() string {
	if dir := os.Getenv("CLAUDE_CONFIG_DIR"); dir != "" {
		return dir
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".claude")
}

// ReadRegistry reads sessions/<pid>.json in claude's configuration
// directory. A pid is reused and the file outlives its session: it is the
// session's only when it names the same pid and conversation. The file is
// internal to claude, so only the pid and the conversation are required of it.
func ReadRegistry(configDir string, pid int, sessionID string) (RegistryEntry, RegistryState) {
	data, err := os.ReadFile(filepath.Join(configDir, "sessions", strconv.Itoa(pid)+".json")) //nolint:gosec // claude's own directory, and a number
	switch {
	case errors.Is(err, os.ErrNotExist):
		return RegistryEntry{}, RegistryMissing
	case err != nil:
		return RegistryEntry{}, RegistryBad
	}
	var raw struct {
		PID             int             `json:"pid"`
		SessionID       string          `json:"sessionId"`
		Socket          string          `json:"messagingSocketPath"`
		StatusUpdatedAt json.RawMessage `json:"statusUpdatedAt"`
		Entrypoint      json.RawMessage `json:"entrypoint"`
	}
	if json.Unmarshal(data, &raw) != nil || raw.PID != pid || !strings.EqualFold(raw.SessionID, sessionID) {
		return RegistryEntry{}, RegistryBad
	}
	reg := RegistryEntry{Socket: raw.Socket}
	var at float64
	if json.Unmarshal(raw.StatusUpdatedAt, &at) == nil && at > 0 {
		reg.StatusUpdated = int64(at)
	}
	_ = json.Unmarshal(raw.Entrypoint, &reg.Entrypoint)
	return reg, RegistryOK
}

// readEntrypoints fills in what started each session that has a process.
func readEntrypoints(sessions []Agent) {
	dir := ClaudeConfigDir()
	for i, a := range sessions {
		if a.PID > 1 && a.SessionID != "" {
			reg, _ := ReadRegistry(dir, a.PID, a.SessionID)
			sessions[i].Entrypoint = reg.Entrypoint
		}
	}
}

// InT3 reports an interactive session that T3 Code started. A background one
// started from a T3 Code session's shell is nowhere in T3 Code.
func (a Agent) InT3() bool { return a.Kind == "interactive" && a.Entrypoint == entrypointT3 }

// Place is where a person finds an interactive session: "T3 Code", or "a
// terminal" when claude does not say T3 Code started it.
func (a Agent) Place() string {
	if a.InT3() {
		return "T3 Code"
	}
	return "a terminal"
}
