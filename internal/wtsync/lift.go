package wtsync

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"regexp"
	"sort"
	"strings"
)

// A version rule runs at a conflict. When the branch bumped a version and
// trunk independently took the same number, git sees the same edit on both
// sides and merges the file clean, so no strategy ever runs and the branch
// silently lands on trunk's number, without the version of its own that
// max-plus-patch exists to give it. The lift closes that gap: at every pick,
// for each file a max-plus-patch rule claims that git merged clean, the rule
// reads the version from the pick's parent, from what the pick is applied
// on, and from the pick itself, and when both sides changed it and the
// merged value is not above trunk's, rewrites the merged file to trunk's
// value plus one patch, exactly as the strategy would have answered a
// conflict. The rewrite rides in the pick, in the simulation and the run
// alike. shift-bump lifts the same way, to the pick's own bump made on what
// the pick is applied on, whenever that differs from what git merged.

// lifter is a strategy whose rule may lift a version on a file git merged
// clean. Lift answers nil when the file needs nothing: the branch did not
// change the line, trunk did not, or the merged value is already above
// trunk's. It answers a *Refusal when a lift is due and the values are not
// X.Y.Z on both sides: the same refusal the strategy gives a conflict.
type lifter interface {
	Lift(path string, base, trunk, branch, merged []byte) (*Lift, error)
}

// Lift is one file rewritten: the bytes, and for the report the versions
// trunk took and the ones the branch now carries, in the file's own order.
type Lift struct {
	Content []byte
	From    []string
	To      []string
	// Bumps is what the branch bumped on each line, "a minor on 2.46.0",
	// when the rule shifted the bump rather than lifted the number.
	Bumps []string
}

// note is what a lift says beside its path: "lifted the version to 1.2.4:
// trunk took 1.2.3", or with two owned lines "lifted the versions to 1.2.4
// and 1.5.3: trunk took 1.2.3 and 1.5.2".
func (l Lift) note() string {
	noun := "version"
	if len(l.To) > 1 {
		noun = "versions"
	}
	if len(l.Bumps) > 0 {
		return fmt.Sprintf("shifted the %s to %s: the branch bumped %s, trunk took %s", noun, strings.Join(l.To, " and "), strings.Join(l.Bumps, " and "), strings.Join(l.From, " and "))
	}
	return fmt.Sprintf("lifted the %s to %s: trunk took %s", noun, strings.Join(l.To, " and "), strings.Join(l.From, " and "))
}

// lifts reports whether a declaration's rule lifts: max-plus-patch or
// shift-bump on the line owned-line owns, or on info.version of an openapi
// document. keep-branch
// and keep-trunk decide a conflict and never move a number, so a clean merge
// under them is left as git made it.
func (r Rule) lifts() bool {
	switch r.Strategy {
	case StrategyOwnedLine:
		return r.Rule == RuleMaxPlusPatch || r.Rule == RuleShiftBump
	case StrategyOpenAPI:
		return r.Rule == "" || r.Rule == RuleMaxPlusPatch || r.Rule == RuleShiftBump
	}
	return false
}

// liftPatterns is every path pattern a lifting rule claims.
func (c *Config) liftPatterns() []string {
	if c == nil {
		return nil
	}
	var patterns []string
	for _, r := range c.Conflicts {
		if r.lifts() {
			patterns = append(patterns, r.Paths...)
		}
	}
	return patterns
}

// shapeRefusal is the reason a lift gives a file whose owned lines do not
// pair up across the sides. The plan file recognises it: the advice for it
// is to check the lines, not to write a version.
const shapeRefusal = "the sides differ in the number of owned lines"

// versionValueRE says an owned line carries a version number of some kind —
// 1.2.3, 1.2.3-SNAPSHOT, 1.2.3.4 — rather than a placeholder such as
// ${git.build.version}, which the same regex claims and no bump ever moves.
var versionValueRE = regexp.MustCompile(`\d+\.\d+`)

