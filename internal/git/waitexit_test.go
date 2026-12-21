//go:build darwin || linux

package git

import (
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"
)

// waitExitedWithin runs waitExited for pid and fails the test when it has not
// returned after limit.
func waitExitedWithin(t *testing.T, pid int, limit time.Duration) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		waitExited(pid)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(limit):
		t.Fatalf("waitExited(%d) still waiting after %v", pid, limit)
	}
}

func TestWaitExitedReturnsForAChildThatHasExitedAndLeavesItToWait(t *testing.T) {
	cmd := exec.Command("sh", "-c", "exit 3")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	waitZombie(t, cmd.Process.Pid)
	waitExitedWithin(t, cmd.Process.Pid, 5*time.Second)
	if err := cmd.Wait(); cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != 3 {
		t.Fatalf("Wait after waitExited: %v, want exit 3", err)
	}
}

func TestWaitExitedWaitsForARunningChild(t *testing.T) {
	cmd := exec.Command("sleep", "0.3")
	start := time.Now()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	waitExitedWithin(t, cmd.Process.Pid, 5*time.Second)
	if waited := time.Since(start); waited < 300*time.Millisecond {
		t.Fatalf("waitExited returned after %v, before the child exited", waited)
	}
	if err := cmd.Wait(); err != nil {
		t.Fatalf("Wait after waitExited: %v", err)
	}
}

// waitZombie returns once pid is a zombie, and fails the test after 5 s.
func waitZombie(t *testing.T, pid int) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); !isZombie(t, pid); time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("%d not a zombie after 5s", pid)
		}
	}
}

// isZombie asks ps whether pid has exited and waits to be reaped.
func isZombie(t *testing.T, pid int) bool {
	t.Helper()
	out, err := exec.Command("ps", "-o", "stat=", "-p", strconv.Itoa(pid)).Output()
	if err != nil {
		t.Fatalf("ps for %d: %v", pid, err)
	}
	return strings.HasPrefix(strings.TrimSpace(string(out)), "Z")
}
