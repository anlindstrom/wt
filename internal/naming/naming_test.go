package naming

import (
	"path/filepath"
	"testing"
)

func TestInferTypeReadsTheTypeOutOfTheWorkName(t *testing.T) {
	types := []string{"feat", "fix", "docs", "chore", "test"}
	cases := []struct {
		work     string
		typ      string
		rest     string
		inferred bool
	}{
		{"fix_dev-123", "fix", "dev-123", true},
		{"fix-login-crash", "fix", "login-crash", true},
		{"chore_cleanup", "chore", "cleanup", true},
		{"test", "", "", false},           // the whole name, with nothing left over
		{"fix_", "", "", false},           // ditto, with a separator
		{"review_queues", "", "", false},  // "review" is not a type
		{"web-toolkit-4", "", "", false},  // nor is "web"
		{"login", "", "", false},          // no separator at all
		{"prefetch_scope", "", "", false}, // a work name that must survive whole
	}
	for _, c := range cases {
		t.Run(c.work, func(t *testing.T) {
			typ, rest, ok := InferType(c.work, Vocab{Types: types})
			if ok != c.inferred || typ != c.typ || rest != c.rest {
				t.Errorf("InferType(%q) = %q %q %v, want %q %q %v",
					c.work, typ, rest, ok, c.typ, c.rest, c.inferred)
			}
		})
	}
}

func TestParseSpecPrefersAnExplicitTypeOverTheName(t *testing.T) {
	types := []string{"feat", "fix"}
	typ, work, err := ParseSpec("feat/fix_dev-123", "feat", Vocab{Types: types})
	if err != nil {
		t.Fatal(err)
	}
	if typ != "feat" || work != "fix_dev-123" {
		t.Errorf("an explicit type must win: got %q %q", typ, work)
	}
}

func TestParseSpecInfersTheTypeFromABareName(t *testing.T) {
	typ, work, err := ParseSpec("fix_dev-123", "feat", Vocab{Types: []string{"feat", "fix"}})
	if err != nil {
		t.Fatal(err)
	}
	if typ != "fix" || work != "dev-123" {
		t.Errorf("got %q %q, want fix dev-123", typ, work)
	}
}

func TestClassifyNamesTheLayoutAPathFollows(t *testing.T) {
	cases := []struct {
		name string
		path string
		want Layout
	}{
		{"canonical", "/src/demo_wt/feat_wt/login", Canonical},
		{"superset", "/src/demo_wt/demo/feat_wt/login", Superset},
		{"superset, another work", "/src/demo_wt/demo/feat_wt/5f2c8e10/local-cache", Superset},
		{"t3", "/t3_wt/demo/t3-0aedd242", T3},
		{"orca", "/orca/workspaces/demo/fix-login", Orca},
		{"orca's earlier folder", "/old/orca/fix-login", Orca},
		{"below orca's folder", "/orca/workspaces/demo/fix-login/sub", Foreign},
		{"pre-migration", "/src/demo-login", Foreign},
		{"unrelated", "/elsewhere/login", Foreign},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			sch := Scheme{Parent: "/src", Repo: "demo", Suffix: "_wt", T3Root: "/t3_wt/demo",
				OrcaRoots: []string{"/orca/workspaces/demo", "/old/orca"}}
			if got := sch.Classify(c.path, "feat", "login"); got != c.want {
				t.Errorf("Classify(%q) = %v, want %v", c.path, got, c.want)
			}
		})
	}
}

func TestSchemeBranch(t *testing.T) {
	sch := Scheme{Suffix: "_wt"}
	if got := sch.Branch("fix", "login-crash"); got != "fix_wt/login-crash" {
		t.Errorf("got %q", got)
	}
}

func TestSchemeParse(t *testing.T) {
	sch := Scheme{Suffix: "_wt"}
	typ, work, ok := sch.Parse("feat_wt/api-tidy")
	if !ok || typ != "feat" || work != "api-tidy" {
		t.Errorf("got %q %q %v", typ, work, ok)
	}
	if _, _, ok := sch.Parse("main"); ok {
		t.Error("plain branch should not parse as a worktree branch")
	}
	if _, _, ok := sch.Parse("feature/x"); ok {
		t.Error("a slash alone is not the worktree convention")
	}
}