// Lift rewrites each owned line both sides changed to the rule's answer over
// the merged line and trunk's. Lines carrying a version are paired by their
// place in the file (ownedPlace) when every side's places are unique: a line
// only one side has was added there and is left as git merged it, and a
// line one side removed is refused. Lines without places of their own, as
// in a flat file of versions, are paired by position, and a side with a
// different number of them is refused, rather than left to land on whatever
// git merged.
func (s OwnedLine) Lift(path string, base, trunk, branch, merged []byte) (*Lift, error) {
	_, shift := s.Rule.(shiftBump)
	if _, ok := s.Rule.(maxPlusPatch); !ok && !shift {
		return nil, nil
	}
	lines := strings.SplitAfter(string(merged), "\n")
	pairs, err := s.pair(path, base, trunk, branch, lines)
	if err != nil {
		return nil, err
	}
	var lift Lift
	for _, p := range pairs {
		if ownedValue(p.base) == ownedValue(p.branch) || ownedValue(p.base) == ownedValue(p.trunk) {
			continue
		}
		out, err := s.Rule.Apply(p.base, lines[p.at], p.trunk)
		if err != nil {
			return nil, Refuse(path, "%v", err)
		}
		if out == lines[p.at] {
			continue
		}
		lines[p.at] = out
		lift.From = append(lift.From, findSemver(p.trunk))
		lift.To = append(lift.To, findSemver(out))
		if shift {
			lift.Bumps = append(lift.Bumps, bumpKind(findSemver(p.base), findSemver(p.branch)))
		}
	}
	if len(lift.To) == 0 {
		return nil, nil
	}
	lift.Content = []byte(strings.Join(lines, ""))
	return &lift, nil
}

// ownedPair is one owned line of the merged file, at line at, with the line
// in the same place on base, trunk and branch.
type ownedPair struct {
	at                  int
	base, trunk, branch string
}

// pair matches the merged file's owned lines with every side's, by place
// when all places are unique, otherwise by position. Lines that are not on
// all three sides were added by one side, and have no pair.
func (s OwnedLine) pair(path string, base, trunk, branch []byte, merged []string) ([]ownedPair, error) {
	sides := [3][]string{strings.SplitAfter(string(base), "\n"), strings.SplitAfter(string(trunk), "\n"), strings.SplitAfter(string(branch), "\n")}
	var at [3][]int
	var places [3]map[string]string
	unique := true
	for i, lines := range sides {
		at[i] = s.versionedAt(lines)
		places[i] = s.places(lines, at[i])
		if places[i] == nil {
			unique = false
		}
	}
	mergedAt := s.versionedAt(merged)
	mergedPlaces := s.places(merged, mergedAt)
	if !unique || mergedPlaces == nil {
		n := len(mergedAt)
		if len(at[0]) != n || len(at[1]) != n || len(at[2]) != n {
			return nil, Refuse(path, shapeRefusal)
		}
		pairs := make([]ownedPair, n)
		for i, m := range mergedAt {
			pairs[i] = ownedPair{at: m, base: sides[0][at[0][i]], trunk: sides[1][at[1][i]], branch: sides[2][at[2][i]]}
		}
		return pairs, nil
	}
	for k := range places[0] {
		if _, ok := places[1][k]; !ok {
			return nil, Refuse(path, shapeRefusal)
		}
		if _, ok := places[2][k]; !ok {
			return nil, Refuse(path, shapeRefusal)
		}
	}
	var pairs []ownedPair
	for _, m := range mergedAt {
		k := ownedPlace(merged, m, s.Line)
		b, inBase := places[0][k]
		if !inBase {
			continue
		}
		pairs = append(pairs, ownedPair{at: m, base: b, trunk: places[1][k], branch: places[2][k]})
	}
	return pairs, nil
}

// versionedAt is the indexes of the owned lines carrying a version.
func (s OwnedLine) versionedAt(lines []string) []int {
	var at []int
	for i, l := range lines {
		if s.versioned(l) {
			at = append(at, i)
		}
	}
	return at
}

// places maps the place of each line at to the line, or is nil when two
// share a place.
func (s OwnedLine) places(lines []string, at []int) map[string]string {
	out := map[string]string{}
	for _, i := range at {
		k := ownedPlace(lines, i, s.Line)
		if _, dup := out[k]; dup {
			return nil
		}
		out[k] = lines[i]
	}
	return out
}

// versioned says line is an owned line carrying a version number.
func (s OwnedLine) versioned(line string) bool {
	return s.Line.MatchString(line) && versionValueRE.MatchString(line)
}

// ownedValue is what an owned line says: its version when it carries one,
// otherwise the whole line, so a line changed to something that is not a
// version still counts as changed.
func ownedValue(line string) string {
	if v := findSemver(line); v != "" {
		return v
	}
	return strings.TrimSpace(line)
}

