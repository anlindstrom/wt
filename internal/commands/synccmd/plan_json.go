package synccmd

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	"github.com/anlindstrom/wt/internal/agents"
	"github.com/anlindstrom/wt/internal/commands/kit"
	"github.com/anlindstrom/wt/internal/commands/syncrun"
	"github.com/anlindstrom/wt/internal/config"
	"github.com/anlindstrom/wt/internal/git"
	"github.com/anlindstrom/wt/internal/jsonout"
	"github.com/anlindstrom/wt/internal/repo"
	"github.com/anlindstrom/wt/internal/wtsync"
	"github.com/anlindstrom/wt/schema"
)

// Why wt up would not start on a worktree, as --json names it.
const (
	IneligibleMainCheckout  = "mainCheckout"
	IneligibleNoConfig      = "noConfiguration"
	IneligibleConfigInvalid = "configurationInvalid"
	IneligibleDetached      = "detachedHead"
	IneligibleOnTrunk       = "onTrunk"
	IneligibleHandedOver    = "handedOver"
	IneligibleNotAWorktree  = "notAWorktree"
	// IneligibleInTrunk is a branch with no commit trunk lacks: it is an
	// ancestor of the trunk wt up rebases onto, so there is nothing of it to
	// rebase. Its own remote being gone changes nothing.
	IneligibleInTrunk = "alreadyOnTrunk"
	// IneligibleOwnDiverged is a branch of the stack that has diverged from
	// its own remote: wt up --allow-diverged goes on.
	IneligibleOwnDiverged = "ownRemoteDiverged"
	// IneligibleOwnBehind is a branch of the stack behind its own remote, in
	// a checkout it cannot be fast-forwarded in.
	IneligibleOwnBehind = "ownRemoteBehind"
)

// PlanWorktree is one worktree as the plan reports it.
type PlanWorktree struct {
	Work   string `json:"work"`
	Branch string `json:"branch"`
	Path   string `json:"path"`
	IsMain bool   `json:"isMain"`
	State  string `json:"state"`
	Behind *int   `json:"behind"`
	Ahead  *int   `json:"ahead"`
	// OwnRemote is the branch against its own remote, as last fetched.
	OwnRemote syncrun.OwnRemote `json:"ownRemote"`
}

// PlanSession is an agent session in one of the plan's worktrees; Kind is
// "claude" or "codex".
type PlanSession struct {
	Work  string `json:"work"`
	Name  string `json:"name"`
	Kind  string `json:"kind"`
	State string `json:"state"`
}

// PlanStackMember is a worktree wt up would move.
type PlanStackMember struct {
	Work   string `json:"work"`
	Branch string `json:"branch"`
	Path   string `json:"path"`
}

// PlanStack is a worktree wt up would move, as the plan reports it: the
// member, its branch against its own remote, and the deferred steps trunk
// declares, the same on every member.
type PlanStack struct {
	PlanStackMember
	OwnRemote        syncrun.OwnRemote          `json:"ownRemote"`
	DeferredDeclared jsonout.List[DeclaredStep] `json:"deferredDeclared"`
	// Layers is the branches in no worktree on this member's line that wt up
	// moves with it, or leaves with the reason, bottom first.
	Layers jsonout.List[PlanLayer] `json:"layers"`
}

// PlanLayer is a branch in no worktree on a member's line: Left is why wt up
// leaves it where it is, null when it moves it.
type PlanLayer struct {
	Branch string  `json:"branch"`
	Tip    string  `json:"tip"`
	Left   *string `json:"left"`
}

// UpPlan is the one object wt status <work> --json prints: what wt up would
// start on, computed from local state alone.
type UpPlan struct {
	Schema             int                       `json:"schema"`
	SchemaVersion      string                    `json:"schemaVersion"`
	Command            string                    `json:"command"`
	Token              *string                   `json:"token"`
	Trunk              *string                   `json:"trunk"`
	TrunkSource        *string                   `json:"trunkSource"`
	TrunkRef           *string                   `json:"trunkRef"`
	TrunkRefExists     bool                      `json:"trunkRefExists"`
	TrunkTip           *string                   `json:"trunkTip"`
	TrunkRefUpdatedAt  *string                   `json:"trunkRefUpdatedAt"`
	TrunkSync          *syncrun.TrunkSync        `json:"trunkSync"`
	Configured         bool                      `json:"configured"`
	Worktree           *PlanWorktree             `json:"worktree"`
	UpEligible         bool                      `json:"upEligible"`
	UpIneligibleCode   *string                   `json:"upIneligibleCode"`
	UpIneligibleReason *string                   `json:"upIneligibleReason"`
	Stack              jsonout.List[PlanStack]   `json:"stack"`
	Sessions           jsonout.List[PlanSession] `json:"sessions"`
	SessionsError      *string                   `json:"sessionsError"`
}

