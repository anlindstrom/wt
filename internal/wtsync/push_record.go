package wtsync

import (
	"cmp"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/anlindstrom/wt/internal/atomicfile"
	"github.com/anlindstrom/wt/internal/giturl"
)

// PushRecord is what a --stack run leaves for the push that comes later: the
// leases it took and the tips it left, for a line whose moved layers it did
// not push (--no-push, a no to the question, nobody to ask). It is kept per
// line, apart from the run's own StackRecord, which goes when the run ends.
// A run never reads it; only wt sync push <work> --stack does.
type PushRecord struct {
	Format Format `json:"format"`
	// Branch is the line's own branch, and Work its worktree's name.
	Branch string `json:"branch"`
	Work   string `json:"work"`
	// Path is where the line's branch is checked out.
	Path string `json:"path,omitempty"`
	// Epoch is the run's.
	Epoch   int64     `json:"epoch"`
	Written time.Time `json:"written"`
	// Head and Base are the line's tip before the run and where it leaves
	// trunk; Commits and Subject say what the line was. For the report only.
	Head    string `json:"head"`
	Base    string `json:"base"`
	Commits int    `json:"commits"`
	Subject string `json:"subject"`
	// Items are the branches to push, moved layers bottom first and the
	// line's own branch last.
	Items []PushRecordItem `json:"items"`
	// Left are the layers the run left out, named again by the push.
	Left []PushLeft `json:"left,omitempty"`
	// Layers is what the run did with every layer of the line, bottom first:
	// a push holds each layer no item sends to the tip the run left it at and
	// to its remote branch.
	Layers []PushLayer `json:"layers,omitempty"`
	// LayersRead says Layers is what the run read, which may be none.
	LayersRead bool `json:"layersRead,omitempty"`
	// OwedClearedBy are the epochs of the runs that wrote over what the line
	// owed while the record held this run (MarkOwedCleared): undoing one of
	// them takes this run out, as nothing says any more what it left undone.
	OwedClearedBy []int64 `json:"owedClearedBy,omitempty"`
	// Rev names this version of the record: every write of it gives it a new
	// one, so a settle made from an older read, which still has the newest
	// run's epoch and time, is told from the record it was made from.
	Rev string `json:"rev,omitempty"`
	// Unrecorded says no run wrote this: wt sync push --stack --unrecorded
	// did, from the remote-tracking refs, before it pushed. It has no epoch,
	// so no undo takes it for a run's.
	Unrecorded bool `json:"unrecorded,omitempty"`
	// Earlier are the runs before this one whose pushes are still owed,
	// oldest first: what the fields above say is the newest run's.
	Earlier []PushRun `json:"earlier,omitempty"`
}

// PushRun is one run's contribution to a line's record: the fields of a
// PushRecord that belong to a run.
type PushRun struct {
	Path    string           `json:"path,omitempty"`
	Epoch   int64            `json:"epoch"`
	Written time.Time        `json:"written"`
	Head    string           `json:"head"`
	Base    string           `json:"base"`
	Commits int              `json:"commits"`
	Subject string           `json:"subject"`
	Items   []PushRecordItem `json:"items"`
	Left    []PushLeft       `json:"left,omitempty"`
	Layers  []PushLayer      `json:"layers,omitempty"`
	// OwedClearedBy is as on PushRecord.
	OwedClearedBy []int64 `json:"owedClearedBy,omitempty"`
	// LayersRead and Unrecorded are as on PushRecord.
	LayersRead bool `json:"layersRead,omitempty"`
	Unrecorded bool `json:"unrecorded,omitempty"`
}

// Run is the record's own (newest) run as a PushRun.
func (r *PushRecord) Run() PushRun {
	return PushRun{Path: r.Path, OwedClearedBy: r.OwedClearedBy, Epoch: r.Epoch, Written: r.Written, Head: r.Head, Base: r.Base,
		Commits: r.Commits, Subject: r.Subject, Items: r.Items, Left: r.Left, Layers: r.Layers, LayersRead: r.LayersRead, Unrecorded: r.Unrecorded}
}

// Runs is every run the record holds, oldest first.
func (r *PushRecord) Runs() []PushRun {
	return append(slices.Clone(r.Earlier), r.Run())
}

