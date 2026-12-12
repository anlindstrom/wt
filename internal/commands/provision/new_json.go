package provision

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/anlindstrom/wt/internal/commands/kit"
	"github.com/anlindstrom/wt/internal/commands/supersetws"
	"github.com/anlindstrom/wt/internal/config"
	"github.com/anlindstrom/wt/internal/devports"
	"github.com/anlindstrom/wt/internal/git"
	"github.com/anlindstrom/wt/internal/jsonout"
	"github.com/anlindstrom/wt/internal/naming"
	"github.com/anlindstrom/wt/internal/repo"
	"github.com/anlindstrom/wt/schema"
)

var createSteps = []string{jsonout.StepWorktree, jsonout.StepBranch, jsonout.StepConfig, jsonout.StepCache, jsonout.StepProvision, jsonout.StepSubmodules, jsonout.StepBuild, jsonout.StepSuperset}

// What a whole wt new or wt checkout came to.
const (
	// CreateCreated is the worktree made and every step done or skipped.
	CreateCreated = "created"
	// CreateCreatedWithProblems is the worktree made, and a step after it
	// failed or it is not on the commit the plan pinned.
	CreateCreatedWithProblems = "createdWithProblems"
	// CreateRefused is nothing made: a problem in the plan, or --expect.
	CreateRefused = "refused"
	// CreateFailed is git worktree add failing.
	CreateFailed = "failed"
	// CreateInterrupted is a signal ending the run.
	CreateInterrupted = "interrupted"
)

// Problem is one reason a plan cannot be carried out.
type Problem struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// CreatePlan is what wt new and wt checkout --dry-run --json share.
type CreatePlan struct {
	Schema        int                   `json:"schema"`
	SchemaVersion string                `json:"schemaVersion"`
	Command       string                `json:"command"`
	Token         *string               `json:"token"`
	TrunkSource   *string               `json:"trunkSource"`
	Configured    bool                  `json:"configured"`
	Types         jsonout.List[string]  `json:"types"`
	DefaultType   *string               `json:"defaultType"`
	Type          *string               `json:"type"`
	Work          *string               `json:"work"`
	Branch        *string               `json:"branch"`
	Path          *string               `json:"path"`
	Provision     bool                  `json:"provision"`
	BuildCommand  *string               `json:"buildCommand"`
	Superset      bool                  `json:"superset"`
	Problems      jsonout.List[Problem] `json:"problems"`
}

// NewPlan is the one object wt new --dry-run --json prints.
type NewPlan struct {
	CreatePlan
	Base       *string `json:"base"`
	BaseCommit *string `json:"baseCommit"`
	// BaseSource is where the base comes from: BaseLocal, BaseRemote or
	// BaseGiven.
	BaseSource string `json:"baseSource"`
	// choice is the trunk base this plan chose; zero for --base.
	choice baseChoice
}

// cutFrom is what git is given to cut from: the commit the plan pinned for a
// trunk base, else the base as named.
func (p NewPlan) cutFrom() string {
	if p.choice.Commit != "" && p.BaseCommit != nil {
		return *p.BaseCommit
	}
	return *p.Base
}

// CheckoutPlan is the one object wt checkout --dry-run --json prints.
type CheckoutPlan struct {
	CreatePlan
	BranchCommit *string `json:"branchCommit"`
	CheckoutSource
	RemoteCommit *string `json:"remoteCommit"`
}

// CheckoutSource is where wt checkout's branch comes from, in its plan and
// its result: SourceLocal, or SourceRemote with the remote and its
// remote-tracking ref. All null when the branch was not found.
type CheckoutSource struct {
	Source    *string `json:"source"`
	Remote    *string `json:"remote"`
	RemoteRef *string `json:"remoteRef"`
}

// NewResult is the one object wt new --json prints: the result every
// worktree-creating command has, and the addresses the worktree's dev servers
// get from devports.
type NewResult struct {
	CreateResult
	// Addresses is one entry per app with a domain; empty when there is none,
	// or devports is absent or did not answer.
	Addresses jsonout.List[devports.Address] `json:"addresses"`
	// BaseSource is where the base came from, as in the plan; null when the
	// run stopped before it planned.
	BaseSource *string `json:"baseSource"`
}

