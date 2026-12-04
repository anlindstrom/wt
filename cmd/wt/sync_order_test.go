package main

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/anlindstrom/wt/internal/commands/synccmd/synccmdtest"
	"github.com/anlindstrom/wt/internal/commands/testkit"
	"github.com/anlindstrom/wt/internal/gittest"
)

type orderJSON struct {
	Commit *struct {
		SHA     string `json:"sha"`
		Message string `json:"message"`
	} `json:"commit"`
	Moved *struct {
		SHA     string `json:"sha"`
		Subject string `json:"subject"`
	} `json:"moved"`
	Refusal *string `json:"refusal"`
}

func decodeOrder(t *testing.T, out string) orderJSON {
	t.Helper()
	testkit.ValidateJSON(t, "sync-order", []byte(out))
	var o orderJSON
	if err := json.Unmarshal([]byte(out), &o); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	return o
}

// wt sync order writes only a move the fold takes, with full ids, and the
// look of the line then shows it.
func TestSyncOrderWritesOnlyAMoveTheFoldTakes(t *testing.T) {
	if testing.Short() {
		t.Skip("integration: a stack over real repositories and worktrees")
	}
	ctx, s, _ := synccmdtest.MoveLineShaped(t, gittest.MoveShape{Interior: true}, "", false)
	main := ctx.Repo.MainRoot
	t.Chdir(main)
	old := testkit.GitOut(t, main, "rev-parse", gittest.MoveTmp)
	desk := testkit.GitOut(t, main, "rev-parse", "l1")
	after := testkit.GitOut(t, main, "rev-parse", "l3")

	// Already there: refused, and the branch stays.
	out, err := runStreams("sync", "order", gittest.MoveTmp, gittest.MoveBetween, "--after", gittest.MoveTarget, "--json")
	o := decodeOrder(t, out)
	if err == nil || o.Commit != nil || o.Refusal == nil {
		t.Errorf("err %v, json %s", err, out)
	}
	out, err = runStreams("sync", "order", gittest.MoveTmp, "l3", "--before", gittest.MoveTarget, "--json")
	if o = decodeOrder(t, out); err == nil || o.Moved != nil || o.Refusal == nil || !strings.Contains(*o.Refusal, "names no commit") {
		t.Errorf("a branch name was taken for a commit: err %v, json %s", err, out)
	}
	if got := testkit.GitOut(t, main, "rev-parse", gittest.MoveTmp); got != old {
		t.Fatalf("a refused order wrote %s", got)
	}

	// A line with no layer is one the run refuses: nothing is written on it.
	for _, l := range s.Layers {
		testkit.GitIn(t, main, "branch", "-m", l, "backup/"+l)
	}
	out, err = runStreams("sync", "order", gittest.MoveTmp, gittest.MoveAfter, "--before", desk, "--json")
	if o = decodeOrder(t, out); err == nil || o.Commit != nil || o.Refusal == nil || !strings.Contains(*o.Refusal, "no layer branch") {
		t.Errorf("err %v, json %s", err, out)
	}
	if got := testkit.GitOut(t, main, "rev-parse", gittest.MoveTmp); got != old {
		t.Fatalf("a refused order wrote %s", got)
	}
	for _, l := range s.Layers {
		testkit.GitIn(t, main, "branch", "-m", "backup/"+l, l)
	}

	out, err = runStreams("sync", "order", gittest.MoveTmp, gittest.MoveAfter, "--before", desk, "--json")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	o = decodeOrder(t, out)
	want := "order! " + after + " " + gittest.MoveAfter + "\n\nBefore: " + desk + "\n"
	if o.Commit == nil || o.Commit.Message != want {
		t.Fatalf("json %s, want the message %q", out, want)
	}
	if got := testkit.GitOut(t, main, "rev-parse", gittest.MoveTmp); got != o.Commit.SHA {
		t.Errorf("%s is at %s, want %s", gittest.MoveTmp, got, o.Commit.SHA)
	}
	if got := testkit.GitOut(t, s.Path, "status", "--porcelain"); got != "" {
		t.Errorf("status %q", got)
	}
	out, err = runStreams("sync", gittest.MoveTmp, "--stack", "--autosquash", "--no-fetch")
	if err != nil || !strings.Contains(out, "1 reorder in place") || !strings.Contains(out, "--expect") {
		t.Errorf("look: %v\n%s", err, out)
	}
}

func TestSyncOrderUsageMistakes(t *testing.T) {
	t.Chdir(t.TempDir())
	for _, args := range [][]string{
		{"sync", "order", "w", "a"},
		{"sync", "order", "w", "a", "--before", "b", "--after", "c", "--json"},
	} {
		out, err := runStreams(args...)
		var u usageError
		if !errors.As(err, &u) || !strings.Contains(err.Error(), "--before and --after") || strings.HasPrefix(out, "{") {
			t.Errorf("%v: err %v, stdout %q", args, err, out)
		}
	}
}

// An edit run of a line with a pending order! commit is refused, and an
// undeclared repository gets no marker.
func TestSyncOrderAndEditRefusalsFromTheCommandLine(t *testing.T) {
	if testing.Short() {
		t.Skip("integration: a stack over real repositories and worktrees")
	}
	ctx, _, _ := synccmdtest.MoveLineShaped(t, gittest.MoveShape{Interior: true}, "", false)
	main := ctx.Repo.MainRoot
	t.Chdir(main)
	desk := testkit.GitOut(t, main, "rev-parse", "l1")
	if out, err := runStreams("sync", "order", gittest.MoveTmp, gittest.MoveAfter, "--before", desk); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	marked := testkit.GitOut(t, main, "rev-parse", gittest.MoveTmp)
	out, err := runStreams("sync", "rebase", gittest.MoveTmp, "--stack", "--edit", desk, "--no-fetch")
	if err == nil || !strings.Contains(err.Error(), "cannot be made by an edit run") {
		t.Errorf("err %v\n%s", err, out)
	}
	if got := testkit.GitOut(t, main, "rev-parse", gittest.MoveTmp); got != marked {
		t.Errorf("a refused edit moved %s", got)
	}

	testkit.GitIn(t, main, "rm", "-q", ".wt-sync.yaml")
	testkit.GitIn(t, main, "commit", "-q", "--no-verify", "-m", "chore: undeclare")
	testkit.GitIn(t, main, "fetch", "-q", "origin")
	out, err = runStreams("sync", "order", gittest.MoveTmp, gittest.MoveBetween, "--before", desk, "--json")
	if o := decodeOrder(t, out); err == nil || o.Commit != nil || o.Refusal == nil || !strings.Contains(*o.Refusal, "declares no") {
		t.Errorf("err %v, json %s", err, out)
	}
	if got := testkit.GitOut(t, main, "rev-parse", gittest.MoveTmp); got != marked {
		t.Errorf("a refused order wrote %s", got)
	}
}
