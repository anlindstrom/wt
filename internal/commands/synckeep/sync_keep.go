// Package synckeep implements wt sync keep: a launchd job that keeps trunk
// and the worktrees current, and its runs. The state file, lock and job they
// share with wt sync and its doctor are in keepstate.
package synckeep

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/anlindstrom/wt/internal/agents"
	"github.com/anlindstrom/wt/internal/atomicfile"
	"github.com/anlindstrom/wt/internal/commands/kit"
	"github.com/anlindstrom/wt/internal/commands/synccmd"
	"github.com/anlindstrom/wt/internal/commands/synckeep/keepstate"
	"github.com/anlindstrom/wt/internal/commands/syncrun"
	"github.com/anlindstrom/wt/internal/git"
	"github.com/anlindstrom/wt/internal/repo"
)

// KeepOptions tunes Run for callers and tests.
type KeepOptions struct {
	// Every is the job's interval, for the next-run line. Zero keeps what
	// the state file records, or keepstate.KeepDefaultInterval.
	Every time.Duration
	// Push is syncrun.PushAlways or syncrun.PushNever: a keeper has nobody to ask.
	Push syncrun.PushMode
	// NoFFTrunk leaves local trunk where it is after the fetch, as the user
	// setting ff_trunk false does.
	NoFFTrunk bool
	// BeforeLock is a test's hook just before the pass lock is tried.
	BeforeLock func()
	syncrun.VerbOptions
}

// writeKeepState writes the state file whole, through a rename, so a reader
// never sees half of it. The next pass pushes what it says is unpushed.
func writeKeepState(path string, st keepstate.KeepState) error {
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	return atomicfile.WriteDurable(path, append(data, '\n'))
}

// keepLockGrace is how long a lock found held is tried again before it is
// another pass's: a look at the keeper (the overview, the status, the doctor)
// takes the lock for an instant to ask whether a pass holds it.
const keepLockGrace = 200 * time.Millisecond

// acquireKeepLock takes the pass lock, creating the file on a first pass.
// held is true when another pass has it, which is one that still holds it
// after keepLockGrace; the file is returned open, and
// keepstate.ReleaseKeepLock releases the lock.
func acquireKeepLock(gitDir string) (f *os.File, held bool, err error) {
	for deadline := time.Now().Add(keepLockGrace); ; time.Sleep(10 * time.Millisecond) {
		f, held, err = keepstate.TryKeepLock(gitDir, os.O_CREATE)
		if err != nil || !held || !time.Now().Before(deadline) {
			return f, held, err
		}
	}
}

// passRunning says that another pass holds the lock, with the pid and start
// the state file gives for it when it gives any.
func passRunning(gitDir, statePath string, now time.Time) string {
	st, _, err := keepstate.ReadKeepState(statePath)
	if err != nil || st.PID == 0 {
		return fmt.Sprintf("a keeper pass is already running (it holds %s)", filepath.Join(gitDir, keepstate.KeepLockName))
	}
	return fmt.Sprintf("a keeper pass is already running (pid %d since %s)", st.PID, keepstate.KeepClock(st.Started, now))
}

