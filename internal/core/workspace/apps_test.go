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
