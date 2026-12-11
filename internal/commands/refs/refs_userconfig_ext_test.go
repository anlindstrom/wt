package refs_test

import (
	"bytes"
	"strings"
	"testing"

	"github.com/anlindstrom/wt/internal/commands/refs"
	"github.com/anlindstrom/wt/internal/commands/testkit"
)

// A user file wt cannot read may name other patterns than the defaults, so a
// ref sweep moves nothing on the defaults, and the dry run says it would
// refuse.
func TestRefsSweepMovesNothingWhenItsSettingsCannotBeRead(t *testing.T) {
	// Not parallel: t.Setenv points XDG_CONFIG_HOME at this test's user file.
	for name, body := range map[string]string{
		"a file that does not parse":  "ref_sweep_patterns = [\"prefold/*\"]\ntype_names = [\n",
		"an age that is not a string": "ref_sweep_age = 30\n",
	} {
		t.Run(name, func(t *testing.T) {
			testkit.WriteUserConfig(t, body)
			ctx, main, _ := testkit.SweepRepo(t)
			testkit.GitIn(t, main, "branch", "safe/contained", "main")
			const refusal = "does not know what to keep"

			var buf bytes.Buffer
			err := refs.Sweep(ctx, refs.Options{NoFetch: true, Yes: true}, &buf)
			if err == nil || !strings.Contains(err.Error(), refusal) {
				t.Errorf("Sweep --yes = %v, want a refusal\n%s", err, buf.String())
			}
			if !ctx.Repo.BranchExists("safe/contained") {
				t.Fatalf("a ref was swept on the default patterns:\n%s", buf.String())
			}

			buf.Reset()
			if err := refs.Sweep(ctx, refs.Options{NoFetch: true, DryRun: true}, &buf); err != nil ||
				!strings.Contains(buf.String(), "safe/contained") || !strings.Contains(buf.String(), refusal) {
				t.Errorf("the dry run must plan and say a sweep would refuse: %v\n%s", err, buf.String())
			}
		})
	}
}
