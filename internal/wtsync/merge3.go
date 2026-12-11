package wtsync

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/anlindstrom/wt/internal/git"
)

// Block is one region git could not merge: the branch's lines, the base's,
// and trunk's.
type Block struct {
	Branch []string
	Base   []string
	Trunk  []string
}

// Segment is a run of merged text, or one conflict block. A zero-value
// Segment (both fields nil) carries no content: Merge3 appends one as a
// trailing marker meaning "the branch blob had no final newline."
type Segment struct {
	Lines []string
	Block *Block
}

// markers is the four lines that delimit a conflict block's sides.
type markers struct{ branch, base, mid, trunk string }

// markersOf is the markers git writes at size, with Merge3's labels.
func markersOf(size int) markers {
	run := func(c string) string { return strings.Repeat(c, size) }
	return markers{branch: run("<") + " branch", base: run("|") + " base", mid: run("="), trunk: run(">") + " trunk"}
}

// markerSize is how long Merge3 asks git to make its conflict markers: git's
// own seven, or one more than the longest run of one marker character that
// starts a line of a blob. No line of the file then reads as a marker: a
// heading underlined with seven "=" inside a block is a line of its side.
func markerSize(blobs ...[]byte) int {
	size := 7
	for _, blob := range blobs {
		for _, line := range bytes.Split(blob, []byte("\n")) {
			if len(line) == 0 || !strings.ContainsRune("<|=>", rune(line[0])) {
				continue
			}
			run := 1
			for run < len(line) && line[run] == line[0] {
				run++
			}
			size = max(size, run+1)
		}
	}
	return size
}

// Merge3 merges the three blobs with git's own three-way merge and splits the
// result into text and conflict blocks. git decides what conflicts; this
// package only decides what to do about it.
func Merge3(c Conflict) ([]Segment, error) {
	dir, cleanup, err := tempDirIn(c.helpers, "wtsync-merge3-")
	if err != nil {
		return nil, err
	}
	defer cleanup()
	names := map[string][]byte{"branch": c.Branch, "base": c.Base, "trunk": c.Trunk}
	for name, data := range names {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o600); err != nil {
			return nil, err
		}
	}
	// merge-file exits with the number of conflicts, or negative on error;
	// on a binary blob it exits outside that range with a specific message.
	// runGit gives it the deadline every git here has. A deadline that fires
	// carries no exit status, so it is reported, never read as a count.
	size := markerSize(c.Branch, c.Base, c.Trunk)
	out, err := runGit(dir, nil, nil, "merge-file", "-p", "--diff3", "--marker-size="+strconv.Itoa(size),
		"-L", "branch", "-L", "base", "-L", "trunk",
		filepath.Join(dir, "branch"), filepath.Join(dir, "base"), filepath.Join(dir, "trunk"))
	if err != nil {
		var gerr *git.Error
		if !errors.As(err, &gerr) || gerr.Code < 0 || gerr.Code > 127 {
			if gerr != nil && !gerr.TimedOut && strings.Contains(gerr.Stderr, "Cannot merge binary files") {
				return nil, Refuse(c.Path, "binary file; a person's call")
			}
			return nil, err
		}
	}
	segs, err := split(string(out), markersOf(size))
	if err != nil {
		return nil, err
	}
	// git always newline-terminates its ">>>>>>> trunk" marker, so the raw
	// merge-file output can't say whether the branch blob itself ended in a
	// newline when a block sits at EOF. Ask the branch blob directly.
	// Render assumes a trailing newline by default; this zero-value sentinel
	// segment is only needed to say there wasn't one.
	if !bytes.HasSuffix(c.Branch, []byte("\n")) {
		segs = append(segs, Segment{})
	}
	return segs, nil
}

// split walks merge-file's output. A line that is not inside a block is
// text; the four markers delimit the branch, base and trunk sides.
func split(out string, mark markers) ([]Segment, error) {
	lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
	if out == "" {
		lines = nil
	}
	var segs []Segment
	var text []string
	var blk *Block
	side := ""
	flushText := func() {
		if len(text) > 0 {
			segs = append(segs, Segment{Lines: text})
			text = nil
		}
	}
	for _, l := range lines {
		switch {
		case blk == nil && l == mark.branch:
			flushText()
			blk, side = &Block{}, "branch"
		case blk != nil && l == mark.base:
			side = "base"
		case blk != nil && l == mark.mid:
			side = "trunk"
		case blk != nil && l == mark.trunk:
			segs = append(segs, Segment{Block: blk})
			blk, side = nil, ""
		case blk != nil:
			switch side {
			case "branch":
				blk.Branch = append(blk.Branch, l)
			case "base":
				blk.Base = append(blk.Base, l)
			case "trunk":
				blk.Trunk = append(blk.Trunk, l)
			}
		default:
			text = append(text, l)
		}
	}
	if blk != nil {
		return nil, errors.New("unterminated conflict block in merge output")
	}
	flushText()
	return segs, nil
}

// Render emits the merged file with each block replaced by collapse's lines.
// The output ends with a newline exactly when the branch blob did: Merge3
// marks the absence of one with a zero-value trailing segment, since a
// newline ending is the default.
func Render(segs []Segment, collapse func(Block) ([]string, error)) ([]byte, error) {
	trailingNewline := true
	var out []string
	for _, s := range segs {
		if s.Block == nil && s.Lines == nil {
			trailingNewline = false
			continue
		}
		if s.Block == nil {
			out = append(out, s.Lines...)
			continue
		}
		lines, err := collapse(*s.Block)
		if err != nil {
			return nil, err
		}
		out = append(out, lines...)
	}
	result := strings.Join(out, "\n")
	if trailingNewline {
		result += "\n"
	}
	return []byte(result), nil
}
