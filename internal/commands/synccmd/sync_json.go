package synccmd

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/anlindstrom/wt/internal/agents"
	"github.com/anlindstrom/wt/internal/commands/kit"
	"github.com/anlindstrom/wt/internal/commands/syncrun"
	"github.com/anlindstrom/wt/internal/config"
	"github.com/anlindstrom/wt/internal/git"
	"github.com/anlindstrom/wt/internal/jsonout"
	"github.com/anlindstrom/wt/internal/repo"
	"github.com/anlindstrom/wt/internal/reposel"
	"github.com/anlindstrom/wt/internal/wtsync"
	"github.com/anlindstrom/wt/schema"
)

// The groups wt sync --json files a worktree under: the overview's three,
// and current, which the human overview leaves out.
const (
	GroupReady    = "ready"
	GroupNeedsYou = "needsYou"
	GroupSkipped  = "skipped"
	GroupCurrent  = "current"
)

// What wt sync rebase <work> would do with a worktree, wtsync.Preflight's
// verdict.
const (
	VerdictProceed = "proceed"
	VerdictSkip    = "skip"
	VerdictRefuse  = "refuse"
)

// SyncOverview is the one object wt sync --json prints for a repository:
// every worktree, filed as the overview files it.
type SyncOverview struct {
	Schema        int     `json:"schema"`
	SchemaVersion string  `json:"schemaVersion"`
	Command       string  `json:"command"`
	Repo          string  `json:"repo"`
	Name          string  `json:"name"`
	Trunk         *string `json:"trunk"`
	TrunkSource   *string `json:"trunkSource"`
	TrunkRef      *string `json:"trunkRef"`
	Onto          *string `json:"onto"`
	// Target is what onto is: trunk, or the ref --onto names.
	Target        *syncrun.RunTarget `json:"target"`
	Fetched       bool               `json:"fetched"`
	FetchError    *string            `json:"fetchError"`
	Declared      bool               `json:"declared"`
	Token         *string            `json:"token"`
	Error         *string            `json:"error"`
	SessionsError *string            `json:"sessionsError"`
	// EachCommitDeclared is the each_commit checks trunk declares.
	EachCommitDeclared []DeclaredStep `json:"eachCommitDeclared"`
	// Needs is every need a declared step has, and what its probe said.
	Needs     []NeedProbe        `json:"needs"`
	Worktrees []OverviewWorktree `json:"worktrees"`
	// Stack is the stack held on the line of the worktree --stack named,
	// null without --stack.
	Stack *syncrun.Stack `json:"stack"`
	// Fold is, for --stack --autosquash with no --onto, the fold a run makes
	// in place; null for any other look.
	Fold *FoldLook `json:"fold"`
}

// NeedProbe is one need and its probe's answer: probed only when a step
// with the need would run for some worktree of the overview.
type NeedProbe struct {
	Need   string  `json:"need"`
	Probed bool    `json:"probed"`
	OK     bool    `json:"ok"`
	Error  *string `json:"error"`
}

// CheckCommit is one commit a run would check.
type CheckCommit struct {
	Commit  string `json:"commit"`
	Subject string `json:"subject"`
}

// OverviewWorktree is one worktree of the overview.
type OverviewWorktree struct {
	Work       string            `json:"work"`
	Branch     *string           `json:"branch"`
	Path       string            `json:"path"`
	Group      string            `json:"group"`
	Class      string            `json:"class"`
	Verified   bool              `json:"verified"`
	Verdict    string            `json:"verdict"`
	Runnable   bool              `json:"runnable"`
	Reason     *string           `json:"reason"`
	Behind     int               `json:"behind"`
	Ahead      int               `json:"ahead"`
	Dirty      bool              `json:"dirty"`
	HandedOver bool              `json:"handedOver"`
	PlanFile   *string           `json:"planFile"`
	Sessions   []PlanSession     `json:"sessions"`
	Stack      []PlanStackMember `json:"stack"`
	Stops      []OverviewStop    `json:"stops"`
	// LikelyStops are the commits after the first stop that is yours that
	// change a file trunk changed: guessed from the overlap, not simulated.
	LikelyStops []OverviewLikelyStop `json:"likelyStops"`
	// ReworkedOnTrunk are the replayed commits trunk carries under the same
	// subject and author.
	ReworkedOnTrunk []OverviewReworked `json:"reworkedOnTrunk"`
	Strategies      []string           `json:"strategies"`
	// DeferredDeclared is the repository's, the same on every worktree.
	DeferredDeclared []DeclaredStep `json:"deferredDeclared"`
	// Checks is how many commits a run would check, CheckCommits which.
	Checks       int               `json:"checks"`
	CheckCommits []CheckCommit     `json:"checkCommits"`
	Notes        []string          `json:"notes"`
	Error        *string           `json:"error"`
	OwnRemote    syncrun.OwnRemote `json:"ownRemote"`
}

