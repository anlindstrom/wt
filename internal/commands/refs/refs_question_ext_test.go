package refs_test

import (
	"bytes"
	"io"
	"path/filepath"
	"strings"
	"testing"

	"github.com/anlindstrom/wt/internal/commands/kit"
	"github.com/anlindstrom/wt/internal/commands/refs"
	"github.com/anlindstrom/wt/internal/commands/refs/refstest"
	"github.com/anlindstrom/wt/internal/commands/testkit"
	"github.com/anlindstrom/wt/internal/refpins"
)

// onPlan calls do before the first write that names a ref of the plan.
type onPlan struct {
	io.Writer
	do func()
}

func (w *onPlan) Write(p []byte) (int, error) {
	if w.do != nil && bytes.Contains(p, []byte("safe/")) {
		w.do()
		w.do = nil
	}
	return w.Writer.Write(p)
}

// Whatever changes the plan while its question is open, or origin's URL once
// the plan is read, refuses the whole run: nothing moves, not even the refs
// the change left alone.
func TestRefsCommandsGoOnlyByThePlanThatWasRead(t *testing.T) {
	t.Parallel()
	// run is the command over a repository ready for it; it calls change
	// while its question is open, or, with yes, as its plan is printed.
	type run func(change func(), yes bool, w io.Writer) error
	sweep := func(ctx *kit.Context, remote bool) run {
		return func(change func(), yes bool, w io.Writer) error {
			return refs.Sweep(ctx, refs.Options{NoFetch: true, Remote: remote, OpenPRs: testkit.NoPRs, Yes: yes,
				Confirm: func(refs.Plan) bool { change(); return true }}, w)
		}
	}
	restore := func(ctx *kit.Context, id string) run {
		return func(change func(), yes bool, w io.Writer) error {
			return refs.RestoreRefs(ctx, id, refs.RestoreRefsOptions{Yes: yes,
				Confirm: func(refs.RestoreRefsPlan) bool { change(); return true }}, w)
		}
	}
	purge := func(ctx *kit.Context, id string) run {
		return func(change func(), yes bool, w io.Writer) error {
			return refs.Purge(ctx, refs.PurgeOptions{RunIDs: []string{id}, Yes: yes,
				Confirm: func(refs.PurgePlan) bool { change(); return true }}, w)
		}
	}
	otherOrigin := func(t *testing.T, main, origin string) func() {
		other := filepath.Join(t.TempDir(), "other.git")
		testkit.GitIn(t, main, "clone", "-q", "--mirror", origin, other)
		return func() { testkit.GitIn(t, main, "remote", "set-url", "origin", other) }
	}

	for _, c := range []struct {
		name string
		yes  bool
		want string
		// prepare is the repository, the command and the change.
		prepare func(t *testing.T) (main string, cmd run, change func())
	}{
		{"sweep, a backup moves", false, "nothing was swept: read the plan again",
			func(t *testing.T) (string, run, func()) {
				ctx, main := testkit.BackupsRepo(t)
				return main, sweep(ctx, false), func() { testkit.AddWork(t, main, "safe/old", 1) }
			}},
		{"sweep --remote, origin's URL changes", false, "nothing was swept: read the plan again",
			func(t *testing.T) (string, run, func()) {
				ctx, main, origin := remoteBackup(t)
				return main, sweep(ctx, true), otherOrigin(t, main, origin)
			}},
		{"sweep --remote --yes, origin's URL changes", true, "nothing was swept: origin's URL changed",
			func(t *testing.T) (string, run, func()) {
				ctx, main, origin := remoteBackup(t)
				return main, sweep(ctx, true), otherOrigin(t, main, origin)
			}},
		{"restore, a name is taken", false, "nothing was restored: read the plan again",
			func(t *testing.T) (string, run, func()) {
				ctx, main := testkit.BackupsRepo(t)
				id := *refstest.SweepAll(t, ctx, refs.Options{}).RunID
				return main, restore(ctx, id), func() { testkit.GitIn(t, main, "branch", "safe/contained", "main") }
			}},
		{"restore of a remote ref, origin's URL changes", false, "nothing was restored: read the plan again",
			func(t *testing.T) (string, run, func()) {
				ctx, main, origin, id := refstest.RemoteBackups(t)
				return main, restore(ctx, id), otherOrigin(t, main, origin)
			}},
		{"restore --yes of a remote ref, origin's URL changes", true, "nothing was restored: origin's URL changed",
			func(t *testing.T) (string, run, func()) {
				ctx, main, origin, id := refstest.RemoteBackups(t)
				return main, restore(ctx, id), otherOrigin(t, main, origin)
			}},
		{"purge, a pin moves", false, "nothing was purged: read the plan again",
			func(t *testing.T) (string, run, func()) {
				ctx, main := testkit.BackupsRepo(t)
				id := *refstest.SweepAll(t, ctx, refs.Options{}).RunID
				return main, purge(ctx, id), func() {
					testkit.GitIn(t, main, "update-ref", refpins.SweptPrefix+id+"/heads/safe/contained", "main")
				}
			}},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			main, cmd, change := c.prepare(t)
			url := func() string { return testkit.GitOut(t, main, "remote", "get-url", "origin") }
			origins := []string{url()}
			onOrigins := func() string {
				var refs strings.Builder
				for _, origin := range origins {
					refs.WriteString(origin + "\n" + testkit.GitOut(t, origin, "for-each-ref") + "\n")
				}
				return refs.String()
			}
			var before, beforeOrigins string
			changed := func() {
				change()
				origins = append(origins, url())
				before, beforeOrigins = testkit.RepoState(t, main), onOrigins()
			}
			var out bytes.Buffer
			w := &onPlan{Writer: &out}
			if c.yes {
				w.do = changed
			}
			err := cmd(changed, c.yes, w)
			if before == "" {
				t.Fatalf("the change was never made: %v\n%s", err, out.String())
			}
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("err = %v, want %q\n%s", err, c.want, out.String())
			}
			if diff := testkit.StateDiff(before, testkit.RepoState(t, main)); diff != "" {
				t.Errorf("the refused run changed the repository:\n%s", diff)
			}
			if after := onOrigins(); after != beforeOrigins {
				t.Errorf("the refused run changed an origin:\nbefore %s\nafter  %s", beforeOrigins, after)
			}
		})
	}
}

// remoteBackup is a repository whose origin has one contained backup branch
// that a wt refs sweep --remote takes, beside one here.
func remoteBackup(t *testing.T) (ctx *kit.Context, main, origin string) {
	t.Helper()
	ctx, main, origin = testkit.SweepRepo(t)
	testkit.GitIn(t, main, "branch", "safe/local", "main")
	testkit.GitIn(t, main, "commit", "-q", "--allow-empty", "-m", "second")
	testkit.GitIn(t, main, "push", "-q", "origin", "main", "main:refs/heads/safe/landed")
	testkit.GitIn(t, main, "fetch", "-q", "origin")
	return ctx, main, origin
}
