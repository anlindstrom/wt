package wtsync

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// messagesPath stands in for a conflict merge-tree reports only in its
// messages, with no three blobs of its own to show.
const messagesPath = "(see messages)"

// messagesOutcome is the stand-in for a stop with no conflicted file of its
// own to name: merge-tree explained itself only in its messages, or the
// sequencer stopped with nothing unmerged. note says which, and an empty one
// distinguishes "merge-tree said nothing useful" from either.
func messagesOutcome(note string) FileOutcome {
	if note == "" {
		note = "merge-tree reported a conflict with no details"
	}
	return FileOutcome{Path: messagesPath, Note: note}
}

// Stop is one commit at which a rebase stops, with what the declared
// strategies answered for every file it conflicts on.
type Stop struct {
	Index   int // 1-based position among the commits the rebase replays
	Total   int
	Commit  string
	Subject string
	// Conflicts carries the three blobs of each conflicted file. It is kept
	// only for the stop that stops the replay: a long branch can stop
	// dozens of times on a megabyte file, and holding every stop's blobs
	// would make one assessment cost hundreds of megabytes for bytes
	// nothing reads again.
	Conflicts []Conflict
	Messages  string
	// Files is one outcome per conflict, in the same order. Empty when
	// merge-tree reported a conflict with no blobs of its own.
	Files []FileOutcome
	// Resolved is true when every conflict here was answered by a strategy.
	Resolved bool
}

// Replay is the outcome of simulating a rebase commit by commit, with the
// declared strategies applied at every stop.
type Replay struct {
	Commits int
	// Tree is the tree the replay ended on: what the branch would carry
	// once rebased, when every stop resolved. Empty when a stop was left
	// to a person or the replay was truncated.
	Tree string
	// Stops is every stop the replay reached, in order.
	Stops []Stop
	// Stop is the first stop the strategies did not resolve — the one a
	// person owns. nil when every stop resolved, or there was none.
	Stop *Stop
	// Truncated is set when the replay could not carry past a stop it
	// resolved: a script claimed a path, and a script can only be checked
	// in the object store, never asked for bytes. Why says which.
	Truncated bool
	Why       string
	// Likely are the commits after Stop that change a file trunk changed:
	// stops the replay could not reach, named by overlap alone.
	Likely []LikelyStop
	// Reworked are the replayed commits trunk carries under the same
	// subject and author, as a patch of its own.
	Reworked []ReworkedCommit
	// Err collects strategy failures — a script that would not run, a
	// declaration that will not build. A file whose strategy failed is not
	// resolved, so the class fails closed; this carries the reason.
	Err error
}

// simEnv makes the throwaway commits deterministic and free of any signing
// or identity configuration.
var simEnv = []string{
	"GIT_AUTHOR_NAME=wt sync", "GIT_AUTHOR_EMAIL=wt-sync@localhost",
	"GIT_COMMITTER_NAME=wt sync", "GIT_COMMITTER_EMAIL=wt-sync@localhost",
	"GIT_AUTHOR_DATE=2000-01-01T00:00:00Z", "GIT_COMMITTER_DATE=2000-01-01T00:00:00Z",
}

// SimulateRebase replays branch onto `onto` inside the object store, the way
// `git rebase onto` would, applying cfg's declared strategies at every stop
// and carrying their answers forward. It reports every stop it reached and
// the first one the strategies did not resolve. No ref, index or working
// tree is touched; the only objects created are unreachable blobs, trees and
// commits. A nil cfg claims nothing, so the first stop is the last.
func SimulateRebase(mainRoot, onto, branch string, cfg *Config) (Replay, error) {
	return SimulateRebaseTo(mainRoot, Target{Onto: onto}, branch, cfg)
}

// ReplayProgress is told, before each commit a simulation replays, how many
// of the total are done.
type ReplayProgress func(done, total int)

