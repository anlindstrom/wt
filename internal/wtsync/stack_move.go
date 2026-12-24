package wtsync

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/anlindstrom/wt/internal/agents"
	"github.com/anlindstrom/wt/internal/atomicfile"
	"github.com/anlindstrom/wt/internal/git"
	"github.com/anlindstrom/wt/internal/repo"
)

// What holds a layer's worktree, as LayerHolder.State says it.
const (
	HolderNone     = "none"     // the branch is in no worktree
	HolderClean    = "clean"    // in a worktree nothing holds
	HolderDirty    = "dirty"    // tracked changes
	HolderRebasing = "rebasing" // a rebase in progress
	HolderBusy     = "busy"     // an agent session is busy in it
	HolderIdle     = "idle"     // an agent session is idle in it
	HolderProcess  = "process"  // a process is working in it
	HolderUnknown  = "unknown"  // where it stands could not be read
	// HolderBisecting is a branch a bisect in another worktree started from.
	HolderBisecting = "bisecting"
	// HolderLocked is a worktree another run's live lock holds.
	HolderLocked = "locked"
)

// LayerHolder is where a layer branch is checked out and what holds it.
type LayerHolder struct {
	Branch, Path string
	State        string
	Detail       string // who or what holds it, or why it could not be read
	// Proc and PID are the first process working in it, More how many more.
	Proc      string
	PID, More int
}

// HolderWhy is what holds h, said short and once: the program and pid of
// a process working in it, not its whole command line.
func HolderWhy(h LayerHolder) string {
	switch {
	case h.State == HolderProcess && h.Proc != "":
		why := fmt.Sprintf("a process in its worktree: %s (pid %d)", h.Proc, h.PID)
		if h.More > 0 {
			why += fmt.Sprintf(", +%d more", h.More)
		}
		return why
	case h.State == HolderDirty && h.Detail == "":
		return "dirty: tracked changes in its worktree"
	case h.Detail != "":
		return h.State + ": " + h.Detail
	}
	return h.State
}

// HolderFrees is what frees a branch h holds, so that a run carries it; ""
// when there is nothing to say.
func HolderFrees(h LayerHolder) string {
	switch h.State {
	case HolderProcess, HolderIdle:
		return "stop it, and a run carries it"
	case HolderDirty:
		return "commit or stash its changes, and a run carries it"
	case HolderBusy:
		return "once the session is done, a run carries it"
	case HolderRebasing:
		return "finish or abort the rebase, and a run carries it"
	case HolderBisecting:
		return "end the bisect, and a run carries it"
	}
	return ""
}

// Forcible is whether --force moves a layer held this way: an idle session
// or a process, never tracked changes, a rebase or a busy session.
func (h LayerHolder) Forcible() bool { return h.State == HolderIdle || h.State == HolderProcess }

// Holds is whether a move must leave the layer where it is, unless forced.
func (h LayerHolder) Holds() bool { return h.State != HolderNone && h.State != HolderClean }

// ReadHolder reads where branch is checked out among worktrees and what
// holds it: a rebase, tracked changes, another run's lock that is live at
// now, a busy session, a process working in it (scan; scanErr is why there is
// none), an idle session, in that order. What cannot be read holds it.
func ReadHolder(branch string, worktrees []repo.Worktree, listed []agents.Agent, scan *agents.ProcessScan, scanErr error, now time.Time) LayerHolder {
	h := LayerHolder{Branch: branch, State: HolderNone}
	use, ok := repo.Worktrees(worktrees).Users()[branch]
	if !ok {
		return h
	}
	h.Path = use.Path
	if held := heldBy(branch, worktrees, use); held != "" {
		h.State, h.Detail = held, "a "+use.By+" in "+use.Path+" holds it"
		return h
	}
	gitDir, err := GitDir(h.Path)
	if err != nil {
		h.State, h.Detail = HolderUnknown, err.Error()
		return h
	}
	h = holderAt(h, gitDir, listed, scan, scanErr)
	switch h.State {
	case HolderUnknown, HolderRebasing, HolderDirty:
		return h
	}
	var held *LockHeld
	switch err := Held(gitDir, now); {
	case errors.As(err, &held):
		return LayerHolder{Branch: h.Branch, Path: h.Path, State: HolderLocked, Detail: held.Error()}
	case err != nil:
		return LayerHolder{Branch: h.Branch, Path: h.Path, State: HolderUnknown, Detail: "its lock could not be read: " + err.Error()}
	}
	return h
}

