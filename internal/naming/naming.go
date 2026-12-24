// Package naming converts between a piece of work, its branch and its path.
//
// The layout is <parent>/<repo><suffix>/<type><suffix>/<work>, so the path tail
// below <repo><suffix>/ is character-for-character the branch name of a
// worktree `wt new` makes. Path and branch therefore convert to each other with
// no rules to remember, and `git worktree list` reads identically to the
// directory tree. `wt checkout` can put a branch in a folder of another name.
//
// A branch may carry a different suffix from the folders, or none at all —
// feature/login-crash under feature_wt/login-crash — when a repository or the
// person running wt says so. The layout on disk is unchanged by that: the
// folders are wt's, and only the name the branch goes by moves.
package naming

import (
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
)

// Scheme is one repository's half of the layout: where its worktrees sit, what
// it is called, and the suffix that marks a type. Every conversion between a
// piece of work, its branch and its path needs all three, so they travel
// together rather than as three strings a caller can swap by accident.
type Scheme struct {
	// Parent is the directory holding <Repo><Suffix>.
	Parent string
	// Repo is the repository's name.
	Repo string
	// Suffix marks a type in a branch name, e.g. "_wt". It is empty where
	// the branches are to read feature/login-crash.
	Suffix string
	// DirSuffix marks a type in a worktree path. It is Suffix where it is
	// not given, and DefaultSuffix where that is empty too: <Parent>/<Repo>
	// is the main checkout, so worktrees under no suffix at all would be
	// created inside it. The folders are wt's layout, not a name anybody
	// types, which is why they always carry one.
	DirSuffix string
	// Vocab is what each type is called. The zero value calls every type by
	// its own name, which is what a repository saying nothing gets.
	Vocab Vocab
	// T3Root is the directory T3 Code puts this repository's worktrees in,
	// <worktrees directory>/<Repo>, or empty where it is not known.
	T3Root string
	// OrcaRoots are the directories Orca puts this repository's worktrees
	// in, the current one first, or none where that is not known.
	OrcaRoots []string
}

// Vocab is a repository's type vocabulary: the types it works in, and the word
// each one goes by in a branch name where that differs from the type itself.
//
// The type is the identity — a fix is a fix whether its branches say fix,
// fix_wt or bugfix — so it is what the folders carry and what every command
// reasons in. Only the branch reads the word, which is why renaming one
// strands no checkout.
type Vocab struct {
	// Types is the types a worktree may have, in the order they are offered.
	Types []string
	// Names maps a type to the word its branches carry, for the types called
	// something else: {"feat": "feature"}.
	Names map[string]string
}

// Word is what typ's branches call it.
func (v Vocab) Word(typ string) string {
	if word, ok := v.Names[typ]; ok && word != "" {
		return word
	}
	return typ
}

// Canonical is the type a branch's word names: the type it is a word for, or
// the word itself. A word wt has never heard of comes back unchanged, because
// branches outside the convention are read here too and are nobody's to
// rename.
func (v Vocab) Canonical(word string) string {
	for typ, name := range v.Names {
		if name == word {
			return typ
		}
	}
	return word
}

// Type reads a word as one of this vocabulary's types, in either spelling:
// the word the branches carry, or the type itself, which is what the folders
// carry and what a person may well have in front of them instead. ok is false
// for a word that is neither.
func (v Vocab) Type(word string) (typ string, ok bool) {
	for _, t := range v.Types {
		if word == t || word == v.Word(t) {
			return t, true
		}
	}
	return "", false
}

// Words is every type as a person types it, in Types order. It is what the
// completions offer and what an unknown type is answered with.
func (v Vocab) Words() []string {
	out := make([]string, 0, len(v.Types))
	for _, t := range v.Types {
		out = append(out, v.Word(t))
	}
	return out
}

// Branch builds the branch for a piece of work, e.g. fix_wt/login-crash.
func (s Scheme) Branch(typ, work string) string {
	return s.Vocab.Word(typ) + s.Suffix + "/" + work
}

// Parse splits a worktree branch into its type and work name. ok is false for
// any branch that does not follow the convention.
func (s Scheme) Parse(branch string) (typ, work string, ok bool) {
	word, work, ok := parseBranch(branch, s.Suffix)
	if !ok {
		return "", "", false
	}
	return s.Vocab.Canonical(word), work, true
}

// Dir returns the canonical absolute path for a piece of work.
func (s Scheme) Dir(typ, work string) string {
	return filepath.Join(s.Container(), typ+s.dirSuffix(), work)
}

