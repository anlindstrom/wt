package wtsync

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/anlindstrom/wt/internal/gittest"
)

// gitIn runs git in dir and fails the test on error.
func gitIn(t *testing.T, dir string, args ...string) string {
	t.Helper()
	return gittest.Git(t, dir, args...)
}

// repoWithOrigin makes a repository whose origin/main exists, so
// LoadFromTrunk has something to read. The "origin" is a second repository
// on disk; origin/main is fetched from it.
func repoWithOrigin(t *testing.T) (local, origin string) {
	t.Helper()
	parent, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	origin = gittest.NewRepo(t, parent, "origin")
	local = filepath.Join(parent, "local")
	gitIn(t, parent, "clone", "-q", origin, "local")
	gitIn(t, local, "config", "commit.gpgsign", "false")
	return local, origin
}

// commitOnOrigin writes a file on origin's main and fetches it locally.
func commitOnOrigin(t *testing.T, local, origin, path, content string) {
	t.Helper()
	full := filepath.Join(origin, path)
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	gitIn(t, origin, "add", path)
	gitIn(t, origin, "commit", "-q", "-m", "add "+path)
	gitIn(t, local, "fetch", "-q", "origin")
}

const serverYAML = `
conflicts:
  - paths: [app/src/main/resources/application.yaml]
    strategy: owned-line
    line: '^\s*version:'
    rule: max-plus-patch
  - paths: [etc/openapi/*.json]
    strategy: openapi
  - paths: [settings.gradle]
    strategy: list-union
    line: '^include '
defer:
  - run: ./gradlew api:generateOpenApi
    paths: [etc/openapi/**]
    commit: "chore(api): regenerate the openapi specs after rebase"
dependency_graph:
  - gradle/libs.versions.toml
  - "*/build.gradle"
`

func TestParseReadsEverySection(t *testing.T) {
	t.Parallel()
	cfg, err := Parse([]byte(serverYAML))
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Conflicts) != 3 || cfg.Conflicts[0].Strategy != "owned-line" || cfg.Conflicts[0].Rule != "max-plus-patch" {
		t.Errorf("conflicts = %+v", cfg.Conflicts)
	}
	if len(cfg.Defer) != 1 || cfg.Defer[0].Commit == "" || len(cfg.Defer[0].Paths) != 1 {
		t.Errorf("defer = %+v", cfg.Defer)
	}
	if len(cfg.DependencyGraph) != 2 {
		t.Errorf("dependency_graph = %v", cfg.DependencyGraph)
	}
}

func TestParseRejectsUnknownStrategyAndMissingParameters(t *testing.T) {
	t.Parallel()
	cases := map[string]string{
		"unknown strategy":        "conflicts:\n  - paths: [a]\n    strategy: magic\n",
		"owned-line needs line":   "conflicts:\n  - paths: [a]\n    strategy: owned-line\n    rule: keep-branch\n",
		"owned-line needs rule":   "conflicts:\n  - paths: [a]\n    strategy: owned-line\n    line: '^v'\n",
		"unknown rule":            "conflicts:\n  - paths: [a]\n    strategy: owned-line\n    line: '^v'\n    rule: newest\n",
		"list-union needs line":   "conflicts:\n  - paths: [a]\n    strategy: list-union\n",
		"script needs run":        "conflicts:\n  - paths: [a]\n    strategy: script\n",
		"a rule needs paths":      "conflicts:\n  - strategy: take-trunk\n",
		"defer needs run":         "defer:\n  - paths: [a]\n",
		"unknown key is an error": "conflicts:\n  - paths: [a]\n    strategy: take-trunk\n    when: always\n",
		"bad line regex":          "conflicts:\n  - paths: [a]\n    strategy: owned-line\n    line: '('\n    rule: keep-branch\n",
		"script escapes the root": "conflicts:\n  - paths: [a]\n    strategy: script\n    run: ../evil\n",
	}
	for name, yaml := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := Parse([]byte(yaml)); err == nil {
				t.Errorf("Parse accepted %q", yaml)
			}
		})
	}
}

func TestParseDefaultsOpenAPIRuleAndListDelimiter(t *testing.T) {
	t.Parallel()
	cfg, err := Parse([]byte("conflicts:\n  - paths: [a.json]\n    strategy: openapi\n  - paths: [s]\n    strategy: list-union\n    line: '^include '\n"))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Conflicts[0].Rule != "max-plus-patch" {
		t.Errorf("openapi rule = %q, want max-plus-patch", cfg.Conflicts[0].Rule)
	}
	if cfg.Conflicts[1].Delimiter != "," {
		t.Errorf("list-union delimiter = %q, want ,", cfg.Conflicts[1].Delimiter)
	}
}

