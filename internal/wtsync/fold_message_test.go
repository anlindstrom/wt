package wtsync

import (
	"slices"
	"strings"
	"testing"

	"github.com/anlindstrom/wt/internal/gittest"
)

const leakedTemplate = "# This is a combination of 2 commits.\n# This is the 1st commit message:\n\nfeat: t\n\n" +
	"# The commit message #2 will be skipped:\n\n# fixup! feat: t\n"

// A rewritten commit carrying git's squash template is a leak; a message a
// person wrote with lines that start with #, or with a template line of its
// own, is not.
func TestTemplateLeaksNamesOnlyALeftTemplate(t *testing.T) {
	t.Parallel()
	dir := gittest.NewRepo(t, t.TempDir(), "r")
	base := gittest.Git(t, dir, "rev-parse", "HEAD")
	commit := func(message string) string {
		gittest.Git(t, dir, "commit", "-q", "--allow-empty", "--cleanup=verbatim", "-m", message)
		return gittest.Git(t, dir, "rev-parse", "HEAD")
	}
	authored := []string{
		"#123 Fix parsing\n\n# keep this line\n",
		"docs: quote git\n\n# This is the commit message #2:\n",
	}
	for _, m := range authored {
		commit(m)
	}
	oldTip := gittest.Git(t, dir, "rev-parse", "HEAD")
	gittest.Git(t, dir, "checkout", "-q", "--detach", base)
	for _, m := range authored {
		commit(m)
	}
	if leaks, err := TemplateLeaks(dir, base, oldTip, base, gittest.Git(t, dir, "rev-parse", "HEAD")); err != nil || len(leaks) != 0 {
		t.Fatalf("leaks %+v, err %v, want none of the authored messages", leaks, err)
	}
	leaked := commit(leakedTemplate)
	leaks, err := TemplateLeaks(dir, base, oldTip, base, leaked)
	if err != nil {
		t.Fatal(err)
	}
	if want := []TemplateLeak{{leaked, "# This is a combination of 2 commits."}}; !slices.Equal(leaks, want) {
		t.Errorf("leaks %+v, want %+v", leaks, want)
	}

	// git writes the template behind the configured comment string.
	gittest.Git(t, dir, "config", "core.commentString", "//")
	leaked = commit(strings.ReplaceAll(leakedTemplate, "# ", "// "))
	if leaks, err = TemplateLeaks(dir, base, oldTip, leaked+"^", leaked); err != nil || len(leaks) != 1 {
		t.Errorf("leaks %+v, err %v, want the one behind //", leaks, err)
	}
}

// git's messages are asked for untranslated without changing the charset.
func TestUntranslatedKeepsTheCharsetLocale(t *testing.T) {
	t.Parallel()
	got := untranslated(func(name string) string {
		return map[string]string{"LC_ALL": "de_DE.UTF-8", "LANG": "sv_SE.UTF-8"}[name]
	})
	if want := []string{"LC_ALL=", "LANG=C", "LC_MESSAGES=C", "LC_CTYPE=de_DE.UTF-8"}; !slices.Equal(got, want) {
		t.Errorf("env %q, want %q", got, want)
	}
}