// withRuns is a record for line branch and work holding runs, oldest first:
// the newest is the record's own fields. nil when runs is empty.
func withRuns(branch, work string, runs []PushRun) *PushRecord {
	if len(runs) == 0 {
		return nil
	}
	n := runs[len(runs)-1]
	return &PushRecord{Branch: branch, Work: work, Path: n.Path, OwedClearedBy: n.OwedClearedBy, Epoch: n.Epoch, Written: n.Written,
		Head: n.Head, Base: n.Base, Commits: n.Commits, Subject: n.Subject, Items: n.Items, Left: n.Left, Layers: n.Layers, LayersRead: n.LayersRead,
		Unrecorded: n.Unrecorded, Earlier: slices.Clone(runs[:len(runs)-1])}
}

// Without is the record with the entries for the branches in sent taken out
// of every run; nil when no run holds a push or a creation. A push of a branch
// supersedes what every run recorded for it, and nothing else removes an
// entry: undoing a newer run brings an older run's word back, so a creation a
// newer run decided against stays, out of every push.
func (r *PushRecord) Without(sent map[string]bool) *PushRecord {
	runs := r.Runs()
	awaited := map[string]bool{}
	for i := range runs {
		runs[i].Items = slices.DeleteFunc(slices.Clone(runs[i].Items), func(it PushRecordItem) bool { return sent[it.Branch] })
		runs[i].Left = slices.DeleteFunc(slices.Clone(runs[i].Left), func(l PushLeft) bool { return sent[l.Branch] })
	}
	var kept []PushRun
	for _, run := range runs {
		keep := len(run.Items) > 0
		for _, l := range run.Left {
			switch {
			case run.awaits(l):
				awaited[l.Branch], keep = true, true
			case run.moved(l.Branch) && awaited[l.Branch]:
				// It says an older run's layer is not to be created after all.
				keep = true
			}
		}
		if keep {
			kept = append(kept, run)
		}
	}
	return withRuns(r.Branch, r.Work, kept)
}

// WithItem is the record with it, a push resolved for a layer the run of epoch
// left out, added to that run: from then on the layer pushes there and over
// that lease, whatever is recorded since.
func (r *PushRecord) WithItem(epoch int64, it PushRecordItem) *PushRecord {
	runs := r.Runs()
	for i := range runs {
		if runs[i].Epoch != epoch {
			continue
		}
		order := func(branch string) int {
			return slices.IndexFunc(runs[i].Layers, func(l PushLayer) bool { return l.Branch == branch })
		}
		at := slices.IndexFunc(runs[i].Items, func(x PushRecordItem) bool { return x.Top || order(x.Branch) > order(it.Branch) })
		if at < 0 {
			at = len(runs[i].Items)
		}
		runs[i].Items = slices.Insert(slices.Clone(runs[i].Items), at, it)
	}
	return withRuns(r.Branch, r.Work, runs)
}

// WithMarkOwed is the record with the entries for the branches in owed marked
// as pushed, with only wt's note of the publication still to write.
func (r *PushRecord) WithMarkOwed(owed map[string]bool) *PushRecord {
	runs := r.Runs()
	for i := range runs {
		runs[i].Items = slices.Clone(runs[i].Items)
		for j, it := range runs[i].Items {
			runs[i].Items[j].MarkOwed = it.MarkOwed || owed[it.Branch]
		}
	}
	return withRuns(r.Branch, r.Work, runs)
}

// SentAll reports a run that has no push of its own left to make: what it
// holds are creations of layers it left out, and publications to note.
func (run PushRun) SentAll() bool {
	return !slices.ContainsFunc(run.Items, func(it PushRecordItem) bool {
		return !it.MarkOwed && !slices.ContainsFunc(run.Left, func(l PushLeft) bool { return l.Branch == it.Branch })
	})
}

// AwaitedLayer is a layer a run moved and left out with no remote branch to
// push over, and the run that did.
type AwaitedLayer struct {
	PushLeft
	From RunRef
}

