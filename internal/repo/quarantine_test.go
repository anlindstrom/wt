package repo

import (
	"path/filepath"
	"testing"
)

func TestAdminDirIsTheLinkedWorktreesGitDir(t *testing.T) {
	t.Parallel()
	parent, main := fixture(t)
	r, _ := Discover(main)
	dst := filepath.Join(parent, "linked")
	run(t, main, "worktree", "add", "-q", "--detach", dst)
	admin, err := AdminDir(dst)
	if err != nil {
		t.Fatal(err)
	}
	if !SamePath(filepath.Dir(admin), filepath.Join(main, ".git", "worktrees")) {
		t.Errorf("admin dir %s", admin)
	}
	if _, err := AdminDir(r.MainRoot); err == nil {
		t.Error("the main checkout has no admin dir of its own")
	}
}

func TestLockWorktreeLeavesTheReason(t *testing.T) {
	t.Parallel()
	parent, main := fixture(t)
	r, _ := Discover(main)
	dst := filepath.Join(parent, "locked")
	run(t, main, "worktree", "add", "-q", "--detach", dst)
	if err := r.LockWorktree(dst, "wt quarantine /q"); err != nil {
		t.Fatal(err)
	}
	list, _ := r.Worktrees()
	if wt, _ := list.ByPath(dst); !wt.Locked || wt.LockReason != "wt quarantine /q" {
		t.Errorf("worktree %+v", wt)
	}
}