// DeclaredStep is one deferred step .wt-sync.yaml on trunk declares, as a
// plan reports it before any rebase: Step is its run line, the string a
// result's deferred[].step carries, and Paths its gate. A step with no paths
// runs after every finished rebase; one with paths only when the rebase
// changed one of them, which nothing knows until the rebase is done.
type DeclaredStep struct {
	Step  string   `json:"step"`
	Paths []string `json:"paths"`
	Needs []string `json:"needs"`
}

// declaredSteps is cfg's deferred steps for --json, in the declared order;
// none for a trunk that declares nothing, which a nil cfg is.
func declaredSteps(cfg *wtsync.Config) []DeclaredStep {
	steps := []DeclaredStep{}
	if cfg == nil {
		return steps
	}
	for _, d := range cfg.Defer {
		steps = append(steps, DeclaredStep{Step: d.Run, Paths: append([]string{}, d.Paths...), Needs: append([]string{}, d.Needs...)})
	}
	return steps
}

// OverviewStop is one stop the simulated rebase reached.
type OverviewStop struct {
	Index    int            `json:"index"`
	Total    int            `json:"total"`
	Commit   *string        `json:"commit"`
	Subject  string         `json:"subject"`
	Resolved bool           `json:"resolved"`
	Yours    bool           `json:"yours"`
	Files    []OverviewFile `json:"files"`
}

// OverviewLikelyStop is a commit the replay did not reach that changes a file
// trunk changed.
type OverviewLikelyStop struct {
	Index   int      `json:"index"`
	Total   int      `json:"total"`
	Commit  string   `json:"commit"`
	Subject string   `json:"subject"`
	Paths   []string `json:"paths"`
}

// OverviewReworked is a replayed commit with the subject and author of a
// commit on trunk.
type OverviewReworked struct {
	Index        int    `json:"index"`
	Total        int    `json:"total"`
	Commit       string `json:"commit"`
	Subject      string `json:"subject"`
	TrunkCommit  string `json:"trunkCommit"`
	TrunkSubject string `json:"trunkSubject"`
}

// OverviewFile is one conflicted file at a stop.
type OverviewFile struct {
	Path     string  `json:"path"`
	Resolved bool    `json:"resolved"`
	Strategy *string `json:"strategy"`
	Note     *string `json:"note"`
}

// SyncJSON writes wt sync --json: the overview of one repository as one
// object. Like the overview it fetches trunk unless opts.NoFetch, and
// writes nothing else. A trunk that is not there is the object's error, and
// the returned one.
func SyncJSON(ctx *kit.Context, opts SyncOptions, w io.Writer) error {
	defer syncrun.WatchSignals(os.Stderr, nil)()
	o, outcome := overviewOf(ctx, opts)
	if err := jsonout.WriteJSON(w, o); err != nil {
		return err
	}
	if outcome != nil {
		return outcome
	}
	if o.Error != nil {
		return fmt.Errorf("%s", *o.Error)
	}
	return nil
}