// Awaiting is the layers a push may still create: each moved and left out,
// with no remote branch of its own, by the newest run that moved it, and with
// no push for it in any run. A layer whose remote branch was gone is not one.
func (r *PushRecord) Awaiting() []AwaitedLayer {
	if r == nil {
		return nil
	}
	decided := map[string]bool{}
	for _, b := range r.Branches() {
		decided[b] = true
	}
	var out []AwaitedLayer
	runs := r.Runs()
	for i := len(runs) - 1; i >= 0; i-- {
		for _, l := range runs[i].Left {
			if !runs[i].moved(l.Branch) || decided[l.Branch] {
				continue
			}
			decided[l.Branch] = true
			if runs[i].awaits(l) {
				out = append(out, AwaitedLayer{PushLeft: l, From: RunRef{Epoch: runs[i].Epoch, Time: runs[i].Written, Unrecorded: runs[i].Unrecorded}})
			}
		}
	}
	return out
}

// older reports a run a wt from before v0.21.0 wrote: it did not keep the
// line's layers, how a moved layer it left out stood against its remote, or the
// remote branch a lease was read from. The record's format does not tell: a wt
// up to v0.26.0 that added a run to such a record gave it the format of its own.
func (run PushRun) older() bool {
	return !run.LayersRead ||
		slices.ContainsFunc(run.Left, func(l PushLeft) bool { return l.Own == "" && run.moved(l.Branch) }) ||
		slices.ContainsFunc(run.Items, func(it PushRecordItem) bool { return it.Lease != "" && it.Seen == SeenBranch{} })
}

func (run PushRun) moved(branch string) bool {
	return slices.ContainsFunc(run.Layers, func(l PushLayer) bool { return l.Branch == branch && l.Result == MoveMoved })
}

// awaits is whether l is a moved layer that had no remote branch and has
// commits of its own.
func (run PushRun) awaits(l PushLeft) bool {
	i := slices.IndexFunc(run.Layers, func(x PushLayer) bool { return x.Branch == l.Branch })
	if i < 0 || run.Layers[i].Result != MoveMoved || l.Empty || i > 0 && run.Layers[i].Tip == run.Layers[i-1].Tip {
		return false
	}
	return l.Own == OwnNone
}

// Owed is every branch the record is kept for: those it holds a push for
// (Branches), then the layers it may still create (Awaiting).
func (r *PushRecord) Owed() []string {
	out := r.Branches()
	for _, a := range r.Awaiting() {
		out = append(out, a.Branch)
	}
	return out
}

// Branches are the branches the record's runs hold entries for, once each:
// layers in the order they were first moved, the line's own branch last, as
// Merged orders them.
func (r *PushRecord) Branches() []string {
	var out []string
	top := map[string]bool{}
	for _, run := range r.Runs() {
		for _, it := range run.Items {
			if !slices.Contains(out, it.Branch) {
				out = append(out, it.Branch)
			}
			top[it.Branch] = top[it.Branch] || it.Top
		}
	}
	slices.SortStableFunc(out, func(a, b string) int {
		switch {
		case top[a] == top[b]:
			return 0
		case top[a]:
			return 1
		}
		return -1
	})
	return out
}

// LeftOut is what the runs left out of the push, newest run first by
// branch: a branch a run moved is not left out, whatever another run said,
// and an older run's word is past once a newer run moved the branch or found
// it unchanged.
func (r *PushRecord) LeftOut() []PushLeft {
	moved := r.Branches()
	var out []PushLeft
	// decided is a branch a newer run moved or found unchanged: what an
	// older run left out of it is past.
	decided := map[string]bool{}
	runs := r.Runs()
	for i := len(runs) - 1; i >= 0; i-- {
		for _, l := range runs[i].Left {
			if slices.Contains(moved, l.Branch) || decided[l.Branch] || slices.ContainsFunc(out, func(o PushLeft) bool { return o.Branch == l.Branch }) {
				continue
			}
			out = append(out, l)
		}
		for _, l := range runs[i].Layers {
			if l.Result != MoveHeld {
				decided[l.Branch] = true
			}
		}
	}
	return out
}

// MergedItem is one branch of the push the record makes: its entry from the
// newest run that moved it, over the lease of the oldest where every run took
// the same one.
type MergedItem struct {
	PushRecordItem
	// LeaseFrom is the run the lease is from: the oldest that moved the
	// branch, or the newest when the leases differ. TipFrom is the run the tip
	// is from, the newest.
	LeaseFrom, TipFrom RunRef
	// LeasesDiffer says what each run's lease was, "" when they are one. The
	// item's lease is then the newest run's, which is good only while the
	// remote is at it: the older ones are stale after a push made since.
	LeasesDiffer string
}

