package wtsync

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/anlindstrom/wt/internal/git"
)

// keptLayer is where one layer of a refused run's line ends on the line as
// the kept snapshot holds it: New, or Why that cannot be told.
type keptLayer struct{ Branch, Old, New, Why string }

// keptMap is a refused run's line in its kept snapshot: the snapshot's ref,
// and each layer's end on it, the line's own branch last.
type keptMap struct {
	Ref  string
	Rows []keptLayer
}

// keptLayersPrefix is the namespace of the layer map beside the kept ref:
// <ref>-layers/<branch>. A ref cannot also be a directory, so it is a
// sibling of ref, not under it.
func keptLayersPrefix(ref string) string { return ref + "-layers" }

// keepLayerMap records, beside the kept ref that holds head, where each
// layer of rec's line ends on it, as marker reads the run's own mark for it.
// A mark is recorded only where it is the end of its layer on that line, and
// a layer without one is returned with why. It is safe to run again: a ref is
// only ever created, and one that already holds the same commit is kept.
func keepLayerMap(mainRoot, ref, head string, rec *StackRecord, plans []LayerPlan, edit *EditStop, marker func(LayerPlan) (string, error)) (keptMap, error) {
	m := keptMap{Ref: ref}
	ends, err := newLineEnds(mainRoot, head, rec, edit)
	if err != nil {
		return m, err
	}
	var picks []string
	for _, p := range plans {
		picks = append(picks, p.Picks...)
		row := keptLayer{Branch: p.Branch, Old: p.Old}
		at, err := marker(p)
		if err != nil {
			return m, err
		}
		if row.Why, err = ends.refusal(p, picks, at); err != nil {
			return m, err
		}
		if row.Why == "" {
			row.New = at
			if err := createRef(mainRoot, keptLayersPrefix(ref)+"/"+p.Branch, at); err != nil {
				return m, err
			}
		}
		m.Rows = append(m.Rows, row)
	}
	m.Rows = append(m.Rows, keptLayer{Branch: rec.Branch, Old: rec.Line.Head, New: head})
	return m, nil
}

func createRef(mainRoot, ref, sha string) error {
	tip, ok, err := refTip(mainRoot, ref)
	if err != nil {
		return err
	}
	if ok {
		if tip == sha {
			return nil
		}
		return fmt.Errorf("%s already holds %s, not %s", ref, git.ShortID(tip, 7), git.ShortID(sha, 7))
	}
	if _, err := gitEnv(mainRoot, nil, nil, "update-ref", "-m", "wt sync: a refused run's layer", ref, sha, ""); err != nil {
		return fmt.Errorf("keeping %s under %s: %w", git.ShortID(sha, 7), ref, err)
	}
	return nil
}

// lineEnds is what a layer's end on the kept line is checked against: the
// line's commits by author, author date and subject, which a rebase keeps,
// before the rebase and on the kept line, and what was made at the edit stop.
type lineEnds struct {
	dir, onto, head string
	// was is each old commit's key.
	was map[string]string
	// ofLine is how many commits of the old line have each key.
	ofLine map[string]int
	// kept is the commits of the kept line by key, those made at the edit
	// stop left out.
	kept map[string][]string
	// edited is the commit the run stopped at, "" before it went on; made is
	// what was made there, as the kept line has it, and last the one that
	// stands for the edited commit.
	edited, last string
	made         map[string]bool
}

func newLineEnds(dir, head string, rec *StackRecord, edit *EditStop) (lineEnds, error) {
	e := lineEnds{dir: dir, onto: rec.Onto, head: head, was: map[string]string{}, ofLine: map[string]int{}, kept: map[string][]string{}, made: map[string]bool{}}
	keys := func(rng string, each func(sha, key string)) error {
		out, err := gitEnv(dir, nil, nil, "log", "--format=%H %ae %at %s", rng, "--")
		if err != nil {
			return err
		}
		for _, l := range strings.Split(out, "\n") {
			if sha, key, ok := strings.Cut(l, " "); ok {
				each(sha, key)
			}
		}
		return nil
	}
	if err := keys(rec.Line.Base+".."+rec.Line.Head, func(sha, key string) {
		e.was[sha] = key
		e.ofLine[key]++
	}); err != nil {
		return e, err
	}
	if edit != nil && edit.Amended != "" {
		_, at, err := edit.MadeOn(dir, rec.Onto, head)
		if err != nil {
			return e, err
		}
		e.edited = edit.Commit
		for _, sha := range at {
			if sha != "" {
				e.made[sha], e.last = true, sha
			}
		}
	}
	err := keys(rec.Onto+".."+head, func(sha, key string) {
		if !e.made[sha] {
			e.kept[key] = append(e.kept[key], sha)
		}
	})
	return e, err
}

