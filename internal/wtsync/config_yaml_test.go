package wtsync

import (
	"strings"
	"testing"
)

func TestParseTakesAFileThatDeclaresNothing(t *testing.T) {
	t.Parallel()
	for name, data := range map[string]string{
		"no bytes": "", "only comments": "# nothing yet\n", "an empty document": "---\n",
	} {
		cfg, err := Parse([]byte(data))
		if err != nil || cfg == nil || len(cfg.Conflicts)+len(cfg.Defer)+len(cfg.EachCommit) != 0 {
			t.Errorf("%s: %+v, %v", name, cfg, err)
		}
	}
}

func TestParseRefusesASecondDocument(t *testing.T) {
	t.Parallel()
	for name, data := range map[string]string{
		"a declaration": "test_paths: [a]\n---\ntest_paths: [b]\n",
		"an empty one":  "test_paths: [a]\n---\n",
		"a broken one":  "test_paths: [a]\n---\ntest_paths: [\n",
	} {
		if cfg, err := Parse([]byte(data)); err == nil || !strings.HasPrefix(err.Error(), ConfigFile+": ") {
			t.Errorf("%s: %+v, %v", name, cfg, err)
		}
	}
	_, err := Parse([]byte("test_paths: [a]\n---\ntest_paths: [b]\n"))
	if want := ConfigFile + `: more than one YAML document: a declaration is one, so merge them and take out the "---" between them`; err == nil || err.Error() != want {
		t.Errorf("got %v, want %s", err, want)
	}
}

func TestParseRefusesAKeyGivenTwice(t *testing.T) {
	t.Parallel()
	for name, data := range map[string]string{
		"a known one": "test_paths: [a]\ntest_paths: [b]\n", "an unknown one": "conflict: []\nconflict: []\n",
	} {
		_, err := Parse([]byte(data))
		if err == nil || !strings.Contains(err.Error(), "line 2: ") || !strings.Contains(err.Error(), "already defined at line 1") {
			t.Errorf("%s: got %v", name, err)
		}
	}
}

func TestParseNamesAnUnknownKeyItsLineAndTheKeysThereAre(t *testing.T) {
	t.Parallel()
	top := "conflicts, defer, each_commit, dependency_graph, test_paths"
	step := "run, paths, commit, needs, each, fold"
	for name, c := range map[string]struct{ yaml, want string }{
		"at the top": {"# a comment\nconflict: []\n",
			`line 2: unknown key "conflict": the keys here are ` + top},
		"in a nested entry": {"each_commit:\n  - run: ./a.sh\n  - run: ./b.sh\n    path: [a]\n",
			`line 4: unknown key "path": the keys here are run, paths, needs, retry`},
		"two of them": {"conflict: []\ndefer:\n  - runs: ./a.sh\n",
			`line 1: unknown key "conflict": the keys here are ` + top +
				`; line 3: unknown key "runs": the keys here are ` + step},
		"written as an alias": {"test_paths: [&k typo]\n*k: []\n",
			`line 2: unknown key "typo": the keys here are ` + top},
		"written in base64": {"!!binary dHlwbw==: []\n",
			`line 1: unknown key "typo": the keys here are ` + top},
		"below a key written as an alias": {"test_paths: [&k defer]\n*k:\n  - runs: ./a.sh\n",
			`line 3: unknown key "runs": the keys here are ` + step},
		"in a merged mapping": {"defer:\n  - <<: {runs: ./a.sh}\n",
			`line 2: unknown key "runs": the keys here are ` + step},
		"in one of several merged mappings": {"defer:\n  - <<: [{run: ./a.sh}, {runs: ./a.sh}]\n",
			`line 2: unknown key "runs": the keys here are ` + step},
		"in a mapping merged from another kind of entry": {"each_commit:\n  - &a {run: ./a.sh, retry: ./b.sh}\ndefer:\n  - <<: *a\n",
			`line 2: unknown key "retry": the keys here are ` + step},
		"ahead of a second document": {"conflict: []\n---\n",
			`line 1: unknown key "conflict": the keys here are ` + top},
		"in one mapping read as two kinds of entry": {"each_commit: [&a {run: ./a.sh, typo: x}]\ndefer: [*a]\n",
			`line 1: unknown key "typo": the keys here are run, paths, needs, retry; line 1: unknown key "typo": the keys here are ` + step},
	} {
		if _, err := Parse([]byte(c.yaml)); err == nil || err.Error() != ConfigFile+": "+c.want {
			t.Errorf("%s:\n got %v\nwant %s", name, err, ConfigFile+": "+c.want)
		}
	}
	// A value of the wrong type beside it is still said.
	_, err := Parse([]byte("conflict: []\ntest_paths: 3\n"))
	if err == nil || !strings.Contains(err.Error(), `unknown key "conflict"`) || !strings.Contains(err.Error(), "line 2: cannot construct !!int `3` into []string") {
		t.Errorf("got %v", err)
	}
}

func TestParseKeepsWhatTheLoaderSaysOfAKeyThatIsNoName(t *testing.T) {
	t.Parallel()
	_, err := Parse([]byte("? [typo]\n: []\n"))
	if err == nil || !strings.Contains(err.Error(), "line 1: cannot construct !!seq into string") {
		t.Errorf("got %v", err)
	}
}

func TestParseWantsASpaceBeforeACommentAndQuotesAroundAnItemEndingInAColon(t *testing.T) {
	t.Parallel()
	for refused, taken := range map[string]string{
		"test_paths: [a]#note\n":  "test_paths: [a] #note\n",
		"test_paths: ['a'#n\n]\n": "test_paths: ['a' #n\n]\n",
		"test_paths: [a:]\n":      "test_paths: ['a:']\n",
	} {
		if cfg, err := Parse([]byte(refused)); err == nil {
			t.Errorf("%q is read as %+v", refused, cfg)
		}
		if cfg, err := Parse([]byte(taken)); err != nil || len(cfg.TestPaths) != 1 {
			t.Errorf("%q: %+v, %v", taken, cfg, err)
		}
	}
}
