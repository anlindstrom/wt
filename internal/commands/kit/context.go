// Package kit is what every wt subcommand shares: the Context a command
// runs in, how it finds repositories and worktrees, GitHub and its cache,
// the tables it prints, and the --json vocabulary and signal handling its
// journals share.
package kit

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/anlindstrom/wt/internal/config"
	"github.com/anlindstrom/wt/internal/jsonout"
	"github.com/anlindstrom/wt/internal/naming"
	"github.com/anlindstrom/wt/internal/repo"
)

// Context is the repository and configuration a subcommand operates on.
type Context struct {
	Repo   *repo.Repo
	Config *config.Config
	// ConfigError records why Config fell back to defaults, when it did.
	// Only OpenLenient sets it; Open fails outright instead.
	ConfigError error
	// User is this person's own configuration, which decides which
	// integrations wt uses at all. Never nil.
	User *config.User
	// UserError is what was wrong with the user file, when something was. It
	// never stops a command: see Open.
	UserError error
	// Cwd is the directory the context was opened from: where the caller is
	// standing.
	Cwd string
	// Warn is where an integration that was supposed to work says it did
	// not: stderr, never the command's own output and never its exit code.
	// Nil discards.
	Warn io.Writer
	// Warned is the topics already spoken about.
	Warned map[string]bool
	// GitHubFake, when set, is the GitHub this context sees; nil but in
	// tests.
	GitHubFake *GitHubFake
	// SupersetFake, when set, is the *superset.Status this context sees in
	// place of supersetws.Probe; nil but in tests. supersetws sets and reads
	// it, and kit carries it without looking, so that kit does not depend on
	// Superset.
	SupersetFake any
	// Agents, when set, is who this context sees in its worktrees in place of
	// MachineAgents, func by func; nil but in tests.
	Agents *Agents
	// Machine is the platform, home and launchctl this context sees; zero
	// is the machine's own.
	Machine Machine
	// Roots, when set, are the directories Find scans for other
	// repositories in place of Roots'; nil but in tests.
	Roots []string
	orca  *orcaCache
}

// The warning topics. One line per topic per invocation, so a command that
// asks GitHub twice complains once.
const (
	WarnUserConfig = "user config"
	WarnGitHub     = "github"
	WarnDetected   = "detected config"
	WarnTrunkFetch = "trunk fetch"
	WarnOrca       = "orca"
	WarnT3         = "t3" // one topic for each worktree, its path after this
)

// WarnTo gives the context somewhere to put its warnings, as Open does, and
// says at once what it already knows went wrong with the user file: that wt
// could not read it at all, and every integration is off for this run, or
// which part of it wt is ignoring. io.Discard is no writer at all, so that a
// warning it swallowed is still said to a writer given later.
func (c *Context) WarnTo(w io.Writer) {
	if w == io.Discard {
		w = nil
	}
	c.Warn = w
	switch {
	case c.UserError == nil:
	case c.UserConfig().Unusable:
		c.Warnf(WarnUserConfig, "every integration is off for this run: %v", c.UserError)
	default:
		c.Warnf(WarnUserConfig, "ignoring %v", c.UserError)
	}
}

// SettingsUnread refuses a command that deletes by the person's own settings
// when the user file holds one of keys and wt could not read it: a default
// would stand in for what they wrote. Nil when every key is known.
func (c *Context) SettingsUnread(keys ...string) error {
	u := c.UserConfig()
	if !u.Unread(keys...) {
		return nil
	}
	why := u.Path
	if c.UserError != nil {
		why = c.UserError.Error()
	}
	return fmt.Errorf("your wt config could not be read, so wt does not know what to keep: %s\n"+
		"  fix the file (wt doctor checks it), then run this again", why)
}

// Warnf writes one warning line about topic, the first time that topic comes
// up. A context nobody gave a writer to says nothing.
func (c *Context) Warnf(topic, format string, args ...any) {
	if c.Warn == nil || c.Warned[topic] {
		return
	}
	if c.Warned == nil {
		c.Warned = map[string]bool{}
	}
	c.Warned[topic] = true
	fmt.Fprintf(c.Warn, "wt: "+format+"\n", args...)
}

// Open discovers the repository containing cwd and loads its configuration.
// warn is where its warnings go (WarnTo): stderr for a command, io.Discard
// where nothing may be said, as in shell completion.
func Open(cwd string, warn io.Writer) (*Context, error) {
	r, err := repo.Discover(cwd)
	if err != nil {
		return nil, err
	}
	c, _, err := loadFor(r)
	if err != nil {
		return nil, err
	}
	// A user file wt cannot read costs the integrations, not the command:
	// every one of them is off for the run, because a file the person wrote
	// and wt cannot parse is no licence to fall back to a default that
	// switches one on. A file that parses with one bad key keeps its good
	// keys. WarnTo says which it was, once, on stderr, and `wt doctor` counts
	// it as a problem.
	u, userErr := config.LoadUser()
	ctx := &Context{Repo: r, Config: c, User: u, UserError: userErr, Cwd: cwd, orca: &orcaCache{}}
	ctx.WarnTo(warn)
	return ctx, nil
}

// Scheme is how this repository spells its worktrees: the directory they sit
// under, the repository's name, its type suffix and the suffix its branches
// carry. Every conversion between a piece of work, its branch and its path is
// made through it.
func (c *Context) Scheme() naming.Scheme {
	return c.schemeOf(c.Repo, c.Config)
}

