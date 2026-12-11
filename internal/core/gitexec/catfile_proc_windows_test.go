//go:build windows

package gitexec

import (
	"os"
	"testing"
)

func waitProcessGone(t *testing.T, _ int) {
	t.Helper()
}

func killProcessForTest(pid int) {
	if p, err := os.FindProcess(pid); err == nil {
		_ = p.Kill()
	}
}