// SimulateRebaseTo is SimulateRebase against t: the commits above t's
// cutoff replayed onto t.Onto, with the scripts read from t's trunk. Each
// of progress follows it commit by commit.
func SimulateRebaseTo(mainRoot string, t Target, branch string, cfg *Config, progress ...ReplayProgress) (Replay, error) {
	onto, scripts := t.Onto, t.scripts()
	var rep Replay
	// The same selection and order the run's rebase uses: right side only,
	// merges flattened, topological, and a commit trunk already carries
	// patch for patch left out, as the rebase leaves it out before it is
	// applied — unless it changes a lifted file, when the run keeps it in
	// the list so that a bump both sides made is replayed and lifted rather
	// than dropped unseen; one whose merge then changes nothing is skipped
	// below, as the rebase drops it. The subject and the paths of every
	// commit come back with the list: a stop needs the subject, the lift
	// needs the paths, and asking at each stop is one more git process per
	// stop.
	commits, err := t.replayed(mainRoot, branch, cfg, "--reverse", "--topo-order", "--right-only", "--no-merges")
	if err != nil {
		return rep, err
	}
	lifting := cfg.liftPatterns()
	rep.Commits = len(commits)
	if rep.Reworked, err = reworkedOnTrunk(mainRoot, t, branch, commits); err != nil {
		return rep, err
	}
	base, err := gitEnv(mainRoot, nil, nil, "rev-parse", "--verify", onto+"^{commit}", "--")
	if err != nil {
		return rep, err
	}
	// The tree of base, carried alongside it rather than asked for once per
	// commit: it is onto's tree to begin with, and the tree just committed
	// after every stop. base is always a SHA computed here (verified, or a
	// commit-tree result), never a user-supplied ref, so it carries no path
	// ambiguity; no "--" here, since plain (non-`--verify`) `rev-parse`
	// echoes a trailing "--" back as a second output line, which would
	// corrupt the comparison below.
	baseTree, err := gitEnv(mainRoot, nil, nil, "rev-parse", base+"^{tree}")
	if err != nil {
		return rep, err
	}
	for i, cp := range commits {
		for _, report := range progress {
			report(i, len(commits))
		}
		c := cp.SHA
		tree, clean, conflicts, messages, err := mergeTree(mainRoot, c+"^", base, c)
		if err != nil {
			return rep, err
		}
		stop := Stop{
			Index: i + 1, Total: len(commits), Commit: c, Subject: cp.Subject,
			Conflicts: conflicts, Messages: messages,
		}
		resolved := map[string][]byte{}
		script := ""
		// A conflict merge-tree reports only in its messages has no blobs
		// to put to a strategy, so it is nobody's but a person's.
		stop.Resolved = clean || len(conflicts) > 0
		conflicted := map[string]bool{}
		for _, cf := range conflicts {
			conflicted[cf.Path] = true
			r, rerr := resolveConflict(mainRoot, scripts, cfg, cf, "")
			rep.Err = errors.Join(rep.Err, rerr)
			stop.Files = append(stop.Files, r.Outcome)
			if !r.Outcome.Resolved {
				stop.Resolved = false
				continue
			}
			if r.Outcome.Strategy == StrategyScript {
				// --check said the script owns it, which is all a
				// script can say here: it resolves against a real
				// index in a worktree, never in the object store. The
				// truncation is unconditional; RuleFor only enriches
				// Why with which script owns the path.
				if script == "" {
					script = fmt.Sprintf("a script owns %s and can only be checked before a run", cf.Path)
					if rule, ok := cfg.RuleFor(cf.Path); ok {
						script = fmt.Sprintf("%s owns %s and can only be checked before a run", rule.Run, cf.Path)
					}
				}
				continue
			}
			resolved[cf.Path] = r.Content
		}
		// The files the pick changed that git merged clean: a version both
		// sides bumped is lifted there, in the merged tree, before anything
		// decides whether the pick still changes something.
		if touchesAny(lifting, cp.Paths) {
			lifts, lerr := liftAt(mainRoot, cfg, liftSides{base: c + "^", trunk: base, branch: c, merged: tree + ":"}, conflicted, mainRoot, scripts)
			rep.Err = errors.Join(rep.Err, lerr)
			var refused []string
			for _, l := range lifts {
				stop.Files = append(stop.Files, l.Outcome)
				if !l.Outcome.Resolved {
					stop.Resolved = false
					refused = append(refused, l.Outcome.Path+": "+l.Outcome.Note)
					continue
				}
				resolved[l.Outcome.Path] = l.Content
			}
			// A pick whose merge changes nothing is one the rebase drops as
			// empty, and a lift refused there has no commit for a person's
			// fix to ride in: the run fails rather than hands over, and the
			// overview says the same, as a failure rather than a stop.
			if len(refused) > 0 && clean && tree == baseTree {
				rep.Err = errors.Join(rep.Err, fmt.Errorf("%q is already on trunk and its version cannot be lifted: %s", cp.Subject, strings.Join(refused, "; ")))
				return rep, nil
			}
		}
		if !clean || len(stop.Files) > 0 {
			if !stop.Resolved {
				rep.Stops = append(rep.Stops, stop)
				last := rep.Stops[len(rep.Stops)-1]
				rep.Stop = &last
				rep.Likely, err = likelyStops(mainRoot, t, branch, commits, stop.Index)
				return rep, err
			}
			// Past here the stop is resolved and nothing reads its bytes
			// again: keep the outcomes, drop the blobs.
			stop.Conflicts = nil
			rep.Stops = append(rep.Stops, stop)
			if script != "" {
				rep.Truncated = true
				rep.Why = fmt.Sprintf("replayed to stop %d/%d only: %s", stop.Index, stop.Total, script)
				return rep, nil
			}
			if tree, err = resolvedTree(mainRoot, tree, resolved); err != nil {
				return rep, err
			}
		}
		// A commit whose changes are already present replays to the same
		// tree; rebase drops it, so no simulated commit is made for it.
		if baseTree == tree {
			continue
		}
		base, err = gitEnv(mainRoot, simEnv, nil, "commit-tree", tree, "-p", base, "-m", "wt sync simulation")
		if err != nil {
			return rep, err
		}
		// commit-tree was just given this tree, so it is the new base's.
		baseTree = tree
	}
	rep.Tree = baseTree
	return rep, nil
}

