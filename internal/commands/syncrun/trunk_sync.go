package syncrun

import (
	"fmt"

	"github.com/anlindstrom/wt/internal/agents"
	"github.com/anlindstrom/wt/internal/commands/kit"
	"github.com/anlindstrom/wt/internal/git"
	"github.com/anlindstrom/wt/internal/jsonout"
	"github.com/anlindstrom/wt/internal/repo"
)

// Why local trunk was left where it was, as --json names it in
// trunkSync.skippedReason.
const (
	// TrunkSkipOptedOut is --no-ff-trunk, or ff_trunk false in the user
	// config.
	TrunkSkipOptedOut = "optedOut"
	// TrunkSkipAhead is local trunk with commits origin lacks, and origin
	// with none local trunk lacks.
	TrunkSkipAhead = "ahead"
	// TrunkSkipDiverged is both sides with commits the other lacks.
	TrunkSkipDiverged = "diverged"
	// The rest is why the checks or the update left it.
	TrunkSkipDirty          = repo.SkipDirty
	TrunkSkipOperation      = repo.SkipOperation
	TrunkSkipSession        = repo.SkipSession
	TrunkSkipNotFastForward = repo.SkipNotFastForward
	TrunkSkipFailed         = repo.SkipFailed
)

// TrunkSync is what a run did to local trunk after fetching it, or for wt
// status what one would do: brought up to origin/<trunk> when that is a pure
// fast-forward and safe, left alone with the reason otherwise.
type TrunkSync struct {
	Local         *string `json:"local"`
	Remote        *string `json:"remote"`
	LocalAhead    *int    `json:"localAhead"`
	RemoteAhead   *int    `json:"remoteAhead"`
	FastForwarded bool    `json:"fastForwarded"`
	SkippedReason *string `json:"skippedReason"`

	trunk  string
	Before string `json:"-"` // local trunk as found
	detail string // what the skip line adds to its reason
}

// TrunkSyncHooks is a test's way into SyncLocalTrunk, nil in a real run.
type TrunkSyncHooks struct {
	// BeforeUpdate runs between the checks and the update.
	BeforeUpdate func()
}

// TrunkSyncOptions tunes SyncLocalTrunk.
type TrunkSyncOptions struct {
	OptedOut bool
	// Apply moves local trunk; false only says what would happen, for wt
	// status.
	Apply bool
	// Agents lists the sessions to look for in the checkout trunk is on.
	Agents func() ([]agents.Agent, error)
	Hooks  TrunkSyncHooks
}

// SyncLocalTrunk brings local <trunk> to remote, the origin/<trunk> commit
// the caller fetched, when that is a pure fast-forward and safe
// (repo.FastForwardBranch). Anything else leaves it and says why. It never
// fails: what went wrong is the reason.
func SyncLocalTrunk(ctx *kit.Context, remote string, o TrunkSyncOptions) *TrunkSync {
	trunk := ctx.Config.MainBranch
	ts := &TrunkSync{trunk: trunk, Remote: jsonout.Strp(remote)}
	local, ok, err := ctx.Repo.ResolveRef("refs/heads/" + trunk)
	if err != nil {
		return ts.skip(TrunkSkipFailed, "cannot read it: "+kit.OneLine(err.Error()))
	}
	if !ok || remote == "" {
		ts.Local = jsonout.Strp(local)
		return ts
	}
	ts.Local, ts.Before = jsonout.Strp(local), local
	localAhead, ok1 := ctx.Repo.CommitsAhead(local, remote)
	remoteAhead, ok2 := ctx.Repo.CommitsAhead(remote, local)
	if !ok1 || !ok2 {
		return ts.skip(TrunkSkipFailed, "cannot compare it with origin/"+trunk)
	}
	ts.LocalAhead, ts.RemoteAhead = &localAhead, &remoteAhead
	switch {
	case local == remote:
		return ts
	case localAhead > 0 && remoteAhead > 0:
		return ts.skip(TrunkSkipDiverged, "")
	case localAhead > 0:
		return ts.skip(TrunkSkipAhead, "")
	case o.OptedOut:
		return ts.skip(TrunkSkipOptedOut, "")
	}

	ff := ctx.Repo.FastForwardBranch(trunk, local, remote, repo.FastForwardOptions{
		Apply:        o.Apply,
		CheckoutBusy: sessionBusyIn(o.Agents),
		Message:      "wt: fast-forward to origin/" + trunk,
		BeforeUpdate: o.Hooks.BeforeUpdate,
	})
	if ff.Skip != "" {
		return ts.skip(ff.Skip, ff.Detail)
	}
	if ff.Moved {
		ts.Local, ts.FastForwarded = jsonout.Strp(remote), true
	}
	return ts
}

// sessionBusyIn is why a checkout must not change now: a session busy in it,
// or sessions that cannot be listed; "" when it may. The session wt runs under
// is not among listed's: callers list them with ctx.ListAgents.
func sessionBusyIn(listed func() ([]agents.Agent, error)) func(path string) string {
	return func(path string) string {
		list, err := listed()
		if err != nil {
			return "the sessions cannot be listed, so nobody can say none is busy in " + path
		}
		// An idle session loses nothing: the checkout is clean and the merge
		// overwrites nothing. A busy one may be about to write there.
		if busy := agents.SessionsAt(list, path).Busy(); len(busy) > 0 {
			return "an agent session is busy in " + path
		}
		return ""
	}
}

func (ts *TrunkSync) skip(reason, detail string) *TrunkSync {
	ts.SkippedReason, ts.detail = &reason, detail
	return ts
}

// Line is the one line a person reads about local trunk, or "" when there is
// nothing to say: it was already where origin is, or there is none.
func (ts *TrunkSync) Line() string {
	if ts == nil {
		return ""
	}
	name := "local " + ts.trunk
	if ts.FastForwarded {
		return fmt.Sprintf("%s  %s → %s (fast-forwarded to origin/%s)", name,
			git.ShortID(ts.Before, 7), git.ShortID(*ts.Remote, 7), ts.trunk)
	}
	if ts.SkippedReason == nil {
		return ""
	}
	why := ts.detail
	switch *ts.SkippedReason {
	case TrunkSkipOptedOut:
		why = fmt.Sprintf("origin/%s is %d ahead; fast-forwarding it is off (--no-ff-trunk, ff_trunk)", ts.trunk, *ts.RemoteAhead)
	case TrunkSkipAhead:
		why = fmt.Sprintf("it has %s origin/%s lacks", kit.Count(*ts.LocalAhead, "commit"), ts.trunk)
	case TrunkSkipDiverged:
		why = fmt.Sprintf("it and origin/%s have diverged (%d and %d commits of their own)", ts.trunk, *ts.LocalAhead, *ts.RemoteAhead)
	}
	return fmt.Sprintf("%s  left at %s: %s", name, git.ShortID(ts.Before, 7), why)
}