// Lift rewrites info.version in place, touching no other byte of the
// document: the generated file is left exactly as the merge made it but for
// the one value.
func (s OpenAPI) Lift(path string, base, trunk, branch, merged []byte) (*Lift, error) {
	if s.Rule != "" && s.Rule != RuleMaxPlusPatch && s.Rule != RuleShiftBump {
		return nil, nil
	}
	// A side whose info.version cannot be read as one plain literal is
	// refused, never compared as "": an unreadable base would make every
	// change look like a bump, and an unreadable merged document would let a
	// due lift pass in silence.
	baseV, _, baseOK := infoVersion(base)
	trunkV, _, trunkOK := infoVersion(trunk)
	branchV, _, branchOK := infoVersion(branch)
	mergedV, at, mergedOK := infoVersion(merged)
	if !baseOK || !trunkOK || !branchOK || !mergedOK {
		return nil, Refuse(path, "info.version is not one plain string literal on every side")
	}
	if baseV == branchV || baseV == trunkV {
		return nil, nil
	}
	version, err := s.version(path, baseV, mergedV, trunkV)
	if err != nil {
		return nil, err
	}
	if version == mergedV {
		return nil, nil
	}
	out := make([]byte, 0, len(merged)+len(version)-len(mergedV))
	out = append(out, merged[:at]...)
	out = append(out, mustRaw(version)...)
	out = append(out, merged[at+len(mustRaw(mergedV)):]...)
	lift := &Lift{Content: out, From: []string{trunkV}, To: []string{version}}
	if s.Rule == RuleShiftBump {
		lift.Bumps = []string{bumpKind(baseV, branchV)}
	}
	return lift, nil
}

// infoVersion finds info.version in a document and where its literal starts.
// ok is false when the document has none, or the literal is not the plain
// JSON encoding of the value (an escape in it), in which case there is no
// single span to rewrite.
func infoVersion(data []byte) (value string, at int, ok bool) {
	dec := json.NewDecoder(bytes.NewReader(data))
	// One frame per open object or array; key says the next token in an
	// object is a key, since the decoder gives no other sign of which is
	// which. info is -1 once the info key is seen and its value is next, the
	// depth of the info object while inside it, and 0 otherwise.
	type frame struct{ object, key bool }
	var stack []frame
	info := 0
	for {
		tok, err := dec.Token()
		if err != nil {
			return "", 0, false
		}
		if d, isDelim := tok.(json.Delim); isDelim {
			switch d {
			case '{':
				stack = append(stack, frame{object: true, key: true})
				if info == -1 {
					info = len(stack)
				}
			case '[':
				stack = append(stack, frame{})
				if info == -1 {
					info = 0
				}
			default:
				if info == len(stack) {
					// The info object closed without a version.
					return "", 0, false
				}
				stack = stack[:len(stack)-1]
				if n := len(stack); n > 0 && stack[n-1].object {
					stack[n-1].key = true
				}
			}
			continue
		}
		if len(stack) == 0 {
			return "", 0, false
		}
		top := &stack[len(stack)-1]
		if !top.object || !top.key {
			// A scalar value; the next token in this object is a key.
			if top.object {
				top.key = true
			}
			if info == -1 {
				info = 0
			}
			continue
		}
		top.key = false
		key, _ := tok.(string)
		switch {
		case len(stack) == 1 && key == "info":
			info = -1
		case len(stack) == 2 && info == 2 && key == "version":
			v, err := dec.Token()
			if err != nil {
				return "", 0, false
			}
			s, isString := v.(string)
			if !isString {
				return "", 0, false
			}
			end := int(dec.InputOffset())
			lit := mustRaw(s)
			if end < len(lit) || !bytes.Equal(data[end-len(lit):end], lit) {
				return "", 0, false
			}
			return s, end - len(lit), true
		}
	}
}

// liftSides names the trees one lift reads at one pick: the pick's parent,
// what the pick is applied on, the pick, and where git left the merged
// result, as a cat-file prefix: "<tree>:" for a tree, ":0:" for the index.
type liftSides struct {
	base, trunk, branch string
	merged              string
}

// lifted is one file a lift answered: the outcome as a stop reports it, and
// the bytes to write when it lifted.
type lifted struct {
	Outcome FileOutcome
	Content []byte
}

