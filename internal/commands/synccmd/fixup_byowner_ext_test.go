package synccmd_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/anlindstrom/wt/internal/commands/kit"
	"github.com/anlindstrom/wt/internal/commands/synccmd"
	"github.com/anlindstrom/wt/internal/commands/synccmd/synccmdtest"
	"github.com/anlindstrom/wt/internal/commands/testkit"
	"github.com/anlindstrom/wt/internal/gittest"
	"github.com/anlindstrom/wt/internal/wtsync"
)

type byOwnerJSON struct {
	ByOwner bool    `json:"byOwner"`
	DryRun  bool    `json:"dryRun"`
	Tip     *string `json:"tip"`
	Head    *string `json:"head"`
	Commits []struct {
		SHA     *string   `json:"sha"`
		Subject string    `json:"subject"`
		Target  commitRef `json:"target"`
		Hunks   []struct {
			Path string    `json:"path"`
			Old  *spanJSON `json:"old"`
			New  *spanJSON `json:"new"`
		} `json:"hunks"`
		Fold struct {
			Verdict string  `json:"verdict"`
			Why     *string `json:"why"`
		} `json:"fold"`
	} `json:"commits"`
	Unassigned []struct {
		Path   string      `json:"path"`
		Old    *spanJSON   `json:"old"`
		New    *spanJSON   `json:"new"`
		Reason string      `json:"reason"`
		Owners []commitRef `json:"owners"`
		Why    *string     `json:"why"`
	} `json:"unassigned"`
	Refusal *string `json:"refusal"`
}

func byOwner(t *testing.T, ctx *kit.Context, dryRun bool, paths ...string) (byOwnerJSON, error) {
	t.Helper()
	var out bytes.Buffer
	err := synccmd.SyncFixup(ctx, synccmd.FixupOptions{ByOwner: true, Paths: paths, DryRun: dryRun, JSON: true}, &out)
	testkit.ValidateJSON(t, "sync-fixup", out.Bytes())
	var res byOwnerJSON
	if jerr := json.Unmarshal(out.Bytes(), &res); jerr != nil {
		t.Fatalf("%v\n%s", jerr, out.String())
	}
	if !res.ByOwner || res.DryRun != dryRun {
		t.Errorf("byOwner %v dryRun %v", res.ByOwner, res.DryRun)
	}
	return res, err
}

func span(s *spanJSON) string {
	if s == nil {
		return "-"
	}
	return fmt.Sprintf("%d,%d", s.From, s.To)
}

// commitsOf is each fixup as "layer subject verdict path old>new...".
func commitsOf(res byOwnerJSON) []string {
	var out []string
	for _, c := range res.Commits {
		s := c.Target.Layer + " " + c.Subject + " " + c.Fold.Verdict
		for _, h := range c.Hunks {
			s += fmt.Sprintf(" %s %s>%s", h.Path, span(h.Old), span(h.New))
		}
		out = append(out, s)
	}
	return out
}

// leftOf is each change left as "reason path old>new".
func leftOf(res byOwnerJSON) []string {
	var out []string
	for _, u := range res.Unassigned {
		out = append(out, fmt.Sprintf("%s %s %s>%s", u.Reason, u.Path, span(u.Old), span(u.New)))
	}
	return out
}

// genFile is eight lines of one layer's generated file, with those of changed
// rewritten.
func genFile(name string, changed map[int]string) string {
	var b strings.Builder
	for n := 1; n <= 8; n++ {
		line, ok := changed[n]
		if !ok {
			line = fmt.Sprintf("%s%d", name, n)
		}
		b.WriteString(line + "\n")
	}
	return b.String()
}

// genLine is a line on tmp/own whose three layers l1, l2 and the top each add
// one generated file, gen/<layer>.txt. base.txt is trunk's.
func genLine(t *testing.T, yaml string) (ctx *kit.Context, main, tmp string) {
	t.Helper()
	_, main = synccmdtest.OpenLine(t, func(main, wtDir string) {
		commit := func(file, content, msg string) {
			gittest.WriteFile(t, filepath.Join(main, file), content)
			gittest.Git(t, main, "add", "-A")
			gittest.Git(t, main, "commit", "-q", "--no-verify", "-m", msg)
		}
		if yaml != "" {
			gittest.WriteFile(t, filepath.Join(main, ".wt-sync.yaml"), yaml)
		}
		commit("base.txt", "t1\nt2\nt3\nt4\n", "base")
		gittest.Git(t, main, "checkout", "-q", "-b", ownTmp)
		commit("gen/l1.txt", genFile("l1", nil), "feat: one")
		gittest.Git(t, main, "branch", "l1")
		commit("gen/l2.txt", genFile("l2", nil), "feat: two")
		gittest.Git(t, main, "branch", "l2")
		commit("gen/l3.txt", genFile("l3", nil), "feat: three")
		gittest.Git(t, main, "checkout", "-q", "main")
		gittest.Git(t, main, "remote", "add", "origin", main)
		gittest.Git(t, main, "fetch", "-q", "origin")
		tmp = filepath.Join(wtDir, "tmp_own")
		gittest.Git(t, main, "worktree", "add", "-q", tmp, ownTmp)
	})
	return openAt(t, tmp), main, tmp
}

func driftGen(t *testing.T, tmp string) {
	t.Helper()
	for _, l := range []string{"l1", "l2", "l3"} {
		testkit.WriteFile(t, tmp, "gen/"+l+".txt", genFile(l, map[int]string{4: l + " regenerated"}))
	}
}

