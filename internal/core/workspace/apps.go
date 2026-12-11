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

type windowsAppSpec struct {
	name      string
	commands  []string
	relPaths  []windowsRelPath
	terminal  bool
	directory bool
}

type windowsRelPath struct {
	envVar string
	rel    string
}

var windowsEditors = []windowsAppSpec{
	{name: "Antigravity IDE", commands: []string{"antigravity"}, relPaths: []windowsRelPath{
		{"LOCALAPPDATA", `Programs\Antigravity\Antigravity.exe`},
		{"ProgramFiles", `Antigravity\Antigravity.exe`},
	}},
	{name: "Visual Studio Code", commands: []string{"code.cmd", "code"}, relPaths: []windowsRelPath{
		{"LOCALAPPDATA", `Programs\Microsoft VS Code\Code.exe`},
		{"ProgramFiles", `Microsoft VS Code\Code.exe`},
	}},
	{name: "Cursor", commands: []string{"cursor.cmd", "cursor"}, relPaths: []windowsRelPath{
		{"LOCALAPPDATA", `Programs\cursor\Cursor.exe`},
	}},
	{name: "Zed", commands: []string{"zed"}, relPaths: []windowsRelPath{
		{"LOCALAPPDATA", `Programs\Zed\Zed.exe`},
	}},
	{name: "Sublime Text", commands: []string{"subl"}, relPaths: []windowsRelPath{
		{"ProgramFiles", `Sublime Text\sublime_text.exe`},
	}},
	{name: "Windsurf", commands: []string{"windsurf.cmd", "windsurf"}, relPaths: []windowsRelPath{
		{"LOCALAPPDATA", `Programs\Windsurf\Windsurf.exe`},
	}},
	{name: "Trae", commands: []string{"trae.cmd", "trae"}, relPaths: []windowsRelPath{
		{"LOCALAPPDATA", `Programs\Trae\Trae.exe`},
	}},
	{name: "WebStorm", commands: []string{"webstorm64.exe", "webstorm"}},
	{name: "GoLand", commands: []string{"goland64.exe", "goland"}},
	{name: "Rider", commands: []string{"rider64.exe", "rider"}},
	{name: "Fleet", commands: []string{"fleet"}},
	{name: "Android Studio", commands: []string{"studio64.exe"}, relPaths: []windowsRelPath{
		{"ProgramFiles", `Android\Android Studio\bin\studio64.exe`},
	}},
	{name: "PyCharm", commands: []string{"pycharm64.exe", "pycharm"}},
	{name: "IntelliJ IDEA", commands: []string{"idea64.exe", "idea"}},
}

var windowsGitGUIs = []windowsAppSpec{
	{name: "Fork", relPaths: []windowsRelPath{
		{"LOCALAPPDATA", `Fork\Fork.exe`},
	}},
	{name: "Tower", relPaths: []windowsRelPath{
		{"LOCALAPPDATA", `fournova\Tower\Tower.exe`},
	}},
	{name: "Sourcetree", relPaths: []windowsRelPath{
		{"LOCALAPPDATA", `SourceTree\SourceTree.exe`},
	}},
	{name: "GitKraken", relPaths: []windowsRelPath{
		{"LOCALAPPDATA", `gitkraken\gitkraken.exe`},
	}},
	{name: "GitHub Desktop", commands: []string{"github"}, relPaths: []windowsRelPath{
		{"LOCALAPPDATA", `GitHubDesktop\GitHubDesktop.exe`},
	}},
	{name: "Sublime Merge", commands: []string{"smerge"}, relPaths: []windowsRelPath{
		{"ProgramFiles", `Sublime Merge\sublime_merge.exe`},
	}},
}

var windowsTerminals = []windowsAppSpec{
	{name: "Windows Terminal", commands: []string{"wt.exe", "wt"}, terminal: true},
	{name: "PowerShell", commands: []string{"pwsh.exe", "powershell.exe"}, terminal: true},
	{name: "Git Bash", relPaths: []windowsRelPath{
		{"ProgramFiles", `Git\git-bash.exe`},
		{"ProgramFiles(x86)", `Git\git-bash.exe`},
		{"LOCALAPPDATA", `Programs\Git\git-bash.exe`},
	}, terminal: true},
	{name: "WezTerm", commands: []string{"wezterm-gui.exe", "wezterm"}, relPaths: []windowsRelPath{
		{"ProgramFiles", `WezTerm\wezterm-gui.exe`},
	}, terminal: true},
	{name: "Alacritty", commands: []string{"alacritty.exe", "alacritty"}, relPaths: []windowsRelPath{
		{"ProgramFiles", `Alacritty\alacritty.exe`},
	}, terminal: true},
	{name: "Warp", commands: []string{"warp.exe"}, relPaths: []windowsRelPath{
		{"LOCALAPPDATA", `Programs\Warp\warp.exe`},
	}, terminal: true},
	{name: "Command Prompt", commands: []string{"cmd.exe"}, terminal: true},
}

func resolveWindowsAppPath(spec windowsAppSpec, getenv func(string) string, lookPath func(string) (string, error), exists func(string) bool) string {
	for _, rel := range spec.relPaths {
		base := getenv(rel.envVar)
		if base == "" {
			continue
		}
		// Join using backslash normalization so tests on non-Windows also stay deterministic.
		candidate := filepath.Join(base, filepath.FromSlash(strings.ReplaceAll(rel.rel, "\\", "/")))
		if exists(candidate) {
			return candidate
		}
	}
	for _, cmd := range spec.commands {
		if path, err := lookPath(cmd); err == nil && path != "" {
			return path
		}
	}
	return ""
}

func discoverWindowsApps(getenv func(string) string, lookPath func(string) (string, error), exists func(string) bool) InstalledApps {
	collect := func(specs []windowsAppSpec) []string {
		var names []string
		for _, spec := range specs {
			if resolveWindowsAppPath(spec, getenv, lookPath, exists) != "" {
				names = append(names, spec.name)
			}
		}
		return names
	}
	return InstalledApps{
		Editors:   collect(windowsEditors),
		GitGUIs:   collect(windowsGitGUIs),
		Terminals: collect(windowsTerminals),
	}
}
