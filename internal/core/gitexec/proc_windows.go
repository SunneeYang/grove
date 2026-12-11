//go:build windows

package gitexec

import (
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
)

func configureCommand(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
}

func defaultFallbackPath() []string {
	var dirs []string
	add := func(base string, parts ...string) {
		if base == "" {
			return
		}
		dir := filepath.Join(append([]string{base}, parts...)...)
		if filepath.IsAbs(dir) {
			dirs = append(dirs, dir)
		}
	}
	if pf := os.Getenv("ProgramFiles"); pf != "" {
		add(pf, "Git", "cmd")
		add(pf, "Git", "mingw64", "bin")
	}
	if pf86 := os.Getenv("ProgramFiles(x86)"); pf86 != "" {
		add(pf86, "Git", "cmd")
	}
	if local := os.Getenv("LOCALAPPDATA"); local != "" {
		add(local, "Programs", "Git", "cmd")
	}
	return dirs
}
