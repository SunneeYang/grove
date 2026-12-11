//go:build windows

package workspace

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
)

func openExternalAppPlatform(ctx context.Context, path, appName string) error {
	dir := path
	if info, err := os.Stat(path); err == nil && !info.IsDir() {
		dir = filepath.Dir(path)
	}
	executable, args, hideWindow, err := resolveWindowsLaunch(appName, path, dir)
	if err != nil {
		return fmt.Errorf("open %q with %q: %w", path, appName, err)
	}
	cmd := exec.CommandContext(ctx, executable, args...)
	cmd.Dir = dir
	if hideWindow {
		cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("open %q with %q: %w", path, appName, err)
	}
	return nil
}

func resolveWindowsLaunch(appName, path, dir string) (executable string, args []string, hideWindow bool, err error) {
	fileExists := func(p string) bool {
		info, statErr := os.Stat(p)
		return statErr == nil && !info.IsDir()
	}
	allSpecs := append(append(append([]windowsAppSpec(nil), windowsEditors...), windowsGitGUIs...), windowsTerminals...)
	for _, spec := range allSpecs {
		if !strings.EqualFold(spec.name, appName) {
			continue
		}
		exe := resolveWindowsAppPath(spec, os.Getenv, exec.LookPath, fileExists)
		if exe == "" {
			return "", nil, false, fmt.Errorf("application %q not found", appName)
		}
		lowerBase := strings.ToLower(filepath.Base(exe))
		switch strings.ToLower(spec.name) {
		case "windows terminal":
			return exe, []string{"-d", dir}, false, nil
		case "powershell":
			return exe, []string{"-NoExit", "-Command", "Set-Location -LiteralPath '" + strings.ReplaceAll(dir, "'", "''") + "'"}, false, nil
		case "git bash":
			return exe, []string{"--cd=" + dir}, false, nil
		case "wezterm":
			return exe, []string{"start", "--cwd", dir}, false, nil
		case "alacritty":
			return exe, []string{"--working-directory", dir}, false, nil
		case "command prompt":
			return exe, []string{"/K", "cd", "/D", dir}, false, nil
		default:
			hide := strings.HasSuffix(lowerBase, ".cmd") || strings.HasSuffix(lowerBase, ".bat")
			return exe, []string{path}, hide, nil
		}
	}
	if fileExists(appName) {
		return appName, []string{path}, false, nil
	}
	exe, err := exec.LookPath(appName)
	if err != nil {
		return "", nil, false, err
	}
	lowerBase := strings.ToLower(filepath.Base(exe))
	hide := strings.HasSuffix(lowerBase, ".cmd") || strings.HasSuffix(lowerBase, ".bat")
	return exe, []string{path}, hide, nil
}

func openExternalToolPlatform(ctx context.Context, path string, info fs.FileInfo, tool ExternalTool) error {
	switch tool {
	case ToolFinder:
		dir := path
		if !info.IsDir() {
			dir = filepath.Dir(path)
		}
		cmd := exec.CommandContext(ctx, "explorer.exe", dir)
		return cmd.Start()
	case ToolLazygit:
		if !info.IsDir() {
			return fmt.Errorf("lazygit requires a directory: %q", path)
		}
		lazygit, err := exec.LookPath("lazygit")
		if err != nil {
			return fmt.Errorf("find lazygit executable: %w", err)
		}
		if wt, err := exec.LookPath("wt.exe"); err == nil {
			cmd := exec.CommandContext(ctx, wt, "-d", path, lazygit)
			return cmd.Start()
		}
		cmd := exec.CommandContext(ctx, "cmd.exe", "/C", "start", "", lazygit)
		cmd.Dir = path
		cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
		return cmd.Start()
	default:
		return fmt.Errorf("unknown external tool %q", tool)
	}
}

func revealInFileManagerPlatform(ctx context.Context, path string) error {
	// Windows explorer.exe expects `/select,"C:\path"` without Go's standard argv escaping around `/select,`.
	cmd := exec.CommandContext(ctx, "explorer.exe")
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CmdLine: `explorer.exe /select,"` + strings.ReplaceAll(path, `"`, "") + `"`,
	}
	return cmd.Start()
}

func openURLPlatform(ctx context.Context, rawURL string) error {
	cmd := exec.CommandContext(ctx, "rundll32.exe", "url.dll,FileProtocolHandler", rawURL)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	return cmd.Start()
}