// A change over three layers' generated files is three fixups, of which the
// dry run says the same and writes nothing, and the real fold puts each in its
// layer. A per-layer step over the files leaves the verdict untold.
func TestSyncFixupByOwnerPutsEachLayersChangeInItsLayer(t *testing.T) {
	t.Parallel()
	skipShort(t)
	step := "defer:\n  - run: 'true'\n    paths: [gen/**]\n    each: layer\n    fold: owner\n    commit: \"chore: regenerate\"\n"
	for _, tc := range []struct{ name, yaml, verdict string }{
		{"folds", synccmdtest.StackYAML, "folds"},
		{"a per-layer step", synccmdtest.StackYAML + step, "cannot-tell"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx, main, tmp := genLine(t, tc.yaml)
			testkit.WriteFile(t, main, "base.txt", "staged in the main checkout\n")
			testkit.GitIn(t, main, "add", "base.txt")
			driftGen(t, tmp)
			mainIndex := testkit.GitOut(t, main, "ls-files", "--stage")
			before, old := snapshot(t, tmp), testkit.GitOut(t, tmp, "rev-parse", "HEAD")
			look, err := byOwner(t, ctx, true)
			if err != nil || look.Head != nil || len(look.Commits) != 3 || look.Commits[0].SHA != nil {
				t.Fatalf("dry run: %v %+v", err, look)
			}
			if after := snapshot(t, tmp); after != before {
				t.Fatalf("the dry run changed\n%s\ninto\n%s", before, after)
			}
			got, err := byOwner(t, ctx, false)
			if err != nil || len(got.Unassigned) != 0 || got.Refusal != nil {
				t.Fatalf("%v %+v", err, got)
			}
			var want []string
			for _, c := range [][3]string{{"l1", "one", "l1"}, {"l2", "two", "l2"}, {ownTmp, "three", "l3"}} {
				want = append(want, fmt.Sprintf("%s fixup! feat: %s %s gen/%s.txt 4,4>4,4", c[0], c[1], tc.verdict, c[2]))
			}
			if !slices.Equal(commitsOf(got), want) || !slices.Equal(commitsOf(look), want) {
				t.Errorf("committed %q\ndry run %q\nwant %q", commitsOf(got), commitsOf(look), want)
			}
			head := testkit.GitOut(t, tmp, "rev-parse", "HEAD")
			if got.Head == nil || *got.Head != head || *got.Tip != old || *got.Commits[2].SHA != head ||
				testkit.GitOut(t, tmp, "rev-parse", "HEAD~3") != old || *got.Commits[0].SHA != testkit.GitOut(t, tmp, "rev-parse", "HEAD~2") {
				t.Errorf("head %s tip %s: %+v", head, old, got)
			}
			if status := testkit.GitOut(t, tmp, "status", "--porcelain"); status != "" {
				t.Errorf("left %q", status)
			}
			if now := testkit.GitOut(t, main, "ls-files", "--stage"); now != mainIndex {
				t.Errorf("the main checkout's index changed:\n%s", now)
			}
			testkit.GitIn(t, main, "reset", "-q", "--hard")
			opts := synccmdtest.NoAgents()
			opts.Probes = synccmdtest.DockerUp()
			opts.Stack = &synccmd.StackOptions{Autosquash: true}
			if _, human, err := synccmdtest.StackRun(t, openAt(t, main), ownTmp, opts); err != nil {
				t.Fatalf("%v\n%s", err, human)
			}
			for i, l := range []string{"l1", "l2", "l3"} {
				branch := []string{"l1", "l2", ownTmp}[i]
				if c := testkit.GitOut(t, main, "show", branch+":gen/"+l+".txt"); !strings.Contains(c, l+" regenerated") {
					t.Errorf("%s lacks the change:\n%s", branch, c)
				}
				if s := testkit.GitOut(t, main, "log", "-1", "--format=%s", branch); strings.HasPrefix(s, "fixup!") {
					t.Errorf("%s ends in %q", branch, s)
				}
			}
		})
	}
}