// heldBy is the holder state of a branch an operation in another worktree
// holds without having it checked out: a bisect it started from, or a
// stopped rebase that will move it. "" when the branch is simply checked
// out in use.Path, mid-rebase there or not.
func heldBy(branch string, worktrees []repo.Worktree, use repo.BranchUse) string {
	for _, wt := range worktrees {
		if wt.Path == use.Path && wt.Branch == branch {
			return ""
		}
	}
	switch use.By {
	case "bisect":
		return HolderBisecting
	case "":
		return ""
	}
	return HolderRebasing
}

func holderAt(h LayerHolder, gitDir string, listed []agents.Agent, scan *agents.ProcessScan, scanErr error) LayerHolder {
	st := RecheckGit(h.Path, gitDir)
	sessions := agents.SessionsAt(listed, h.Path)
	switch {
	case st.Err != nil:
		h.State, h.Detail = HolderUnknown, st.Err.Error()
	case st.Rebasing:
		h.State = HolderRebasing
	case st.Dirty:
		h.State = HolderDirty
	case len(sessions.Busy()) > 0:
		h.State, h.Detail = HolderBusy, sessions.Busy().Label(agentLabel)
	case scanErr != nil:
		h.State, h.Detail = HolderUnknown, "the processes working in it could not be read: "+scanErr.Error()
	case len(scan.In(h.Path)) > 0:
		procs := scan.In(h.Path)
		h.State, h.Detail = HolderProcess, fmt.Sprintf("pid %d %s", procs[0].PID, procs[0].Short(40))
		h.Proc, h.PID, h.More = procs[0].Short(40), procs[0].PID, len(procs)-1
		if len(procs[0].Argv) > 0 {
			h.Proc = filepath.Base(procs[0].Argv[0])
		}
		if len(procs) > 1 {
			h.Detail += fmt.Sprintf(" +%d", len(procs)-1)
		}
	case len(sessions) > 0:
		h.State, h.Detail = HolderIdle, sessions.Label(agentLabel)
	default:
		h.State = HolderClean
	}
	return h
}

// The ways a layer move can end, as LayerMove.Result says it.
const (
	MovePlanned   = "planned"   // recorded, not moved yet
	MoveMoved     = "moved"     // the branch is at its new tip
	MoveHeld      = "held"      // left where it was; Held says why
	MoveUnchanged = "unchanged" // its new tip is its old one
	// MoveRecovery is a move that went part way and could not be put back:
	// Held says what to look at, and wt sync undo puts it back.
	MoveRecovery = "needsRecovery"
	// MoveMoving is a move under way: recorded before the ref moves, and
	// left so by an interrupt before the worktree followed it.
	MoveMoving = "moving"
)

// The ways a layer moves.
const (
	MoveByRef      = "ref"      // a branch in no worktree: update-ref with the old tip as guard
	MoveByWorktree = "worktree" // update-ref, then read-tree in the worktree that holds it
)

// LayerMove is one layer's move: where it was, where it goes, how, and what
// came of it.
type LayerMove struct {
	Branch, Old, New string
	How              string
	Path             string
	Result           string
	Held             string // why it was held
	Command          string // what moves it by hand, for a held layer
	Note             string // what else happened, for a moved layer
}

