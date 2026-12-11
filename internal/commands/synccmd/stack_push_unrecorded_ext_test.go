package synccmd_test

import (
	"bytes"
	"encoding/json"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/anlindstrom/wt/internal/commands/kit"
	"github.com/anlindstrom/wt/internal/commands/synccmd/synccmdtest"
	"github.com/anlindstrom/wt/internal/commands/syncfix"
	"github.com/anlindstrom/wt/internal/commands/syncrun"
	"github.com/anlindstrom/wt/internal/commands/testkit"
	"github.com/anlindstrom/wt/internal/gittest"
	"github.com/anlindstrom/wt/internal/wtsync"
)

// unrecordedLine is wt#283's stack: layers layer-a..c with no worktree and
// the line tmp/line, in a worktree, at the top layer's tip. origin is a bare
// repository holding all of them under their own names. No wt run has
// touched the line.
type unrecordedLine struct {
	ctx                     *kit.Context
	main, path, bare, hooks string
	base                    string
	// old is each branch's tip as origin holds it.
	old map[string]string
}

var unrecordedLayers = []string{"layer-a", "layer-b", "layer-c"}

const unrecordedTop = "tmp/line"

func newUnrecordedLine(t *testing.T) *unrecordedLine {
	t.Helper()
	l := &unrecordedLine{old: map[string]string{}, hooks: filepath.Join(t.TempDir(), "pushes.log")}
	l.ctx, l.main = synccmdtest.OpenLine(t, func(main, wtDir string) {
		commit := func(file, msg string) string {
			gittest.WriteFile(t, filepath.Join(main, file), file+"\n")
			gittest.Git(t, main, "add", "-A")
			gittest.Git(t, main, "commit", "-q", "--no-verify", "-m", msg)
			return gittest.Git(t, main, "rev-parse", "HEAD")
		}
		l.base = commit("t.txt", "base")
		gittest.Git(t, main, "checkout", "-q", "-b", unrecordedTop)
		for _, layer := range unrecordedLayers {
			l.old[layer] = commit(layer+".txt", "feat("+layer+"): add it")
			gittest.Git(t, main, "branch", layer)
		}
		l.old[unrecordedTop] = l.old["layer-c"]
		gittest.Git(t, main, "checkout", "-q", "main")
		commit("trunk.txt", "feat: trunk's own")
		l.bare = filepath.Join(t.TempDir(), "origin.git")
		gittest.Git(t, main, "init", "-q", "--bare", l.bare)
		gittest.Git(t, main, "push", "-q", l.bare, "refs/heads/*:refs/heads/*")
		gittest.Git(t, main, "remote", "add", "origin", l.bare)
		gittest.Git(t, main, "fetch", "-q", "origin")
		l.path = filepath.Join(wtDir, "line")
		gittest.Git(t, main, "worktree", "add", "-q", l.path, unrecordedTop)
	})
	gittest.WriteExecutable(t, filepath.Join(l.bare, "hooks", "pre-receive"), "#!/bin/sh\necho push >> '"+l.hooks+"'\n")
	return l
}

// rewrite is the issue's rewrite, by plain git: git rebase -i rewords every
// commit of the line, and git branch -f moves each layer onto its new commit.
func (l *unrecordedLine) rewrite(t *testing.T) {
	t.Helper()
	testkit.GitIn(t, l.path, "-c", "sequence.editor=true", "rebase", "-q", "-i",
		"--exec", "git commit -q --amend --no-verify -m reworked", l.base)
	for i, layer := range unrecordedLayers {
		at := unrecordedTop + strings.Repeat("~", len(unrecordedLayers)-1-i)
		testkit.GitIn(t, l.main, "branch", "-f", layer, at)
	}
	for _, b := range l.branches() {
		if l.tip(t, b) == l.old[b] {
			t.Fatalf("%s was not rewritten", b)
		}
	}
}

func (l *unrecordedLine) branches() []string {
	return append(append([]string{}, unrecordedLayers...), unrecordedTop)
}

func (l *unrecordedLine) tip(t *testing.T, branch string) string {
	t.Helper()
	return testkit.GitOut(t, l.main, "rev-parse", "refs/heads/"+branch)
}

