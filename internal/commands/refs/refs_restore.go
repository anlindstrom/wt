package refs

import (
	"errors"
	"fmt"
	"io"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/anlindstrom/wt/internal/commands/kit"
	"github.com/anlindstrom/wt/internal/git"
	"github.com/anlindstrom/wt/internal/jsonout"
	"github.com/anlindstrom/wt/internal/refpins"
	"github.com/anlindstrom/wt/internal/repo"
	"github.com/anlindstrom/wt/schema"
)

// What a restore does with one pin, decided from what is at its name now.
const (
	// RestoreCreate: the name is free; the ref is made at the pinned object.
	RestoreCreate = "create"
	// RestoreNone: the ref is there at the pinned object already; it is not
	// made, and the pin goes.
	RestoreNone = "none"
	// RestoreOccupied: the name holds another object here.
	RestoreOccupied = "occupied"
	// RestoreRemoteOccupied: origin has something at the name.
	RestoreRemoteOccupied = "remoteOccupied"
	// RestoreBroken: the ref at the name here is broken, so nothing can be
	// made there.
	RestoreBroken = "broken"
	// RestorePinGone: the pin is not there any more.
	RestorePinGone = "pinGone"
	// RestoreEndpointChanged: a remote ref, and origin now resolves to other
	// URLs than the ones the run deleted it from.
	RestoreEndpointChanged = "endpointChanged"
	// RestoreEndpointUnknown: a remote ref, and the run has no meta saying
	// which origin it deleted it from.
	RestoreEndpointUnknown = "endpointUnknown"
)

// What a restore does with the config section pinned with a branch.
const (
	// ConfigNone: none was pinned.
	ConfigNone = "none"
	// ConfigRestored: all of it is back.
	ConfigRestored = "restored"
	// ConfigKept: config set for the branch since the sweep is kept, so not
	// all of the pinned section goes back.
	ConfigKept = "kept"
)

// configStays ends the line of a ConfigKept row, in the plan and in the run.
const configStays = "; config set since the sweep stays"

// RefRestored is a row of a restore that ran whose ref is back and whose pin
// is gone.
const RefRestored = "restored"

// restoreRow is one pin of the run and what a restore makes of it.
type restoreRow struct {
	refpins.SweptRef
	Action   string
	Selected bool
	// Config is what becomes of the config pinned with it, "" for a row
	// that cannot go back.
	Config string
}

// RestoreRefsPlan is what wt refs restore <runId> would put back.
type RestoreRefsPlan struct {
	Repo, RunID string
	Rows        []restoreRow
	// endpoint is origin as resolved now, when the run has remote pins and
	// origin resolves to one clean URL; every remote call goes to it.
	endpoint *refpins.Endpoint
}

// RestoreRefsOptions carries what wt refs restore was asked.
type RestoreRefsOptions struct {
	Only    []string
	DryRun  bool
	Yes     bool
	Confirm kit.Confirm[RestoreRefsPlan]
	Expect  string
	Journal *RestoreRefsJournal
}

// ErrNoRun is a run id no pins are under.
func ErrNoRun(runID string) error {
	return fmt.Errorf("no swept run %s here: wt refs swept lists the runs", runID)
}