// UpPlanJSON writes wt status <work> --json. It writes nothing to any repository:
// no fetch, no simulation, no pull-request cache; every git it runs reads.
// A worktree wt up would not start on is a plan with upEligible false and
// the reason, not an error; only a worktree that cannot be found is.
func UpPlanJSON(ctx *kit.Context, arg string, w io.Writer) error {
	pl := &upPlanner{ctx: ctx, trunk: ctx.Config.MainBranch, p: UpPlan{Schema: schema.MajorOf("status"), SchemaVersion: schema.VersionOf("status"),
		Command: "status"}}
	// Listed at most once, and only when asked: by the trunk check, when
	// local trunk is checked out, and for the stack's sessions.
	pl.listAgents = sync.OnceValues(func() ([]agents.Agent, error) { return ctx.ListAgents() })
	pl.readTrunk()
	wt, err := kit.Locate(ctx, arg)
	if errors.Is(err, kit.ErrMainCheckout) {
		wt, err = mainWorktree(ctx)
	}
	if err != nil {
		pl.ineligible(IneligibleNotAWorktree, err.Error())
		return writePlan(w, pl.p)
	}
	pl.wt = wt
	pl.readWorktree()
	pl.judgeWorktree()
	// Every branch against its own remote as last fetched: nothing here
	// fetches. Remotes that cannot be read make every branch unknown.
	pl.own = wtsync.ReadOwnOrUnknown(ctx.Repo.MainRoot, pl.trunk)
	pl.readStack()
	pl.judgeOwnRemotes()
	pl.judgeInTrunk()
	pl.p.UpEligible = pl.p.UpIneligibleCode == nil
	// A plan held back by divergence alone has a token too: wt up
	// --allow-diverged --expect goes ahead over exactly what it covers.
	if pl.p.UpEligible || *pl.p.UpIneligibleCode == IneligibleOwnDiverged {
		pl.p.Token = jsonout.Strp(upPlanToken(ctx, pl.p))
	}
	pl.readSessions()
	return writePlan(w, pl.p)
}

// upPlanToken is syncrun.PlanToken read off the plan as printed: its trunk,
// its stack's branches in order, and the own remote's commit of each member
// that has diverged from it.
func upPlanToken(ctx *kit.Context, p UpPlan) string {
	stack := make([]string, 0, len(p.Stack))
	diverged := map[string]string{}
	layers := map[string][]string{}
	for _, m := range p.Stack {
		stack = append(stack, m.Branch)
		for _, l := range m.Layers {
			layers[m.Branch] = append(layers[m.Branch], l.Branch)
		}
		if o := m.OwnRemote; o.Blocks != nil && *o.Blocks == wtsync.OwnBlockDiverged && o.Commit != nil {
			diverged[m.Branch] = *o.Commit
		}
	}
	trunk := ""
	if p.Trunk != nil {
		trunk = *p.Trunk
	}
	return syncrun.PlanToken(ctx, trunk, stack, diverged, layers)
}

// upPlanner is wt status <work> --json as it is worked out: the plan so
// far, and what its steps share.
type upPlanner struct {
	ctx   *kit.Context
	p     UpPlan
	trunk string
	// tip is origin/<trunk> as last fetched, when exists; base is what the
	// worktree is counted against: tip, else local trunk.
	tip, base  string
	exists     bool
	listAgents func() ([]agents.Agent, error)
	wt         repo.Worktree
	pw         *PlanWorktree
	own        *wtsync.Own
}

// ineligible records why wt up would not start on the worktree: the first
// reason found is the one the plan gives.
func (pl *upPlanner) ineligible(code, why string) {
	if pl.p.UpIneligibleCode == nil {
		pl.p.UpIneligibleCode, pl.p.UpIneligibleReason = jsonout.Strp(code), jsonout.Strp(why)
	}
}