// unrecordedPush is the line's row of the result as a reader of --json has
// it: its result and its stack.push, empty where the row has none.
type unrecordedPush struct {
	Result     string
	Unrecorded bool
	Branches   []unrecordedPushed
	Refused    []struct{ Branch, Why string }
	// Dropped is the row's droppedRecord, nil where it has none.
	Dropped *droppedRecord
}

type unrecordedPushed struct {
	Branch, Remote, RemoteBranch, Rule, New, Outcome string
	Old, LeaseWhy                                    *string
	From                                             *struct{ Epoch int64 }
}

type droppedRecord struct {
	Runs       []struct{ Epoch int64 }
	Branches   []string
	Unrecorded bool
	Dropped    bool
}

// push is wt sync push tmp/line --stack --unrecorded --yes --json --full,
// with set changing the options: the row of the line, what a person reads,
// and the error.
func (l *unrecordedLine) push(t *testing.T, set func(*syncfix.PushLaterOptions)) (unrecordedPush, string, error) {
	t.Helper()
	var out, human bytes.Buffer
	opts := syncfix.PushLaterOptions{Unrecorded: true, Journal: syncrun.NewSyncRunJournal(&out, "sync push")}
	opts.Push = syncrun.PushAlways
	if set != nil {
		set(&opts)
	}
	err := syncfix.SyncPushLater(l.ctx, unrecordedTop, opts, &human)
	testkit.ValidateJSON(t, "sync-run", out.Bytes())
	var res struct {
		Worktrees []struct {
			Branch, Result string
			Stack          *struct{ Push *unrecordedPush }
			DroppedRecord  *droppedRecord
		}
	}
	if derr := json.Unmarshal(out.Bytes(), &res); derr != nil || len(res.Worktrees) != 1 || res.Worktrees[0].Branch != unrecordedTop {
		t.Fatalf("the result is not one row for %s: %v\n%s", unrecordedTop, derr, out.String())
	}
	row := unrecordedPush{}
	if s := res.Worktrees[0].Stack; s != nil && s.Push != nil {
		row = *s.Push
	}
	row.Result, row.Dropped = res.Worktrees[0].Result, res.Worktrees[0].DroppedRecord
	return row, human.String(), err
}

// cutShort is an --unrecorded push that ends as a dropped connection does:
// the remote took nothing and cannot be read back, so what the push leaves is
// the record it wrote of itself. git works again when it returns.
func (l *unrecordedLine) cutShort(t *testing.T) {
	t.Helper()
	gitBin, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	stub, path := t.TempDir(), os.Getenv("PATH")
	gittest.WriteExecutable(t, filepath.Join(stub, "git"), "#!/bin/sh\ncase \"$*\" in\n*'push --atomic'*|*ls-remote*)\n"+
		"echo 'fatal: the remote end hung up unexpectedly' >&2\nexit 128 ;;\nesac\nexec "+gitBin+" \"$@\"\n")
	t.Setenv("PATH", stub+string(os.PathListSeparator)+path)
	row, human, err := l.push(t, nil)
	t.Setenv("PATH", path)
	if err == nil || len(row.Branches) != 4 {
		t.Fatalf("a push whose connection dropped: err %v, row %+v\n%s", err, row, human)
	}
	for _, b := range row.Branches {
		if b.Outcome != "unknown" {
			t.Fatalf("%s: outcome %q, want unknown\n%s", b.Branch, b.Outcome, human)
		}
	}
	if rec, ok, rerr := wtsync.ReadPushRecord(l.main, unrecordedTop); rerr != nil || !ok || !rec.Unrecorded || len(rec.Items) != 4 {
		t.Fatalf("the push cut short did not leave its record: %+v %v %v\n%s", rec, ok, rerr, human)
	}
	if !strings.Contains(human, "the push record keeps layer-a, layer-b, layer-c, tmp/line") {
		t.Errorf("the push does not say what its record keeps\n%s", human)
	}
}

func (l *unrecordedLine) noRecord(t *testing.T) {
	t.Helper()
	if rec, ok, err := wtsync.ReadPushRecord(l.main, unrecordedTop); err != nil || ok {
		t.Errorf("a push record is left: %+v %v", rec, err)
	}
}

