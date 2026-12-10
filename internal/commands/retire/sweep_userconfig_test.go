package retire

import (
	"bytes"
	"strings"
	"testing"

	"github.com/anlindstrom/wt/internal/agents"
	"github.com/anlindstrom/wt/internal/commands/testkit"
	"github.com/anlindstrom/wt/internal/config"
	"github.com/anlindstrom/wt/internal/github"
	"github.com/anlindstrom/wt/internal/reposel"
)

// A user file wt cannot read may hold a keep list, so no sweep deletes on the
// default one: not of one repository, not across several, and the dry run
// says a sweep would refuse.
func TestSweepDeletesNothingWhenTheKeepListCannotBeRead(t *testing.T) {
	// Not parallel: t.Setenv points XDG_CONFIG_HOME at this test's user file.
	for name, body := range map[string]string{
		"a file that does not parse":     "ref_keep_patterns = [\"milestone/*\"]\ntype_names = [\n",
		"a keep list that is not a list": "ref_keep_patterns = \"milestone/*\"\n",
	} {
		t.Run(name, func(t *testing.T) {
			testkit.WriteUserConfig(t, body)
			ctx, main, _ := testkit.SweepRepo(t)
			testkit.BranchWithWork(t, main, "milestone/1.4", 1)
			testkit.LandOnMain(t, main, "milestone/1.4")
			const refusal = "does not know what to keep"

			var buf bytes.Buffer
			err := Sweep(ctx, SweepOptions{Yes: true, Agents: []agents.Agent{}}, &buf)
			if err == nil || !strings.Contains(err.Error(), refusal) {
				t.Errorf("Sweep --yes = %v, want a refusal\n%s", err, buf.String())
			}
			if !ctx.Repo.BranchExists("milestone/1.4") {
				t.Fatalf("the branch the unread keep list names was deleted:\n%s", buf.String())
			}

			buf.Reset()
			if err := Sweep(ctx, SweepOptions{DryRun: true, NoFetch: true, Agents: []agents.Agent{}}, &buf); err != nil ||
				!strings.Contains(buf.String(), "milestone/1.4") || !strings.Contains(buf.String(), refusal) {
				t.Errorf("the dry run must plan and say a sweep would refuse: %v\n%s", err, buf.String())
			}

			buf.Reset()
			u := &config.User{Profiles: []config.Profile{{Name: "p", Repos: []string{ctx.Repo.MainRoot}}}}
			all := SweepAllOptions{SweepOptions: SweepOptions{Yes: true, NoFetch: true, Agents: []agents.Agent{},
				PRs: map[string]github.PR{}}}
			err = SweepAll(u, reposel.Selection{Profiles: []string{"p"}}, all, &buf)
			if err == nil || !strings.Contains(err.Error(), refusal) {
				t.Errorf("SweepAll --yes = %v, want a refusal\n%s", err, buf.String())
			}
			if !ctx.Repo.BranchExists("milestone/1.4") {
				t.Errorf("a sweep across repositories deleted the branch:\n%s", buf.String())
			}
		})
	}
}