func TestMatchGlob(t *testing.T) {
	t.Parallel()
	cases := []struct {
		pattern, path string
		want          bool
	}{
		{"settings.gradle", "settings.gradle", true},
		{"settings.gradle", "sub/settings.gradle", false},
		{"etc/openapi/*.json", "etc/openapi/openapi_v3.json", true},
		{"etc/openapi/*.json", "etc/openapi/deep/x.json", false},
		{"apps/*/package.json", "apps/web-app/package.json", true},
		{"apps/*/package.json", "apps/a/b/package.json", false},
		{"**/package.json", "package.json", true},
		{"**/package.json", "apps/a/b/package.json", true},
		{"etc/openapi/**", "etc/openapi/openapi_v3.json", true},
		{"*/build.gradle", "pins/build.gradle", true},
		{"*/build.gradle", "build.gradle", false},
	}
	for _, c := range cases {
		if got := MatchGlob(c.pattern, c.path); got != c.want {
			t.Errorf("MatchGlob(%q, %q) = %v, want %v", c.pattern, c.path, got, c.want)
		}
	}
}

func TestRuleForTakesTheFirstMatch(t *testing.T) {
	t.Parallel()
	cfg, err := Parse([]byte(serverYAML))
	if err != nil {
		t.Fatal(err)
	}
	r, ok := cfg.RuleFor("etc/openapi/openapi_extra_v3.json")
	if !ok || r.Strategy != "openapi" {
		t.Errorf("RuleFor spec = %+v, %v", r, ok)
	}
	if _, ok := cfg.RuleFor("src/Main.java"); ok {
		t.Error("an unclaimed path must not match")
	}
}

func TestLoadFromTrunkReadsOriginNotTheWorkingTree(t *testing.T) {
	t.Parallel()
	local, origin := repoWithOrigin(t)
	commitOnOrigin(t, local, origin, ".wt-sync.yaml", "conflicts:\n  - paths: [lock]\n    strategy: take-trunk\n")
	// Nor from a tag that shares trunk's short name.
	gitIn(t, local, "tag", "origin/main", "HEAD")
	// A different, malicious-looking config in the working tree must be ignored.
	if err := os.WriteFile(filepath.Join(local, ".wt-sync.yaml"), []byte("conflicts:\n  - paths: [x]\n    strategy: script\n    run: rm -rf /\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadFromTrunk(local, "main")
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Conflicts) != 1 || cfg.Conflicts[0].Strategy != "take-trunk" {
		t.Errorf("read the wrong config: %+v", cfg.Conflicts)
	}
}

func TestLoadFromTrunkReportsNoConfig(t *testing.T) {
	t.Parallel()
	local, _ := repoWithOrigin(t)
	if _, err := LoadFromTrunk(local, "main"); !errors.Is(err, ErrUndeclared) {
		t.Errorf("err = %v, want ErrUndeclared", err)
	}
}

func TestLoadFromTrunkReportsWhenTheRefItselfIsMissing(t *testing.T) {
	t.Parallel()
	// A repository with no origin remote at all: origin/main is not merely
	// missing the file, the ref itself does not exist, and that must read
	// as a distinct, actionable error rather than ErrUndeclared.
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	gitIn(t, dir, "init", "-q", "-b", "main")
	gitIn(t, dir, "config", "commit.gpgsign", "false")
	gitIn(t, dir, "commit", "-q", "--allow-empty", "-m", "init")
	_, err = LoadFromTrunk(dir, "main")
	if err == nil || errors.Is(err, ErrUndeclared) {
		t.Fatalf("err = %v, want a distinct error naming the missing ref", err)
	}
	if !strings.Contains(err.Error(), "origin/main") || !strings.Contains(err.Error(), "git fetch origin") {
		t.Errorf("err = %v, want it to name origin/main and suggest git fetch origin", err)
	}
}

// The declaration names what runs unattended, so a tag in the place of a trunk
// that is not here gives none.
func TestLoadFromTrunkDoesNotReadATagInItsPlace(t *testing.T) {
	t.Parallel()
	local, origin := repoWithOrigin(t)
	commitOnOrigin(t, local, origin, ".wt-sync.yaml", "conflicts:\n  - paths: [lock]\n    strategy: take-trunk\n")
	gitIn(t, local, "tag", "refs/remotes/origin/main", "refs/remotes/origin/main")
	gitIn(t, local, "update-ref", "-d", "refs/remotes/origin/main")
	if cfg, err := LoadFromTrunk(local, "main"); err == nil || !strings.Contains(err.Error(), "origin/main is not known here") {
		t.Errorf("read %+v, %v; want origin/main not known", cfg, err)
	}
}

func TestLoadFromRefReadsAPinnedSHA(t *testing.T) {
	t.Parallel()
	local, origin := repoWithOrigin(t)
	commitOnOrigin(t, local, origin, ".wt-sync.yaml", "conflicts:\n  - paths: [lock]\n    strategy: take-trunk\n")
	sha := gitIn(t, local, "rev-parse", "--verify", "origin/main")
	cfg, err := LoadFromRef(local, sha)
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Conflicts) != 1 || cfg.Conflicts[0].Strategy != "take-trunk" {
		t.Errorf("read the wrong config: %+v", cfg.Conflicts)
	}
}