func dryRun(o *syncfix.PushLaterOptions) { o.DryRun = true }

// wt#283: a line rewritten by plain git is pushed in one atomic push, each
// branch over a lease on its remote-tracking ref, which is a tip the branch
// once had. The push is recorded before it is sent, nothing is left recorded
// after it, and a second push has nothing to send.
func TestPushUnrecordedSendsALineRewrittenByPlainGit(t *testing.T) {
	t.Parallel()
	skipShort(t)
	l := newUnrecordedLine(t)
	l.rewrite(t)
	record := filepath.Join(l.main, ".git", "wt-sync-push", url.PathEscape(unrecordedTop)+".json")
	recorded := filepath.Join(t.TempDir(), "recorded")
	gittest.WriteExecutable(t, filepath.Join(l.bare, "hooks", "pre-receive"),
		"#!/bin/sh\necho push >> '"+l.hooks+"'\nif [ -f '"+record+"' ]; then : > '"+recorded+"'; fi\n")
	row, human, err := l.push(t, nil)
	if err != nil {
		t.Fatalf("push: %v\n%s", err, human)
	}
	if _, serr := os.Stat(recorded); serr != nil {
		t.Errorf("the push was not recorded before it was sent: %v", serr)
	}
	for _, b := range l.branches() {
		if got, want := refIn(t, l.bare, b), l.tip(t, b); got != want {
			t.Errorf("origin/%s is at %s, want the rewritten tip %s\n%s", b, got, want, human)
		}
		if got, want := testkit.GitOut(t, l.main, "rev-parse", "refs/remotes/origin/"+b), l.tip(t, b); got != want {
			t.Errorf("the tracking ref of %s is at %s, want %s", b, got, want)
		}
	}
	if n := pushCount(t, l.hooks); n != 1 {
		t.Errorf("origin received %d pushes, want one atomic push\n%s", n, human)
	}
	if row.Result != "pushed" || !row.Unrecorded || len(row.Branches) != 4 {
		t.Fatalf("the row: %+v\n%s", row, human)
	}
	for _, b := range row.Branches {
		if b.Outcome != "pushed" || b.Old == nil || *b.Old != l.old[b.Branch] || b.New != l.tip(t, b.Branch) || b.LeaseWhy == nil {
			t.Errorf("%s: %+v, want pushed over the lease %s", b.Branch, b, l.old[b.Branch])
		}
	}
	l.noRecord(t)
	row, human, err = l.push(t, nil)
	if err != nil || pushCount(t, l.hooks) != 1 || row.Result != "skipped" || !strings.Contains(human, "nothing to push") {
		t.Errorf("a second push: err %v, result %q, want nothing to push\n%s", err, row.Result, human)
	}
}

// Another clone pushed to a layer since the last fetch: the lease fails, the
// atomic push moves nothing, the layer is named, and the advice is not an
// undo, since no run is behind the push.
func TestPushUnrecordedMovesNothingWhenARemoteMovedSinceTheFetch(t *testing.T) {
	t.Parallel()
	skipShort(t)
	l := newUnrecordedLine(t)
	l.rewrite(t)
	commitOnRemote(t, l.main, l.bare, "layer-b", "theirs", false)
	before, tips := bareRefs(t, l.bare), map[string]string{}
	for _, b := range l.branches() {
		tips[b] = l.tip(t, b)
	}
	row, human, err := l.push(t, nil)
	if err == nil {
		t.Fatalf("the push went over a remote that moved\n%s", human)
	}
	if bareRefs(t, l.bare) != before {
		t.Errorf("the remote changed under a failed atomic push\n%s", human)
	}
	if !strings.Contains(human, "layer-b moved under its lease") || !strings.Contains(human, "every local branch is unchanged") || strings.Contains(human, "wt sync undo") {
		t.Errorf("the push does not say layer-b moved under its lease, with advice of its own\n%s", human)
	}
	if len(row.Branches) != 4 {
		t.Errorf("the row: %+v, want every branch of the push", row)
	}
	for _, b := range row.Branches {
		want := "notSent"
		if b.Branch == "layer-b" {
			want = "leaseFailed"
		}
		if b.Outcome != want {
			t.Errorf("%s: outcome %q, want %q", b.Branch, b.Outcome, want)
		}
	}
	for _, b := range l.branches() {
		if l.tip(t, b) != tips[b] {
			t.Errorf("%s moved locally", b)
		}
	}
	l.noRecord(t)
}

