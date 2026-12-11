package workspace

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestDiscoverInstalledApps(t *testing.T) {
	a, b := t.TempDir(), t.TempDir()
	for _, path := range []string{
		filepath.Join(a, "Zed.app"), filepath.Join(b, "Visual Studio Code.app"),
		filepath.Join(a, "Antigravity IDE.app"), filepath.Join(b, "Zed.app"),
		filepath.Join(a, "tower.app"), filepath.Join(b, "Fork.app"),
		filepath.Join(a, "Terminal.app"), filepath.Join(b, "Ghostty.app"),
		filepath.Join(a, "Unknown.app", "Xcode.app"),
	} {
		if err := os.MkdirAll(path, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(a, "Cursor.app"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	got := discoverInstalledApps(a, b, filepath.Join(a, "missing"))
	want := InstalledApps{
		Editors: []string{"Antigravity IDE", "Visual Studio Code", "Zed"},
		GitGUIs: []string{"Fork", "tower"}, Terminals: []string{"Ghostty", "Terminal"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("discovered %+v, want %+v", got, want)
	}
}

func TestOpenExternalAppValidation(t *testing.T) {
	dir := t.TempDir()
	s := &Service{}
	for _, app := range []string{"", "  ", " -a", "abc\x00def"} {
		if err := s.OpenExternalApp(t.Context(), dir, app); err == nil || !strings.Contains(err.Error(), "invalid application") {
			t.Errorf("app %q validation = %v", app, err)
		}
	}
	for _, path := range []string{"", dir + "\x00", filepath.Join(dir, "missing")} {
		if err := s.OpenExternalApp(t.Context(), path, "Antigravity IDE"); err == nil {
			t.Errorf("accepted invalid path %q", path)
		}
	}
}

func TestDiscoverWindowsApps(t *testing.T) {
	env := map[string]string{
		"LOCALAPPDATA": "/win/local",
		"ProgramFiles": "/win/pf",
	}
	existing := map[string]bool{
		filepath.Join("/win/local", "Programs", "Microsoft VS Code", "Code.exe"): true,
		filepath.Join("/win/local", "Fork", "Fork.exe"):                          true,
		filepath.Join("/win/pf", "Git", "git-bash.exe"):                          true,
	}
	bins := map[string]string{
		"wt.exe":  `C:\Windows\wt.exe`,
		"cmd.exe": `C:\Windows\System32\cmd.exe`,
	}
	got := discoverWindowsApps(
		func(k string) string { return env[k] },
		func(name string) (string, error) {
			if p, ok := bins[name]; ok {
				return p, nil
			}
			return "", os.ErrNotExist
		},
		func(p string) bool { return existing[p] },
	)
	want := InstalledApps{
		Editors:   []string{"Visual Studio Code"},
		GitGUIs:   []string{"Fork"},
		Terminals: []string{"Windows Terminal", "Git Bash", "Command Prompt"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("discoverWindowsApps = %+v, want %+v", got, want)
	}
}

func TestShouldNotifyGitRelPath(t *testing.T) {
	yes := []string{
		"HEAD", "index", "packed-refs", "MERGE_HEAD",
		`refs\heads\main`, `refs\remotes\origin\main`, `refs\tags\v1.0.0`,
		`refs\stash`, `logs\HEAD`, `logs\refs\heads\main`,
		`worktrees\wt1\HEAD`, `rebase-merge\msgnum`,
	}
	for _, p := range yes {
		if !shouldNotifyGitRelPath(p) {
			t.Errorf("shouldNotifyGitRelPath(%q) = false, want true", p)
		}
	}
	no := []string{
		"", `index.lock`, `refs\heads\main.lock`,
		`refs\orca\checkpoint`, `logs\refs\orca\checkpoint`,
		`objects\ab\cdef0123`, `lfs\objects\12`, `COMMIT_EDITMSG`,
	}
	for _, p := range no {
		if shouldNotifyGitRelPath(p) {
			t.Errorf("shouldNotifyGitRelPath(%q) = true, want false", p)
		}
	}
}

func TestOpenURLValidation(t *testing.T) {
	for _, bad := range []string{"", "file:///etc/passwd", "javascript:alert(1)", "ftp://example.com", "https://"} {
		if err := OpenURL(t.Context(), bad); err == nil {
			t.Errorf("OpenURL(%q) unexpectedly succeeded", bad)
		}
	}
}
