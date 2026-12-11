//go:build darwin

package workspace

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os/exec"
	"path/filepath"
	"strings"
)

func openExternalAppPlatform(ctx context.Context, path, appName string) error {
	if output, err := exec.CommandContext(ctx, "/usr/bin/open", "-a", appName, path).CombinedOutput(); err != nil {
		return fmt.Errorf("open %q with %q: %w: %s", path, appName, err, strings.TrimSpace(string(output)))
	}
	return nil
}

func openExternalToolPlatform(ctx context.Context, path string, info fs.FileInfo, tool ExternalTool) error {
	executable := "/usr/bin/open"
	var args []string
	switch tool {
	case ToolFinder:
	case ToolLazygit:
		if !info.IsDir() {
			return fmt.Errorf("lazygit requires a directory: %q", path)
		}
		lazygit, err := exec.LookPath("lazygit")
		if err != nil || !filepath.IsAbs(lazygit) {
			for _, candidate := range []string{"/opt/homebrew/bin/lazygit", "/usr/local/bin/lazygit"} {
				if lazygit, err = exec.LookPath(candidate); err == nil {
					break
				}
			}
			if err != nil {
				return fmt.Errorf("find lazygit executable: %w", err)
			}
		}
		executable = "/usr/bin/osascript"
		args = []string{"-e", lazygitScript, lazygit}
	default:
		return fmt.Errorf("unknown external tool %q", tool)
	}
	if output, err := exec.CommandContext(ctx, executable, append(args, path)...).CombinedOutput(); err != nil {
		return fmt.Errorf("open %q with %s: %w: %s", path, tool, err, strings.TrimSpace(string(output)))
	}
	return nil
}

func revealInFileManagerPlatform(ctx context.Context, path string) error {
	return exec.CommandContext(ctx, "/usr/bin/open", "-R", path).Run()
}

func openURLPlatform(ctx context.Context, rawURL string) error {
	for _, name := range []string{"open", "xdg-open"} {
		if path, err := exec.LookPath(name); err == nil {
			return exec.CommandContext(ctx, path, rawURL).Run()
		}
	}
	return errors.New("open URL: neither open nor xdg-open found on PATH")
}

const lazygitScript = `on run argv
	set launchCommand to (quoted form of item 1 of argv) & " -p " & (quoted form of item 2 of argv)
	tell application id "com.apple.Terminal"
		do script launchCommand
		activate
	end tell
end run`
