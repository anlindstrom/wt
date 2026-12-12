package wtsync

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// runScript runs a sequence editor over list, in dir, as git runs it: the list
// it leaves, and why it refused git's.
func runScript(t *testing.T, dir, script, list string) (edited, refusal string, err error) {
	t.Helper()
	todo, path := filepath.Join(dir, "git-rebase-todo"), filepath.Join(dir, "editor")
	gittestWrite(t, todo, list)
	gittestWrite(t, path, script)
	if out, rerr := exec.Command("sh", path, todo).CombinedOutput(); rerr != nil {
		err = fmt.Errorf("editor: %w\n%s", rerr, out)
	}
	return readIfThere(t, todo), strings.TrimSpace(readIfThere(t, foldsRefused(path))), err
}

func readIfThere(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	return string(b)
}

// stripBothWays is what the script of plainEditorKeeping makes of list, and
// fails where withoutStops does otherwise.
func stripBothWays(t *testing.T, list, keep string) string {
	t.Helper()
	var script strings.Builder
	plainEditorKeeping(&script, keep)
	edited, _, err := runScript(t, t.TempDir(), script.String(), list)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := withoutStops(parseCommands([]byte(list)), keep), linesOf(edited); !slices.Equal(got, want) {
		t.Errorf("withoutStops's list:\n%s\nthe script's:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	return edited
}

// linesOf is the commands of list, less the comments and blank lines that git
// passes over.
func linesOf(list string) (lines []string) {
	for _, c := range parseCommands([]byte(list)) {
		lines = append(lines, c.line)
	}
	return lines
}

// editTodoBothWays is what the script of todoEditor makes of list, or its
// refusal, and fails where todoPlan.applyTo does otherwise. The comments of
// list, which git passes over, are only the script's to keep.
func editTodoBothWays(t *testing.T, p todoPlan, list string) (edited, refusal string) {
	t.Helper()
	dir := t.TempDir()
	p.stack.copy = filepath.Join(dir, "copy")
	var script strings.Builder
	todoEditor(&script, p)
	edited, refusal, err := runScript(t, dir, script.String(), list)
	if (err != nil) != (refusal != "") {
		t.Fatalf("refusal %q, %v", refusal, err)
	}
	lines, goRefusal := p.applyTo(parseCommands([]byte(list)))
	if goRefusal != refusal {
		t.Errorf("applyTo refuses with %q, the script with %q", goRefusal, refusal)
	}
	copied, marker := readIfThere(t, p.stack.copy), strings.TrimSpace(readIfThere(t, filepath.Join(dir, "wt-sync-edit")))
	if refusal != "" {
		if edited != list || copied != "" || marker != "" {
			t.Errorf("the script refused the list and wrote\n%s\ncopy %q, edit marker %q", edited, copied, marker)
		}
		return edited, refusal
	}
	if copied != edited || marker != p.edit {
		t.Errorf("the script's copy:\n%s\nof:\n%s\nedit marker %q, want %q", copied, edited, marker, p.edit)
	}
	if want := linesOf(edited); !slices.Equal(lines, want) {
		t.Errorf("applyTo's list:\n%s\nthe script's:\n%s", strings.Join(lines, "\n"), strings.Join(want, "\n"))
	}
	return edited, ""
}

func TestTodoPlanEditsTheList(t *testing.T) {
	t.Parallel()
	twoLayers := stackMarks{prefix: "refs/m/", top: 2, layerOf: map[string]int{fullA: 1, fullB: 1, fullC: 2, fullD: 2, fullE: 3}}
	withForks := twoLayers
	withForks.forkPrefix, withForks.forks = ForkMapPrefix+"7/", 2
	withForks.forksBelow = map[string]int{fullA: 0, fullB: 1, fullC: 1, fullE: 1}
	move := PartMove{Target: fullA, Part: fullD, Commit: fullE}

	for name, c := range map[string]struct {
		plan       todoPlan
		list, want string
	}{
		"stops end every layer in a break, and the list with tail": {
			todoPlan{stack: twoLayers, stops: true, tail: true, checks: []string{fullB}},
			"pick aaa1111\npick bbb2222\npick eee5555\n",
			"pick aaa1111\npick bbb2222\nbreak\nupdate-ref refs/m/1\nbreak\nupdate-ref refs/m/2\npick eee5555\nbreak\n",
		},
		"a resume's stops go before the markers the list has, less one it still has": {
			todoPlan{stops: true},
			"pick aaa1111\nupdate-ref refs/m/1\npick ccc3333\nbreak\nupdate-ref refs/m/2\n",
			"pick aaa1111\nbreak\nupdate-ref refs/m/1\npick ccc3333\nbreak\nupdate-ref refs/m/2\n",
		},
		"a dropped pick takes its folds with it": {
			todoPlan{liftPlan: liftPlan{drops: []string{fullB}}},
			"pick aaa1111\npick bbb2222\nfixup ccc3333\nsquash ddd4444\npick eee5555\n",
			"pick aaa1111\npick eee5555\n",
		},
		"a fold keeps its option": {
			todoPlan{checks: []string{fullB}},
			"pick aaa1111\nfixup -C bbb2222 # amend! one\n",
			"pick aaa1111\nfixup -C bbb2222 # amend! one\nbreak\n",
		},
		"a fold in no group is not checked": {
			todoPlan{checks: []string{fullB}},
			"fixup bbb2222\npick ccc3333\n",
			"fixup bbb2222\npick ccc3333\n",
		},
		"a command of a person's own ends no check": {
			todoPlan{checks: []string{fullA}},
			"pick aaa1111\nexec true\nreword bbb2222\npick ccc3333\n",
			"pick aaa1111\nexec true\nreword bbb2222\nbreak\npick ccc3333\n",
		},
		"a break the list has does not stand in for a check's": {
			todoPlan{checks: []string{fullA}, final: true},
			"pick aaa1111\nbreak\nfixup bbb2222\npick ccc3333\nbreak\n",
			"pick aaa1111\nbreak\nbreak\nfixup bbb2222\npick ccc3333\nbreak\n",
		},

		"tips check a layer once, at its end": {
			todoPlan{stack: twoLayers, tips: true, checks: []string{fullA, fullB, fullE}},
			"pick aaa1111\nfixup ddd4444\npick bbb2222\npick ccc3333\npick eee5555\n",
			"pick aaa1111\nfixup ddd4444\npick bbb2222\nbreak\nupdate-ref refs/m/1\npick ccc3333\nupdate-ref refs/m/2\npick eee5555\nbreak\n",
		},
		"tips check the layer a resume starts in for a commit already replayed": {
			todoPlan{tips: true, carry: true, checks: []string{fullA}},
			"pick bbb2222\nupdate-ref refs/m/1\npick ccc3333\nupdate-ref refs/m/2\n",
			"pick bbb2222\nbreak\nupdate-ref refs/m/1\npick ccc3333\nupdate-ref refs/m/2\n",
		},
		"targets also check a fold target, by its layer's break where it ends one": {
			todoPlan{stack: twoLayers, tips: true, targets: true, checks: []string{fullA, fullE}},
			"pick aaa1111\nfixup ddd4444\npick bbb2222\npick ccc3333\nfixup eee5555\n",
			"pick aaa1111\nfixup ddd4444\nbreak\npick bbb2222\nbreak\nupdate-ref refs/m/1\npick ccc3333\nfixup eee5555\nbreak\nupdate-ref refs/m/2\n",
		},
		"targets check no group without a commit that calls for it": {
			todoPlan{tips: true, targets: true, checks: []string{fullA}},
			"pick aaa1111\npick bbb2222\nfixup ccc3333\npick ddd4444\n",
			"pick aaa1111\npick bbb2222\nfixup ccc3333\npick ddd4444\nbreak\n",
		},
		"targets check a source with nothing folded into it": {
			todoPlan{tips: true, targets: true, sources: []string{fullA}},
			"pick aaa1111\npick bbb2222\n",
			"pick aaa1111\nbreak\npick bbb2222\nbreak\n",
		},

		"a resume checks the group it starts in": {
			todoPlan{open: true, due: true, checks: []string{fullA}},
			"fixup bbb2222\npick ccc3333\n",
			"fixup bbb2222\nbreak\npick ccc3333\n",
		},
		"a resume checks the group it starts in for a fold still to run": {
			todoPlan{open: true, checks: []string{fullB}},
			"fixup bbb2222\npick ccc3333\n",
			"fixup bbb2222\nbreak\npick ccc3333\n",
		},
		"a resume under targets checks the group it starts in once something is folded": {
			todoPlan{tips: true, targets: true, open: true, due: true, checks: []string{fullA}},
			"fixup bbb2222\npick ccc3333\n",
			"fixup bbb2222\nbreak\npick ccc3333\n",
		},
		"a resume under targets does not check a group with nothing folded into it": {
			todoPlan{tips: true, targets: true, open: true, due: true, checks: []string{fullA}},
			"pick ccc3333\n",
			"pick ccc3333\n",
		},
		"a resume under targets checks the group a fold already run is in": {
			todoPlan{tips: true, targets: true, open: true, due: true, folded: true, checks: []string{fullA}},
			"pick ccc3333\n",
			"break\npick ccc3333\n",
		},

		"a move! commit is folded in behind its part and git's own folds, and checked with them": {
			todoPlan{tips: true, targets: true, moves: []PartMove{move}, checks: []string{fullD}},
			"pick ccc3333\npick aaa1111\nfixup bbb2222\npick eee5555\n",
			"pick ccc3333\npick aaa1111\nfixup bbb2222\nfixup " + fullD + "\nfixup " + fullE + "\nbreak\n",
		},
		"a group of two folds gets one closing line": {
			todoPlan{foldEnd: fullE},
			"pick aaa1111\nfixup bbb2222\npick ccc3333\nfixup ddd4444\nsquash bbb2222\nfixup eee5555 # " + foldEndSubject + "\nexec true\n",
			"pick aaa1111\nfixup bbb2222\npick ccc3333\nfixup ddd4444\nsquash bbb2222\nfixup " + fullE + " # " + foldEndSubject + "\nexec true\n",
		},
		"the folds a resume starts after count for the closing line": {
			todoPlan{foldEnd: fullE, open: true, openFolds: 1},
			"fixup bbb2222\nupdate-ref refs/m/1\npick ccc3333\n",
			"fixup bbb2222\nfixup " + fullE + " # " + foldEndSubject + "\nupdate-ref refs/m/1\npick ccc3333\n",
		},

		"a fork is marked before the first pick above it, the rest before the last stop": {
			todoPlan{stack: withForks, tips: true, checks: []string{fullE}},
			"pick aaa1111\npick bbb2222\npick ccc3333\npick eee5555\n",
			"pick aaa1111\nupdate-ref " + ForkMapPrefix + "7/1\npick bbb2222\nupdate-ref refs/m/1\npick ccc3333\nupdate-ref refs/m/2\n" +
				"pick eee5555\nupdate-ref " + ForkMapPrefix + "7/2\nbreak\n",
		},
		"a fork's marker in the list ends a group and no layer": {
			todoPlan{stops: true, checks: []string{fullA}},
			"pick aaa1111\nupdate-ref " + ForkMapPrefix + "7/1\npick bbb2222\nupdate-ref " + ForkMapPrefix + "7/2\n",
			"pick aaa1111\nbreak\nupdate-ref " + ForkMapPrefix + "7/1\npick bbb2222\nupdate-ref " + ForkMapPrefix + "7/2\n",
		},

		"a list that folds as expected is edited": {
			todoPlan{checks: []string{fullD}, folds: &foldList{after: map[string]string{fullB: fullA, fullD: fullB}, skip: map[string]bool{fullC: true}}},
			"pick aaa1111\nfixup bbb2222\nfixup ccc3333\nfixup ddd4444\npick eee5555\n",
			"pick aaa1111\nfixup bbb2222\nfixup ccc3333\nfixup ddd4444\nbreak\npick eee5555\n",
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got, refusal := editTodoBothWays(t, c.plan, c.list)
			if got != c.want || refusal != "" {
				t.Errorf("list:\n%s\nwant:\n%s\nrefusal %q", got, c.want, refusal)
			}
		})
	}
}

// The script ends the group at the comment, so this is applyTo's alone.
func TestTodoPlanKeepsAGroupTogetherAcrossACommentAndABlankLine(t *testing.T) {
	t.Parallel()
	got, _ := todoPlan{foldEnd: fullE}.applyTo(parseCommands([]byte("pick aaa1111\nfixup bbb2222\n# a note\n\nfixup ccc3333\n")))
	want := []string{"pick aaa1111", "fixup bbb2222", "fixup ccc3333", "fixup " + fullE + " # " + foldEndSubject}
	if !slices.Equal(got, want) {
		t.Errorf("list %q, want %q", got, want)
	}
}

// git hands a list over in full words, and one on disk can have letters.
func TestTodoPlanReadsTheLettersOfAPersonsList(t *testing.T) {
	t.Parallel()
	list := parseCommands([]byte("p aaa1111 one\nf bbb2222\nb\np ccc3333 three\nb\n"))
	got, _ := todoPlan{liftPlan: liftPlan{marks: []string{fullC}}, checks: []string{fullB}, final: true}.applyTo(list)
	want := []string{"p aaa1111 one", "f bbb2222", "break", "break", "break", "edit ccc3333 three", "break"}
	if !slices.Equal(got, want) {
		t.Errorf("list %q, want %q", got, want)
	}
}

func TestTodoPlanRefusesAListThatFoldsOtherwise(t *testing.T) {
	t.Parallel()
	plan := todoPlan{edit: fullA, folds: &foldList{after: map[string]string{fullB: fullA}}}
	for name, c := range map[string]struct{ list, want string }{
		"a fold behind another commit": {"pick aaa1111\npick ccc3333\nfixup bbb2222\n", "bbb2222 " + fullA + " ccc3333"},
		"a fold behind nothing":        {"fixup bbb2222\npick aaa1111\n", "bbb2222 " + fullA + " -"},
		"a fold listed as a pick":      {"pick aaa1111\npick bbb2222\n", "bbb2222 " + fullA + " -"},
		"a fold nothing planned":       {"fixup ccc3333\npick aaa1111\n", "ccc3333 - -"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if _, refusal := editTodoBothWays(t, plan, c.list); refusal != c.want {
				t.Errorf("refusal %q, want %q", refusal, c.want)
			}
		})
	}
}