// CheckoutResult is the one object wt checkout --json prints.
type CheckoutResult struct {
	CreateResult
	CheckoutSource
	// Upstream is the branch's upstream ref read back after the run.
	Upstream *string `json:"upstream"`
}

// CreateStep is one side effect, as the result reports it.
type CreateStep struct {
	Step   string  `json:"step"`
	Result string  `json:"result"`
	Commit *string `json:"commit"`
	Reason *string `json:"reason"`
}

// CreateResult is the one object wt new --json and wt checkout --json print.
type CreateResult struct {
	Schema         int                      `json:"schema"`
	SchemaVersion  string                   `json:"schemaVersion"`
	Command        string                   `json:"command"`
	Outcome        string                   `json:"outcome"`
	Error          *string                  `json:"error"`
	Problems       jsonout.List[Problem]    `json:"problems"`
	Type           *string                  `json:"type"`
	Work           *string                  `json:"work"`
	Branch         *string                  `json:"branch"`
	Path           *string                  `json:"path"`
	Base           *string                  `json:"base"`
	ExpectedCommit *string                  `json:"expectedCommit"`
	Commit         *string                  `json:"commit"`
	Steps          jsonout.List[CreateStep] `json:"steps"`
}

func (p *CreatePlan) problem(code, format string, args ...any) {
	p.Problems = append(p.Problems, Problem{Code: code, Message: fmt.Sprintf(format, args...)})
}

// basePlan is the part of a plan that does not depend on the name: the
// configuration, and which provisioning steps these options would run.
func basePlan(ctx *kit.Context, command string, opts NewOptions) CreatePlan {
	p := CreatePlan{Schema: schema.MajorOf(command + "-plan"), SchemaVersion: schema.VersionOf(command + "-plan"), Command: command,
		Types: ctx.Config.Types, DefaultType: jsonout.Strp(ctx.Config.DefaultType),
		TrunkSource: ctx.TrunkSource(), Configured: ctx.Configured()}
	switch {
	case errors.Is(ctx.ConfigError, config.ErrNoConfig):
		p.problem(jsonout.ProblemNoConfiguration, "%s", kit.OneLine(ctx.ConfigError.Error()))
	case ctx.ConfigError != nil:
		p.problem(jsonout.ProblemConfigInvalid, "the wt configuration does not parse: %s", kit.OneLine(ctx.ConfigError.Error()))
	}
	if !opts.NoSetup {
		p.Provision = ctx.HasProvisionScript()
		if !opts.SkipBuild && ctx.Config.BuildInitEnabled {
			p.BuildCommand = jsonout.Strp(ctx.Config.BuildInitCommand)
		}
		p.Superset = !opts.NoSuperset && supersetws.Enabled(ctx)
	}
	return p
}

// PlanNew is what wt new would do for spec, from local state alone. It
// writes nothing.
func PlanNew(ctx *kit.Context, spec string, opts NewOptions) NewPlan {
	p := NewPlan{CreatePlan: basePlan(ctx, "new", opts)}
	base, source := opts.Base, BaseGiven
	if base == "" {
		p.choice = chooseTrunkBase(ctx)
		base, source = p.choice.Ref, p.choice.Source
	}
	p.Base, p.BaseSource = jsonout.Strp(base), source
	if err := dotOrRoot(spec); err != nil {
		p.problem(jsonout.ProblemInvalidName, "%v", err)
	} else if typ, work, err := naming.ParseSpec(spec, ctx.Config.DefaultType, ctx.Vocab()); err != nil {
		p.problem(jsonout.ProblemInvalidName, "%v", err)
	} else {
		p.Type, p.Work = jsonout.Strp(typ), jsonout.Strp(work)
		if err := kit.CheckType(ctx, typ); err != nil {
			p.problem(jsonout.ProblemUnknownType, "%v", err)
		} else {
			branch, path := ctx.Scheme().Branch(typ, work), ctx.Scheme().Dir(typ, work)
			p.Branch, p.Path = jsonout.Strp(branch), jsonout.Strp(path)
			if _, err := git.Run(ctx.Repo.MainRoot, "check-ref-format", "refs/heads/"+branch); err != nil {
				p.problem(jsonout.ProblemInvalidName, "%s is not a name git takes for a branch", branch)
			} else if taken, err := ctx.Repo.LookupBranch(branch); err != nil {
				// No code says "git failed"; the message says why.
				p.problem(jsonout.ProblemBranchExists, "cannot tell whether branch %s exists: %s", branch, git.Reason(err))
			} else if taken {
				p.problem(jsonout.ProblemBranchExists, "branch %s already exists", branch)
			}
			if _, err := os.Stat(path); err == nil {
				p.problem(jsonout.ProblemPathExists, "%s already exists", path)
			}
		}
	}
	// No base at all is no trunk and no --base: noConfiguration says so.
	if p.choice.Commit != "" {
		// Trunk: the commit chosen, not a second resolve of its shorthand.
		p.BaseCommit = jsonout.Strp(p.choice.Commit)
	} else if oid, ok, err := ctx.Repo.ResolveRef(base); err != nil {
		// No code says "git failed"; baseMissing refuses, and the message says why.
		p.problem(jsonout.ProblemBaseMissing, "git could not read %q: %s", base, git.Reason(err))
	} else if ok {
		p.BaseCommit = jsonout.Strp(oid)
	} else if base != "" {
		p.problem(jsonout.ProblemBaseMissing, "%q is not a commit here", base)
	}
	if len(p.Problems) == 0 {
		p.Token = newTokenOf(ctx, p).Strp()
	}
	return p
}

