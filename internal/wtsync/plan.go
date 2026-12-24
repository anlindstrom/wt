package wtsync

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/anlindstrom/wt/internal/atomicfile"
	"github.com/anlindstrom/wt/internal/git"
	"github.com/anlindstrom/wt/internal/repo"
)

// PlanName is the brief a run leaves in a worktree's own git dir when it
// stops at a conflict a person owns.
const PlanName = "wt-sync-plan.md"

// StateName is the machine-readable half of the same handover, and the
// marker the tool acts on: what resume needs in order to prove the worktree
// is still what the run left, and to continue that run rather than start a
// new one. The markdown is for a person; this is for the tool, so a person
// deleting the markdown does not make a handed-over rebase unrecoverable.
const StateName = "wt-sync-state.json"

// PlanPath is where the brief lives for a worktree's git dir.
func PlanPath(gitDir string) string { return filepath.Join(gitDir, PlanName) }

// StatePath is where the sidecar lives for a worktree's git dir.
func StatePath(gitDir string) string { return filepath.Join(gitDir, StateName) }

// LeftLock is the lock a run left behind when it handed a stop over, so the
// resume or undo that continues that run can take it over and nothing else
// can.
type LeftLock struct {
	PID     int   `json:"pid"`
	Started int64 `json:"started"`
	// Host is the machine the process runs on, for a Settling handover, whose run
	// may be at work.
	Host string `json:"host,omitempty"`
}

// Left is l as a handover records it.
func (l *Lock) Left() LeftLock {
	host, _ := os.Hostname() // "" is a host nothing can be told of
	return LeftLock{PID: l.PID, Started: l.Started.Unix(), Host: host}
}

