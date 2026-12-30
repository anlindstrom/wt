package kit

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// t3Settings is the part of T3 Code's settings wt reads.
type t3Settings struct {
	WorktreesDirectory    string `json:"worktreesDirectory"`
	DefaultProjectScripts []struct {
		Command             string `json:"command"`
		RunOnWorktreeCreate bool   `json:"runOnWorktreeCreate"`
	} `json:"defaultProjectScripts"`
	// The scripts of single projects, by T3's project id: the current setting
	// and the one before it. Folded is false while projects may still hold
	// scripts in T3's database.
	ProjectSettingsOverrides map[string]map[string]json.RawMessage `json:"projectSettingsOverrides"`
	ProjectScriptOverrides   map[string]json.RawMessage            `json:"projectScriptOverrides"`
	ProjectSettingsFolded    bool                                  `json:"projectSettingsFolded"`
}

// t3DataDir is T3 Code's data directory: $T3CODE_HOME or ~/.t3. Empty when
// no home directory is known.
func t3DataDir() string {
	if base := os.Getenv("T3CODE_HOME"); strings.TrimSpace(base) != "" {
		return base
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	return filepath.Join(home, ".t3")
}

// readT3Settings reads <data>/userdata/settings.json; a file that is not
// there or does not parse is T3's defaults.
func readT3Settings() t3Settings {
	raw, err := os.ReadFile(filepath.Join(t3DataDir(), "userdata", "settings.json")) //nolint:gosec // T3's own data directory, named as T3 names it
	if err != nil {
		return t3Settings{}
	}
	var settings t3Settings
	if json.Unmarshal(raw, &settings) != nil {
		return t3Settings{}
	}
	return settings
}

// T3Installed reports whether T3 Code has run on this machine.
func T3Installed() bool {
	dir := t3DataDir()
	if dir == "" {
		return false
	}
	_, err := os.Stat(filepath.Join(dir, "userdata"))
	return err == nil
}

// t3NeverHere reports that T3 Code has not run on this machine, which is more
// than not finding that it has: a data directory that cannot be looked in, or
// is not known, is no answer.
func t3NeverHere() bool {
	dir := t3DataDir()
	if dir == "" {
		return false
	}
	_, err := os.Stat(filepath.Join(dir, "userdata"))
	return errors.Is(err, fs.ErrNotExist)
}

// T3RunsSetup reports whether T3 Code is known to provision its new worktrees
// through wt: the script it runs on worktree creation, the first one marked
// so, is the one docs/worktree-conventions.md gives, and no project has scripts of its own. Which project an
// override is for only T3's database says, so one anywhere is a no, and a
// worktree may then be provisioned twice but never not at all.
func T3RunsSetup() bool {
	settings := readT3Settings()
	if !settings.ProjectSettingsFolded || len(settings.ProjectScriptOverrides) > 0 {
		return false
	}
	for _, project := range settings.ProjectSettingsOverrides {
		if _, ok := project["defaultProjectScripts"]; ok {
			return false
		}
	}
	for _, script := range settings.DefaultProjectScripts {
		if script.RunOnWorktreeCreate {
			command := strings.Join(strings.Fields(script.Command), " ")
			return command == "wt setup --source t3" || command == "wt setup"
		}
	}
	return false
}

// t3WorktreesDir is the directory T3 Code creates worktrees under, read the
// way T3 reads it: worktreesDirectory in its settings, with a leading ~ for
// the home directory, moves the worktrees out of <data>/worktrees. T3 keeps no
// setting per project, so one directory holds every repository's, each in a
// folder named after its main checkout. Empty when no home directory is
// known, or the setting is not an absolute path, which T3 refuses too.
func t3WorktreesDir() string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	dir := filepath.Join(t3DataDir(), "worktrees")
	setting := strings.TrimSpace(readT3Settings().WorktreesDirectory)
	switch {
	case setting == "":
		return dir
	case setting == "~":
		setting = home
	case strings.HasPrefix(setting, "~/"):
		setting = filepath.Join(home, setting[2:])
	}
	if !filepath.IsAbs(setting) {
		return ""
	}
	setting = filepath.Clean(setting)
	if filepath.Dir(setting) == setting {
		return ""
	}
	return setting
}

// t3Root is where T3 Code puts the worktrees of the repository whose main
// checkout is named repoName, or empty where that is not known. Symlinks in
// it are resolved, because git lists a worktree by its real path.
func t3Root(repoName string) string {
	dir := t3WorktreesDir()
	if dir == "" || repoName == "" {
		return ""
	}
	if resolved, err := filepath.EvalSymlinks(dir); err == nil {
		dir = resolved
	}
	return filepath.Join(dir, repoName)
}