// SyncAllJSON writes wt sync --json with --all, --roots or --profile: an
// array of one overview object per repository, in the selection's order. A
// repository that could not be read is an object with its error, and the
// returned error names every one.
func SyncAllJSON(u *config.User, sel reposel.Selection, opts SyncOptions, w io.Writer) error {
	set, err := reposel.Select(u, sel)
	if err != nil {
		return err
	}
	defer syncrun.WatchSignals(os.Stderr, nil)()
	out := reposel.Each(set.Repos, reposel.Parallelism, func(t reposel.Target) SyncOverview {
		if t.Problem == "" {
			ctx, err := kit.Open(t.Path, io.Discard)
			if err == nil {
				return OverviewOf(ctx, opts)
			}
			t.Problem = err.Error()
		}
		o := newOverview(t.Name, t.Path)
		o.Error = jsonout.Strp(t.Problem)
		return o
	})
	if out == nil {
		out = []SyncOverview{}
	}
	if err := jsonout.WriteJSON(w, out); err != nil {
		return err
	}
	var failed []string
	for _, o := range out {
		if o.Error != nil {
			failed = append(failed, o.Name)
		}
	}
	if len(failed) > 0 {
		return fmt.Errorf("%d of %s failed: %s", len(failed), kit.Count(len(out), "repository", "repositories"), strings.Join(failed, ", "))
	}
	return nil
}

func newOverview(name, mainRoot string) SyncOverview {
	return SyncOverview{Schema: schema.MajorOf("sync"), SchemaVersion: schema.VersionOf("sync"), Command: "sync",
		Repo: mainRoot, Name: name, EachCommitDeclared: []DeclaredStep{}, Needs: []NeedProbe{}, Worktrees: []OverviewWorktree{}, Stack: nil}
}

// OverviewOf is what wt sync would print for ctx's repository, as data.
func OverviewOf(ctx *kit.Context, opts SyncOptions) SyncOverview {
	o, _ := overviewOf(ctx, opts)
	return o
}

