package config

import (
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
)

func TestLoadDefaultMissing(t *testing.T) {
	home := testHome(t)
	cfg, err := LoadDefault()
	if err != nil {
		t.Fatal(err)
	}
	want := &Config{
		Roots:            []string{filepath.Join(home, "Documents", "work")},
		MaxScanDepth:     4,
		SkipDirs:         []string{"node_modules", "Library", "Temp", "Build", "Builds", "vendor", "dist", "target", ".scratch"},
		ScanConcurrency:  12,
		FetchConcurrency: 8,
		UI:               UIConfig{FontSize: 12, MonoFontSize: 12, Appearance: "system"},
		Diff:             DiffConfig{MaxFileBytes: 524288, MaxFileLines: 5000},
		Health: HealthConfig{
			WarnGitMB:            2048,
			WarnLFSmb:            1024,
			FSMonitorMinFiles:    10000,
			CleanableRefPrefixes: []string{"refs/t3/", "refs/jj/", "refs/codex/", "refs/codex-backup/"},
			ProtectedRefPrefixes: []string{"refs/heads/", "refs/remotes/", "refs/tags/", "refs/stash", "refs/orca/", "refs/archive/"},
		},
		External: ExternalConfig{Editor: "Cursor", GitGUI: "Fork", Terminal: "Terminal"},
		Groups:   GroupsConfig{Order: []string{"pineapple", "miwu", "common", "other"}, HiddenRepos: []string{}},
	}
	if !reflect.DeepEqual(cfg, want) {
		t.Fatalf("LoadDefault() = %+v, want %+v", cfg, want)
	}
	cfg.Roots[0] = "changed"
	if got := Default().Roots[0]; got != want.Roots[0] {
		t.Fatalf("new config shares defaults: %q", got)
	}
}

func TestLoadOverridesAndExpands(t *testing.T) {
	home := testHome(t)
	path := filepath.Join(home, "grove.toml")
	data := `
roots = ["~/code", "relative", "~"]
skip_dirs = []
max_scan_depth = 0
worktree_template = "~/worktrees/{branch}"

[diff]
max_file_lines = 200

[health]
warn_lfs_mb = 128
cleanable_ref_prefixes = []

[groups]
order = ["other"]
hidden_repos = ["~/code/foo", "bar"]
`
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load("~/grove.toml")
	if err != nil {
		t.Fatal(err)
	}
	want := Default()
	want.Roots = []string{filepath.Join(home, "code"), "relative", home}
	want.SkipDirs = []string{}
	want.MaxScanDepth = 0
	want.WorktreeTemplate = filepath.Join(home, "worktrees", "{branch}")
	want.Diff.MaxFileLines = 200
	want.Health.WarnLFSmb = 128
	want.Health.CleanableRefPrefixes = []string{}
	want.Groups.Order = []string{"other"}
	want.Groups.HiddenRepos = []string{filepath.Join(home, "code", "foo"), "bar"}
	if !reflect.DeepEqual(cfg, want) {
		t.Fatalf("Load() = %+v, want %+v", cfg, want)
	}
	if cfg.UI != (UIConfig{FontSize: 12, MonoFontSize: 12, Appearance: "system"}) {
		t.Fatalf("config without [ui] loaded font sizes %+v", cfg.UI)
	}
}