// In one file, hunks with an owner are committed to it exactly. A hunk over
// two commits' lines, an insertion between them, one of trunk's lines and one
// whose context a later commit carries are left as they are.
func TestSyncFixupByOwnerCommitsOnlyHunksWithOneOwner(t *testing.T) {
	t.Parallel()
	skipShort(t)
	// Lines 1 and 2 are trunk's, 3 to 26 "feat: one"'s, of which "feat: two"
	// rewrites 12 to 15, 20 and 21.
	one := []string{"trunk1", "trunk2"}
	for n := 3; n <= 26; n++ {
		one = append(one, fmt.Sprintf("one%d", n))
	}
	two := slices.Clone(one)
	for _, n := range []int{12, 13, 14, 15, 20, 21} {
		two[n-1] = fmt.Sprintf("two%d", n)
	}
	text := func(lines []string) string { return strings.Join(lines, "\n") + "\n" }
	var tmp string
	synccmdtest.OpenLine(t, func(main, wtDir string) {
		commit := func(content, msg string) {
			gittest.WriteFile(t, filepath.Join(main, "f.txt"), content)
			gittest.Git(t, main, "add", "-A")
			gittest.Git(t, main, "commit", "-q", "--no-verify", "-m", msg)
		}
		gittest.WriteFile(t, filepath.Join(main, ".wt-sync.yaml"), synccmdtest.StackYAML)
		commit(text(one[:2]), "base")
		gittest.Git(t, main, "checkout", "-q", "-b", ownTmp)
		commit(text(one), "feat: one")
		gittest.Git(t, main, "branch", "l1")
		commit(text(two), "feat: two")
		gittest.Git(t, main, "branch", "l2")
		gittest.Git(t, main, "checkout", "-q", "main")
		gittest.Git(t, main, "remote", "add", "origin", main)
		gittest.Git(t, main, "fetch", "-q", "origin")
		tmp = filepath.Join(wtDir, "tmp_own")
		gittest.Git(t, main, "worktree", "add", "-q", tmp, ownTmp)
	})
	edit := func(lines []string, numbers ...int) []string {
		out := slices.Clone(lines)
		for _, n := range numbers {
			out[n-1] = fmt.Sprintf("edit%d", n)
		}
		return out
	}
	worktree := edit(two, 2, 5, 11, 13, 15, 16)
	worktree = append(slices.Insert(worktree, 21, "between"), "appended")
	testkit.WriteFile(t, tmp, "f.txt", text(worktree))
	got, err := byOwner(t, openAt(t, tmp), false)
	if err != nil {
		t.Fatalf("%v %+v", err, got)
	}
	if c, want := commitsOf(got), []string{
		"l1 fixup! feat: one folds f.txt 5,5>5,5 f.txt ->28,28",
		"l2 fixup! feat: two folds f.txt 13,13>13,13",
	}; !slices.Equal(c, want) {
		t.Errorf("committed %q, want %q", c, want)
	}
	if l, want := leftOf(got), []string{
		"unowned f.txt 2,2>2,2", "does-not-fold f.txt 11,11>11,11", "mixed f.txt 15,16>15,16", "mixed f.txt ->22,22",
	}; !slices.Equal(l, want) {
		t.Errorf("left %q, want %q", l, want)
	}
	if u := got.Unassigned; len(u) == 4 && (u[1].Why == nil || !strings.Contains(*u[1].Why, `"feat: two"`) || len(u[2].Owners) != 2 ||
		len(u[0].Owners) != 0) {
		t.Errorf("%+v", u)
	}
	first := append(edit(two, 5), "appended")
	for rev, want := range map[string]string{"HEAD~1": text(first), "HEAD": text(edit(first, 13))} {
		if c := testkit.GitOut(t, tmp, "show", rev+":f.txt"); c+"\n" != want {
			t.Errorf("%s holds\n%s", rev, c)
		}
	}
	if now := read(t, filepath.Join(tmp, "f.txt")); now != text(worktree) {
		t.Errorf("the worktree changed:\n%s", now)
	}
}