// The pair every command that reports a worktree needs: what the branch says
// the work is, and whether the path matches it.
func TestClassifyBranchReadsBranchAndPathTogether(t *testing.T) {
	sch := Scheme{Parent: "/src", Repo: "demo", Suffix: "_wt"}
	typ, work, layout, ok := sch.ClassifyBranch("/src/demo_wt/feat_wt/login", "feat_wt/login")
	if !ok || typ != "feat" || work != "login" || layout != Canonical {
		t.Errorf("got %q %q %v %v", typ, work, layout, ok)
	}
	if _, _, layout, ok := sch.ClassifyBranch("/src/demo_wt/demo/feat_wt/login", "feat_wt/login"); !ok || layout != Superset {
		t.Errorf("superset path: got %v %v", layout, ok)
	}
	// A folder wt makes is wt's whatever branch is in it: wt checkout takes
	// another work name, and once put every branch under the default type.
	for _, path := range []string{"/src/demo_wt/feat_wt/login-2", "/src/demo_wt/fix_wt/login"} {
		if _, _, layout, ok := sch.ClassifyBranch(path, "feat_wt/login"); !ok || layout != Canonical {
			t.Errorf("%s: got %v %v", path, layout, ok)
		}
	}
	// In a repository named demo_wt, Superset's folder has the shape of wt's own.
	named := Scheme{Parent: "/src", Repo: "demo_wt", Suffix: "_wt"}
	if _, _, layout, _ := named.ClassifyBranch("/src/demo_wt_wt/demo_wt/5f2c8e10", "feat_wt/login"); layout != Superset {
		t.Errorf("superset path of a repository named demo_wt: got %v", layout)
	}
	if _, _, layout, _ := sch.ClassifyBranch("/src/demo-login", "feat_wt/login"); layout != Foreign {
		t.Errorf("beside the repository: got %v", layout)
	}
	// A branch outside the convention leaves the path nothing to be measured
	// against, so it is not reported as misplaced; a tool's directory still
	// says whose it is.
	if _, _, layout, ok := sch.ClassifyBranch("/elsewhere/login", "main"); ok || layout != Foreign {
		t.Errorf("unparseable branch: got %v %v", layout, ok)
	}
	if _, _, layout, ok := sch.ClassifyBranch("/src/demo_wt/demo/5f2c8e10", "5f2c8e10"); ok || layout != Superset {
		t.Errorf("unparseable branch in Superset's tree: got %v %v", layout, ok)
	}
}

func TestStripPrefix(t *testing.T) {
	if got := StripPrefix("research_wt/caching", "_wt"); got != "caching" {
		t.Errorf("got %q", got)
	}
	if got := StripPrefix("main", "_wt"); got != "main" {
		t.Errorf("non-worktree branch should pass through, got %q", got)
	}
}

// The path tail below <repo>_wt/ must equal the branch, character for
// character. That equality is the whole point of the layout.
func TestWorktreeDirTailEqualsBranch(t *testing.T) {
	parent := filepath.Join("/tmp", "code")
	sch := Scheme{Parent: parent, Repo: "infra", Suffix: "_wt"}
	dir := sch.Dir("feat", "api-tidy")
	want := filepath.Join(parent, "infra_wt", "feat_wt", "api-tidy")
	if dir != want {
		t.Fatalf("got %q, want %q", dir, want)
	}
	tail, err := filepath.Rel(filepath.Join(parent, "infra_wt"), dir)
	if err != nil {
		t.Fatal(err)
	}
	if branch := sch.Branch("feat", "api-tidy"); tail != branch {
		t.Errorf("tail %q != branch %q", tail, branch)
	}
}

func TestParseSpec(t *testing.T) {
	typ, work, err := ParseSpec("fix/login-crash", "feat", Vocab{Types: []string{"feat", "fix"}})
	if err != nil || typ != "fix" || work != "login-crash" {
		t.Errorf("typed spec: got %q %q %v", typ, work, err)
	}
	typ, work, err = ParseSpec("login-crash", "feat", Vocab{Types: []string{"feat", "fix"}})
	if err != nil || typ != "feat" || work != "login-crash" {
		t.Errorf("bare spec should take the default type: got %q %q %v", typ, work, err)
	}
	if _, _, err := ParseSpec("", "feat", Vocab{Types: []string{"feat", "fix"}}); err == nil {
		t.Error("empty spec should error")
	}
	if _, _, err := ParseSpec("a/b/c", "feat", Vocab{Types: []string{"feat", "fix"}}); err == nil {
		t.Error("two slashes should error")
	}
}