// StackRecord is what a run of a stack held on one line keeps on disk for
// its epoch, so that a resume or an undo knows the truth however the run
// ended: the line and its layers as read, the plan read from the rebase's
// list, and each layer move, recorded before it is made and again once it
// is.
type StackRecord struct {
	// Format is set by the run that creates the record, and kept by a resume.
	Format Format `json:"format"`
	Epoch  int64  `json:"epoch"`
	Work   string `json:"work"`
	Branch string `json:"branch"`
	Path   string `json:"path"`
	Onto   string `json:"onto"`
	// OntoRef is the ref --onto named, "" for a rebase onto trunk: what a
	// layer it already carries is said to be on.
	OntoRef string `json:"ontoRef,omitempty"`
	// Upstream is where the line's replayed commits start, above which git
	// keeps the picks the target carries and empties them: the layers are
	// then reconciled with what the rebase dropped (ReconcileDropped).
	Upstream   string `json:"upstream,omitempty"`
	Autosquash bool   `json:"autosquash"`
	// InPlace is a run onto the line's own base that is not a fold of its
	// fixups: wt sync steps.
	InPlace bool `json:"inPlace,omitempty"`
	// Edit is the commit a --stack --edit run stops at for a person: the
	// run is in place, onto the line's own base.
	Edit  *EditStop   `json:"edit,omitempty"`
	Force bool        `json:"force"`
	Line  Line        `json:"line"`
	Plans []LayerPlan `json:"plans"`
	// Replay is what the rebase planned for the line's commits, for the
	// report of what it emptied; nil until the rebase has planned it.
	Replay *ReplayPlan `json:"replay,omitempty"`
	// Sides is the branches that hang off the line, as read before the
	// rebase, and Forks what the rebase planned for the commits they fork
	// from (ForkPoints of Sides, in order). A side branch's move follows
	// the layers' in Moves.
	Sides []SideBranch `json:"sides,omitempty"`
	Forks []LayerPlan  `json:"forks,omitempty"`
	Moves []LayerMove  `json:"moves"`
	// Settled says the run is over with its layers, moved or held, and what comes
	// next is written down: the record is only still to be removed.
	Settled bool `json:"settled,omitempty"`
	// PartMoves is the move! commits the rebase folds, each with the part
	// it kept; none in a run with no move! commit.
	PartMoves []PartMove `json:"partMoves,omitempty"`
	// Reorders is the order! commits the run folds, applied to Line, which
	// stays as the run found it; none for any other run.
	Reorders []Reorder `json:"reorders,omitempty"`
	// Made is the commits the per-layer steps of a reorder run made: all
	// that may lie between the reordered commits.
	Made []string `json:"made,omitempty"`
	// FoldTargets is the commit each fixup of the fold names, read before the
	// run moved anything: a name a fixup gives by revision is not the same
	// commit once the rebase moves HEAD, or in another checkout. nil for a run
	// that folds none.
	FoldTargets FoldTargets `json:"foldTargets"`
	// Context is what the run found of its fixups' context, which a resume
	// goes on with. nil for a run that folds none and one whose analysis failed.
	Context *RunContext `json:"context,omitempty"`
	// Noted is the fixups the run could not say apply, which its end closes;
	// nil where there are none.
	Noted *NotedFixups `json:"noted,omitempty"`
	// PassedOver is the commits the run's checks passed over as unchanged, each
	// with what it counts as, kept past the rebase's end.
	PassedOver []string `json:"passedOver,omitempty"`
	// Layers is the layer state a resume's last layer end left, kept past the
	// rebase's end.
	Layers *LayerState `json:"layers,omitempty"`
	// Pushes is where each layer and the line's own branch push and the
	// commit each push is leased on, as read before anything moved.
	Pushes []BranchPush `json:"pushes,omitempty"`
}

func stackRecordPath(mainRoot string, epoch int64) (string, error) {
	return recordPath(mainRoot, stackRecordDir, strconv.FormatInt(epoch, 10))
}

// RunContext is a fold's context gaps, as its run read them.
type RunContext struct {
	Gaps      []ContextGap `json:"gaps"`
	Unchecked []string     `json:"unchecked"`
}

// WriteStackRecord writes rec in full, atomically.
func WriteStackRecord(mainRoot string, rec *StackRecord) error {
	path, err := stackRecordPath(mainRoot, rec.Epoch)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	b, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return err
	}
	return atomicfile.WriteDurable(path, append(b, '\n'))
}

// olderStack refuses the record rec at path of an older wt's run of epoch. It names
// undo only where that takes back this run: a line may have a later one.
func olderStack(mainRoot, path string, epoch int64, rec *StackRecord) error {
	all, err := ListSafety(mainRoot)
	if err != nil {
		return err
	}
	worktrees, err := (&repo.Repo{MainRoot: mainRoot}).Worktrees()
	if err != nil {
		return err
	}
	by, err := undoReaches(mainRoot, all, epoch, rec.Branch, worktrees)
	if err != nil {
		return err
	}
	if by == "" {
		return &OlderError{File: path, Unreached: "is left over, for no wt sync undo takes back its run"}
	}
	return &OlderError{File: path, Way: undoWay(by)}
}