// liftAt asks each lifting rule about the files the pick changed that git
// merged clean, and returns what they answered, in path order. skip is the
// paths the stop already put to a strategy: a conflict is the strategy's,
// never a lift's. root and onto are what FromRule needs.
func liftAt(dir string, cfg *Config, s liftSides, skip map[string]bool, root, onto string) ([]lifted, error) {
	patterns := cfg.liftPatterns()
	if len(patterns) == 0 {
		return nil, nil
	}
	changed, err := changedBlobs(dir, s.base, s.branch)
	if err != nil {
		return nil, err
	}
	var paths []string
	for p := range changed {
		if !skip[p] && matchesAny(patterns, p) {
			paths = append(paths, p)
		}
	}
	if len(paths) == 0 {
		return nil, nil
	}
	sort.Strings(paths)
	// A file trunk did not change since the pick's parent carries base's
	// value on trunk's side, so nothing is lifted there.
	onTrunk, err := changedBlobs(dir, s.base, s.trunk, paths...)
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(paths))
	for _, p := range paths {
		if _, ok := onTrunk[p]; ok {
			names = append(names, s.merged+p)
		}
	}
	if len(names) == 0 {
		return nil, nil
	}
	mergedOIDs, err := resolveNames(dir, names)
	if err != nil {
		return nil, err
	}
	var want []string
	seen := map[string]bool{}
	add := func(oid string) {
		if oid != "" && !seen[oid] {
			seen[oid] = true
			want = append(want, oid)
		}
	}
	for _, p := range paths {
		if _, ok := onTrunk[p]; !ok {
			continue
		}
		add(changed[p][0])
		add(changed[p][1])
		add(onTrunk[p][1])
		add(mergedOIDs[s.merged+p])
	}
	blobs, err := catFileBatch(dir, want)
	if err != nil {
		return nil, err
	}
	var out []lifted
	for _, p := range paths {
		merged, ok := mergedOIDs[s.merged+p]
		if !ok {
			continue
		}
		rule, ok := cfg.RuleFor(p)
		if !ok || !rule.lifts() {
			continue
		}
		strategy, err := FromRule(rule, root, onto)
		if err != nil {
			return out, fmt.Errorf("%s: %w", p, err)
		}
		l, ok := strategy.(lifter)
		if !ok {
			continue
		}
		res, err := l.Lift(p, blobs[changed[p][0]], blobs[onTrunk[p][1]], blobs[changed[p][1]], blobs[merged])
		outcome := FileOutcome{Path: p, Strategy: rule.Strategy}
		switch {
		case err != nil:
			ref := refusalOf(err)
			if ref == nil {
				return out, fmt.Errorf("%s: %w", p, err)
			}
			outcome.Lifted, outcome.Note = true, ref.Reason
			out = append(out, lifted{Outcome: outcome})
		case res != nil:
			outcome.Resolved, outcome.Lifted, outcome.Note = true, true, res.note()
			out = append(out, lifted{Outcome: outcome, Content: res.Content})
		}
	}
	return out, nil
}

// changedBlobs is the regular files modified in place between two trees, as
// path → (from, to) blob ids, limited to paths when any are given. An added,
// deleted, renamed or non-regular entry is not a line both sides could have
// bumped, and is left out.
func changedBlobs(dir, from, to string, paths ...string) (map[string][2]string, error) {
	args := []string{"--literal-pathspecs", "diff-tree", "-r", "-z", "--no-commit-id", "--no-renames", "--diff-filter=M", from, to, "--"}
	args = append(args, paths...)
	out, err := gitEnv(dir, nil, nil, args...)
	if err != nil {
		return nil, fmt.Errorf("diff-tree %s %s: %w", from, to, err)
	}
	changed := map[string][2]string{}
	records := strings.Split(out, "\x00")
	for i := 0; i+1 < len(records); i += 2 {
		f := strings.Fields(strings.TrimPrefix(records[i], ":"))
		if len(f) != 5 || !regularMode(f[0]) || !regularMode(f[1]) {
			continue
		}
		changed[records[i+1]] = [2]string{f[2], f[3]}
	}
	return changed, nil
}

func regularMode(mode string) bool { return mode == "100644" || mode == "100755" }

