package wtsync

import (
	"errors"
	"fmt"
	"strings"

	"github.com/anlindstrom/wt/internal/agents"
	"github.com/anlindstrom/wt/internal/git"
	"github.com/anlindstrom/wt/internal/repo"
)

// Class is what wt sync would do with a worktree.
type Class int

// The classes a triage puts a worktree in. Unknown is the zero value, so an
// assessment that returns early on an error before any class is decided
// reads "unknown" rather than misreporting the worktree as Detached.
const (
	Unknown   Class = iota // no class was decided: Err is set, or InPlace
	Detached               // no branch: skipped, reported
	Current                // behind 0: nothing to do
	Stale                  // ahead 0: nothing of its own; a lifecycle question
	Clean                  // every commit replays without conflict
	Recipe                 // every stop the replay reached is resolved by strategies
	Contested              // something at the first stop nothing resolves is a person's
	Divergent              // the openapi strategy refuses at the endpoint: a workstream, not a rebase
)

func (c Class) String() string {
	return [...]string{"unknown", "detached", "current", "stale", "conflict-free", "recipe", "contested", "divergent"}[c]
}

// FileOutcome is one conflicted file at the first stop.
type FileOutcome struct {
	Path     string
	Strategy string // "" when unclaimed
	Resolved bool
	// Lifted marks a file git merged clean whose version rule still had to
	// act: both sides bumped the line, and the branch needs a number of its
	// own above trunk's. Resolved, Note says what it was lifted to; not
	// resolved, the rule refused and Note says why — the file carries
	// trunk's value and no markers, which is what the plan then says.
	Lifted bool
	Note   string // "unclaimed", or the refusal's reason
	// Keys is the refusal's Keys, when the strategy refused: non-empty only
	// for a genuine key-by-key collision, never for an ordinary refusal.
	Keys []string
	// Groups is Keys by section of the document.
	Groups []KeyGroup
}

// By is what settled a resolved file, as every report names it beside the
// path: the strategy, or for a lift the strategy and what it did, "owned-line
// lifted the version to 1.2.4: trunk took 1.2.3".
func (f FileOutcome) By() string {
	if (f.Lifted || f.Strategy == StrategyEachLayer) && f.Resolved {
		return f.Strategy + " " + f.Note
	}
	return f.Strategy
}

// KeyGroup is one section of a generated document and the keys in it that
// both sides changed differently.
type KeyGroup struct {
	Section string // "paths", "schemas" or "tags"
	Keys    []string
}

// KeyCounts counts keys by section: "13 paths, 15 schemas".
func KeyCounts(groups []KeyGroup) string {
	parts := make([]string, 0, len(groups))
	for _, g := range groups {
		noun := strings.TrimSuffix(g.Section, "s")
		if len(g.Keys) != 1 {
			noun = g.Section
		}
		parts = append(parts, fmt.Sprintf("%d %s", len(g.Keys), noun))
	}
	return strings.Join(parts, ", ")
}

// Collision is a generated document the openapi strategy refuses at the
// endpoint because both sides changed the same keys: why a branch is divergent.
type Collision struct {
	Path   string
	Groups []KeyGroup
}

func (c Collision) String() string {
	return fmt.Sprintf("openapi refuses %s at the endpoint: both sides changed %s", c.Path, KeyCounts(c.Groups))
}

// GraphOverlap is the dependency_graph paths the branch and trunk both changed
// since they parted, beyond lines an owned-line rule declares.
type GraphOverlap struct {
	Branch []string
	Trunk  []string
}