// PlanRefsRestore reads the run's pins and, for each, what is at its name
// now: here, and on origin for the remote ones, asked once.
func PlanRefsRestore(ctx *kit.Context, runID string) (RestoreRefsPlan, error) {
	p := RestoreRefsPlan{Repo: ctx.Repo.MainRoot, RunID: runID}
	if !refpins.RunIDPattern.MatchString(runID) {
		return p, fmt.Errorf("%q is not a run id; they look like 20260930T091500Z-3f2a", runID)
	}
	runs, err := refpins.ReadSwept(p.Repo)
	if err != nil {
		return p, err
	}
	i := slices.IndexFunc(runs, func(r refpins.SweptRun) bool { return r.RunID == runID })
	if i < 0 {
		return p, ErrNoRun(runID)
	}
	run := runs[i]
	var onOrigin map[string]git.RemoteRef
	var today *refpins.Endpoint
	var todayErr error
	resolved := false
	for _, s := range run.Refs {
		row := restoreRow{SweptRef: s}
		if refpins.RemoteKind(s.Kind) && !resolved {
			today, todayErr = refpins.ResolveEndpoint(p.Repo)
			resolved = true
			if todayErr == nil {
				p.endpoint = today
			}
		}
		switch {
		case !refpins.RemoteKind(s.Kind):
		case run.Meta == nil || run.Meta.Endpoint == nil:
			row.Action = RestoreEndpointUnknown
		case todayErr != nil || today.Digest != run.Meta.Endpoint.Digest:
			row.Action = RestoreEndpointChanged
		}
		if row.Action != "" {
			p.Rows = append(p.Rows, row)
			continue
		}
		if refpins.RemoteKind(s.Kind) {
			if onOrigin == nil {
				if onOrigin, err = refpins.ReadRemoteRefs(p.Repo, today.Raw, kit.NetworkTimeout); err != nil {
					return p, err
				}
			}
			switch now, ok := onOrigin[s.Ref()]; {
			case !ok:
				row.Action = RestoreCreate
			case now.ID == s.Object:
				row.Action = RestoreNone
			default:
				row.Action = RestoreRemoteOccupied
			}
		} else {
			switch now, ok, err := git.Resolve(p.Repo, s.Ref()); {
			case errors.Is(err, git.ErrBrokenRef):
				row.Action = RestoreBroken
			case err != nil:
				return p, err
			case !ok:
				row.Action = RestoreCreate
			case now == s.Object:
				row.Action = RestoreNone
			default:
				row.Action = RestoreOccupied
			}
		}
		if row.Selected = row.restorable(); row.Selected {
			if row.Config, err = planConfig(ctx.Repo, s, row.Action == RestoreCreate || s.Restoring); err != nil {
				return p, err
			}
		}
		p.Rows = append(p.Rows, row)
	}
	return p, nil
}

// planConfig is what restoreBranch will do with the config pinned with s;
// made says the restore makes the branch, or an earlier one did.
func planConfig(rp *repo.Repo, s refpins.SweptRef, made bool) (string, error) {
	if s.ConfigOID == "" {
		return ConfigNone, nil
	}
	recorded, err := s.PinnedConfig(rp.MainRoot)
	if err != nil {
		return "", err
	}
	_, setSince, err := rp.PlanBranchConfig(s.Name, recorded, made)
	return configOutcome(setSince), err
}

func configOutcome(setSince bool) string {
	if setSince {
		return ConfigKept
	}
	return ConfigRestored
}

func (r restoreRow) restorable() bool { return r.Action == RestoreCreate || r.Action == RestoreNone }

func (r restoreRow) remoteRestorable() bool { return refpins.RemoteKind(r.Kind) && r.restorable() }

// applyOnly replaces the default selection. An id the run does not have,
// or one whose name is taken, refuses the lot.
func (p *RestoreRefsPlan) applyOnly(only []string) error {
	if only == nil {
		return nil
	}
	want := map[string]bool{}
	for _, id := range only {
		want[id] = true
	}
	var unknown, taken []string
	for id := range want {
		i := slices.IndexFunc(p.Rows, func(r restoreRow) bool { return r.ID() == id })
		switch {
		case i < 0:
			unknown = append(unknown, id)
		case !p.Rows[i].restorable():
			taken = append(taken, id+" ("+p.Rows[i].Action+")")
		}
	}
	sort.Strings(unknown)
	sort.Strings(taken)
	switch {
	case len(unknown) > 0:
		return fmt.Errorf("nothing was restored: --only names what run %s does not have: %s",
			p.RunID, strings.Join(unknown, ", "))
	case len(taken) > 0:
		return fmt.Errorf("nothing was restored: --only names what cannot go back: %s", strings.Join(taken, ", "))
	}
	for i := range p.Rows {
		p.Rows[i].Selected = want[p.Rows[i].ID()]
	}
	return nil
}

