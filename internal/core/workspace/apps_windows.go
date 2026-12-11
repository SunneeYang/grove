//go:build windows

package workspace

import (
	"os"
	"os/exec"
)

func DiscoverInstalledApps() InstalledApps {
	return discoverWindowsApps(os.Getenv, exec.LookPath, func(path string) bool {
		info, err := os.Stat(path)
		return err == nil && !info.IsDir()
	})
}
