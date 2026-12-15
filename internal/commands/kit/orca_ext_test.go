package kit_test

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/anlindstrom/wt/internal/commands/kit"
	"github.com/anlindstrom/wt/internal/commands/testkit"
)

// Orca keeps worktrees in ~/orca/workspaces/<repo> until its settings say
// otherwise: a repository's own worktreeBasePath first, relative to the
// repository, then the workspace directory and the ones before it, with or
// without a folder per repository.
func TestOrcaRootsFollowOrcasSettings(t *testing.T) {
	cases := map[string]struct {
		settings, repos string
		want            func(home, main string) []string
	}{
		"defaults": {"", "", func(home, main string) []string {
			return []string{filepath.Join(home, "orca", "workspaces", filepath.Base(main))}
		}},
		"settings and the repository's own folder": {
			`{"workspaceDir":"/trees","nestWorkspaces":false,"workspaceDirHistory":[{"path":"/old","nestWorkspaces":true}]}`,
			`[{"path":%q,"worktreeBasePath":"../orca-trees"},{"path":%[1]q,"worktreeBasePath":"/remote","connectionId":"ssh-1"}]`,
			func(_, main string) []string {
				return []string{filepath.Join(filepath.Dir(main), "orca-trees"), "/trees", filepath.Join("/old", filepath.Base(main))}
			}},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			main := testkit.CommittedRepo(t, testkit.MinimalConf)
			repos := c.repos
			if repos != "" {
				repos = fmt.Sprintf(repos, main)
			}
			home := testkit.Orca(t, c.settings, repos)
			ctx, err := kit.Open(main, io.Discard)
			if err != nil {
				t.Fatal(err)
			}
			if got, want := ctx.Scheme().OrcaRoots, c.want(home, main); !slices.Equal(got, want) {
				t.Errorf("OrcaRoots = %q, want %q", got, want)
			}
		})
	}
}

// Orca's state that cannot be read leaves wt on Orca's defaults, and says
// why: a database without Orca's table, one that is not a database, and a
// sqlite3 that cannot open it.
func TestOrcaStateThatCannotBeReadFallsBackToItsDefaults(t *testing.T) {
	cases := map[string]func(t *testing.T, db string){
		"no table": func(t *testing.T, db string) { testkit.OrcaSQL(t, db, "create table other (x);") },
		"not a database": func(t *testing.T, db string) {
			if err := os.WriteFile(db, []byte("not a database at all, only some text"), 0o600); err != nil {
				t.Fatal(err)
			}
		},
		"sqlite3 fails": func(t *testing.T, db string) {
			testkit.OrcaSQL(t, db, "create table profile_state_documents (domain text, payload text);")
			testkit.OrcaSqliteFails(t, false)
		},
	}
	for name, spoil := range cases {
		t.Run(name, func(t *testing.T) {
			main := testkit.CommittedRepo(t, testkit.MinimalConf)
			home, db := testkit.OrcaHome(t)
			spoil(t, db)
			ctx, err := kit.Open(main, io.Discard)
			if err != nil {
				t.Fatal(err)
			}
			want := []string{filepath.Join(home, "orca", "workspaces", filepath.Base(main))}
			if got := ctx.Scheme().OrcaRoots; !slices.Equal(got, want) {
				t.Errorf("OrcaRoots = %q, want %q", got, want)
			}
			if err := ctx.OrcaUnread(); err == nil || !strings.Contains(err.Error(), "~/orca/workspaces") {
				t.Errorf("OrcaUnread = %v, want why and the default it goes by", err)
			}
		})
	}
}

// Where Orca is writing and sqlite3 cannot open its database read-only, wt
// reads it immutable.
func TestOrcaStateIsReadImmutableWhenAReadOnlyOpenFails(t *testing.T) {
	main := testkit.CommittedRepo(t, testkit.MinimalConf)
	testkit.Orca(t, `{"workspaceDir":"/trees","nestWorkspaces":false}`, fmt.Sprintf(`[{"path":%q}]`, main))
	testkit.OrcaRunning(t)
	testkit.OrcaSqliteFails(t, true)
	ctx, err := kit.Open(main, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if got := ctx.Scheme().OrcaRoots; !slices.Equal(got, []string{"/trees"}) {
		t.Errorf("OrcaRoots = %q, want Orca's settings read", got)
	}
	if err := ctx.OrcaUnread(); err != nil {
		t.Errorf("OrcaUnread = %v, want the settings read", err)
	}
}

// Where Orca has never run, nothing is Orca's.
func TestNoOrcaRootsWhereOrcaHasNeverRun(t *testing.T) {
	t.Parallel()
	ctx, err := kit.Open(testkit.CommittedRepo(t, testkit.MinimalConf), io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if roots := ctx.Scheme().OrcaRoots; len(roots) != 0 {
		t.Errorf("OrcaRoots = %q, want none", roots)
	}
}

// With no write-ahead log beside it, Orca's database holds all of its state:
// wt reads it whole, says nothing, and leaves no file beside it.
func TestOrcaStateIsReadWithoutWritingBesideIt(t *testing.T) {
	main := testkit.CommittedRepo(t, testkit.MinimalConf)
	testkit.Orca(t, `{"workspaceDir":"/trees","nestWorkspaces":false}`, "[]")
	db := filepath.Join(kit.OrcaDataDir(), "profiles", "local-default", "profile-state.db")
	testkit.OrcaSQL(t, db, "pragma journal_mode=wal;")
	for _, f := range []string{db + "-wal", db + "-shm"} {
		if err := os.Remove(f); err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
	}
	ctx, err := kit.Open(main, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	var warned strings.Builder
	ctx.WarnTo(&warned)
	if got := ctx.Scheme().OrcaRoots; !slices.Equal(got, []string{"/trees"}) {
		t.Errorf("OrcaRoots = %q, want Orca's settings read", got)
	}
	if ctx.WarnOrcaRead(); warned.Len() > 0 {
		t.Errorf("warned %q, want a whole read", warned.String())
	}
	for _, f := range []string{db + "-wal", db + "-shm"} {
		if testkit.Exists(f) {
			t.Errorf("%s was made", filepath.Base(f))
		}
	}
}