// Container is the folder every one of this repository's worktrees goes in:
// <Parent>/<Repo><suffix>.
func (s Scheme) Container() string {
	return filepath.Join(s.Parent, RepoDirName(s.Repo, s.dirSuffix()))
}

// Classify reports which layout path follows for the given piece of work. A
// folder ClassifyPath reads is wt's own whatever branch is in it: `wt checkout`
// takes another work name than the branch's.
func (s Scheme) Classify(path, typ, work string) Layout {
	if path == s.Dir(typ, work) {
		return Canonical
	}
	// The tools first: in a repository named <x>_wt, Superset's folders read as
	// <type>_wt/<name> too.
	if tool := s.ToolLayout(path); tool != Foreign {
		return tool
	}
	if _, _, ok := s.ClassifyPath(path); ok {
		return Canonical
	}
	return Foreign
}

// ToolLayout is the layout of the tool whose worktree directory holds path,
// or Foreign where no tool's does and for the main checkout. It is the one
// answer to which tool a path belongs to, and it needs no branch, so it also
// recognises a worktree whose branch wt cannot parse.
func (s Scheme) ToolLayout(path string) Layout {
	path = filepath.Clean(path)
	switch {
	case path == filepath.Join(s.Parent, s.Repo):
		return Foreign
	case strings.HasPrefix(path, supersetRoot(s.Parent, s.Repo, s.dirSuffix())+string(filepath.Separator)):
		return Superset
	case folderOf(s.T3Root, path):
		// T3 names each folder after the temporary branch it starts on,
		// t3-<hex>, and renames only the branch, so the folder never gives
		// the work name and the test is the directory alone.
		return T3
	case slices.ContainsFunc(s.OrcaRoots, func(root string) bool { return folderOf(root, path) }):
		return Orca
	}
	return Foreign
}

// folderOf reports whether path is a folder directly in root; never when
// root is not known.
func folderOf(root, path string) bool {
	if root == "" {
		return false
	}
	rest, found := strings.CutPrefix(path, filepath.Clean(root)+string(filepath.Separator))
	return found && rest != "" && !strings.Contains(rest, string(filepath.Separator))
}

// ClassifyBranch reads a worktree's branch and path together: the type and work
// name the branch carries, and the layout its path follows for them. ok is
// false for a branch outside the convention; the layout is then the tool's
// whose directory holds the path, or Foreign.
func (s Scheme) ClassifyBranch(path, branch string) (typ, work string, l Layout, ok bool) {
	typ, work, ok = s.Parse(branch)
	if !ok {
		return "", "", s.ToolLayout(path), false
	}
	return typ, work, s.Classify(path, typ, work), true
}

// ClassifyPath reads the type and work name a path carries, when the path is
// one this scheme spells: <Parent>/<Repo><Suffix>/<typ><Suffix>/<work>.
//
// It names the worktrees whose branch follows no convention: `wt checkout` of
// somebody else's branch, and `wt pr checkout`. Superset's tree has one
// segment more, so its paths do not match.
func (s Scheme) ClassifyPath(path string) (typ, work string, ok bool) {
	sep := string(filepath.Separator)
	rest, found := strings.CutPrefix(filepath.Clean(path), s.Container()+sep)
	if !found {
		return "", "", false
	}
	head, work, found := strings.Cut(rest, sep)
	if !found || work == "" || strings.Contains(work, sep) {
		return "", "", false
	}
	typ, ok = strings.CutSuffix(head, s.dirSuffix())
	if !ok || typ == "" {
		return "", "", false
	}
	return typ, work, true
}

// dirSuffix is what the folders carry, which is never nothing: the branch's
// suffix where they were given none of their own, and DefaultSuffix where the
// branches carry none either.
func (s Scheme) dirSuffix() string {
	switch {
	case s.DirSuffix != "":
		return s.DirSuffix
	case s.Suffix != "":
		return s.Suffix
	}
	return DefaultSuffix
}

func parseBranch(branch, suffix string) (typ, work string, ok bool) {
	head, rest, found := strings.Cut(branch, "/")
	if !found || rest == "" {
		return "", "", false
	}
	typ, ok = strings.CutSuffix(head, suffix)
	if !ok || typ == "" {
		return "", "", false
	}
	return typ, rest, true
}

// DefaultSuffix marks a type in a worktree path, and in the branch that goes
// with it, unless a repository says otherwise.
const DefaultSuffix = "_wt"