// restoreToken names a restore plan: the repository, the run, origin as
// resolved now when a remote ref can go back to it, and every pin with its
// object, its config and what would be done with both. Nil when nothing can
// go back.
func restoreToken(p RestoreRefsPlan) *string { return restoreTokenOf(p).Strp() }

func restoreTokenOf(p RestoreRefsPlan) *jsonout.Token {
	if !slices.ContainsFunc(p.Rows, restoreRow.restorable) {
		return nil
	}
	t := jsonout.NewToken("rr1-", "wt-refs-restore").Str("Repo", p.Repo).Str("RunID", p.RunID)
	if p.endpoint != nil && slices.ContainsFunc(p.Rows, restoreRow.remoteRestorable) {
		t.Str("endpoint", p.endpoint.Digest)
	}
	for _, r := range p.Rows {
		t.Str("Rows.Kind", r.Kind).Str("Rows.Name", r.Name).Str("Rows.Pin", r.Pin).Str("Rows.Object", r.Object).
			Str("Rows.Action", r.Action).Str("Rows.ConfigOID", r.ConfigOID).
			Bool("Rows.Restoring", r.Restoring).Str("Rows.Config", r.Config)
	}
	return t
}

var errRestorePlanChanged = errors.New("the restore plan changed since it was read (a pin went, a name was " +
	"taken or freed, or a branch's config was set); nothing was restored: read the plan again")

// RestoreRefs puts back what a ref sweep moved: each ref is made again at
// its pinned object, only where its name is free, with a branch's config, and
// then the pin goes.
func RestoreRefs(ctx *kit.Context, runID string, opts RestoreRefsOptions, w io.Writer) (err error) {
	j := opts.Journal
	if j != nil {
		defer kit.SetInterruptJournal(j)()
		defer kit.WatchSignals(w, nil)()
		defer func() {
			j.Fail(err)
			err = j.Ended(err)
		}()
	}
	plan, err := PlanRefsRestore(ctx, runID)
	j.planned(plan, nil)
	if err != nil {
		return err
	}
	token := restoreToken(plan)
	j.planned(plan, token)
	if opts.Expect != "" && jsonout.Deref(token) != opts.Expect {
		return errRestorePlanChanged
	}
	if err := plan.applyOnly(opts.Only); err != nil {
		return err
	}
	j.planned(plan, token)
	plan.Render(w)
	n := 0
	for _, r := range plan.Rows {
		if r.Selected {
			n++
		}
	}
	switch {
	case n == 0:
		fmt.Fprintln(w, "Nothing to restore.")
		return nil
	case opts.DryRun:
		fmt.Fprintln(w, "Nothing was restored: --dry-run.")
		return nil
	case opts.Yes:
	case opts.Confirm != nil:
		if !opts.Confirm(plan) {
			fmt.Fprintln(w, "Nothing was restored.")
			return nil
		}
		fresh, err := PlanRefsRestore(ctx, runID)
		if err != nil {
			return err
		}
		if jsonout.Deref(restoreToken(fresh)) != jsonout.Deref(token) {
			return errRestorePlanChanged
		}
	default:
		fmt.Fprintf(w, "Nothing was restored: there is no terminal to ask. Pass --yes to restore %s.\n", kit.Count(n, "ref"))
		return nil
	}
	// Origin is read again right before anything goes to it.
	if plan.endpoint != nil {
		now, err := refpins.ResolveEndpoint(ctx.Repo.MainRoot)
		if err != nil || now.Digest != plan.endpoint.Digest {
			return errors.New("nothing was restored: origin's URL changed since the plan was made; read the plan again")
		}
	}
	j.begin(plan.url())
	root := ctx.Repo.MainRoot
	failed := 0
	for _, r := range plan.Rows {
		if !r.Selected {
			continue
		}
		j.start(r.ID())
		st := RestoreRef(ctx.Repo, plan.url(), r)
		j.settle(r.ID(), st)
		switch {
		case st.Kept != "":
			fmt.Fprintf(w, "- kept %s: %s\n", r.ID(), st.Kept)
			failed++
		case st.err != nil || !st.restored || !st.PinDeleted:
			why := "not finished"
			if st.err != nil {
				why = kit.OneLine(st.err.Error())
			}
			fmt.Fprintf(w, "! %s: %s\n", r.ID(), why)
			failed++
		default:
			stays := ""
			if st.config == ConfigKept {
				stays = configStays
			}
			fmt.Fprintf(w, "✓ restored %s%s\n", r.ID(), stays)
		}
	}
	refpins.DropEmptyRun(root, runID, w)
	if failed > 0 {
		return fmt.Errorf("%d of %s kept or not finished", failed, kit.Count(n, "ref"))
	}
	return nil
}

