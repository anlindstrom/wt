package wtsync

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// yoursSection is the "## yours" block of a rendered plan, up to the next
// heading, so a test can assert what is in it without matching the rest of
// the file.
func yoursSection(t *testing.T, plan string) string {
	t.Helper()
	i := strings.Index(plan, "## yours")
	if i < 0 {
		t.Fatalf("plan has no yours section:\n%s", plan)
	}
	rest := plan[i:]
	if j := strings.Index(rest[1:], "\n## "); j >= 0 {
		rest = rest[:j+1]
	}
	return rest
}

func planConfig(t *testing.T) *Config {
	t.Helper()
	cfg, err := Parse([]byte(`conflicts:
  - paths: [v.txt]
    strategy: owned-line
    line: '^\d'
    rule: max-plus-patch
  - paths: ["etc/*.json"]
    strategy: openapi
defer:
  - run: ./gradlew generateOpenApi
    paths: ["etc/*.json"]
    commit: "chore(api): regenerate"
`))
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

func TestRenderPlanHasEverySection(t *testing.T) {
	t.Parallel()
	dir := repoWith(t, map[string]string{"v.txt": "1.0.0\n", "a.txt": "a\n"}, nil, nil)
	base := gitIn(t, dir, "rev-parse", "HEAD")
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("trunk\nextra\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitIn(t, dir, "commit", "-qam", "feat(pins): trunk moves a.txt")

	out, err := RenderPlan(PlanInput{
		MainRoot: dir, Work: "login-crash", Branch: "feat_wt/login-crash", TrunkRef: "origin/main",
		Base: base, Trunk: "main",
		Landing: Landing{Commits: 90, Scopes: []ScopeCount{{"pins", 6}, {"auth", 4}}},
		Config:  planConfig(t),
		Handover: Handover{
			Index: 2, Total: 12, Subject: "record every sync run",
			Conflicts: []Conflict{
				{Path: "v.txt", Base: []byte("1.0.0\n"), Trunk: []byte("2.0.0\n"), Branch: []byte("1.1.0\n")},
				{Path: "a.txt", Base: []byte("a\n"), Trunk: []byte("trunk\nextra\n"), Branch: []byte("branch\n")},
			},
			Files: []FileOutcome{
				{Path: "v.txt", Strategy: "owned-line", Resolved: true},
				{Path: "a.txt", Note: "unclaimed"},
			},
			Staged: map[string]string{"v.txt": "deadbeef"},
			Left:   []string{"a.txt"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"# rebase login-crash onto origin/main",
		"90 landed. scopes: pins ×6, auth ×4",
		"stopped at stop 2/12",
		"## already resolved — do not re-open",
		"owned-line",
		"## yours — 1 file",
		"trunk: feat(pins): trunk moves a.txt",
		"## never hand-merge here",
		"etc/*.json",
		"openapi",
		"the deferred `./gradlew generateOpenApi` owns it",
		"## deferred, runs when the rebase completes",
		"wt sync resume login-crash",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("plan is missing %q:\n%s", want, out)
		}
	}
}

// The header's count has to be one thing: "24 landed" was the first-parent
// count while the table said 145 behind, and a reader had no way to tell
// the two apart. It now names both when they differ, and says "merges" when
// every landing was one.
func TestRenderPlanHeaderCountsLandingsAndCommits(t *testing.T) {
	t.Parallel()
	dir := repoWith(t, map[string]string{"a.txt": "a\n"}, nil, nil)
	base := gitIn(t, dir, "rev-parse", "HEAD")
	render := func(l Landing) string {
		t.Helper()
		out, err := RenderPlan(PlanInput{
			MainRoot: dir, Work: "w", Branch: "feat_wt/w", TrunkRef: "origin/main", Base: base, Trunk: "main",
			Landing:  l,
			Handover: Handover{Index: 1, Total: 1, Files: []FileOutcome{{Path: "a.txt", Note: "unclaimed"}}, Left: []string{"a.txt"}},
		})
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	for _, tc := range []struct {
		l    Landing
		want string
	}{
		{Landing{Commits: 24, Merges: 24, All: 145}, "24 merges landed (145 commits). scopes: none named\n"},
		{Landing{Commits: 24, Merges: 20, All: 145}, "24 landed (145 commits). scopes: none named\n"},
		{Landing{Commits: 3, All: 3}, "3 landed. scopes: none named\n"},
		{Landing{Commits: 90}, "90 landed. scopes: none named\n"},
	} {
		if out := render(tc.l); !strings.Contains(out, "\n"+tc.want) {
			t.Errorf("Landing %+v: want %q in:\n%s", tc.l, tc.want, out)
		}
	}
}

// In a rebase HEAD is trunk and the other side is the branch's commit, the
// opposite of what a merge trains people to expect. The brief says so where
// the person's files are listed, before they open one.
func TestRenderPlanSaysWhichSideOfTheMarkersIsTrunk(t *testing.T) {
	t.Parallel()
	dir := repoWith(t, map[string]string{"a.txt": "a\n"}, nil, nil)
	base := gitIn(t, dir, "rev-parse", "HEAD")
	out, err := RenderPlan(PlanInput{
		MainRoot: dir, Work: "w", Branch: "feat_wt/w", TrunkRef: "origin/main", Base: base, Trunk: "main",
		Handover: Handover{
			Index: 7, Total: 23, Subject: "feat: rotating api keys",
			Files: []FileOutcome{{Path: "a.txt", Note: "unclaimed"}},
			Left:  []string{"a.txt"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	yours := yoursSection(t, out)
	want := "<<<<<<< HEAD is trunk, >>>>>>> <sha> (feat: rotating api keys) is the branch's commit being replayed"
	if !strings.Contains(yours, want) {
		t.Fatalf("the yours section does not say which side is which; want %q in:\n%s", want, out)
	}
}

// A path that both a conflict rule and a deferred step own was listed
// twice under "never hand-merge here", which read as a bug in the plan
// writer. Each path is one row, naming everything that owns it in order.
func TestRenderPlanListsEachNeverHandMergePathOnce(t *testing.T) {
	t.Parallel()
	dir := repoWith(t, map[string]string{"a.txt": "a\n"}, nil, nil)
	base := gitIn(t, dir, "rev-parse", "HEAD")
	cfg, err := Parse([]byte(`conflicts:
  - paths: [pnpm-lock.yaml]
    strategy: take-trunk
  - paths: ["apps/*/package.json"]
    strategy: owned-line
    line: '"version":'
    rule: max-plus-patch
defer:
  - run: pnpm install
    paths: [pnpm-lock.yaml, "**/package.json"]
`))
	if err != nil {
		t.Fatal(err)
	}
	out, err := RenderPlan(PlanInput{
		MainRoot: dir, Work: "w", Branch: "feat_wt/w", TrunkRef: "origin/main", Base: base, Trunk: "main",
		Config:   cfg,
		Handover: Handover{Index: 1, Total: 1, Files: []FileOutcome{{Path: "a.txt", Note: "unclaimed"}}, Left: []string{"a.txt"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	forbidden := out[strings.Index(out, "## never hand-merge here"):]
	if i := strings.Index(forbidden, "\n## "); i >= 0 {
		forbidden = forbidden[:i]
	}
	if n := strings.Count(forbidden, "pnpm-lock.yaml"); n != 1 {
		t.Fatalf("pnpm-lock.yaml is listed %d times:\n%s", n, forbidden)
	}
	if !strings.Contains(forbidden, "take-trunk, then the deferred `pnpm install` owns it") {
		t.Fatalf("the one row does not name both owners in order:\n%s", forbidden)
	}
	// Different globs are different rows, even when they overlap.
	if !strings.Contains(forbidden, "apps/*/package.json") || !strings.Contains(forbidden, "**/package.json") {
		t.Fatalf("a glob of its own was dropped:\n%s", forbidden)
	}
}

// A file the strategies own but refused is a person's after all. It must not
// appear under "never hand-merge here", where its own declaration would
// otherwise put it — the plan would then say both "resolve this" and "never
// resolve this".
func TestRenderPlanDoesNotForbidWhatItAsksFor(t *testing.T) {
	t.Parallel()
	dir := repoWith(t, map[string]string{"v.txt": "1.0.0\n"}, nil, nil)
	base := gitIn(t, dir, "rev-parse", "HEAD")
	out, err := RenderPlan(PlanInput{
		MainRoot: dir, Work: "w", Branch: "feat_wt/w", TrunkRef: "origin/main", Base: base, Trunk: "main",
		Config: planConfig(t),
		Handover: Handover{
			Index: 1, Total: 1,
			Conflicts: []Conflict{{Path: "v.txt", Base: []byte("1.0.0\n"), Trunk: []byte("x\n"), Branch: []byte("y\n")}},
			Files:     []FileOutcome{{Path: "v.txt", Strategy: "owned-line", Note: "both sides changed a line it does not own"}},
			Left:      []string{"v.txt"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	forbidden := out[strings.Index(out, "## never hand-merge here"):]
	if strings.Contains(forbidden, "v.txt") {
		t.Fatalf("a refused owned file is listed as never-hand-merge:\n%s", out)
	}
	if !strings.Contains(out, "owned-line refused it") {
		t.Fatalf("the yours entry does not say the strategy refused it:\n%s", out)
	}
}

// Both sides only added lines: the plan says so, because that is a
// five-second read rather than a merge.
func TestRenderPlanMarksAnAdditiveConflict(t *testing.T) {
	t.Parallel()
	dir := repoWith(t, map[string]string{"a.txt": "a\n"}, nil, nil)
	base := gitIn(t, dir, "rev-parse", "HEAD")
	out, err := RenderPlan(PlanInput{
		MainRoot: dir, Work: "w", Branch: "feat_wt/w", TrunkRef: "origin/main", Base: base, Trunk: "main",
		Config: planConfig(t),
		Handover: Handover{
			Index: 1, Total: 1,
			Conflicts: []Conflict{{Path: "a.txt", Base: []byte("a\n"), Trunk: []byte("a\nt1\nt2\n"), Branch: []byte("a\nb1\n")}},
			Files:     []FileOutcome{{Path: "a.txt", Note: "unclaimed"}},
			Left:      []string{"a.txt"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "additive only (trunk +2, ours +1)") {
		t.Fatalf("plan does not mark the additive conflict:\n%s", out)
	}
}

// Left is what the terminal line counts, so it is what the brief lists. If
// the two were derived separately the terminal could say "2 left" while the
// file says "## yours — 1 file", and nothing would fail.
func TestRenderPlanFollowsLeftNotTheUnresolvedFiles(t *testing.T) {
	t.Parallel()
	dir := repoWith(t, map[string]string{"a.txt": "a\n", "b.txt": "b\n"}, nil, nil)
	base := gitIn(t, dir, "rev-parse", "HEAD")
	cfg, err := Parse([]byte("conflicts:\n  - paths: [a.txt, c.txt]\n    strategy: openapi\n"))
	if err != nil {
		t.Fatal(err)
	}
	out, err := RenderPlan(PlanInput{
		MainRoot: dir, Work: "w", Branch: "feat_wt/w", TrunkRef: "origin/main", Base: base, Trunk: "main",
		Config: cfg,
		Handover: Handover{
			Index: 1, Total: 1,
			Files: []FileOutcome{
				{Path: "a.txt", Note: "unclaimed"},
				{Path: "b.txt", Strategy: "openapi", Note: "both sides added the same key"},
			},
			// Disagrees with the unresolved set of Files on both sides:
			// a.txt is unresolved but not handed over, c.txt is handed over
			// with no outcome at all.
			Left: []string{"b.txt", "c.txt"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	yours := yoursSection(t, out)
	if !strings.Contains(yours, "## yours — 2 files") {
		t.Fatalf("the count does not follow Left:\n%s", out)
	}
	if !strings.Contains(yours, "b.txt") || !strings.Contains(yours, "openapi refused it") {
		t.Fatalf("a handed-over path lost its outcome detail:\n%s", out)
	}
	if !strings.Contains(yours, "c.txt") {
		t.Fatalf("a handed-over path with no outcome was dropped:\n%s", out)
	}
	if strings.Contains(yours, "a.txt") {
		t.Fatalf("a path Left does not name was listed as a person's:\n%s", out)
	}
	// The suppression rule follows the same set: c.txt is asked for, so its
	// declaration is not also forbidden; a.txt is not asked for, so it is.
	forbidden := out[strings.Index(out, "## never hand-merge here"):]
	if strings.Contains(forbidden, "c.txt") {
		t.Fatalf("a handed-over path is also listed as never-hand-merge:\n%s", out)
	}
	if !strings.Contains(forbidden, "a.txt") {
		t.Fatalf("a declaration nobody was asked about is missing:\n%s", out)
	}
}

// A caller that never sets Left still gets the brief it always got.
func TestRenderPlanFallsBackToFilesWhenLeftIsEmpty(t *testing.T) {
	t.Parallel()
	dir := repoWith(t, map[string]string{"a.txt": "a\n", "v.txt": "1.0.0\n"}, nil, nil)
	base := gitIn(t, dir, "rev-parse", "HEAD")
	out, err := RenderPlan(PlanInput{
		MainRoot: dir, Work: "w", Branch: "feat_wt/w", TrunkRef: "origin/main", Base: base, Trunk: "main",
		Handover: Handover{
			Index: 1, Total: 1,
			Files: []FileOutcome{
				{Path: "v.txt", Strategy: "owned-line", Resolved: true},
				{Path: "a.txt", Note: "unclaimed"},
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	yours := yoursSection(t, out)
	if !strings.Contains(yours, "## yours — 1 file\n") {
		t.Fatalf("the fallback count is not the unresolved set:\n%s", out)
	}
	if !strings.Contains(yours, "a.txt") || strings.Contains(yours, "v.txt") {
		t.Fatalf("the fallback listed the wrong files:\n%s", out)
	}
}

func TestStateRoundTripsAndIsTheMarker(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if has, err := HasPlan(dir); err != nil || has {
		t.Fatalf("HasPlan on an empty dir = %v, %v", has, err)
	}
	want := State{
		Format: StateFormat, Branch: "feat_wt/w", Work: "w", Trunk: "abc", TrunkRef: "origin/main", Onto: "abc",
		Upstream: "origin/feat_wt/parent",
		Epoch:    42, Safety: "refs/wt-sync/feat_wt/w/42", OldTip: "def", Stop: 2, Total: 12,
		Resolved: map[string]string{"v.txt": "cafe"}, Strategy: map[string]string{"v.txt": "owned-line"},
		Deleted: []string{"gone.txt"}, Left: []string{"a.txt"}, Lock: LeftLock{PID: 7, Started: 99},
	}
	if err := WriteState(dir, want); err != nil {
		t.Fatal(err)
	}
	has, err := HasPlan(dir)
	if err != nil || !has {
		t.Fatalf("HasPlan after WriteState = %v, %v; the sidecar is the marker", has, err)
	}
	got, ok, err := ReadState(dir)
	if err != nil || !ok {
		t.Fatalf("ReadState = %v, %v", ok, err)
	}
	// The whole struct, not a few fields: four later tasks read this file,
	// and a duplicated or mistyped JSON tag would drop a field silently.
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("State = %+v, want %+v", got, want)
	}
	if err := RemovePlan(dir); err != nil {
		t.Fatal(err)
	}
	if has, _ := HasPlan(dir); has {
		t.Fatal("RemovePlan left the marker")
	}
}

// The sidecar is the marker, so it goes first and nothing that will not go
// can keep it in place: a marker left behind reports the worktree as waiting
// on somebody forever.
func TestRemovePlanClearsTheMarkerEvenWhenTheBriefWillNotGo(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if err := WriteState(dir, State{Format: StateFormat, Work: "w", Branch: "feat_wt/w"}); err != nil {
		t.Fatal(err)
	}
	// A non-empty directory is what os.Remove cannot take away on any
	// platform — standing in for the markdown an editor lock or a read-only
	// mount pins in place.
	if err := os.MkdirAll(filepath.Join(PlanPath(dir), "held"), 0o755); err != nil {
		t.Fatal(err)
	}
	leftover := StatePath(dir) + ".tmp"
	if err := os.WriteFile(leftover, []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := RemovePlan(dir); err == nil {
		t.Fatal("RemovePlan swallowed the brief it could not remove")
	}
	has, err := HasPlan(dir)
	if err != nil {
		t.Fatal(err)
	}
	if has {
		t.Fatal("RemovePlan left the marker because the brief would not go")
	}
	if _, err := os.Stat(leftover); !os.IsNotExist(err) {
		t.Fatalf("RemovePlan stopped short of the temp leftover: %v", err)
	}
}

// A sidecar whose maps are null must not hand back nil maps: the first
// consumer to record a resolution into one would panic.
func TestReadStateReturnsWritableMapsAndSlices(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if err := os.WriteFile(StatePath(dir), []byte(`{"format":1,"branch":"feat_wt/w","resolved":null,"deleted":null}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	got, ok, err := ReadState(dir)
	if err != nil || !ok {
		t.Fatalf("ReadState = %v, %v", ok, err)
	}
	if got.Resolved == nil || got.Strategy == nil || got.Deleted == nil || got.Left == nil {
		t.Fatalf("ReadState handed back nil collections: %+v", got)
	}
	got.Resolved["v.txt"] = "cafe"
	got.Strategy["v.txt"] = "owned-line"
	if got.Resolved["v.txt"] != "cafe" || got.Strategy["v.txt"] != "owned-line" {
		t.Fatalf("the returned maps are not writable: %+v", got)
	}
}

// The line says what to do, not only which verb: resolve, git add, resume,
// or undo. The wt: prefix belongs to the run's closing line, not here.
func TestNeedsYouLine(t *testing.T) {
	t.Parallel()
	got := NeedsYouLine("login-crash", []string{"src/LoginHandler.java", "a", "b", "c"})
	want := "login-crash needs you. 4 left after resolvers: LoginHandler.java +3 · " + WayOut(Way{Work: "login-crash", Plan: true, Rebasing: true, OwesAdd: true})
	if got != want {
		t.Fatalf("line = %q, want %q", got, want)
	}
	if strings.HasPrefix(got, "wt:") {
		t.Fatalf("line %q carries the wt: prefix the closing line has", got)
	}
}

func TestRebasedLineNamesWhatToCheck(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		check []string
		want  string
	}{
		{nil, "wt: bump rebased on main (+3)"},
		{[]string{"src/A.java", "b.txt"}, "wt: bump rebased on main (+3). yours to check: A.java, b.txt"},
		{[]string{"a", "b", "c", "d", "e"}, "wt: bump rebased on main (+3). yours to check: a, b, c +2"},
	} {
		if got := RebasedLine("bump", "main", 3, tc.check); got != tc.want {
			t.Errorf("got %q, want %q", got, tc.want)
		}
	}
}

func TestUndoneLineSaysWhereTheBranchIs(t *testing.T) {
	t.Parallel()
	if got := UndoneLine("bump", "abc1234", true); got != "wt: bump undone, back at abc1234" {
		t.Errorf("got %q", got)
	}
	if got := UndoneLine("bump", "def5678", false); got != "wt: bump undo stopped partway, still at def5678" {
		t.Errorf("got %q", got)
	}
}

// A lift at the handed-over stop is listed with the resolved files, saying
// what it did; the deferred regeneration is still announced as it is today.
func TestRenderPlanNamesALiftedVersion(t *testing.T) {
	t.Parallel()
	dir := repoWith(t, map[string]string{"v.txt": "1.0.0\n", "a.txt": "a\n"}, nil, nil)
	base := gitIn(t, dir, "rev-parse", "HEAD")
	out, err := RenderPlan(PlanInput{
		MainRoot: dir, Work: "api", Branch: "feat_wt/api", TrunkRef: "origin/main",
		Base: base, Trunk: "main", Config: planConfig(t),
		Handover: Handover{
			Index: 2, Total: 12, Subject: "bump the api",
			Files: []FileOutcome{
				{Path: "etc/openapi_v3.json", Strategy: "openapi", Resolved: true, Lifted: true, Note: "lifted the version to 2.40.2: trunk took 2.40.1"},
				{Path: "a.txt", Note: "unclaimed"},
			},
			Staged: map[string]string{"etc/openapi_v3.json": "deadbeef"},
			Left:   []string{"a.txt"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"## already resolved — do not re-open\netc/openapi_v3.json                      openapi lifted the version to 2.40.2: trunk took 2.40.1\n",
		"## deferred, runs when the rebase completes\n./gradlew generateOpenApi\n",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("plan is missing %q:\n%s", want, out)
		}
	}
}

// A refused lift is a file git merged clean: it carries trunk's value and
// no markers, and the plan says what to write and where it goes. With no
// conflict at the stop the pick is already committed, and resume amends the
// staged file into it; beside a conflict it is still in the index.
func TestRenderPlanSaysWhatToDoWithARefusedLift(t *testing.T) {
	t.Parallel()
	dir := repoWith(t, map[string]string{"v.txt": "1.0.0\n", "a.txt": "a\n"}, nil, nil)
	base := gitIn(t, dir, "rev-parse", "HEAD")
	refused := FileOutcome{Path: "v.txt", Strategy: "owned-line", Lifted: true, Note: `max-plus-patch needs an X.Y.Z version on both sides, got "1.0.1-SNAPSHOT" and "1.0.1-SNAPSHOT"`}
	render := func(conflicts []Conflict, files []FileOutcome, left []string) string {
		t.Helper()
		out, err := RenderPlan(PlanInput{
			MainRoot: dir, Work: "bump", Branch: "feat_wt/bump", TrunkRef: "origin/main",
			Base: base, Trunk: "main", Config: planConfig(t),
			Handover: Handover{Index: 1, Total: 2, Subject: "bump api", Conflicts: conflicts, Files: files, Left: left},
		})
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	committed := render(nil, []FileOutcome{refused}, []string{"v.txt"})
	want := "## yours — 1 file\nv.txt                                    owned-line refused to lift it: max-plus-patch needs an X.Y.Z version on both sides, got \"1.0.1-SNAPSHOT\" and \"1.0.1-SNAPSHOT\"\n    no markers: the commit is already made, with trunk's value; write the version the branch should carry, above trunk's, then git add it, and wt sync resume amends it into the commit\n"
	if !strings.Contains(committed, want) {
		t.Errorf("plan is missing %q:\n%s", want, committed)
	}
	if strings.Contains(committed, "<<<<<<< HEAD is trunk") {
		t.Errorf("a plan with no conflict describes markers:\n%s", committed)
	}
	unclaimed := FileOutcome{Path: "a.txt", Note: "unclaimed"}
	c := Conflict{Path: "a.txt", Base: []byte("a\n"), Trunk: []byte("trunk\n"), Branch: []byte("branch\n")}
	beside := render([]Conflict{c}, []FileOutcome{unclaimed, refused}, []string{"a.txt", "v.txt"})
	for _, want := range []string{
		"<<<<<<< HEAD is trunk, >>>>>>> <sha> (bump api) is the branch's commit being replayed\n",
		"    no markers: git merged it with trunk's value; write the version the branch should carry, above trunk's, then git add it\n",
	} {
		if !strings.Contains(beside, want) {
			t.Errorf("plan is missing %q:\n%s", want, beside)
		}
	}
	if strings.Contains(beside, "already made") {
		t.Errorf("a plan with a conflict calls the pick committed:\n%s", beside)
	}
	// The lines did not pair up: the branch added or removed a version line
	// and may have bumped nothing, so the plan says what to check, not what
	// to write.
	shape := FileOutcome{Path: "v.txt", Strategy: "owned-line", Lifted: true, Note: shapeRefusal}
	out := render(nil, []FileOutcome{shape}, []string{"v.txt"})
	want = "v.txt                                    owned-line refused to lift it: the sides differ in the number of owned lines\n    no markers: the branch added or removed a version line; check the version lines by hand, git add the file, then wt sync resume\n"
	if !strings.Contains(out, want) {
		t.Errorf("plan is missing %q:\n%s", want, out)
	}
	if strings.Contains(out, "write the version") || strings.Contains(out, "<<<<<<< HEAD is trunk") {
		t.Errorf("a shape refusal is told to write a version:\n%s", out)
	}
}
