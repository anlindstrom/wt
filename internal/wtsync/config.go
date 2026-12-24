package wtsync

import (
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"

	"github.com/anlindstrom/wt/internal/git"
	"github.com/anlindstrom/wt/internal/repo"
)

// ConfigFile is the declaration at the top of a repository.
const ConfigFile = ".wt-sync.yaml"

// ErrUndeclared means trunk carries no declaration: the repository is reported
// by wt sync and never rebased.
var ErrUndeclared = errors.New("no " + ConfigFile + " on trunk")

// Rule declares that files matching Paths have one conflict shape.
type Rule struct {
	Paths    []string `yaml:"paths"`
	Strategy string   `yaml:"strategy"`
	// Line is the regex of the owned line (owned-line) or the list line
	// (list-union).
	Line string `yaml:"line"`
	// Rule decides the value of an owned line or an OpenAPI version:
	// max-plus-patch, shift-bump, keep-branch or keep-trunk.
	Rule string `yaml:"rule"`
	// Delimiter separates list-union items; "," when omitted.
	Delimiter string `yaml:"delimiter"`
	// Run is the executable of a script strategy, relative to the root.
	Run string `yaml:"run"`

	// line is Line compiled and value is Rule resolved, both filled in by
	// Parse: a declaration is checked once, and nothing downstream compiles
	// or re-resolves them. Both are nil on a Rule built by hand.
	line  *regexp.Regexp
	value ValueRule
}

// Deferred is work that runs once after the last commit is replayed, or,
// with each or fold, at the end of every layer inside the rebase.
type Deferred struct {
	Run string `yaml:"run"`
	// Paths gate the step on what the rebase changed; empty means always.
	Paths []string `yaml:"paths"`
	// Commit is the message for the step's output, when it changes tracked
	// files; empty means the output is never committed.
	Commit string `yaml:"commit"`
	// Needs names the tools the step cannot run without, from KnownNeeds:
	// a run probes each before it moves anything.
	Needs []string `yaml:"needs"`
	// Each is "layer" for a step that runs at every layer tip of a stack,
	// bottom first, inside the rebase; empty runs it once, after the rebase.
	Each string `yaml:"each"`
	// Fold is "owner" for a step whose output is folded into the last
	// commit of the layer that changed one of Paths; needs Paths. Empty
	// commits the output on top, as Commit says.
	Fold string `yaml:"fold"`
}

// The values of a deferred step's each and fold.
const (
	EachLayer = "layer"
	FoldOwner = "owner"
)

// PerLayer is whether the step runs inside the rebase, at the end of a
// layer, rather than once after it: each: layer, or fold: owner, which
// without each: layer takes everything the rebase replayed as one layer.
func (d Deferred) PerLayer() bool { return d.Each == EachLayer || d.Fold == FoldOwner }

func (d Deferred) matches(paths []string) bool {
	return len(d.Paths) == 0 || touchesAny(d.Paths, paths)
}

// isDue is whether the step runs over a change to changed: a wt sync steps run
// forces it, the last run left it owed there, or one of its paths changed.
func (d Deferred) isDue(changed []string, forced, owed bool) bool {
	return forced || owed || d.matches(changed)
}

// runsAtLayer is whether a per-layer step runs at the end of a layer, top
// being the last one.
func (d Deferred) runsAtLayer(top bool) bool { return d.Each == EachLayer || top }

// mayCommit is whether a per-layer step that runs over a layer changing paths
// can leave it ending on another commit than the rebase put there.
func (c *Config) mayCommit(paths []string) bool {
	return slices.ContainsFunc(c.LayerSteps(), func(d Deferred) bool {
		return (d.Commit != "" || d.Fold != "") && d.matches(paths)
	})
}

// LayerSteps is the deferred steps that run at the end of a layer, in the
// order declared.
func (c *Config) LayerSteps() []Deferred {
	var out []Deferred
	if c == nil {
		return nil
	}
	for _, d := range c.Defer {
		if d.PerLayer() {
			out = append(out, d)
		}
	}
	return out
}