// Assessment is everything wt sync knows about one worktree, computed with
// nothing touched.
type Assessment struct {
	Path   string
	Branch string
	// Tip is the branch's commit, read before anything else is read of the
	// branch: a branch at another commit is not the one assessed.
	Tip       string
	Class     Class
	Behind    int
	Ahead     int
	Dirty     bool            // tracked changes; untracked files never block a rebase
	Sessions  agents.Sessions // every live session in the worktree, shallowest first
	Replay    Replay
	Files     []FileOutcome
	Divergent []Collision // why the class is divergent
	// Graph is set when both sides changed the dependency graph. It is worth
	// a person's attention and does not affect the class.
	Graph    *GraphOverlap
	Notes    []string // other observations that do not affect the class
	NoConfig bool
	// Unverified means the replay could not be carried to the end: a script
	// claims a path, and a script can only be checked before a run. The
	// class is what the replay earned up to that point.
	Unverified bool
	// Paused is a worktree a run left with a handover in it. Rebasing says
	// whether that rebase is still in progress; with it gone, Aborted says
	// the branch is back at the tip the run started from, and Moved that
	// it is somewhere VerifyFinished will not certify as the run's result.
	// Read only for a paused worktree, they tell a handover still waiting
	// at its stop from one a person finished or aborted by hand (see Way).
	Paused   bool
	Rebasing bool
	Aborted  bool
	Moved    bool
	// Settling is a --stack run stopped after its rebase, and AtWork one whose
	// process may still be running: it waits on nobody (see Way).
	Settling bool
	AtWork   bool
	// Handover is the sidecar a paused worktree holds and PlanFile the
	// brief beside it. Replaying is the subject of the commit the rebase is
	// stopped on, read from the sequencer while it is at the stop the
	// sidecar describes; nothing is re-simulated for a handed-over worktree.
	Handover  *State
	PlanFile  string
	Replaying string
	// Stranded is LeftOnOldLine of the worktree, which Notes tells of.
	Stranded []string
	// Own is the branch against its own remote, with what of it keeps a run
	// off. For a branch a run fast-forwards first, the class, the counts and
	// the replay are those of the remote's commit: what the run rebases.
	Own OwnRemote
	// Target names what it was assessed against when that is not trunk.
	Target string
	// Moves is a branch with nothing of its own that a run moves to the
	// target.
	Moves bool
	// InPlace is Target.InPlace for a worktree with a rebase to assess:
	// there is no replay, and the class stays Unknown.
	InPlace bool
	Err     error
}

// Way is where a paused worktree's handover stands, for WayOut: waiting at
// its stop, finished or aborted by hand, or moved past what resume will
// certify. Work and Path are left for the caller, which may have neither.
func (a Assessment) Way() Way {
	var again string
	if a.Handover != nil {
		again = a.Handover.Again
	}
	return Way{Again: again, Plan: a.Paused, Rebasing: a.Rebasing, Aborted: a.Aborted, Moved: a.Moved, Settling: a.Settling, AtWork: a.AtWork,
		Finished: a.Paused && !a.Rebasing && !a.Aborted && !a.Moved && !a.Settling, Unproven: a.Handover != nil && a.Handover.Head == ""}
}

// OnlyFastForward reports a branch a run fast-forwards to its own remote and
// is then done with: it is behind that remote, in a checkout it is safe to
// move in, and at the remote's commit it is on trunk already or has nothing
// of its own, so there is nothing to rebase.
func (a Assessment) OnlyFastForward() bool {
	return a.Err == nil && a.Own.FastForwards() && (a.Class == Current || a.Class == Stale)
}

// Assess classifies one worktree against onto, the ref it would be rebased
// onto. A nil cfg means the repository declared nothing: it is still
// classified, nothing is claimed, and NoConfig says so.
func Assess(mainRoot, onto string, cfg *Config, wt repo.Worktree, listed []agents.Agent) Assessment {
	return AssessOwn(mainRoot, onto, cfg, wt, listed, OwnRemote{})
}

// AssessOwn is Assess for a branch whose standing against its own remote is
// known. A branch that is behind it, in a checkout a fast-forward is safe
// in, is assessed at the remote's commit: a run moves it there before it
// rebases, so that is what the class has to be true of.
func AssessOwn(mainRoot, onto string, cfg *Config, wt repo.Worktree, listed []agents.Agent, own OwnRemote) Assessment {
	return AssessTo(mainRoot, Target{Onto: onto}, cfg, wt, listed, own)
}

