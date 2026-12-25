package config

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestParseBashScalars(t *testing.T) {
	in := `#!/usr/bin/env bash
# a comment
# REPO_NAME="commented-out"
AWS_SETUP_ENABLED=true
TEST_COMMAND="./gradlew test"
`
	got, err := ParseBash(strings.NewReader(in))
	if err != nil {
		t.Fatalf("ParseBash: %v", err)
	}
	if _, ok := got["REPO_NAME"]; ok {
		t.Error("commented-out assignment was parsed")
	}
	if got["AWS_SETUP_ENABLED"].Scalar != "true" {
		t.Errorf("bare value: got %q", got["AWS_SETUP_ENABLED"].Scalar)
	}
	if got["TEST_COMMAND"].Scalar != "./gradlew test" {
		t.Errorf("quoted value: got %q", got["TEST_COMMAND"].Scalar)
	}
}

func TestParseBashArrays(t *testing.T) {
	in := `DEVELOPER_CONFIG_DIRS=(.cursor .claude .idea)
DEVELOPER_CONFIG_FILES=(
    "override.properties"
    "common/override.properties"
)
`
	got, err := ParseBash(strings.NewReader(in))
	if err != nil {
		t.Fatalf("ParseBash: %v", err)
	}
	dirs := got["DEVELOPER_CONFIG_DIRS"]
	if !dirs.IsList || len(dirs.List) != 3 || dirs.List[0] != ".cursor" {
		t.Errorf("single-line array: got %+v", dirs)
	}
	files := got["DEVELOPER_CONFIG_FILES"]
	if !files.IsList || len(files.List) != 2 || files.List[1] != "common/override.properties" {
		t.Errorf("multi-line array: got %+v", files)
	}
}

func TestParseBashEmptyArray(t *testing.T) {
	got, err := ParseBash(strings.NewReader("DEVELOPER_CONFIG_FILES=()\n"))
	if err != nil {
		t.Fatalf("ParseBash: %v", err)
	}
	v := got["DEVELOPER_CONFIG_FILES"]
	if !v.IsList || len(v.List) != 0 {
		t.Errorf("got %+v, want empty list", v)
	}
}

// Every file here is read as bash reads it. AFTER is the setting an array that
// ends in the wrong place would swallow.
func TestParseBashReadsWhatBashReads(t *testing.T) {
	shells := []string{"bash"}
	if _, err := os.Stat("/bin/bash"); err == nil {
		shells = append(shells, "/bin/bash") // 3.2 on macOS
	}
	for name, conf := range map[string]string{
		"the ) ends the last item's line": "A=(\n  one\n  two)\nAFTER=kept",
		"the ) follows a quoted item":     "A=(\n  \"one\"\n  \"two\")\nAFTER=kept",
		"the ) with a comment after it":   "A=(one\n  two) # ends (here)\nAFTER=kept",
		"a ) on a line of its own":        "A=(\n  one\n)\nAFTER=kept",
		"a quoted ) is an item's":         "A=(\"one)\" 'two)' three\\))\nAFTER=kept",
		"a quoted ( is an item's":         "A=(\"(one\" '=(' \"B=(two)\")\nAFTER=kept",
		"a ) in a comment":                "A=(\n  one # not here)\n  # nor here)\n  two\n)\nAFTER=kept",
		"a comment after the (":           "A=( # what follows)\n  one)\nAFTER=kept",
		"a quote in a comment":            "A=(\n  one # don't\n)\nAFTER=kept",
		"a # inside a word":               "A=(one#1 \"two # 2\" '#three')\nAFTER=kept#1",
		"blanks inside quotes":            "A=(\"one two\" 'three  four')\nAFTER=\"kept  so\"",
		"a word of several parts":         "A=(one\"/two three\"/'four five')\nAFTER=ke\"p t\"",
		"backslashes":                     `A=(one\ two "a\"b" 'c\d' "e\f" "g\\h")` + "\nAFTER=\"k \\\"e\\\" p\"",
		"a line that goes on":             "A=(one \\\n  two t\\\nhree)\nAFTER=kept",
		"an empty array over two lines":   "A=(\n)\nAFTER=kept",
		"a ; after the )":                 "A=(one);\nAFTER=kept",
		"a ; after a value":               "A=(one)\nAFTER=\"kept\"; # so",
		"a comment after a joined line":   "A=(one \\\n# not here)\ntwo)\nAFTER=kept",
		"an array on the last line":       "AFTER=kept\nA=(one two)",
		"a comment after a blank value":   "A=(one)\nAFTER= # nothing",
		"a comment after a value":         "A=(one)\nAFTER='kept' # so",
		"a # right after the =":           "A=(one)\nAFTER=#kept",
		"an assignment inside an array":   "A=(feat=feature 'docs=doc')\nAFTER=kept",
		"one quote inside the other":      "A=(\"it's\" 'say \"so\"')\nAFTER=\"it's\"",
	} {
		t.Run(name, func(t *testing.T) {
			got, err := ParseBash(strings.NewReader(conf))
			if err != nil {
				t.Fatal(err)
			}
			script := conf + "\n" + `printf '%s\0' "$AFTER" "${A[@]}"`
			for _, bash := range shells {
				out, err := exec.Command(bash, "--norc", "-c", script).Output()
				if err != nil {
					t.Fatal(err)
				}
				want := strings.Split(strings.TrimSuffix(string(out), "\x00"), "\x00")
				if all := append([]string{got["AFTER"].Scalar}, got["A"].List...); !slices.Equal(all, want) || !got["A"].IsList {
					t.Errorf("read %q, %s reads %q", all, bash, want)
				}
			}
		})
	}
}

