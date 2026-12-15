package kit

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/anlindstrom/wt/internal/repo"
)

// orcaReadDeadline bounds the sqlite3 read of Orca's state.
const orcaReadDeadline = 5 * time.Second

// orcaState is the part of Orca's state wt reads: its settings and the
// repositories it works in.
type orcaState struct {
	Settings orcaSettings
	Repos    []orcaRepo
}

type orcaSettings struct {
	WorkspaceDir   string `json:"workspaceDir"`
	NestWorkspaces *bool  `json:"nestWorkspaces"`
	// The directories Orca put worktrees in before the current one, which it
	// still recognises.
	WorkspaceDirHistory []orcaLayout `json:"workspaceDirHistory"`
}

type orcaLayout struct {
	Path           string `json:"path"`
	NestWorkspaces bool   `json:"nestWorkspaces"`
}

type orcaRepo struct {
	Path             string `json:"path"`
	WorktreeBasePath string `json:"worktreeBasePath"`
	// ConnectionID names the SSH host of a remote repository.
	ConnectionID string            `json:"connectionId"`
	HookSettings *orcaHookSettings `json:"hookSettings"`
}

type orcaHookSettings struct {
	SetupRunPolicy      string `json:"setupRunPolicy"`
	CommandSourcePolicy string `json:"commandSourcePolicy"`
	Scripts             struct {
		Setup string `json:"setup"`
	} `json:"scripts"`
}

// OrcaDataDir is Orca's data directory, which Electron names after the app:
// ~/Library/Application Support/orca on macOS, ~/.config/orca on Linux; ""
// where none is known. A variable so a test binary's TestMain can put "Orca
// has never run here" in front of all its tests (testkit.Orca sets one up).
var OrcaDataDir = func() string {
	dir, err := os.UserConfigDir()
	if err != nil || dir == "" {
		return ""
	}
	return filepath.Join(dir, "orca")
}

// orcaWorkspaces is Orca's default workspace directory, below the home
// directory.
const orcaWorkspaces = "orca/workspaces"

// OrcaInstalled reports whether Orca has run on this machine.
func OrcaInstalled() bool {
	dir := OrcaDataDir()
	if dir == "" {
		return false
	}
	_, err := os.Stat(dir)
	return err == nil
}

// orcaStateFile is the active profile's state database.
func orcaStateFile(dataDir string) string {
	profile := "local-default"
	raw, err := os.ReadFile(filepath.Join(dataDir, "orca-profile-index.json")) //nolint:gosec // Orca's own data directory, named as Orca names it
	if err == nil {
		var index struct {
			ActiveProfileID string `json:"activeProfileId"`
		}
		if json.Unmarshal(raw, &index) == nil && index.ActiveProfileID != "" && filepath.Base(index.ActiveProfileID) == index.ActiveProfileID {
			profile = index.ActiveProfileID
		}
	}
	return filepath.Join(dataDir, "profiles", profile, "profile-state.db")
}

// orcaRead is one read of Orca's state. installed is false where Orca has
// never run here; err is why a state database Orca has could not be read;
// stale is a read that may miss Orca's latest writes.
type orcaRead struct {
	installed bool
	state     orcaState
	stale     bool
	err       error
}

// orcaState is Orca's state as this context sees it, read once: every
// Scheme asks, and one read serves every repository. A Context assembled by
// hand reads it each time.
func (c *Context) orcaState() orcaRead {
	if c == nil || c.orca == nil {
		return readOrcaState()
	}
	c.orca.once.Do(func() { c.orca.read = readOrcaState() })
	return c.orca.read
}

// orcaCache holds a Context's one read of Orca's state. Open and
// TryOpenLenient set it; a Context built by hand has none and reads each time.
type orcaCache struct {
	once sync.Once
	read orcaRead
}

// OrcaUnread is why Orca's settings could not be read, saying what wt goes
// by instead; nil where they were read, or Orca has none.
func (c *Context) OrcaUnread() error {
	if err := c.orcaState().err; err != nil {
		return fmt.Errorf("cannot read Orca's settings (%w); its worktrees are recognised in ~/%s only", err, orcaWorkspaces)
	}
	return nil
}

