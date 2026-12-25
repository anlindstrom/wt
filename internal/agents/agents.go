// Package agents tells who is in a worktree: the Claude and Codex sessions
// working there, and the other processes whose working directory is inside
// it, and stops those processes when a worktree is removed.
package agents

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/anlindstrom/wt/internal/git"
	"github.com/anlindstrom/wt/internal/repo"
)

// Deadline bounds claude agents --json, the one CLI other than git on every
// acting path, and the ps and lsof wt reads processes with. A claude
// that has not answered by then is stuck, and a run that cannot tell who is
// in a worktree refuses rather than waits. A test binary raises it once, in
// its TestMain.
var Deadline = 10 * time.Second

// Agent is an agent session: a Claude one from `claude agents --json`, or a
// Codex one from the process table and Codex's session logs (codex.go). It
// is enough to answer "is a session living in this worktree, and is it doing
// anything"; it says nothing about a dev server or a running test, so the
// dirty check stays the real guard.
//
// For a Codex session Status is "idle" or "busy" and State and Kind are
// empty. ID is "codex-<pid>" and PID the topmost process for a codex running
// in the worktree; for a thread an app-server runs, ID is the thread's id
// and PID the app-server's, or 0 when more than one could be running it.
type Agent struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Cwd    string `json:"cwd"`
	State  string `json:"state"`
	Kind   string `json:"kind"`
	Status string `json:"status"`
	PID    int    `json:"pid"`
	// Tool is ToolCodex for a Codex session; empty is Claude.
	Tool string `json:"-"`
	// SessionID, StartedAt and Own are set by ParseClaudeSessions and
	// ListClaudeSessions only, the listing a person reads. They are read
	// loosely, so nothing about them can fail the listing the verbs act
	// on. SessionID is the conversation's full id, the one claude
	// --resume takes, where ID is the short one claude attach takes;
	// StartedAt is in Unix milliseconds; Own marks the session wt runs
	// under, which ListOtherAgents leaves out instead.
	SessionID string `json:"-"`
	StartedAt int64  `json:"-"`
	Own       bool   `json:"-"`
	// WaitingFor is what a session with status waiting is waiting on
	// ("permission prompt", "input needed"), as claude spells it; read by
	// ParseClaudeSessions only.
	WaitingFor string `json:"-"`
	// Entrypoint is what started a Claude session, as claude's registry file
	// for its process spells it ("cli", "t3-code"); empty when that is not
	// known, and for Codex.
	Entrypoint string `json:"-"`
	// pids is every process of a Codex session. hosted marks a thread an
	// app-server runs, viaHost an interactive codex whose thread one runs.
	pids    []int
	hosted  bool
	viaHost bool
}

// Program is what the session is a session of: ToolClaude or ToolCodex.
func (a Agent) Program() string {
	if a.Tool == "" {
		return ToolClaude
	}
	return a.Tool
}

// Idle is an interactive session waiting for its person: status idle and no
// state. A background session with a process is never idle — blocked on a
// question it reports status idle too — and a listing with no status, or with
// a value nobody has seen, is not known to be idle, so it counts as busy. A
// Codex session is idle when codexSessions found it so.
//
// A parked background session is idle too: blocked, and listed with neither
// a status nor a pid, which is how claude lists one that no process is
// running (2.1.296). It stays that way until somebody opens it, for days,
// and nothing in it can touch the worktree meanwhile.
func (a Agent) Idle() bool {
	if a.Tool == ToolCodex {
		return a.Status == "idle"
	}
	if a.Kind == "background" {
		return a.State == "blocked" && a.Status == "" && a.PID <= 1
	}
	return a.Status == "idle" && a.State == ""
}

// ParseAgents decodes the listing and drops finished sessions, which stay in
// the list with state "done" and are nobody.
//
// A background conversation opened in a terminal is listed twice under one
// session id: the terminal's row, which has the process, and the background
// row, "blocked" with none. That is one session, and counting the second row
// has a session refuse itself: WithoutCaller drops the row whose pid is above
// wt and the other stays, never idle. foldResumed drops the background row.
// One with a process of its own is kept: something is running there.
//
// What only a person reads is left out of each row, so two listings of one
// session compare equal whatever it is waiting for.
func ParseAgents(data []byte) ([]Agent, error) {
	return parseAgents(data, func([]Agent) {})
}

