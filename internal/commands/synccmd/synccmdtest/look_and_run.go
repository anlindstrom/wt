package synccmdtest

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/anlindstrom/wt/internal/commands/kit"
	"github.com/anlindstrom/wt/internal/commands/synccmd"
	"github.com/anlindstrom/wt/internal/commands/testkit"
	"github.com/anlindstrom/wt/internal/git"
	"github.com/anlindstrom/wt/internal/jsonout"
	"github.com/anlindstrom/wt/internal/wtsync"
)

// Promise is what a look says the run it is a look at does.
type Promise struct {
	// Moves is the branches the run moves, sorted: no more and no fewer.
	Moves []string
	// Checks is the subject of each commit the run may check, once for each
	// time; Steps the name of each deferred step it may run. A run stops
	// at a conflict, and a step runs only where its paths changed, so both
	// are the most a run does.
	Checks, Steps []string
	// Conflicts is the files the run leaves to a person, sorted.
	Conflicts []string
	// Refusal is why the run is refused, empty when it is not.
	Refusal string
}

// Ran is what a run did, read from the repository and from what its checks
// and steps wrote, not from what the run says of itself. A step is its name
// and the commit it ran at: "lock at bump to 1.0.1".
type Ran struct{ Moved, Checked, Steps, Conflicts []string }

// Broken is each way what ran did is not what p promised; Unlisted says it of
// the checks.
func (p Promise) Broken(ran Ran) []string {
	var broken []string
	if !slices.Equal(p.Moves, ran.Moved) {
		broken = append(broken, fmt.Sprintf("the look moves %q, the run moved %q", p.Moves, ran.Moved))
	}
	for _, step := range ran.Steps {
		if name, _, _ := strings.Cut(step, stepAt); !slices.Contains(p.Steps, name) {
			broken = append(broken, fmt.Sprintf("the run ran the step %q, the look lists %q", step, p.Steps))
		}
	}
	if !slices.Equal(p.Conflicts, ran.Conflicts) {
		broken = append(broken, fmt.Sprintf("the look leaves %q to a person, the run %q", p.Conflicts, ran.Conflicts))
	}
	return broken
}

// Unlisted is the subject of each check ran made that p does not list, in the
// order they ran.
func (p Promise) Unlisted(ran Ran) []string {
	var unlisted []string
	listed := slices.Clone(p.Checks)
	for _, subject := range ran.Checked {
		if i := slices.Index(listed, subject); i >= 0 {
			listed = slices.Delete(listed, i, i+1)
		} else {
			unlisted = append(unlisted, subject)
		}
	}
	return unlisted
}

// The files LoggedCheck and LoggedStep write to, in the git dir a
// repository's worktrees share: a declaration names no path of the test, so a
// line that declares them can be a template.
const (
	checksLog = "info/test-checks"
	stepsLog  = "info/test-steps"
)

func appendTo(log string) string {
	return ` >> "$(git rev-parse --path-format=absolute --git-path ` + log + `)"`
}

// LoggedCheck is an each_commit run line, as YAML, that notes the commit it
// ran at for RunOf.
var LoggedCheck = "'git log -1 --format=%s" + appendTo(checksLog) + "'"

// LoggedStep is a defer run line, as YAML, that notes for RunOf that it ran.
func LoggedStep(name string) string { return "'" + loggedStep(name) + "'" }

func loggedStep(name string) string {
	return `echo "` + name + stepAt + `$(git log -1 --format=%s)"` + appendTo(stepsLog)
}

// stepAt stands between a step's name and the commit it ran at.
const stepAt = " at "

// stepName is the name LoggedStep was given for the line run.
func stepName(run string) string {
	name, _, _ := strings.Cut(strings.TrimPrefix(run, `echo "`), stepAt)
	return name
}

// LookOf is what wt sync --json, with --stack when stack is set, promises of
// wt sync rebase <work>. The look may leave nothing behind.
func LookOf(t *testing.T, ctx *kit.Context, work string, stack bool) Promise {
	t.Helper()
	before := testkit.SyncState(t, ctx.Repo.MainRoot)
	opts := synccmd.SyncOptions{NoFetch: true, Probes: DockerUp()}
	if stack {
		opts.Stack = &synccmd.StackLook{Work: work}
	}
	o := OverviewJSONWith(t, ctx, opts)
	if diff := testkit.StateDiff(before, testkit.SyncState(t, ctx.Repo.MainRoot)); diff != "" {
		t.Errorf("the look changed the repository:\n%s", diff)
	}
	if o.Error != nil {
		t.Fatalf("the look: %s", *o.Error)
	}
	if stack {
		return stackPromise(t, o, work)
	}
	return worktreesPromise(t, o, work)
}

