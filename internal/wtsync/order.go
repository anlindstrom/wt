package wtsync

import (
	"fmt"
	"slices"
	"strings"

	"github.com/anlindstrom/wt/internal/git"
	"github.com/anlindstrom/wt/internal/printable"
)

// orderPrefix starts the subject of an order! commit: an empty commit above
// every layer naming, after the prefix, a whole commit of the line to move,
// and in its body the commit it is moved Before: or After:. Git's autosquash
// does not know it; a fold of the line does.
const orderPrefix = "order! "

const (
	orderBeforeKey = "Before:"
	orderAfterKey  = "After:"
)

// The places a reorder puts its commit, as Reorder.Place says it.
const (
	PlaceBefore = "before"
	PlaceAfter  = "after"
)

func isOrder(subject string) bool { return strings.HasPrefix(subject, orderPrefix) }

// Reorder is one order! commit of a line, by full ids: Moved goes before or
// after Anchor, and into Anchor's layer.
type Reorder struct {
	Commit        string `json:"commit"`
	Moved         string `json:"moved"`
	MovedSubject  string `json:"movedSubject"`
	FromLayer     string `json:"fromLayer"`
	Anchor        string `json:"anchor"`
	AnchorSubject string `json:"anchorSubject"`
	Place         string `json:"place"`
	// Layer is the branch of the layer Moved ends in.
	Layer string `json:"layer"`
}

// ReorderContext is what of a run decides whether it can reorder: whether it
// has a target of its own (--onto), whether it is an edit, and the branches
// that hang off the line.
type ReorderContext struct {
	Onto, Edit bool
	Sides      []SideBranch
}

// Reordered is a line with its order! commits applied.
type Reordered struct {
	// Line is the line as the run is to leave it: the picks in their new
	// order without the order! commits, each layer's Count the new one.
	// Head and each layer's Tip stay what the branches are at now.
	Line Line
	// Moves is the reorders applied, oldest first.
	Moves []Reorder
	// Markers is the order! commits, which the run drops.
	Markers []string
	// Span is the commits whose content changes, by their ids now, in the
	// new order; Prefix, how many commits from the bottom stay as they are.
	Span   []string
	Prefix int
}

// PlanReorder is the reorder of line's order! commits, nil for a line with
// none; why is set when a run refuses it.
func PlanReorder(dir string, line Line, ctx ReorderContext) (*Reordered, string, error) {
	if has, err := HasReorders(dir, line.Commits); err != nil || !has {
		return nil, "", err
	}
	rs, why, err := ReadReorders(dir, line)
	if err != nil {
		return nil, "", err
	}
	// What the run itself rules out comes first, whatever the commits say.
	if why != "" && !ctx.Onto && !ctx.Edit {
		return nil, why, nil
	}
	return CheckReorders(dir, line, rs, ctx)
}

// Apply makes s the request of the reordered line o; nil leaves it.
func (s *StackRequest) Apply(o *Reordered) {
	if o != nil {
		s.Line, s.Reorder = o.Line, o
	}
}

// Repoints is whether the layer branch ends at another commit once the
// reorder is run: its end moved, or a commit at or below its end did.
func (o *Reordered) Repoints(branch string) bool {
	for _, l := range o.Line.Layers {
		if l.Branch == branch {
			return l.Count == 0 || l.Count > o.Prefix || o.Line.Commits[l.Count-1] != l.Tip
		}
	}
	return true
}

// HasReorders is whether any of commits, a line's, is an order! commit.
func HasReorders(dir string, commits []string) (bool, error) {
	all, err := readLineCommits(dir, commits)
	return slices.ContainsFunc(all, func(c lineCommit) bool { return isOrder(c.subject) }), err
}

// OrderName is the commit of commits, a line's, that name names as an order!
// commit would: a full id or a whole subject. why says what it names
// otherwise.
func OrderName(dir string, commits []string, name string) (sha, subject, why string, err error) {
	all, err := readLineCommits(dir, commits)
	if err != nil {
		return "", "", "", err
	}
	j, why := resolveOperand(all, name)
	if why != "" {
		return "", "", why, nil
	}
	return all[j].sha, all[j].subject, "", nil
}

// OrderMessage is the message of an order! commit that moves the commit moved
// to place of the commit anchor, both full ids.
func OrderMessage(moved, movedSubject, place, anchor string) string {
	key := orderBeforeKey
	if place == PlaceAfter {
		key = orderAfterKey
	}
	return orderPrefix + moved + " " + movedSubject + "\n\n" + key + " " + anchor + "\n"
}

// NewOrderCommit makes msg an empty commit on head, which no ref yet names.
func NewOrderCommit(dir, head, msg string) (string, error) {
	return gitEnv(dir, nil, strings.NewReader(msg), "commit-tree", head+"^{tree}", "-p", head, "-F", "-")
}