// What has no lines to own is left, each with its reason, and when that is all
// there is nothing is committed; with no change at all there is nothing either.
func TestSyncFixupByOwnerLeavesWhatHasNoOwnedLines(t *testing.T) {
	t.Parallel()
	skipShort(t)
	_, _, tmp := genLine(t, synccmdtest.StackYAML)
	testkit.WriteFile(t, tmp, "bin.dat", "a\x00b\n")
	testkit.GitIn(t, tmp, "add", "-A")
	testkit.GitIn(t, tmp, "commit", "-q", "--no-verify", "-m", "feat: binary")
	ctx := openAt(t, filepath.Join(tmp, "gen"))
	refused := func(want string, res byOwnerJSON, err error) {
		t.Helper()
		if err == nil || res.Head != nil || len(res.Commits) != 0 || res.Refusal == nil || !strings.Contains(*res.Refusal, want) {
			t.Errorf("%v %+v, want a refusal saying %q", err, res, want)
		}
	}
	res, err := byOwner(t, ctx, false)
	refused("nothing to commit", res, err)

	testkit.WriteFile(t, tmp, "bin.dat", "a\x00c\n")
	if err := os.Chmod(filepath.Join(tmp, "gen/l1.txt"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(tmp, "gen/l2.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(tmp, "gen/l3.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("l1.txt", filepath.Join(tmp, "gen/l3.txt")); err != nil {
		t.Fatal(err)
	}
	testkit.WriteFile(t, tmp, "gen/untracked.txt", "u\n")
	testkit.WriteFile(t, tmp, "intent.txt", "i\n")
	testkit.GitIn(t, tmp, "add", "--intent-to-add", "intent.txt")
	before := snapshot(t, tmp)
	for _, dry := range []bool{true, false} {
		// Without a path an untracked file is not listed.
		res, err := byOwner(t, ctx, dry)
		refused("no change has an owner on the line", res, err)
		want := []string{"binary bin.dat ->-", "mode gen/l1.txt ->-", "deleted-file gen/l2.txt ->-", "type gen/l3.txt ->-", "new-file intent.txt ->-"}
		if got := leftOf(res); !slices.Equal(got, want) {
			t.Errorf("dry %v: left %q, want %q", dry, got, want)
		}
		// A path is read from the caller's directory, and names the untracked
		// files under it.
		res, err = byOwner(t, ctx, dry, "untracked.txt", "l2.txt")
		refused("no change has an owner on the line", res, err)
		if got := leftOf(res); !slices.Equal(got, []string{"deleted-file gen/l2.txt ->-", "new-file gen/untracked.txt ->-"}) {
			t.Errorf("dry %v: named paths left %q", dry, got)
		}
	}
	if after := snapshot(t, tmp); after != before {
		t.Errorf("changed\n%s\ninto\n%s", before, after)
	}
}

// A path limits what is committed, and a mode change stays beside the content
// committed from the same file.
func TestSyncFixupByOwnerCommitsOnlyThePathsNamed(t *testing.T) {
	t.Parallel()
	skipShort(t)
	_, _, tmp := genLine(t, synccmdtest.StackYAML)
	driftGen(t, tmp)
	if err := os.Chmod(filepath.Join(tmp, "gen/l2.txt"), 0o755); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	opts := synccmd.FixupOptions{ByOwner: true, Paths: []string{"l2.txt"}}
	if err := synccmd.SyncFixup(openAt(t, filepath.Join(tmp, "gen")), opts, &out); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	for _, want := range []string{"committed ", "fixup! feat: two", "gen/l2.txt:4", "folds", "left in the worktree", "mode", "wt sync rebase"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("lacks %q:\n%s", want, out.String())
		}
	}
	if got := testkit.GitOut(t, tmp, "diff-tree", "--no-commit-id", "-r", "--raw", "HEAD"); !strings.Contains(got, ":100644 100644") || !strings.Contains(got, "gen/l2.txt") || strings.Contains(got, "\n") {
		t.Errorf("committed %q", got)
	}
	if got := testkit.GitOut(t, tmp, "status", "--porcelain"); got != " M gen/l1.txt\n M gen/l2.txt\n M gen/l3.txt" {
		t.Errorf("status %q", got)
	}
}

// What the run cannot do safely is refused, dry run or not, with nothing
// changed.
func TestSyncFixupByOwnerRefusals(t *testing.T) {
	t.Parallel()
	skipShort(t)
	for _, tc := range []struct {
		name, want string
		make       func(t *testing.T, dir string)
	}{
		{"a staged change", "gen/l2.txt", func(t *testing.T, dir string) {
			testkit.GitIn(t, dir, "add", "gen/l2.txt")
		}},
		{"a merge", "a merge", func(t *testing.T, dir string) {
			gittest.WriteFile(t, testkit.GitOut(t, dir, "rev-parse", "--path-format=absolute", "--git-path", "MERGE_HEAD"),
				testkit.GitOut(t, dir, "rev-parse", "HEAD~1")+"\n")
		}},
		{"another git's index lock", "index.lock", func(t *testing.T, dir string) {
			gittest.WriteFile(t, testkit.GitOut(t, dir, "rev-parse", "--path-format=absolute", "--git-path", "index.lock"), "")
		}},
		{"a run's lock", "locked", func(t *testing.T, dir string) { holdLock(t, dir) }},
		{"no branch", "no branch checked out", func(t *testing.T, dir string) {
			testkit.GitIn(t, dir, "checkout", "-q", "--detach")
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, _, tmp := genLine(t, synccmdtest.StackYAML)
			driftGen(t, tmp)
			tc.make(t, tmp)
			ctx := openAt(t, tmp)
			head := testkit.GitOut(t, tmp, "rev-parse", "HEAD")
			index := testkit.GitOut(t, tmp, "ls-files", "--stage")
			diff := testkit.GitOut(t, tmp, "diff")
			for _, dry := range []bool{true, false} {
				got, err := byOwner(t, ctx, dry)
				if err == nil || len(got.Commits) != 0 || got.Refusal == nil || !strings.Contains(*got.Refusal, tc.want) {
					t.Errorf("dry %v: %v %+v, want a refusal saying %q", dry, err, got.Refusal, tc.want)
				}
			}
			if testkit.GitOut(t, tmp, "rev-parse", "HEAD") != head || testkit.GitOut(t, tmp, "ls-files", "--stage") != index ||
				testkit.GitOut(t, tmp, "diff") != diff {
				t.Error("a refusal changed the worktree")
			}
		})
	}
}

// A commit, a staged change or a branch git will not move, met while the
// commits are built or the branch moves, is refused with the index as the
// other writer left it, or as it was.
func TestSyncFixupByOwnerRefusesACompetingWriter(t *testing.T) {
	t.Parallel()
	skipShort(t)
	for _, tc := range []struct{ name, signing, hook, want, status string }{
		{"a commit meanwhile", "git -c commit.gpgsign=false commit -q --no-verify --allow-empty -m meanwhile", "",
			"moved", " M gen/l1.txt\n M gen/l2.txt\n M gen/l3.txt"},
		{"a staged change meanwhile", "git add gen/l1.txt", "", "index", "M  gen/l1.txt\n M gen/l2.txt\n M gen/l3.txt"},
		// The marked file is out of status's sight, and stays so.
		{"a mark set meanwhile", "git update-index --skip-worktree gen/l1.txt", "", "mark", " M gen/l2.txt\n M gen/l3.txt"},
		{"a branch git will not move", "", "test \"$1\" != prepared", "nothing is committed", " M gen/l1.txt\n M gen/l2.txt\n M gen/l3.txt"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx, main, tmp := genLine(t, synccmdtest.StackYAML)
			driftGen(t, tmp)
			if tc.signing != "" {
				signer := filepath.Join(t.TempDir(), "gpg")
				once := filepath.Join(t.TempDir(), "once")
				gittest.WriteExecutable(t, signer, "#!/bin/sh\ncase \"$*\" in *--verify*) ;; *) test -e '"+once+"' || { touch '"+once+"'; "+
					tc.signing+" >/dev/null; };; esac\n"+fakeSigner+"\n")
				testkit.GitIn(t, main, "config", "gpg.program", signer)
				testkit.GitIn(t, main, "config", "commit.gpgsign", "true")
			}
			if tc.hook != "" {
				gittest.WriteExecutable(t, filepath.Join(main, ".git", "hooks", "reference-transaction"), "#!/bin/sh\n"+tc.hook+"\n")
			}
			got, err := byOwner(t, ctx, false)
			if err == nil || got.Head != nil || len(got.Commits) != 0 || got.Refusal == nil || !strings.Contains(*got.Refusal, tc.want) {
				t.Errorf("%v %+v, want a refusal saying %q", err, got, tc.want)
			}
			if s := testkit.GitOut(t, tmp, "log", "-1", "--format=%s"); strings.HasPrefix(s, "fixup!") {
				t.Errorf("committed %q", s)
			}
			if got := testkit.GitOut(t, tmp, "status", "--porcelain"); got != tc.status {
				t.Errorf("status %q, want %q", got, tc.status)
			}
			if lock := testkit.GitOut(t, tmp, "rev-parse", "--path-format=absolute", "--git-path", "index.lock"); exists(lock) {
				t.Errorf("%s is left", lock)
			}
		})
	}
}

// commit.gpgSign signs every fixup.
func TestSyncFixupByOwnerSignsEveryCommit(t *testing.T) {
	t.Parallel()
	skipShort(t)
	ctx, main, tmp := genLine(t, synccmdtest.StackYAML)
	driftGen(t, tmp)
	signer := filepath.Join(t.TempDir(), "gpg")
	gittest.WriteExecutable(t, signer, "#!/bin/sh\n"+fakeSigner+"\n")
	testkit.GitIn(t, main, "config", "gpg.program", signer)
	testkit.GitIn(t, main, "config", "commit.gpgsign", "true")
	if got, err := byOwner(t, ctx, false); err != nil {
		t.Fatalf("%v %+v", err, got)
	}
	for _, rev := range []string{"HEAD", "HEAD~1", "HEAD~2"} {
		if !strings.Contains(testkit.GitOut(t, tmp, "cat-file", "commit", rev), "gpgsig ") {
			t.Errorf("%s is unsigned", rev)
		}
	}
}

// Between the index's write and the branch's move, a signal waits until both
// are done; a kill leaves the branch where it was with the changes staged, the
// worktree untouched and git's index lock: with that removed, git reset puts
// the index back and the command runs again.
func TestSyncFixupByOwnerInterruptedWhilePublishing(t *testing.T) {
	t.Parallel()
	skipShort(t)
	for _, tc := range []struct {
		name   string
		signal syscall.Signal
	}{{"interrupt", syscall.SIGINT}, {"kill", syscall.SIGKILL}} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if os.Getenv(testkit.InterruptChild) == "" {
				out, status := testkit.InterruptedChild(t)
				_, rest, found := strings.Cut(out, "FIXTURE ")
				if !found {
					t.Fatalf("status %d:\n%s", status, out)
				}
				line, _, _ := strings.Cut(rest, "\n")
				tmp, old, _ := strings.Cut(line, " ")
				head := testkit.GitOut(t, tmp, "rev-parse", "HEAD")
				porcelain := testkit.GitOut(t, tmp, "status", "--porcelain")
				lock := testkit.GitOut(t, tmp, "rev-parse", "--path-format=absolute", "--git-path", "index.lock")
				if exists(lock) != (tc.signal == syscall.SIGKILL) {
					t.Errorf("%s: left %v", lock, exists(lock))
				}
				if tc.signal == syscall.SIGINT {
					if status != 0 || porcelain != "" || testkit.GitOut(t, tmp, "rev-parse", "HEAD~3") != old {
						t.Errorf("status %d, %q, HEAD %s:\n%s", status, porcelain, head, out)
					}
					return
				}
				if status == 0 || head != old || porcelain != "M  gen/l1.txt\nM  gen/l2.txt\nM  gen/l3.txt" {
					t.Errorf("status %d, %q, HEAD %s was %s:\n%s", status, porcelain, head, old, out)
				}
				ctx := openAt(t, tmp)
				if got, err := byOwner(t, ctx, false); err == nil || got.Refusal == nil || !strings.Contains(*got.Refusal, "index.lock") {
					t.Errorf("with the index still locked: %v %+v", err, got)
				}
				if err := os.Remove(lock); err != nil {
					t.Fatal(err)
				}
				testkit.GitIn(t, tmp, "reset", "-q")
				if got := read(t, filepath.Join(tmp, "gen/l2.txt")); !strings.Contains(got, "l2 regenerated") ||
					testkit.GitOut(t, tmp, "status", "--porcelain") != " M gen/l1.txt\n M gen/l2.txt\n M gen/l3.txt" {
					t.Errorf("after the reset: %q", testkit.GitOut(t, tmp, "status", "--porcelain"))
				}
				// The dead run's own lock does not keep the next one out.
				look, err := byOwner(t, ctx, true)
				if err != nil || len(look.Commits) != 3 {
					t.Fatalf("the dry run again: %v %+v", err, look)
				}
				got, err := byOwner(t, ctx, false)
				if err != nil || len(got.Commits) != 3 || got.Commits[0].Fold.Verdict != look.Commits[0].Fold.Verdict ||
					testkit.GitOut(t, tmp, "rev-parse", "HEAD~3") != old {
					t.Errorf("the run again: %v %+v", err, got)
				}
				return
			}
			// The parent reads the repository after this process is gone, so
			// it is not under a directory the test removes.
			ctx, main, tmp := genLine(t, synccmdtest.StackYAML)
			driftGen(t, tmp)
			// The hook runs inside the branch's move. It signals wt, waits
			// for the signal to land, and then lets the move go on, or not.
			last := "sleep 1"
			if tc.signal == syscall.SIGKILL {
				last = "exit 1"
			}
			gittest.WriteExecutable(t, filepath.Join(main, ".git", "hooks", "reference-transaction"),
				fmt.Sprintf("#!/bin/sh\ntest \"$1\" = prepared || exit 0\nrm \"$0\"\nkill -%d %d\n%s\n", int(tc.signal), os.Getpid(), last))
			fmt.Printf("FIXTURE %s %s\n", tmp, testkit.GitOut(t, tmp, "rev-parse", "HEAD"))
			if err := synccmd.SyncFixup(ctx, synccmd.FixupOptions{ByOwner: true, JSON: true}, os.Stdout); err != nil {
				t.Fatal(err)
			}
			// Without the test's cleanup, which would remove the repository.
			os.Exit(0)
		})
	}
}

