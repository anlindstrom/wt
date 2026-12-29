package kit

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/anlindstrom/wt/internal/printable"
)

// ShellQuote single-quotes a value so that eval cannot reinterpret it.
func ShellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// CommitsWord is n commits, in words.
func CommitsWord(n int) string {
	if n == 1 {
		return "1 commit"
	}
	return fmt.Sprintf("%d commits", n)
}

// ElideRight shortens s to at most limit runes, keeping its start.
func ElideRight(s string, limit int) string {
	r := []rune(s)
	if len(r) <= limit {
		return s
	}
	return string(r[:limit-1]) + "…"
}

// NoteWidth caps a free-text note under a row of the overview; wt sync <work>
// prints it whole.
const NoteWidth = 100

// Ago is a duration as a person reads an age: the largest whole unit.
func Ago(d time.Duration) string {
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return fmt.Sprintf("%dm ago", int(d/time.Minute))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh ago", int(d/time.Hour))
	}
	return fmt.Sprintf("%dd ago", int(d/(24*time.Hour)))
}

// Span is a duration still to go, rounded up to the minute and, from two days
// on, to the hour: 45m, 21h, 3h 20m, 6d 4h.
func Span(d time.Duration) string {
	unit, large, small, by := time.Minute, "h", "m", 60
	if d > 48*time.Hour-time.Minute {
		unit, large, small, by = time.Hour, "d", "h", 24
	}
	n := int((d + unit - 1) / unit)
	switch {
	case n < by:
		return fmt.Sprintf("%d%s", n, small)
	case n%by == 0:
		return fmt.Sprintf("%d%s", n/by, large)
	}
	return fmt.Sprintf("%d%s %d%s", n/by, large, n%by, small)
}

// ShortAge is how long before now at was, in the few characters of a table
// cell: now, 5m, 3h, 2d, 6w, then at's date from a year on. Ago's words fit a
// sentence about one answer; a column of these is scanned for the newest, so
// it drops "ago" and steps on to weeks and a date.
func ShortAge(at, now time.Time) string {
	const day = 24 * time.Hour
	d := now.Sub(at)
	switch {
	case d < time.Minute:
		return "now"
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d/time.Minute))
	case d < day:
		return fmt.Sprintf("%dh", int(d/time.Hour))
	case d < 14*day:
		return fmt.Sprintf("%dd", int(d/day))
	case d < 365*day:
		return fmt.Sprintf("%dw", int(d/(7*day)))
	}
	return at.Format(time.DateOnly)
}

// Truncate shortens s to at most n runes, ending it with an ellipsis.
func Truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n-1]) + "…"
}

// NetworkTimeout bounds the calls that reach the network: a run's fetch, and
// the push it ends with. It is shorter than the default git deadline: one
// that has not finished by now is not going to, and every worktree in the run
// is waiting on it.
const NetworkTimeout = 5 * time.Minute

// Count is n of noun, in words: "1 commit", "3 commits". many is the plural
// where it is not noun and an s: Count(n, "branch", "branches").
func Count(n int, noun string, many ...string) string {
	switch {
	case n == 1:
		return "1 " + noun
	case len(many) > 0:
		return strconv.Itoa(n) + " " + many[0]
	}
	return strconv.Itoa(n) + " " + noun + "s"
}

// OneLine flattens a note fragment to fit one line of the overview: an
// embedded newline, carriage return or tab would break the layout of every
// line printed after it. Nothing in it steers a terminal.
func OneLine(s string) string { return printable.Line(s) }