// overviewOf is OverviewOf with the status a look that replays checks ends
// with, which the object's error alone does not say; nil for any other look.
func overviewOf(ctx *kit.Context, opts SyncOptions) (o SyncOverview, outcome error) {
	opts.NoFetch = opts.NoFetch || opts.Stack.replaysChecks()
	o = newOverview(ctx.Repo.Name, ctx.Repo.MainRoot)
	if err := ctx.NoTrunk(); err != nil {
		o.Error = jsonout.Strp(err.Error())
		return o, nil
	}
	trunk := ctx.Config.MainBranch
	if opts.Stack.replaysChecks() {
		if err := tempOutside(ctx); err != nil {
			o.Error = jsonout.Strp(err.Error())
			return o, nil
		}
	}
	o.Trunk, o.TrunkRef, o.TrunkSource = jsonout.Strp(trunk), jsonout.Strp("origin/"+trunk), ctx.TrunkSource()
	if opts.Upstream != "" && opts.Onto == "" {
		o.Error = jsonout.Strp("--upstream needs --onto: it says where the commits rebased onto --onto's ref start")
		return o, nil
	}
	// Trunk, and with it the own remote of every worktree's branch. One
	// that could not be fetched is as last fetched, which its
	// ownRemote.fetched says, and its row says why.
	var own *wtsync.Own
	if opts.NoFetch {
		own = wtsync.ReadOwnOrUnknown(ctx.Repo.MainRoot, trunk)
	} else {
		var branches []string
		if all, err := ctx.Repo.Worktrees(); err == nil {
			branches = syncrun.WorktreeBranches(all)
		}
		var err error
		if own, err = syncrun.FetchRemotes(ctx, syncFetchTimeout, branches); err != nil {
			o.FetchError = jsonout.Strp(kit.FetchReason(err))
		} else {
			o.Fetched = true
		}
	}
	// One trunk commit for the whole overview, the declaration read from it
	// too, as a run reads it: a fetch landing meanwhile cannot mix two.
	_, sha, err := TrunkTip(ctx)
	if err != nil {
		o.Error = jsonout.Strp(err.Error())
		return o, nil
	}
	cfg, err := wtsync.LoadFromRef(ctx.Repo.MainRoot, sha)
	switch {
	case errors.Is(err, wtsync.ErrUndeclared):
		cfg = nil
	case err != nil:
		o.Error = jsonout.Strp(err.Error())
		return o, nil
	}
	o.Declared = cfg != nil
	if opts.Onto == "" {
		o.Onto, o.Target = jsonout.Strp(sha), &syncrun.RunTarget{Ref: "origin/" + trunk, Trunk: true}
	}
	var target *OntoTarget
	if opts.Onto != "" {
		if src, remote, err := remoteSource(ctx, opts.Onto); remote && !opts.NoFetch {
			if err != nil {
				o.Error = jsonout.Strp(err.Error())
				return o, nil
			}
			if err := fetchOnto(ctx, src, syncFetchTimeout); err != nil {
				o.FetchError, o.Fetched = jsonout.Strp(kit.FetchReason(err)), false
			}
		}
		t, err := resolveOnto(ctx, opts.Onto, opts.Upstream)
		if err != nil {
			o.Error = jsonout.Strp(err.Error())
			return o, nil
		}
		target = &t
		o.Onto, o.Target = jsonout.Strp(t.SHA), &syncrun.RunTarget{Ref: t.Ref, Upstream: jsonout.Strp(t.Upstream)}
	}
	listed, err := ctx.ListAgents()
	if err != nil {
		o.SessionsError = jsonout.Strp(err.Error())
	}
	var sv Survey
	if target != nil {
		sv, err = SurveyOnto(ctx, opts.Work, *target, sha, cfg, listed, own)
	} else {
		sv, err = SurveyRepo(ctx, sha, cfg, listed, own)
	}
	if err != nil {
		o.Error = jsonout.Strp(err.Error())
		return o, nil
	}
	o.Worktrees = sv.Rows
	o.EachCommitDeclared = eachCommitSteps(cfg)
	prober := opts.prober(cfg)
	// A look that replays checks needs what its own run needs, and no more.
	// The rows' needs are probed once the fold is known not to be refused for
	// something that needs no probe.
	refusedEarly := false
	if !opts.Stack.replaysChecks() {
		defer func() {
			dues := sv.dues
			if refusedEarly {
				dues = nil
			}
			o.Needs = needProbes(cfg, dues, prober)
		}()
	}
	if o.Token, err = sv.Token(ctx, trunk, sha); err != nil {
		o.Error = jsonout.Strp(err.Error())
	}
	if opts.Stack != nil {
		base := sha
		if target != nil {
			base = target.cutoff()
		}
		looked, lerr := stackLookAt(ctx, base, sha, cfg, target, opts.Stack, listed, lookProgress{})
		o.Stack = looked.stack
		if lerr != nil {
			// The fold failed before its needs: nothing is probed for it.
			refusedEarly = true
			o.Error = jsonout.Strp(lerr.Error())
		} else if opts.Stack.Autosquash {
			if o.Fold, err = foldLookFor(ctx.Repo.MainRoot, cfg, looked, target, opts.Stack.Alone || opts.Alone); err != nil {
				o.Error = jsonout.Strp(err.Error())
				return o, nil
			}
			if o.Fold != nil {
				o.Fold.look, o.Fold.forks = opts.Stack, wtsync.ForkPoints(looked.sides)
			} else if opts.Stack.replaysChecks() {
				usage := noMoveUsage()
				o.Error = jsonout.Strp(usage.Error())
				return o, usage
			} else if why, err := layerlessRefusal(lineDir(ctx.Repo.MainRoot, o.Stack), cfg, looked.work, looked.line, target, true); err != nil || why != "" {
				// A fold onto a target with no move has no fold object to
				// hold it.
				if err != nil {
					why = err.Error()
				}
				o.Error = jsonout.Strp(why)
				refusedEarly = len(o.Stack.Layers) == 0
				return o, nil
			}
			due, early, err := refuseFoldLook(ctx, opts, sha, cfg, o.Stack, target, sv, listed, own, prober, o.Fold)
			refusedEarly = early && len(o.Stack.Layers) == 0
			if err != nil {
				o.Error = jsonout.Strp(err.Error())
			} else if opts.Stack.replaysChecks() {
				o.Needs = dueNeeds(cfg, due, prober)
				answered, _ := probedNeeds(prober, due)
				outcome = replayJSON(ctx, &o, opts, sha, cfg, target, answered)
			}
			// A reorder's run is bound to the move shown, not to the
			// overview.
			if fl := o.Fold; err == nil && fl != nil && fl.reordered != nil {
				token, terr := reorderToken(ctx, trunk, sha, looked.line, looked.sides, syncrun.OwnStateOf(own, looked.line.Branch), fl.reordered)
				if terr != nil {
					o.Error = jsonout.Strp(terr.Error())
				}
				o.Token = jsonout.Strp(token)
			}
		}
	}
	return o, outcome
}