func TestDefaultFontConfig(t *testing.T) {
	home := testHome(t)
	path, err := DefaultPath()
	if err != nil || path != filepath.Join(home, ".config", "grove", "config.toml") {
		t.Fatalf("DefaultPath() = %q, %v", path, err)
	}
	cfg := Default()
	cfg.UI = UIConfig{FontSize: 10, MonoFontSize: 20}
	if err := SaveDefault(cfg); err != nil {
		t.Fatal(err)
	}
	loaded, err := LoadDefault()
	if err != nil || loaded.UI != cfg.UI {
		t.Fatalf("LoadDefault() = %+v, %v", loaded, err)
	}
	saved, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range []string{"[ui]", "font_size = 10", "mono_font_size = 20"} {
		if !strings.Contains(string(saved), line) {
			t.Errorf("saved config is missing %q", line)
		}
	}
	for _, tc := range []struct {
		ui    UIConfig
		field string
	}{
		{UIConfig{FontSize: 9, MonoFontSize: 12}, "ui.font_size"},
		{UIConfig{FontSize: 19, MonoFontSize: 12}, "ui.font_size"},
		{UIConfig{FontSize: 12, MonoFontSize: 9}, "ui.mono_font_size"},
		{UIConfig{FontSize: 12, MonoFontSize: 21}, "ui.mono_font_size"},
	} {
		cfg.UI = tc.ui
		if err := SaveDefault(cfg); err == nil || !strings.Contains(err.Error(), tc.field) {
			t.Errorf("SaveDefault(%+v) = %v, want error for %s", tc.ui, err, tc.field)
		}
	}
	after, err := os.ReadFile(path)
	if err != nil || string(after) != string(saved) {
		t.Fatalf("invalid save changed the config: %v", err)
	}
	if err := os.WriteFile(path, []byte("[ui]\nfont_size = 18\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	loaded, err = LoadDefault()
	if err != nil || loaded.UI != (UIConfig{FontSize: 18, MonoFontSize: 12, Appearance: "system"}) {
		t.Fatalf("partial [ui] config = %+v, %v", loaded, err)
	}
	if err := os.WriteFile(path, []byte("[ui]\nmono_font_size = 0\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadDefault(); err == nil {
		t.Fatal("LoadDefault accepted invalid mono_font_size")
	}
}

func TestAppearanceConfig(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	for _, mode := range []string{"", "system", "light", "dark"} {
		want := mode
		if want == "" {
			want = "system"
		}
		if err := os.WriteFile(path, []byte("[ui]\nappearance = \""+mode+"\"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		cfg, err := Load(path)
		if err != nil || cfg.UI.Appearance != want {
			t.Fatalf("load %q = %+v, %v", mode, cfg, err)
		}
		cfg.UI.Appearance = mode
		if err := Save(path, cfg); err != nil {
			t.Fatal(err)
		}
		saved, err := os.ReadFile(path)
		if err != nil || !strings.Contains(string(saved), "appearance = \""+want+"\"") {
			t.Fatalf("save %q = %s, %v", mode, saved, err)
		}
	}
	cfg := Default()
	cfg.UI.Appearance = "sepia"
	if err := Save(path, cfg); err == nil || !strings.Contains(err.Error(), "ui.appearance") {
		t.Fatalf("invalid appearance save = %v", err)
	}
	if loaded, err := Load(path); err != nil || loaded.UI.Appearance != "dark" {
		t.Fatalf("invalid save changed the file: %+v, %v", loaded, err)
	}
	if err := os.WriteFile(path, []byte("[ui]\nappearance = \"sepia\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path); err == nil || !strings.Contains(err.Error(), "ui.appearance") {
		t.Fatalf("invalid appearance load = %v", err)
	}
}

func TestSaveRoundTripAndPreservesExistingOnError(t *testing.T) {
	home := testHome(t)
	fullPath := filepath.Join(home, ".config", "grove", "config.toml")
	cfg := Default()
	cfg.Roots = []string{"~/repos"}
	cfg.Groups.HiddenRepos = []string{"skip"}
	cfg.Health.CleanableRefPrefixes = nil
	if err := Save(defaultPath, cfg); err != nil {
		t.Fatal(err)
	}
	saved, err := os.ReadFile(fullPath)
	if err != nil {
		t.Fatal(err)
	}
	loaded, err := LoadDefault()
	if err != nil {
		t.Fatal(err)
	}
	want := *cfg
	want.Roots = []string{filepath.Join(home, "repos")}
	want.Health.CleanableRefPrefixes = []string{}
	if !reflect.DeepEqual(loaded, &want) {
		t.Fatalf("round trip = %+v, want %+v", loaded, want)
	}
	cfg.FetchConcurrency = 0
	if err := Save(defaultPath, cfg); err == nil {
		t.Fatal("Save accepted zero fetch concurrency")
	}
	after, err := os.ReadFile(fullPath)
	if err != nil || string(after) != string(saved) {
		t.Fatalf("invalid save changed the file: %v", err)
	}
}

func TestLoadRejectsInvalidData(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	for _, data := range []string{"[diff", "scan_concurrency = 0", "roots = [\"\"]", "[diff]\nmax_file_bytes = -1"} {
		if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := Load(path); err == nil {
			t.Errorf("Load accepted %q", data)
		}
	}
}

func testHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	if runtime.GOOS == "windows" {
		t.Setenv("USERPROFILE", home)
	} else {
		t.Setenv("HOME", home)
	}
	return home
}
