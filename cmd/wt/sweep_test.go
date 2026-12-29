package main

import (
	"strings"
	"testing"

	"github.com/anlindstrom/wt/internal/commands/provision/provisiontest"
	"github.com/anlindstrom/wt/internal/commands/testkit"
)

// --expect only means something for a sweep that goes ahead and reports in
// JSON, and --json sweeps one repository: both refuse before anything runs.
func TestSweepJSONFlagsRefuseWhatTheyCannotDo(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"sweep", "--expect", "1:abc"}, "--yes --json"},
		{[]string{"sweep", "--json", "--expect", "1:abc"}, "--yes --json"},
		{[]string{"sweep", "--yes", "--expect", "1:abc"}, "--yes --json"},
		{[]string{"sweep", "--json", "--all"}, "one repository"},
		{[]string{"sweep", "--json", "--dry-run", "--roots", "work"}, "one repository"},
	} {
		out, err := runCmd(t, tc.args...)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%v: want an error naming %q, got %v\n%s", tc.args, tc.want, err, out)
		}
	}
}

// An age wt cannot read, or none at all, must not sweep as if nobody asked.
func TestSweepIdleForNeedsAnAge(t *testing.T) {
	for _, age := range []string{"", "0h", "soon", "24", "-1d", "90m", "16000w"} {
		out, err := runCmd(t, "sweep", "--dry-run", "--idle-for", age)
		if err == nil || !strings.Contains(err.Error(), "--idle-for") || errorStatus(err) != 2 {
			t.Errorf("%q: want a usage error naming --idle-for, got %v\n%s", age, err, out)
		}
	}
}

// The flag reaches the plan, in text and as JSON.
func TestSweepIdleForReachesThePlan(t *testing.T) {
	ctx, main, _ := testkit.SweepRepo(t)
	provisiontest.MergedWorktree(t, ctx, "feat/one")
	t.Chdir(main)
	out, err := runCmd(t, "sweep", "--dry-run", "--no-fetch", "--idle-for", "1d")
	if err != nil || !strings.Contains(out, "left of --idle-for 24h") {
		t.Errorf("%v\n%s", err, out)
	}
	out, err = runCmd(t, "sweep", "--json", "--no-fetch", "--idle-for", "1d")
	if err != nil || !strings.Contains(out, `"idleForSeconds": 86400`) || !strings.Contains(out, `"recentlyUsed"`) {
		t.Errorf("%v\n%s", err, out)
	}
}

// --expect only means something for a refs command that goes ahead and
// reports in JSON; each refuses it otherwise, before anything runs.
func TestRefsExpectNeedsYesJSON(t *testing.T) {
	for _, args := range [][]string{
		{"refs", "sweep", "--expect", "rs1-abc"},
		{"refs", "sweep", "--json", "--expect", "rs1-abc"},
		{"refs", "restore", "20260930T091500Z-3f2a", "--yes", "--expect", "rr1-abc"},
		{"refs", "purge", "--older-than", "1d", "--json", "--expect", "rp1-abc"},
	} {
		out, err := runCmd(t, args...)
		if err == nil || !strings.Contains(err.Error(), "--yes --json") {
			t.Errorf("%v: want an error naming --yes --json, got %v\n%s", args, err, out)
		}
	}
}