// State is everything resume and undo need. The trunk SHA is the run's, not
// whatever origin/<trunk> means later: a resume that read a newer
// declaration would apply strategies the stopped rebase was never planned
// with.
type State struct {
	// Format is set by the run that first stops, and kept from then on.
	Format   Format `json:"format"`
	Branch   string `json:"branch"`
	Work     string `json:"work"`
	Trunk    string `json:"trunk"`
	TrunkRef string `json:"trunk_ref"`
	Onto     string `json:"onto"`
	// OntoRef is the ref --onto named, as given, when the run rebased onto
	// it rather than trunk; empty for trunk.
	OntoRef string `json:"onto_ref,omitempty"`
	// FollowUps is the commands that move the worktrees stacked on this one
	// once the rebase onto OntoRef finishes: printed by resume.
	FollowUps []string `json:"follow_ups,omitempty"`
	Upstream  string   `json:"upstream"`
	Epoch     int64    `json:"epoch"`
	Safety    string   `json:"safety"`
	OldTip    string   `json:"old_tip"`
	// Found is the tip the safety ref pins when that is not OldTip: the run
	// fast-forwarded the branch to its own remote before the rebase, so the
	// rebase started from OldTip and undo goes back to Found. Empty when the
	// two are the same.
	Found string `json:"found,omitempty"`
	Stop  int    `json:"stop"`
	// StoppedCommit is the commit of the old line the rebase stopped at: a
	// resume is a rebase wt drove from start to end only while the sequencer
	// is still at it (AtHandoverStop).
	StoppedCommit string `json:"stopped_commit,omitempty"`
	// TodoHash is a hash of the sequencer's list of what is still to replay
	// at the handover (TodoHash): a resume is wt's own only while the list is
	// the one wt left.
	TodoHash string `json:"todo_hash,omitempty"`
	// ByHand says an earlier leg of the run was advanced past its handover
	// stop by hand: the replay is not one wt drove, whatever the later stops.
	ByHand bool `json:"by_hand,omitempty"`
	// Drove is the tip a resume of a reorder left when wt drove the rebase to
	// its end: a retry that finds the branch there has no sequencer to be at.
	Drove string `json:"drove,omitempty"`
	// Stack says the run is a --stack run: nothing of it is resumed once its
	// record is gone.
	Stack bool `json:"stack,omitempty"`
	// Again is the command that starts the run over with the scope it was
	// given; empty for a run `wt sync rebase <work>` starts.
	Again string `json:"again,omitempty"`
	// Reorder says the run folds order! commits: nothing of it is resumed or
	// pushed once the record that holds the moves is gone.
	Reorder  bool              `json:"reorder,omitempty"`
	Total    int               `json:"total"`
	Resolved map[string]string `json:"resolved"`
	Strategy map[string]string `json:"strategy"`
	// Lifted is what the version rule said for each path it lifted rather
	// than resolved at the stop, so a report of the handover can say it the
	// way the run did.
	Lifted  map[string]string `json:"lifted,omitempty"`
	Deleted []string          `json:"deleted"`
	Left    []string          `json:"left"`
	// Head is where HEAD was when the handover was written: detached, at
	// the last pick before the stop. A commit a person makes inside the
	// rebase moves HEAD off it, which is how undo knows to name that commit
	// rather than abort it away.
	Head string `json:"head"`
	// Stopped is every path the rebase stopped on up to this handover,
	// across every earlier handover of the same run.
	Stopped []string `json:"stopped"`
	// Unmerged is the paths the index held unmerged when wt stopped at this
	// handover: a path of Left that is not among them was never a conflict,
	// and resolving it is no conflict resolution.
	Unmerged []string `json:"unmerged,omitempty"`
	// Resolutions is what a person resolved at each conflict stop wt handed
	// over, as resume found it staged: the fold's content check takes those
	// paths as intended. Across every earlier handover of the same run.
	Resolutions []StopResolution `json:"resolutions,omitempty"`
	// Fixes is what a person changed at each check stop of the run, as
	// resume found it, across every earlier handover.
	Fixes []CheckFix `json:"fixes,omitempty"`
	Lock  LeftLock   `json:"lock"`
	// Check is the each_commit check that failed at the stop, when that is
	// what the handover is: nothing unmerged, HEAD the commit that failed,
	// and resume runs the check again there before it goes on.
	Check *CheckStop `json:"check,omitempty"`
	// Layers is what the per-layer steps did at the layer stops before the
	// handover, for resume to go on from; absent when none is declared.
	Layers *LayerState `json:"layers,omitempty"`
	// Unchecked is the each_commit checks the run did not run before the
	// handover, owed for the whole branch: resume carries them on.
	Unchecked []Unchecked `json:"unchecked,omitempty"`
	// Edit is the commit a --stack --edit run stops at, and once the run
	// went on from it what it was amended to; AtEdit says this handover is
	// that stop: HEAD the commit, for a person to amend.
	Edit   *EditStop `json:"edit,omitempty"`
	AtEdit bool      `json:"at_edit,omitempty"`
	// Settle is set once the rebase of a --stack run has finished, before its
	// steps run and its layers are settled: a resume goes straight on to the
	// layers. The run that wrote it may still be at work, under Lock.
	Settle *Settling `json:"settle,omitempty"`
	// EachCommit is where the run's each_commit checks run: all, tips or
	// off. Empty is all.
	EachCommit string `json:"each_commit,omitempty"`
	// Context is, at a stop at a fixup a fold moved ahead of its context,
	// the hunks of it that lack their context there: resume checks that
	// the resolution drops none of the fixup's lines.
	Context []ContextGap `json:"context,omitempty"`
	// TrunkCopy is, at a conflict stop at a commit the target carries
	// reworked, that copy and what a drop takes and keeps: resume --drop
	// acts on it and on nothing else.
	TrunkCopy *TrunkCopy `json:"trunk_copy,omitempty"`
	// DropKept is the ref a --drop at this stop kept the person's files
	// under, written before it replaced any.
	DropKept string `json:"drop_kept,omitempty"`
	// DropLeft is the files a --drop at this stop set out to replace and has
	// not yet: written before the first and after each, so a drop cut short
	// is known, and only a --drop goes on from it.
	DropLeft []string `json:"drop_left,omitempty"`
	// NoPush says the run was started with --no-push, or a resume of it
	// was: no resume of the run pushes unless --push is given on it.
	NoPush bool `json:"no_push,omitempty"`
}