// AssessTo is AssessOwn against t: classified by what a rebase onto t.Onto
// of the commits above t's cutoff would do, with the scripts read from t's
// trunk. With t.InPlace it stops short of that replay. progress follows the
// simulation, when there is one to run.
func AssessTo(mainRoot string, t Target, cfg *Config, wt repo.Worktree, listed []agents.Agent, own OwnRemote, progress ...ReplayProgress) Assessment {
	a := Assessment{Path: wt.Path, Branch: wt.Branch, NoConfig: cfg == nil, Sessions: agents.SessionsAt(listed, wt.Path), Own: own, Target: t.Name}
	if wt.Detached || wt.Branch == "" {
		a.Class = Detached
		return a
	}
	gitDir, err := GitDir(wt.Path)
	if err != nil {
		a.Err = fmt.Errorf("git dir: %w", err)
		return a
	}
	if a.Paused, err = HasPlan(gitDir); err != nil {
		a.Err = err
		return a
	}
	if a.Paused {
		// A sidecar that will not parse is an error here as it is for
		// resume and undo: the row says so rather than describing a stop it
		// cannot read.
		st, ok, err := ReadState(gitDir)
		if err != nil {
			a.Err = err
			return a
		}
		a.PlanFile = PlanPath(gitDir)
		if ok {
			a.Handover = &st
		}
		way, err := HandoverWay(wt.Path, st)
		if err != nil {
			a.Err = err
			return a
		}
		a.Rebasing, a.Aborted, a.Moved, a.Settling, a.AtWork = way.Rebasing, way.Aborted, way.Moved, way.Settling, way.AtWork
		if ok && a.Rebasing {
			// The apply backend has no message file; a rebase that moved
			// past the recorded stop by hand is describing another commit.
			// Either way the subject is left out rather than guessed.
			if p, perr := RebaseProgress(wt.Path); perr == nil && p.Index == st.Stop {
				a.Replaying = p.Subject
			}
		}
	}
	// --no-optional-locks: a plain status may refresh and rewrite the index,
	// and this command must not touch a worktree.
	out, err := trackedStatus(wt.Path)
	if err != nil {
		a.Err = fmt.Errorf("status: %w", err)
		return a
	}
	// A handover's staged resolutions always make status non-empty; they are
	// what a person is finishing, not dirt. Every reader of Dirty checks
	// Paused first, so nothing that refuses a handover relies on Dirty.
	a.Dirty = out != "" && !a.Paused
	if code, why := OwnBlocks(a.Own, wt.Path, a.Dirty, a.Sessions); code != "" {
		a.Own.Blocks = code
		if why != "" {
			a.Own.Why = why
		}
	}
	if a.Tip, err = git.Tip(mainRoot, "refs/heads/"+wt.Branch); err != nil {
		a.Err = fmt.Errorf("tip: %w", err)
		return a
	}
	// What the run rebases: the branch, or the commit it is fast-forwarded
	// to first.
	tip := a.Tip
	if a.Own.FastForwards() {
		tip = a.Own.Commit
	}
	behind, ahead, err := t.behindAhead(mainRoot, tip)
	if err != nil {
		a.Err = err
		return a
	}
	a.Behind, a.Ahead = behind, ahead
	if a.Paused {
		// A run stopped here and is waiting on a person. The worktree holds
		// a half-finished rebase, so simulating another one would describe
		// a state nobody is in; the plan file has the detail.
		a.Class = Contested
		return a
	}
	if why, err := StoppedBeforeMoves(mainRoot, cfg, wt, wt.Branch); err != nil || why != "" {
		if a.Err = err; err == nil {
			a.Err = errors.New(why)
		}
		return a
	}
	if a.Stranded, err = LeftOnOldLine(mainRoot, wt); err != nil {
		a.Err = err
		return a
	}
	if len(a.Stranded) > 0 {
		a.Notes = append(a.Notes, StrandedNote(wt.Branch, a.Stranded))
	}
	if a.Class, err = t.settled(mainRoot, tip, behind, ahead); err != nil {
		a.Err = err
		return a
	}
	// An empty range is a rebase like any other, which moves the branch. One
	// behind its own remote is fast-forwarded there first, and no further.
	if a.Class == Stale && t.MovesEmpty && ahead == 0 && behind > 0 && !a.Own.FastForwards() {
		a.Class, a.Moves = Unknown, true
		a.Notes = append(a.Notes, "nothing of its own: a run moves it to "+t.name())
	}
	if a.Class == Current || a.Class == Stale {
		// Nothing a run would rebase, so nothing it would push over its
		// remote: having diverged from it keeps no run off.
		if a.Own.Blocks == OwnBlockDiverged {
			a.Own.Blocks = ""
		}
		return a
	}
	if t.InPlace {
		a.InPlace = true
		return a
	}

	a.Replay, err = SimulateRebaseTo(mainRoot, t, tip, cfg, progress...)
	if err != nil {
		a.Err = err
		return a
	}
	a.Err = errors.Join(a.Err, a.Replay.Err)
	a.Unverified = a.Replay.Truncated
	switch {
	case a.Replay.Stop != nil:
		// The replay reports a stop only when the strategies did not resolve
		// it, so a reported stop is a person's by construction. A stop with
		// no conflicted file of its own still has to name something.
		a.Class, a.Files = Contested, a.Replay.Stop.Files
		if len(a.Files) == 0 {
			a.Files = []FileOutcome{messagesOutcome(a.Replay.Stop.Messages)}
		}
	case len(a.Replay.Stops) > 0:
		// Every stop reached was resolved by a strategy.
		a.Class = Recipe
		a.Files = a.Replay.Stops[0].Files
	default:
		a.Class = Clean
	}

	collisions, graph, err := divergence(mainRoot, t, cfg, tip)
	a.Err = errors.Join(a.Err, err)
	a.Divergent = collisions
	a.Graph = graph
	if a.Replay.Truncated {
		a.Notes = append(a.Notes, a.Replay.Why)
	}
	if len(a.Divergent) > 0 {
		a.Class = Divergent
	}
	if a.Err != nil && (a.Class == Clean || a.Class == Recipe) {
		// Clean and recipe promise that a run goes through, and a run
		// refuses on the error: a version rule refusing a pick git drops as
		// already on trunk reaches no stop, which is what clean means, yet
		// fails the run. The row says unknown beside the error line rather
		// than a class the run would not honour. Contested and divergent
		// stand: the stop that earned them is a person's either way, and the
		// error says why.
		a.Class, a.Unverified = Unknown, false
	}
	return a
}