// RunRef names a run of a record.
type RunRef struct {
	Epoch int64     `json:"epoch"`
	Time  time.Time `json:"time"`
	// Unrecorded is as on PushRun: the entry is no run's.
	Unrecorded bool `json:"unrecorded,omitempty"`
}

// Name is the run by its epoch, as a person reads it; an entry an
// --unrecorded push wrote of itself has none, and is named as that push.
func (r RunRef) Name() string {
	if r.Unrecorded {
		return "the --unrecorded push"
	}
	return fmt.Sprintf("run %d", r.Epoch)
}

// PushConflict is a branch the record cannot make one push of, and why.
type PushConflict struct {
	Branch string `json:"branch"`
	Why    string `json:"why"`
}

// Merged is the push the record's runs add up to, branches in the order they
// were first moved (the line's own last), and the branches that cannot be
// pushed. A branch moved by one run has that run's entry. One moved by
// several goes to the newest run's tip, and only while every run agrees on
// where it pushes: otherwise it is a PushConflict. Over the oldest run's lease
// when the runs took one lease; over the newest's when they did not (see
// MergedItem.LeasesDiffer).
func (r *PushRecord) Merged() ([]MergedItem, []PushConflict) {
	var order []string
	by := map[string][]MergedItem{}
	for _, run := range r.Runs() {
		ref := RunRef{Epoch: run.Epoch, Time: run.Written, Unrecorded: run.Unrecorded}
		for _, it := range run.Items {
			if _, ok := by[it.Branch]; !ok {
				order = append(order, it.Branch)
			}
			by[it.Branch] = append(by[it.Branch], MergedItem{PushRecordItem: it, LeaseFrom: ref, TipFrom: ref})
		}
	}
	var items []MergedItem
	var conflicts []PushConflict
	for _, b := range order {
		entries := by[b]
		if why := destinationsDiffer(entries); why != "" {
			conflicts = append(conflicts, PushConflict{Branch: b, Why: why})
			continue
		}
		oldest, merged := entries[0], entries[len(entries)-1]
		if slices.ContainsFunc(entries, func(e MergedItem) bool { return e.Lease != oldest.Lease }) {
			var leases []string
			for _, e := range entries {
				leases = append(leases, e.TipFrom.Name()+" over "+leaseText(e.Lease))
			}
			merged.LeasesDiffer = strings.Join(leases, ", ")
		} else {
			merged.LeaseFrom = oldest.LeaseFrom
		}
		items = append(items, merged)
	}
	// The line's own branch goes last, as in each run.
	slices.SortStableFunc(items, func(a, b MergedItem) int {
		switch {
		case a.Top == b.Top:
			return 0
		case a.Top:
			return 1
		}
		return -1
	})
	return items, conflicts
}

// destinationsDiffer is why the runs' entries for one branch name more than
// one place to push it, or "".
func destinationsDiffer(entries []MergedItem) string {
	first := entries[0]
	for _, e := range entries[1:] {
		switch {
		case e.Remote != first.Remote || e.RemoteBranch != first.RemoteBranch:
			return fmt.Sprintf("%s pushes it to %s/%s, %s to %s/%s", first.TipFrom.Name(), first.Remote, first.RemoteBranch, e.TipFrom.Name(), e.Remote, e.RemoteBranch)
		case e.Endpoint != first.Endpoint:
			was, is := giturl.Shown(first.Endpoint), giturl.Shown(e.Endpoint)
			if was == is {
				return fmt.Sprintf("%s pushed to %s with other credentials when %s took its lease than for %s", e.Remote, was, first.TipFrom.Name(), e.TipFrom.Name())
			}
			return fmt.Sprintf("%s pushed to %s when %s took its lease and to %s for %s", e.Remote, was, first.TipFrom.Name(), is, e.TipFrom.Name())
		}
	}
	return ""
}

func leaseText(l string) string {
	if l == "" {
		return "none"
	}
	if len(l) > 7 {
		l = l[:7]
	}
	return l
}