// OrcaStaleRead says a read of Orca's settings may be behind.
const OrcaStaleRead = "read without Orca's write-ahead log, so its most recent changes may not be seen"

// WarnOrcaRead says once, on the warning writer, that Orca's settings could
// not be read, or were read without its latest changes: a command about to
// act on worktrees may then take one of Orca's for its own.
func (c *Context) WarnOrcaRead() {
	switch read := c.orcaState(); {
	case read.err != nil:
		c.Warnf(WarnOrca, "%v", c.OrcaUnread())
	case read.stale:
		c.Warnf(WarnOrca, "Orca's settings were %s", OrcaStaleRead)
	}
}

func readOrcaState() orcaRead {
	if !OrcaInstalled() {
		return orcaRead{}
	}
	file := orcaStateFile(OrcaDataDir())
	if _, err := os.Stat(file); err != nil {
		return orcaRead{installed: true}
	}
	state, stale, err := queryOrcaState(file)
	return orcaRead{installed: true, state: state, stale: stale, err: err}
}

// queryOrcaState asks sqlite3 for the settings and repos documents. With no
// write-ahead log beside the database, the database holds everything, and
// it is opened immutable: no lock, and no file written. With one, Orca is
// writing, and it is opened read-only to see the log; sqlite3 then adds the
// shared-memory file beside it if that is missing. Where the read-only open
// fails, the immutable open reads without the log, and stale says so.
func queryOrcaState(file string) (state orcaState, stale bool, err error) {
	sqlite, err := exec.LookPath("sqlite3")
	if err != nil {
		return orcaState{}, false, errors.New("no sqlite3 on the PATH to read it with")
	}
	const immutable = "mode=ro&immutable=1"
	var out []byte
	if _, werr := os.Stat(file + "-wal"); werr != nil {
		out, err = querySqlite(sqlite, file, immutable)
	} else if out, err = querySqlite(sqlite, file, "mode=ro"); err != nil {
		stale = true
		out, err = querySqlite(sqlite, file, immutable)
	}
	if err != nil {
		return orcaState{}, false, fmt.Errorf("sqlite3 could not read %s: %w", file, err)
	}
	var rows []struct{ Domain, Payload string }
	if len(bytes.TrimSpace(out)) > 0 {
		if err := json.Unmarshal(out, &rows); err != nil {
			return orcaState{}, false, fmt.Errorf("unreadable answer from sqlite3: %w", err)
		}
	}
	for _, row := range rows {
		var target any = &state.Settings
		if row.Domain == "repos" {
			target = &state.Repos
		}
		if err := json.Unmarshal([]byte(row.Payload), target); err != nil {
			return orcaState{}, false, fmt.Errorf("the %s Orca stores do not parse: %w", row.Domain, err)
		}
	}
	return state, stale, nil
}

func querySqlite(sqlite, file, query string) ([]byte, error) {
	uri := (&url.URL{Scheme: "file", Path: file, RawQuery: query}).String()
	ctx, cancel := context.WithTimeout(context.Background(), orcaReadDeadline)
	defer cancel()
	out, err := exec.CommandContext(ctx, sqlite, "-readonly", "-json", uri, //nolint:gosec // the system's sqlite3 on Orca's own database
		"select domain, payload from profile_state_documents where domain in ('settings', 'repos')").Output()
	var exit *exec.ExitError
	if errors.As(err, &exit) && len(bytes.TrimSpace(exit.Stderr)) > 0 {
		err = fmt.Errorf("%w: %s", err, bytes.TrimSpace(exit.Stderr))
	}
	return out, err
}

// repo is Orca's entry for the local repository whose main checkout is
// mainRoot.
func (s orcaState) repo(mainRoot string) (orcaRepo, bool) {
	for _, r := range s.Repos {
		if r.ConnectionID == "" && r.Path != "" && repo.SamePath(r.Path, mainRoot) {
			return r, true
		}
	}
	return orcaRepo{}, false
}