// worktreesPromise is the promise of a run of work and the worktrees stacked
// with it: none moves when one of them is refused, and one that stops on a
// conflict for a person does not. The look does not say which of a stack is
// on which, so a stop in one has no promise.
func worktreesPromise(t *testing.T, o synccmd.SyncOverview, work string) Promise {
	t.Helper()
	var p Promise
	refusal := ""
	stack := OverviewRow(t, o, work).Stack
	for _, m := range stack {
		row := OverviewRow(t, o, m.Work)
		if row.Verdict == synccmd.VerdictRefuse {
			refusal = *row.Reason
		}
		p.addChecksAndSteps(row)
		switch p.Conflicts = append(p.Conflicts, conflictsForAPerson(row)...); {
		case len(p.Conflicts) > 0 && len(stack) > 1:
			t.Fatalf("%s stops for a person in a stack: which of the others move is not known here", m.Work)
		case len(p.Conflicts) == 0 && row.Verdict == synccmd.VerdictProceed:
			p.Moves = append(p.Moves, m.Branch)
		}
	}
	if refusal != "" {
		return Promise{Refusal: refusal}
	}
	slices.Sort(p.Moves)
	return p
}

// stackPromise is the promise of a --stack run of work: its own branch, the
// layers no worktree holds and the side branches it carries, or nothing when
// the line is refused or stops for a person.
func stackPromise(t *testing.T, o synccmd.SyncOverview, work string) Promise {
	t.Helper()
	var p Promise
	row := OverviewRow(t, o, work)
	if row.Verdict != synccmd.VerdictProceed {
		p.Refusal = jsonout.Deref(row.Reason)
		return p
	}
	p.addChecksAndSteps(row)
	if p.Conflicts = conflictsForAPerson(row); len(p.Conflicts) > 0 {
		return p
	}
	p.Moves = append(p.Moves, *row.Branch)
	for _, l := range o.Stack.Layers {
		if !(wtsync.LayerHolder{State: l.State}).Holds() {
			p.Moves = append(p.Moves, l.Branch)
		}
	}
	for _, s := range o.Stack.SideBranches {
		if s.Carry {
			p.Moves = append(p.Moves, s.Branch)
		}
	}
	slices.Sort(p.Moves)
	return p
}

func (p *Promise) addChecksAndSteps(row synccmd.OverviewWorktree) {
	for _, c := range row.CheckCommits {
		p.Checks = append(p.Checks, c.Subject)
	}
	for _, d := range row.DeferredDeclared {
		p.Steps = append(p.Steps, stepName(d.Step))
	}
}

// conflictsForAPerson is the files of the first stop that is a person's: the
// look simulates none after it.
func conflictsForAPerson(row synccmd.OverviewWorktree) []string {
	var files []string
	if i := slices.IndexFunc(row.Stops, func(s synccmd.OverviewStop) bool { return s.Yours }); i >= 0 {
		for _, f := range row.Stops[i].Files {
			if !f.Resolved {
				files = append(files, f.Path)
			}
		}
	}
	slices.Sort(files)
	return files
}

// RunOf runs wt sync rebase <work>, with --stack when stack is set, and
// returns what it did, what it printed and the error it ended with.
func RunOf(t *testing.T, ctx *kit.Context, work string, stack bool) (Ran, string, error) {
	t.Helper()
	main := ctx.Repo.MainRoot
	before := branchTips(t, main)
	opts := NoAgents()
	if stack {
		opts.Stack = &synccmd.StackOptions{}
	}
	var human bytes.Buffer
	err := synccmd.SyncRebase(ctx, []string{work}, opts, &human)
	after := branchTips(t, main)
	var ran Ran
	for branch := range after {
		if after[branch] != before[branch] {
			ran.Moved = append(ran.Moved, branch)
		}
	}
	for branch := range before {
		if after[branch] == "" {
			t.Errorf("the run deleted %s", branch)
		}
	}
	slices.Sort(ran.Moved)
	worktrees, werr := ctx.Repo.Worktrees()
	if werr != nil {
		t.Fatal(werr)
	}
	for _, wt := range worktrees {
		ran.Conflicts = append(ran.Conflicts, lines(testkit.GitOut(t, wt.Path, "diff", "--name-only", "--diff-filter=U"))...)
	}
	slices.Sort(ran.Conflicts)
	ran.Checked = logged(t, main, checksLog)
	ran.Steps = logged(t, main, stepsLog)
	return ran, human.String(), err
}

// Branches is the names of the repository's local branches.
func Branches(t *testing.T, ctx *kit.Context) []string {
	t.Helper()
	return slices.Sorted(maps.Keys(branchTips(t, ctx.Repo.MainRoot)))
}

func branchTips(t *testing.T, main string) map[string]string {
	t.Helper()
	tips := map[string]string{}
	for _, line := range lines(testkit.GitOut(t, main, "for-each-ref", "--format=%(refname:lstrip=2) %(objectname)", "refs/heads/")) {
		branch, tip, _ := strings.Cut(line, " ")
		tips[branch] = tip
	}
	return tips
}

func logged(t *testing.T, main, name string) []string {
	t.Helper()
	common, err := git.CommonDir(main)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(common, name))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	return lines(string(raw))
}