// undoReaches is a checked-out branch by which undo takes back the run of epoch,
// line before any other; "" where there is none, or where undo refuses the run: a
// branch of it is gone or has a later one. all is newest first.
func undoReaches(mainRoot string, all []Safety, epoch int64, line string, worktrees repo.Worktrees) (string, error) {
	r := &repo.Repo{MainRoot: mainRoot}
	reached, later := "", map[string]bool{}
	for _, s := range all {
		if s.Epoch > epoch {
			later[s.Branch] = true
		}
		if s.Epoch != epoch {
			continue
		}
		if there, err := r.LookupBranch(s.Branch); err != nil || !there || later[s.Branch] {
			return "", err
		}
		if wt, ok := worktrees.ByBranch(s.Branch); ok && !wt.IsMain && (reached == "" || s.Branch == line) {
			reached = s.Branch
		}
	}
	return reached, nil
}

// ReadStackRecord reads the record of the run of epoch; ok is false when
// that run kept none.
func ReadStackRecord(mainRoot string, epoch int64) (*StackRecord, bool, error) {
	path, err := stackRecordPath(mainRoot, epoch)
	if err != nil {
		return nil, false, err
	}
	b, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	var rec StackRecord
	if err := json.Unmarshal(b, &rec); err != nil {
		return nil, false, fmt.Errorf("%s: %w", path, err)
	}
	if rec.Format == 0 {
		return nil, false, olderStack(mainRoot, path, epoch, &rec)
	}
	if err := refuseNewer(path, rec.Format, StackFormat); err != nil {
		return nil, false, err
	}
	return &rec, true, nil
}

// MarkStackSettled writes StackRecord.Settled in the record of the run of epoch.
func MarkStackSettled(mainRoot string, epoch int64) error {
	rec, ok, err := ReadStackRecord(mainRoot, epoch)
	if err != nil || !ok {
		return err
	}
	rec.Settled = true
	return WriteStackRecord(mainRoot, rec)
}

// ForgetStack deletes what a run of a stack left for its epoch: the
// markers it planned, each only while at the commit it is read at, and its
// record. A run that kept no record leaves nothing to forget.
func ForgetStack(mainRoot string, epoch int64) error {
	rec, ok, err := ReadStackRecord(mainRoot, epoch)
	if err != nil || !ok {
		return err
	}
	// A record with no plan still had a marker per layer in its list, which
	// git writes when the rebase finishes, by hand or not.
	plans := rec.Plans
	if len(plans) == 0 {
		for n := range rec.Line.Layers {
			plans = append(plans, LayerPlan{Branch: rec.Line.Layers[n].Branch, Ref: StackMapRef(epoch, n+1)})
		}
	}
	forks := rec.Forks
	if len(forks) == 0 {
		for n := range ForkPoints(rec.Sides) {
			forks = append(forks, LayerPlan{Ref: ForkMapRef(epoch, n+1)})
		}
	}
	if err := DropStackMap(mainRoot, append(plans, forks...)); err != nil {
		return err
	}
	path, err := stackRecordPath(mainRoot, epoch)
	if err != nil {
		return err
	}
	return atomicfile.Remove(path)
}

// MoveOptions is what MoveLayers needs besides the tips.
type MoveOptions struct {
	Listed  []agents.Agent
	Scan    *agents.ProcessScan
	ScanErr error
	Force   bool
	Now     time.Time
	Hooks   Hooks
}

// Hooks is a test's way into the layer moves, handed down whole from the
// command that started them. Every field is nil in a real run.
type Hooks struct {
	// AfterMove runs after each layer move is recorded, for a test to stop
	// the moves there as an interrupt would; an error stops them.
	AfterMove func(LayerMove) error
	// Between runs at each stage of one move, for a test to stand another
	// git operation there; an error stops the moves on the spot, as an
	// interrupt would, with nothing recorded after it.
	Between func(stage string, m LayerMove) error
}

// The stages of one move Between is called at.
const (
	// StageBeforeMove is after every check under the lock, before the ref
	// is moved.
	StageBeforeMove = "beforeMove"
	// StageAfterRef is after the branch's ref has moved, before anything
	// else of the move.
	StageAfterRef = "afterRef"
	// StageAfterFiles is after a worktree's files have followed the ref,
	// before the move is recorded as made.
	StageAfterFiles = "afterFiles"
)