// A line a fixup owns is its target's, down to a lost final newline; an owner
// no subject selects keeps its change; and nothing is said to fold on a line
// the run would refuse, or one whose folds a new commit may re-aim.
func TestSyncFixupByOwnerOnLinesThatNeedCare(t *testing.T) {
	t.Parallel()
	skipShort(t)
	commit := func(t *testing.T, dir, file, content, msg string) string {
		t.Helper()
		testkit.WriteFile(t, dir, file, content)
		testkit.GitIn(t, dir, "add", "-A")
		testkit.GitIn(t, dir, "commit", "-q", "--no-verify", "-m", msg)
		return testkit.GitOut(t, dir, "rev-parse", "HEAD")
	}
	t.Run("a fixup's line", func(t *testing.T) {
		t.Parallel()
		ctx, _, tmp := genLine(t, synccmdtest.StackYAML)
		commit(t, tmp, "gen/l1.txt", genFile("l1", map[int]string{8: "fixed"}), "fixup! feat: one")
		want := strings.TrimSuffix(genFile("l1", map[int]string{8: "again"}), "\n")
		testkit.WriteFile(t, tmp, "gen/l1.txt", want)
		got, err := byOwner(t, ctx, false)
		if c := commitsOf(got); err != nil || !slices.Equal(c, []string{"l1 fixup! feat: one folds gen/l1.txt 8,8>8,8"}) {
			t.Errorf("%v %q", err, c)
		}
		if status := testkit.GitOut(t, tmp, "status", "--porcelain"); status != "" {
			t.Errorf("status %q", status)
		}
	})
	t.Run("no declaration", func(t *testing.T) {
		t.Parallel()
		ctx, _, tmp := genLine(t, "")
		driftGen(t, tmp)
		got, err := byOwner(t, ctx, false)
		if err != nil || len(got.Commits) != 3 {
			t.Fatalf("%v %+v", err, got)
		}
		for _, c := range got.Commits {
			if c.Fold.Verdict != "cannot-tell" || c.Fold.Why == nil || !strings.Contains(*c.Fold.Why, "would refuse") {
				t.Errorf("%+v", c.Fold)
			}
		}
	})
	t.Run("a fold named by a revision", func(t *testing.T) {
		t.Parallel()
		ctx, _, tmp := genLine(t, synccmdtest.StackYAML)
		// As the tip, HEAD~3 is "feat: one"; one commit further it is another.
		commit(t, tmp, "gen/l1.txt", genFile("l1", map[int]string{8: "fixed"}), "fixup! HEAD~3")
		testkit.WriteFile(t, tmp, "gen/l1.txt", genFile("l1", map[int]string{8: "again"}))
		testkit.WriteFile(t, tmp, "gen/l2.txt", genFile("l2", map[int]string{4: "new"}))
		got, err := byOwner(t, ctx, false)
		if err != nil || len(got.Commits) != 1 || got.Commits[0].Target.Subject != "feat: two" ||
			got.Commits[0].Fold.Why == nil || !strings.Contains(*got.Commits[0].Fold.Why, "HEAD~3") {
			t.Errorf("%v %+v", err, got)
		}
		if l := leftOf(got); !slices.Equal(l, []string{"moving-fold gen/l1.txt 8,8>8,8"}) {
			t.Errorf("left %q", l)
		}
	})
	t.Run("a fold named by a branch", func(t *testing.T) {
		t.Parallel()
		for rev, moves := range map[string]bool{"l1": false, ownTmp + "~3": true} {
			ctx, _, tmp := genLine(t, synccmdtest.StackYAML)
			commit(t, tmp, "gen/l1.txt", genFile("l1", map[int]string{8: "fixed"}), "fixup! "+rev)
			testkit.WriteFile(t, tmp, "gen/l1.txt", genFile("l1", map[int]string{8: "again"}))
			got, err := byOwner(t, ctx, true)
			if moves {
				if err == nil || !slices.Equal(leftOf(got), []string{"moving-fold gen/l1.txt 8,8>8,8"}) {
					t.Errorf("%s: %v %q %q", rev, err, commitsOf(got), leftOf(got))
				}
			} else if err != nil || !slices.Equal(commitsOf(got), []string{"l1 fixup! feat: one folds gen/l1.txt 8,8>8,8"}) {
				t.Errorf("%s: %v %q %q", rev, err, commitsOf(got), leftOf(got))
			}
		}
	})
	t.Run("no subject", func(t *testing.T) {
		t.Parallel()
		ctx, _, tmp := genLine(t, synccmdtest.StackYAML)
		commit(t, tmp, "s.txt", "s\n", "chore: bump")
		target := commit(t, tmp, "t.txt", "t\n", "chore: bump")
		for n := 4; n <= len(target); n++ {
			emptyCommit(t, tmp, target[:n])
		}
		testkit.WriteFile(t, tmp, "t.txt", "changed\n")
		got, err := byOwner(t, ctx, false)
		if err == nil || !slices.Equal(leftOf(got), []string{"no-subject t.txt 1,1>1,1"}) {
			t.Errorf("%v %q", err, leftOf(got))
		}
	})
}

