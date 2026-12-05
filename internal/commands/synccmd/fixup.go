package synccmd

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/anlindstrom/wt/internal/commands/kit"
	"github.com/anlindstrom/wt/internal/commands/syncrun"
	"github.com/anlindstrom/wt/internal/git"
	"github.com/anlindstrom/wt/internal/jsonout"
	"github.com/anlindstrom/wt/internal/repo"
	"github.com/anlindstrom/wt/internal/wtsync"
	"github.com/anlindstrom/wt/schema"
)

// FixupOptions is wt sync fixup <rev>, and with ByOwner wt sync fixup
// --by-owner.
type FixupOptions struct {
	// Rev names the commit of the line the fixup is for.
	Rev string
	// ByOwner commits the worktree's changes as fixups of the commits that
	// own the lines, in place of what is staged as a fixup of Rev.
	ByOwner bool
	// Paths limits ByOwner to the changes under them, relative to the
	// caller's directory.
	Paths []string
	// DryRun says what would be committed and writes nothing.
	DryRun bool
	// JSON prints one object on stdout, for a commit or a refusal, in place
	// of the lines for a person.
	JSON bool
}

// fixupResult is wt sync fixup --json.
type fixupResult struct {
	Schema        int                 `json:"schema"`
	SchemaVersion string              `json:"schemaVersion"`
	Command       string              `json:"command"`
	DryRun        bool                `json:"dryRun"`
	Branch        *string             `json:"branch"`
	Target        *lineCommitRef      `json:"target"`
	Commit        *fixupCommit        `json:"commit"`
	Files         []wtsync.StagedFile `json:"files"`
	ByOwner       bool                `json:"byOwner"`
	// Tip is the line's tip as read, and Head the tip the run left.
	Tip        *string          `json:"tip"`
	Head       *string          `json:"head"`
	Commits    []ownedCommit    `json:"commits"`
	Unassigned []unassignedHunk `json:"unassigned"`
	Refusal    *string          `json:"refusal"`
}

type fixupCommit struct {
	// SHA is null for a dry run.
	SHA     *string `json:"sha"`
	Subject string  `json:"subject"`
}

// SyncFixup is wt sync fixup <rev>: it commits what is staged in the worktree
// the caller stands in as a fixup whose subject names rev, a commit of its
// line, and no other.
func SyncFixup(ctx *kit.Context, opts FixupOptions, w io.Writer) error {
	if opts.ByOwner {
		return syncByOwner(ctx, opts, w)
	}
	res := newFixupResult(opts)
	fold, err := writeFixup(ctx, opts, &res)
	if err != nil {
		return refuseFixup(w, opts, res, err)
	}
	if opts.JSON {
		return jsonout.WriteJSON(w, res)
	}
	if sha := res.Commit.SHA; sha != nil {
		fmt.Fprintf(w, "committed %s %s\n", git.ShortID(*sha, 7), kit.OneLine(res.Commit.Subject))
	} else {
		fmt.Fprintf(w, "would commit %s\n", kit.OneLine(res.Commit.Subject))
	}
	fmt.Fprintf(w, "  a fixup of %s\n", refLine(*res.Target))
	for _, f := range res.Files {
		fmt.Fprintf(w, "  %s %s\n", f.Status, f.Path)
	}
	if fold != "" && res.Commit.SHA != nil {
		fmt.Fprintf(w, "  nothing is folded yet: %s\n", fold)
	}
	return nil
}

// RefuseFixup reports err, which kept wt sync fixup from running at all, as
// SyncFixup reports a refusal.
func RefuseFixup(w io.Writer, opts FixupOptions, err error) error {
	return refuseFixup(w, opts, newFixupResult(opts), err)
}

func newFixupResult(opts FixupOptions) fixupResult {
	return fixupResult{Schema: 1, SchemaVersion: schema.VersionOf("sync-fixup"), Command: "sync fixup",
		DryRun: opts.DryRun, Files: []wtsync.StagedFile{}, ByOwner: opts.ByOwner,
		Commits: []ownedCommit{}, Unassigned: []unassignedHunk{}}
}

func refuseFixup(w io.Writer, opts FixupOptions, res fixupResult, refusal error) error {
	if opts.JSON {
		why := refusal.Error()
		res.Refusal = &why
		if err := jsonout.WriteJSON(w, res); err != nil {
			return errors.Join(refusal, err)
		}
	}
	return refusal
}