// What bash would read on past, or refuses itself, is an error that names the
// line, not a file with settings missing.
func TestParseBashRefusesWhatIsLeftOpen(t *testing.T) {
	for name, c := range map[string]struct{ conf, want string }{
		"an array with no ), then another": {"A=(\n  one\n\nB=(two)\n", "line 4: a ( inside the array A, opened on line 1"},
		"an array with no )":               {"X=1\nA=(\n  one\n", `unterminated array for "A", opened on line 2`},
		"a quote open in an array":         {"A=(\n  \"one\n  two)\nAFTER=\"kept\"\n", "line 2: A: a \" that nothing closes"},
		"a quote open in a value":          {"X=1\nA=\"one\nB=\"two\"\n", "line 2: A: a \" that nothing closes"},
		"a quote open in bare text":        {"A=don't\n", "line 1: A: a ' that nothing closes"},
		"a second value on the line":       {"MAIN_BRANCH=main; BUILD_INIT_ENABLED=false\n", "line 1: MAIN_BRANCH: BUILD_INIT_ENABLED= on the same line"},
		"a second value with no ;":         {"MAIN_BRANCH=\"main\" BUILD_INIT_ENABLED=false\n", "line 1: MAIN_BRANCH: BUILD_INIT_ENABLED= on the same line"},
		"a retired one on the line":        {"MAIN_BRANCH=main; REPO_NAME=x\n", "line 1: MAIN_BRANCH: REPO_NAME= on the same line"},
		"a ; inside an array":              {"A=(one; two)\n", "line 1: a ; inside the array A"},
		"text after the )":                 {"A=(one) B=(two)\n", `line 1: "B=(two)" after the array A`},
		"a \\ at the end of a value":       {"A=one\\\nB=two\n", `line 1: A: a \ at the end`},
		"the line is counted past a \\":    {"A=(o\\\nne\n  'two)\n", "line 3: A: a ' that nothing closes"},
		"a quote open after a joined line": {"A=(o\\\nne\"two)\n", "line 2: A: a \" that nothing closes"},
		"a \\ at the end of the file":      {"A=(one \\", `line 1: A: a \ at the end`},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := ParseBash(strings.NewReader(c.conf))
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("err %v, read %v; want an error with %q", err, got, c.want)
			}
		})
	}
}

// Conformance: the parser must handle all seven real files, not invented samples.
func TestParseBashRealConfigs(t *testing.T) {
	entries, err := filepath.Glob("testdata/*.conf")
	if err != nil || len(entries) != 7 {
		t.Fatalf("want 7 testdata configs, got %d (%v)", len(entries), err)
	}
	for _, path := range entries {
		t.Run(filepath.Base(path), func(t *testing.T) {
			f, err := os.Open(path)
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			got, err := ParseBash(f)
			if err != nil {
				t.Fatalf("ParseBash: %v", err)
			}
			if got["WORKTREE_BRANCH_PREFIX"].Scalar != "feat_wt" {
				t.Errorf("WORKTREE_BRANCH_PREFIX = %q, want feat_wt",
					got["WORKTREE_BRANCH_PREFIX"].Scalar)
			}
			if got["MAIN_BRANCH"].Scalar == "" {
				t.Error("MAIN_BRANCH missing")
			}
		})
	}
}

func mustGlob(t *testing.T, pattern string) []string {
	t.Helper()
	m, err := filepath.Glob(pattern)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func mustParseFile(t *testing.T, path string) map[string]Value {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	v, err := ParseBash(f)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

// A command is what the file says, with the quotes around the whole of it gone:
// wt hands it to sh, and does not run a part of it to read it.
func TestParseBashKeepsACommandAsItIsWritten(t *testing.T) {
	for _, c := range []struct{ conf, want string }{
		{`"cd "$(git rev-parse --show-toplevel)" && make test"`, `cd "$(git rev-parse --show-toplevel)" && make test`},
		{`"cd "$(pwd)""`, `cd "$(pwd)"`},
		{`"cd "$PWD" && make"`, `cd "$PWD" && make`},
		{`"echo \"$PWD\""`, `echo "$PWD"`},
		{"\"cd \"`pwd`\"\"", "cd \"`pwd`\""},
		{`"echo $(basename "a b")" # c`, `echo $(basename "a b")`},
		{`"echo \"$(pwd)\""`, `echo "$(pwd)"`},
		{`'echo "$(pwd)"'`, `echo "$(pwd)"`},
		{`make "a b" FOO=1 # c`, `make "a b" FOO=1`},
		{`make a; make b`, `make a; make b`},
		{"make test\r", "make test"},
		{"\"make test\"\r", "make test"},
		{`"printf 'a\\n'"`, `printf 'a\n'`},
	} {
		got, err := ParseBash(strings.NewReader("TEST_COMMAND=" + c.conf + "\nMAIN_BRANCH=main\n"))
		if err != nil || got["TEST_COMMAND"].Scalar != c.want || got["MAIN_BRANCH"].Scalar != "main" {
			t.Errorf("%s: read %q, %v; want %q", c.conf, got["TEST_COMMAND"].Scalar, err, c.want)
		}
	}
}