// readTrunk reads trunk and origin/<trunk> as last fetched, and what wt up
// would do to local trunk after its fetch.
func (pl *upPlanner) readTrunk() {
	ctx, p := pl.ctx, &pl.p
	ref := "origin/" + pl.trunk
	p.Trunk, p.TrunkSource = jsonout.Strp(pl.trunk), ctx.TrunkSource()
	p.Configured = ctx.Configured()
	if pl.trunk != "" {
		p.TrunkRef = jsonout.Strp(ref)
		// Status only, nothing acts on it: a ref git cannot read reads as absent.
		pl.tip, pl.exists, _ = ctx.Repo.ResolveRef("refs/remotes/" + ref)
		p.TrunkRefExists, p.TrunkTip = pl.exists, jsonout.Strp(pl.tip)
		p.TrunkRefUpdatedAt = refUpdatedAt(ctx.Repo.MainRoot, "refs/remotes/"+ref)
	}
	// What wt up would do to local trunk after its fetch, judged against
	// origin/<trunk> as last fetched: the fetch may bring more.
	p.TrunkSync = syncrun.SyncLocalTrunk(ctx, pl.tip, syncrun.TrunkSyncOptions{OptedOut: !ctx.UserConfig().FFTrunk, Agents: pl.listAgents})
}

// readWorktree reads the worktree asked about: whether it is clean, and how
// far it is ahead of and behind trunk.
func (pl *upPlanner) readWorktree() {
	ctx, wt := pl.ctx, pl.wt
	work := kit.WorktreeName(ctx, wt.Branch, wt.Path)
	if wt.IsMain {
		work = ctx.Repo.Name
	}
	pw := &PlanWorktree{Work: work, Branch: wt.Branch, Path: wt.Path, IsMain: wt.IsMain, State: "clean",
		OwnRemote: syncrun.OwnRemoteOf(wtsync.OwnRemote{})}
	switch dirty, err := repo.Dirty(wt.Path, false); {
	case err != nil:
		pw.State = "unreadable"
	case dirty:
		pw.State = "dirty"
	}
	pl.base = pl.tip
	if !pl.exists {
		// Status only: a trunk git cannot read leaves ahead and behind unset.
		pl.base, _, _ = ctx.Repo.ResolveRef("refs/heads/" + pl.trunk)
	}
	if wt.Branch != "" && pl.base != "" {
		if a, ok := ctx.Repo.CommitsAhead("refs/heads/"+wt.Branch, pl.base); ok {
			pw.Ahead = &a
		}
		if b, ok := ctx.Repo.CommitsAhead(pl.base, "refs/heads/"+wt.Branch); ok {
			pw.Behind = &b
		}
	}
	pl.pw, pl.p.Worktree = pw, pw
}

// judgeWorktree is what of the configuration and of the worktree itself
// keeps wt up off it.
func (pl *upPlanner) judgeWorktree() {
	ctx, wt := pl.ctx, pl.wt
	switch {
	case errors.Is(ctx.ConfigError, config.ErrNoConfig):
		pl.ineligible(IneligibleNoConfig, kit.OneLine(ctx.ConfigError.Error()))
	case ctx.ConfigError != nil:
		pl.ineligible(IneligibleConfigInvalid, "the wt configuration does not parse: "+kit.OneLine(ctx.ConfigError.Error()))
	}
	switch {
	case wt.IsMain:
		pl.ineligible(IneligibleMainCheckout, "the main checkout is trunk's own; wt up moves a worktree")
	case wt.Branch == "":
		pl.ineligible(IneligibleDetached, "detached HEAD: no branch to rebase")
	case wt.Branch == pl.trunk:
		pl.ineligible(IneligibleOnTrunk, "this worktree is on trunk itself")
	}
	if gitDir, err := wtsync.GitDir(wt.Path); err == nil {
		// As the run's triage asks it: a handover that is there, readable
		// or not.
		if st, _, err := wtsync.ReadState(gitDir); err == nil && st.AtWork() {
			pl.ineligible(IneligibleHandedOver, "a wt sync run is still at work here: wait for it to end, or stop it")
		} else if handedOver, err := wtsync.HasPlan(gitDir); handedOver || err != nil {
			pl.ineligible(IneligibleHandedOver, "an earlier wt sync rebase is waiting on you here: wt sync resume or wt sync undo")
		}
	}
}

