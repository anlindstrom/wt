// Package printable makes text other people wrote (a commit's subject, a pull
// request's title, a lock's reason, what a remote answered) safe to print: a
// terminal would obey an escape sequence in it.
package printable

import (
	"strings"
	"unicode"
)

// Text is s without control characters and those that reorder what is shown: no
// escape sequence, no right-to-left override. Newlines and tabs stay. A byte that is no UTF-8
// becomes U+FFFD, since a terminal may read it as a control character too.
func Text(s string) string {
	return strings.Map(func(r rune) rune {
		if r != '\n' && r != '\t' && (unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r)) {
			return -1
		}
		return r
	}, s)
}

// Line is Text on one line, each run of space a single one.
func Line(s string) string { return singleSpaced(Text(singleSpaced(s))) }

func singleSpaced(s string) string { return strings.Join(strings.Fields(s), " ") }
