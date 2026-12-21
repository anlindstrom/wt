package git

import (
	"os/exec"
	"testing"
)

// The process-table check is what ends the wait when NOTE_EXIT never comes.
func TestExitedTellsARunningChildFromAZombieAndAReapedOne(t *testing.T) {
	cmd := exec.Command("sh", "-c", "read x; exit 0")
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	pid := cmd.Process.Pid
	if exited(pid) {
		t.Fatalf("exited(%d) = true for a running child", pid)
	}
	_ = stdin.Close()
	waitZombie(t, pid)
	if !exited(pid) {
		t.Fatalf("exited(%d) = false for a zombie", pid)
	}
	_ = cmd.Wait()
	if !exited(pid) {
		t.Fatalf("exited(%d) = false for a reaped pid", pid)
	}
}