// A fetch brought somebody else's push to a layer: its tracking ref is at a
// commit the branch never had, so no lease is taken from it. The layer is
// named and the whole push is refused, the layers under it included.
func TestPushUnrecordedRefusesALayerWhoseRemoteTipItNeverHad(t *testing.T) {
	t.Parallel()
	skipShort(t)
	l := newUnrecordedLine(t)
	l.rewrite(t)
	commitOnRemote(t, l.main, l.bare, "layer-b", "theirs", false)
	testkit.GitIn(t, l.main, "fetch", "-q", "origin")
	before, pushes := bareRefs(t, l.bare), pushCount(t, l.hooks)
	row, human, err := l.push(t, nil)
	if err == nil || !strings.Contains(err.Error(), "layer-b") {
		t.Fatalf("err %v, want a refusal naming layer-b\n%s", err, human)
	}
	if bareRefs(t, l.bare) != before || pushCount(t, l.hooks) != pushes {
		t.Errorf("something was pushed\n%s", human)
	}
	if !strings.Contains(human, "origin/layer-b has commits this branch never had") {
		t.Errorf("the refusal does not say why layer-b has no lease\n%s", human)
	}
	if row.Result != "refused" || len(row.Branches) != 0 || len(row.Refused) != 1 || row.Refused[0].Branch != "layer-b" {
		t.Errorf("the row: %+v, want refused for layer-b alone", row)
	}
	l.noRecord(t)
}

// A layer moved back by hand is behind its remote branch, at a tip it once
// had. It has no safe push and the whole push is refused, and the reason does
// not say the branch never had the commits it was moved back from.
func TestPushUnrecordedSaysALayerBehindItsRemoteWasMovedBack(t *testing.T) {
	t.Parallel()
	skipShort(t)
	l := newUnrecordedLine(t)
	testkit.WriteFile(t, l.path, "more.txt", "more\n")
	testkit.GitIn(t, l.path, "add", "-A")
	testkit.GitIn(t, l.path, "commit", "-q", "--no-verify", "-m", "feat(layer-c): add more")
	testkit.GitIn(t, l.main, "branch", "-f", "layer-c", unrecordedTop)
	testkit.GitIn(t, l.main, "push", "-q", "origin", "layer-c", unrecordedTop)
	testkit.GitIn(t, l.main, "branch", "-f", "layer-c", l.old["layer-c"])
	before, pushes := bareRefs(t, l.bare), pushCount(t, l.hooks)
	row, human, err := l.push(t, nil)
	if err == nil || !strings.Contains(err.Error(), "layer-c") {
		t.Fatalf("err %v, want a refusal naming layer-c\n%s", err, human)
	}
	if bareRefs(t, l.bare) != before || pushCount(t, l.hooks) != pushes {
		t.Errorf("something was pushed\n%s", human)
	}
	if len(row.Refused) != 1 || row.Refused[0].Branch != "layer-c" {
		t.Fatalf("the row: %+v, want refused for layer-c alone\n%s", row, human)
	}
	why := row.Refused[0].Why
	if strings.Contains(why, "never had") || !strings.Contains(why, "origin/layer-c has commits this branch was moved back from") {
		t.Errorf("the refusal does not say layer-c was moved back from what origin/layer-c has: %s", why)
	}
	if !strings.Contains(human, why) {
		t.Errorf("the reason a person reads is not the one --json gives\n%s", human)
	}
}

