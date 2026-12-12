package gittest

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// FakeGit puts a git first on this process's PATH that runs script, then the
// real git. For a test that is a process of its own, or not parallel.
func FakeGit(t *testing.T, script string) {
	t.Helper()
	found, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	WriteExecutable(t, filepath.Join(bin, "git"), "#!/bin/sh\nreal='"+found+"'\n"+script+"\nexec \"$real\" \"$@\"\n")
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
}