// replayJSON replays the checks of the fold o shows, for its fold object.
func replayJSON(ctx *kit.Context, o *SyncOverview, opts SyncOptions, trunkSHA string, cfg *wtsync.Config, target *OntoTarget, answered []string) error {
	wt, err := kit.LocateBranch(ctx, opts.Stack.Work)
	if err != nil {
		o.Error = jsonout.Strp(err.Error())
		return err
	}
	_, why, outcome := replayChecks(os.Stderr, opts.Progress, wt.Path, trunkSHA, cfg, o.Stack, target, answered, o.Fold)
	if why != "" {
		o.Error = jsonout.Strp(why)
	}
	return outcome
}

// refuseFoldLook puts on fl why the run refuses the fold's worktree: the
// run's verdict, which for a fold in place is not the survey's, as it never
// meets trunk. The rows and the token stay the survey's.
func refuseFoldLook(ctx *kit.Context, opts SyncOptions, trunkSHA string, cfg *wtsync.Config, s *syncrun.Stack, target *OntoTarget, sv Survey, listed []agents.Agent, own *wtsync.Own, prober *syncrun.Prober, fl *FoldLook) (due wtsync.Due, early bool, err error) {
	if fl == nil {
		return due, false, nil
	}
	wt, err := kit.LocateBranch(ctx, opts.Stack.Work)
	if err != nil {
		return due, false, err
	}
	a, ok := sv.assessed[wt.Branch]
	if target == nil || !ok {
		a = wtsync.AssessTo(ctx.Repo.MainRoot, wtsync.Target{Onto: trunkSHA, InPlace: true}, cfg, wt, listed, syncrun.OwnStateOf(own, wt.Branch))
	}
	why := cmp.Or(layerlessFoldRefusal(s, fl), stackRefusal(cfg, s, a))
	if why == "" && fl.Refusal == nil {
		if why, err = lockedOut(wt.Path); err != nil {
			return due, false, err
		}
	}
	early = why != "" || fl.Refusal != nil
	if !early {
		if due, _, _, err = foldDue(ctx.Repo.MainRoot, wt.Path, cfg, s, target, fl); err != nil {
			return due, false, err
		}
		why = needRefusal(prober, due)
	}
	if why != "" {
		fl.refuseAllowed(why, divergedOnly(a))
	}
	return due, early, nil
}

// Survey is every worktree of a repository assessed against one trunk
// commit, as the overview reports them: what wt sync --json prints, and what
// a run's --expect recomputes.
type Survey struct {
	worktrees   []repo.Worktree
	assessments []wtsync.Assessment
	parents     map[string]string
	ambiguous   map[string][]string
	assessed    map[string]wtsync.Assessment
	// dues is what of the declared steps may run for each row.
	dues []wtsync.Due
	Rows []OverviewWorktree
	// divergedOnly is the branches a run refuses for nothing but having
	// diverged from their own remote: --allow-diverged starts on them.
	divergedOnly map[string]bool
	// target is what --onto names, for a survey of one worktree against it;
	// nil for one against trunk.
	target *OntoTarget
}

// divergedOnly is whether a run refuses a for nothing but having diverged
// from its own remote, which --allow-diverged lifts.
func divergedOnly(a wtsync.Assessment) bool {
	if a.Own.State != wtsync.OwnDiverged {
		return false
	}
	a.Own.Allowed = true
	v, _ := wtsync.Preflight(a)
	return v == wtsync.Proceed
}

// SurveyRepo assesses every worktree but the main checkout against trunkSHA
// and files each as the overview does. own is every branch against its own
// remote; nil checks none.
func SurveyRepo(ctx *kit.Context, trunkSHA string, cfg *wtsync.Config, listed []agents.Agent, own *wtsync.Own) (Survey, error) {
	return survey(ctx, wtsync.Target{Onto: trunkSHA}, nil, nil, cfg, listed, own)
}