// Settling is a finished --stack rebase whose layers are still to be settled:
// what the run writes down about it ahead of anywhere else.
type Settling struct {
	// NewTip is where the rebase left the line, and Head where wt last did.
	NewTip string `json:"new_tip"`
	Head   string `json:"head"`
	// Owed is the checks the run still owes; from an older wt, its steps too.
	Owed []string `json:"owed,omitempty"`
	// Adopting says the checks of an adopted line have not run, so that what the
	// steps commit may be due more than Owed has.
	Adopting bool `json:"adopting,omitempty"`
	// Record is what the line's owed record is to hold, with no steps where it
	// is to be gone. nil in a handover an older wt wrote, after the steps.
	Record *Owed `json:"record,omitempty"`
	// Found and Keep are StepsRecord's.
	Found string `json:"found,omitempty"`
	Keep  bool   `json:"keep,omitempty"`
	// Confirmed says wt drove the rebase from start to end, and Emptied is the
	// commits it dropped as empty.
	Confirmed bool      `json:"confirmed,omitempty"`
	Emptied   []Dropped `json:"emptied,omitempty"`
	// Finish is, for a rebase finished by hand that --adopt took over, where it
	// finished: the layers are settled there. "" for any other.
	Finish string `json:"finish,omitempty"`
}

// StopResolution is one path a person resolved at a conflict stop: the commit
// of the old line being replayed, and the entry the path got when resume
// continued, Mode and Blob as the index held them. A path the person
// resolved by deleting has neither.
type StopResolution struct {
	Commit string `json:"commit"`
	Path   string `json:"path"`
	Mode   string `json:"mode,omitempty"`
	Blob   string `json:"blob,omitempty"`
	// Order is the stop this was made at among the run's stops that left a
	// record, oldest first; a check fix applies only to a resolution made
	// before it.
	Order int `json:"order,omitempty"`
	// Drop marks a file --drop set to the target's side at the stop: kept
	// across a retry of the stop, which finds only the conflicts again.
	Drop bool `json:"drop,omitempty"`
}

// CheckFix is what a person changed at a check stop wt handed over: HEAD was
// the commit Stop with tree Before, and resume found it with tree After, an
// amend of it or a commit added above it. The fold's content check takes the
// change as intended, merged into the line it compares the result to.
type CheckFix struct {
	Stop   string `json:"stop"`
	Before string `json:"before"`
	After  string `json:"after"`
	// Added is the commit a person added above Stop, when the fix is a
	// commit of its own and not an amend: a layer that ends there, and every
	// layer above it, counts one commit more.
	Added string `json:"added,omitempty"`
	// Head is HEAD as resume found it: the commit Added, or the amend of
	// Stop.
	Head string `json:"head,omitempty"`
	// Order is as on StopResolution.
	Order int `json:"order,omitempty"`
}

// CheckStop is a failed check as the handover records it.
type CheckStop struct {
	Step    string `json:"step"`
	Commit  string `json:"commit"`
	Subject string `json:"subject"`
	Err     string `json:"error"`
}

