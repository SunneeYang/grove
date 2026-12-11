//go:build !darwin && !windows

package workspace

import "os/exec"

func DiscoverInstalledApps() InstalledApps {
	check := func(candidates ...struct{ name, bin string }) []string {
		var out []string
		for _, item := range candidates {
			if _, err := exec.LookPath(item.bin); err == nil {
				out = append(out, item.name)
			}
		}
		return out
	}
	return InstalledApps{
		Editors: check(
			struct{ name, bin string }{"Visual Studio Code", "code"},
			struct{ name, bin string }{"Cursor", "cursor"},
			struct{ name, bin string }{"Zed", "zed"},
			struct{ name, bin string }{"Sublime Text", "subl"},
			struct{ name, bin string }{"Windsurf", "windsurf"},
		),
		GitGUIs: check(
			struct{ name, bin string }{"Sublime Merge", "smerge"},
			struct{ name, bin string }{"GitKraken", "gitkraken"},
		),
		Terminals: check(
			struct{ name, bin string }{"Ghostty", "ghostty"},
			struct{ name, bin string }{"WezTerm", "wezterm"},
			struct{ name, bin string }{"Alacritty", "alacritty"},
			struct{ name, bin string }{"Kitty", "kitty"},
		),
	}
}
