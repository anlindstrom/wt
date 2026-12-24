package synccmd

import (
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/anlindstrom/wt/internal/commands/kit"
	"github.com/anlindstrom/wt/internal/commands/synckeep/keepstate"
	"github.com/anlindstrom/wt/internal/wtsync"
)

// DoctorOptions tunes SyncDoctor for callers and tests.
type DoctorOptions struct {
	Fix, Prune bool
	// Findings, when set, is given a sync.* record per check in use here.
	Findings *kit.Findings
}

// SyncDoctor checks what a run needs and reports it as a table. It never
// fixes anything on its own; --fix and --prune opt into that, one check at
// a time. A check that blocks a run (trunk, declaration, scripts) and has no
// fix makes the returned error non-nil; everything else is advisory.
func SyncDoctor(ctx *kit.Context, opts DoctorOptions, w io.Writer) error {
	worktrees, err := ctx.Repo.Worktrees()
	if err != nil {
		return err
	}
	checks, err := wtsync.Doctor(ctx.Repo.MainRoot, ctx.Config.MainBranch, worktrees, wtsync.DoctorOptions{Now: time.Now(), Keep: 30 * 24 * time.Hour})
	if err != nil {
		return err
	}
	// The plan row is built here rather than in wtsync: it names the resume
	// command, and the work name comes from kit.WorktreeName.
	there, _ := wtsync.SplitGone(worktrees)
	holders, err := wtsync.PlanHolders(there)
	if err != nil {
		return err
	}
	plan := wtsync.Check{Name: "plan", OK: true, Detail: "no worktree is waiting on a person"}
	if len(holders) > 0 {
		var lines []string
		for _, wt := range holders {
			name := kit.WorktreeName(ctx, wt.Branch, wt.Path)
			// Where the handover stands, as the overview's row says it:
			// waiting at its stop, or finished or aborted by hand.
			gitDir, err := wtsync.GitDir(wt.Path)
			if err != nil {
				return err
			}
			st, _, err := wtsync.ReadState(gitDir)
			if err != nil {
				lines = append(lines, name+": "+err.Error())
				continue
			}
			if st.AtWork() {
				continue
			}
			way, err := wtsync.HandoverWayOut(wt.Path, name, st)
			if err != nil {
				return err
			}
			lines = append(lines, name+": "+way)
		}
		if len(lines) > 0 {
			plan.OK, plan.Detail = false, strings.Join(lines, "; ")
		}
	}
	checks = append(checks, plan, keepstate.KeeperCheck(ctx, time.Now()))
	if opts.Findings != nil {
		record(opts.Findings, checks)
	}
	rows := [][]string{{"CHECK", "STATE", "DETAIL"}}
	var blocking []string
	for _, c := range checks {
		state := "ok"
		if !c.OK {
			state = "warn"
		}
		rows = append(rows, []string{c.Name, state, kit.OneLine(c.Detail)})
		if !c.OK && c.Fix == nil && c.Blocking {
			blocking = append(blocking, c.Name)
		}
	}
	if err := kit.PrintTable(w, rows); err != nil {
		return err
	}
	for _, c := range checks {
		if c.OK || c.Fix == nil {
			continue
		}
		want := (opts.Fix && !c.Prune) || (opts.Prune && c.Prune)
		if !want {
			continue
		}
		if err := c.Fix(); err != nil {
			return fmt.Errorf("fix %s: %w", c.Name, err)
		}
		fmt.Fprintf(w, "fixed %s\n", c.Name)
	}
	if len(blocking) > 0 {
		return fmt.Errorf("run is blocked by: %s", strings.Join(blocking, ", "))
	}
	return nil
}

// record gives f each check in use here, under sync. and the check's name.
func record(f *kit.Findings, checks []wtsync.Check) {
	for _, c := range checks {
		if c.Unused && !c.Unknown {
			continue
		}
		status := kit.CheckWarn
		switch {
		case c.Unknown:
			status = kit.CheckUnknown
		case c.OK:
			status = kit.CheckOK
		case c.Fix == nil && c.Blocking:
			status = kit.CheckFail
		}
		detail := c.Detail
		if detail == "" {
			detail = "nothing found"
		}
		r := f.Add("sync."+strings.ReplaceAll(c.Name, ":", "."), status, detail)
		switch {
		case c.OK || c.Unknown:
		case c.Fix != nil && c.Prune:
			r.WithFix("wt sync doctor --prune")
		case c.Fix != nil:
			r.WithFix("wt sync doctor --fix")
		case c.Name == "trunk":
			r.WithFix("git fetch origin")
		case c.Command != "":
			r.WithFix(c.Command)
		}
	}
}

// RecordSync is wt sync doctor as records alone, ones that stopped it
// included. It changes nothing.
func RecordSync(ctx *kit.Context, f *kit.Findings) {
	before := len(f.Records())
	err := SyncDoctor(ctx, DoctorOptions{Findings: f}, io.Discard)
	// A blocked run has said why in its records; any other error has none.
	if err != nil && len(f.Records()) == before {
		f.Add("sync.doctor", kit.StatusOf(err), err.Error())
	}
}

// SyncDoctorJSON is wt sync doctor as one JSON object, the configuration's
// problems among its records. It changes nothing.
func SyncDoctorJSON(ctx *kit.Context, w io.Writer) error {
	f := kit.NewFindings(io.Discard)
	kit.ConfigProblems(ctx, f)
	if ctx.UserError != nil {
		f.Add("config.user", kit.CheckWarn, ctx.UserError.Error())
	}
	// No trunk is the configuration's problem, said above.
	if ctx.Config.MainBranch != "" {
		RecordSync(ctx, f)
	}
	return kit.WriteDoctorJSON(w, "sync doctor", f.Records(), nil)
}
