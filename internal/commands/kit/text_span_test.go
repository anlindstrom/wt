package kit

import (
	"testing"
	"time"
)

func TestSpan(t *testing.T) {
	t.Parallel()
	for d, want := range map[time.Duration]string{
		time.Second:                       "1m",
		59*time.Minute + time.Second:      "1h",
		24 * time.Hour:                    "24h",
		20*time.Hour + 90*time.Second:     "20h 2m",
		47*time.Hour + 59*time.Minute + 1: "2d",
		48 * time.Hour:                    "2d",
		76 * time.Hour:                    "3d 4h",
		14*24*time.Hour - time.Second:     "14d",
	} {
		if got := Span(d); got != want {
			t.Errorf("Span(%s) = %s, want %s", d, got, want)
		}
	}
}