// PlanCheckout is what wt checkout would do for arg, from local state
// alone, the remote-tracking refs as last fetched. It writes nothing.
func PlanCheckout(ctx *kit.Context, arg, work string, opts NewOptions) CheckoutPlan {
	p := CheckoutPlan{CreatePlan: basePlan(ctx, "checkout", opts)}
	typ := ctx.Config.DefaultType
	t, prob := ResolveCheckout(ctx, arg)
	p.Type, p.Branch = jsonout.Strp(typ), jsonout.Strp(t.Branch)
	p.CheckoutSource = t.source()
	switch t.Source {
	case SourceLocal:
		p.BranchCommit = jsonout.Strp(t.Commit)
		if all, err := ctx.Repo.Worktrees(); err == nil {
			if wt, ok := all.ByBranch(t.Branch); ok {
				p.problem(jsonout.ProblemBranchCheckedOut, "branch %s is checked out at %s; git gives a branch only one worktree",
					t.Branch, wt.Path)
			}
		}
	case SourceRemote:
		p.RemoteCommit = jsonout.Strp(t.Commit)
	}
	if prob != nil {
		p.Problems = append(p.Problems, *prob)
	}
	if arg == "" {
		return p
	}
	if work == "" {
		work = WorkNameFromBranch(t.Branch, ctx.Scheme().Suffix)
	}
	if work == "" {
		p.problem(jsonout.ProblemInvalidName, "could not derive a work name from branch %q", t.Branch)
	} else {
		path := ctx.Scheme().Dir(typ, work)
		p.Work, p.Path = jsonout.Strp(work), jsonout.Strp(path)
		if _, err := os.Stat(path); err == nil {
			p.problem(jsonout.ProblemPathExists, "%s already exists", path)
		}
	}
	if len(p.Problems) == 0 {
		p.Token = checkoutTokenOf(ctx, p).Strp()
	}
	return p
}

// source is t as the plan and the result name it.
func (t CheckoutTarget) source() CheckoutSource {
	var s CheckoutSource
	if t.Source != "" {
		s.Source = jsonout.Strp(t.Source)
	}
	if t.Source == SourceRemote {
		s.Remote, s.RemoteRef = jsonout.Strp(t.Remote), jsonout.Strp(t.RemoteRef)
	}
	return s
}

// The create tokens name the inputs a plan was computed from: the command,
// the branch and path it would create, the commit the worktree would land
// on, and the configuration file. Anything else moving does not change
// them.

// newTokenOf is wt new's: the commit is the base's.
func newTokenOf(ctx *kit.Context, p NewPlan) *jsonout.Token {
	return jsonout.NewToken("1:", "wt-create").Str("Command", p.Command).Str("Branch", *p.Branch).Str("Path", *p.Path).
		Str("BaseSource", p.BaseSource).Str("BaseCommit", *p.BaseCommit).Config(kit.ConfigFingerprint(ctx))
}