// Nothing that runs between the index's write and the branch's move can stage
// anything: git's index lock is held until both are done.
func TestSyncFixupByOwnerHoldsTheIndexUntilTheBranchMoved(t *testing.T) {
	t.Parallel()
	skipShort(t)
	ctx, main, tmp := genLine(t, synccmdtest.StackYAML)
	driftGen(t, tmp)
	status := filepath.Join(t.TempDir(), "status")
	gittest.WriteExecutable(t, filepath.Join(main, ".git", "hooks", "reference-transaction"),
		"#!/bin/sh\ntest \"$1\" = prepared || exit 0\nenv -u GIT_DIR -u GIT_INDEX_FILE git -C '"+tmp+
			"' reset -q HEAD -- gen/l1.txt\necho $? > '"+status+"'\n")
	if got, err := byOwner(t, ctx, false); err != nil {
		t.Fatalf("%v %+v", err, got)
	}
	if got := strings.TrimSpace(read(t, status)); got == "0" {
		t.Error("git reset wrote the index while the branch was moving")
	}
	if got := testkit.GitOut(t, tmp, "status", "--porcelain"); got != "" {
		t.Errorf("status %q", got)
	}
}

// A change git is told to overlook is found all the same: an edit to a file
// marked assume-unchanged, which keeps its mark, and a submodule at another
// commit under ignore = all.
func TestSyncFixupByOwnerSeesWhatGitIsToldToOverlook(t *testing.T) {
	t.Parallel()
	skipShort(t)
	_, _, tmp := genLine(t, synccmdtest.StackYAML)
	sub := filepath.Join(tmp, "sub")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	testkit.GitIn(t, sub, "init", "-q")
	testkit.GitIn(t, sub, "commit", "-q", "--no-verify", "--allow-empty", "-m", "one")
	testkit.WriteFile(t, tmp, ".gitmodules", "[submodule \"sub\"]\n\tpath = sub\n\turl = ./sub\n\tignore = all\n")
	testkit.GitIn(t, tmp, "add", ".gitmodules")
	testkit.GitIn(t, tmp, "update-index", "--add", "--cacheinfo", "160000,"+testkit.GitOut(t, sub, "rev-parse", "HEAD")+",sub")
	testkit.GitIn(t, tmp, "commit", "-q", "--no-verify", "-m", "feat: sub")
	testkit.GitIn(t, sub, "commit", "-q", "--no-verify", "--allow-empty", "-m", "two")
	testkit.GitIn(t, tmp, "update-index", "--assume-unchanged", "gen/l1.txt")
	testkit.WriteFile(t, tmp, "gen/l1.txt", genFile("l1", map[int]string{4: "hidden edit"}))
	ctx := openAt(t, tmp)
	for _, paths := range [][]string{{"gen/l1.txt", "sub"}, nil} {
		got, err := byOwner(t, ctx, true, paths...)
		if err != nil || len(got.Commits) != 1 || !slices.Equal(leftOf(got), []string{"type sub ->-"}) {
			t.Errorf("%v: %v %q %q", paths, err, commitsOf(got), leftOf(got))
		}
	}
	if got, err := byOwner(t, ctx, false); err != nil || len(got.Commits) != 1 {
		t.Fatalf("%v %+v", err, got)
	}
	if c := testkit.GitOut(t, tmp, "show", "HEAD:gen/l1.txt"); !strings.Contains(c, "hidden edit") {
		t.Errorf("committed\n%s", c)
	}
	if tag := testkit.GitOut(t, tmp, "ls-files", "-v", "gen/l1.txt"); tag != "h gen/l1.txt" {
		t.Errorf("the mark: %q", tag)
	}
}

