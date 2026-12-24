package kit

import (
	"github.com/anlindstrom/wt/internal/agents"
	"github.com/anlindstrom/wt/internal/git"
	"github.com/anlindstrom/wt/internal/repo"
)

// SessionLabel is what a session is called in a line: its name, else its
// kind.
func SessionLabel(a *agents.Agent) string {
	switch {
	case a.Name != "":
		return OneLine(a.Name)
	case a.Kind != "":
		return a.Kind
	}
	return "an unnamed session"
}

// StandingIn reports whether cwd, the caller's own working directory, is inside
// the worktree about to move.
func StandingIn(cwd, path string) bool {
	return repo.Inside(path, cwd, true)
}

// FetchReason is the line of a failed fetch's error worth printing: ssh and
// git can put warnings before the reason and hints after it.
func FetchReason(err error) string {
	return Truncate(git.Reason(err, "warning:", "hint:"), NoteWidth)
}

// BranchWorkName is the work name a branch reads as under the convention,
// the branch itself when it does not follow it.
func BranchWorkName(ctx *Context, branch string) string {
	if branch == "" {
		return "(detached)"
	}
	if _, work, ok := ctx.Scheme().Parse(branch); ok {
		return work
	}
	return branch
}

// WorktreeName is what a worktree is called, and is what to use wherever one
// is at hand: its branch's work name where the branch follows the convention,
// otherwise the name its path gives it. That is how `wt list`, completion and
// `wt find` name it; any other name is one you cannot type back.
func WorktreeName(ctx *Context, branch, path string) string {
	if _, work, ok := ctx.Scheme().Parse(branch); ok {
		return work
	}
	if _, work, ok := ctx.Scheme().ClassifyPath(path); ok {
		return work
	}
	return BranchWorkName(ctx, branch)
}

// WhoLabel is the sessions in a worktree as a row names them: "session
// parked-1 (idle) +1", "T3 Code session parked-1 (idle)", or "an unnamed session" when there is nothing to
// call the lead by.
func WhoLabel(s agents.Sessions) string {
	label := s.Label(SessionLabel)
	lead := s.Lead()
	if lead == nil || (lead.Name == "" && lead.Kind == "") {
		return label
	}
	if lead.Kind == agents.KindThread {
		return "open T3 Code thread " + label
	}
	if lead.InT3() {
		return "T3 Code session " + label
	}
	return "session " + label
}