// PushRecordItem is one branch of a later push: where it pushes, the lease,
// and the tip the run left it at, which the push only goes on while it is at.
type PushRecordItem struct {
	BranchPush
	New string `json:"new"`
	Top bool   `json:"top,omitempty"`
	// MarkOwed says the push went through and wt could not note the
	// publication: it is noted later, and the branch is not pushed again.
	MarkOwed bool `json:"markOwed,omitempty"`
}

// PushLayer is what a run did with one layer: Result is the layer's move as
// the run ended it (MoveMoved, MoveUnchanged, MoveHeld), and Tip the commit
// it left the branch at: the new tip of a moved layer, the one it found for
// any other.
type PushLayer struct {
	Branch string `json:"branch"`
	Result string `json:"result"`
	Tip    string `json:"tip"`
}

// PushLeft is a layer the run left out of the push, and why.
type PushLeft struct {
	Branch string `json:"branch"`
	Tip    string `json:"tip"`
	Why    string `json:"why"`
	// Own is how the layer stood against its own remote when the run read it.
	Own OwnState `json:"own,omitempty"`
	// Empty says the run left the layer with no commits of its own.
	Empty bool `json:"empty,omitempty"`
}

// NoSafePush opens the reason of a moved layer a run left out.
const NoSafePush = "no safe push: "

// pushRecordPath is the file of the line branch's record: in the common git
// dir, beside the stack records, named by the branch (escaped, as a branch
// name may hold slashes).
func pushRecordPath(mainRoot, branch string) (string, error) {
	return recordPath(mainRoot, pushRecordDir, branch)
}

// lockPushRecords waits for the flock every write of a push record holds, on
// the records' directory, and returns the func that lets it go. A settle's
// check and its change are then one step against a run saving its record.
func lockPushRecords(mainRoot string) (func(), error) {
	path, err := pushRecordPath(mainRoot, "x")
	if err != nil {
		return nil, err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	f, err := os.Open(dir)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil { //nolint:gosec // an fd fits an int
		_ = f.Close()
		return nil, err
	}
	return func() {
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN) //nolint:gosec // as above
		_ = f.Close()
	}, nil
}

// pushRecordBeforeChange runs between ReplacePushRecord's check and its
// change; tests use it to put another write there.
var pushRecordBeforeChange = func() {}

// AddPushRun saves rec as the line's newest run, after the runs the line's
// record already holds, which it keeps, and returns the record as saved. A
// record of the same run (a resume) is replaced by it. The read and the write
// are one step under the records' flock.
func AddPushRun(mainRoot string, rec *PushRecord) (*PushRecord, error) {
	unlock, err := lockPushRecords(mainRoot)
	if err != nil {
		return nil, err
	}
	defer unlock()
	cur, ok, err := ReadPushRecord(mainRoot, rec.Branch)
	if err != nil {
		return nil, err
	}
	runs := []PushRun{}
	if ok {
		runs = slices.DeleteFunc(cur.Runs(), func(r PushRun) bool { return r.Epoch == rec.Epoch })
	}
	merged := withRuns(rec.Branch, rec.Work, append(runs, rec.Run()))
	return merged, writePushRecord(mainRoot, merged)
}

// WritePushRecord writes rec in full, atomically, replacing the line's.
func WritePushRecord(mainRoot string, rec *PushRecord) error {
	unlock, err := lockPushRecords(mainRoot)
	if err != nil {
		return err
	}
	defer unlock()
	return writePushRecord(mainRoot, rec)
}

func writePushRecord(mainRoot string, rec *PushRecord) error {
	path, err := pushRecordPath(mainRoot, rec.Branch)
	if err != nil {
		return err
	}
	var token [8]byte
	if _, err := rand.Read(token[:]); err != nil {
		return err
	}
	rec.Rev, rec.Format = hex.EncodeToString(token[:]), pushFormat
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	b, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return err
	}
	return atomicfile.WriteDurable(path, append(b, '\n'))
}

// ReadPushRecord reads the record of the line whose own branch is branch; ok
// is false when it has none.
func ReadPushRecord(mainRoot, branch string) (*PushRecord, bool, error) {
	path, err := pushRecordPath(mainRoot, branch)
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
	rec, err := decodePushRecord(path, b)
	if err != nil {
		return nil, false, err
	}
	return rec, true, nil
}