// KeepOrderCommit moves branch to commit, over the tip it was made on.
func KeepOrderCommit(dir, branch, commit, over string) error {
	if _, err := gitEnv(dir, nil, nil, "update-ref", "-m", "wt sync order", "refs/heads/"+branch, commit, over); err != nil {
		return fmt.Errorf("%s moved while the order! commit was written: %w", branch, err)
	}
	return nil
}

// ReadReorders is the order! commits of line, oldest first, each checked on
// its own: empty, above every layer, and naming two commits below it on the
// line by full id or whole subject. why is set, and none returned, when one
// does not. No name is read as a git revision.
func ReadReorders(dir string, line Line) ([]Reorder, string, error) {
	all, err := readLineCommits(dir, line.Commits)
	if err != nil {
		return nil, "", err
	}
	top := 0
	for _, l := range line.Layers {
		top = max(top, l.Count)
	}
	var out []Reorder
	for i, c := range all {
		if !isOrder(c.subject) {
			continue
		}
		refuse := func(format string, a ...any) ([]Reorder, string, error) {
			return nil, fmt.Sprintf("%s %q: ", git.ShortID(c.sha, 7), oneLinePlan(c.subject)) + fmt.Sprintf(format, a...), nil
		}
		if i < top {
			return refuse("it is inside a layer: an order! commit sits above every layer")
		}
		trees, err := gitEnv(dir, nil, nil, "rev-parse", c.sha+"^{tree}", c.sha+"^^{tree}")
		if err != nil {
			return nil, "", err
		}
		if own, parent, _ := strings.Cut(trees, "\n"); own != parent {
			return refuse("an order! commit changes nothing itself, and this one does: commit those changes on their own")
		}
		r := Reorder{Commit: c.sha}
		var anchors []string
		for _, l := range strings.Split(c.body, "\n") {
			l = strings.TrimSpace(l)
			if v, ok := strings.CutPrefix(l, orderBeforeKey); ok {
				r.Place, anchors = PlaceBefore, append(anchors, strings.TrimSpace(v))
			} else if v, ok := strings.CutPrefix(l, orderAfterKey); ok {
				r.Place, anchors = PlaceAfter, append(anchors, strings.TrimSpace(v))
			}
		}
		if len(anchors) != 1 || anchors[0] == "" {
			return refuse("needs one %s or %s line naming the commit the move is next to", orderBeforeKey, orderAfterKey)
		}
		for _, end := range []struct {
			what, name   string
			sha, subject *string
		}{
			{"moved commit", strings.TrimSpace(strings.TrimPrefix(c.subject, orderPrefix)), &r.Moved, &r.MovedSubject},
			{"anchor", anchors[0], &r.Anchor, &r.AnchorSubject},
		} {
			j, why := resolveOperand(all[:i], end.name)
			if why != "" {
				return refuse("its %s %s", end.what, why)
			}
			if isOrder(all[j].subject) {
				return refuse("its %s %s is an order! commit", end.what, git.ShortID(all[j].sha, 7))
			}
			*end.sha, *end.subject = all[j].sha, all[j].subject
		}
		if r.Moved == r.Anchor {
			return refuse("%s is its own anchor", git.ShortID(r.Moved, 7))
		}
		out = append(out, r)
	}
	return out, "", nil
}

// resolveOperand is the commit of earlier that name names: a full id,
// whatever follows it (a subject kept for people to read), or the whole
// subject of exactly one. why says what it names otherwise.
func resolveOperand(earlier []lineCommit, name string) (int, string) {
	first, _, _ := strings.Cut(name, " ")
	if j := slices.IndexFunc(earlier, func(c lineCommit) bool { return c.sha == first }); j >= 0 {
		return j, ""
	}
	var found []int
	for j, c := range earlier {
		if c.subject == name {
			found = append(found, j)
		}
	}
	switch len(found) {
	case 1:
		return found[0], ""
	case 0:
		return 0, fmt.Sprintf("%q names no commit below it on the line: name one by its full id or its whole subject", name)
	}
	ids := make([]string, len(found))
	for k, j := range found {
		ids[k] = git.ShortID(earlier[j].sha, 7)
	}
	return 0, fmt.Sprintf("%q names %d commits of the line (%s): name one by its full id", name, len(found), strings.Join(ids, ", "))
}