// Endpoint merges the two tips and returns the conflicts, nil when clean. A
// conflict merge-tree reports only in its messages (no three blobs) comes
// back as one Conflict with Incomplete set and the message as its path
// description.
func Endpoint(mainRoot, onto, branch string) ([]Conflict, error) {
	return endpointFrom(mainRoot, "", onto, branch)
}

// endpointFrom is Endpoint with the merge base given: the cutoff of a
// rebase that replays only the commits above it. Empty lets git find it.
func endpointFrom(mainRoot, base, onto, branch string) ([]Conflict, error) {
	_, clean, conflicts, messages, err := mergeTree(mainRoot, base, onto, branch)
	if err != nil {
		return nil, err
	}
	if clean {
		return nil, nil
	}
	if len(conflicts) == 0 && messages != "" {
		conflicts = []Conflict{{Path: messagesPath, Incomplete: messages}}
	}
	return conflicts, nil
}

// BehindAhead counts the commits branch lacks from onto, and onto from branch.
func BehindAhead(mainRoot, onto, branch string) (behind, ahead int, err error) {
	out, err := gitEnv(mainRoot, nil, nil, "rev-list", "--left-right", "--count", onto+"..."+branch, "--")
	if err != nil {
		return 0, 0, err
	}
	fields := strings.Fields(out)
	if len(fields) != 2 {
		return 0, 0, fmt.Errorf("unexpected rev-list output %q", out)
	}
	behind, _ = strconv.Atoi(fields[0])
	ahead, _ = strconv.Atoi(fields[1])
	return behind, ahead, nil
}

// mergeTree runs one merge in the object store. mergeBase may be "" to let
// git find it. clean reports whether the merge succeeded outright, taken
// straight from merge-tree's exit status. On conflict it returns every
// conflicted file with its blobs (a missing stage or a non-blob entry marks
// the conflict Incomplete) and merge-tree's informational messages.
func mergeTree(mainRoot, mergeBase, onto, commit string) (tree string, clean bool, conflicts []Conflict, messages string, err error) {
	args := []string{"merge-tree", "--write-tree", "-z"}
	if mergeBase != "" {
		args = append(args, "--merge-base="+mergeBase)
	}
	args = append(args, "--", onto, commit)
	out, code, err := gitEnvAllow(mainRoot, nil, nil, 1, args...)
	if err != nil {
		return "", false, nil, "", fmt.Errorf("git merge-tree: %w", err)
	}
	// With -z the output is NUL-separated: the tree, then for a conflict one
	// record per index entry ("<mode> <oid> <stage>\t<path>"), then an empty
	// record ending the section, then the informational messages.
	records := strings.Split(out, "\x00")
	tree = strings.TrimSpace(records[0])
	if code == 0 {
		return tree, true, nil, "", nil
	}
	entries, next := parseStages(records[1:])
	if 1+next < len(records) {
		messages = parseMessages(records[1+next:])
	}
	conflicts = conflictsFrom(entries)
	if err := readBlobs(mainRoot, conflicts); err != nil {
		return "", false, nil, "", err
	}
	return tree, false, conflicts, messages, nil
}

// replayOutcome is what a commit replayed onto a tree comes to.
type replayOutcome int

const (
	replayClean replayOutcome = iota
	replayConflicted
	// replayEmptied is a commit that changes something the tree has already:
	// a rebase drops it. One that was empty to begin with is replayClean.
	replayEmptied
)

// replayStep merges the change of commit onto the tree cur, a full id, and
// returns the tree that makes. On a conflict that tree has the conflict
// markers in it, and conflicts is the files that have them.
func replayStep(dir, cur, commit string) (tree string, outcome replayOutcome, conflicts []Conflict, err error) {
	trees, err := gitEnv(dir, nil, nil, "rev-parse", commit+"^^{tree}", commit+"^{tree}")
	if err != nil {
		return "", 0, nil, err
	}
	parent, own, _ := strings.Cut(trees, "\n")
	tree, clean, conflicts, _, err := mergeTree(dir, parent, cur, commit)
	switch {
	case err != nil:
		return "", 0, nil, err
	case !clean:
		return tree, replayConflicted, conflicts, nil
	case tree == cur && own != parent:
		return tree, replayEmptied, nil, nil
	}
	return tree, replayClean, nil, nil
}

// parseMessages extracts the human-readable text from merge-tree's
// informational section: NUL-separated groups of a path count, that many
// paths, a conflict-type label, and the message itself
// (e.g. "1\x00v.txt\x00CONFLICT (contents)\x00CONFLICT (content): ...\n").
// Only the message of each group is kept, one per line.
func parseMessages(records []string) string {
	var msgs []string
	i := 0
	for i < len(records) {
		n, err := strconv.Atoi(records[i])
		if err != nil {
			break
		}
		i++
		i += n // the group's paths, not needed: Conflicts already names them
		if i >= len(records) {
			break
		}
		i++ // the conflict-type label, redundant with the message
		if i >= len(records) {
			break
		}
		if msg := strings.TrimSpace(records[i]); msg != "" {
			msgs = append(msgs, msg)
		}
		i++
	}
	return strings.Join(msgs, "\n")
}
