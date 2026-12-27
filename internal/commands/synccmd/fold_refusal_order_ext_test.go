package synccmd_test

import (
	"bytes"
	"strings"
	"testing"

	"github.com/anlindstrom/wt/internal/commands/synccmd"
	"github.com/anlindstrom/wt/internal/commands/synccmd/synccmdtest"
)

// Where two things refuse a fold, the text look, the --json look and the run
// name the same one: what the line holds, then another run's lock, then a
// need that does not answer.
func TestFoldLookAndRunNameTheSameRefusalOfTwo(t *testing.T) {
	t.Parallel()
	skipShort(t)
	const needs = "defer:\n  - run: 'true'\n    needs: [docker]\n"
	const fixup, lock = `names no commit earlier on the line ("absent")`, "locked: locked by pid"
	for _, tc := range []struct {
		name, absent string
		down, locked bool
		want, not    string
		line         lineStep
	}{
		{"a fixup and a need", "fixup! absent", true, false, fixup, "docker", twoLayers},
		{"a fixup and a lock", "fixup! absent", false, true, fixup, "locked", twoLayers},
		{"a need and a lock", "", true, true, lock, "docker, which did not answer", twoLayers},
		{"a fixup and a need, on a line with no layer", "fixup! absent", true, false, fixup, "docker", func(g gitLine) { g.commit("feat: top", "top.txt") }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := builtLine(t, "conflicts: []\n"+needs, func(g gitLine) {
				tc.line(g)
				if tc.absent != "" {
					g.commit(tc.absent, "top.txt")
				}
			}, nil)
			if tc.locked {
				holdLock(t, worktreeOf(t, ctx, "tmp/low"))
			}
			probes := synccmdtest.DockerUp()
			if tc.down {
				probes = synccmdtest.DockerDown().Probes()
			}
			look := synccmd.SyncOptions{NoFetch: true, Probes: probes, Stack: &synccmd.StackLook{Work: "tmp/low", Autosquash: true}}
			var text bytes.Buffer
			if err := synccmd.SyncWorktree(ctx, "tmp/low", look, &text); err != nil {
				t.Fatalf("%v\n%s", err, text.String())
			}
			fold := synccmdtest.OverviewJSONWith(t, ctx, look).Fold
			if fold == nil || fold.Refusal == nil {
				t.Fatalf("the --json look does not refuse the fold: %+v", fold)
			}
			if !strings.Contains(*fold.Refusal, tc.want) {
				t.Errorf("the --json look refuses for %q, want %q", *fold.Refusal, tc.want)
			}
			if len(fold.Folds) != 0 {
				t.Errorf("a refused fold lists %+v", fold.Folds)
			}
			wantSummary(t, fold, "none 0 0 0 0 0")
			if !strings.Contains(text.String(), "refused: the fold: ") || !strings.Contains(text.String(), tc.want) || strings.Contains(text.String(), tc.not) {
				t.Errorf("the text look does not refuse for %q alone:\n%s", tc.want, text.String())
			}
			opts := foldRun()
			opts.Probes = probes
			_, human, err := synccmdtest.StackRun(t, ctx, "tmp/low", opts)
			if err == nil {
				t.Fatalf("the run was not refused\n%s", human)
			}
			if said := human + err.Error(); !strings.Contains(said, *fold.Refusal) || strings.Contains(said, tc.not) {
				t.Errorf("the run does not refuse in the look's words %q alone: %v\n%s", *fold.Refusal, err, human)
			}
		})
	}
}
