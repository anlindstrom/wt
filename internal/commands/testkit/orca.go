package testkit

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/anlindstrom/wt/internal/commands/kit"
	"github.com/anlindstrom/wt/internal/gittest"
)

// Orca gives the test a home of its own in which Orca has run, and returns
// it with symlinks resolved. Unless settings and repos are both "", Orca's
// state database holds them as its settings and repos documents, which
// needs sqlite3: the test is skipped without it. Not parallel: it sets
// HOME and kit.OrcaDataDir.
func Orca(t *testing.T, settings, repos string) (home string) {
	t.Helper()
	home, db := OrcaHome(t)
	if settings == "" && repos == "" {
		return home
	}
	quote := func(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }
	OrcaSQL(t, db, "create table profile_state_documents (domain text primary key not null, payload text not null);"+
		"insert into profile_state_documents values ('settings', "+quote(settings)+"), ('repos', "+quote(repos)+");")
	return home
}

// OrcaHome gives the test a home of its own and an Orca data directory in
// it, with no state database yet: db is where Orca keeps it. Not parallel.
func OrcaHome(t *testing.T) (home, db string) {
	t.Helper()
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	data := filepath.Join(home, "orca-data")
	profile := filepath.Join(data, "profiles", "local-default")
	if err := os.MkdirAll(profile, 0o755); err != nil {
		t.Fatal(err)
	}
	was := kit.OrcaDataDir
	kit.OrcaDataDir = func() string { return data }
	t.Cleanup(func() { kit.OrcaDataDir = was })
	return home, filepath.Join(profile, "profile-state.db")
}

// OrcaSQL runs sql on the database at db with sqlite3, skipping the test
// without it.
func OrcaSQL(t *testing.T, db, sql string) {
	t.Helper()
	sqlite, err := exec.LookPath("sqlite3")
	if err != nil {
		t.Skip("no sqlite3 to write Orca's state with")
	}
	if out, err := exec.Command(sqlite, db, sql).CombinedOutput(); err != nil { //nolint:gosec // a test's own database
		t.Fatalf("sqlite3: %v\n%s", err, out)
	}
}

// OrcaSqliteFails puts a sqlite3 first on the PATH that fails as sqlite3
// fails to open a database, and the real one behind it. With immutableWorks
// it fails only the read-only open of a database, the way a write-ahead
// log whose shared-memory file cannot be made fails it, and hands an
// immutable open to the real sqlite3. Not parallel: it sets PATH.
func OrcaSqliteFails(t *testing.T, immutableWorks bool) {
	t.Helper()
	sqlite, err := exec.LookPath("sqlite3")
	if err != nil {
		t.Skip("no sqlite3 to read Orca's state with")
	}
	dir := t.TempDir()
	script := "#!/bin/sh\n"
	if immutableWorks {
		script += `case "$3" in *immutable=1*) exec '` + sqlite + `' "$@" ;; esac` + "\n"
	}
	script += "echo 'Error: unable to open database file' >&2; exit 1\n"
	gittest.WriteExecutable(t, filepath.Join(dir, "sqlite3"), script)
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

// OrcaRunning leaves an empty write-ahead log beside Orca's state database,
// as Orca does while it runs. Not parallel: it reads kit.OrcaDataDir.
func OrcaRunning(t *testing.T) {
	t.Helper()
	wal := filepath.Join(kit.OrcaDataDir(), "profiles", "local-default", "profile-state.db-wal")
	if err := os.WriteFile(wal, nil, 0o600); err != nil {
		t.Fatal(err)
	}
}

// NoOrca is "Orca has never run here", for a test binary's TestMain.
func NoOrca() string { return "" }