// CheckReorders applies rs, as ReadReorders read them from line, and proves
// the result in the object store. why is set when the reorder is refused.
// Nothing but objects in the store is written.
func CheckReorders(dir string, line Line, rs []Reorder, ctx ReorderContext) (*Reordered, string, error) {
	refuse := func(format string, a ...any) (*Reordered, string, error) {
		return nil, fmt.Sprintf(format, a...), nil
	}
	switch {
	case ctx.Onto:
		return refuse("a reorder folds in place: run without --onto")
	case ctx.Edit:
		return refuse("a reorder cannot be made by an edit run: run --autosquash without --edit")
	}
	all, err := readLineCommits(dir, line.Commits)
	if err != nil {
		return nil, "", err
	}
	subjects, at := map[string]string{}, map[string]int{}
	var picks []string
	got := &Reordered{Moves: slices.Clone(rs)}
	for i, c := range all {
		subjects[c.sha], at[c.sha] = c.subject, i+1
		switch {
		case isFold(c.subject) || isMove(c.subject):
			return refuse("%s %q is on a line with an order! commit: fold the line's fixups and moves first, then reorder",
				git.ShortID(c.sha, 7), oneLinePlan(c.subject))
		case isOrder(c.subject):
			got.Markers = append(got.Markers, c.sha)
		default:
			picks = append(picks, c.sha)
		}
	}
	named := func(sha string) string { return git.ShortID(sha, 7) + " " + oneLinePlan(subjects[sha]) }

	logged, err := readReplayLog(dir, append([]string{"--no-walk=unsorted"}, picks...)...)
	if err != nil {
		return nil, "", err
	}
	seen := map[string]string{}
	for _, c := range logged {
		if other, ok := seen[c.key]; ok {
			return refuse("%s and %s share author, date and subject: wt cannot tell them apart after a reorder; amend one",
				named(other), git.ShortID(c.sha, 7))
		}
		seen[c.key] = c.sha
	}

	// The layer of each commit, 1 the bottom, as the moves leave it.
	layerOf := line.layerOf()
	branch := func(n int) string {
		if n <= len(line.Layers) {
			return line.Layers[n-1].Branch
		}
		return line.Branch
	}
	order := slices.Clone(picks)
	type span struct{ lo, hi int }
	var spans []span
	moved, inSpan := map[string]bool{}, map[string]bool{}
	for i := range got.Moves {
		r := &got.Moves[i]
		o, a := at[r.Moved], at[r.Anchor]
		if o == 0 || a == 0 {
			return refuse("order! %s names a commit the line no longer has", git.ShortID(r.Commit, 7))
		}
		// The places on the line as it is whose content the move changes.
		var s span
		switch {
		case a < o && r.Place == PlaceBefore:
			s = span{a, o}
		case a < o:
			s = span{a + 1, o}
		case r.Place == PlaceBefore:
			s = span{o, a - 1}
		default:
			s = span{o, a}
		}
		overlaps := slices.ContainsFunc(spans, func(p span) bool { return s.lo <= p.hi && p.lo <= s.hi })
		if overlaps || moved[r.Moved] || moved[r.Anchor] {
			return refuse("order! %s: its move of %s and an earlier order! commit overlap: make them one run each",
				git.ShortID(r.Commit, 7), named(r.Moved))
		}
		spans = append(spans, s)
		moved[r.Moved] = true

		next := slices.DeleteFunc(slices.Clone(order), func(c string) bool { return c == r.Moved })
		j := slices.Index(next, r.Anchor)
		if r.Place == PlaceAfter {
			j++
		}
		next = slices.Insert(next, j, r.Moved)
		from, to := layerOf[r.Moved], layerOf[r.Anchor]
		if slices.Equal(next, order) && from == to {
			return refuse("order! %s changes nothing: it is already there, %s %s", git.ShortID(r.Commit, 7), r.Place, named(r.Anchor))
		}
		for k := range next {
			if next[k] != order[k] {
				inSpan[next[k]] = true
			}
		}
		order, layerOf[r.Moved] = next, to
		r.FromLayer, r.Layer = branch(from), branch(to)
	}

	out := line
	out.Commits = order
	out.Layers = slices.Clone(line.Layers)
	below := 0
	for j := range out.Layers {
		n := 0
		for _, c := range order {
			if layerOf[c] <= j+1 {
				n++
			}
		}
		if line.Layers[j].Count > below && n == countBefore(out.Layers, j) {
			return refuse("the reorder leaves %s with no commit of its own: fold it or drop the layer", out.Layers[j].Branch)
		}
		below = line.Layers[j].Count
		out.Layers[j].Count = n
	}
	got.Line = out

	for _, s := range ctx.Sides {
		if s.Backup {
			continue
		}
		if s.Count >= at[got.Markers[0]] {
			return refuse("side branch %s sits on or above the order! commit %s: move it off, or --no-side-branches",
				s.Branch, git.ShortID(got.Markers[0], 7))
		}
		if slices.ContainsFunc(spans, func(p span) bool { return p.lo <= s.Count && s.Count <= p.hi }) {
			return refuse("side branch %s forks at %s, among the commits the reorder rewrites: move it off, or --no-side-branches",
				s.Branch, named(s.Fork))
		}
	}

	for got.Prefix < len(order) && order[got.Prefix] == picks[got.Prefix] {
		got.Prefix++
	}
	// What sat above a dropped order! commit is picked onto another parent.
	if len(got.Markers) > 0 {
		got.Prefix = min(got.Prefix, slices.Index(line.Commits, got.Markers[0]))
	}
	for _, c := range order {
		if inSpan[c] {
			got.Span = append(got.Span, c)
		}
	}
	why, err := proveOrder(dir, line, got, subjects)
	if err != nil || why != "" {
		return nil, why, err
	}
	return got, "", nil
}