// An --unrecorded push cut short leaves the record it wrote. The flag then
// refuses the line and says whose record it is, and the plain push takes it up
// over the leases the first push took, names no run for it, and removes it.
func TestPushUnrecordedCutShortIsTakenUpByThePlainPush(t *testing.T) {
	skipShort(t)
	l := newUnrecordedLine(t)
	l.rewrite(t)
	l.cutShort(t)
	before := bareRefs(t, l.bare)
	_, human, err := l.push(t, nil)
	if err == nil {
		t.Fatalf("--unrecorded went on beside the record of a push cut short\n%s", human)
	}
	for _, want := range []string{"an --unrecorded push wrote it and did not finish", "wt sync push tmp/line --stack pushes it", "wt sync push tmp/line --stack --forget drops it"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not say %q: %v", want, err)
		}
	}
	if bareRefs(t, l.bare) != before || pushCount(t, l.hooks) != 0 {
		t.Fatalf("something was pushed\n%s", human)
	}

	row, human, err := l.push(t, func(o *syncfix.PushLaterOptions) { o.Unrecorded = false })
	if err != nil {
		t.Fatalf("the plain push of the record: %v\n%s", err, human)
	}
	if !strings.Contains(human, "tmp/line: the push an --unrecorded push of ") || !strings.Contains(human, " did not finish, 4 branches") {
		t.Errorf("the push does not say whose record it pushes\n%s", human)
	}
	if n := pushCount(t, l.hooks); n != 1 {
		t.Errorf("origin received %d pushes, want one atomic push\n%s", n, human)
	}
	if row.Result != "pushed" || len(row.Branches) != 4 {
		t.Fatalf("the row: %+v\n%s", row, human)
	}
	for _, b := range row.Branches {
		if b.Outcome != "pushed" || b.Old == nil || *b.Old != l.old[b.Branch] || b.New != l.tip(t, b.Branch) {
			t.Errorf("%s: %+v, want pushed over the lease %s the first push took", b.Branch, b, l.old[b.Branch])
		}
		if b.From != nil {
			t.Errorf("%s: from is run %d, want null: no run recorded it", b.Branch, b.From.Epoch)
		}
		if got := refIn(t, l.bare, b.RemoteBranch); got != b.New {
			t.Errorf("origin/%s is at %s, want %s", b.RemoteBranch, got, b.New)
		}
	}
	l.noRecord(t)
}

// --forget drops the record of an --unrecorded push cut short and says what
// it is: no run wrote it, so none is named or listed.
func TestForgetNamesTheRecordOfAnUnrecordedPushCutShort(t *testing.T) {
	skipShort(t)
	l := newUnrecordedLine(t)
	l.rewrite(t)
	l.cutShort(t)
	before := bareRefs(t, l.bare)
	row, human, err := l.push(t, func(o *syncfix.PushLaterOptions) { o.Unrecorded, o.Forget = false, true })
	if err != nil {
		t.Fatalf("--forget: %v\n%s", err, human)
	}
	if strings.Contains(human, "run 0") || !strings.Contains(human, "dropped the push record of an --unrecorded push that did not finish: layer-a, layer-b, layer-c, tmp/line") {
		t.Errorf("--forget does not name the record as an --unrecorded push's\n%s", human)
	}
	if d := row.Dropped; d == nil || !d.Dropped || !d.Unrecorded || len(d.Runs) != 0 || len(d.Branches) != 4 {
		t.Errorf("droppedRecord: %+v, want unrecorded, no runs and the 4 branches", d)
	}
	if bareRefs(t, l.bare) != before || pushCount(t, l.hooks) != 0 {
		t.Errorf("--forget pushed\n%s", human)
	}
	l.noRecord(t)
}