// divergence returns the collisions that make a branch a workstream rather
// than a rebase — the openapi strategy refusing at the endpoint,
// generated output that no longer merges — and separately the dependency
// graph both sides changed, which is worth a person's attention and does not
// itself change the class. That overlap is common on a long-lived branch and
// does not by itself discriminate a workstream from an ordinary rebase, so it
// is never a reason. An owned-line refusal on ordinary configuration is a
// normal conflict, not divergence either. Nor is every openapi refusal: only
// a genuine key-by-key collision (Refusal carries Keys) is generated output
// that no longer merges; the strategy's other refusals — a section guard, a
// missing section, a malformed document, a non-semver version — are ordinary
// conflicts.
func divergence(mainRoot string, t Target, cfg *Config, branch string) (collisions []Collision, graph *GraphOverlap, err error) {
	if cfg == nil {
		return nil, nil, nil
	}
	onto := t.Onto
	conflicts, err := endpointFrom(mainRoot, t.Upstream, onto, branch)
	if err != nil {
		return nil, nil, fmt.Errorf("endpoint: %w", err)
	}
	for _, c := range conflicts {
		f, ferr := tryStrategy(mainRoot, t.scripts(), cfg, c)
		err = errors.Join(err, ferr)
		if f.Strategy == StrategyOpenAPI && !f.Resolved && len(f.Keys) > 0 {
			collisions = append(collisions, Collision{Path: c.Path, Groups: f.Groups})
		}
	}
	if len(cfg.DependencyGraph) == 0 {
		return collisions, nil, err
	}
	base, berr := t.base(mainRoot, branch)
	if berr != nil {
		return collisions, nil, errors.Join(err, fmt.Errorf("merge-base: %w", berr))
	}
	branchTouched, terr := dependencyChanges(mainRoot, cfg, base, branch)
	err = errors.Join(err, terr)
	trunkTouched, terr := dependencyChanges(mainRoot, cfg, base, onto)
	err = errors.Join(err, terr)
	if len(branchTouched) > 0 && len(trunkTouched) > 0 {
		graph = &GraphOverlap{Branch: branchTouched, Trunk: trunkTouched}
	}
	return collisions, graph, err
}