// checkoutTokenOf is wt checkout's: the commit is the branch's tip or the
// remote-tracking ref's. A branch to be created from a remote also names
// that ref, so a local branch of the same name appearing changes the token.
func checkoutTokenOf(ctx *kit.Context, p CheckoutPlan) *jsonout.Token {
	t := jsonout.NewToken("1:", "wt-create").Str("Command", p.Command).Str("Branch", *p.Branch).Str("Path", *p.Path).
		Str("Source", jsonout.Deref(p.Source))
	if jsonout.Deref(p.Source) == SourceRemote {
		t.Str("RemoteRef", jsonout.Deref(p.RemoteRef)).Str("RemoteCommit", jsonout.Deref(p.RemoteCommit))
	} else {
		t.Str("BranchCommit", jsonout.Deref(p.BranchCommit))
	}
	return t.Config(kit.ConfigFingerprint(ctx))
}

// NewPlanJSON writes wt new --dry-run --json.
func NewPlanJSON(ctx *kit.Context, spec string, opts NewOptions, w io.Writer) error {
	if line := fetchTrunk(ctx, opts); line != "" {
		ctx.Warnf(kit.WarnTrunkFetch, "%s", line)
	}
	return jsonout.WriteJSON(w, PlanNew(ctx, spec, opts))
}

// CheckoutPlanJSON writes wt checkout --dry-run --json.
func CheckoutPlanJSON(ctx *kit.Context, branch, work string, opts NewOptions, w io.Writer) error {
	return jsonout.WriteJSON(w, PlanCheckout(ctx, branch, work, opts))
}

// NewDryRun is wt new --dry-run for a person: what would be made, or why
// not.
func NewDryRun(ctx *kit.Context, spec string, opts NewOptions, w io.Writer) error {
	if line := fetchTrunk(ctx, opts); line != "" {
		ctx.Warnf(kit.WarnTrunkFetch, "%s", line)
	}
	p := PlanNew(ctx, spec, opts)
	if err := problemsError(p.Problems); err != nil {
		return err
	}
	fmt.Fprintf(w, "Would create %s from %s (%s)\n  at %s\n", *p.Branch, *p.Base, git.ShortID(*p.BaseCommit, 7), *p.Path)
	if p.choice.Note != "" {
		fmt.Fprintln(w, "  "+p.choice.Note)
	}
	return nil
}

// CheckoutDryRun is wt checkout --dry-run for a person.
func CheckoutDryRun(ctx *kit.Context, arg, work string, opts NewOptions, w io.Writer) error {
	p := PlanCheckout(ctx, arg, work, opts)
	if err := problemsError(p.Problems); err != nil {
		return err
	}
	if p.RemoteCommit != nil {
		fmt.Fprintf(w, "Would create %s from %s (%s), tracking it\n  at %s\n", *p.Branch,
			strings.TrimPrefix(*p.RemoteRef, "refs/remotes/"), git.ShortID(*p.RemoteCommit, 7), *p.Path)
		return nil
	}
	fmt.Fprintf(w, "Would check out %s (%s)\n  at %s\n", *p.Branch, git.ShortID(*p.BranchCommit, 7), *p.Path)
	return nil
}

func problemsError(ps []Problem) error {
	if len(ps) == 0 {
		return nil
	}
	var msgs []string
	for _, p := range ps {
		msgs = append(msgs, p.Message)
	}
	return errors.New(strings.Join(msgs, "; "))
}

// NewJSON is wt new --json: the plan recomputed, --expect held to it, then
// the same creation as without --json, recorded step by step in j.
func NewJSON(ctx *kit.Context, spec string, opts NewOptions, expect string, j *CreateJournal, w io.Writer) error {
	if line := fetchTrunk(ctx, opts); line != "" {
		fmt.Fprintln(w, line)
	}
	p := PlanNew(ctx, spec, opts)
	j.plan(p.CreatePlan, p.Base, p.BaseCommit)
	j.baseFrom(p.BaseSource)
	if err := j.admit(p.CreatePlan, expect); err != nil {
		return err
	}
	if p.choice.Note != "" {
		fmt.Fprintln(w, p.choice.Note)
	}
	bringTrunkUp(ctx, p.choice, w)
	path, err := AddAndProvision(ctx, *p.Path, newAdd(ctx, *p.Path, *p.Branch, *p.Base, p.cutFrom(), w), opts, w, j)
	if path != "" {
		j.addressed(devports.Addresses(path))
	}
	j.Finish()
	return j.Ended(err)
}