// orcaRoots are the directories Orca puts the worktrees of the repository
// at mainRoot in, none where Orca has never run here, worked out as Orca
// works them out: the repository's own worktreeBasePath, then the workspace
// directory and the ones before it, each relative to the repository when not
// absolute, with a folder named after the repository in each while
// workspaces are nested. Settings that cannot be read are Orca's defaults:
// ~/orca/workspaces, nested.
func (c *Context) orcaRoots(mainRoot string) []string {
	read := c.orcaState()
	if mainRoot == "" || !read.installed {
		return nil
	}
	settings := read.state.Settings
	nest := settings.NestWorkspaces == nil || *settings.NestWorkspaces
	workspaceDir := settings.WorkspaceDir
	if workspaceDir == "" {
		var machine Machine
		if c != nil {
			machine = c.Machine
		}
		home, err := machine.HomeDir()
		if err != nil || home == "" {
			return nil
		}
		workspaceDir = filepath.Join(home, orcaWorkspaces)
	}
	var layouts []orcaLayout
	if r, ok := read.state.repo(mainRoot); ok && strings.TrimSpace(r.WorktreeBasePath) != "" {
		layouts = append(layouts, orcaLayout{Path: strings.TrimSpace(r.WorktreeBasePath), NestWorkspaces: nest})
	}
	layouts = append(layouts, orcaLayout{Path: workspaceDir, NestWorkspaces: nest})
	layouts = append(layouts, settings.WorkspaceDirHistory...)

	name := strings.TrimSuffix(filepath.Base(mainRoot), ".git")
	var roots []string
	for _, l := range layouts {
		root := l.Path
		if !filepath.IsAbs(root) {
			root = filepath.Join(mainRoot, root)
		}
		if l.NestWorkspaces {
			root = filepath.Join(root, name)
		}
		if resolved, err := filepath.EvalSymlinks(root); err == nil {
			root = resolved
		}
		if root = filepath.Clean(root); !slices.Contains(roots, root) {
			roots = append(roots, root)
		}
	}
	return roots
}

// OrcaSetup is whether Orca runs `wt setup` in each new worktree of this
// repository, through the local setup hook docs/worktree-conventions.md
// gives. Gap is why it is not known to, "" when it does; InOrca is false
// where Orca does not work in this repository, Err why its settings could
// not be read, and Stale a read that may miss its latest changes.
type OrcaSetup struct {
	Gap    string
	InOrca bool
	Stale  bool
	Err    error
}

// OrcaSetup reads whether Orca provisions this repository's new worktrees
// through wt.
func (c *Context) OrcaSetup() OrcaSetup {
	read := c.orcaState()
	if err := c.OrcaUnread(); err != nil {
		return OrcaSetup{Err: err}
	}
	r, ok := read.state.repo(c.Repo.MainRoot)
	if !ok {
		return OrcaSetup{Stale: read.stale}
	}
	var hook orcaHookSettings
	if r.HookSettings != nil {
		hook = *r.HookSettings
	}
	setup := OrcaSetup{InOrca: true, Stale: read.stale}
	switch {
	case !runsWtSetup(hook.Scripts.Setup):
		setup.Gap = "its local setup hook does not run `wt setup`"
	case hook.CommandSourcePolicy != "" && hook.CommandSourcePolicy != "local-only" && hook.CommandSourcePolicy != "run-both":
		setup.Gap = "it runs orca.yaml's setup script, not the local hook"
	case hook.SetupRunPolicy == "ask":
		setup.Gap = "it asks before running setup"
	case hook.SetupRunPolicy == "skip-by-default":
		setup.Gap = "it skips setup unless asked"
	}
	return setup
}

// runsWtSetup reports whether a line of script is `wt setup`, with or
// without arguments.
func runsWtSetup(script string) bool {
	for line := range strings.SplitSeq(script, "\n") {
		if words := strings.Fields(line); len(words) >= 2 && words[0] == "wt" && words[1] == "setup" {
			return true
		}
	}
	return false
}