// RestoreState is what one row came to, read back.
type RestoreState struct {
	Kept                 string
	err                  error
	restored, PinDeleted bool
	config               string
}

// RestoreRef puts one ref back, and then its pin goes.
func RestoreRef(rp *repo.Repo, url string, r restoreRow) RestoreState {
	root := rp.MainRoot
	now, ok, err := git.Resolve(root, r.Pin)
	switch {
	case err != nil:
		return RestoreState{err: err}
	case !ok || now != r.Object:
		return RestoreState{Kept: RestorePinGone + ": the pin moved or went after the plan was made"}
	}
	if refpins.RemoteKind(r.Kind) {
		return restoreOnOrigin(root, url, r)
	}
	st := restoreHere(rp, r)
	if st.Kept != "" {
		return st
	}
	after := readRestoreState(root, url, r, kit.NetworkTimeout)
	st.restored, st.PinDeleted = after.restored, after.PinDeleted
	return st
}

// restoreOnOrigin pushes a ref back, leased on it being absent there. The pin
// goes only once origin is read back holding the object: a push that was
// rejected, timed out or cannot be confirmed keeps it. A RestoreNone row, as
// the next restore then plans, is only read back.
func restoreOnOrigin(root, url string, r restoreRow) RestoreState {
	if r.Action == RestoreNone {
		holds, err := originHolds(root, url, r)
		switch {
		case err != nil:
			return RestoreState{err: fmt.Errorf("origin could not be read, so the pin stays: %w", err)}
		case !holds:
			return RestoreState{Kept: "origin no longer holds it at the pinned object, so the pin stays"}
		}
		return dropOriginPin(root, url, r)
	}
	_, pushErr := git.RunTimeout(root, kit.NetworkTimeout, "push", "--quiet", "--no-verify",
		"--force-with-lease="+r.Ref()+":", url, r.Pin+":"+r.Ref())
	holds, err := originHolds(root, url, r)
	switch {
	case pushErr != nil:
		return RestoreState{restored: holds, err: fmt.Errorf("the push failed, so the pin stays: %s", git.Reason(pushErr))}
	case err != nil:
		return RestoreState{err: fmt.Errorf("pushed, but origin could not be read back, so the pin stays: %w", err)}
	case !holds:
		return RestoreState{err: errors.New("pushed, but origin does not hold it, so the pin stays")}
	}
	return dropOriginPin(root, url, r)
}

// originHolds is whether origin has r's ref at the pinned object now.
func originHolds(root, url string, r restoreRow) (bool, error) {
	v, there, err := refpins.RemoteValue(root, url, r.Ref(), kit.NetworkTimeout)
	return err == nil && there && v == r.Object, err
}

// dropOriginPin deletes the pin of a ref origin holds again.
func dropOriginPin(root, url string, r restoreRow) RestoreState {
	err := refpins.DeleteRefAt(root, r.Pin, r.Object)
	st := readRestoreState(root, url, r, kit.NetworkTimeout)
	st.err, st.config = err, ConfigNone
	return st
}

// restoreHere makes a ref of this repository again and deletes its pin, in
// one transaction unless the pin has config beside it.
func restoreHere(rp *repo.Repo, r restoreRow) RestoreState {
	if r.ConfigOID != "" {
		return restoreBranch(rp, r)
	}
	claim := "create "
	if r.Action == RestoreNone {
		claim = "verify "
	}
	if err := refpins.DeletePin(rp.MainRoot, r.SweptRef, claim+r.Ref()+" "+r.Object); err != nil {
		return unclaimed(rp.MainRoot, r, err)
	}
	return RestoreState{config: ConfigNone}
}