// A check due in the fold is not run by the look, so nothing is said to fold:
// here the run stops at it.
func TestSyncFixupByOwnerPromisesNoFoldPastACheck(t *testing.T) {
	t.Parallel()
	skipShort(t)
	ctx, main, tmp := genLine(t, synccmdtest.StackYAML+"each_commit:\n  - run: 'false'\n")
	driftGen(t, tmp)
	got, err := byOwner(t, ctx, false)
	if err != nil || len(got.Commits) != 3 {
		t.Fatalf("%v %+v", err, got)
	}
	for _, c := range got.Commits {
		if c.Fold.Verdict != "cannot-tell" || c.Fold.Why == nil || !strings.Contains(*c.Fold.Why, "were not run") {
			t.Errorf("%+v", c.Fold)
		}
	}
	opts := synccmdtest.NoAgents()
	opts.Stack = &synccmd.StackOptions{Autosquash: true}
	if _, human, err := synccmdtest.StackRun(t, openAt(t, main), ownTmp, opts); err == nil {
		t.Errorf("the run folded:\n%s", human)
	}
}

// A file's index mark does not hide its edit or its removal, a path left out
// of a sparse checkout is left alone, and the marks stay.
func TestSyncFixupByOwnerLooksPastIndexMarks(t *testing.T) {
	t.Parallel()
	skipShort(t)
	ctx, _, tmp := genLine(t, synccmdtest.StackYAML)
	testkit.GitIn(t, tmp, "update-index", "--skip-worktree", "gen/l1.txt", "gen/l3.txt")
	testkit.GitIn(t, tmp, "update-index", "--assume-unchanged", "gen/l2.txt")
	testkit.WriteFile(t, tmp, "gen/l1.txt", genFile("l1", map[int]string{4: "edited though skipped"}))
	for _, gone := range []string{"gen/l2.txt", "gen/l3.txt"} {
		if err := os.Remove(filepath.Join(tmp, gone)); err != nil {
			t.Fatal(err)
		}
	}
	got, err := byOwner(t, ctx, false)
	if err != nil || len(got.Commits) != 1 || !slices.Equal(leftOf(got), []string{"deleted-file gen/l2.txt ->-"}) {
		t.Fatalf("%v %q %q", err, commitsOf(got), leftOf(got))
	}
	if c := testkit.GitOut(t, tmp, "show", "HEAD:gen/l1.txt"); !strings.Contains(c, "edited though skipped") {
		t.Errorf("committed\n%s", c)
	}
	if tags := testkit.GitOut(t, tmp, "ls-files", "-v", "gen"); tags != "S gen/l1.txt\nh gen/l2.txt\nS gen/l3.txt" {
		t.Errorf("the marks:\n%s", tags)
	}
}