// MoveLayers moves every layer of rec to its checked new tip, bottom first,
// and records each move in rec before it is made and once it is. A moved
// layer gets the run's safety and result refs under rec's epoch, written
// before the move, so wt sync undo puts it back with the line; a held layer
// gets none and is no member of that undo. A layer in no worktree moves with
// update-ref, guarded by its old tip, unless it was checked out meanwhile.
// A layer in a worktree moves under that worktree's lock, with the same
// guarded update-ref and its files following with read-tree -m -u, only while the worktree is on the branch at its old tip, clean, not
// mid-rebase, and held by no session or process (an idle session or a
// process are passed with Force). Anything else holds it, with the command
// that moves it by hand. An error is the record that could not be written,
// or the moves stopped by Hooks.AfterMove; rec says what moved.
func MoveLayers(mainRoot string, rec *StackRecord, tips []LayerTip, opts MoveOptions) error {
	prior := rec.Moves
	if err := IncompleteMove(rec); err != nil {
		return err
	}
	rec.Moves = nil
	for _, t := range tips {
		m := LayerMove{Branch: t.Branch, Old: t.Old, New: t.New, Result: MovePlanned}
		if t.New == t.Old {
			m.Result = MoveUnchanged
		}
		if done, ok := movedBefore(mainRoot, prior, t); ok {
			m = done
		}
		rec.Moves = append(rec.Moves, m)
	}
	if err := WriteStackRecord(mainRoot, rec); err != nil {
		return err
	}
	for i := range rec.Moves {
		m := &rec.Moves[i]
		if m.Result != MovePlanned {
			continue
		}
		save := func() error { return WriteStackRecord(mainRoot, rec) }
		merr := moveLayer(mainRoot, rec.Epoch, m, opts, save)
		var stop stopped
		if errors.As(merr, &stop) {
			// As an interrupt would leave it: nothing more is recorded.
			return stop.error
		}
		if err := save(); err != nil {
			return err
		}
		if merr != nil {
			return merr
		}
		if opts.Hooks.AfterMove != nil {
			if err := opts.Hooks.AfterMove(*m); err != nil {
				return err
			}
		}
	}
	return nil
}

// IncompleteMove is why rec's layers may not be moved again or the record
// forgotten: an earlier pass of the run left a move cut short (moving) or
// needing recovery, whose entry is what undo needs to put the layer back.
// nil when there is none.
func IncompleteMove(rec *StackRecord) error {
	for _, m := range rec.Moves {
		if m.Result == MoveMoving || m.Result == MoveRecovery {
			return fmt.Errorf("layer %s has a move that was cut short and is not finished (its branch may stand at the new tip over its old files); nothing is moved again: wt sync undo %s puts back the line and every layer moved", m.Branch, rec.Work)
		}
	}
	return nil
}

// movedBefore is the move an earlier pass of the same run recorded as made
// for the layer of t, when it still holds: the same old and new tips, and the
// branch standing at the new tip. Such a layer stays moved, with its pins; a
// layer whose branch is anywhere else is moved or held as the rest are.
func movedBefore(mainRoot string, prior []LayerMove, t LayerTip) (LayerMove, bool) {
	i := slices.IndexFunc(prior, func(m LayerMove) bool {
		return m.Branch == t.Branch && m.Result == MoveMoved && m.Old == t.Old && m.New == t.New
	})
	if i < 0 {
		return LayerMove{}, false
	}
	tip, err := git.Tip(mainRoot, "refs/heads/"+t.Branch)
	if err != nil || tip != t.New {
		return LayerMove{}, false
	}
	return prior[i], true
}

// stopped is a test's Between stopping the moves where it stands.
type stopped struct{ error }

// recovery is a move that went part way and could not be put back: the
// layer is MoveRecovery, its pins stay, and the moves stop there.
func recovery(m *LayerMove, why string) error {
	m.Result, m.Held = MoveRecovery, why
	return fmt.Errorf("layer %s needs recovery: %s", m.Branch, why)
}