// restoreBranch makes a branch again, puts its config back, and only then
// deletes its pin, so a restore that stopped or failed on the way is finished
// by the next one.
func restoreBranch(rp *repo.Repo, r restoreRow) RestoreState {
	root, atObject := rp.MainRoot, "verify "+r.Ref()+" "+r.Object
	recorded, err := r.PinnedConfig(root)
	if err != nil {
		return RestoreState{err: err}
	}
	if r.Action == RestoreCreate {
		if err := r.RemakeBranch(root); err != nil {
			return unclaimed(root, r, err)
		}
		r.Restoring = true
	} else if err := refpins.UpdateRefs(root, "wt refs restore", atObject); err != nil {
		return unclaimed(root, r, err)
	}
	setSince, err := rp.RestoreBranchConfig(r.Name, recorded, r.Restoring, nil)
	if err != nil {
		return RestoreState{err: err}
	}
	if err := refpins.DeletePin(root, r.SweptRef, atObject); err != nil {
		return unclaimed(root, r, err)
	}
	return RestoreState{config: configOutcome(setSince)}
}

// unclaimed is a ref a transaction did not find as the plan had it: kept
// when somebody changed it since, else failed with err.
func unclaimed(root string, r restoreRow, err error) RestoreState {
	v, there, rerr := git.Resolve(root, r.Ref())
	if rerr != nil {
		return RestoreState{err: err}
	}
	switch {
	case r.Action == RestoreCreate && there && v != r.Object:
		return RestoreState{Kept: "its name was taken after the plan was made"}
	case r.Action == RestoreNone && (!there || v != r.Object):
		return RestoreState{Kept: "it moved or went after the plan was made, so the pin stays"}
	}
	return RestoreState{err: err}
}

// url is origin's URL for the remote rows; "" when the run has none.
func (p RestoreRefsPlan) url() string {
	if p.endpoint == nil {
		return ""
	}
	return p.endpoint.Raw
}

// readRestoreState reads back one row: the ref at its object, and the pin.
func readRestoreState(root, url string, r restoreRow, timeout time.Duration) RestoreState {
	var st RestoreState
	if refpins.RemoteKind(r.Kind) {
		if v, ok, err := refpins.RemoteValue(root, url, r.Ref(), timeout); err == nil && ok && v == r.Object {
			st.restored = true
		}
	} else if v, ok, err := git.Resolve(root, r.Ref()); err == nil && ok && v == r.Object {
		st.restored = true
	}
	if _, ok, err := git.Resolve(root, r.Pin); err == nil && !ok {
		st.PinDeleted = true
	}
	return st
}

// Render writes what the restore would do.
func (p RestoreRefsPlan) Render(w io.Writer) {
	var rows [][]string
	for _, r := range p.Rows {
		what := map[string]string{RestoreCreate: "goes back", RestoreNone: "is back already; the pin goes",
			RestoreOccupied:        "kept: its name holds another commit here",
			RestoreBroken:          "kept: the ref at its name here is broken",
			RestoreRemoteOccupied:  "kept: origin has something at its name",
			RestoreEndpointChanged: "kept: origin is not the one it was swept from",
			RestoreEndpointUnknown: "kept: the run does not say which origin it came from"}[r.Action]
		if !r.Selected && r.restorable() {
			what = "not selected"
		} else {
			what += map[string]string{ConfigRestored: "; its config goes back", ConfigKept: configStays}[r.Config]
		}
		rows = append(rows, []string{"  " + r.ID(), git.ShortID(r.Object, 12), what})
	}
	fmt.Fprintf(w, "Run %s:\n", p.RunID)
	_ = kit.PrintTable(w, rows)
	fmt.Fprintln(w)
}