// A tool's worktree is recognised by where it sits, not by the work it
// holds: Superset mints names wt cannot parse, and T3 and Orca name a folder
// after something other than the branch.
func TestToolLayoutNamesTheToolWhoseDirectoryHoldsAPath(t *testing.T) {
	sch := Scheme{Parent: "/p", Repo: "myrepo", Suffix: "_wt", T3Root: "/home/t3_wt/myrepo",
		OrcaRoots: []string{"/home/orca/workspaces/myrepo", "/p"}}
	cases := []struct {
		path string
		want Layout
	}{
		{"/p/myrepo_wt/myrepo/feat_wt/login", Superset},
		{"/p/myrepo_wt/myrepo/feat_wt/5f2c8e10/local-cache", Superset},
		{"/p/myrepo_wt/myrepo", Foreign},
		{"/home/t3_wt/myrepo/t3-0aedd242", T3},
		{"/home/t3_wt/myrepo/t3-0aedd242/", T3},
		{"/home/t3_wt/myrepo", Foreign},
		{"/home/t3_wt/myrepo/t3-0aedd242/sub", Foreign},
		{"/home/t3_wt/myrepo-other/t3-0aedd242", Foreign},
		{"/home/orca/workspaces/myrepo/fix-login", Orca},
		{"/p/fix-login", Orca},
		{"/p/myrepo", Foreign},
		{"/p/myrepo_wt/feat_wt/login", Foreign},
	}
	for _, c := range cases {
		if got := sch.ToolLayout(c.path); got != c.want {
			t.Errorf("ToolLayout(%q) = %v, want %v", c.path, got, c.want)
		}
	}
	if (Scheme{Parent: "/p", Repo: "myrepo"}).ToolLayout("/home/t3_wt/myrepo/t3-0aedd242") != Foreign {
		t.Error("a scheme with no T3 root recognised a T3 worktree")
	}
}

// ClassifyPath reads the name out of the directory, for the worktrees whose
// branch carries none — and must not read Superset's tree, which has one
// segment more.
func TestClassifyPath(t *testing.T) {
	s := Scheme{Parent: "/repos", Repo: "demo", Suffix: "_wt"}
	for name, tc := range map[string]struct {
		path           string
		wantType, want string
	}{
		"canonical":          {"/repos/demo_wt/feat_wt/pr-12-fixes", "feat", "pr-12-fixes"},
		"trailing slash":     {"/repos/demo_wt/fix_wt/login-crash/", "fix", "login-crash"},
		"superset's layout":  {"/repos/demo_wt/demo/feat_wt/arch", "", ""},
		"another repository": {"/repos/other_wt/feat_wt/arch", "", ""},
		"the main checkout":  {"/repos/demo", "", ""},
		"one level short":    {"/repos/demo_wt/feat_wt", "", ""},
		"no type suffix":     {"/repos/demo_wt/feat/arch", "", ""},
		"an empty type":      {"/repos/demo_wt/_wt/arch", "", ""},
		"somewhere else":     {"/tmp/demo_wt/feat_wt/arch", "", ""},
	} {
		t.Run(name, func(t *testing.T) {
			typ, work, ok := s.ClassifyPath(tc.path)
			if (tc.wantType != "") != ok {
				t.Fatalf("ClassifyPath(%q) ok = %v", tc.path, ok)
			}
			if ok && (typ != tc.wantType || work != tc.want) {
				t.Errorf("ClassifyPath(%q) = %q, %q; want %q, %q", tc.path, typ, work, tc.wantType, tc.want)
			}
		})
	}
}

// A repository may name its branches with a suffix of their own, or with
// none at all. The worktrees do not move for it: the folders are wt's layout
// and keep the suffix they had.
func TestABranchSuffixOfItsOwnLeavesTheFoldersAlone(t *testing.T) {
	s := Scheme{Parent: "/src", Repo: "demo", Suffix: "", DirSuffix: "_wt"}

	if got := s.Branch("feature", "login-crash"); got != "feature/login-crash" {
		t.Errorf("Branch = %q, want feature/login-crash", got)
	}
	dir := filepath.Join("/src", "demo_wt", "feature_wt", "login-crash")
	if got := s.Dir("feature", "login-crash"); got != dir {
		t.Errorf("Dir = %q, want %q", got, dir)
	}
	typ, work, ok := s.Parse("feature/login-crash")
	if !ok || typ != "feature" || work != "login-crash" {
		t.Errorf("Parse = %q %q %v, want feature login-crash true", typ, work, ok)
	}
	if typ, work, ok := s.ClassifyPath(dir); !ok || typ != "feature" || work != "login-crash" {
		t.Errorf("ClassifyPath = %q %q %v, want feature login-crash true", typ, work, ok)
	}
	if got := s.Classify(dir, "feature", "login-crash"); got != Canonical {
		t.Errorf("Classify = %v, want canonical", got)
	}
	if got := StripPrefix("feature/login-crash", ""); got != "login-crash" {
		t.Errorf("StripPrefix = %q, want login-crash", got)
	}
}