// decodePushRecord is every read of a push record: one a newer wt wrote, or that
// holds an older one's run, is refused, so no write of this build replaces it with
// its own shape. An older one's is returned beside its OlderError, to look at only.
func decodePushRecord(path string, b []byte) (*PushRecord, error) {
	var rec PushRecord
	if err := json.Unmarshal(b, &rec); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if err := refuseNewer(path, rec.Format, pushFormat); err != nil {
		return nil, err
	}
	if runs := rec.Runs(); slices.ContainsFunc(runs, PushRun.older) {
		work := cmp.Or(rec.Work, rec.Branch)
		way := StackPushCommand(work, "--forget") + " drops it, every run in it"
		if !slices.ContainsFunc(runs, func(r PushRun) bool { return !r.LayersRead }) {
			way = StackPushCommand(work) + " pushes it, or " + way
		}
		return &rec, &OlderError{File: path, Branch: rec.Branch, Way: way}
	}
	return &rec, nil
}

// refuseOlderPushOf refuses to undo the run of epoch, of the line work names, when
// a record that also holds an older wt's run has it: ForgetPushRecordOfRun could
// not take it out, and the push left there would no longer fit the line.
func refuseOlderPushOf(mainRoot string, epoch int64, work string) error {
	branches, err := recordNames(mainRoot, pushRecordDir)
	if err != nil {
		return err
	}
	for _, branch := range branches {
		path, err := pushRecordPath(mainRoot, branch)
		if err != nil {
			return err
		}
		b, err := os.ReadFile(path)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return err
		}
		var older *OlderError
		rec, err := decodePushRecord(path, b)
		if errors.As(err, &older) && slices.ContainsFunc(rec.Runs(), func(r PushRun) bool { return r.endsWith(epoch) }) {
			bringBack, possible, uerr := beforeOlderUndo(mainRoot, epoch)
			if uerr != nil || !possible {
				return errors.Join(err, uerr)
			}
			return &OlderError{File: path, Branch: rec.Branch, Way: undoWay(work, bringBack)}
		}
	}
	return nil
}

// endsWith is whether an undo of the run of epoch takes run out of its record.
func (run PushRun) endsWith(epoch int64) bool {
	return run.Epoch == epoch || slices.Contains(run.OwedClearedBy, epoch)
}

// ForgetPushRecord deletes the line's record, if it has one.
func ForgetPushRecord(mainRoot, branch string) error {
	unlock, err := lockPushRecords(mainRoot)
	if err != nil {
		return err
	}
	defer unlock()
	return forgetPushRecord(mainRoot, branch)
}

// ForgetPushRecordLocked deletes the line's record under the flock, reading it
// first, and returns what it dropped; nil when the line had none. A record
// that cannot be read or decoded is deleted all the same (it is what blocks
// the line's next record), and unreadable says why it could not be read.
func ForgetPushRecordLocked(mainRoot, branch string) (rec *PushRecord, unreadable, err error) {
	unlock, err := lockPushRecords(mainRoot)
	if err != nil {
		return nil, nil, err
	}
	defer unlock()
	rec, exists, unreadable, err := inspectPushRecord(mainRoot, branch)
	if err != nil || !exists {
		return nil, nil, err
	}
	return rec, unreadable, forgetPushRecord(mainRoot, branch)
}

// InspectPushRecord is what ForgetPushRecordLocked would drop, and changes
// nothing: the record, or why the line's record file cannot be read; both nil
// when the line has none.
func InspectPushRecord(mainRoot, branch string) (rec *PushRecord, unreadable, err error) {
	rec, _, unreadable, err = inspectPushRecord(mainRoot, branch)
	return rec, unreadable, err
}

func inspectPushRecord(mainRoot, branch string) (rec *PushRecord, exists bool, unreadable, err error) {
	path, err := pushRecordPath(mainRoot, branch)
	if err != nil {
		return nil, false, nil, err
	}
	b, rerr := os.ReadFile(path)
	if os.IsNotExist(rerr) {
		return nil, false, nil, nil
	}
	if rerr != nil {
		return nil, true, rerr, nil
	}
	r, derr := decodePushRecord(path, b)
	if derr != nil {
		return nil, true, derr, nil
	}
	return r, true, nil, nil
}