// A run that recorded its push after an --unrecorded push was cut short
// shares the record with it. The push and --forget name that entry as the
// --unrecorded push: it has no epoch, and is no run 0.
func TestPushLaterNamesNoRunForAnUnrecordedPushBesideARun(t *testing.T) {
	skipShort(t)
	l := newUnrecordedLine(t)
	l.rewrite(t)
	l.cutShort(t)
	left, _, err := wtsync.ReadPushRecord(l.main, unrecordedTop)
	if err != nil {
		t.Fatal(err)
	}
	run := &wtsync.PushRecord{Branch: left.Branch, Work: left.Work, Path: left.Path, Epoch: 7, Written: time.Now(),
		Head: left.Head, Base: left.Base, Commits: left.Commits, Subject: left.Subject, LayersRead: true, Layers: left.Layers, Items: left.Items}
	if _, err := wtsync.AddPushRun(l.main, run); err != nil {
		t.Fatal(err)
	}
	_, human, err := l.push(t, func(o *syncfix.PushLaterOptions) { o.Unrecorded, o.DryRun = false, true })
	if err != nil {
		t.Fatalf("--dry-run: %v\n%s", err, human)
	}
	for _, want := range []string{
		"tmp/line: the push 1 unpushed run and an --unrecorded push that did not finish left for later (",
		"[lease from the --unrecorded push, ",
		"; tip from run 7, ",
	} {
		if !strings.Contains(human, want) {
			t.Errorf("--dry-run does not say %q\n%s", want, human)
		}
	}
	if strings.Contains(human, "run 0") {
		t.Errorf("--dry-run names a run 0\n%s", human)
	}
	row, human, err := l.push(t, func(o *syncfix.PushLaterOptions) { o.Unrecorded, o.Forget, o.DryRun = false, true, true })
	if err != nil {
		t.Fatalf("--forget --dry-run: %v\n%s", err, human)
	}
	for _, want := range []string{"would drop the push record of 1 run and an --unrecorded push that did not finish: ", "    the --unrecorded push, ", "    run 7, "} {
		if !strings.Contains(human, want) {
			t.Errorf("--forget --dry-run does not say %q\n%s", want, human)
		}
	}
	if d := row.Dropped; d == nil || d.Dropped || !d.Unrecorded || len(d.Runs) != 1 || d.Runs[0].Epoch != 7 {
		t.Errorf("droppedRecord: %+v, want unrecorded beside run 7, nothing dropped", d)
	}
}

// A line with a push record has its leases there: the flag refuses, and
// points at the push of the record and at --forget.
func TestPushUnrecordedRefusesALineWithAPushRecord(t *testing.T) {
	t.Parallel()
	skipShort(t)
	l := newUnrecordedLine(t)
	l.rewrite(t)
	rec := &wtsync.PushRecord{Branch: unrecordedTop, Work: unrecordedTop, Epoch: 7, Written: time.Now(), Head: l.old[unrecordedTop], Base: l.base, LayersRead: true}
	if err := wtsync.WritePushRecord(l.main, rec); err != nil {
		t.Fatal(err)
	}
	before := bareRefs(t, l.bare)
	_, human, err := l.push(t, nil)
	if err == nil {
		t.Fatalf("the push went on beside a push record\n%s", human)
	}
	for _, want := range []string{"a push record", "wt sync push tmp/line --stack --forget", "wt sync push tmp/line --stack pushes"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not say %q: %v", want, err)
		}
	}
	if bareRefs(t, l.bare) != before || pushCount(t, l.hooks) != 0 {
		t.Errorf("something was pushed\n%s", human)
	}
	if now, ok, rerr := wtsync.ReadPushRecord(l.main, unrecordedTop); rerr != nil || !ok || now.Epoch != 7 {
		t.Errorf("the record did not stay: %+v %v %v", now, ok, rerr)
	}
}

