package atomicfile

import (
	"os"
	"path/filepath"
	"testing"
)

// Both writes replace the file whole and leave nothing beside it, and a
// write that cannot be renamed into place takes its temporary file with it.
func TestWritesReplaceTheFileAndLeaveNoTemporaryBehind(t *testing.T) {
	t.Parallel()
	for name, write := range map[string]func(string, []byte) error{"durable": WriteDurable, "unsynced": WriteUnsynced} {
		dir := t.TempDir()
		path := filepath.Join(dir, "record.json")
		for _, want := range []string{"first\n", "second\n"} {
			if err := write(path, []byte(want)); err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			if got, err := os.ReadFile(path); err != nil || string(got) != want {
				t.Fatalf("%s: read %q, %v; want %q", name, got, err, want)
			}
		}
		// A directory where the file goes: the rename fails.
		blocked := filepath.Join(dir, "blocked")
		if err := os.Mkdir(blocked, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := write(blocked, []byte("x")); err == nil {
			t.Fatalf("%s: wrote over a directory", name)
		}
		left, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		if len(left) != 2 {
			t.Errorf("%s: %d entries left, want the file and the directory: %v", name, len(left), left)
		}
	}
}