// dependencyChanges lists the dependency_graph paths changed between base
// and rev beyond lines an owned-line rule declares. Paths are read
// NUL-separated so quoted names are not missed.
func dependencyChanges(mainRoot string, cfg *Config, base, rev string) ([]string, error) {
	changed, err := gitEnv(mainRoot, nil, nil, "diff", "--name-only", "-z", base, rev, "--")
	if err != nil {
		return nil, fmt.Errorf("diff %s..%s: %w", base, rev, err)
	}
	var touched []string
	for _, path := range strings.Split(changed, "\x00") {
		if path == "" || !matchesAny(cfg.DependencyGraph, path) {
			continue
		}
		only, err := onlyOwnedLines(mainRoot, cfg, base, rev, path)
		if err != nil {
			return nil, err
		}
		if !only {
			touched = append(touched, path)
		}
	}
	return touched, nil
}

// onlyOwnedLines reports whether every line changed in path between base
// and rev is one an owned-line rule declares for it: a version bump in a
// manifest is routine, a new dependency is not. A change with no textual
// lines at all (binary, mode only) is not "only owned lines".
func onlyOwnedLines(mainRoot string, cfg *Config, base, rev, path string) (bool, error) {
	rule, ok := cfg.RuleFor(path)
	if !ok || rule.Strategy != StrategyOwnedLine {
		return false, nil
	}
	// Parse compiled this onto the rule; a rule built by hand with a bad
	// regex declares no owned line at all, which is the cautious answer.
	re, rerr := rule.lineRE(StrategyOwnedLine)
	if rerr != nil {
		return false, nil //nolint:nilerr // no owned line is the cautious answer, as above
	}
	diff, err := gitEnv(mainRoot, nil, nil, "diff", "-U0", base, rev, "--", path)
	if err != nil {
		return false, fmt.Errorf("diff %s: %w", path, err)
	}
	// A line is a file header because of where it sits, not because of what
	// it starts with: "---" and "+++" head the part before the first hunk,
	// and inside a hunk the same characters are a removed line whose own text
	// begins "-- " or an added one beginning "++ ". Treating those as headers
	// skipped real changes, and a change that is not only owned lines could
	// then pass as one.
	textual, inHunk := 0, false
	for _, l := range strings.Split(diff, "\n") {
		switch {
		case strings.HasPrefix(l, "diff --git "):
			inHunk = false
		case strings.HasPrefix(l, "@@ "):
			inHunk = true
		case !inHunk:
			// Still in the file header: --- , +++ , index, mode, and the rest.
		case strings.HasPrefix(l, "+"), strings.HasPrefix(l, "-"):
			textual++
			if !re.MatchString(l[1:]) {
				return false, nil
			}
		}
	}
	return textual > 0, nil
}