// ResolvedPaths is the paths the strategies staged at the handover, sorted:
// the order every caller that lists them or hands them on wants them in.
func (s State) ResolvedPaths() []string {
	paths := make([]string, 0, len(s.Resolved))
	for p := range s.Resolved {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	return paths
}

// WritePlanFile writes the human brief.
func WritePlanFile(gitDir, plan string) error {
	return atomicfile.WriteDurable(PlanPath(gitDir), []byte(plan))
}

// WriteState writes the sidecar. Write the brief first: this is the marker,
// and a marker present without its brief is worse than the reverse.
func WriteState(gitDir string, s State) error {
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	return atomicfile.WriteDurable(StatePath(gitDir), append(data, '\n'))
}

// ReadState reads the sidecar; ok is false when there is none. The maps and
// slices come back non-nil even when the JSON carried null or omitted them,
// so a caller continuing a run can write to them without checking first: a
// nil map assignment panics, and the sidecar is exactly the place a resume
// records what it resolved.
func ReadState(gitDir string) (State, bool, error) {
	data, err := os.ReadFile(StatePath(gitDir))
	if os.IsNotExist(err) {
		return State{}, false, nil
	}
	if err != nil {
		return State{}, false, err
	}
	var s State
	if err := json.Unmarshal(data, &s); err != nil {
		return State{}, false, fmt.Errorf("%s: %w", StatePath(gitDir), err)
	}
	if s.Format == 0 {
		work := cmp.Or(s.Work, s.Branch)
		way := workCommand("resume", work) + " goes on with a rebase that is still stopped, or " + undoWay(work)
		if s.Head == "" {
			way += " (" + workCommand("undo --force", work) + " if it cannot tell the run's commits from yours)"
		}
		return State{}, false, &OlderError{File: StatePath(gitDir), Branch: s.Branch, Way: way}
	}
	if err := refuseNewer(StatePath(gitDir), s.Format, settleFormat); err != nil {
		return State{}, false, err
	}
	if s.Resolved == nil {
		s.Resolved = map[string]string{}
	}
	if s.Strategy == nil {
		s.Strategy = map[string]string{}
	}
	if s.Deleted == nil {
		s.Deleted = []string{}
	}
	if s.Left == nil {
		s.Left = []string{}
	}
	return s, true, nil
}

// HasPlan reports whether a run left a handover in this git dir.
func HasPlan(gitDir string) (bool, error) {
	_, err := os.Stat(StatePath(gitDir))
	if err == nil {
		return true, nil
	}
	if os.IsNotExist(err) {
		return false, nil
	}
	return false, err
}

// RemovePlan deletes both halves of a handover, and any temp file a crashed
// write left. A run that ends — completed, undone, or restored — has nothing
// left to hand over, and a stale marker would report the worktree as waiting
// on somebody forever.
//
// The sidecar goes first, mirroring the write order that puts the marker
// last, and every path is attempted: a markdown file an editor has locked or
// a read-only mount holds must not be able to leave the marker behind. The
// errors are joined so the caller still hears about what would not go.
func RemovePlan(gitDir string) error {
	var errs []error
	for _, p := range []string{StatePath(gitDir), PlanPath(gitDir), StatePath(gitDir) + ".tmp", PlanPath(gitDir) + ".tmp"} {
		if err := atomicfile.Remove(p); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// PlanHolders lists the worktrees holding a handover. The main checkout is
// never a rebase target, so it is not looked at.
func PlanHolders(worktrees []repo.Worktree) ([]repo.Worktree, error) {
	var out []repo.Worktree
	for _, wt := range worktrees {
		if wt.IsMain {
			continue
		}
		gitDir, err := GitDir(wt.Path)
		if err != nil {
			return nil, err
		}
		has, err := HasPlan(gitDir)
		if err != nil {
			return nil, err
		}
		if has {
			out = append(out, wt)
		}
	}
	return out, nil
}

// renderEditPlan is the brief left at the stop --edit asked for.
func renderEditPlan(in PlanInput) string {
	h := in.Handover
	var b strings.Builder
	fmt.Fprintf(&b, "# edit %s on the line of %s\n", git.ShortID(h.Commit, 7), in.Work)
	fmt.Fprintf(&b, "stopped after %d/%d at %s %q, as --edit asked\n", h.Index, h.Total, git.ShortID(h.Commit, 7), oneLinePlan(h.Subject))
	b.WriteString("\n## yours\n")
	b.WriteString("HEAD is the commit, and nothing is unmerged. Change the tree as the commit should have it and\n")
	b.WriteString("amend it (git commit --amend), or add commits of your own, so the worktree is clean again.\n")
	b.WriteString("Every commit above it is then replayed onto what you made of it: a commit that already\n")
	b.WriteString("carried the change shrinks to what is still its own, one that carried nothing else is\n")
	b.WriteString("dropped, and a conflict with the change is a stop like any other.\n")
	fmt.Fprintf(&b, "wt sync resume %s goes on; before any branch moves, the line's content must be what it\n", in.Work)
	b.WriteString("was with your change merged in, or nothing moves and the rebase is put back.\n")
	fmt.Fprintf(&b, "wt sync undo %s puts back the line and every layer, and keeps what you amended under a\n", in.Work)
	b.WriteString("safety ref it names.\n")
	return b.String()
}

// EditStopLine is what a person is told at the stop --edit asked for.
func EditStopLine(work, commit, subject string) string {
	return fmt.Sprintf("%s needs you. stopped at %s %q to edit · amend it (git commit --amend) or commit on top of it, then wt sync resume %s (or wt sync undo %s)",
		work, git.ShortID(commit, 7), oneLinePlan(subject), work, work)
}

// NeedsYouLine is the after-the-fact line for a stop a person owns: what is
// left, and what to do about it. Generated here and printed verbatim; never
// composed by hand. It carries no wt: prefix: the run's closing line does,
// and a person reads this one under the worktree's own heading.
func NeedsYouLine(work string, left []string) string {
	files := "-"
	if len(left) > 0 {
		files = path.Base(left[0])
		if n := len(left) - 1; n > 0 {
			files += " +" + strconv.Itoa(n)
		}
	}
	return fmt.Sprintf("%s needs you. %d left after resolvers: %s · %s",
		work, len(left), files, WayOut(Way{Work: work, Plan: true, Rebasing: true, OwesAdd: true}))
}

// RebasedLine is the after-the-fact line for a rebase that finished:
// how many trunk commits it took in and, for a session whose picture of the
// worktree is now out of date, the files the rebase stopped on.
func RebasedLine(work, trunk string, landed int, check []string) string {
	line := fmt.Sprintf("wt: %s rebased on %s (+%d)", work, trunk, landed)
	if len(check) == 0 {
		return line
	}
	shown := check[:min(len(check), 3)]
	names := make([]string, len(shown))
	for i, p := range shown {
		names[i] = path.Base(p)
	}
	line += ". yours to check: " + strings.Join(names, ", ")
	if n := len(check) - len(shown); n > 0 {
		line += " +" + strconv.Itoa(n)
	}
	return line
}

// FastForwardedLine is the line for a session idle in a worktree a run
// fast-forwarded to its own remote and had nothing to rebase in: n commits
// arrived under it.
func FastForwardedLine(work, ref string, n int) string {
	return fmt.Sprintf("wt: %s fast-forwarded to %s (+%d)", work, ref, n)
}

// UndoneLine is the line for a session idle in a worktree wt sync undo put
// back: its files moved again. An undo that aborted a handover but stopped
// before rewinding it says where the branch still is.
func UndoneLine(work, at string, rewound bool) string {
	if !rewound {
		return fmt.Sprintf("wt: %s undo stopped partway, still at %s", work, at)
	}
	return fmt.Sprintf("wt: %s undone, back at %s", work, at)
}

// PlanInput is everything the brief is rendered from.
type PlanInput struct {
	MainRoot string
	Work     string
	Branch   string
	TrunkRef string // origin/<trunk>, or the ref --onto named, for the title
	// OntoRef is the ref --onto named, "" for a rebase onto trunk: what
	// HEAD is at a stop.
	OntoRef  string
	Trunk    string // the commit rebased onto, for the per-file log
	Base     string // the merge base, for the per-file log
	Landing  Landing
	Handover Handover
	Config   *Config
	// EachCommit is the run's --each-commit mode; the plan says so when it
	// is not all. Stacked says the run has layers.
	EachCommit string
	Stacked    bool
	// Failed is why the run could not go on, for a rebase it could not put
	// back either; "" for a stop it leaves to a person.
	Failed string
}

// renderFailedPlan is the brief of a rebase that failed and is still there.
func renderFailedPlan(in PlanInput) string {
	return fmt.Sprintf("# rebase %s onto %s\nthe run failed and left its rebase here: %s\n\n%s\n",
		in.Work, in.TrunkRef, in.Failed, WayOut(Way{Work: in.Work}))
}

// RenderPlan writes the brief left at a stop (PlanName): what landed, what
// the strategies already did and must not be re-opened, what is left for a
// person with the trunk-side reason for each file, where hand-merging is
// forbidden outright, and what runs once the rebase completes. Every
// section removes a specific expense; none of it costs a model anything to
// produce.
func RenderPlan(in PlanInput) (string, error) {
	if in.Failed != "" {
		return renderFailedPlan(in), nil
	}
	if in.Handover.Check != nil {
		return renderCheckPlan(in), nil
	}
	if in.Handover.Edit {
		return renderEditPlan(in), nil
	}
	var b strings.Builder
	fmt.Fprintf(&b, "# rebase %s onto %s\n", in.Work, in.TrunkRef)
	scopes := in.Landing.ScopeLine()
	if scopes == "" {
		scopes = "none named"
	}
	fmt.Fprintf(&b, "%s. scopes: %s\n", in.Landing.Header(), scopes)
	if note := EachCommitNote(in.EachCommit, in.Stacked); note != "" {
		fmt.Fprintf(&b, "%s\n", note)
	}
	fmt.Fprintf(&b, "stopped at stop %d/%d", in.Handover.Index, in.Handover.Total)
	if in.Handover.Subject != "" {
		fmt.Fprintf(&b, ", replaying %q", oneLinePlan(in.Handover.Subject))
	}
	b.WriteString("\n")
	if c := in.Handover.TrunkCopy; c != nil {
		fmt.Fprintf(&b, "\n## maybe already on trunk, reworked\n%s\n", c.Offer(in.Work, in.Handover.Commit))
	}

	conflicts := map[string]Conflict{}
	for _, c := range in.Handover.Conflicts {
		conflicts[c.Path] = c
	}
	outcomes := map[string]FileOutcome{}
	var resolved []FileOutcome
	for _, f := range in.Handover.Files {
		outcomes[f.Path] = f
		if f.Resolved {
			resolved = append(resolved, f)
		}
	}

	// Left is the set of paths handed to a person, and NeedsYouLine counts
	// the same field: deriving this section from Files instead would let the
	// file say "2 files" while the terminal says "3 left". A path Left names
	// that Files has no outcome for is listed by name alone — a handover must
	// not fail because two lists disagree. An empty Left falls back to the
	// unresolved outcomes, for a caller that does not set it.
	var left []FileOutcome
	if len(in.Handover.Left) > 0 {
		for _, p := range in.Handover.Left {
			f, ok := outcomes[p]
			if !ok {
				f = FileOutcome{Path: p}
			}
			left = append(left, f)
		}
	} else {
		for _, f := range in.Handover.Files {
			if !f.Resolved {
				left = append(left, f)
			}
		}
	}

	if len(resolved) > 0 {
		b.WriteString("\n## already resolved — do not re-open\n")
		for _, f := range resolved {
			fmt.Fprintf(&b, "%-40s %s\n", f.Path, f.By())
		}
	}

	fmt.Fprintf(&b, "\n## yours — %d file%s\n", len(left), pluralPlan(len(left)))
	// A rebase replays the branch onto trunk, so HEAD is trunk's side: the
	// opposite of what a merge trains people to expect, and one wrong
	// resolution is what saying so costs to prevent. Said only where a file
	// carries markers: a file the version rule refused to lift has none,
	// since git merged it clean.
	markers := false
	for _, f := range left {
		if !f.Lifted {
			markers = true
		}
	}
	if markers {
		replayed := "<sha>"
		if in.Handover.Subject != "" {
			replayed += " (" + oneLinePlan(in.Handover.Subject) + ")"
		}
		fmt.Fprintf(&b, "<<<<<<< HEAD is %s, >>>>>>> %s is the branch's commit being replayed\n", cmp.Or(in.OntoRef, "trunk"), replayed)
	}
	for _, f := range left {
		note := f.Note
		unlifted := ""
		switch {
		case f.Lifted:
			// A file git merged clean whose version rule refused to lift
			// it: it carries trunk's value, and the version the branch
			// needs is a person's to write. Where the stop has no conflict
			// at all, the pick is already committed, and resume amends what
			// they stage into it.
			note = fmt.Sprintf("%s refused to lift it: %s", f.Strategy, f.Note)
			switch {
			case f.Note == shapeRefusal:
				// The lines did not pair up: the branch added or removed
				// one, and nothing says it bumped anything. Writing a
				// version here would bump an API the branch never changed.
				unlifted = "no markers: the branch added or removed a version line; check the version lines by hand, git add the file, then wt sync resume"
			case !markers:
				unlifted = "no markers: the commit is already made, with trunk's value; write the version the branch should carry, above trunk's, then git add it, and wt sync resume amends it into the commit"
			default:
				unlifted = "no markers: git merged it with trunk's value; write the version the branch should carry, above trunk's, then git add it"
			}
		case f.Strategy != "":
			// A file a declaration claims, whose strategy refused it: it is
			// a person's after all, and saying which strategy refused and
			// why is the whole reason they can trust that.
			note = fmt.Sprintf("%s refused it: %s", f.Strategy, f.Note)
		case f.Note == "unclaimed":
			if c, ok := conflicts[f.Path]; ok {
				note = shapeOf(in.MainRoot, c)
			}
			// A fixup moved ahead of its context conflicts because what
			// it changes is not there yet: not two intents to merge.
			if gaps := gapsOf(in.Handover.Context, f.Path); len(gaps) > 0 {
				note = gaps[0].Line()
				for _, g := range gaps[1:] {
					note += "\n" + strings.Repeat(" ", 41) + g.Line()
				}
			}
		}
		// A path Left names but Files does not describe has no note at all,
		// and a line of padding with nothing after it is noise.
		b.WriteString(strings.TrimRight(fmt.Sprintf("%-40s %s", f.Path, note), " ") + "\n")
		if unlifted != "" {
			fmt.Fprintf(&b, "    %s\n", unlifted)
		}
		subject, err := trunkSubject(in.MainRoot, in.Base, in.Trunk, f.Path)
		if err != nil {
			return "", err
		}
		if subject != "" {
			fmt.Fprintf(&b, "    trunk: %s\n", oneLinePlan(subject))
		}
	}

	if gaps := in.Handover.Context; len(gaps) > 0 {
		// The section's heading holds for every hunk under it; a stop with
		// a hunk a resolution may keep leaves the way out to each hunk.
		heading, why := "see each hunk", "Each hunk below says whether a resolution here can keep it."
		if !slices.ContainsFunc(gaps, func(g ContextGap) bool { return g.Change != GapNeedsLater }) {
			heading, why = "undo and retarget, not a resolution", "A resolution here has nowhere to put those hunks."
			if !slices.ContainsFunc(gaps, func(g ContextGap) bool { return g.Doubt == "" }) {
				heading = "not a resolution"
			}
		}
		fmt.Fprintf(&b, "\n## a fixup moved ahead of its context — %s\n", heading)
		fmt.Fprintf(&b, "%s %q was written above the commits that add what it changes, and the fold puts it\n",
			git.ShortID(gaps[0].Fixup, 7), oneLinePlan(gaps[0].FixupSubject))
		fmt.Fprintf(&b, "right behind %s %q. %s\n", git.ShortID(gaps[0].Target, 7), oneLinePlan(gaps[0].TargetSubject), why)
		for _, g := range gaps {
			fmt.Fprintf(&b, "%s\n    %s\n", g.Line(), g.Retarget(in.Work))
		}
		fmt.Fprintf(&b, "wt sync resume %s refuses a resolution that drops lines of the fixup the old tip has and no\n", in.Work)
		b.WriteString("later commit brings; --allow-dropped goes on when the drop is meant.\n")
	}

	if in.Config != nil {
		// A glob that matches a file this stop handed over is not listed:
		// telling a person both to resolve a file and never to touch it is
		// worse than saying nothing.
		asked := map[string]bool{}
		for _, f := range left {
			asked[f.Path] = true
		}
		claims := func(pattern string) bool {
			for p := range asked {
				if MatchGlob(pattern, p) {
					return true
				}
			}
			return false
		}
		// One row per declared path, naming everything that owns it in
		// the order it applies: the strategy at the stop, then the deferred
		// step once the rebase completes. Two globs that overlap are still
		// two rows; only the same path is folded.
		owners := map[string][]string{}
		var paths []string
		own := func(p, by string) {
			if claims(p) {
				return
			}
			if _, seen := owners[p]; !seen {
				paths = append(paths, p)
			}
			owners[p] = append(owners[p], by)
		}
		for _, r := range in.Config.Conflicts {
			for _, p := range r.Paths {
				own(p, r.Strategy)
			}
		}
		for _, d := range in.Config.Defer {
			for _, p := range d.Paths {
				own(p, fmt.Sprintf("the deferred `%s` owns it", d.Run))
			}
		}
		sort.Strings(paths)
		if len(paths) > 0 {
			b.WriteString("\n## never hand-merge here\n")
			for _, p := range paths {
				fmt.Fprintf(&b, "%-40s ->  %s\n", p, strings.Join(owners[p], ", then "))
			}
		}
		if len(in.Config.Defer) > 0 {
			b.WriteString("\n## deferred, runs when the rebase completes\n")
			for _, d := range in.Config.Defer {
				b.WriteString(d.Run + "\n")
			}
		}
	}

	fmt.Fprintf(&b, "\n%s\n", WayOut(Way{Work: in.Work, Plan: true, Rebasing: true, OwesAdd: true}))
	return b.String(), nil
}

// gapsOf is the gaps of path.
func gapsOf(gaps []ContextGap, path string) []ContextGap {
	var out []ContextGap
	for _, g := range gaps {
		if g.Path == path {
			out = append(out, g)
		}
	}
	return out
}

// shapeOf describes one unresolved conflict for the brief: both sides only
// added lines (a five-second read), or they overlap. A blob git will not
// diff as text is reported as overlapping, which is the cautious answer.
func shapeOf(mainRoot string, c Conflict) string {
	base := sideBlob{c.Base, c.BaseOID}
	tAdd, tDel, terr := blobDiff(mainRoot, base, sideBlob{c.Trunk, c.TrunkOID})
	bAdd, bDel, berr := blobDiff(mainRoot, base, sideBlob{c.Branch, c.BranchOID})
	if terr != nil || berr != nil || tDel != 0 || bDel != 0 {
		return "same hunk both sides"
	}
	return fmt.Sprintf("additive only (trunk +%d, ours +%d)", tAdd, bAdd)
}

// sideBlob is one side of a conflict: its bytes, and git's id for them when
// the index already printed one.
type sideBlob struct {
	data []byte
	oid  string
}

// blobDiff counts the lines added and removed between two blobs with git's
// own numstat over objects it already holds. The output is
// "<added>\t<removed>\t<oidA> => <oidB>" (verified 2026-09-09) and "-\t-\t…"
// for a blob git treats as binary, which is reported as not textual.
func blobDiff(mainRoot string, from, to sideBlob) (added, removed int, err error) {
	a, err := blobID(mainRoot, from.data, from.oid)
	if err != nil {
		return 0, 0, err
	}
	b, err := blobID(mainRoot, to.data, to.oid)
	if err != nil {
		return 0, 0, err
	}
	out, err := gitEnv(mainRoot, nil, nil, "diff", "--numstat", a, b)
	if err != nil {
		return 0, 0, err
	}
	f := strings.Fields(out)
	if len(f) < 2 {
		return 0, 0, nil
	}
	added, aerr := strconv.Atoi(f[0])
	removed, derr := strconv.Atoi(f[1])
	if aerr != nil || derr != nil {
		return 0, 0, fmt.Errorf("not a textual diff")
	}
	return added, removed, nil
}

// trunkSubject is why trunk changed this file: the newest subject in
// base..trunk touching it. Empty when trunk did not touch it.
func trunkSubject(mainRoot, base, trunk, path string) (string, error) {
	out, err := gitEnv(mainRoot, nil, nil, "--literal-pathspecs", "log", "-1", "--format=%s", base+".."+trunk, "--", path)
	if err != nil {
		return "", fmt.Errorf("trunk subject for %s: %w", path, err)
	}
	return out, nil
}

func oneLinePlan(s string) string { return strings.Join(strings.Fields(s), " ") }

func pluralPlan(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}
