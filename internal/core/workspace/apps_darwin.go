//go:build darwin

package workspace

import (
	"os"
	"path/filepath"
)

func DiscoverInstalledApps() InstalledApps {
	dirs := []string{"/Applications"}
	if home, err := os.UserHomeDir(); err == nil {
		dirs = append(dirs, filepath.Join(home, "Applications"))
	}
	return discoverInstalledApps(append(dirs, "/System/Applications/Utilities")...)
}