// parseAgents is ParseAgents with fill run on the rows while each still has
// its conversation's id.
func parseAgents(data []byte, fill func([]Agent)) ([]Agent, error) {
	rows, err := decodeListing(data)
	if err != nil {
		return nil, err
	}
	rows = foldResumed(rows, func(a Agent) bool { return a.PID > 1 })
	fill(rows)
	var live []Agent
	for _, a := range rows {
		if a.State != "done" {
			a.SessionID, a.StartedAt, a.WaitingFor = "", 0, ""
			live = append(live, a)
		}
	}
	return live, nil
}

// decodeListing decodes claude agents --json once, for both of its readers:
// every row, finished ones included. The session id, the start and what a
// row waits for are read loosely and apart from the rest, so a value of a
// type wt does not expect is left empty and fails nothing.
func decodeListing(data []byte) ([]Agent, error) {
	var rows []Agent
	if err := json.Unmarshal(data, &rows); err != nil {
		return nil, err
	}
	var extra []claudeExtra
	if err := json.Unmarshal(data, &extra); err != nil {
		return nil, err
	}
	if len(extra) != len(rows) {
		return nil, ErrUnreadableListing
	}
	for i := range rows {
		_ = json.Unmarshal(extra[i].SessionID, &rows[i].SessionID)
		_ = json.Unmarshal(extra[i].WaitingFor, &rows[i].WaitingFor)
		var started float64
		if json.Unmarshal(extra[i].StartedAt, &started) == nil {
			rows[i].StartedAt = int64(started)
		}
	}
	return rows, nil
}

// foldResumed drops the background row of a conversation that a terminal
// row has too, by session id; the terminal's row takes its attach id, so
// the id still names the session. A background row keep says yes to stays.
func foldResumed(rows []Agent, keep func(Agent) bool) []Agent {
	inTerminal := map[string]int{}
	for i, a := range rows {
		if a.Kind == "interactive" && a.SessionID != "" {
			inTerminal[a.SessionID] = i
		}
	}
	folded := map[int]bool{}
	for i, a := range rows {
		if at, ok := inTerminal[a.SessionID]; ok && a.Kind == "background" && !keep(a) {
			if rows[at].ID == "" {
				rows[at].ID = a.ID
			}
			folded[i] = true
		}
	}
	var out []Agent
	for i, a := range rows {
		if !folded[i] {
			out = append(out, a)
		}
	}
	return out
}

// ListAgents asks claude for its sessions. No claude on the PATH means no
// sessions, not an error: "nobody to ask" is a normal state.
func ListAgents() ([]Agent, error) {
	data, found, err := claudeListing(Deadline)
	if !found || err != nil {
		return nil, err
	}
	return parseAgents(data, readEntrypoints)
}

// claudeListing is what claude agents --json prints, given deadline to print
// it. found is false with no claude on the PATH. It runs through
// git.RunBounded, so the deadline and an interrupt take down whatever it
// forked.
func claudeListing(deadline time.Duration) (data []byte, found bool, err error) {
	exe, err := exec.LookPath("claude")
	if err != nil {
		return nil, false, nil //nolint:nilerr // no claude to run is nobody to ask, which found says
	}
	cmd := exec.Command(exe, "agents", "--json")
	cmd.Env = git.Environ("NO_COLOR=1")
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	timedOut, _, err := git.RunBounded(deadline, cmd)
	if timedOut {
		return nil, true, fmt.Errorf("claude agents --json did not answer within %s", deadline)
	}
	if err != nil {
		// Only a claude that ran and exited has a stderr worth quoting.
		reason := ""
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			reason = strings.TrimSpace(stderr.String())
		}
		return nil, true, errors.New("claude agents --json failed: " + reason)
	}
	return stdout.Bytes(), true, nil
}