// CheckoutJSON is wt checkout --json, as NewJSON is wt new --json.
func CheckoutJSON(ctx *kit.Context, arg, work string, opts NewOptions, expect string, j *CreateJournal, w io.Writer) error {
	p := PlanCheckout(ctx, arg, work, opts)
	expected := p.BranchCommit
	if p.RemoteCommit != nil {
		expected = p.RemoteCommit
	}
	j.plan(p.CreatePlan, nil, expected)
	j.checkoutSource(p.CheckoutSource)
	if err := j.admit(p.CreatePlan, expect); err != nil {
		return err
	}
	if work == "" && *p.Work != *p.Branch {
		fmt.Fprintf(w, "Using work name %q for branch %s\n", *p.Work, *p.Branch)
	}
	t := CheckoutTarget{Branch: *p.Branch, Source: *p.Source, Commit: *expected}
	if p.Remote != nil {
		t.Remote, t.RemoteRef = *p.Remote, *p.RemoteRef
	}
	_, err := AddAndProvision(ctx, *p.Path, CheckoutAdd(ctx, *p.Path, t, j, w), opts, w, j)
	j.Finish()
	return j.Ended(err)
}

// CreateJournal collects what one wt new or wt checkout did, step by step,
// so that one object is written at the end — by the command when it returns,
// or by the signal handler when it does not. Every method is safe from both,
// safe on a nil journal (the run without --json), and the object is written
// once. Once the signal handler has written it, the run parks at its next
// step rather than go on, or return and exit with another status before the
// handler's signal status.
type CreateJournal struct {
	*jsonout.Journal[CreateResult]
	// co is what wt checkout adds to the result; nil for wt new.
	co *CheckoutResult
	// addresses is what wt new adds to the result; guarded by the journal's lock.
	addresses []devports.Address
	// baseSource is where wt new's base came from; guarded by the journal's lock.
	baseSource *string
}

// baseFrom records where wt new's base comes from.
func (j *CreateJournal) baseFrom(source string) {
	if j == nil {
		return
	}
	j.Lock()
	defer j.Unlock()
	j.baseSource = jsonout.Strp(source)
}

// addressed records the addresses of the worktree wt new made.
func (j *CreateJournal) addressed(a []devports.Address) {
	if j == nil {
		return
	}
	j.Lock()
	defer j.Unlock()
	j.addresses = a
}

// NewCreateJournal is a journal for command ("new" or "checkout") that
// writes its object to out. Every step starts as not run.
func NewCreateJournal(out io.Writer, command string) *CreateJournal {
	res := CreateResult{Schema: schema.MajorOf(command), SchemaVersion: schema.VersionOf(command), Command: command}
	for _, s := range createSteps {
		res.Steps = append(res.Steps, CreateStep{Step: s, Result: jsonout.StepNotRun})
	}
	j := &CreateJournal{}
	if command == "checkout" {
		j.co = &CheckoutResult{}
	}
	j.Journal = jsonout.NewJournal(out, res, jsonout.JournalRules[CreateResult]{
		Error: func(r *CreateResult, err error) { r.Error = jsonout.Strp(err.Error()) },
		Caught: func(r *CreateResult, inFlight, _ string) {
			if s := r.step(inFlight); s != nil {
				s.Result = jsonout.StepInterrupted
				s.Reason = jsonout.Strp("a signal ended wt while this ran")
				if inFlight != jsonout.StepWorktree && r.Path != nil {
					s.Reason = jsonout.Strp("a signal ended wt while this ran; `cd " + *r.Path + " && wt setup` finishes provisioning")
				}
			}
		},
		Close: j.close})
	return j
}

// checkoutSource records where wt checkout's branch comes from.
func (j *CreateJournal) checkoutSource(s CheckoutSource) {
	if j == nil || j.co == nil {
		return
	}
	j.Lock()
	defer j.Unlock()
	j.co.CheckoutSource = s
}