// RefRestorePlanItem is one pin of a restore plan, for --json.
type RefRestorePlanItem struct {
	ID       string `json:"id"`
	Kind     string `json:"kind"`
	Name     string `json:"name"`
	Pin      string `json:"pin"`
	Object   string `json:"object"`
	Action   string `json:"action"`
	Selected bool   `json:"selected"`
	// Config is one of the Config* values: in a plan what a selected row
	// will come to, in a result what a restored one did.
	Config *string `json:"config"`
}

// RestoreRefsPlanOutput is the one object wt refs restore --dry-run --json
// prints.
type RestoreRefsPlanOutput struct {
	Schema        int                              `json:"schema"`
	SchemaVersion string                           `json:"schemaVersion"`
	Command       string                           `json:"command"`
	Repo          *string                          `json:"repo"`
	RunID         string                           `json:"runId"`
	Token         *string                          `json:"token"`
	Error         *string                          `json:"error"`
	Items         jsonout.List[RefRestorePlanItem] `json:"items"`
}

// RefRestoreItem is what became of one pin, for --json.
type RefRestoreItem struct {
	RefRestorePlanItem
	Result     string  `json:"result"`
	Reason     *string `json:"reason"`
	Restored   bool    `json:"restored"`
	PinDeleted bool    `json:"pinDeleted"`
}

// RestoreRefsResult is the one object wt refs restore --yes --json prints.
type RestoreRefsResult struct {
	Schema        int                           `json:"schema"`
	SchemaVersion string                        `json:"schemaVersion"`
	Command       string                        `json:"command"`
	Repo          *string                       `json:"repo"`
	RunID         string                        `json:"runId"`
	Token         *string                       `json:"token"`
	Outcome       string                        `json:"outcome"`
	Error         *string                       `json:"error"`
	Recovery      *string                       `json:"recovery"`
	Items         jsonout.List[*RefRestoreItem] `json:"items"`
}

const refsRestoreCommand = "refs restore"

func restorePlanItem(r restoreRow) RefRestorePlanItem {
	return RefRestorePlanItem{ID: r.ID(), Kind: r.Kind, Name: r.Name, Pin: r.Pin, Object: r.Object,
		Action: r.Action, Selected: r.Selected}
}

// RestoreRefsPlanJSON writes wt refs restore <runId> --dry-run --json. It
// changes nothing; a plan that cannot be made is one object too.
func RestoreRefsPlanJSON(ctx *kit.Context, runID string, only []string, out, progress io.Writer) error {
	o := RestoreRefsPlanOutput{Schema: schema.MajorOf("refs-restore-plan"), SchemaVersion: schema.VersionOf("refs-restore-plan"),
		Command: refsRestoreCommand, RunID: runID}
	var err error
	if ctx == nil {
		err = kit.ErrNotInRepo
	} else {
		var plan RestoreRefsPlan
		plan, err = PlanRefsRestore(ctx, runID)
		o.Repo = jsonout.Strp(plan.Repo)
		if err == nil {
			o.Token = restoreToken(plan)
			if err = plan.applyOnly(only); err != nil {
				o.Token = nil
			}
			plan.Render(progress)
		}
		for _, r := range plan.Rows {
			it := restorePlanItem(r)
			if r.Selected {
				it.Config = jsonout.Strp(r.Config)
			}
			o.Items = append(o.Items, it)
		}
	}
	if err != nil {
		o.Error = jsonout.Strp(err.Error())
	}
	if werr := jsonout.WriteJSON(out, o); werr != nil && err == nil {
		return werr
	}
	return err
}

// RestoreRefsJournal writes wt refs restore --yes --json's one object once:
// when the restore returns, or when a signal ends it.
type RestoreRefsJournal struct {
	*jsonout.Journal[RestoreRefsResult]
	root string
	url  string
	rows map[string]restoreRow
	byID map[string]*RefRestoreItem
}

// NewRefsRestoreJournal is a journal that writes its object to out.
func NewRefsRestoreJournal(out io.Writer, runID string) *RestoreRefsJournal {
	j := &RestoreRefsJournal{rows: map[string]restoreRow{}, byID: map[string]*RefRestoreItem{}}
	j.Journal = jsonout.NewJournal(out, RestoreRefsResult{Schema: schema.MajorOf("refs-restore"), SchemaVersion: schema.VersionOf("refs-restore"),
		Command: refsRestoreCommand, RunID: runID},
		jsonout.JournalRules[RestoreRefsResult]{Error: func(r *RestoreRefsResult, err error) { r.Error = jsonout.Strp(err.Error()) },
			Caught: j.caught, Close: closeRestoreRefs})
	return j
}