// A filesystem monitor that says nothing changed is not believed.
func TestSyncFixupByOwnerDoesNotTrustAFilesystemMonitor(t *testing.T) {
	t.Parallel()
	skipShort(t)
	ctx, main, tmp := genLine(t, synccmdtest.StackYAML)
	hook := filepath.Join(t.TempDir(), "fsmonitor")
	// Protocol 2: answer with a token and no paths, "nothing changed".
	gittest.WriteExecutable(t, hook, "#!/bin/sh\nprintf 'tok\\0'\n")
	testkit.GitIn(t, main, "config", "core.fsmonitor", hook)
	testkit.GitIn(t, tmp, "status", "--porcelain")
	driftGen(t, tmp)
	if out := testkit.GitOut(t, tmp, "status", "--porcelain"); out != "" {
		t.Skipf("this git does not trust the fake monitor, nothing to prove: %q", out) //skip-ok: with core.fsmonitor set to the fake monitor, git status still reports the edits: this git does not trust the "nothing changed" answer, so the case cannot be set up
	}
	if got, err := byOwner(t, ctx, false); err != nil || len(got.Commits) != 3 {
		t.Errorf("%v %q", err, commitsOf(got))
	}
}

// fakeGit puts a git first on this process's PATH that runs script, then the
// real git. For a test that is a process of its own, or not parallel.
func fakeGit(t *testing.T, script string) {
	t.Helper()
	found, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	gittest.WriteExecutable(t, filepath.Join(bin, "git"), "#!/bin/sh\nreal='"+found+"'\n"+script+"\nexec \"$real\" \"$@\"\n")
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
}

// A signal while the commits are checked against the worktree, the index
// locked, ends the run: nothing has been written yet.
func TestSyncFixupByOwnerInterruptedWhileValidatingCommitsNothing(t *testing.T) {
	skipShort(t)
	if os.Getenv(testkit.InterruptChild) == "" {
		t.Parallel()
		out, status := testkit.InterruptedChild(t)
		_, rest, found := strings.Cut(out, "FIXTURE ")
		if !found || status != kit.InterruptStatus {
			t.Fatalf("status %d:\n%s", status, out)
		}
		line, _, _ := strings.Cut(rest, "\n")
		tmp, old, _ := strings.Cut(line, " ")
		if head, s := testkit.GitOut(t, tmp, "rev-parse", "HEAD"), testkit.GitOut(t, tmp, "status", "--porcelain"); head != old || s != " M gen/l1.txt\n M gen/l2.txt\n M gen/l3.txt" {
			t.Errorf("HEAD %s was %s, status %q", head, old, s)
		}
		for _, lock := range []string{"index.lock", wtsync.LockName} {
			if path := testkit.GitOut(t, tmp, "rev-parse", "--path-format=absolute", "--git-path", lock); exists(path) {
				t.Errorf("%s is left", path)
			}
		}
		return
	}
	// The parent reads the repository after this process is gone, so it is
	// not under a directory the test removes.
	ctx, _, tmp := genLine(t, synccmdtest.StackYAML)
	driftGen(t, tmp)
	fmt.Printf("FIXTURE %s %s\n", tmp, testkit.GitOut(t, tmp, "rev-parse", "HEAD"))
	lock := testkit.GitOut(t, tmp, "rev-parse", "--path-format=absolute", "--git-path", "index.lock")
	fakeGit(t, fmt.Sprintf("case \"$*\" in *symbolic-ref*) if test -e '%s'; then kill -INT %d; sleep 2; fi;; esac", lock, os.Getpid()))
	err := synccmd.SyncFixup(ctx, synccmd.FixupOptions{ByOwner: true, JSON: true}, os.Stdout)
	// Without the test's cleanup, which would remove the repository.
	fmt.Println("returned:", err)
	os.Exit(0)
}

// A branch that goes as it is to move leaves the index as it was; one that
// cannot be read leaves what was written, and says so.
func TestSyncFixupByOwnerWhenTheBranchIsLostAsItMoves(t *testing.T) {
	// In its own process: sets PATH.
	if gittest.OwnProcess(t) {
		return
	}
	skipShort(t)
	for _, tc := range []struct{ name, lose, want string }{
		{"deleted", `"$real" update-ref -d refs/heads/` + ownTmp, "nothing is committed"},
		{"unreadable", `echo broken > "$("$real" rev-parse --git-common-dir)/refs/heads/` + ownTmp + `"`, "the index holds"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, _, tmp := genLine(t, synccmdtest.StackYAML)
			driftGen(t, tmp)
			index := testkit.GitOut(t, tmp, "ls-files", "--stage")
			fakeGit(t, `case "$*" in "update-ref --no-deref"*) `+tc.lose+`;; esac`)
			got, err := byOwner(t, ctx, false)
			if err == nil || len(got.Commits) != 0 || got.Refusal == nil || !strings.Contains(*got.Refusal, tc.want) {
				t.Errorf("%v %+v, want a refusal saying %q", err, got.Refusal, tc.want)
			}
			if now := testkit.GitOut(t, tmp, "ls-files", "--stage"); (now == index) != (tc.name == "deleted") {
				t.Errorf("the index:\n%s", now)
			}
		})
	}
}
