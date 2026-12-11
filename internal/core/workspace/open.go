package workspace

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"runtime"
	"strings"
)

// FileManagerName returns the native file manager label for the current OS.
func FileManagerName() string {
	switch runtime.GOOS {
	case "darwin":
		return "Finder"
	case "windows":
		return "Explorer"
	default:
		return "File Manager"
	}
}

func (s *Service) OpenExternalApp(ctx context.Context, targetPath, appName string) error {
	appName = strings.TrimSpace(appName)
	if appName == "" || strings.HasPrefix(appName, "-") || strings.ContainsRune(appName, 0) {
		return fmt.Errorf("invalid application name %q", appName)
	}
	path, err := cleanPath(targetPath)
	if err != nil {
		return err
	}
	if _, err := os.Stat(path); err != nil {
		return err
	}
	return openExternalAppPlatform(ctx, path, appName)
}

func (s *Service) OpenExternal(ctx context.Context, targetPath string, tool ExternalTool) error {
	var appName string
	switch tool {
	case ToolEditor:
		appName = s.cfg.External.Editor
	case ToolGitGUI:
		appName = s.cfg.External.GitGUI
	case ToolTerminal:
		appName = s.cfg.External.Terminal
	}
	if tool == ToolEditor || tool == ToolGitGUI || tool == ToolTerminal {
		if strings.TrimSpace(appName) == "" {
			return fmt.Errorf("no application configured for %q", tool)
		}
		return s.OpenExternalApp(ctx, targetPath, appName)
	}
	path, err := cleanPath(targetPath)
	if err != nil {
		return err
	}
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	return openExternalToolPlatform(ctx, path, info, tool)
}

// RevealInFileManager opens the OS file manager with filePath selected.
func RevealInFileManager(ctx context.Context, filePath string) error {
	path, err := cleanPath(filePath)
	if err != nil {
		return err
	}
	if _, err := os.Stat(path); err != nil {
		return err
	}
	return revealInFileManagerPlatform(ctx, path)
}

// OpenURL opens an HTTP or HTTPS URL in the user's default browser.
func OpenURL(ctx context.Context, rawURL string) error {
	trimmed := strings.TrimSpace(rawURL)
	parsed, err := url.Parse(trimmed)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return fmt.Errorf("invalid URL %q", rawURL)
	}
	return openURLPlatform(ctx, trimmed)
}