// ListClaudeSessions is the listing a person reads, where ListOtherAgents is
// the one a verb acts on: Claude's sessions only, the finished ones still in
// it, the one wt runs under marked Own rather than left out, and deadline to
// answer in. found is false with no claude on the PATH. The process table,
// which says whose session wt runs under, is read beside claude's answer:
// it takes a fifth of the time, and read after it would add to it.
func ListClaudeSessions(deadline time.Duration) (sessions []Agent, found bool, err error) {
	return ListClaudeSessionsWith(deadline, Ancestors)
}

// ListClaudeSessionsWith is ListClaudeSessions with ancestors saying which
// processes wt runs under, in place of the process table.
func ListClaudeSessionsWith(deadline time.Duration, ancestors func() (map[int]bool, error)) (sessions []Agent, found bool, err error) {
	if _, err := exec.LookPath("claude"); err != nil {
		return nil, false, nil //nolint:nilerr // no claude to run is nobody to ask, which found says
	}
	caller := make(chan map[int]bool, 1)
	go func() {
		pids, _ := ancestors()
		caller <- pids
	}()
	data, found, err := claudeListing(deadline)
	if !found || err != nil {
		return nil, found, err
	}
	if sessions, err = ParseClaudeSessions(data); err != nil {
		return nil, true, err
	}
	readEntrypoints(sessions)
	pids := <-caller
	for i, a := range sessions {
		sessions[i].Own = a.PID > 1 && pids[a.PID]
	}
	return sessions, true, nil
}

// claudeExtra is what the listing for people reads beyond Agent's fields. It
// is decoded apart from them and loosely: a value of a type wt does not
// expect is left empty rather than refused.
type claudeExtra struct {
	SessionID  json.RawMessage `json:"sessionId"`
	StartedAt  json.RawMessage `json:"startedAt"`
	WaitingFor json.RawMessage `json:"waitingFor"`
}

// ErrUnreadableListing is a claude agents --json that is not a list of
// sessions as wt knows them.
var ErrUnreadableListing = errors.New("claude agents --json printed something wt cannot read as a list of sessions")

// ParseClaudeSessions decodes the listing whole, finished sessions included.
// A background session whose conversation was resumed in a terminal is
// listed twice under one session id. Claude Code's documentation says that
// opening such a row answers "Can't open — this session is running in
// another terminal", so the terminal's row is the one kept, whether or not
// the background row has a process, and it takes the background row's
// attach id so that the id still names it.
func ParseClaudeSessions(data []byte) ([]Agent, error) {
	rows, err := decodeListing(data)
	if err != nil {
		return nil, ErrUnreadableListing
	}
	return foldResumed(rows, func(Agent) bool { return false }), nil
}

// Attachable reports whether claude attach can open the session: a
// background one of Claude's, which is the kind that has an attach id.
func (a Agent) Attachable() bool {
	return a.Tool == "" && a.Kind == "background" && a.ID != ""
}

// Sessions are the live sessions in one worktree, shallowest working
// directory first.
type Sessions []Agent

// SessionsAt returns every session whose working directory is the worktree
// at path or a directory inside it. A worktree's path can carry a symlink (a
// macOS /tmp, a mounted home) that a session's reported cwd has already
// resolved, so path is resolved first.
func SessionsAt(agents []Agent, path string) Sessions {
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		path = resolved
	}
	sep := string(filepath.Separator)
	var in Sessions
	for _, a := range agents {
		if repo.Inside(path, a.Cwd, false) {
			in = append(in, a)
		}
	}
	slices.SortStableFunc(in, func(x, y Agent) int {
		xc, yc := filepath.Clean(x.Cwd), filepath.Clean(y.Cwd)
		return cmp.Or(cmp.Compare(strings.Count(xc, sep), strings.Count(yc, sep)), cmp.Compare(len(xc), len(yc)))
	})
	return in
}

// Busy is the sessions that are not idle.
func (s Sessions) Busy() Sessions {
	var busy Sessions
	for _, a := range s {
		if !a.Idle() {
			busy = append(busy, a)
		}
	}
	return busy
}

