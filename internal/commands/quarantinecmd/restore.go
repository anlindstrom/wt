package quarantinecmd

import (
	"errors"
	"fmt"
	"io"
	"path/filepath"

	"github.com/anlindstrom/wt/internal/commands/kit"
	"github.com/anlindstrom/wt/internal/commands/supersetws"
	"github.com/anlindstrom/wt/internal/git"
	"github.com/anlindstrom/wt/internal/jsonout"
	"github.com/anlindstrom/wt/internal/quarantine"
	"github.com/anlindstrom/wt/internal/repo"
	"github.com/anlindstrom/wt/schema"
)

// RestoreOptions carries what wt restore was asked.
type RestoreOptions struct {
	// DryRun prints what the restore would do and changes nothing.
	DryRun bool
	// Result, when set, receives what the restore did.
	Result *quarantine.RestoreResult
	// QuarantineHooks are the quarantine.Hooks a test runs the restore with; nil but in tests.
	QuarantineHooks *quarantine.Hooks
	// Warn is stderr: where the restored repository's warnings go when wt
	// ran outside a repository, and ctx has nowhere to put them. Nil
	// discards.
	Warn io.Writer
	// Machine is the platform the restored repository is on when there is
	// no ctx to say; zero is this machine's. Set in tests.
	Machine kit.Machine
}

// Restore puts back the worktree wt remove --move-to moved into dir.
// ctx is the repository wt was run in, nil outside one: it is only where a
// quarantine with no recovery.json is looked for; one with a record names
// its own repository.
func Restore(ctx *kit.Context, dir string, opts RestoreOptions, w io.Writer) error {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	var rp *repo.Repo
	if ctx != nil {
		rp = ctx.Repo
	}
	plan := quarantine.PlanRestore(dir, rp, opts.QuarantineHooks)
	renderRestorePlan(plan, w)
	res := quarantine.RestoreResult{Outcome: quarantine.OutcomeRefused, Action: plan.Action,
		OccupiedBy: plan.OccupiedBy, Checkout: plan.Checkout, Admin: plan.Admin}
	report := func(err error) error {
		if err != nil {
			res.Error = err.Error()
		}
		if opts.Result != nil {
			*opts.Result = res
		}
		return err
	}
	if why := plan.Refusal(); why != "" {
		return report(fmt.Errorf("nothing was restored: %s", why))
	}
	if opts.DryRun {
		fmt.Fprintln(w, "Nothing was restored: --dry-run.")
		return report(nil)
	}
	res, err = quarantine.DoRestore(dir, rp, opts.QuarantineHooks)
	if err != nil {
		if res.Outcome == quarantine.OutcomePartial {
			fmt.Fprintf(w, "! partly restored; wt restore %s finishes it\n", dir)
		}
		return report(err)
	}
	path := plan.Orphan
	if plan.Record != nil {
		path = plan.Record.Checkout.Path
	}
	fmt.Fprintf(w, "✓ restored %s%s\n", path, branchRestored(plan.Record, res))
	registerRestored(ctx, path, opts, w)
	return report(nil)
}

// registerRestored excludes the worktree a restore put back from Time
// Machine and registers it with Superset, the way wt new does for a new one;
// its removal deleted the workspace. The repository is the worktree's own,
// which need not be the one wt ran in; the person's settings, the machine,
// the Superset it sees and where its warnings go are the ones this run has.
// With no ctx, wt ran outside a repository, and opts says where they go and
// which machine this is.
func registerRestored(ctx *kit.Context, path string, opts RestoreOptions, w io.Writer) {
	warn := opts.Warn
	if ctx != nil || warn == nil {
		warn = io.Discard
	}
	rctx, err := kit.Open(path, warn)
	if err != nil {
		const format = "restored %s, but did not exclude it from Time Machine or register it with Superset: %s"
		if ctx != nil {
			ctx.Warnf("restore integrations", format, path, kit.OneLine(err.Error()))
		} else {
			fmt.Fprintf(warn, "wt: "+format+"\n", path, kit.OneLine(err.Error()))
		}
		return
	}
	rctx.Machine = opts.Machine
	if ctx != nil {
		rctx.User, rctx.UserError = ctx.User, ctx.UserError
		rctx.SupersetFake = ctx.SupersetFake
		rctx.Machine = ctx.Machine
		rctx.Warn, rctx.Warned = ctx.Warn, ctx.Warned
	}
	kit.ExcludeFromTimeMachine(rctx, path, w)
	supersetws.Register(rctx, path, w)
}

