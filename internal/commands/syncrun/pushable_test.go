package syncrun

import (
	"io"
	"path/filepath"
	"testing"
	"time"

	"github.com/anlindstrom/wt/internal/commands/kit"
	"github.com/anlindstrom/wt/internal/git"
	"github.com/anlindstrom/wt/internal/gittest"
	"github.com/anlindstrom/wt/internal/wtsync"
)

// rebasedLine is a line of one layer, s1, below its own branch, line, as a
// rebase of it left them: the line at its new tip, the layer still at its old
// one, and the marker where the layer goes.
func rebasedLine(t *testing.T) (*kit.Context, checkAndMoveInput) {
	t.Helper()
	parent, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dir := gittest.NewRepo(t, parent, "r")
	commit := func(name string) string {
		gittest.WriteFile(t, filepath.Join(dir, name), name+"\n")
		gittest.Git(t, dir, "add", "-A")
		gittest.Git(t, dir, "commit", "-q", "-m", name)
		return gittest.Git(t, dir, "rev-parse", "HEAD")
	}
	base := commit("base")
	gittest.Git(t, dir, "checkout", "-q", "-b", "line")
	layer := commit("layer")
	gittest.Git(t, dir, "branch", "s1")
	oldTip := commit("top")
	gittest.Git(t, dir, "checkout", "-q", "main")
	onto := commit("trunk")
	gittest.Git(t, dir, "checkout", "-q", "line")
	gittest.Git(t, dir, "rebase", "-q", "main")
	newTip := gittest.Git(t, dir, "rev-parse", "HEAD")
	const marker = "refs/wt-stack-map/9/1"
	gittest.Git(t, dir, "update-ref", marker, "HEAD~1")
	ctx, err := kit.Open(dir, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	rec := &wtsync.StackRecord{Format: wtsync.StackFormat, Epoch: 9, Work: "line", Branch: "line", Path: dir, Onto: onto,
		Line: wtsync.Line{Branch: "line", Base: base, Head: oldTip, Commits: []string{layer, oldTip},
			Layers: []wtsync.LineLayer{{Branch: "s1", Tip: layer, Count: 1, Subject: "layer"}}},
		Plans: []wtsync.LayerPlan{{Branch: "s1", Old: layer, Ref: marker, Expect: 1, Subject: "layer", Mapped: wtsync.MappedTip}},
		Pushes: []wtsync.BranchPush{{Branch: "s1", Own: wtsync.OwnNone, Why: wtsync.NoRemoteBranchYet},
			{Branch: "line", Remote: "origin", RemoteBranch: "line", Lease: oldTip, Seen: wtsync.SeenBranch{Remote: "origin", Branch: "line"}}}}
	return ctx, checkAndMoveInput{CallerInput: CallerInput{Head: newTip, OldTip: oldTip, Confirmed: true}, Record: rec, NewTip: newTip, Onto: onto, Now: time.Now()}
}

// A stack the finish did not verify is not pushed, and KeepStackPush leaves
// the record an earlier run kept as it was.
func TestOnlyAStackItsFinishVerifiedIsPushedOrKept(t *testing.T) {
	t.Parallel()
	const earlier = 7
	type ending struct{ pushable, refused, restored, failed, held bool }
	for _, c := range []struct {
		name  string
		given func(t *testing.T, in *checkAndMoveInput)
		want  ending
	}{
		{"layers moved", func(*testing.T, *checkAndMoveInput) {}, ending{pushable: true}},
		{"a layer held", func(t *testing.T, in *checkAndMoveInput) {
			gittest.Git(t, in.Record.Path, "update-ref", "refs/heads/s1", in.Record.Line.Base)
		}, ending{pushable: true, held: true}},
		{"layers left alone", func(t *testing.T, in *checkAndMoveInput) {
			if err := wtsync.MarkAlone(in.Record.Path, in.Record.Epoch); err != nil {
				t.Fatal(err)
			}
		}, ending{pushable: true}},
		{"guard refused", func(_ *testing.T, in *checkAndMoveInput) {
			in.Record.Reorders, in.Confirmed = []wtsync.Reorder{{}}, false
		}, ending{refused: true}},
		{"line restored", func(_ *testing.T, in *checkAndMoveInput) {
			in.Record.Edit = &wtsync.EditStop{Commit: in.OldTip}
		}, ending{refused: true, restored: true}},
		{"finish failed", func(_ *testing.T, in *checkAndMoveInput) {
			in.Record.Moves = []wtsync.LayerMove{{Branch: "s1", Result: wtsync.MoveMoving}}
		}, ending{failed: true}},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			ctx, in := rebasedLine(t)
			c.given(t, &in)
			run, _, err := checkAndMoveLayers(ctx, io.Discard, in)
			got := ending{run.Pushable(), run.Refused(), run.Restored(), err != nil, run.Report.Layers[0].Held != nil}
			if got != c.want {
				t.Errorf("ended %+v, want %+v (refusal %q, error %v)", got, c.want, str(run.Report.Refusal), err)
			}
			if err := wtsync.WritePushRecord(ctx.Repo.MainRoot, &wtsync.PushRecord{Branch: "line", Work: "line", Epoch: earlier, Written: time.Now(), Head: in.OldTip, LayersRead: true}); err != nil {
				t.Fatal(err)
			}
			KeepStackPush(ctx, io.Discard, run, []PushTarget{{Work: "line", Branch: "line"}}, in.NewTip)
			newest := int64(earlier)
			if c.want.pushable {
				newest = in.Record.Epoch
			}
			if got, ok, err := wtsync.ReadPushRecord(ctx.Repo.MainRoot, "line"); err != nil || !ok || got.Epoch != newest {
				t.Errorf("push record %+v %v %v, want its newest run to be %d", got, ok, err, newest)
			}
		})
	}
	var none *StackRun
	if none.Pushable() {
		t.Error("no stack is pushable")
	}
}

// The words in the parentheses are the remote's own.
func TestARejectionsReasonIsPrintable(t *testing.T) {
	err := &git.Error{Stderr: "To https://host.example/r\n ! [remote rejected] a -> b (\x1b[2Jsee https://sEcReT@host.example/why)\n"}
	if got, want := refusals(err)["b"], "[2Jsee https://host.example/why"; got != want {
		t.Errorf("reason %q, want %q", got, want)
	}
}
