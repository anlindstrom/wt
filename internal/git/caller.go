package git

import (
	"os"
	"strings"
)

// caller is what LeaveCallersRepository took out of the environment.
var caller struct {
	vars []string // as NAME=value
	dir  string
}

// LeaveCallersRepository takes the variables that name a repository out of
// wt's environment, and so out of that of every command it runs. git sets them
// for the aliases, hooks and rebase --exec commands it runs, and with them each
// question about another worktree would be answered for the caller's.
// Configuration given that way (GIT_CONFIG_*) stays, and so does
// GIT_QUARANTINE_PATH, with which git refuses to move a ref while a push is
// being received. Call it once, before anything asks git.
func LeaveCallersRepository() {
	for _, name := range repositoryVars {
		if v, set := os.LookupEnv(name); set {
			caller.vars = append(caller.vars, name+"="+v)
			_ = os.Unsetenv(name)
		}
	}
	if len(caller.vars) == 0 {
		return
	}
	cwd, err := os.Getwd()
	if err != nil || !inNoRepository(cwd) {
		return
	}
	// Only a bare one: started from a git dir that has a checkout, a command
	// would take itself to stand in the main checkout.
	bare, err := Exec(Opts{Dir: cwd, Env: caller.vars}, "rev-parse", "--is-bare-repository")
	if err != nil || strings.TrimSpace(string(bare)) != "true" {
		return
	}
	if dir, err := Exec(Opts{Dir: cwd, Env: caller.vars}, "rev-parse", "--absolute-git-dir"); err == nil {
		caller.dir = strings.TrimSuffix(string(dir), "\n")
	}
}

// StartDir is the directory a command starts from: the current one, or the bare
// repository the caller named where the current one is in none.
func StartDir() (string, error) {
	if caller.dir != "" {
		return caller.dir, nil
	}
	return os.Getwd()
}

// CallerSet says whether wt was started with the variable name.
func CallerSet(name string) bool {
	for _, kv := range caller.vars {
		if strings.HasPrefix(kv, name+"=") {
			return true
		}
	}
	return false
}
