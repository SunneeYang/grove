//go:build !windows

package gitexec

import "os/exec"

func configureCommand(*exec.Cmd) {}

func defaultFallbackPath() []string {
	return []string{"/opt/homebrew/bin", "/usr/local/bin", "/usr/bin", "/bin"}
}