// SurveyOnto is the survey of the one worktree work names against the
// target --onto names, with the declaration's scripts read from trunkSHA.
// A run with --onto moves the worktree alone, so it has no stack.
func SurveyOnto(ctx *kit.Context, work string, target OntoTarget, trunkSHA string, cfg *wtsync.Config, listed []agents.Agent, own *wtsync.Own) (Survey, error) {
	wt, err := kit.Locate(ctx, work)
	if err != nil {
		return Survey{}, err
	}
	if why := target.refuseFor(ctx, kit.WorktreeName(ctx, wt.Branch, wt.Path), wt.Branch); why != "" {
		return Survey{}, errors.New(why)
	}
	return survey(ctx, target.Target(trunkSHA), &target, &wt, cfg, listed, own)
}

// survey assesses every worktree but the main checkout against t, or the
// one only names, and files each as the overview does.
func survey(ctx *kit.Context, t wtsync.Target, target *OntoTarget, only *repo.Worktree, cfg *wtsync.Config, listed []agents.Agent, own *wtsync.Own) (Survey, error) {
	all, err := ctx.Repo.Worktrees()
	if err != nil {
		return Survey{}, err
	}
	worktrees := slices.DeleteFunc(slices.Clone(all), func(wt repo.Worktree) bool { return wt.IsMain })
	r := &RunPlan{ctx: ctx, assessed: map[string]wtsync.Assessment{}}
	var assessments []wtsync.Assessment
	if only != nil {
		worktrees = []repo.Worktree{*only}
		assessments = []wtsync.Assessment{wtsync.AssessTo(ctx.Repo.MainRoot, t, cfg, *only, listed, syncrun.OwnStateOf(own, only.Branch))}
		r.parents, r.ambiguous = map[string]string{}, map[string][]string{}
	} else {
		assessments = assessAll(ctx.Repo.MainRoot, t.Onto, cfg, worktrees, listed, own, assessWorkers)
		r.parents, r.ambiguous, err = wtsync.Parents(ctx.Repo.MainRoot, t.Onto, all)
		if err != nil {
			return Survey{}, err
		}
	}
	for i, wt := range worktrees {
		if wt.Branch != "" {
			r.assessed[wt.Branch] = assessments[i]
		}
	}
	sv := Survey{worktrees: worktrees, assessments: assessments, parents: r.parents, ambiguous: r.ambiguous,
		assessed: r.assessed, Rows: make([]OverviewWorktree, 0, len(worktrees)), divergedOnly: map[string]bool{}, target: target}
	for i, wt := range worktrees {
		if wt.Branch != "" && divergedOnly(assessments[i]) {
			sv.divergedOnly[wt.Branch] = true
		}
	}
	byBranch := map[string]repo.Worktree{}
	for _, wt := range all {
		if wt.Branch != "" {
			byBranch[wt.Branch] = wt
		}
	}
	declared := declaredSteps(cfg)
	for i, wt := range worktrees {
		row := r.overviewRow(wt, assessments[i], byBranch)
		row.DeferredDeclared = declared
		if len(cfg.EachCommitOrNeeds()) > 0 {
			due := stepsDue(t, cfg, r.parents, wt, assessments[i])
			row.Checks, row.CheckCommits = len(due.CheckCommits), checkCommits(due)
			sv.dues = append(sv.dues, due)
		}
		sv.Rows = append(sv.Rows, row)
	}
	return sv, nil
}

