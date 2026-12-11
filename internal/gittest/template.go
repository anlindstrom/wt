package gittest

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
)

// templates holds the fixtures a test binary has built once, under the
// directory Isolate made, which its restore removes.
var templates struct {
	sync.Mutex
	dir   string
	byKey map[string]*template
	next  int
}

type template struct {
	once  sync.Once
	dirs  []string // where it was built, each kept as the build left it
	value any
	built bool
	print string // treePrint of dirs as the build left them
}

// Move maps a path in a template's directories to the same path in the
// test's copy of them; any other path comes back as it was.
type Move func(path string) string

// Template is a fixture many tests build the same way, built once in a test
// binary: the first test to ask for key runs build, which is given n empty
// directories and returns what a test needs to know of what it left in them,
// and every test, that first one included, gets directories of its own
// holding a copy. In the copy every path git recorded, a worktree's or a
// remote's, points into the copy, and each checkout's index is refreshed.
// The value is the one build returned, shared by every test: the caller
// copies what a test may change and maps its paths with move.
//
// build leaves no process running and registers no cleanup, and commits no
// path of its directories: a committed path would still name the template.
// A test that writes to the template itself, through a path it did not map,
// fails the test binary when Isolate's restore runs.
//
// A key naming a path under the temporary directory, as a declaration with
// a test's log in it does, is one test's: build runs in that test's own
// directories and nothing is kept.
func Template[V any](t testing.TB, key string, n int, build func(dirs []string) V) (value V, dirs []string, move Move) {
	t.Helper()
	if namesATemporaryPath(key) {
		dirs = testDirs(t, n)
		return build(dirs), dirs, func(path string) string { return path }
	}
	templates.Lock()
	if templates.dir == "" {
		templates.Unlock()
		t.Fatal("gittest.Template: call gittest.Isolate from TestMain first")
	}
	tpl := templates.byKey[key]
	if tpl == nil {
		tpl = &template{}
		templates.byKey[key] = tpl
		templates.next++
		for i := 0; i < n; i++ {
			tpl.dirs = append(tpl.dirs, filepath.Join(templates.dir, fmt.Sprint(templates.next), fmt.Sprint(i)))
		}
	}
	templates.Unlock()
	tpl.once.Do(func() {
		for _, dir := range tpl.dirs {
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		tpl.value = build(tpl.dirs)
		tpl.print = treePrint(tpl.dirs)
		tpl.built = true
	})
	if !tpl.built {
		t.Fatalf("gittest.Template: %q was not built: the test that built it failed", key)
	}
	value, ok := tpl.value.(V)
	if !ok {
		t.Fatalf("gittest.Template: %q is a %T in one place and a %T in another", key, tpl.value, value)
	}
	dirs = testDirs(t, len(tpl.dirs))
	move = func(path string) string {
		for i, from := range tpl.dirs {
			if rel, err := filepath.Rel(from, path); err == nil && filepath.IsLocal(rel) {
				return filepath.Join(dirs[i], rel)
			}
		}
		return path
	}
	var checkouts []string
	for i, from := range tpl.dirs {
		found, err := copyTree(from, dirs[i], tpl.dirs, dirs)
		if err != nil {
			t.Fatalf("gittest.Template: copying %q: %v", key, err)
		}
		checkouts = append(checkouts, found...)
	}
	for _, checkout := range checkouts {
		Git(t, checkout, "status", "--porcelain")
	}
	return value, dirs, move
}

// testDirs are n empty directories of the test's own, removed when it ends.
func testDirs(t testing.TB, n int) (dirs []string) {
	t.Helper()
	for range n {
		// Not t.TempDir: its name carries the test's, and a subtest's can
		// hold a #, which ends the value of a git config line a copy
		// writes the path into.
		dir, err := os.MkdirTemp("", "wt-copy-")
		if err != nil {
			t.Fatal(err)
		}
		if dir, err = filepath.EvalSymlinks(dir); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := os.RemoveAll(dir); err != nil {
				t.Errorf("gittest.Template: removing the test's directory: %v", err)
			}
		})
		dirs = append(dirs, dir)
	}
	return dirs
}

// namesATemporaryPath reports whether key holds a path under the temporary
// directory, by either of its names where that is a link.
func namesATemporaryPath(key string) bool {
	root := filepath.Clean(os.TempDir())
	return strings.Contains(key, root+string(filepath.Separator)) ||
		strings.Contains(key, realPath(root)+string(filepath.Separator))
}

// writtenTemplates are the keys of the templates that are no longer as their
// build left them: a test wrote to one through a path it did not map with
// move, and every later copy carries what it wrote.
func writtenTemplates() (keys []string) {
	templates.Lock()
	defer templates.Unlock()
	for key, tpl := range templates.byKey {
		if tpl.built && treePrint(tpl.dirs) != tpl.print {
			keys = append(keys, key)
		}
	}
	slices.Sort(keys)
	return keys
}

// treePrint is one value for everything under dirs: each entry's path, mode,
// size and time of change, and a link's target.
func treePrint(dirs []string) string {
	h := sha256.New()
	for _, dir := range dirs {
		_ = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				fmt.Fprintln(h, path, err)
				return nil
			}
			info, err := d.Info()
			if err != nil {
				fmt.Fprintln(h, path, err)
				return nil
			}
			link, _ := os.Readlink(path)
			fmt.Fprintln(h, path, info.Mode(), info.Size(), info.ModTime().UnixNano(), link)
			return nil
		})
	}
	return fmt.Sprintf("%x", h.Sum(nil))
}

// copyTree copies the directory from to the existing directory to, with every
// path of olds in a file or a link replaced by the same path in news. It
// returns the checkouts it copied: each directory with a .git.
func copyTree(from, to string, olds, news []string) (checkouts []string, err error) {
	replace := func(content []byte) []byte {
		for i, old := range olds {
			content = bytes.ReplaceAll(content, []byte(old), []byte(news[i]))
		}
		return content
	}
	err = filepath.WalkDir(from, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(from, path)
		if rel == "." {
			return nil
		}
		target := filepath.Join(to, rel)
		if d.Name() == ".git" {
			checkouts = append(checkouts, filepath.Dir(target))
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		switch {
		case d.IsDir():
			return os.Mkdir(target, info.Mode().Perm())
		case d.Type()&fs.ModeSymlink != 0:
			link, err := os.Readlink(path)
			if err != nil {
				return err
			}
			return os.Symlink(string(replace([]byte(link))), target)
		}
		content, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		return os.WriteFile(target, replace(content), info.Mode().Perm())
	})
	return checkouts, err
}
