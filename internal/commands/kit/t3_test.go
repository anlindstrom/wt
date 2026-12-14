package kit

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/anlindstrom/wt/internal/gittest"
)

// T3 Code keeps its worktrees in <data>/worktrees until its settings name
// another directory, where ~ is the home directory and a relative path is
// refused, by T3 and so here.
func TestT3WorktreesDirReadsT3Settings(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	data := filepath.Join(home, "t3data")
	t.Setenv("T3CODE_HOME", data)

	if got, want := t3WorktreesDir(), filepath.Join(data, "worktrees"); got != want {
		t.Errorf("without settings: got %q, want %q", got, want)
	}
	if err := os.MkdirAll(filepath.Join(data, "userdata"), 0o755); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		setting, want string
	}{
		{`""`, filepath.Join(data, "worktrees")},
		{`"~/src/t3_wt"`, filepath.Join(home, "src", "t3_wt")},
		{`"/abs/t3_wt/"`, "/abs/t3_wt"},
		{`"relative/t3_wt"`, ""},
		{`"/"`, ""},
	}
	for _, c := range cases {
		settings := `{"worktreesDirectory":` + c.setting + `}`
		if err := os.WriteFile(filepath.Join(data, "userdata", "settings.json"), []byte(settings), 0o644); err != nil {
			t.Fatal(err)
		}
		if got := t3WorktreesDir(); got != c.want {
			t.Errorf("%s: got %q, want %q", c.setting, got, c.want)
		}
	}
	if err := os.WriteFile(filepath.Join(data, "userdata", "settings.json"), []byte(`{"worktreesDirectory":"/abs/t3_wt"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if got, want := t3Root("demo"), "/abs/t3_wt/demo"; got != want {
		t.Errorf("t3Root: got %q, want %q", got, want)
	}
}

// A worktree T3 is wrongly taken to provision is never provisioned, so
// anything that may stand in the way of its script is a no.
func TestT3RunsSetup(t *testing.T) {
	const script = `"defaultProjectScripts":[{"command":"wt setup --source t3","runOnWorktreeCreate":true}]`
	for name, c := range map[string]struct {
		settings string
		want     bool
	}{
		"the default script":      {`{"projectSettingsFolded":true,` + script + `}`, true},
		"no settings":             {`{}`, false},
		"another script":          {`{"projectSettingsFolded":true,"defaultProjectScripts":[{"command":"wt setup --help","runOnWorktreeCreate":true}]}`, false},
		"a project's own scripts": {`{"projectSettingsFolded":true,"projectSettingsOverrides":{"p1":{"defaultProjectScripts":[]}},` + script + `}`, false},
		"an unrelated override":   {`{"projectSettingsFolded":true,"projectSettingsOverrides":{"p1":{"model":"x"}},` + script + `}`, true},
		"scripts not yet folded":  {`{` + script + `}`, false},
	} {
		t.Run(name, func(t *testing.T) {
			data := t.TempDir()
			t.Setenv("T3CODE_HOME", data)
			gittest.WriteFile(t, filepath.Join(data, "userdata", "settings.json"), c.settings)
			if got := T3RunsSetup(); got != c.want {
				t.Errorf("T3RunsSetup() = %v, want %v", got, c.want)
			}
		})
	}
}
