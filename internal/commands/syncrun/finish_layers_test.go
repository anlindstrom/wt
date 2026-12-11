package syncrun

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/anlindstrom/wt/internal/wtsync"
)

// The builder takes the four inputs a run and a resume differ in from the
// caller and everything else from the record and the result.
func TestCheckAndMoveInputForTakesWhatDiffersFromTheCaller(t *testing.T) {
	t.Parallel()
	rec := &wtsync.StackRecord{Onto: "abc", Force: true}
	res := wtsync.Result{NewTip: "new", Emptied: []wtsync.Dropped{{Subject: "x"}}}
	own := &wtsync.Own{}
	now := time.Unix(100, 0)
	lerr := errors.New("no sessions")
	got := checkAndMoveInputFor(rec, res, &wtsync.Config{}, now, nil, lerr, CallerInput{
		OldTip: "old", Own: own, Stopped: []string{"p"}, Confirmed: true, Unchecked: []string{"u"}})
	if got.Record != rec || got.OldTip != "old" || got.NewTip != "new" || got.Onto != "abc" || got.Own != own ||
		!errors.Is(got.ListErr, lerr) || !got.Force || !got.Now.Equal(now) || !got.Confirmed ||
		!slices.Equal(got.Stopped, []string{"p"}) || len(got.Dropped) != 1 || !slices.Equal(got.Unchecked, []string{"u"}) {
		t.Fatalf("%+v", got)
	}
}