// moveLayer makes one move and fills in what came of it. save writes the
// record, for the moves recorded as under way before they start. An error
// is a move that needs recovery, or a test's stop.
func moveLayer(mainRoot string, epoch int64, m *LayerMove, opts MoveOptions, save func() error) error {
	worktrees, err := (&repo.Repo{MainRoot: mainRoot}).Worktrees()
	if err != nil {
		hold(m, "the worktrees could not be listed: "+err.Error())
		return nil
	}
	use, inUse := worktrees.Users()[m.Branch]
	if !inUse {
		m.How = MoveByRef
		return moveRef(mainRoot, epoch, m, opts, save)
	}
	if heldBy(m.Branch, worktrees, use) != "" {
		hold(m, "a "+use.By+" in "+use.Path+" holds it")
		return nil
	}
	m.How, m.Path = MoveByWorktree, use.Path
	gitDir, err := GitDir(m.Path)
	if err != nil {
		hold(m, err.Error())
		return nil
	}
	lock, err := Acquire(gitDir, opts.Now)
	if err != nil {
		hold(m, "locked: "+err.Error())
		return nil
	}
	defer func() { _ = lock.Release() }()
	// Read again under the lock: what the look saw may not hold any more.
	if _, on := repo.OnBranch(m.Path, m.Branch); !on {
		hold(m, "the worktree is no longer on "+m.Branch)
		return nil
	}
	if tip, err := git.Tip(mainRoot, "refs/heads/"+m.Branch); err != nil {
		hold(m, "its tip could not be read: "+err.Error())
		return nil
	} else if tip != m.Old {
		hold(m, fmt.Sprintf("it moved during the run, to %s (%s commits beyond its old tip)", git.ShortID(tip, 7), aheadCount(mainRoot, m.Old, tip)))
		return nil
	}
	h := holderAt(LayerHolder{Branch: m.Branch, Path: m.Path}, gitDir, opts.Listed, opts.Scan, opts.ScanErr)
	if h.Holds() && (!opts.Force || !h.Forcible()) {
		why := HolderWhy(h)
		if h.Forcible() {
			why += " (--force moves it)"
		}
		hold(m, why)
		return nil
	}
	if err := opts.between(StageBeforeMove, *m); err != nil {
		return stopped{err}
	}
	if err := WriteRun(mainRoot, epoch, []Pin{{Branch: m.Branch, Safety: m.Old, Result: m.New}}); err != nil {
		hold(m, err.Error())
		return nil
	}
	// Recorded as under way before the ref moves: an interrupt between the
	// ref and the files leaves HEAD at the new tip over the old index, and
	// undo reads this to put the ref back rather than refuse the worktree.
	if !markMoving(mainRoot, epoch, m, save) {
		return nil
	}
	// The ref moves only from the old tip, in one step: a commit made in
	// the worktree since the check above makes update-ref refuse, and
	// nothing is rewound. The worktree, clean and on the branch, then
	// follows from the old tree to the new one.
	if _, err := gitEnv(mainRoot, nil, nil, "update-ref", "-m", "wt sync rebase --stack", "refs/heads/"+m.Branch, m.New, m.Old); err != nil {
		holdUnpinned(mainRoot, epoch, m, "it moved during the run: update-ref refused to move it from its old tip")
		return nil
	}
	if err := opts.between(StageAfterRef, *m); err != nil {
		return stopped{err}
	}
	if _, err := gitEnv(m.Path, rebaseEnv, nil, "read-tree", "-m", "-u", m.Old, m.New); err != nil {
		why := "its worktree could not follow the branch: " + strings.TrimSpace(err.Error())
		if _, perr := gitEnv(mainRoot, nil, nil, "update-ref", "refs/heads/"+m.Branch, m.Old, m.New); perr != nil {
			return recovery(m, why+"; the branch is at its new tip over the old files and could not be put back ("+strings.TrimSpace(perr.Error())+"): look at "+m.Path)
		}
		holdUnpinned(mainRoot, epoch, m, why)
		return nil
	}
	if err := opts.between(StageAfterFiles, *m); err != nil {
		return stopped{err}
	}
	m.Result = MoveMoved
	return nil
}