// overviewRow is one worktree as wt sync --json reports it.
func (r *RunPlan) overviewRow(wt repo.Worktree, a wtsync.Assessment, byBranch map[string]repo.Worktree) OverviewWorktree {
	ctx := r.ctx
	row := OverviewWorktree{
		Work: kit.WorktreeName(ctx, wt.Branch, wt.Path), Branch: jsonout.Strp(wt.Branch), Path: wt.Path,
		Class: a.Class.String(), Verified: !a.Unverified,
		Behind: a.Behind, Ahead: a.Ahead, Dirty: a.Dirty, HandedOver: a.Paused, PlanFile: jsonout.Strp(a.PlanFile),
		Sessions: []PlanSession{}, Stack: []PlanStackMember{}, Stops: []OverviewStop{}, LikelyStops: []OverviewLikelyStop{}, ReworkedOnTrunk: []OverviewReworked{},
		Strategies: []string{}, Notes: append([]string{}, a.Notes...), CheckCommits: []CheckCommit{},
		OwnRemote: syncrun.OwnRemoteOf(a.Own),
	}
	if a.Err != nil {
		row.Error = jsonout.Strp(a.Err.Error())
	}
	switch {
	case syncrun.OnTrunk(a):
		row.Group = GroupCurrent
	default:
		row.Group = [...]string{GroupReady, GroupNeedsYou, GroupSkipped}[SectionOf(a)]
	}
	verdict, why := wtsync.Preflight(a)
	row.Verdict = [...]string{VerdictProceed, VerdictSkip, VerdictRefuse}[verdict]
	switch {
	case verdict != wtsync.Proceed:
		row.Reason = jsonout.Strp(why)
	case !r.ready(a):
		row.Reason = jsonout.Strp(notReadyReason(a))
	default:
		if hold := r.stackHold(wt.Branch); hold != "" {
			row.Reason = jsonout.Strp(hold)
		} else {
			row.Runnable = true
		}
	}
	for _, s := range a.Sessions {
		state := "busy"
		if s.Idle() {
			state = "idle"
		}
		row.Sessions = append(row.Sessions, PlanSession{Work: row.Work, Name: s.Name, Kind: s.Program(), State: state})
	}
	if wt.Branch != "" {
		for _, m := range wtsync.Members(r.parents, wt.Branch) {
			o := byBranch[m]
			row.Stack = append(row.Stack, PlanStackMember{Work: kit.WorktreeName(ctx, m, o.Path), Branch: m, Path: o.Path})
		}
	}
	for _, stop := range a.Replay.Stops {
		files, yours := stop.Files, a.Replay.Stop != nil && stop.Index == a.Replay.Stop.Index
		if yours {
			files = a.Files
		}
		st := OverviewStop{Index: stop.Index, Total: stop.Total, Commit: jsonout.Strp(stop.Commit), Subject: stop.Subject,
			Resolved: stop.Resolved, Yours: yours, Files: []OverviewFile{}}
		for _, f := range files {
			st.Files = append(st.Files, OverviewFile{Path: f.Path, Resolved: f.Resolved, Strategy: jsonout.Strp(f.Strategy), Note: jsonout.Strp(f.Note)})
			if f.Resolved && f.Strategy != "" && !slices.Contains(row.Strategies, f.Strategy) {
				row.Strategies = append(row.Strategies, f.Strategy)
			}
		}
		row.Stops = append(row.Stops, st)
	}
	for _, l := range a.Replay.Likely {
		row.LikelyStops = append(row.LikelyStops, OverviewLikelyStop{Index: l.Index, Total: l.Total, Commit: l.Commit, Subject: l.Subject, Paths: l.Paths})
	}
	for _, w := range a.Replay.Reworked {
		row.ReworkedOnTrunk = append(row.ReworkedOnTrunk, OverviewReworked{Index: w.Index, Total: w.Total, Commit: w.Commit, Subject: w.Subject, TrunkCommit: w.TrunkCommit, TrunkSubject: w.TrunkSubject})
	}
	return row
}

