//go:build !darwin && !windows

package workspace

import (
	"context"
	"fmt"
	"io/fs"
	"os/exec"
	"path/filepath"
	"strings"
)

func openExternalAppPlatform(ctx context.Context, path, appName string) error {
	exe, err := exec.LookPath(appName)
	if err != nil {
		return fmt.Errorf("open %q with %q: %w", path, appName, err)
	}
	return exec.CommandContext(ctx, exe, path).Start()
}

func openExternalToolPlatform(ctx context.Context, path string, info fs.FileInfo, tool ExternalTool) error {
	switch tool {
	case ToolFinder:
		dir := path
		if !info.IsDir() {
			dir = filepath.Dir(path)
		}
		if output, err := exec.CommandContext(ctx, "xdg-open", dir).CombinedOutput(); err != nil {
			return fmt.Errorf("open %q with xdg-open: %w: %s", dir, err, strings.TrimSpace(string(output)))
		}
		return nil
	default:
		return fmt.Errorf("external tool %q is not supported on this platform", tool)
	}
}

func revealInFileManagerPlatform(ctx context.Context, path string) error {
	return exec.CommandContext(ctx, "xdg-open", filepath.Dir(path)).Start()
}

func openURLPlatform(ctx context.Context, rawURL string) error {
	return exec.CommandContext(ctx, "xdg-open", rawURL).Run()
}
