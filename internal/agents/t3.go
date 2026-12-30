package agents

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"

	"github.com/anlindstrom/wt/internal/git"
)

// KindThread is a T3 Code thread that is open on a worktree with no session
// of its own listed there: T3 stops the agent of a thread nobody has written
// to for a while, and starts it again, in the same folder, at the next message.
const KindThread = "thread"

// T3Thread is what wt asks T3 Code about a thread.
type T3Thread struct {
	Title string
	// Worktree is the folder the thread works in, "" for its project's own.
	Worktree string
	// Open is a thread nobody has settled or archived.
	Open bool
	// Running is a thread with a turn under way.
	Running bool
	// Provider names what the thread talks to, as T3 spells it
	// ("claudeAgent", "codex").
	Provider string
}

// t3Deadline bounds one question to T3.
const t3Deadline = 5 * time.Second

// ErrNoT3 is no t3 to ask; ErrThreadUnknown is a T3 Code that answered and has
// no such thread. Any other error of ReadT3Thread is a question left open.
var (
	ErrNoT3          = errors.New("there is no t3 on the PATH")
	ErrThreadUnknown = errors.New("it knows no such thread (deleted, or another T3 Code's)")
)

// ReadT3Thread asks the T3 Code running here about the thread id.
func ReadT3Thread(id string) (T3Thread, error) {
	bin, err := exec.LookPath("t3")
	if err != nil {
		return T3Thread{}, ErrNoT3
	}
	ctx, cancel := context.WithTimeout(context.Background(), t3Deadline)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, "thread", "show", "--messages", "0", "--json", "--", id) //nolint:gosec // G204: the binary is t3, the id is after --
	cmd.WaitDelay = 100 * time.Millisecond
	var out, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &stderr
	err = cmd.Run()
	switch {
	case ctx.Err() != nil:
		return T3Thread{}, fmt.Errorf("t3 did not answer in %s", t3Deadline)
	case err != nil && saysUnknown(stderr.String(), id):
		return T3Thread{}, ErrThreadUnknown
	case err != nil && strings.TrimSpace(stderr.String()) == "":
		return T3Thread{}, fmt.Errorf("t3 failed and said nothing: %w", err)
	case err != nil:
		return T3Thread{}, errors.New(git.Reason(errors.New(strings.TrimSpace(stderr.String()))))
	}
	return parseT3Thread(out.Bytes())
}

// saysUnknown reports t3 saying that it has no thread id, in its own words:
// "Thread <id> is no longer available."
func saysUnknown(stderr, id string) bool {
	for line := range strings.Lines(stderr) {
		if strings.HasPrefix(line, "Thread "+id+" is no longer available") {
			return true
		}
	}
	return false
}

func parseT3Thread(data []byte) (T3Thread, error) {
	var doc struct {
		Thread *struct {
			Title    string  `json:"title"`
			Worktree *string `json:"worktreePath"`
			Settled  *bool   `json:"settled"`
			Archived *bool   `json:"archived"`
			Run      *string `json:"activeRunId"`
			Provider string  `json:"providerInstanceId"`
		} `json:"thread"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		return T3Thread{}, fmt.Errorf("cannot read t3's answer: %w", err)
	}
	t := doc.Thread
	if t == nil || t.Settled == nil || t.Archived == nil {
		return T3Thread{}, errors.New("t3's answer does not say whether the thread is open")
	}
	thread := T3Thread{Title: t.Title, Open: !*t.Settled && !*t.Archived, Running: t.Run != nil, Provider: t.Provider}
	if t.Worktree != nil {
		thread.Worktree = *t.Worktree
	}
	return thread, nil
}

// Session is the thread id as a session in the worktree it works in, for a
// verb that asks who is there.
func (t T3Thread) Session(id string) Agent {
	a := Agent{ID: id, Name: t.Title, Cwd: t.Worktree, Kind: KindThread, Status: "idle", Entrypoint: entrypointT3}
	if t.Running {
		a.Status = "busy"
	}
	if strings.HasPrefix(t.Provider, ToolCodex) {
		a.Tool = ToolCodex
	}
	return a
}