// createsBranch is whether this run makes its branch: wt new always, wt
// checkout from a remote. Called with mu held.
func (j *CreateJournal) createsBranch() bool {
	if j.co == nil {
		return j.Res.Command == "new"
	}
	return j.co.Source != nil && *j.co.Source == SourceRemote
}

// branchMade records the branch wt checkout has just created from a
// remote, before its worktree is added.
func (j *CreateJournal) branchMade(ctx *kit.Context) {
	if j == nil {
		return
	}
	j.Lock()
	defer j.Unlock()
	j.branchRead(ctx, jsonout.StepCreated)
}

// branchRead records the branch step from the branch as it is after the
// run: its tip, and for wt checkout its upstream. Called with mu held.
func (j *CreateJournal) branchRead(ctx *kit.Context, result string) {
	if j.Res.Branch == nil {
		return
	}
	// A report of what was made: a tip git cannot read is recorded as none.
	tip, _, _ := ctx.Repo.ResolveRef("refs/heads/" + *j.Res.Branch)
	s := j.step(jsonout.StepBranch)
	s.Result, s.Commit = result, jsonout.Strp(tip)
	if j.co == nil {
		return
	}
	up := ctx.Repo.Upstream(*j.Res.Branch)
	j.co.Upstream = jsonout.Strp(up)
	if j.co.RemoteRef != nil && result == jsonout.StepCreated {
		name := strings.TrimPrefix(*j.co.RemoteRef, "refs/remotes/")
		if up == *j.co.RemoteRef {
			s.Reason = jsonout.Strp("tracking " + name)
		} else {
			s.Reason = jsonout.Strp("its upstream could not be set to " + name)
		}
	}
}

func (j *CreateJournal) plan(p CreatePlan, base, expected *string) {
	if j == nil {
		return
	}
	j.Lock()
	defer j.Unlock()
	j.Res.Type, j.Res.Work, j.Res.Branch, j.Res.Path = p.Type, p.Work, p.Branch, p.Path
	j.Res.Base, j.Res.ExpectedCommit = base, expected
}

// admit refuses the run, and writes the object, when the plan has a problem
// or is not the one expect names: planChanged then comes first, followed by
// what the new plan finds wrong.
func (j *CreateJournal) admit(p CreatePlan, expect string) error {
	problems := p.Problems
	if expect != "" && (p.Token == nil || *p.Token != expect) {
		problems = append([]Problem{{Code: jsonout.ProblemPlanChanged,
			Message: "the plan is not the one --expect names: the commit, the name or the configuration changed; plan again"}},
			p.Problems...)
	}
	err := problemsError(problems)
	if err != nil {
		j.Lock()
		j.Res.Problems = problems
		j.Res.Error = jsonout.Strp(err.Error())
		j.Unlock()
		j.Finish()
	}
	return err
}

// Fail records an error that stopped the run before it could plan — not in a
// repository — and writes the object.
func (j *CreateJournal) Fail(err error) {
	j.RunError(err)
	j.Finish()
}

func (j *CreateJournal) step(name string) *CreateStep { return j.Res.step(name) }

func (r *CreateResult) step(name string) *CreateStep {
	for i := range r.Steps {
		if r.Steps[i].Step == name {
			return &r.Steps[i]
		}
	}
	return nil
}

// start marks a step as the one in flight, for a signal to name.
func (j *CreateJournal) start(name string) {
	if j == nil {
		return
	}
	j.Park()
	j.Start(name)
}

// finish records what a step came to.
func (j *CreateJournal) finish(name, result, reason, commit string) {
	if j == nil {
		return
	}
	j.Settle(name, func(r *CreateResult) {
		if s := r.step(name); s != nil {
			s.Result, s.Reason, s.Commit = result, jsonout.Strp(reason), jsonout.Strp(commit)
		}
	})
}