// The folders never go without a suffix, whatever the branches do: <parent>/
// <repo> is the main checkout, so worktrees under no suffix at all would be
// created inside it.
func TestTheFoldersAlwaysCarryASuffix(t *testing.T) {
	cases := []struct {
		name            string
		branch, folders string
		want            string
	}{
		{"both given", "_wt", "-wt", "/src/demo-wt/feat-wt/login"},
		{"folders follow the branch", "-wt", "", "/src/demo-wt/feat-wt/login"},
		{"branches carry none", "", "_wt", "/src/demo_wt/feat_wt/login"},
		{"nothing given at all", "", "", "/src/demo_wt/feat_wt/login"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s := Scheme{Parent: "/src", Repo: "demo", Suffix: c.branch, DirSuffix: c.folders}
			if got := s.Dir("feat", "login"); got != filepath.FromSlash(c.want) {
				t.Errorf("Dir = %q, want %q", got, c.want)
			}
			if _, _, ok := s.ClassifyPath(s.Dir("feat", "login")); !ok {
				t.Error("a path this scheme builds must classify as its own")
			}
		})
	}
}

func TestRepoDirNameKeepsTheDefaultSuffixWhenThereIsNone(t *testing.T) {
	cases := map[string]string{"_wt": "demo_wt", "-wt": "demo-wt", "": "demo_wt"}
	for suffix, want := range cases {
		if got := RepoDirName("demo", suffix); got != want {
			t.Errorf("RepoDirName(demo, %q) = %q, want %q", suffix, got, want)
		}
		if got := supersetRoot("/src", "demo", suffix); got != filepath.Join("/src", want, "demo") {
			t.Errorf("supersetRoot(%q) = %q", suffix, got)
		}
	}
}

// A type is the identity; the word is what its branches read as. The folders
// carry the type, so calling feat "feature" moves no checkout.
func TestAVocabularyNamesTheBranchAndLeavesTheFoldersAlone(t *testing.T) {
	s := Scheme{Parent: "/src", Repo: "demo", Suffix: "", DirSuffix: "_wt",
		Vocab: Vocab{Types: []string{"feat", "fix"}, Names: map[string]string{"feat": "feature"}}}

	if got := s.Branch("feat", "login"); got != "feature/login" {
		t.Errorf("Branch = %q, want feature/login", got)
	}
	if got := s.Branch("fix", "login"); got != "fix/login" {
		t.Errorf("a type with no name of its own: Branch = %q, want fix/login", got)
	}
	if got, want := s.Dir("feat", "login"), filepath.Join("/src", "demo_wt", "feat_wt", "login"); got != want {
		t.Errorf("Dir = %q, want %q", got, want)
	}
	// Both ways round: a branch wt wrote reads back as the type it is for.
	if typ, work, ok := s.Parse("feature/login"); !ok || typ != "feat" || work != "login" {
		t.Errorf("Parse = %q %q %v, want feat login true", typ, work, ok)
	}
	// And a branch from before the naming, or from another tool, is nobody's
	// to rename: its word comes back as it stands.
	if typ, work, ok := s.Parse("feat/login"); !ok || typ != "feat" || work != "login" {
		t.Errorf("Parse = %q %q %v, want feat login true", typ, work, ok)
	}
	if typ, _, ok := s.Parse("wip/login"); !ok || typ != "wip" {
		t.Errorf("Parse = %q %v, want wip true", typ, ok)
	}
}

func TestVocabReadsATypeInEitherSpelling(t *testing.T) {
	v := Vocab{Types: []string{"feat", "fix"}, Names: map[string]string{"feat": "feature"}}

	if got := v.Words(); got[0] != "feature" || got[1] != "fix" {
		t.Errorf("Words = %q, want [feature fix]", got)
	}
	for word, want := range map[string]string{"feature": "feat", "feat": "feat", "fix": "fix"} {
		if got, ok := v.Type(word); !ok || got != want {
			t.Errorf("Type(%q) = %q %v, want %q true", word, got, ok, want)
		}
	}
	if _, ok := v.Type("wibble"); ok {
		t.Error("a word that is neither a type nor a name was accepted")
	}
	// The zero vocabulary calls every type by its own name.
	if got := (Vocab{}).Word("feat"); got != "feat" {
		t.Errorf("Word = %q, want feat", got)
	}
}

// A spec may be written either way, whichever the person has in front of
// them: the word from a branch, or the type from a folder.
func TestParseSpecTakesEitherSpellingOfAType(t *testing.T) {
	v := Vocab{Types: []string{"feat", "fix"}, Names: map[string]string{"feat": "feature"}}
	for _, spec := range []string{"feature/login", "feat/login"} {
		typ, work, err := ParseSpec(spec, "fix", v)
		if err != nil || typ != "feat" || work != "login" {
			t.Errorf("ParseSpec(%q) = %q %q %v, want feat login nil", spec, typ, work, err)
		}
	}
	for _, spec := range []string{"feature_dev-123", "feat_dev-123"} {
		typ, work, err := ParseSpec(spec, "fix", v)
		if err != nil || typ != "feat" || work != "dev-123" {
			t.Errorf("ParseSpec(%q) = %q %q %v, want feat dev-123 nil", spec, typ, work, err)
		}
	}
}