// fixupStart is the worktree a fixup is written in, with what either kind
// holds from its start: a signal's handling, and the run's lock unless
// opts.DryRun, which only reads it. A lock a dead process left is taken over.
// done lets go of both.
func fixupStart(ctx *kit.Context, opts FixupOptions) (wt repo.Worktree, guard *fixupGuard, done func(), err error) {
	if name := wtsync.IndexOverride(); name != "" {
		return wt, nil, nil, nothingCommitted(name + " is set: wt sync fixup commits the index of the worktree you stand in; unset it")
	}
	wt, err = standingWorktree(ctx)
	if err != nil {
		return wt, nil, nil, err
	}
	gitDir, err := wtsync.GitDir(wt.Path)
	if err != nil {
		return wt, nil, nil, err
	}
	// A signal ends the command from here on, with the locks let go; deferred
	// first, so it is the last thing to end.
	guard = &fixupGuard{}
	if opts.DryRun {
		held, err := wtsync.LockedForFixup(gitDir, time.Now())
		if err == nil && held != "" {
			err = nothingCommitted(held)
		}
		return wt, guard, func() {}, err
	}
	unwatch := guard.watch(os.Stdout, os.Stderr, opts)
	lock, err := wtsync.AcquireFixup(gitDir, time.Now())
	if err != nil {
		unwatch()
		return wt, nil, nil, nothingCommitted("locked: " + err.Error())
	}
	return wt, guard, func() {
		_ = lock.Release()
		unwatch()
	}, nil
}

func nothingCommitted(why string) error { return fmt.Errorf("%s; nothing is committed", why) }

// notMidOperation refuses a worktree git is in the middle of something in.
func notMidOperation(wtPath string) error {
	what, err := repo.OperationInProgress(wtPath)
	if err == nil && what != "" {
		err = nothingCommitted(fmt.Sprintf("%s is in the middle of a %s: finish or abort it first", wtPath, what))
	}
	return err
}

// foldHint is the command that folds line once a fixup is on it, "" when a
// run would not take it.
func foldHint(ctx *kit.Context, wt repo.Worktree, line wtsync.Line) string {
	if wt.IsMain {
		return ""
	}
	work := kit.WorktreeName(ctx, line.Branch, wt.Path)
	if len(line.Layers) == 0 {
		_, _, cfg, err := SyncDeclaration(ctx)
		if err != nil || cfg == nil {
			return ""
		}
		if why, err := layerlessRefusal(wt.Path, cfg, work, line, nil, false); err != nil || why != "" {
			return ""
		}
	}
	return foldCommand(work, nil, &StackLook{Autosquash: true}, false)
}

// writeFixup commits, unless opts.DryRun, and records in res what it learns on
// the way; a commit in res with an error is on the branch although git
// reported a failure. fold is the command that folds the line, "" when a run
// would not take it.
func writeFixup(ctx *kit.Context, opts FixupOptions, res *fixupResult) (fold string, err error) {
	nothing := nothingCommitted
	wt, guard, done, err := fixupStart(ctx, opts)
	if err != nil {
		return "", err
	}
	defer done()
	// Held from here to the commit, so nothing is staged, merged or switched
	// between the look at the worktree and the branch's move.
	var held *wtsync.HeldIndex
	index, locked := "", ""
	if opts.DryRun {
		locked, err = wtsync.IndexBlocked(wt.Path)
	} else if held, locked, err = wtsync.HoldIndex(wt.Path); held != nil {
		guard.index.Store(held)
		defer held.Release()
		index = held.Copy
	}
	if err != nil {
		return "", err
	}
	if locked != "" {
		return "", nothing(locked)
	}
	// Ahead of the branch: a rebase leaves none checked out.
	if err := notMidOperation(wt.Path); err != nil {
		return "", err
	}
	line, err := heldLine(ctx, wt)
	if err != nil {
		return "", nothing(err.Error())
	}
	res.Branch, res.Tip = &line.Branch, &line.Head
	files, why, err := wtsync.Staged(wt.Path, index)
	if err != nil {
		return "", err
	}
	if why != "" {
		return "", nothing(why)
	}
	res.Files = files
	i, err := onLine(wt.Path, line, opts.Rev)
	if err != nil {
		return "", nothing(err.Error())
	}
	subject, err := git.Run(ctx.Repo.MainRoot, "log", "-1", "--format=%s", line.Commits[i])
	if err != nil {
		return "", err
	}
	res.Target = &lineCommitRef{SHA: line.Commits[i], Subject: subject, Layer: line.LayerAt(i)}
	fixup, why, err := wtsync.FixupSubject(wt.Path, line.Commits, i)
	if err != nil {
		return "", err
	}
	if why != "" {
		return "", nothing(why)
	}
	fold = foldHint(ctx, wt, line)
	if opts.DryRun {
		res.Commit = &fixupCommit{Subject: fixup}
		return fold, nil
	}
	sha, err := wtsync.CommitStaged(wt.Path, held, line.Branch, line.Head, fixup, guard.proceed)
	if sha != "" {
		res.Commit, res.Head = &fixupCommit{SHA: &sha, Subject: fixup}, &sha
	}
	return fold, err
}