// ownOf is one branch against its own remote, with what of it would keep
// wt up off the checkout at path.
func (pl *upPlanner) ownOf(branch, path string) wtsync.OwnRemote {
	ctx, base := pl.ctx, pl.base
	o := syncrun.OwnStateOf(pl.own, branch)
	switch o.State {
	case wtsync.OwnBehind:
		// Unreadable is not clean: a fast-forward needs to know.
		dirty, err := repo.Dirty(path, true)
		listed, _ := pl.listAgents()
		o.Blocks, o.Why = wtsync.OwnBlocks(o, path, dirty || err != nil, agents.SessionsAt(listed, path))
	case wtsync.OwnDiverged:
		// Only a branch wt up would rebase is kept off by it: one on
		// trunk already, or with nothing of its own, is skipped, and
		// nothing is pushed over its remote.
		behind, ok1 := ctx.Repo.CommitsAhead(base, "refs/heads/"+branch)
		ahead, ok2 := ctx.Repo.CommitsAhead("refs/heads/"+branch, base)
		if base == "" || !ok1 || !ok2 || (behind > 0 && ahead > 0) {
			o.Blocks = wtsync.OwnBlockDiverged
		}
	}
	return o
}

// readStack is the candidate stack, from local refs as of now: what wt up
// would move, each member with its own remote and the deferred steps trunk
// declares.
func (pl *upPlanner) readStack() {
	ctx, wt := pl.ctx, pl.wt
	// The deferred steps trunk declares, as last fetched: wt up fetches
	// first and reads them from the trunk it then rebases onto. None when
	// trunk declares none, has no declaration, or it cannot be read.
	var declaration *wtsync.Config
	if pl.exists {
		declaration, _ = wtsync.LoadFromRef(ctx.Repo.MainRoot, pl.tip)
	}
	declared := declaredSteps(declaration)
	if wt.Branch == "" || wt.IsMain {
		return
	}
	stack := []string{wt.Branch}
	all, err := ctx.Repo.Worktrees()
	var parents map[string]string
	if err == nil && pl.base != "" {
		var perr error
		if parents, _, perr = wtsync.Parents(ctx.Repo.MainRoot, pl.base, all); perr == nil {
			stack = wtsync.Order(parents, wtsync.Members(parents, wt.Branch))
		}
	}
	byBranch := map[string]repo.Worktree{}
	for _, o := range all {
		byBranch[o.Branch] = o
	}
	for _, b := range stack {
		o := byBranch[b]
		pl.p.Stack = append(pl.p.Stack, PlanStack{
			PlanStackMember:  PlanStackMember{Work: kit.WorktreeName(ctx, b, o.Path), Branch: b, Path: o.Path},
			OwnRemote:        syncrun.OwnRemoteOf(pl.ownOf(b, o.Path)),
			DeferredDeclared: declared,
			Layers:           planLayers(looseOf(ctx, all, pl.base, parents, b)),
		})
	}
}

// judgeOwnRemotes refuses the plan over any member's own remote: one
// refusal refuses the whole stack. A member that cannot be fast-forwarded
// comes first: --allow-diverged does nothing for it, so a stack with both
// is not one the flag clears.
func (pl *upPlanner) judgeOwnRemotes() {
	var behind, apart *PlanStack
	for i := range pl.p.Stack {
		m := &pl.p.Stack[i]
		if m.Branch == pl.wt.Branch {
			pl.pw.OwnRemote = m.OwnRemote
		}
		switch {
		case m.OwnRemote.Blocks == nil:
		case *m.OwnRemote.Blocks == wtsync.OwnBlockDiverged:
			if apart == nil {
				apart = m
			}
		case behind == nil:
			behind = m
		}
	}
	switch {
	case behind != nil:
		pl.ineligible(IneligibleOwnBehind, ownIneligible(*behind, pl.wt.Branch, pl.ownOf(behind.Branch, behind.Path).Why))
	case apart != nil:
		why := ""
		if pl.ownOf(apart.Branch, apart.Path).Elsewhere {
			why = "elsewhere"
		}
		pl.ineligible(IneligibleOwnDiverged, ownIneligible(*apart, pl.wt.Branch, why))
	}
}