// Fail records an error that stopped the run before it began, and writes
// the object.
func (j *RestoreRefsJournal) Fail(err error) {
	if j != nil {
		j.Journal.Fail(err)
	}
}

// Finish writes the object for a run that returned.
func (j *RestoreRefsJournal) Finish() {
	if j != nil {
		j.Journal.Finish()
	}
}

// Interrupted writes the object for a run a signal ended.
func (j *RestoreRefsJournal) Interrupted(inFlight, recovery string) {
	if j != nil {
		j.Journal.Interrupted(inFlight, recovery)
	}
}

func (j *RestoreRefsJournal) planned(p RestoreRefsPlan, token *string) {
	if j == nil {
		return
	}
	j.Lock()
	defer j.Unlock()
	j.root, j.Res.Repo, j.Res.Token = p.Repo, jsonout.Strp(p.Repo), token
	j.Res.Items = nil
	for _, r := range p.Rows {
		it := &RefRestoreItem{RefRestorePlanItem: restorePlanItem(r), Result: RefNotRun}
		switch {
		case !r.restorable():
			it.Result, it.Reason = RefResultKept, jsonout.Strp(r.Action)
		case !r.Selected:
			it.Result = RefNotSelected
		}
		j.Res.Items = append(j.Res.Items, it)
		j.byID[r.ID()], j.rows[r.ID()] = it, r
	}
}

func (j *RestoreRefsJournal) begin(url string) {
	if j == nil {
		return
	}
	j.Begin(func(*RestoreRefsResult) { j.url = url })
}

func (j *RestoreRefsJournal) start(id string) {
	if j == nil {
		return
	}
	j.Start(id)
}

func (j *RestoreRefsJournal) settle(id string, st RestoreState) {
	if j == nil {
		return
	}
	j.Settle(id, func(*RestoreRefsResult) {
		if it := j.byID[id]; it != nil {
			settleRestoreItem(it, st)
		}
	})
}

func settleRestoreItem(it *RefRestoreItem, st RestoreState) {
	it.Restored, it.PinDeleted = st.restored, st.PinDeleted
	switch {
	case st.Kept != "":
		it.Result, it.Reason = RefResultKept, jsonout.Strp(st.Kept)
	case st.err == nil && st.restored && st.PinDeleted:
		it.Result, it.Reason, it.Config = RefRestored, nil, jsonout.Strp(st.config)
	default:
		it.Result = RefFailed
		why := "not finished"
		if st.err != nil {
			why = kit.OneLine(st.err.Error())
		}
		it.Reason = jsonout.Strp(why)
	}
}

// caught reads back the row a signal caught in flight and marks it
// interrupted.
func (j *RestoreRefsJournal) caught(_ *RestoreRefsResult, inFlight, _ string) {
	if it := j.byID[inFlight]; it != nil {
		settleRestoreItem(it, readRestoreState(j.root, j.url, j.rows[inFlight], 10*time.Second))
		it.Result, it.Reason = RefInterrupted, nil
	}
}

func closeRestoreRefs(r *RestoreRefsResult, signalled bool, recovery string) any {
	if signalled {
		r.Outcome, r.Recovery = jsonout.OutcomeInterrupted, jsonout.Strp(recovery)
		return r
	}
	finished, changed := true, false
	for _, it := range r.Items {
		if it.Restored || it.PinDeleted {
			changed = true
		}
		if it.Selected && it.Result != RefRestored {
			finished = false
		}
	}
	switch {
	case finished && r.Error == nil:
		r.Outcome = jsonout.OutcomeDone
	case !changed:
		r.Outcome = jsonout.OutcomeRefused
	default:
		r.Outcome = jsonout.OutcomePartial
	}
	return r
}