// The look is the push: --dry-run names each branch with its remote branch,
// lease and new tip, and why the lease is that, pushes nothing, records
// nothing and takes no lock; the push then sends exactly those rows.
func TestPushUnrecordedDryRunSaysWhatThePushSends(t *testing.T) {
	t.Parallel()
	skipShort(t)
	l := newUnrecordedLine(t)
	l.rewrite(t)
	before := bareRefs(t, l.bare)
	look, human, err := l.push(t, dryRun)
	if err != nil {
		t.Fatalf("--dry-run: %v\n%s", err, human)
	}
	if bareRefs(t, l.bare) != before || pushCount(t, l.hooks) != 0 {
		t.Fatalf("--dry-run pushed\n%s", human)
	}
	l.noRecord(t)
	gitDir, err := wtsync.GitDir(l.path)
	if err != nil {
		t.Fatal(err)
	}
	if _, serr := os.Stat(filepath.Join(gitDir, "wt-sync.lock")); !os.IsNotExist(serr) {
		t.Errorf("--dry-run left a lock: %v", serr)
	}
	if look.Result != "skipped" || len(look.Branches) != 4 {
		t.Fatalf("the look: %+v\n%s", look, human)
	}
	for _, b := range l.branches() {
		want := "would push " + b + "  origin/" + b + " (its own name)  " + l.old[b][:7] + " → " + l.tip(t, b)[:7] + "  [lease: origin/" + b + " as last fetched, a tip " + b + " once had]"
		if !strings.Contains(human, want) {
			t.Errorf("--dry-run does not say %q\n%s", want, human)
		}
	}
	ran, human, err := l.push(t, nil)
	if err != nil {
		t.Fatalf("push: %v\n%s", err, human)
	}
	if len(ran.Branches) != len(look.Branches) {
		t.Fatalf("the push sent %d branches, the look promised %d", len(ran.Branches), len(look.Branches))
	}
	for i, planned := range look.Branches {
		sent := ran.Branches[i]
		if planned.Outcome != "planned" || sent.Outcome != "pushed" {
			t.Errorf("%s: the look's outcome %q, the push's %q", planned.Branch, planned.Outcome, sent.Outcome)
		}
		planned.Outcome, sent.Outcome = "", ""
		if planned.Old == nil || sent.Old == nil || *planned.Old != *sent.Old || planned.LeaseWhy == nil || sent.LeaseWhy == nil || *planned.LeaseWhy != *sent.LeaseWhy {
			t.Errorf("%s: the look's lease %v (%v), the push's %v (%v)", planned.Branch, planned.Old, planned.LeaseWhy, sent.Old, sent.LeaseWhy)
		}
		planned.Old, sent.Old, planned.LeaseWhy, sent.LeaseWhy = nil, nil, nil, nil
		if planned != sent {
			t.Errorf("the look promised %+v, the push sent %+v", planned, sent)
		}
		if got := refIn(t, l.bare, sent.RemoteBranch); got != planned.New {
			t.Errorf("origin/%s is at %s, the look promised %s", sent.RemoteBranch, got, planned.New)
		}
	}
}

// A layer origin has no branch for is created only where wt sync push-to
// recorded its destination, over the lease that it does not exist. With none
// recorded it is left out and named, and the rest of the line goes.
func TestPushUnrecordedCreatesANewLayerOnlyAtARecordedDestination(t *testing.T) {
	t.Parallel()
	skipShort(t)
	l := newUnrecordedLine(t)
	l.rewrite(t)
	testkit.WriteFile(t, l.path, "d.txt", "d\n")
	testkit.GitIn(t, l.path, "add", "-A")
	testkit.GitIn(t, l.path, "commit", "-q", "--no-verify", "-m", "feat(layer-d): add it")
	testkit.GitIn(t, l.main, "branch", "layer-d", unrecordedTop)

	row, human, err := l.push(t, nil)
	if err != nil {
		t.Fatalf("push: %v\n%s", err, human)
	}
	if got := testkit.GitOut(t, l.bare, "for-each-ref", "refs/heads/layer-d", "refs/heads/feat/d"); got != "" {
		t.Fatalf("a layer with no destination recorded was created: %s\n%s", got, human)
	}
	if !strings.Contains(human, "= layer-d left out: "+wtsync.NoRemoteBranchYet) || !strings.Contains(human, "wt sync push-to --branch 'layer-d' <remote>/<name>") {
		t.Errorf("the push does not name layer-d and how to record its destination\n%s", human)
	}
	if len(row.Branches) != 4 || refIn(t, l.bare, unrecordedTop) != l.tip(t, unrecordedTop) {
		t.Errorf("the rest of the line did not go: %+v\n%s", row.Branches, human)
	}

	testkit.GitIn(t, l.main, "config", "branch.layer-d.wtPushTo", "origin feat/d")
	pushes := pushCount(t, l.hooks)
	row, human, err = l.push(t, nil)
	if err != nil {
		t.Fatalf("push: %v\n%s", err, human)
	}
	if got, want := refIn(t, l.bare, "feat/d"), l.tip(t, "layer-d"); got != want {
		t.Errorf("origin/feat/d is at %s, want %s\n%s", got, want, human)
	}
	if n := pushCount(t, l.hooks) - pushes; n != 1 {
		t.Errorf("%d pushes, want one\n%s", n, human)
	}
	if b := row.Branches; len(b) != 1 || b[0].Branch != "layer-d" || b[0].Old != nil || b[0].Rule != "recorded" || b[0].Outcome != "pushed" {
		t.Errorf("the push: %+v, want layer-d alone, created at its recorded destination", b)
	}
	if noted := testkit.GitOut(t, l.main, "config", "--get-all", "branch.layer-d.wtPushed"); !strings.Contains(noted, "feat/d") {
		t.Errorf("the publication of layer-d is not noted: %q", noted)
	}
	l.noRecord(t)

	// Published once and deleted on the remote since: it is not created again.
	testkit.GitIn(t, l.bare, "update-ref", "-d", "refs/heads/feat/d")
	testkit.GitIn(t, l.main, "fetch", "-q", "--prune", "origin")
	pushes = pushCount(t, l.hooks)
	_, human, err = l.push(t, nil)
	if err != nil {
		t.Fatalf("push: %v\n%s", err, human)
	}
	if got := testkit.GitOut(t, l.bare, "for-each-ref", "refs/heads/feat/d"); got != "" || pushCount(t, l.hooks) != pushes {
		t.Errorf("a layer whose remote branch was deleted was created again: %q\n%s", got, human)
	}
	if !strings.Contains(human, "= layer-d left out: ") {
		t.Errorf("the push does not say layer-d is left out\n%s", human)
	}
}