// moveRef moves a branch in no worktree, guarded by its old tip. A branch
// that a worktree checked out, or an operation took, while it moved is
// judged by what that worktree holds: a checkout of the new tip keeps it
// there; one of the old tip, or a bisect or rebase, has it put back,
// guarded by its new tip, and held; anything else is left as it is for a
// person, pinned, and needs recovery.
func moveRef(mainRoot string, epoch int64, m *LayerMove, opts MoveOptions, save func() error) error {
	if err := opts.between(StageBeforeMove, *m); err != nil {
		return stopped{err}
	}
	if err := WriteRun(mainRoot, epoch, []Pin{{Branch: m.Branch, Safety: m.Old, Result: m.New}}); err != nil {
		hold(m, err.Error())
		return nil
	}
	// Recorded as under way before the ref moves, as a worktree move is: an
	// interrupt after it leaves a move a retry refuses to make again.
	if !markMoving(mainRoot, epoch, m, save) {
		return nil
	}
	if _, err := gitEnv(mainRoot, nil, nil, "update-ref", "-m", "wt sync rebase --stack", "refs/heads/"+m.Branch, m.New, m.Old); err != nil {
		holdUnpinned(mainRoot, epoch, m, "update-ref refused: "+strings.TrimSpace(err.Error()))
		return nil
	}
	if err := opts.between(StageAfterRef, *m); err != nil {
		return stopped{err}
	}
	worktrees, err := (&repo.Repo{MainRoot: mainRoot}).Worktrees()
	use, inUse := worktrees.Users()[m.Branch]
	var why string
	switch {
	case err != nil:
		why = "the worktrees could not be listed again after its move: " + err.Error()
	case !inUse:
		m.Result = MoveMoved
		return nil
	case use.By != "":
		why = "a " + use.By + " in " + use.Path + " took it during its move"
	default:
		switch indexAt(use.Path, m.New, m.Old) {
		case m.New:
			m.Result = MoveMoved
			m.Note = "it was checked out in " + use.Path + " during its move, at its new tip"
			return nil
		case m.Old:
			why = "it was checked out in " + use.Path + " during its move"
		default:
			return recovery(m, "it was checked out in "+use.Path+" during its move, with an index that is neither its old nor its new tip: look at "+use.Path+"; the branch is at its new tip, and wt sync undo puts it back")
		}
	}
	if _, err := gitEnv(mainRoot, nil, nil, "update-ref", "refs/heads/"+m.Branch, m.Old, m.New); err != nil {
		return recovery(m, why+", and it could not be put back ("+strings.TrimSpace(err.Error())+"); wt sync undo puts it back")
	}
	m.How = MoveByRef
	holdUnpinned(mainRoot, epoch, m, why)
	return nil
}

// markMoving records m as under way before its ref moves. A record that
// cannot be written holds the layer, its pins dropped, and says so: false,
// and nothing is moved.
func markMoving(mainRoot string, epoch int64, m *LayerMove, save func() error) bool {
	m.Result = MoveMoving
	if err := save(); err != nil {
		holdUnpinned(mainRoot, epoch, m, "the record could not be written: "+err.Error())
		return false
	}
	return true
}

// indexAt is which of the commits the index of the worktree at path holds
// the tree of, "" for none.
func indexAt(path string, commits ...string) string {
	for _, c := range commits {
		if _, code, err := gitEnvAllow(path, nil, nil, 1, "diff-index", "--cached", "--quiet", c, "--"); err == nil && code == 0 {
			return c
		}
	}
	return ""
}

func (o MoveOptions) between(stage string, m LayerMove) error {
	if o.Hooks.Between != nil {
		return o.Hooks.Between(stage, m)
	}
	return nil
}

// holdUnpinned holds m, whose branch never moved or was put back, and drops
// the refs its move wrote. Pins that cannot be dropped are named in why it is
// held: with them, wt sync undo takes the layer for one the run moved.
func holdUnpinned(mainRoot string, epoch int64, m *LayerMove, why string) {
	s := Safety{Branch: m.Branch, Epoch: epoch, Ref: SafetyRef(m.Branch, epoch), Tip: m.Old}
	if err := DeleteSafety(mainRoot, s); err != nil {
		why += fmt.Sprintf("; its pins were not removed (%s): delete %s and %s, or wt sync undo takes this layer for one the run moved",
			strings.TrimSpace(err.Error()), s.Ref, resultRef(m.Branch, epoch))
	}
	hold(m, why)
}

func hold(m *LayerMove, why string) {
	m.Result, m.Held = MoveHeld, why
	if m.How == MoveByWorktree {
		m.Command = fmt.Sprintf("git -C %s reset --keep %s", shellQuote(m.Path), m.New)
		return
	}
	m.Command = fmt.Sprintf("git update-ref refs/heads/%s %s %s", m.Branch, m.New, m.Old)
}