// Token names what a run would start on: trunk's name, the wt configuration,
// the declaration on trunk, and every worktree a run would start on — its
// branch, class, whether a run with nothing named takes it, and its stack.
// A newer trunk commit is not in it; what it changes about those is. Nor is
// the commit of a branch's own remote, with one exception: a worktree
// refused only because its branch has diverged from that remote is one a
// run starts on under --allow-diverged, so it is in the token with the
// remote's commit, and a run allowed over the divergence its caller was
// shown is refused over one that moved since. Nil when a run would start on
// nothing. With nothing diverged it is the token an older wt gives, which
// docs/json.md promises: so it is built by hand, not with jsonout.Token. A
// declaration git could not look for is an error, not a token: hashed as
// none, it would match a later read that found one.
func (sv Survey) Token(ctx *kit.Context, trunk, trunkSHA string) (*string, error) {
	h, err := tokenBase(ctx, "wt-sync-1", trunk, trunkSHA)
	if err != nil {
		return nil, err
	}
	if o := sv.target; o != nil {
		// Only with --onto: without it the token is what it always was.
		h.Write([]byte("\x00onto\x01" + o.Ref + "\x01" + o.SHA + "\x01" + o.Upstream))
	}
	eligible, covered := 0, 0
	for _, row := range sv.Rows {
		if row.Branch == nil {
			continue
		}
		// The remote commit of every branch a run would refuse for having
		// diverged, whatever else keeps a run off it: --force lifts a busy
		// session at triage, and what the run then goes over must be what
		// the caller was shown.
		if o := row.OwnRemote; o.Blocks != nil && *o.Blocks == wtsync.OwnBlockDiverged && o.Commit != nil {
			h.Write([]byte("\x00diverged\x01" + *row.Branch + "\x01" + *o.Commit))
			covered++
		}
		if row.Verdict != VerdictProceed && !sv.divergedOnly[*row.Branch] {
			continue
		}
		eligible++
		var stack []string
		for _, m := range row.Stack {
			stack = append(stack, m.Branch)
		}
		h.Write([]byte("\x00" + *row.Branch + "\x01" + row.Class + "\x01" + strconv.FormatBool(row.Verified) +
			"\x01" + strconv.FormatBool(row.Runnable) + "\x01" + strings.Join(stack, "\x02")))
	}
	if eligible+covered == 0 {
		return nil, nil
	}
	return jsonout.Strp(tokenOf(h)), nil
}

// tokenBase starts a token of kind with what every token covers: trunk's
// name, the wt configuration and the declaration on trunk.
func tokenBase(ctx *kit.Context, kind, trunk, trunkSHA string) (hash.Hash, error) {
	h := sha256.New()
	h.Write([]byte(kind + "\x00" + trunk + "\x00"))
	h.Write(kit.ConfigFingerprint(ctx))
	// rev-parse --verify --quiet exits 1, saying nothing, for no declaration.
	decl, err := git.Run(ctx.Repo.MainRoot, "rev-parse", "--verify", "--quiet", trunkSHA+":"+wtsync.ConfigFile)
	if _, err := git.Answer(err, 1); err != nil {
		return nil, fmt.Errorf("cannot look for %s on trunk: %w", wtsync.ConfigFile, err)
	}
	h.Write([]byte("\x00" + decl))
	return h, nil
}

func tokenOf(h hash.Hash) string { return "1:" + hex.EncodeToString(h.Sum(nil))[:32] }

// reorderToken names what a run of a line's reorder starts on, and what the
// look showed of it: the line's tip and base, every layer and where it ends,
// the side branches, the commit of a remote the line has diverged from, and
// each move.
func reorderToken(ctx *kit.Context, trunk, trunkSHA string, line wtsync.Line, sides []wtsync.SideBranch, own wtsync.OwnRemote, o *wtsync.Reordered) (string, error) {
	h, err := tokenBase(ctx, "wt-sync-reorder-1", trunk, trunkSHA)
	if err != nil {
		return "", err
	}
	fmt.Fprintf(h, "\x00line\x01%s\x01%s\x01%s", line.Branch, line.Head, line.Base)
	for _, l := range line.Layers {
		fmt.Fprintf(h, "\x00layer\x01%s\x01%s\x01%d", l.Branch, l.Tip, l.Count)
	}
	for _, s := range sides {
		fmt.Fprintf(h, "\x00side\x01%s\x01%s\x01%s", s.Branch, s.Tip, s.Fork)
	}
	if own.State == wtsync.OwnDiverged {
		fmt.Fprintf(h, "\x00diverged\x01%s", own.Commit)
	}
	for _, m := range o.Moves {
		fmt.Fprintf(h, "\x00move\x01%s\x01%s\x01%s\x01%s", m.Commit, m.Moved, m.Anchor, m.Place)
	}
	return tokenOf(h), nil
}