// RepoDirName is the folder holding one repository's worktrees:
// <repo><suffix>, or <repo>_wt when it is given no suffix.
func RepoDirName(repoName, suffix string) string {
	if suffix == "" {
		suffix = DefaultSuffix
	}
	return repoName + suffix
}

// StripPrefix returns the work name, or the branch unchanged when it does not
// follow the convention. It takes a bare branch suffix because `wt find` reads
// the branches of repositories it holds nothing else about.
func StripPrefix(branch, suffix string) string {
	if _, work, ok := parseBranch(branch, suffix); ok {
		return work
	}
	return branch
}

// supersetRoot is the directory Superset puts every worktree of a
// repository under, <parent>/<repo><suffix>/<repo>. Superset joins its
// per-project worktree base directory with <repo>/<branch>, and that base is
// already <parent>/<repo><suffix>; no setting on either side removes the extra
// segment, so the two tools cannot be made to agree on one path.
func supersetRoot(parent, repoName, suffix string) string {
	return filepath.Join(parent, RepoDirName(repoName, suffix), repoName)
}

// Layout names the shape a worktree's path follows.
type Layout int

const (
	// Foreign is a path wt does not recognise: a pre-migration <repo>-<work>
	// checkout, or a plain `git worktree add` anywhere at all. Nothing holds
	// these paths, so `wt migrate` is free to move them.
	Foreign Layout = iota
	// Canonical is a folder of the kind wt creates, whatever branch is in it.
	Canonical
	// Superset is the path Superset creates. It is hardcoded in that tool,
	// which also stores the absolute path of every workspace, so moving one of
	// these breaks the workspace that owns it.
	Superset
	// T3 is the path T3 Code creates, <worktrees directory>/<repo>/<folder>.
	// T3 stores it on the thread that works there, so like Superset's it is
	// left where it is.
	T3
	// Orca is the path Orca creates, one folder below one of its workspace
	// directories. Orca stores it on its workspace, and removes the worktree
	// and its branch itself.
	Orca
)

// Owner is the tool that made a worktree in this layout and holds its path,
// "" for wt's own layout and for Foreign.
func (l Layout) Owner() string {
	switch l {
	case Superset:
		return "Superset"
	case T3:
		return "T3 Code"
	case Orca:
		return "Orca"
	default:
		return ""
	}
}

func (l Layout) String() string {
	switch l {
	case Canonical:
		return "canonical"
	case Superset:
		return "superset"
	case T3:
		return "t3"
	case Orca:
		return "orca"
	default:
		return "foreign"
	}
}

// ParseSpec reads a "<type>/<work>" argument, or a bare "<work>" whose type is
// read out of the name when it starts with one, and is defaultType otherwise.
// An explicit type always wins over the name.
//
// A type may be written as the word its branches carry or as the type itself:
// where feat is called feature, `wt new feature/login` and `wt new feat/login`
// are the same piece of work, because one of them is what the branches say and
// the other is what the folders do.
func ParseSpec(spec, defaultType string, v Vocab) (typ, work string, err error) {
	spec = strings.TrimSpace(spec)
	if spec == "" {
		return "", "", errors.New("no work name given")
	}
	if strings.Count(spec, "/") > 1 {
		return "", "", fmt.Errorf("%q has too many slashes; expected <type>/<work> or <work>", spec)
	}
	if head, rest, found := strings.Cut(spec, "/"); found {
		if head == "" || rest == "" {
			return "", "", fmt.Errorf("%q is not a valid <type>/<work>", spec)
		}
		return v.Canonical(head), rest, nil
	}
	if t, rest, ok := InferType(spec, v); ok {
		return t, rest, nil
	}
	return defaultType, spec, nil
}

// InferType splits a leading "<type>_" or "<type>-" off a work name, when that
// prefix is one of the repository's types and something is left after it.
//
// The type is a judgement about the work, and the two tools that create
// worktrees here cannot both be told it: Superset mints every branch from one
// fixed prefix, so the only place the type can travel is inside the name a
// person types. "fix_dev-123" is a fix, not a feature called "fix_dev-123".
func InferType(work string, v Vocab) (typ, rest string, ok bool) {
	for _, sep := range []string{"_", "-"} {
		head, tail, found := strings.Cut(work, sep)
		if !found || head == "" || tail == "" {
			continue
		}
		for _, t := range v.Types {
			// Either spelling: the word the branches carry is the one a
			// person has in front of them, and the type is the one they see
			// in the folders.
			if head == t || head == v.Word(t) {
				return t, tail, true
			}
		}
	}
	return "", "", false
}
