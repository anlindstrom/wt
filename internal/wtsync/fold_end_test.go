package wtsync

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/anlindstrom/wt/internal/gittest"
)

// A run that folds nothing by autosquash adds nothing between or after the
// folds of the list it was stopped in, as its first list had nothing there.
func TestResumeOfARunWithoutAutosquashLeavesTheFoldsOfItsListAlone(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	commit := func(name string) {
		gittest.WriteFile(t, filepath.Join(dir, name), name)
		gittest.Git(t, dir, "add", name)
		gittest.Git(t, dir, "commit", "-q", "--no-verify", "-m", name)
	}
	gittest.Git(t, dir, "init", "-q", "-b", "main")
	gittest.Git(t, dir, "config", "user.name", "t")
	gittest.Git(t, dir, "config", "user.email", "t@example.com")
	commit("base")
	gittest.Git(t, dir, "checkout", "-q", "-b", "line")
	commit("t")
	commit("one")
	commit("two")
	script, cleanup, err := writeScript("#!/bin/sh\nawk 'NR==1{print; print \"break\"; next} /^pick/{sub(/^pick/,\"fixup\")} {print}' \"$1\" > \"$1.n\" && mv \"$1.n\" \"$1\"\n")
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	if _, err := gitEnv(dir, []string{"GIT_SEQUENCE_EDITOR=" + shellQuote(script)}, nil, "rebase", "-q", "-i", "--force-rebase", "main"); err != nil {
		t.Fatal(err)
	}
	rebase, err := rebaseDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	todo := func() string {
		data, err := os.ReadFile(filepath.Join(rebase, "git-rebase-todo"))
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	before := todo()
	d := &driver{req: Request{Path: dir, Branch: "line", Onto: gittest.Git(t, dir, "rev-parse", "main")}, cfg: &Config{}}
	if err := d.markTodo(); err != nil {
		t.Fatal(err)
	}
	if got := todo(); got != before {
		t.Errorf("the list was\n%s\nand is now\n%s", before, got)
	}
}
