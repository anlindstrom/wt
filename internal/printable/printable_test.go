package printable

import "testing"

func TestTextAndLine(t *testing.T) {
	for _, c := range []struct{ name, in, text, line string }{
		{"plain", "fix: räksmörgås 🚲  x", "fix: räksmörgås 🚲  x", "fix: räksmörgås 🚲 x"},
		{"a colour", "a \x1b[31mred\x1b[0m word", "a [31mred[0m word", "a [31mred[0m word"},
		{"a window title", "a\x1b]0;x\ab", "a]0;xb", "a]0;xb"},
		{"a one-byte escape", "a\u009b31mb\x9b32mc", "a31mb\ufffd32mc", "a31mb\ufffd32mc"},
		{"a right-to-left override", "a\u202eb", "ab", "ab"},
		{"an emoji of two joined", "a 👩\u200d💻", "a 👩\u200d💻", "a 👩\u200d💻"},
		{"an escape between spaces", "a \x1b b", "a  b", "a b"},
		{"a line rewritten", "shown\rhidden", "shownhidden", "shown hidden"},
		{"lines and tabs", " a\n\tb ", " a\n\tb ", "a b"},
	} {
		if got := Text(c.in); got != c.text {
			t.Errorf("%s: Text = %q, want %q", c.name, got, c.text)
		}
		if got := Line(c.in); got != c.line {
			t.Errorf("%s: Line = %q, want %q", c.name, got, c.line)
		}
	}
}