func forgetPushRecord(mainRoot, branch string) error {
	path, err := pushRecordPath(mainRoot, branch)
	if err != nil {
		return err
	}
	return atomicfile.Remove(path)
}

// MarkOwedCleared notes, before the run of epoch by writes over what branch
// owes, which is the owed record of the run of epoch owing, that it did: on
// every run branch's record holds, when owing is one of them. It does nothing
// where the line has no such record.
func MarkOwedCleared(mainRoot, branch string, owing, by int64) error {
	unlock, err := lockPushRecords(mainRoot)
	if err != nil {
		return err
	}
	defer unlock()
	rec, ok, err := ReadPushRecord(mainRoot, branch)
	if err != nil || !ok {
		return err
	}
	runs := rec.Runs()
	if !slices.ContainsFunc(runs, func(r PushRun) bool { return r.Epoch == owing && !slices.Contains(r.OwedClearedBy, by) }) {
		return nil
	}
	for i := range runs {
		runs[i].OwedClearedBy = append(slices.Clone(runs[i].OwedClearedBy), by)
	}
	return writePushRecord(mainRoot, withRuns(rec.Branch, rec.Work, runs))
}

// ForgetPushRecordOfRun takes the run of epoch out of the record it left,
// whatever line it names: undo puts the line back, and the tips that run's
// entries name are gone, and so is a run whose owed record it wrote over
// (OwedClearedBy). The other runs before it stay recorded;
// a record left with no run is deleted. A record of a later run is left.
func ForgetPushRecordOfRun(mainRoot string, epoch int64) error {
	unlock, err := lockPushRecords(mainRoot)
	if err != nil {
		return err
	}
	defer unlock()
	branches, err := recordNames(mainRoot, pushRecordDir)
	if err != nil {
		return err
	}
	for _, branch := range branches {
		f, err := pushRecordPath(mainRoot, branch)
		if err != nil {
			return err
		}
		b, err := os.ReadFile(f)
		if err != nil {
			return err
		}
		rec, derr := decodePushRecord(f, b)
		if derr != nil {
			continue
		}
		runs := rec.Runs()
		rest := slices.DeleteFunc(slices.Clone(runs), func(r PushRun) bool { return r.endsWith(epoch) })
		if len(rest) == len(runs) {
			continue
		}
		next := withRuns(rec.Branch, rec.Work, rest)
		if next == nil {
			if err := atomicfile.Remove(f); err != nil {
				return err
			}
			continue
		}
		if err := writePushRecord(mainRoot, next); err != nil {
			return err
		}
	}
	return nil
}

// ErrPushRecordReplaced says a record is no longer the one a push was made
// from or a run wrote: a later run replaced it, or a push took it.
var ErrPushRecordReplaced = errors.New("the line's push record is no longer the one pushed from; it is left as it is")

// PushRecordStands is nil while the line's record is still rec, read under
// the flock, and ErrPushRecordReplaced once it is not.
func PushRecordStands(mainRoot string, rec *PushRecord) error {
	unlock, err := lockPushRecords(mainRoot)
	if err != nil {
		return err
	}
	defer unlock()
	return stillRecorded(mainRoot, rec)
}

// stillRecorded is PushRecordStands for a caller that holds the flock: the
// same run, the same time and the same revision.
func stillRecorded(mainRoot string, rec *PushRecord) error {
	cur, ok, err := ReadPushRecord(mainRoot, rec.Branch)
	if err != nil {
		return err
	}
	if !ok || cur.Rev != rec.Rev || cur.Epoch != rec.Epoch || !cur.Written.Equal(rec.Written) {
		return ErrPushRecordReplaced
	}
	return nil
}

// ReplacePushRecord replaces from, the record a push was made from, with to
// (nil deletes it), and only while the line's record is still from: the same
// run, the same time and the same revision. Any other is left, and an error
// says so.
func ReplacePushRecord(mainRoot string, from, to *PushRecord) error {
	unlock, err := lockPushRecords(mainRoot)
	if err != nil {
		return err
	}
	defer unlock()
	if err := stillRecorded(mainRoot, from); err != nil {
		return err
	}
	pushRecordBeforeChange()
	if to == nil {
		return forgetPushRecord(mainRoot, from.Branch)
	}
	return writePushRecord(mainRoot, to)
}