// Lead is the session a label names: the first busy one, which is what
// keeps a verb off the worktree, else the first. Nil when there are none.
func (s Sessions) Lead() *Agent {
	for i := range s {
		if !s[i].Idle() {
			return &s[i]
		}
	}
	if len(s) > 0 {
		return &s[0]
	}
	return nil
}

// Label names the sessions in one worktree: the lead by name, "(idle)" when
// the lead is idle — and since a busy one leads, that means all of them are
// — and a count of the rest, as in "parked-1 (idle) +1".
func (s Sessions) Label(name func(*Agent) string) string {
	lead := s.Lead()
	if lead == nil {
		return ""
	}
	label := name(lead)
	if lead.Idle() {
		label += " (idle)"
	}
	if n := len(s) - 1; n > 0 {
		label += " +" + strconv.Itoa(n)
	}
	return label
}

// Arrived is the sessions in s that since does not have: a session opened
// after the others were named. Sessions match on id when both carry one, and
// otherwise on name and working directory.
func (s Sessions) Arrived(since Sessions) Sessions {
	var arrived Sessions
	for _, a := range s {
		if !slices.ContainsFunc(since, func(b Agent) bool {
			if a.ID != "" && b.ID != "" {
				return a.ID == b.ID
			}
			return a.Name == b.Name && a.Cwd == b.Cwd
		}) {
			arrived = append(arrived, a)
		}
	}
	return arrived
}

// WithoutCaller drops the sessions wt is itself running under: a session
// whose pid is an ancestor of this process. An agent resolving a handed-over
// worktree runs wt sync resume from inside it and is busy while it does;
// counting it would make it refuse itself.
func WithoutCaller(agents []Agent, ancestors map[int]bool) []Agent {
	var others []Agent
	for _, a := range agents {
		if a.PID > 1 && ancestors[a.PID] {
			continue
		}
		others = append(others, a)
	}
	return others
}

// Ancestors is the pid of every process above this one.
func Ancestors() (map[int]bool, error) {
	procs, err := listProcesses()
	if err != nil {
		return nil, err
	}
	return ancestorsOf(procs), nil
}

// ErrNoClaude is ListOtherAgentsRequired's answer without a claude to ask.
var ErrNoClaude = errors.New("claude is not on the PATH")

// ListOtherAgentsRequired is ListOtherAgents for a caller that has to know
// who is in a worktree: no claude on the PATH is not nobody there, it is
// not knowing, and is an error. Codex sessions are looked for either way.
func ListOtherAgentsRequired() ([]Agent, error) {
	if _, err := exec.LookPath("claude"); err != nil {
		return nil, ErrNoClaude
	}
	return ListOtherAgents()
}

// ListCodexSessions is the Codex sessions on the machine other than the one
// wt runs under: the part of ListOtherAgents that does not ask claude.
func ListCodexSessions() ([]Agent, error) {
	procs, err := listProcesses()
	if err != nil {
		return nil, fmt.Errorf("cannot look for Codex sessions: %w", err)
	}
	codex, err := codexSessions(procs, ancestorsOf(procs))
	if err != nil {
		return nil, fmt.Errorf("cannot look for Codex sessions: %w", err)
	}
	return codex, nil
}

// ListOtherAgents is every agent session on the machine but the one wt runs
// under: Claude's from ListAgents, Codex's from codexSessions. A process
// table or a Codex log that cannot be read is an error, not no sessions: a
// caller that does not know who is in a worktree refuses rather than rebases.
func ListOtherAgents() ([]Agent, error) {
	agents, err := ListAgents()
	if err != nil {
		return agents, err
	}
	procs, err := listProcesses()
	if err != nil {
		return nil, fmt.Errorf("cannot look for Codex sessions: %w", err)
	}
	ancestors := ancestorsOf(procs)
	codex, err := codexSessions(procs, ancestors)
	if err != nil {
		return nil, fmt.Errorf("cannot look for Codex sessions: %w", err)
	}
	return append(WithoutCaller(agents, ancestors), codex...), nil
}
