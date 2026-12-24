package syncrun

import (
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/anlindstrom/wt/internal/commands/kit"
	"github.com/anlindstrom/wt/internal/git"
	"github.com/anlindstrom/wt/internal/jsonout"
	"github.com/anlindstrom/wt/internal/repo"
	"github.com/anlindstrom/wt/internal/wtsync"
)

// PushMode is what a run or a resume does with the branches it finished.
type PushMode int

const (
	// PushAsk asks once through the caller's confirm, and prints the push
	// command for each branch when there is nobody to ask.
	PushAsk PushMode = iota
	// PushAlways pushes without asking.
	PushAlways
	// PushNever prints the push command for each branch and asks nothing.
	PushNever
)

// PushTarget is a worktree whose rebase finished with nothing owed: the only
// kind a run offers to push.
type PushTarget struct {
	Work, Branch, Path string
	// Tip is the commit the finish left the branch at: the only commit
	// OfferPush sends, and only while the branch is still there.
	Tip string
}

// HasBranch is whether branch is one of targets. A work name does not tell two
// branches apart: feat_wt/x and fix_wt/x are both x.
func HasBranch(targets []PushTarget, branch string) bool {
	return slices.ContainsFunc(targets, func(t PushTarget) bool { return t.Branch == branch })
}

// PushOf is where t's branch pushes, read now: after the rebase, and after
// anything a question recorded.
func PushOf(ctx *kit.Context, t PushTarget) wtsync.Push {
	return wtsync.ReadOwnOrUnknown(ctx.Repo.MainRoot, ctx.Config.MainBranch).Push(t.Branch)
}

// NotPushed is why a branch has nowhere to push, with the command that
// settles it when one does.
func NotPushed(to wtsync.Push) string {
	if to.Undecided != nil {
		return to.Undecided.Hint()
	}
	return to.Why
}

// PushedByHand is what a run adds under a branch it rebased and left
// unpushed for want of a destination: the next wt up finds it on trunk and
// pushes nothing.
const PushedByHand = "    that command also prints the push to run: the branch is rebased, and no later wt up pushes it"

// PushLine is what a branch left unpushed gets: the command that pushes it,
// or why there is none.
func PushLine(t PushTarget, to wtsync.Push) string {
	if to.Remote == "" {
		return fmt.Sprintf("  ✗ %s not pushed: %s", t.Branch, NotPushed(to))
	}
	return fmt.Sprintf("push: git -C %s %s", t.Path, strings.Join(to.Args(), " "))
}

// PushJSON is the same for --json: the push as an argv, or the reason and
// the command that settles it.
func PushJSON(t PushTarget, to wtsync.Push) (command []string, noPush *string, fix []string) {
	if to.Remote != "" {
		return append([]string{"git", "-C", t.Path}, to.Args()...), nil, nil
	}
	if to.Undecided != nil {
		return nil, jsonout.Strp(to.Undecided.Reason()), to.Undecided.Fix()
	}
	return nil, jsonout.Strp(to.Why), nil
}

// EndPush is what the push a run or a resume ends with needs.
type EndPush struct {
	Run     *StackRun
	Targets []PushTarget
	Options PushOptions
	// Release lets go of the lock the stack's push and its record are
	// settled under. OfferPush's question may wait for a person, so it is
	// put after; a stack's own question is put under the lock, since its push
	// must go out at the tips it read.
	Release func()
}

// PushAtEnd ends a run or a resume that has kept its line's push record: the
// stack's push and its settling under the lock, then OfferPush with what that
// left, and the command that pushes the rest later. It returns the branches
// pushed and the pushes that did not come off, the stack's first.
func PushAtEnd(ctx *kit.Context, w io.Writer, in EndPush) (pushed []PushTarget, failed []string, err error) {
	left, leftMode, pushed, failed := PushStack(ctx, w, in.Options.Push, in.Options, in.Run, in.Targets)
	SettleStackPush(ctx, w, in.Run)
	in.Release()
	more, moreFailed, err := OfferPush(ctx, w, leftMode, in.Options, left)
	if err != nil {
		return nil, nil, err
	}
	SayPushLater(w, in.Run)
	return append(pushed, more...), append(failed, moreFailed...), nil
}

