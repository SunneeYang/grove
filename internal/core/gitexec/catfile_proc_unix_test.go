//go:build !windows

package gitexec

import (
	"errors"
	"syscall"
	"testing"
	"time"
)

func waitProcessGone(t *testing.T, pid int) {
	t.Helper()
	if pid <= 0 {
		return
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if err := syscall.Kill(pid, 0); errors.Is(err, syscall.ESRCH) {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("process %d still alive", pid)
}

func killProcessForTest(pid int) {
	_ = syscall.Kill(pid, syscall.SIGKILL)
}
