//go:build !unix && !windows

package gitexec

import "os/exec"

func configureCommand(*exec.Cmd) {}