// OfferPush ends a run or a resume: it pushes the branches that finished, or
// prints the command for each when told not to, when the answer is no, or
// when there is nobody to ask. A branch with nowhere to push is named with
// why, and is a failure only when a push was asked for; one whose
// destination is a choice is put to the person first, and the answer
// recorded. It returns the branches it pushed, and the pushes that did not come
// off, named the way the not-completed error names them.
func OfferPush(ctx *kit.Context, w io.Writer, mode PushMode, ask PushOptions, targets []PushTarget) (pushed []PushTarget, failed []string, err error) {
	if len(targets) == 0 {
		return nil, nil, nil
	}
	fmt.Fprintln(w)
	asking := mode == PushAsk && ask.ConfirmPush != nil
	type ready struct {
		PushTarget
		to wtsync.Push
	}
	var going []ready
	for _, t := range targets {
		to := PushOf(ctx, t)
		if u := to.Undecided; u != nil && asking && ask.ChoosePush != nil {
			answer, err := ask.ChoosePush(PushChoice{Branch: u.Branch, Upstream: u.Upstream.String(), Own: u.Own.String()})
			if err != nil {
				return nil, nil, err
			}
			for _, choice := range []repo.PushTo{u.Upstream, u.Own} {
				if answer != choice.String() {
					continue
				}
				if err := ctx.Repo.SetPushTo(t.Branch, choice); err != nil {
					return nil, nil, err
				}
				fmt.Fprintf(w, "  recorded: %s pushes to %s\n", t.Branch, choice)
				to = PushOf(ctx, t)
				break
			}
		}
		if to.Remote == "" {
			fmt.Fprintln(w, PushLine(t, to))
			if to.Undecided != nil {
				fmt.Fprintln(w, PushedByHand)
			}
			if mode == PushAlways {
				failed = append(failed, t.Work+" (not pushed: nowhere to push)")
			}
			continue
		}
		going = append(going, ready{t, to})
	}
	push := mode == PushAlways
	if asking && len(going) > 0 {
		works := make([]string, len(going))
		for i, g := range going {
			if works[i] = g.Work; g.to.Renamed() {
				works[i] += " to " + g.to.Ref()
			}
		}
		push = ask.ConfirmPush(works)
	}
	for _, g := range going {
		t, to := g.PushTarget, g.to
		if short, why := NotAtTip(ctx, t); why != "" {
			// No command either: it would push what is there now.
			fmt.Fprintf(w, "  ✗ %s not pushed: %s\n", t.Branch, why)
			if push {
				failed = append(failed, t.Work+" (not pushed: "+short+")")
			}
			continue
		}
		if !push {
			fmt.Fprintln(w, PushLine(t, to))
			continue
		}
		where := ""
		if to.Renamed() {
			// Said before the push, not after: nobody should learn from the
			// result that it went to a branch of another name.
			where = " to " + to.Ref()
			fmt.Fprintf(w, "  pushing %s to %s (%s)\n", t.Branch, to.Ref(), to.Rule)
		}
		from := "new on " + to.Remote
		if before, err := git.Tip(t.Path, to.Tracking); err == nil {
			from = git.ShortID(before, 7)
		}
		if _, err := git.RunTimeout(t.Path, kit.NetworkTimeout, to.ArgsAt(t.Tip)...); err != nil {
			fmt.Fprintf(w, "  ✗ push of %s%s failed: %s\n", t.Branch, where, pushReason(err))
			failed = append(failed, t.Work+" (push failed)")
			continue
		}
		fmt.Fprintf(w, "  ✓ pushed %s%s  %s → %s\n", t.Branch, where, from, git.ShortID(t.Tip, 7))
		pushed = append(pushed, t)
		if to.SetUpstream && ctx.Repo.Upstream(t.Branch) == "" {
			if err := wtsync.SetUpstream(ctx.Repo.MainRoot, to.Remote, to.Branch, t.Branch); err != nil {
				fmt.Fprintf(w, "    note: %s was pushed, but its upstream could not be set: %s\n", t.Branch, pushReason(err))
			}
		}
	}
	return pushed, failed, nil
}

// NotAtTip is why t's branch is not pushed, in a few words and in full: it
// is gone, or no longer at the commit the finish left it at, so what it
// holds now is nothing the run checked; or its worktree, where git runs the
// push, is not this repository's, and has an origin of its own. Both "" when it
// is still there.
func NotAtTip(ctx *kit.Context, t PushTarget) (short, why string) {
	now, ok, err := ctx.Repo.ResolveRef("refs/heads/" + t.Branch)
	switch {
	case err != nil:
		return "tip unread", "its tip could not be read: " + pushReason(err)
	case !ok:
		return "branch gone", "the branch is gone (deleted or renamed since the rebase)"
	case t.Tip == "":
		return "tip unread", "the commit the rebase left it at is not known"
	case now != t.Tip:
		return "moved since the rebase", fmt.Sprintf("it moved since the rebase left it at %s, to %s, which this run did not check",
			git.ShortID(t.Tip, 7), git.ShortID(now, 7))
	}
	ours, err := git.CommonDir(ctx.Repo.MainRoot)
	if err != nil {
		return "repository unread", "its repository could not be read: " + pushReason(err)
	}
	switch its, err := git.CommonDir(t.Path); {
	case err != nil:
		return "worktree unread", "its worktree could not be read: " + pushReason(err)
	case its != ours:
		return "not its worktree", t.Path + " is another repository's now"
	}
	return "", ""
}

// pushReason is the line of git's refusal that says why — the "!" line
// naming the ref and the reason — or its first line when there is none.
func pushReason(err error) string {
	lines := strings.Split(err.Error(), "\n")
	for _, l := range lines {
		if l = strings.TrimSpace(l); strings.HasPrefix(l, "! ") {
			return l
		}
	}
	return strings.TrimSpace(lines[0])
}