// judgeInTrunk is a branch with nothing left to bring up: every commit it
// has is on trunk already. A stack is not judged by its first member alone,
// and a branch behind or diverged from its own remote keeps those codes.
func (pl *upPlanner) judgeInTrunk() {
	p, pw, wt := &pl.p, pl.pw, pl.wt
	if len(p.Stack) == 1 && pw.Ahead != nil && *pw.Ahead == 0 && wt.Branch != "" && !wt.IsMain {
		onto := pl.trunk
		if p.TrunkRef != nil && pl.exists {
			onto = *p.TrunkRef
		}
		pl.ineligible(IneligibleInTrunk, fmt.Sprintf("every commit of %s is already on %s: there is nothing to rebase", wt.Branch, onto))
	}
}

// readSessions lists the agent sessions in the stack's worktrees.
func (pl *upPlanner) readSessions() {
	listed, err := pl.listAgents()
	if err != nil {
		pl.p.SessionsError = jsonout.Strp(err.Error())
	}
	for _, m := range pl.p.Stack {
		for _, a := range agents.SessionsAt(listed, m.Path) {
			state := "busy"
			if a.Idle() {
				state = "idle"
			}
			pl.p.Sessions = append(pl.p.Sessions, PlanSession{Work: m.Work, Name: a.Name, Kind: a.Program(), State: state})
		}
	}
}

// ownIneligible is upIneligibleReason for a member of the stack whose own
// remote keeps wt up off the whole of it: a sentence to show as it stands,
// naming the branch, the remote ref and the counts, and the member when it
// is not the worktree asked about. why is what stops a fast-forward, or for
// a diverged branch "elsewhere" when the remote has all of it in another
// form.
func ownIneligible(m PlanStack, asked, why string) string {
	o := m.OwnRemote
	who := m.Branch
	if m.Branch != asked {
		who = fmt.Sprintf("%s (%s), a worktree in this stack,", m.Branch, m.Work)
	}
	if o.State == string(wtsync.OwnDiverged) && why == "elsewhere" {
		return fmt.Sprintf("%s has diverged from %s: every commit it has (%d) is there in another form, on %s it never had. "+
			"It looks rebased elsewhere and pushed. Take the remote's with git reset --hard %s, or rebase this copy as it stands with --allow-diverged.",
			who, *o.Ref, *o.Ahead, kit.Count(*o.Behind, "commit"), *o.Ref)
	}
	if o.State == string(wtsync.OwnDiverged) {
		return fmt.Sprintf("%s has diverged from %s: it has %s %s lacks, and %s has %s it never had. "+
			"Pull %s in, or rebase it as it stands with --allow-diverged.",
			who, *o.Ref, kit.Count(*o.Ahead, "commit"), *o.Ref, *o.Ref, kit.Count(*o.Behind, "commit"), themOrIt(*o.Behind))
	}
	return fmt.Sprintf("%s is %s behind %s and cannot be fast-forwarded to it: %s.",
		who, kit.Count(*o.Behind, "commit"), *o.Ref, why)
}

func themOrIt(n int) string {
	if n == 1 {
		return "it"
	}
	return "them"
}

func writePlan(w io.Writer, p UpPlan) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(p)
}

// refUpdatedAt is when ref last moved, from its reflog: a time that belongs
// to the trunk ref itself, which FETCH_HEAD's does not. Nil with no reflog.
func refUpdatedAt(mainRoot, ref string) *string {
	out, err := git.Run(mainRoot, "reflog", "show", "-1", "--date=iso-strict", "--format=%gd", ref)
	if err != nil {
		return nil
	}
	i, j := strings.Index(out, "@{"), strings.LastIndex(out, "}")
	if i < 0 || j <= i+2 {
		return nil
	}
	t, err := time.Parse(time.RFC3339, out[i+2:j])
	if err != nil {
		return nil
	}
	s := t.UTC().Format(time.RFC3339)
	return &s
}

// mainWorktree is git's record of the main checkout.
func mainWorktree(ctx *kit.Context) (repo.Worktree, error) {
	all, err := ctx.Repo.Worktrees()
	if err != nil {
		return repo.Worktree{}, err
	}
	for _, wt := range all {
		if wt.IsMain {
			return wt, nil
		}
	}
	return repo.Worktree{}, kit.ErrMainCheckout
}

// planLayers is the layers of a member as the plan lists them.
func planLayers(line wtsync.LooseLine) []PlanLayer {
	var out []PlanLayer
	for _, l := range line.Layers {
		pl := PlanLayer{Branch: l.Branch, Tip: l.Old}
		if l.Left != "" {
			pl.Left = jsonout.Strp(l.Left)
		}
		out = append(out, pl)
	}
	return out
}
