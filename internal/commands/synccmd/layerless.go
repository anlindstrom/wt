package synccmd

import (
	"fmt"

	"github.com/anlindstrom/wt/internal/commands/syncrun"
	"github.com/anlindstrom/wt/internal/git"
	"github.com/anlindstrom/wt/internal/wtsync"
)

// layerlessFoldRefusal is why fold, of a line with no layer, was already
// refused from the line alone; "" otherwise.
func layerlessFoldRefusal(s *syncrun.Stack, fold *FoldLook) string {
	if s == nil || len(s.Layers) > 0 || fold == nil || fold.Refusal == nil {
		return ""
	}
	return *fold.Refusal
}

// layerlessRefusal is why an --autosquash fold does not take line, one with
// no layer branch, checked out at dir as work; "" when it does, or when the
// line has a layer. Without needsMarker a line with nothing to fold yet is
// taken: what is asked about is a fixup still to be committed.
func layerlessRefusal(dir string, cfg *wtsync.Config, work string, line wtsync.Line, target *OntoTarget, needsMarker bool) (string, error) {
	if cfg == nil || len(line.Layers) > 0 {
		return "", nil
	}
	refused := func(why, way string) (string, error) {
		return why + "; nothing is rebased: " + way, nil
	}
	fold := foldCommand(work, nil, &StackLook{Autosquash: true}, false)
	if target != nil {
		move := rebaseCommand(work, "--onto "+syncrun.ShellArg(target.Ref))
		if target.UpstreamRef != "" {
			move = rebaseCommand(work, "--onto "+syncrun.ShellArg(target.Ref), "--upstream "+syncrun.ShellArg(target.UpstreamRef))
		}
		return refused("no layer branch is on the line of "+work+", and its fold does not take --onto",
			fmt.Sprintf("fold in place first (%s), then move it (%s)", fold, move))
	}
	for _, d := range cfg.Defer {
		if d.Fold == wtsync.FoldOwner {
			return refused(fmt.Sprintf("the step %q has fold: owner, which a fold of a line with no layer branch does not take yet", d.Run),
				fmt.Sprintf("take fold: owner out of that step in %s on trunk, or fold by hand with git rebase -i --autosquash %s",
					wtsync.ConfigFile, git.ShortID(line.Base, 7)))
		}
	}
	found, err := wtsync.LineMarkers(dir, line.Commits)
	switch {
	case err != nil:
		return "", err
	case found.Move:
		return refused("a move! commit on a line with no layer branch is not folded yet", "drop it, or mark a layer with a branch on the line")
	case found.Order:
		return refused("an order! commit on a line with no layer branch is not folded yet", "drop it, or mark a layer with a branch on the line")
	case needsMarker && !found.Fold:
		return refused("nothing to fold on "+work+": no fixup!, squash! or amend! commit on its line", "commit one with wt sync fixup <rev>")
	}
	return "", nil
}