// StackFoldRefusal is why a rebase of a stack held on one line cannot take
// this declaration, "" when it can: a step with fold: owner and no each:
// layer folds into everything the rebase replayed as one layer, which on a
// line would rewrite commits below the layers' markers.
func (c *Config) StackFoldRefusal() string {
	if c == nil {
		return ""
	}
	for _, d := range c.Defer {
		if d.Fold == FoldOwner && d.Each != EachLayer {
			return fmt.Sprintf("the step %q has fold: owner without each: layer, which folds into the whole rebase as one layer; "+
				"on a stack held on one line that would rewrite commits under the layers' markers, so --stack refuses it: add each: layer to it", d.Run)
		}
	}
	return ""
}

// AfterSteps is the deferred steps that run once after the rebase.
func (c *Config) AfterSteps() []Deferred {
	var out []Deferred
	if c == nil {
		return nil
	}
	for _, d := range c.Defer {
		if !d.PerLayer() {
			out = append(out, d)
		}
	}
	return out
}

// EachCommit is a check that runs after every replayed commit touching one
// of its paths, at that commit. It must not change tracked files.
type EachCommit struct {
	Run string `yaml:"run"`
	// Paths gate the check on what the replayed commit changes; empty means
	// every commit.
	Paths []string `yaml:"paths"`
	// Needs is as on a deferred step.
	Needs []string `yaml:"needs"`
	// Retry runs, as Run does, only when Run fails.
	Retry string `yaml:"retry"`
	// full takes all a run of it prints, not only the tail.
	full io.Writer
}

func (s EachCommit) matches(paths []string) bool {
	return len(s.Paths) == 0 || touchesAny(s.Paths, paths)
}

// Config is one repository's .wt-sync.yaml.
type Config struct {
	Conflicts       []Rule       `yaml:"conflicts"`
	Defer           []Deferred   `yaml:"defer"`
	EachCommit      []EachCommit `yaml:"each_commit"`
	DependencyGraph []string     `yaml:"dependency_graph"`
	// TestPaths are the globs of the test files: a finished rebase names
	// each commit whose replay kept only these.
	TestPaths []string `yaml:"test_paths"`
}

// LoadFromTrunk reads the declaration from origin/<trunk>, never from a
// working tree: the file names executables, and a feature branch must not be
// able to change what runs unattended.
func LoadFromTrunk(mainRoot, trunk string) (*Config, error) {
	ref := repo.OriginRef(trunk)
	tip, ok, err := resolveRev(mainRoot, string(ref))
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, fmt.Errorf("%s is not known here; run git fetch origin", ref.Short())
	}
	return LoadFromRef(mainRoot, tip)
}

// LoadFromRef reads the declaration from a commit.
// A run passes the SHA it pinned, so the declaration comes from the same trunk
// as every rebase target even when someone else fetches underneath it mid-run.
func LoadFromRef(mainRoot, ref string) (*Config, error) {
	out, err := git.Run(mainRoot, "show", ref+":"+ConfigFile)
	if err != nil {
		var gerr *git.Error
		if errors.As(err, &gerr) && !gerr.TimedOut {
			switch said := gerr.Stderr; {
			case strings.Contains(said, "does not exist") || strings.Contains(said, "exists on disk, but not in"):
				return nil, ErrUndeclared
			case strings.Contains(said, "invalid object name") || strings.Contains(said, "unknown revision"):
				return nil, fmt.Errorf("%s is not known here; run git fetch origin", repo.Ref(ref).Short())
			}
		}
		return nil, err
	}
	return Parse([]byte(out))
}

