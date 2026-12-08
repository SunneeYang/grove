package workspace

import (
	"os"
	"path/filepath"
	"strings"
)

type InstalledApps struct {
	Editors   []string
	GitGUIs   []string
	Terminals []string
}

func DiscoverInstalledApps() InstalledApps {
	dirs := []string{"/Applications"}
	if home, err := os.UserHomeDir(); err == nil {
		dirs = append(dirs, filepath.Join(home, "Applications"))
	}
	return discoverInstalledApps(append(dirs, "/System/Applications/Utilities")...)
}

func discoverInstalledApps(dirs ...string) InstalledApps {
	found := make(map[string]string)
	for _, dir := range dirs {
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			name := entry.Name()
			if name, ok := strings.CutSuffix(name, ".app"); ok && (entry.IsDir() || entry.Type()&os.ModeSymlink != 0) {
				key := strings.ToLower(name)
				if _, ok := found[key]; !ok {
					found[key] = name
				}
			}
		}
	}
	matches := func(names ...string) []string {
		var apps []string
		for _, name := range names {
			if actual, ok := found[strings.ToLower(name)]; ok {
				apps = append(apps, actual)
			}
		}
		return apps
	}
	return InstalledApps{
		Editors:   matches("Antigravity IDE", "Antigravity", "Visual Studio Code", "Cursor", "Zed", "Xcode", "Sublime Text", "Windsurf", "Trae", "WebStorm", "GoLand", "Rider", "Nova", "Fleet", "Android Studio", "PyCharm", "IntelliJ IDEA"),
		GitGUIs:   matches("Fork", "Tower", "Sourcetree", "GitKraken", "GitHub Desktop", "Sublime Merge"),
		Terminals: matches("Ghostty", "iTerm", "Warp", "WezTerm", "Alacritty", "Kitty", "Hyper", "Terminal"),
	}
}
