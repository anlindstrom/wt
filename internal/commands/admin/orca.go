package admin

import "github.com/anlindstrom/wt/internal/commands/kit"

// doctorOrca reports whether Orca provisions its new worktrees of this
// repository through wt. Orca makes and removes those worktrees itself; its
// setup hook is the one part wt has.
func doctorOrca(ctx *kit.Context, f *kit.Findings) {
	f.Printf("Orca:\n")
	if !kit.OrcaInstalled() {
		f.Unused("not in use on this machine")
		return
	}
	setup := ctx.OrcaSetup()
	stale := ""
	if setup.Stale {
		stale = " (" + kit.OrcaStaleRead + ")"
	}
	switch {
	case setup.Err != nil:
		f.Note("orca.setup", kit.CheckUnknown, "%v", setup.Err)
	case !setup.InOrca:
		f.Unused("Orca does not work in this repository" + stale)
	case setup.Gap != "":
		f.Note("orca.setup", kit.CheckWarn, "Orca does not provision its new worktrees here through wt: %s; "+
			"put `wt setup --source orca` in its Settings → Repository → setup hook%s", setup.Gap, stale)
	default:
		f.OK("orca.setup", "Orca runs `wt setup` in each new worktree here%s", stale)
	}
}