// refusal is why at is not where the layer of plan p, whose picks, with those
// of every layer below it, are picks, ends on the kept line; "" when it is.
// The layer ends at the last of them the line still has, or at commits added
// on top of that one, none of them a commit of the old line or one made at
// the edit stop. A layer a step ended ends at the commit the step left.
func (e lineEnds) refusal(p LayerPlan, picks []string, at string) (string, error) {
	if at == "" {
		return "the run wrote no mark for it", nil
	}
	if p.StepTip != "" {
		return e.atStepEnd(p.StepTip, at)
	}
	end := e.onto
	for _, pick := range slices.Backward(picks) {
		if pick == e.edited {
			if e.last == "" {
				continue
			}
			end = e.last
			break
		}
		if n := e.ofLine[e.was[pick]]; n > 1 {
			return fmt.Sprintf("%d commits of the old line look like %s, its last", n, git.ShortID(pick, 7)), nil
		}
		found := e.kept[e.was[pick]]
		if len(found) > 1 {
			return fmt.Sprintf("%d commits of the kept line look like %s, its last", len(found), git.ShortID(pick, 7)), nil
		}
		if len(found) == 1 {
			end = found[0]
			break
		}
	}
	if at == end {
		return "", nil
	}
	wrong := fmt.Sprintf("the run's mark %s is not where the layer ends on the kept line, %s", git.ShortID(at, 7), git.ShortID(end, 7))
	for _, pair := range [][2]string{{end, at}, {at, e.head}} {
		_, code, err := gitEnvAllow(e.dir, nil, nil, 1, "merge-base", "--is-ancestor", pair[0], pair[1])
		if err != nil {
			return "", err
		}
		if code != 0 {
			return wrong, nil
		}
	}
	out, err := gitEnv(e.dir, nil, nil, "log", "--format=%H %ae %at %s", end+".."+at, "--")
	if err != nil {
		return "", err
	}
	for _, l := range strings.Split(out, "\n") {
		if sha, key, ok := strings.Cut(l, " "); ok && (e.made[sha] || e.ofLine[key] > 0) {
			return wrong, nil
		}
	}
	return "", nil
}

// atStepEnd is refusal for a layer a step ended at the commit tip.
func (e lineEnds) atStepEnd(tip, at string) (string, error) {
	if at != tip {
		return fmt.Sprintf("the run's mark %s is not %s, where a step left the layer ending", git.ShortID(at, 7), git.ShortID(tip, 7)), nil
	}
	_, code, err := gitEnvAllow(e.dir, nil, nil, 1, "merge-base", "--is-ancestor", at, e.head)
	if err != nil || code == 0 {
		return "", err
	}
	return fmt.Sprintf("%s, where a step left the layer ending, is not on the kept line", git.ShortID(at, 7)), nil
}

// pendingMarks is what a rebase stopped in the worktree at path will write to
// each of its update-ref refs when it finishes: git keeps them, three lines
// a ref (the ref, what it holds, what it will), and the last stays all
// zeros until the list reaches the ref's command.
func pendingMarks(path string) (map[string]string, error) {
	dir, err := rebaseDir(path)
	if err != nil {
		return nil, err
	}
	b, err := os.ReadFile(filepath.Join(dir, "update-refs"))
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	marks := map[string]string{}
	lines := strings.Split(string(b), "\n")
	for i := 0; i+2 < len(lines); i += 3 {
		if to := lines[i+2]; strings.Trim(to, "0") != "" {
			marks[lines[i]] = to
		}
	}
	return marks, nil
}

// instructions is what a refusal prints of the map: for each layer and the
// line's own branch where it was and where it ends on the kept line, and the
// command that removes the snapshot and the map. Moving a branch there is the
// person's.
func (m keptMap) instructions(mainRoot string) string {
	var b strings.Builder
	b.WriteString("\n  each branch's old tip and its end on the kept line:")
	for _, r := range m.Rows {
		end := r.New
		if r.Why != "" {
			end = "unresolved: " + r.Why
		}
		fmt.Fprintf(&b, "\n    %s: %s → %s", r.Branch, r.Old, end)
	}
	at := "git -C " + shellQuote(mainRoot)
	fmt.Fprintf(&b, "\n  when done with them, remove the snapshot and its layer map:\n    %s for-each-ref --format='delete %%(refname) %%(objectname)' %s %s | %s update-ref --stdin",
		at, shellQuote(m.Ref), shellQuote(keptLayersPrefix(m.Ref)), at)
	return b.String()
}