// countBefore is the new count of the layer below layers[j].
func countBefore(layers []LineLayer, j int) int {
	if j == 0 {
		return 0
	}
	return layers[j-1].Count
}

// proveOrder replays the picks of got in their new order in the object
// store: every one applies, none is left empty, and the tip keeps its tree.
func proveOrder(dir string, line Line, got *Reordered, subjects map[string]string) (string, error) {
	start, err := gitEnv(dir, nil, nil, "rev-parse", line.Base+"^{tree}")
	if err != nil {
		return "", err
	}
	tip, err := gitEnv(dir, nil, nil, "rev-parse", line.Head+"^{tree}")
	if err != nil {
		return "", err
	}
	named := func(sha string) string { return git.ShortID(sha, 7) + " " + oneLinePlan(subjects[sha]) }
	all := make([]lineCommit, len(got.Line.Commits))
	for i, c := range got.Line.Commits {
		all[i] = lineCommit{sha: c, subject: subjects[c]}
	}
	what := "the reorder"
	if len(got.Moves) == 1 {
		m := got.Moves[0]
		what = fmt.Sprintf("moving %s %s %s", named(m.Moved), m.Place, named(m.Anchor))
	}
	res, why, err := replayLine(dir, all, nil, replayFrom{tree: start, targets: FoldTargets{},
		conflict: func(i int, conflicts []Conflict) string {
			var paths []string
			for _, c := range conflicts {
				paths = append(paths, c.Path)
			}
			return fmt.Sprintf("%s conflicts in %s at %s: nothing is reordered", what, printable.Line(strings.Join(paths, ", ")), named(all[i].sha))
		},
	})
	if err != nil || why != "" {
		return why, err
	}
	for _, c := range got.Line.Commits {
		if res.emptied[c] {
			return fmt.Sprintf("%s leaves %s empty: nothing is reordered", what, named(c)), nil
		}
	}
	if res.tree != tip {
		return fmt.Sprintf("%s would end in another tree than the line's tip %s: nothing is reordered", what, git.ShortID(line.Head, 7)), nil
	}
	return "", nil
}

// VerifyOrder holds a rebased line, onto to newTip, to the order of line, a
// Reordered.Line: every pick once and in place, known by author, author date
// and subject, with nothing between them but the commits of made (a step's,
// or one added at a check stop), known the same way since a later step may
// recommit them. why is "" when it holds.
func VerifyOrder(dir, onto, newTip string, line Line, made []string) (string, error) {
	keys := func(commits []string) ([]loggedCommit, error) {
		if len(commits) == 0 {
			return nil, nil
		}
		return readReplayLog(dir, append([]string{"--no-walk=unsorted"}, commits...)...)
	}
	want, err := keys(line.Commits)
	if err != nil {
		return "", err
	}
	added, err := keys(made)
	if err != nil {
		return "", err
	}
	extra := map[string]int{}
	for _, c := range added {
		if slices.ContainsFunc(want, func(w loggedCommit) bool { return w.key == c.key }) {
			return fmt.Sprintf("%s, made during the run, cannot be told from a commit of the line", git.ShortID(c.sha, 7)), nil
		}
		extra[c.key]++
	}
	got, err := readReplayLog(dir, "--first-parent", "--reverse", onto+".."+newTip)
	if err != nil {
		return "", err
	}
	next := 0
	for _, c := range got {
		switch {
		case next < len(want) && c.key == want[next].key:
			next++
		case extra[c.key] > 0:
			extra[c.key]--
		default:
			return fmt.Sprintf("%s %q is not where the planned order has it", git.ShortID(c.sha, 7), oneLinePlan(c.subject)), nil
		}
	}
	if next < len(want) {
		return fmt.Sprintf("%s %q is missing from the rebased line", git.ShortID(want[next].sha, 7), oneLinePlan(want[next].subject)), nil
	}
	return "", nil
}