// Run is one unattended pass of the keeper: fetch trunk, and when
// its tip has moved since the last pass, rebase every ready worktree the way
// wt sync rebase --yes does, leaving alone any worktree with a session in it,
// and push what finished with nothing owed. Every pass is recorded in the
// log, as it happens, and in the state file. The error is what synccmd.SyncRebase's
// would be.
func Run(ctx *kit.Context, opts KeepOptions, w io.Writer) error {
	gitDir, logPath, statePath, err := keepstate.KeepPaths(ctx)
	if err != nil {
		return err
	}
	now := opts.Clock()
	if opts.BeforeLock != nil {
		opts.BeforeLock()
	}
	lock, held, err := acquireKeepLock(gitDir)
	if err != nil {
		return err
	}
	if held {
		return fmt.Errorf("%s; nothing rebased", passRunning(gitDir, statePath, now))
	}
	defer func() { _ = keepstate.ReleaseKeepLock(lock) }()
	// Read under the lock: what this pass writes back is what the pass
	// before it left, the pushes it owes included.
	st, _, err := keepstate.ReadKeepState(statePath)
	if err != nil {
		return err
	}
	pass := keepPass{ctx: ctx, opts: opts, w: w, now: now, logPath: logPath, unpushed: st.Unpushed}
	pass.store = func() error {
		st.Unpushed = pass.unpushed
		return writeKeepState(statePath, st)
	}
	// Signals from here on: the fetch is a git of its own, and a Ctrl-C or
	// a bootout during it has to take it down too. The run watches again
	// inside this, and its watch is the one a signal finds while it lasts.
	defer syncrun.WatchSignals(w, nil)()
	if opts.Every > 0 {
		st.Interval = keepstate.FmtEvery(opts.Every)
	} else if st.Interval == "" {
		st.Interval = keepstate.FmtEvery(keepstate.KeepDefaultInterval)
	}
	// The pid is a diagnostic for the status; the lock is what keeps passes
	// apart.
	st.PID, st.Started = os.Getpid(), now
	if err := writeKeepState(statePath, st); err != nil {
		return err
	}
	git.NeverSign()
	err = pass.run(st.TrunkSHA)
	st.Unpushed = pass.unpushed
	// Trunk is recorded only by a run that came off: a pass that failed on
	// something passing (a lock a person's run held, a fetch that timed out)
	// is tried again next interval, and trying again changes nothing a
	// finished rebase already settled. The problem goes only when a pass
	// ends with nothing owed and nothing left unpushed.
	switch {
	case err != nil:
		st.Problem, st.ProblemAt = pass.result, now
	case pass.ranRun:
		st.TrunkSHA = pass.after
	}
	if err == nil && pass.acted && len(pass.unpushed) == 0 {
		st.Problem, st.ProblemAt = "", time.Time{}
	}
	st.LastRun, st.NextRun = now, now.Add(st.IntervalOrDefault())
	st.Result = pass.result
	st.PID, st.Started = 0, time.Time{}
	if werr := writeKeepState(statePath, st); werr != nil && err == nil {
		err = werr
	}
	return err
}

// keepPass is one pass as it happens: trunk before and after the fetch, what
// the run came to, and the log it writes as it goes.
type keepPass struct {
	ctx     *kit.Context
	opts    KeepOptions
	w       io.Writer
	now     time.Time
	logPath string

	onto, before, after string
	result              string
	log                 *os.File
	facts               []string // the record's one-line facts, written at the end
	// unpushed is what is known to be unpushed: what earlier passes left, until
	// this one has read the branches again. store puts it on disk; unstored is
	// why it could not be before the run's pushes, and then none is made.
	unpushed []keepstate.UnpushedTarget
	store    func() error
	unstored error
	// held is why some of unpushed is not offered, by branch.
	held map[string]string
	// ranRun says the run itself happened, acted that the run or a retried push
	// did: a pass that found nothing to do has done nothing.
	ranRun, acted bool
}

// run fetches, compares and, when trunk moved, runs; then it offers every
// push an earlier pass left unpushed again. It sets result whatever
// happens, and returns what the caller's exit code is. The log is written
// as the pass goes: the record's header once trunk is known, the run's own
// output indented under it as it is printed, the facts at the end. A log
// that cannot be written fails the pass before anything moves, and one that
// cannot be finished fails it after: the log is the promise a background
// job keeps.
func (p *keepPass) run(recorded string) error {
	if err := p.openLog(); err != nil {
		p.result = "failed: cannot write the log: " + err.Error()
		return fmt.Errorf("cannot write the log %s: %w; nothing rebased", p.logPath, err)
	}
	err := p.pass(recorded)
	if lerr := p.closeLog(err); lerr != nil && err == nil {
		p.result = "failed: log: " + lerr.Error()
		err = fmt.Errorf("log: %w", lerr)
	}
	return err
}