// renderRestorePlan writes what a restore finds and would do.
func renderRestorePlan(p quarantine.RestorePlan, w io.Writer) {
	rows := [][]string{{"  folder", p.Dir}}
	switch {
	case p.Record != nil:
		r := p.Record
		rows = append(rows,
			[]string{"  checkout", r.Checkout.Path + " — " + placeWords(p.Checkout)},
			[]string{"  git dir", r.Admin.Path + " — " + placeWords(p.Admin)})
		if r.Branch != nil && p.Action != "" {
			rows = append(rows, []string{"  branch", r.Branch.Name + " — " + actionWords(r, p.Action, p.OccupiedBy)})
		}
	case p.Orphan != "" && len(p.Problems) > 0:
		rows = append(rows, []string{"  checkout", p.Orphan + " — locked for this folder; its lock stays"})
	case p.Orphan != "":
		rows = append(rows, []string{"  checkout", p.Orphan + " — never moved; its lock comes off"})
	}
	_ = kit.PrintTable(w, rows)
	for _, pr := range p.Problems {
		fmt.Fprintf(w, "  ! %s\n", pr.Text)
	}
	fmt.Fprintln(w)
}

func placeWords(at string) string {
	switch at {
	case quarantine.AtOriginal:
		return "in place"
	case quarantine.InQuarantine:
		return "in the folder, goes back"
	case quarantine.Taken:
		return "its path is taken"
	}
	return "missing"
}

// actionWords says what the restore does to the branch.
func actionWords(r *quarantine.Record, action, occupiedBy string) string {
	b := r.Branch
	short := git.ShortID(b.Tip, 12)
	switch action {
	case quarantine.ActionNone:
		return "there at " + short + "; nothing to do"
	case quarantine.ActionRenameBack:
		return fmt.Sprintf("renamed back from %s", jsonout.Deref(b.KeepAs))
	case quarantine.ActionRecreate:
		return "made again at " + short + ", with its config"
	case quarantine.ActionAttach:
		return fmt.Sprintf("its name is another commit's now; HEAD names %s, still at %s", jsonout.Deref(b.KeepAs), short)
	}
	head := ""
	if r.Head != nil {
		head = git.ShortID(*r.Head, 12)
	}
	if occupiedBy != "" {
		return fmt.Sprintf("in use in %s; not touched, HEAD detached at %s", occupiedBy, head)
	}
	return fmt.Sprintf("moved on since; not touched, HEAD detached at %s", head)
}

// branchRestored is the clause the success line ends with.
func branchRestored(r *quarantine.Record, res quarantine.RestoreResult) string {
	if r == nil || r.Branch == nil {
		return ""
	}
	return "; branch " + r.Branch.Name + " " + actionWords(r, res.Action, res.OccupiedBy)
}

// RestorePlace is one of the two directories, for --json.
type RestorePlace struct {
	Path        string `json:"path"`
	Quarantined string `json:"quarantined"`
	Location    string `json:"location"`
}

// RestoreBranch is the branch, for --json.
type RestoreBranch struct {
	Name       string  `json:"name"`
	Tip        string  `json:"tip"`
	KeepAs     *string `json:"keepAs"`
	Removal    *string `json:"removal"`
	Action     *string `json:"action"`
	OccupiedBy *string `json:"occupiedBy"`
}

// RestoreProblem is one reason a restore refuses, for --json.
type RestoreProblem struct {
	Code string `json:"code"`
	Text string `json:"text"`
}

// RestorePlanOutput is the one object wt restore --dry-run --json prints.
type RestorePlanOutput struct {
	Schema        int                          `json:"schema"`
	SchemaVersion string                       `json:"schemaVersion"`
	Command       string                       `json:"command"`
	Dir           string                       `json:"dir"`
	Repo          *string                      `json:"repo"`
	Checkout      *RestorePlace                `json:"checkout"`
	Admin         *RestorePlace                `json:"admin"`
	Head          *string                      `json:"head"`
	Branch        *RestoreBranch               `json:"branch"`
	Locked        bool                         `json:"locked"`
	Orphan        *string                      `json:"orphan"`
	Problems      jsonout.List[RestoreProblem] `json:"problems"`
	Error         *string                      `json:"error"`
}

// RestoreOutput is the one object wt restore --json prints.
type RestoreOutput struct {
	Schema        int                           `json:"schema"`
	SchemaVersion string                        `json:"schemaVersion"`
	Command       string                        `json:"command"`
	Dir           string                        `json:"dir"`
	Repo          *string                       `json:"repo"`
	Outcome       string                        `json:"outcome"`
	Error         *string                       `json:"error"`
	Checkout      *RestorePlace                 `json:"checkout"`
	Admin         *RestorePlace                 `json:"admin"`
	Branch        *RestoreBranch                `json:"branch"`
	Unlocked      bool                          `json:"unlocked"`
	Steps         jsonout.List[quarantine.Step] `json:"steps"`
	Recovery      *string                       `json:"recovery"`
}

func restorePlace(pl quarantine.Place, at string) *RestorePlace {
	return &RestorePlace{Path: pl.Path, Quarantined: pl.Quarantined, Location: at}
}

