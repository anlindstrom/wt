// Package config loads and validates a repository's worktree configuration.
package config

import (
	"errors"
	"fmt"
	"io"
	"strings"
)

// Value is one parsed assignment. A scalar has IsList false; an array has
// IsList true, which is how an explicitly empty array stays distinguishable
// from an absent key.
type Value struct {
	Scalar string
	List   []string
	IsList bool
}

// ParseBash reads the bash subset the existing worktree.conf files use: an
// optional shebang, # comments, one assignment a line (KEY=bare, KEY="quoted")
// and arrays, KEY=(a "b c"), over one line or several. Quotes, backslashes,
// comments and the end of an array are bash's. Nothing is expanded: $HOME and
// *.env are those characters, and $'a' is $a. An empty array item is left out.
// What bash would read on past, a quote or an array left open, is an error.
func ParseBash(r io.Reader) (map[string]Value, error) {
	data, err := io.ReadAll(r)
	if err != nil {
		return nil, err
	}
	out := map[string]Value{}
	for text := (&bashText{rest: string(data), line: 1}); text.rest != ""; {
		line := text.line
		raw := strings.TrimSpace(text.peekLine())
		if raw == "" || strings.HasPrefix(raw, "#") {
			text.skipLine()
			continue
		}
		key, value, ok := strings.Cut(raw, "=")
		if !ok {
			return nil, fmt.Errorf("line %d: not an assignment: %q", line, raw)
		}
		key = strings.TrimSpace(key)
		if !validKey(key) {
			return nil, fmt.Errorf("line %d: invalid key %q", line, key)
		}
		// A # right after the = is the value; after a blank it starts a comment.
		if trimmed := strings.TrimSpace(value); trimmed != value {
			value = trimmed
			if strings.HasPrefix(value, "#") {
				value = ""
			}
		}
		if strings.HasPrefix(value, "(") {
			text.rest = text.rest[strings.Index(text.rest, "(")+1:]
			items, err := text.array(key)
			if err != nil {
				return nil, err
			}
			out[key] = Value{List: items, IsList: true}
			continue
		}
		if value, err = scalar(value); err != nil {
			return nil, fmt.Errorf("line %d: %s: %w", line, key, err)
		}
		out[key] = Value{Scalar: value}
		text.skipLine()
	}
	return out, nil
}

// bashText is what is left of a file to read, and the line it starts on.
type bashText struct {
	rest string
	line int
}

func (t *bashText) peekLine() string {
	line, _, _ := strings.Cut(t.rest, "\n")
	return line
}

func (t *bashText) skipLine() {
	_, t.rest, _ = strings.Cut(t.rest, "\n")
	t.line++
}

// array reads the items of key's array, whose ( is read already, and the rest
// of the line its ) is on.
func (t *bashText) array(key string) ([]string, error) {
	opened, items := t.line, []string{}
	for {
		switch {
		case t.rest == "":
			return nil, fmt.Errorf("unterminated array for %q, opened on line %d", key, opened)
		case t.rest[0] == '\n', t.rest[0] == '#', strings.HasPrefix(t.rest, "\\\n"):
			t.skipLine()
		case isBlank(t.rest[0]):
			t.rest = t.rest[1:]
		case t.rest[0] == '(', t.rest[0] == ';':
			return nil, fmt.Errorf("line %d: a %c inside the array %s, opened on line %d: is the ) that ends it missing?", t.line, t.rest[0], key, opened)
		case t.rest[0] == ')':
			after := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(t.peekLine()[1:]), ";"))
			if after != "" && after[0] != '#' {
				return nil, fmt.Errorf("line %d: %q after the array %s: one assignment a line", t.line, after, key)
			}
			t.skipLine()
			return items, nil
		default:
			item, rest, err := bashWord(t.rest, "();")
			t.line += strings.Count(t.rest[:len(t.rest)-len(rest)], "\n")
			if err != nil {
				return nil, fmt.Errorf("line %d: %s: %w", t.line, key, err)
			}
			if t.rest = rest; item != "" {
				items = append(items, item)
			}
		}
	}
}

// scalar is the value of KEY=<text>: the one word bash reads there. A command
// that bash would split, or run a part of to read the value, is kept as it is
// written, without the quotes around the whole of it.
func scalar(text string) (string, error) {
	word, rest, err := bashWord(text, ";")
	words := 1
	for err == nil {
		rest = strings.TrimLeft(rest, "; \t\r")
		if rest == "" || rest[0] == '#' {
			break
		}
		if key, _, ok := strings.Cut(rest, "="); ok && (isKnown(key) || retired[key] != "") {
			return "", fmt.Errorf("%s= on the same line: one assignment a line", key)
		}
		_, rest, err = bashWord(rest, ";")
		words++
	}
	if err != nil {
		return "", err
	}
	written := strings.TrimSpace(strings.TrimSuffix(text, rest))
	switch {
	case (words > 1 || strings.ContainsAny(written, "$`")) && quotedInside(written):
		return written[1 : len(written)-1], nil
	case words > 1:
		return written, nil
	}
	return word, nil
}

// quotedInside says text starts and ends with one kind of quote and has more
// of it in between: "cd "$(pwd)" && make".
func quotedInside(text string) bool {
	if text == "" || text[0] != '"' && text[0] != '\'' || text[len(text)-1] != text[0] {
		return false
	}
	for i := 1; i < len(text)-1; i++ {
		switch {
		case text[i] == '\\' && text[0] == '"':
			i++
		case text[i] == text[0]:
			return true
		}
	}
	return false
}

// bashWord reads the word text starts with, without its quotes: it ends at the
// first unquoted blank, or character of ends. A quote closes on the line it
// opens on, and a \ at the end of a line joins the next one to it. With an error,
// rest starts at what it is about.
func bashWord(text, ends string) (word, rest string, err error) {
	var out strings.Builder
	quote, opened := byte(0), 0
	for i := 0; i < len(text); i++ {
		c := text[i]
		switch {
		case c == '\\' && quote != '\'':
			i++
			switch {
			case i == len(text):
				return "", text[i-1:], errors.New(`a \ at the end, with nothing after it`)
			case text[i] == '\n':
			case quote == '"' && !strings.ContainsRune("\"\\$`", rune(text[i])):
				out.WriteString(text[i-1 : i+1])
			default:
				out.WriteByte(text[i])
			}
		case quote != 0 && c == '\n':
			return "", text[opened:], openQuote(quote)
		case quote != 0 && c == quote:
			quote = 0
		case quote != 0:
			out.WriteByte(c)
		case c == '"' || c == '\'':
			quote, opened = c, i
		case c == '\n' || isBlank(c) || strings.IndexByte(ends, c) >= 0:
			return out.String(), text[i:], nil
		default:
			out.WriteByte(c)
		}
	}
	if quote != 0 {
		return "", text[opened:], openQuote(quote)
	}
	return out.String(), "", nil
}

func openQuote(quote byte) error { return fmt.Errorf("a %c that nothing closes", quote) }

func isBlank(c byte) bool { return c == ' ' || c == '\t' || c == '\r' }

func validKey(k string) bool {
	if k == "" {
		return false
	}
	for i, r := range k {
		switch {
		case r >= 'A' && r <= 'Z', r == '_':
		case r >= '0' && r <= '9' && i > 0:
		default:
			return false
		}
	}
	return true
}
