package admin

import (
	"fmt"
	"io"
	"strings"
	"testing"

	"github.com/anlindstrom/wt/internal/commands/kit"
	"github.com/anlindstrom/wt/internal/commands/testkit"
)

// Doctor reads Orca's settings for this repository and says whether Orca
// runs `wt setup` in each new worktree: through the local setup hook, which
// Orca runs unless the hook is turned off or it asks first. A repository
// Orca does not work in gets no record.
func TestDoctorSaysWhetherOrcaRunsWtSetup(t *testing.T) {
	cases := map[string]struct {
		hook string
		want string // the orca.setup record's status, "" for none
	}{
		"the setup hook":         {`{"scripts":{"setup":"wt setup --source orca","archive":""}}`, kit.CheckOK},
		"among other lines":      {`{"scripts":{"setup":"npm ci\n  wt  setup\n","archive":""}}`, kit.CheckOK},
		"another script":         {`{"scripts":{"setup":"npm ci","archive":""}}`, kit.CheckWarn},
		"orca.yaml only":         {`{"commandSourcePolicy":"shared-only","scripts":{"setup":"wt setup --source orca","archive":""}}`, kit.CheckWarn},
		"asked each time":        {`{"setupRunPolicy":"ask","scripts":{"setup":"wt setup --source orca","archive":""}}`, kit.CheckWarn},
		"skipped unless asked":   {`{"setupRunPolicy":"skip-by-default","scripts":{"setup":"wt setup --source orca","archive":""}}`, kit.CheckWarn},
		"not a repository of it": {"", ""},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			// Not parallel: testkit.Orca sets HOME.
			main := testkit.CommittedRepo(t, testkit.MinimalConf)
			repos := `[{"path":"/elsewhere/demo"}]`
			if c.hook != "" {
				repos = fmt.Sprintf(`[{"path":%q,"hookSettings":%s}]`, main, c.hook)
			}
			testkit.Orca(t, `{}`, repos)
			ctx, _ := kit.Open(main, io.Discard)

			f := kit.NewFindings(io.Discard)
			if err := DoctorFindings(ctx, f); err != nil {
				t.Fatal(err)
			}
			got := ""
			for _, r := range f.Records() {
				if r.ID == "orca.setup" {
					got = r.Status
				}
			}
			if got != c.want {
				t.Errorf("orca.setup = %q, want %q: %+v", got, c.want, f.Records())
			}
		})
	}
}

// Orca's settings that cannot be read leave the hook unknown, and a read that
// had to skip Orca's write-ahead log says it may be behind.
func TestDoctorSaysWhenOrcasSettingsCannotBeReadInFull(t *testing.T) {
	cases := map[string]struct {
		immutableWorks bool
		status, says   string
	}{
		"unreadable":         {false, kit.CheckUnknown, "cannot read Orca's settings"},
		"read without a log": {true, kit.CheckOK, "may not be seen"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			main := testkit.CommittedRepo(t, testkit.MinimalConf)
			testkit.Orca(t, `{}`, fmt.Sprintf(`[{"path":%q,"hookSettings":{"scripts":{"setup":"wt setup --source orca"}}}]`, main))
			testkit.OrcaRunning(t)
			testkit.OrcaSqliteFails(t, c.immutableWorks)
			ctx, _ := kit.Open(main, io.Discard)

			f := kit.NewFindings(io.Discard)
			if err := DoctorFindings(ctx, f); err != nil {
				t.Fatal(err)
			}
			for _, r := range f.Records() {
				if r.ID == "orca.setup" {
					if r.Status != c.status || !strings.Contains(r.Detail, c.says) {
						t.Errorf("orca.setup = %s %q, want %s saying %q", r.Status, r.Detail, c.status, c.says)
					}
					return
				}
			}
			t.Errorf("no orca.setup record: %+v", f.Records())
		})
	}
}
