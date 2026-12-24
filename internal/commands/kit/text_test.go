package kit

import (
	"strings"
	"testing"
	"time"

	"github.com/anlindstrom/wt/internal/agents"
)

func TestCountSaysTheNounInTheNumberItIs(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		n    int
		many []string
		want string
	}{
		{0, nil, "0 commits"},
		{1, nil, "1 commit"},
		{2, nil, "2 commits"},
		{1, []string{"commitz"}, "1 commit"},
		{3, []string{"commitz"}, "3 commitz"},
	} {
		if got := Count(tc.n, "commit", tc.many...); got != tc.want {
			t.Errorf("Count(%d, commit, %v) = %q, want %q", tc.n, tc.many, got, tc.want)
		}
	}
}

func TestShortAgeStepsFromMinutesToADate(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		ago  time.Duration
		want string
	}{
		{-time.Hour, "now"},
		{59 * time.Second, "now"},
		{time.Minute, "1m"},
		{time.Hour - time.Second, "59m"},
		{time.Hour, "1h"},
		{24*time.Hour - time.Second, "23h"},
		{24 * time.Hour, "1d"},
		{14*24*time.Hour - time.Second, "13d"},
		{14 * 24 * time.Hour, "2w"},
		{365*24*time.Hour - time.Second, "52w"},
		{365 * 24 * time.Hour, "2025-12-16"},
	} {
		if got := ShortAge(now.Add(-tc.ago), now); got != tc.want {
			t.Errorf("ShortAge(%v before now) = %q, want %q", tc.ago, got, tc.want)
		}
	}
}

func TestLabelsSteerNoTerminal(t *testing.T) {
	t.Parallel()
	if got := SessionLabel(&agents.Agent{Name: "a\x1b[2Jb"}); got != "a[2Jb" {
		t.Errorf("SessionLabel = %q", got)
	}
	var out strings.Builder
	if err := PrintTable(&out, [][]string{{"x\x1b[2J", "y"}}); err != nil || out.String() != "x[2J  y\n" {
		t.Errorf("PrintTable wrote %q, %v", out.String(), err)
	}
}