func restoreBranchOf(r *quarantine.Record, action, occupiedBy string) *RestoreBranch {
	if r == nil || r.Branch == nil {
		return nil
	}
	return &RestoreBranch{Name: r.Branch.Name, Tip: r.Branch.Tip, KeepAs: r.Branch.KeepAs,
		Removal: r.Branch.Result, Action: jsonout.Strp(action), OccupiedBy: jsonout.Strp(occupiedBy)}
}

// restorePlanOutput is the plan as --json reports it.
func restorePlanOutput(p quarantine.RestorePlan) RestorePlanOutput {
	out := RestorePlanOutput{Schema: schema.MajorOf("restore-plan"), SchemaVersion: schema.VersionOf("restore-plan"), Command: "restore",
		Dir: p.Dir, Locked: p.Locked, Orphan: jsonout.Strp(p.Orphan)}
	for _, pr := range p.Problems {
		out.Problems = append(out.Problems, RestoreProblem(pr))
	}
	if r := p.Record; r != nil {
		out.Repo, out.Head = jsonout.Strp(r.Repo), r.Head
		out.Checkout, out.Admin = restorePlace(r.Checkout, p.Checkout), restorePlace(r.Admin, p.Admin)
		out.Branch = restoreBranchOf(r, p.Action, p.OccupiedBy)
	}
	return out
}

// RestoreJSON is wt restore --json: with DryRun the plan, otherwise the
// restore and its result, as one object on out; the human output goes to
// progress. An error is in the object and returned too.
func RestoreJSON(ctx *kit.Context, dir string, opts RestoreOptions, out, progress io.Writer) error {
	abs, err := filepath.Abs(dir)
	if err == nil {
		dir = abs
	}
	var rp *repo.Repo
	if ctx != nil {
		rp = ctx.Repo
	}
	if opts.DryRun {
		plan := quarantine.PlanRestore(dir, rp, opts.QuarantineHooks)
		renderRestorePlan(plan, progress)
		p := restorePlanOutput(plan)
		if err != nil {
			p.Error = jsonout.Strp(err.Error())
		} else if why := plan.Refusal(); why != "" {
			p.Error = jsonout.Strp(why)
		}
		if werr := jsonout.WriteJSON(out, p); werr != nil {
			return werr
		}
		if p.Error != nil {
			return errors.New(*p.Error)
		}
		return nil
	}
	j := jsonout.NewJournal(out, restoreRecord{}, jsonout.JournalRules[restoreRecord]{
		Close: func(r *restoreRecord, signalled bool, recovery string) any {
			if signalled {
				return restoreOutput(dir, rp, jsonout.OutcomeInterrupted, quarantine.RestoreResult{}, nil, recovery)
			}
			return restoreOutput(dir, rp, r.res.Outcome, r.res, r.err, "")
		}})
	defer kit.SetInterruptJournal(j)()
	defer kit.WatchSignals(progress, nil)()
	var res quarantine.RestoreResult
	opts.Result = &res
	if err == nil {
		err = Restore(ctx, dir, opts, progress)
	}
	j.Edit(func(r *restoreRecord) { r.res, r.err = res, err })
	j.Finish()
	return j.Ended(err)
}

// restoreRecord is what wt restore --json's journal holds: what the restore
// returned.
type restoreRecord struct {
	res quarantine.RestoreResult
	err error
}

// restoreOutput reads the quarantine as it is now, so every location, the
// branch and the steps say what is true, whatever the run got to.
func restoreOutput(dir string, rp *repo.Repo, outcome string, res quarantine.RestoreResult, err error, recovery string) RestoreOutput {
	if outcome == "" {
		outcome = quarantine.OutcomeRefused
	}
	o := RestoreOutput{Schema: schema.MajorOf("restore"), SchemaVersion: schema.VersionOf("restore"), Command: "restore",
		Dir: dir, Outcome: outcome, Unlocked: res.Unlocked, Recovery: jsonout.Strp(recovery)}
	if err != nil {
		o.Error = jsonout.Strp(err.Error())
	}
	if r, lerr := quarantine.Load(dir); lerr == nil {
		o.Repo = jsonout.Strp(r.Repo)
		o.Checkout = restorePlace(r.Checkout, quarantine.Locate(r.Checkout))
		o.Admin = restorePlace(r.Admin, quarantine.Locate(r.Admin))
		action, occupied := res.Action, res.OccupiedBy
		if r.Restore != nil {
			action, occupied = jsonout.Deref(r.Restore.Action), jsonout.Deref(r.Restore.OccupiedBy)
			o.Steps = r.Restore.Steps
		}
		o.Branch = restoreBranchOf(r, action, occupied)
	} else if rp != nil {
		o.Repo = jsonout.Strp(rp.MainRoot)
	}
	return o
}