// A line something is still moving is not published: a git rebase stopped in
// its worktree, or a wt run that left its state there.
func TestPushUnrecordedRefusesALineInProgress(t *testing.T) {
	t.Parallel()
	skipShort(t)
	l := newUnrecordedLine(t)
	l.rewrite(t)
	before := bareRefs(t, l.bare)
	refused := func(what, want string) {
		t.Helper()
		_, human, err := l.push(t, nil)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: err %v, want a refusal saying %q\n%s", what, err, want, human)
		}
		if bareRefs(t, l.bare) != before || pushCount(t, l.hooks) != 0 {
			t.Errorf("%s: something was pushed\n%s", what, human)
		}
	}
	testkit.GitTry(t, l.path, "-c", "sequence.editor=true", "rebase", "-q", "-i", "--exec", "false", l.base)
	refused("a rebase stopped in the line's worktree", "a rebase is in progress in "+l.path)
	testkit.GitIn(t, l.path, "rebase", "--abort")

	gitDir, err := wtsync.GitDir(l.path)
	if err != nil {
		t.Fatal(err)
	}
	if err := wtsync.WriteState(gitDir, wtsync.State{}); err != nil {
		t.Fatal(err)
	}
	refused("a wt run's state in the line's worktree", "wt sync resume tmp/line")
}

// The push holds the line's lock while it asks, reads the line again after
// the answer, and sends nothing when what it would push is no longer what was
// asked about.
func TestPushUnrecordedReadsAgainAfterTheQuestion(t *testing.T) {
	t.Parallel()
	skipShort(t)
	l := newUnrecordedLine(t)
	l.rewrite(t)
	before := bareRefs(t, l.bare)
	gitDir, err := wtsync.GitDir(l.path)
	if err != nil {
		t.Fatal(err)
	}
	var asked []string
	_, human, err := l.push(t, func(o *syncfix.PushLaterOptions) {
		o.Push = syncrun.PushAsk
		o.ConfirmPush = func(branches []string) bool {
			asked = branches
			if _, serr := os.Stat(filepath.Join(gitDir, "wt-sync.lock")); serr != nil {
				t.Errorf("the line is not locked while the push asks: %v", serr)
			}
			testkit.GitIn(t, l.main, "branch", "-f", "layer-a", l.old["layer-a"])
			return true
		}
	})
	if err == nil || !strings.Contains(err.Error(), "changed while the question waited") {
		t.Fatalf("err %v, want a refusal for what changed while the question waited\n%s", err, human)
	}
	if strings.Join(asked, " ") != strings.Join(l.branches(), " ") {
		t.Errorf("asked about %v, want every branch of the line", asked)
	}
	if bareRefs(t, l.bare) != before || pushCount(t, l.hooks) != 0 {
		t.Errorf("something was pushed\n%s", human)
	}
}