// Parse decodes and validates a declaration, filling in defaults.
func Parse(data []byte) (*Config, error) {
	cfg, err := decodeConfig(data)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", ConfigFile, err)
	}
	for i := range cfg.Conflicts {
		r := &cfg.Conflicts[i]
		if len(r.Paths) == 0 {
			return nil, fmt.Errorf("%s: conflicts[%d] has no paths", ConfigFile, i)
		}
		k, ok := kinds[r.Strategy]
		if !ok {
			return nil, fmt.Errorf("%s: conflicts[%d]: unknown strategy %q", ConfigFile, i, r.Strategy)
		}
		if err := k.prepare(r); err != nil {
			return nil, fmt.Errorf("%s: conflicts[%d]: %w", ConfigFile, i, err)
		}
		if r.Rule != "" {
			v, err := RuleNamed(r.Rule)
			if err != nil {
				return nil, fmt.Errorf("%s: conflicts[%d]: %w", ConfigFile, i, err)
			}
			r.value = v
		}
	}
	for i, d := range cfg.Defer {
		if d.Run == "" {
			return nil, fmt.Errorf("%s: defer[%d] has no run", ConfigFile, i)
		}
		if err := checkNeeds(d.Needs); err != nil {
			return nil, fmt.Errorf("%s: defer[%d]: %w", ConfigFile, i, err)
		}
		switch {
		case d.Each != "" && d.Each != EachLayer:
			return nil, fmt.Errorf("%s: defer[%d]: unknown each %q: the one there is is %q", ConfigFile, i, d.Each, EachLayer)
		case d.Fold != "" && d.Fold != FoldOwner:
			return nil, fmt.Errorf("%s: defer[%d]: unknown fold %q: the one there is is %q", ConfigFile, i, d.Fold, FoldOwner)
		case d.Fold == FoldOwner && len(d.Paths) == 0:
			return nil, fmt.Errorf("%s: defer[%d]: fold: owner needs paths: they name the files the step writes and the commit that owns them", ConfigFile, i)
		}
	}
	for i, c := range cfg.EachCommit {
		if c.Run == "" {
			return nil, fmt.Errorf("%s: each_commit[%d] has no run", ConfigFile, i)
		}
		if err := checkNeeds(c.Needs); err != nil {
			return nil, fmt.Errorf("%s: each_commit[%d]: %w", ConfigFile, i, err)
		}
	}
	for i, p := range cfg.TestPaths {
		if p == "" {
			return nil, fmt.Errorf("%s: test_paths[%d] is empty: a glob like **/*Test.java names the test files", ConfigFile, i)
		}
	}
	return &cfg, nil
}

// escapesRoot reports whether p contains a ".." segment, which would let a
// script strategy reach outside the repository root.
func escapesRoot(p string) bool {
	for _, seg := range strings.Split(p, "/") {
		if seg == ".." {
			return true
		}
	}
	return false
}

// RuleFor returns the first rule claiming path.
func (c *Config) RuleFor(path string) (Rule, bool) {
	for _, r := range c.Conflicts {
		if matchesAny(r.Paths, path) {
			return r, true
		}
	}
	return Rule{}, false
}

// MatchGlob matches a root-relative path against a pattern where `*` spans
// one path segment and `**` spans any number, including none. Patterns are
// matched, never expanded against the disk.
func MatchGlob(pattern, path string) bool {
	return matchSegments(strings.Split(pattern, "/"), strings.Split(path, "/"))
}

// matchesAny reports whether path matches any of patterns.
func matchesAny(patterns []string, path string) bool {
	for _, p := range patterns {
		if MatchGlob(p, path) {
			return true
		}
	}
	return false
}

func matchSegments(pat, segs []string) bool {
	if len(pat) == 0 {
		return len(segs) == 0
	}
	if pat[0] == "**" {
		for i := 0; i <= len(segs); i++ {
			if matchSegments(pat[1:], segs[i:]) {
				return true
			}
		}
		return false
	}
	if len(segs) == 0 {
		return false
	}
	if !matchSegment(pat[0], segs[0]) {
		return false
	}
	return matchSegments(pat[1:], segs[1:])
}

// matchSegment matches one segment where `*` spans any characters.
func matchSegment(pat, seg string) bool {
	parts := strings.Split(pat, "*")
	if len(parts) == 1 {
		return pat == seg
	}
	if !strings.HasPrefix(seg, parts[0]) {
		return false
	}
	seg = seg[len(parts[0]):]
	for _, part := range parts[1 : len(parts)-1] {
		i := strings.Index(seg, part)
		if i < 0 {
			return false
		}
		seg = seg[i+len(part):]
	}
	return strings.HasSuffix(seg, parts[len(parts)-1])
}
