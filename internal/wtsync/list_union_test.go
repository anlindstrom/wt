package wtsync

import (
	"regexp"
	"strings"
	"testing"
)

func inc(list string) string {
	return "plugins {\n    id 'x' version '1.0.0'\n}\n\nrootProject.name = 'server'\ninclude " + list + "\n"
}

func includes() ListUnion {
	return ListUnion{Line: regexp.MustCompile(`^include `), Delimiter: ","}
}

func includeLine(t *testing.T, out []byte) string {
	t.Helper()
	for _, l := range strings.Split(string(out), "\n") {
		if strings.HasPrefix(l, "include ") {
			return strings.TrimPrefix(l, "include ")
		}
	}
	t.Fatalf("no include line in %q", out)
	return ""
}

func TestListUnionUnionsTrunkOrderFirst(t *testing.T) {
	t.Parallel()
	out, err := includes().Resolve(conflict(inc("'a', 'b', 'c'"), inc("'a', 'tags', 'b', 'c'"), inc("'a', 'b', 'login', 'c'")))
	if err != nil {
		t.Fatal(err)
	}
	if got := includeLine(t, out); got != "'a', 'tags', 'b', 'c', 'login'" {
		t.Errorf("include = %q", got)
	}
	if strings.Contains(string(out), "<<<<<<<") {
		t.Error("markers left behind")
	}
}

func TestListUnionKeepsTheRestOfTheFileFromGit(t *testing.T) {
	t.Parallel()
	out, err := includes().Resolve(conflict(inc("'a'"), strings.Replace(inc("'a', 'tags'"), "1.0.0", "2.0.0", 1), inc("'a', 'bus'")))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), "version '2.0.0'") {
		t.Errorf("trunk's plugin bump lost: %q", out)
	}
}

func TestListUnionRefusesARemovalOnEitherSide(t *testing.T) {
	t.Parallel()
	_, err := includes().Resolve(conflict(inc("'a', 'b', 'c'"), inc("'a', 'tags', 'b', 'c'"), inc("'a', 'c'")))
	if !IsRefusal(err) || !strings.Contains(err.Error(), "removes 'b'") {
		t.Errorf("branch removal: err = %v", err)
	}
	_, err = includes().Resolve(conflict(inc("'a', 'b', 'c'"), inc("'a', 'c'"), inc("'a', 'b', 'c', 'd'")))
	if !IsRefusal(err) || !strings.Contains(err.Error(), "removes 'b'") {
		t.Errorf("trunk removal: err = %v", err)
	}
}

func TestListUnionUnionsIntoAnEmptyBaseList(t *testing.T) {
	t.Parallel()
	out, err := includes().Resolve(conflict(inc(""), inc("'a'"), inc("'b'")))
	if err != nil {
		t.Fatal(err)
	}
	if got := includeLine(t, out); got != "'a', 'b'" {
		t.Errorf("include = %q", got)
	}
}

func TestListUnionRefusesWhenTheLineRegexMatchesMidLine(t *testing.T) {
	t.Parallel()
	// An unanchored regex can match partway through a line that merely
	// mentions the keyword; the prefix must come from a match at the very
	// start of the line, or this is refused rather than silently taking the
	// wrong prefix.
	s := ListUnion{Line: regexp.MustCompile(`include `), Delimiter: ","}
	b := Block{
		Branch: []string{"xx include 'a'"},
		Trunk:  []string{"include 'b'"},
	}
	_, err := s.collapseNew("f.txt", b, nil)
	if !IsRefusal(err) || !strings.Contains(err.Error(), "match at the start") {
		t.Errorf("err = %v", err)
	}
}

func TestListUnionRefusesAConflictOffTheListLine(t *testing.T) {
	t.Parallel()
	_, err := includes().Resolve(conflict("rootProject.name = 'a'\ninclude 'x'\n", "rootProject.name = 'b'\ninclude 'x'\n", "rootProject.name = 'c'\ninclude 'x'\n"))
	if !IsRefusal(err) {
		t.Errorf("err = %v", err)
	}
}

func TestListUnionUnionsASecondListLineFoldedIntoTheBlock(t *testing.T) {
	t.Parallel()
	out, err := includes().Resolve(conflict(inc("'a', 'b'"), inc("'a', 'tags', 'b'"), inc("'a', 'b', 'bus'")+"include 'devtools'\n"))
	if err != nil {
		t.Fatal(err)
	}
	var items []string
	for _, l := range strings.Split(string(out), "\n") {
		if strings.HasPrefix(l, "include ") {
			for _, it := range strings.Split(strings.TrimPrefix(l, "include "), ",") {
				items = append(items, strings.TrimSpace(it))
			}
		}
	}
	if strings.Join(items, " ") != "'a' 'tags' 'b' 'bus' 'devtools'" {
		t.Errorf("items = %v", items)
	}
	if strings.Contains(string(out), "<<<<<<<") {
		t.Error("markers left behind")
	}
}

func TestListUnionRefusesAnItemItCannotParse(t *testing.T) {
	t.Parallel()
	_, err := includes().Resolve(conflict(inc("'a', 'b'"), inc("'a', 'tags', 'b'"), inc("'a', 'b', 'bus'include 'x'")))
	if !IsRefusal(err) || !strings.Contains(err.Error(), "cannot parse") {
		t.Errorf("err = %v", err)
	}
}

func TestFromRuleBuildsListUnion(t *testing.T) {
	t.Parallel()
	s, err := FromRule(Rule{Strategy: "list-union", Line: "^include ", Delimiter: ","}, "", "")
	if err != nil || s.Name() != "list-union" {
		t.Errorf("FromRule = %v, %v", s, err)
	}
}