// AddFailed records a git worktree add that failed, from what is there
// afterwards. A post-checkout hook failing makes git exit non-zero with the
// worktree made; the steps after it are then not run, as without --json.
// Without a worktree, a branch wt new asked for may have been made all the
// same.
func (j *CreateJournal) AddFailed(ctx *kit.Context, path string, err error) {
	if j == nil {
		return
	}
	if errors.Is(err, repo.ErrBranchExists) {
		j.Settle(jsonout.StepWorktree, func(r *CreateResult) {
			r.Problems = append(r.Problems, Problem{Code: jsonout.ProblemPlanChanged, Message: kit.OneLine(err.Error())})
			r.Error = jsonout.Strp(kit.OneLine(err.Error()))
		})
		return
	}
	if all, lerr := ctx.Repo.Worktrees(); lerr == nil {
		if _, ok := all.ByPath(path); ok {
			j.created(ctx, path)
			j.Lock()
			j.step(jsonout.StepWorktree).Reason = jsonout.Strp(kit.OneLine(err.Error()))
			j.Unlock()
			return
		}
	}
	j.finish(jsonout.StepWorktree, jsonout.StepFailed, kit.OneLine(err.Error()), "")
	j.Lock()
	defer j.Unlock()
	if j.Res.Branch == nil {
		return
	}
	// A report of what was made: a branch git cannot read is left unrecorded.
	if _, ok, _ := ctx.Repo.ResolveRef("refs/heads/" + *j.Res.Branch); ok {
		result := jsonout.StepUntouched
		if j.createsBranch() {
			result = jsonout.StepCreated
		}
		j.branchRead(ctx, result)
	}
}

// created records the worktree git made, read back from it: the commit it
// is on, and whether that is the one the plan pinned.
func (j *CreateJournal) created(ctx *kit.Context, path string) {
	if j == nil {
		return
	}
	head, _ := git.Run(path, "rev-parse", "--verify", "HEAD")
	head = strings.TrimSpace(head)
	j.finish(jsonout.StepWorktree, jsonout.StepCreated, "", head)
	j.Lock()
	defer j.Unlock()
	j.Res.Commit = jsonout.Strp(head)
	branch := jsonout.StepUntouched
	if j.createsBranch() {
		branch = jsonout.StepCreated
	}
	j.branchRead(ctx, branch)
	if want := j.Res.ExpectedCommit; want != nil && head != *want {
		j.Res.Problems = append(j.Res.Problems, Problem{Code: jsonout.ProblemHeadMoved,
			Message: fmt.Sprintf("the worktree is at %s, not at %s as planned", git.ShortID(head, 7), git.ShortID(*want, 7))})
	}
}

// skipSetup records every provisioning step as skipped, for --no-setup.
func (j *CreateJournal) skipSetup(why string) {
	for _, s := range []string{jsonout.StepConfig, jsonout.StepCache, jsonout.StepProvision, jsonout.StepSubmodules, jsonout.StepBuild, jsonout.StepSuperset} {
		j.finish(s, jsonout.StepSkipped, why, "")
	}
}

// Finish writes the object for a run that returned.
func (j *CreateJournal) Finish() {
	if j == nil {
		return
	}
	j.Park()
	j.Journal.Finish()
}

// Interrupted writes the object for a run a signal ended.
func (j *CreateJournal) Interrupted(inFlight, recovery string) {
	if j != nil {
		j.Journal.Interrupted(inFlight, recovery)
	}
}

func (j *CreateJournal) close(r *CreateResult, signalled bool, _ string) any {
	r.Outcome = r.outcome(signalled)
	if j.co != nil {
		j.co.CreateResult = *r
		return j.co
	}
	if r.Command == "new" {
		return NewResult{CreateResult: *r, Addresses: j.addresses, BaseSource: j.baseSource}
	}
	return r
}

// Outcome is the rule docs/json.md states, read from the steps.
func (j *CreateJournal) Outcome(signalled bool) string { return j.Res.outcome(signalled) }

func (r *CreateResult) outcome(signalled bool) string {
	if signalled {
		return CreateInterrupted
	}
	switch r.step(jsonout.StepWorktree).Result {
	case jsonout.StepCreated:
	case jsonout.StepFailed:
		return CreateFailed
	default:
		return CreateRefused
	}
	if len(r.Problems) > 0 {
		return CreateCreatedWithProblems
	}
	for _, s := range r.Steps {
		if s.Result == jsonout.StepFailed || s.Result == jsonout.StepInterrupted || s.Result == jsonout.StepNotRun {
			return CreateCreatedWithProblems
		}
	}
	return CreateCreated
}