// schemeOf pairs a repository with the configuration read for it, the person
// running wt and the tools that make worktrees beside it, which is all a
// Scheme is. c may be nil.
func (c *Context) schemeOf(r *repo.Repo, cfg *config.Config) naming.Scheme {
	u := c.UserConfig()
	suffix, _ := cfg.BranchSuffixFor(u)
	names, _ := cfg.TypeNamesFor(u)
	return naming.Scheme{
		Parent:    r.Parent,
		Repo:      r.Name,
		Suffix:    suffix,
		DirSuffix: cfg.TypeSuffix,
		Vocab:     naming.Vocab{Types: cfg.Types, Names: names},
		T3Root:    t3Root(r.Name),
		OrcaRoots: c.orcaRoots(r.MainRoot),
	}
}

// Vocab is the types this repository works in and what its branches call
// them. Everything that reads a type out of an argument, a branch or a name
// goes through it, so one answer serves them all.
func (c *Context) Vocab() naming.Vocab {
	return c.Scheme().Vocab
}

// TypeNames is what the branches call each type, and where that was decided.
func (c *Context) TypeNames() (names map[string]string, origin string) {
	return c.Config.TypeNamesFor(c.UserConfig())
}

// BranchSuffix is what this repository's branches carry before the slash, and
// where that was decided.
func (c *Context) BranchSuffix() (suffix, origin string) {
	return c.Config.BranchSuffixFor(c.UserConfig())
}

// UserConfig is the person's own settings, defaulted for a Context assembled
// by hand, or for no Context at all — `wt find` scans other repositories with
// or without one.
func (c *Context) UserConfig() *config.User {
	if c == nil || c.User == nil {
		return config.DefaultUser()
	}
	return c.User
}

// Configured is what --json calls configured: a configuration file that
// parses. A repository on detected defaults, or on the values that did parse,
// is not.
func (c *Context) Configured() bool {
	return c.ConfigError == nil && !c.Config.Detected
}

// TrunkSource is how the configured trunk was found, as --json prints it.
func (c *Context) TrunkSource() *string {
	return jsonout.Strp(string(c.Config.TrunkSource))
}

// NoTrunk is why c has no trunk to work against — no MAIN_BRANCH, and none
// detected — or nil when it has one. A lenient Context gets this far.
func (c *Context) NoTrunk() error {
	switch {
	case c.Config.MainBranch != "":
		return nil
	case c.ConfigError != nil:
		return c.ConfigError
	}
	return repo.ErrNoTrunk
}

// HasProvisionScript reports whether the repo declares its own setup step.
func (c *Context) HasProvisionScript() bool {
	info, err := os.Stat(filepath.Join(c.Repo.Root, "bin", "worktree", "provision.sh"))
	return err == nil && !info.IsDir() && info.Mode()&0o111 != 0
}

// loadFor loads a repository's configuration, preferring the worktree the
// caller is standing in and falling back to the main checkout when that
// worktree carries none, and to the detected defaults when neither does. The
// trunk it detected comes back with it: reading it costs git processes, and
// everything that needs a fallback branch here needs the same answer. When
// no MAIN_BRANCH names trunk and detection finds none, the error is an
// undetectedError.
func loadFor(r *repo.Repo) (*config.Config, detectedTrunk, error) {
	trunk := detectedTrunk{}
	trunk.name, trunk.source, trunk.err = r.DetectTrunk()
	c, err := config.Load(r.Root, trunk.name)
	if errors.Is(err, config.ErrNoConfig) && r.Root != r.MainRoot {
		c, err = config.Load(r.MainRoot, trunk.name)
	}
	switch {
	case errors.Is(err, config.ErrNoConfig) && trunk.err != nil:
		err = undetectedError{trunk.err}
	case errors.Is(err, config.ErrNoConfig):
		c, err = detectedConfig(r, trunk.name)
	case err == nil && !c.MainBranchSet && trunk.err != nil:
		err = undetectedError{trunk.err}
	}
	trunk.applyTo(c)
	return c, trunk, err
}

// detectedTrunk is the trunk a repository's refs point to, and how; err is
// repo.ErrNoTrunk when they point to none.
type detectedTrunk struct {
	name   string
	source config.TrunkSource
	err    error
}

// applyTo records where c's trunk came from when no file named it.
func (d detectedTrunk) applyTo(c *config.Config) {
	if c != nil && !c.MainBranchSet {
		c.TrunkSource = d.source
	}
}

// OpenLenient builds a Context for read-only lookups, falling back to default
// configuration when the repository's own does not load — and saying so on w
// rather than swallowing it.
//
// This exists for `wt find`: a repository with a stale or invalid worktree.conf
// still has worktrees worth searching, and silently dropping to a repo-less
// search makes it return a match from somewhere else with no hint why. Returns
// nil when no repository opens; TryOpenLenient says why.
func OpenLenient(cwd string, w io.Writer) *Context {
	c, _ := TryOpenLenient(cwd, w)
	return c
}

// TryOpenLenient is OpenLenient keeping why no repository opened:
// git.ErrNotRepo outside one, and otherwise what git failed with.
func TryOpenLenient(cwd string, w io.Writer) (*Context, error) {
	r, err := repo.Discover(cwd)
	if err != nil {
		return nil, err
	}
	u, userErr := config.LoadUser()
	c, trunk, err := loadFor(r)
	if err != nil {
		// Keep whatever did parse: a single retired key should not hide the
		// repository's REQUIRED_BINS, branch prefix and the rest.
		if c == nil {
			c, _ = config.FromRaw(nil, trunk.name)
			trunk.applyTo(c)
		}
		fmt.Fprintf(w, "wt: using partial configuration for %s: %v\n", r.Name, err)
		return &Context{Repo: r, Config: c, ConfigError: err, User: u, UserError: userErr, Cwd: cwd, orca: &orcaCache{}}, nil
	}
	return &Context{Repo: r, Config: c, User: u, UserError: userErr, Cwd: cwd, orca: &orcaCache{}}, nil
}