// openLog rotates the log once it is past keepstate.KeepLogLimit (the file becomes
// .1, replacing the previous .1) and opens it for this pass.
func (p *keepPass) openLog() error {
	if info, err := os.Stat(p.logPath); err == nil && info.Size() > keepstate.KeepLogLimit {
		if err := os.Rename(p.logPath, p.logPath+".1"); err != nil {
			return err
		}
	}
	f, err := os.OpenFile(p.logPath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	p.log = f
	return nil
}

// closeLog ends the record with its facts and closes the file, returning
// the first write that did not reach the disk.
func (p *keepPass) closeLog(err error) error {
	var lines []string
	if p.acted {
		lines = p.facts
	}
	lines = append(lines, "result   "+p.result)
	if !p.acted && err == nil && p.result == "trunk unchanged" {
		// The one-line record: the header said it all.
		lines = nil
	}
	var werr error
	for _, l := range lines {
		if _, e := fmt.Fprintf(p.log, "  %s\n", l); e != nil && werr == nil {
			werr = e
		}
	}
	if e := p.log.Close(); e != nil && werr == nil {
		werr = e
	}
	return werr
}

// agents lists the sessions for the fast-forward of local trunk the way the
// run does: an unattended pass has to know, so no claude to ask is an error.
func (p *keepPass) agents() ([]agents.Agent, error) {
	if p.opts.Agents != nil {
		return p.opts.Agents, nil
	}
	return p.ctx.ListAgentsRequired()
}

// header writes the record's first line: the time, and trunk as the fetch
// found it.
func (p *keepPass) header(line string) {
	fmt.Fprintf(p.log, "%s  %s\n", p.now.Format("2006-01-02 15:04:05"), line)
}

func (p *keepPass) pass(recorded string) error {
	ctx := p.ctx
	p.onto = repo.OriginRef(ctx.Config.MainBranch).Short()
	if _, before, err := synccmd.TrunkTip(ctx); err == nil {
		p.before = before
	}
	p.after = p.before
	// Trunk, and the own remote of every worktree's branch: a pass takes
	// every ready one.
	own, err := syncrun.FetchRemotes(ctx, kit.NetworkTimeout, syncrun.OwnCandidates(ctx, nil))
	if err != nil {
		p.header(p.onto)
		p.result = "failed: fetch: " + kit.FetchReason(err)
		return fmt.Errorf("fetch: %w", err)
	}
	_, after, err := synccmd.TrunkTip(ctx)
	if err != nil {
		p.header(p.onto)
		p.result = "failed: " + err.Error()
		return err
	}
	p.after = after
	// Local trunk follows every fetch, whether or not trunk moved since the
	// last pass: one that was held back then may go now.
	trunkLine := syncrun.SyncLocalTrunk(ctx, after, syncrun.TrunkSyncOptions{Apply: true,
		OptedOut: p.opts.NoFFTrunk || !ctx.UserConfig().FFTrunk,
		Agents:   p.agents}).Line()
	noteTrunk := func() {
		if trunkLine != "" {
			fmt.Fprintln(p.w, trunkLine)
			fmt.Fprintf(p.log, "  %s\n", trunkLine)
		}
	}
	retry, err := p.lookAgain(nil)
	if err != nil {
		p.header(p.onto)
		p.result = "failed: " + err.Error()
		return err
	}
	if after == recorded && len(p.unpushed) == 0 {
		p.result = "trunk unchanged"
		p.header(fmt.Sprintf("%s %s unchanged; nothing to do", p.onto, git.ShortID(after, 7)))
		fmt.Fprintf(p.w, "wt sync keep once  %s %s unchanged; nothing to do\n", p.onto, git.ShortID(after, 7))
		noteTrunk()
		return nil
	}
	p.acted = true
	// Everything the run and the pushes print goes to the log as it is
	// printed, indented under the header, so an interrupt leaves what
	// happened up to it and the way back on disk.
	w := io.MultiWriter(p.w, &indentWriter{w: p.log, prefix: "    ", atStart: true})
	defer syncrun.WatchSignals(w, nil)()
	r := &synccmd.RunPlan{}
	var rerr error
	if after == recorded {
		p.header(fmt.Sprintf("%s %s unchanged", p.onto, git.ShortID(after, 7)))
		fmt.Fprintf(p.w, "wt sync keep once  %s %s unchanged; %s to retry\n", p.onto, git.ShortID(after, 7), kit.Count(len(retry), "push", "pushes"))
		noteTrunk()
	} else {
		p.header(fmt.Sprintf("%s %s → %s", p.onto, git.ShortID(p.before, 7), git.ShortID(after, 7)))
		fmt.Fprintf(p.w, "wt sync keep once  %s %s → %s (fetched)\n", p.onto, git.ShortID(p.before, 7), git.ShortID(after, 7))
		noteTrunk()
		ropts := synccmd.RunOptions{NoFetch: true, Unattended: true, Own: own, VerbOptions: p.opts.VerbOptions, PushOptions: syncrun.PushOptions{Push: p.opts.Push}}
		ropts.Confirm = nil
		ropts.RecordPushes = p.recordPushes
		// An unattended pass has to know who is in a worktree: no claude to
		// ask is not nobody there, it is not knowing, and nothing moves.
		if ropts.Agents == nil {
			listed, aerr := ctx.ListAgentsRequired()
			if aerr != nil {
				rerr = fmt.Errorf("cannot list agent sessions (%w); an unattended pass needs them, nothing rebased", aerr)
				fmt.Fprintln(w, rerr.Error())
			}
			ropts.Agents = listed
			if ropts.Relist == nil {
				ropts.Relist = ctx.ListAgentsRequired
			}
		}
		if rerr == nil {
			r, rerr = synccmd.RunSync(ctx, nil, ropts, w)
			p.ranRun = true
		}
	}
	var failed []string
	if p.ranRun {
		// The run moves branches too. One it rebased again is pushed as its own, not
		// as an earlier pass's; the rest of what was left unpushed is offered again.
		if retry, err = p.lookAgain(r.Pushable); err != nil {
			failed = append(failed, "what earlier passes left (not pushed: "+err.Error()+")")
		}
	}
	for _, u := range p.unpushed {
		if why := p.held[u.Branch]; why != "" {
			fmt.Fprintf(w, "  %s not pushed: %s\n", u.Branch, why)
		}
	}
	var retried []syncrun.PushTarget
	if p.unstored == nil {
		targets := make([]syncrun.PushTarget, len(retry))
		for i, u := range retry {
			targets[i] = u.Target()
		}
		var notPushed []string
		var perr error
		if retried, notPushed, perr = syncrun.OfferPush(ctx, w, p.opts.Push, syncrun.PushOptions{}, targets); perr != nil {
			rerr = perr
		}
		failed = append(failed, notPushed...)
	}
	pushed := append(slices.Clone(r.Pushed), retried...)
	p.unpushed = slices.DeleteFunc(p.unpushed, func(u keepstate.UnpushedTarget) bool { return syncrun.HasBranch(pushed, u.Branch) })
	// A push that did not come off is named with the command that does it
	// by hand, in the log too, while the branch is where the run left it; --no-push
	// has syncrun.OfferPush print it already.
	if p.opts.Push == syncrun.PushAlways || p.unstored != nil {
		for _, u := range p.unpushed {
			if p.held[u.Branch] != "" {
				continue
			}
			to := syncrun.PushOf(ctx, u.Target())
			// The push that was tried has named one with nowhere to go, with why.
			if _, moved := syncrun.NotAtTip(ctx, u.Target()); moved == "" && (to.Remote != "" || p.unstored != nil) {
				fmt.Fprintln(w, syncrun.PushLine(u.Target(), to))
			}
		}
	}
	rerr = withPushFailures(rerr, failed)
	var pushedWorks, unpushedWorks []string
	for _, t := range pushed {
		pushedWorks = append(pushedWorks, t.Work)
	}
	for _, u := range p.unpushed {
		unpushedWorks = append(unpushedWorks, u.Work)
	}
	p.facts = []string{
		"rebased  " + orNone(r.Rebased),
		"pushed   " + orNone(pushedWorks),
		"left     " + orNone(r.Left),
		"unpushed " + orNone(unpushedWorks),
	}
	if len(r.Forwarded) > 0 {
		p.facts = append(p.facts, "fast-forwarded "+orNone(r.Forwarded))
	}
	switch {
	case rerr != nil:
		p.result = "failed: " + rerr.Error()
	case !p.ranRun:
		p.result = fmt.Sprintf("trunk unchanged, pushed %d", len(pushed))
	case len(r.Rebased) == 0:
		p.result = fmt.Sprintf("nothing to rebase, left %d", len(r.Left))
		if len(pushed) > 0 {
			p.result += fmt.Sprintf(", pushed %d", len(pushed))
		}
	default:
		p.result = fmt.Sprintf("rebased %d, pushed %d, left %d", len(r.Rebased), len(pushed), len(r.Left))
	}
	if rerr == nil && len(r.Forwarded) > 0 {
		p.result += fmt.Sprintf(", fast-forwarded %d", len(r.Forwarded))
	}
	if rerr == nil && len(p.unpushed) > 0 {
		p.result += fmt.Sprintf(", unpushed %d", len(p.unpushed))
	}
	fmt.Fprintf(p.w, "kept: %s · log %s\n", p.result, p.logPath)
	return rerr
}

// recordPushes is synccmd.RunOptions.RecordPushes: targets go on disk as unpushed
// beside what earlier passes left, so that a pass killed from here on leaves them
// to the next one.
func (p *keepPass) recordPushes(targets []syncrun.PushTarget) error {
	var unpushed []keepstate.UnpushedTarget
	for _, t := range targets {
		unpushed = append(unpushed, keepstate.UnpushedTarget{Work: t.Work, Branch: t.Branch, Path: t.Path, Tip: t.Tip})
	}
	for _, u := range p.unpushed {
		if !syncrun.HasBranch(targets, u.Branch) {
			unpushed = append(unpushed, u)
		}
	}
	p.unpushed = unpushed
	p.unstored = p.store()
	return p.unstored
}

// indentWriter puts prefix at the start of every non-empty line it writes
// through, unbuffered, so what reaches it reaches the file at once.
type indentWriter struct {
	w       io.Writer
	prefix  string
	atStart bool
}

func (iw *indentWriter) Write(p []byte) (int, error) {
	var b bytes.Buffer
	for _, c := range p {
		if iw.atStart && c != '\n' {
			b.WriteString(iw.prefix)
		}
		b.WriteByte(c)
		iw.atStart = c == '\n'
	}
	if _, err := iw.w.Write(b.Bytes()); err != nil {
		return 0, err
	}
	return len(p), nil
}

// lookAgain reads the branches of unpushed again, but for the run's own, and drops
// those that are no longer the keeper's to push. It returns the ones to offer: the
// rest stay on record, and held says why. On an error that is all of them.
func (p *keepPass) lookAgain(own []syncrun.PushTarget) (offer []keepstate.UnpushedTarget, err error) {
	var kept, prev []keepstate.UnpushedTarget
	for _, u := range p.unpushed {
		if syncrun.HasBranch(own, u.Branch) {
			kept = append(kept, u)
		} else {
			prev = append(prev, u)
		}
	}
	still, held, err := stillUnpushed(p.ctx.Repo, p.after, prev)
	if err != nil {
		p.held = map[string]string{}
		for _, u := range prev {
			p.held[u.Branch] = "where it is now could not be read: " + err.Error()
		}
		return nil, err
	}
	p.unpushed, p.held = append(kept, still...), held
	return slices.DeleteFunc(slices.Clone(still), func(u keepstate.UnpushedTarget) bool { return held[u.Branch] != "" }), nil
}

// stillUnpushed is the part of prev that is still the keeper's to push, each at the
// worktree it is in now. One is done with when origin's branch is at its tip, or when
// origin has no such branch and trunk has the tip: it was merged and deleted. A branch
// that moved, or whose worktree is gone, is somebody's now. One that cannot be read
// stays: nothing says it is not the keeper's. held is why one that stays is not to be
// pushed yet, by branch.
func stillUnpushed(r *repo.Repo, trunk string, prev []keepstate.UnpushedTarget) (still []keepstate.UnpushedTarget, held map[string]string, err error) {
	worktrees, err := r.Worktrees()
	if err != nil {
		return nil, nil, err
	}
	common, err := git.CommonDir(r.MainRoot)
	if err != nil {
		return nil, nil, err
	}
	held = map[string]string{}
	for _, u := range prev {
		wt, on := worktrees.ByBranch(u.Branch)
		if !on {
			var there bool
			if wt, there = worktrees.ByPath(u.Path); !there {
				continue
			}
		}
		u.Path = wt.Path
		// git lists a worktree until it is pruned, whatever has taken its place.
		if _, err := os.Stat(filepath.Join(u.Path, ".git")); errors.Is(err, os.ErrNotExist) {
			continue
		}
		if its, err := git.CommonDir(u.Path); err == nil && its != common {
			continue
		}
		head, ok, unread := git.Resolve(r.MainRoot, "refs/heads/"+u.Branch)
		if unread == nil && (!ok || head != u.Tip) {
			continue
		}
		remote, onOrigin, err := git.Resolve(r.MainRoot, "refs/remotes/origin/"+u.Branch)
		merged := false
		if err == nil && !onOrigin {
			merged, err = git.IsAncestor(git.Opts{Dir: r.MainRoot}, u.Tip, trunk)
		}
		if err == nil && (merged || remote == u.Tip) {
			continue
		}
		switch {
		case unread != nil:
			held[u.Branch] = "its tip could not be read: " + unread.Error()
		case err != nil:
			held[u.Branch] = "whether origin has it already could not be read: " + err.Error()
		case !on || wt.Rebasing:
			// A push runs in the worktree, and its hooks look at the files there.
			held[u.Branch] = "its worktree, " + u.Path + ", has something else checked out"
		}
		still = append(still, u)
	}
	return still, held, nil
}

// withPushFailures adds the retried pushes that failed to the run's error,
// in the not-completed form the run uses, so the exit code and the problem
// name them.
func withPushFailures(rerr error, failed []string) error {
	if len(failed) == 0 {
		return rerr
	}
	if rerr == nil {
		return errors.New("not completed: " + strings.Join(failed, ", "))
	}
	if rest, ok := strings.CutPrefix(rerr.Error(), "not completed: "); ok {
		return errors.New("not completed: " + rest + ", " + strings.Join(failed, ", "))
	}
	return fmt.Errorf("%w; not completed: %s", rerr, strings.Join(failed, ", "))
}

func orNone(items []string) string {
	if len(items) == 0 {
		return "none"
	}
	return strings.Join(items, " · ")
}

// Status prints whether a keeper is installed, its interval, what
// the last pass did and when the next one is.
func Status(ctx *kit.Context, now time.Time, w io.Writer) error {
	k, err := keepstate.Keeper(ctx, true)
	if err != nil {
		return err
	}
	switch {
	case !k.Launchd:
		fmt.Fprintln(w, "keeper   no launchd on this platform; run wt sync keep once from cron")
	case k.Installed && k.Loaded:
		fmt.Fprintf(w, "keeper   installed, every %s, loaded · %s\n", keepstate.FmtEvery(k.St.IntervalOrDefault()), k.PlistPath)
	case k.Installed:
		fmt.Fprintf(w, "keeper   installed but not loaded · %s · wt sync keep stop, then start\n", k.PlistPath)
	case k.Loaded:
		fmt.Fprintf(w, "keeper   loaded but its plist is gone · wt sync keep stop, then start\n")
	case k.St.Job != "":
		fmt.Fprintln(w, "keeper   stopped · wt sync keep start")
	default:
		fmt.Fprintln(w, "keeper   not installed · wt sync keep start")
	}
	st := k.St
	// The lock says whether a pass is running; the pid in the json is what
	// the running one, or the interrupted one, was.
	switch {
	case k.Running && st.PID != 0:
		fmt.Fprintf(w, "pass     running, pid %d since %s\n", st.PID, keepstate.KeepClock(st.Started, now))
	case k.Running:
		fmt.Fprintln(w, "pass     running")
	case st.PID != 0:
		fmt.Fprintf(w, "pass     interrupted at %s (pid %d); the next one goes ahead\n", keepstate.KeepClock(st.Started, now), st.PID)
	}
	if st.LastRun.IsZero() {
		fmt.Fprintln(w, "last     never")
	} else {
		fmt.Fprintf(w, "last     %s  %s\n", keepstate.KeepClock(st.LastRun, now), st.Result)
	}
	if st.Problem != "" {
		fmt.Fprintf(w, "problem  since %s: %s\n", keepstate.KeepClock(st.ProblemAt, now), st.Problem)
	}
	if works := st.UnpushedWorks(); works != "" {
		fmt.Fprintf(w, "unpushed %s\n", works)
	}
	if k.Installed && !st.NextRun.IsZero() {
		overdue := ""
		if now.After(st.NextRun.Add(st.IntervalOrDefault())) {
			overdue = " (overdue)"
		}
		fmt.Fprintf(w, "next     %s%s\n", keepstate.KeepClock(st.NextRun, now), overdue)
	}
	if k.Kept {
		fmt.Fprintf(w, "log      %s\n", k.LogPath)
	}
	return nil
}