// resolveNames resolves object names ("<tree>:<path>", ":0:<path>") to blob
// ids with one git, leaving out the ones that name nothing.
func resolveNames(dir string, names []string) (map[string]string, error) {
	out, err := runGit(dir, nil, strings.NewReader(strings.Join(names, "\n")+"\n"), "cat-file", "--batch-check")
	if err != nil {
		return nil, fmt.Errorf("git cat-file --batch-check: %w", err)
	}
	lines := strings.Split(strings.TrimRight(string(out), "\n"), "\n")
	if len(lines) != len(names) {
		return nil, fmt.Errorf("git cat-file --batch-check: %d answers for %d names", len(lines), len(names))
	}
	oids := map[string]string{}
	for i, line := range lines {
		f := strings.Fields(line)
		if len(f) == 3 && f[1] == "blob" {
			oids[names[i]] = f[0]
		}
	}
	return oids, nil
}

// commitPaths is one commit of a log with the paths it changed, and whether
// the other side of a symmetric range already carries its patch (OnTrunk:
// git's cherry mark), which a rebase drops before it is ever applied.
type commitPaths struct {
	SHA     string
	Subject string
	Paths   []string
	OnTrunk bool
}

// carried is whether a rebase leaves c out before it applies it: trunk
// already carries its patch, and no lifting rule (lift) claims a file it
// changes. One a rule claims is kept in the list, so that a bump both sides
// made is replayed and lifted rather than dropped unseen.
func (c commitPaths) carried(lift []string) bool { return c.OnTrunk && !touchesAny(lift, c.Paths) }

// logWithPaths lists commits with their subjects, cherry marks and changed
// paths, one git for the whole range; args select and order them as `git
// log` would. The mark is only meaningful for a symmetric range.
func logWithPaths(dir string, args ...string) ([]commitPaths, error) {
	full := append([]string{"log", "--cherry-mark", "--format=%x01%m%H%x00%s", "--name-only", "-z", "--no-renames"}, args...)
	out, err := runGit(dir, nil, nil, full...)
	if err != nil {
		return nil, err
	}
	var commits []commitPaths
	for _, rec := range strings.Split(string(out), "\x01") {
		if rec == "" {
			continue
		}
		// With -z the format ends in NUL, and a newline then opens the paths.
		sha, rest, _ := strings.Cut(rec, "\x00")
		subject, rest, _ := strings.Cut(rest, "\x00")
		c := commitPaths{SHA: sha, Subject: subject}
		if len(sha) > 40 && strings.ContainsRune("<>=-", rune(sha[0])) {
			c.SHA, c.OnTrunk = sha[1:], sha[0] == '='
		}
		for _, p := range strings.Split(strings.TrimPrefix(rest, "\n"), "\x00") {
			if p != "" {
				c.Paths = append(c.Paths, p)
			}
		}
		commits = append(commits, c)
	}
	return commits, nil
}

// touchesAny reports whether any of paths matches any of patterns.
func touchesAny(patterns, paths []string) bool {
	for _, p := range paths {
		if matchesAny(patterns, p) {
			return true
		}
	}
	return false
}

// plainEditor writes the sequence editor that takes a run's stops out of the
// list again: every break dropped, every edit a pick. A run's list holds no
// edit or break of anybody else's, so nothing else is touched.
func plainEditor(w io.Writer) { plainEditorKeeping(w, "") }

// plainEditorKeeping is plainEditor keeping the edit of keep, a full id:
// the stop --edit asked for is the person's, not the run's.
func plainEditorKeeping(w io.Writer, keep string) {
	fmt.Fprintln(w, "#!/bin/sh")
	fmt.Fprintln(w, "# wt sync: the list a plain rebase would have, for a person to continue")
	fmt.Fprintf(w, "keep=%s\n", shellQuote(keep))
	fmt.Fprintln(w, `while IFS= read -r line || [ -n "$line" ]; do`)
	fmt.Fprintln(w, `  case "$line" in`)
	fmt.Fprintln(w, `    break) ;;`)
	fmt.Fprintln(w, `    "edit "*) rest=${line#edit }; id=${rest%% *}`)
	fmt.Fprintf(w, "%s\n", "      case \"$keep\" in \"$id\"*) printf '%s\\n' \"$line\" ;; *) printf '%s\\n' \"pick $rest\" ;; esac ;;")
	fmt.Fprintf(w, "%s\n", "    *) printf '%s\\n' \"$line\" ;;")
	fmt.Fprintln(w, `  esac`)
	fmt.Fprintln(w, `done < "$1" > "$1.wt" && mv "$1.wt" "$1"`)
}