// fixupGuard is what a signal during a fixup needs: the index to let go of,
// and whether the branch was already being moved.
type fixupGuard struct {
	index      atomic.Pointer[wtsync.HeldIndex]
	publishing atomic.Bool
	caught     chan os.Signal
	// handoff asks the handler of --by-owner to put signals off.
	handoff chan chan struct{}
	// taking keeps that handler out while the index's lock is taken and told
	// to the guard.
	taking sync.Mutex
}

// holdIndex is wtsync.HoldIndex with the lock known to the signal handler from
// the moment it is there.
func (g *fixupGuard) holdIndex(wtPath string) (*wtsync.HeldIndex, string, error) {
	g.taking.Lock()
	defer g.taking.Unlock()
	held, why, err := wtsync.HoldIndex(wtPath)
	if held != nil {
		g.index.Store(held)
	}
	return held, why, err
}

// holdOff keeps a signal from ending a --by-owner run from here on: what
// follows makes two writes that belong together. A signal that came before ends
// the run instead, and holdOff does not return.
func (g *fixupGuard) holdOff() {
	held := make(chan struct{})
	g.handoff <- held
	<-held
}

// handle ends the command on a signal until holdOff, and drops those after it.
// The one handler takes both, so no signal falls between them with the locks
// held.
func (g *fixupGuard) handle(end func(os.Signal), done <-chan struct{}) {
	holding := false
	signalled := func(sig os.Signal) {
		if !holding {
			end(sig)
		}
	}
	queued := func() {
		select {
		case sig := <-g.caught:
			signalled(sig)
		default:
		}
	}
	for {
		select {
		case sig := <-g.caught:
			signalled(sig)
		case held := <-g.handoff:
			queued()
			holding = true
			close(held)
		case <-done:
			queued()
			return
		}
	}
}

// proceed is whether the branch may move: not after a signal.
func (g *fixupGuard) proceed() bool {
	if len(g.caught) > 0 {
		return false
	}
	g.publishing.Store(true)
	return true
}

// watch ends the command on Ctrl-C, SIGTERM or a hangup, as every sync verb
// ends: the git under way is killed, the index and the run's lock are let go,
// and --json still prints its object on out. The returned func ends the watch.
func (g *fixupGuard) watch(out, said io.Writer, opts FixupOptions) func() {
	g.caught = make(chan os.Signal, 1)
	signal.Notify(g.caught, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	cleanUp := func(w io.Writer) string {
		why := "interrupted; nothing is committed"
		if g.publishing.Load() {
			why = "interrupted while the branch was moving: look at it before trying again"
		}
		wtsync.CloseTempDirs()
		if index := g.index.Load(); index != nil {
			index.Release()
		}
		syncrun.OnInterrupt(w, wtsync.HeldLocks(), nil)
		// The error is the command's exit status, which the signal decides.
		_ = refuseFixup(out, opts, newFixupResult(opts), errors.New(why))
		return ""
	}
	if opts.ByOwner {
		// kit's watch cannot put a signal off, and ending it while the locks
		// are held may exit with them.
		g.handoff = make(chan chan struct{})
		done, ended := make(chan struct{}), make(chan struct{})
		go func() {
			defer close(ended)
			g.handle(func(sig os.Signal) {
				g.taking.Lock()
				git.Interrupt()
				cleanUp(said)
				os.Exit(128 + int(sig.(syscall.Signal)))
			}, done)
		}()
		return func() {
			close(done)
			<-ended
			signal.Stop(g.caught)
		}
	}
	stop := kit.WatchSignals(said, cleanUp)
	// kit watches no hangup, which would end wt with the locks left behind.
	hangup, done := make(chan os.Signal, 1), make(chan struct{})
	if !signal.Ignored(syscall.SIGHUP) {
		signal.Notify(hangup, syscall.SIGHUP)
	}
	go func() {
		select {
		case <-hangup:
			_ = syscall.Kill(os.Getpid(), syscall.SIGTERM)
		case <-done:
		}
	}()
	return func() {
		signal.Stop(hangup)
		close(done)
		stop()
		signal.Stop(g.caught)
	}
}
