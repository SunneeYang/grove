package config

import (
	"math"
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
		UI: UIConfig{
			FontSize: 12, MonoFontSize: 12, Appearance: "system", HistorySort: "date", RepoSort: RepoSortGroup,
			DiffMode: DiffAuto, PullStrategy: "rebase", MergeStrategy: "default",
			StashSwitchReapply: true, NewBranchCheckout: true, CreateWorktreeNewBranch: true,
			GitFlowFinishDeleteBranch: true, GitFlowFinishCreateTag: true,
			FileTreeMode: true, ShowWorkspaceTree: true, ShowRepoNav: true,
			WorkspaceWidth: 300, RepoNavWidth: 245, ChangesWidth: 260, CommitFilesWidth: 260, HistoryTopPct: 52,
			ChangesUnstagedPct: 52,
		},
		Diff: DiffConfig{MaxFileBytes: 524288, MaxFileLines: 5000},
		Health: HealthConfig{
			WarnGitMB:            2048,
			WarnLFSmb:            1024,
			FSMonitorMinFiles:    10000,
			CleanableRefPrefixes: []string{"refs/t3/", "refs/jj/", "refs/codex/", "refs/codex-backup/"},
			ProtectedRefPrefixes: []string{"refs/heads/", "refs/remotes/", "refs/tags/", "refs/stash", "refs/orca/", "refs/archive/"},
		},
		External:     ExternalConfig{Editor: "Cursor", GitGUI: "Fork", Terminal: "Terminal"},
		Groups:       GroupsConfig{Order: []string{"pineapple", "miwu", "common", "other"}, HiddenRepos: []string{}},
		Git:          GitConfig{Source: GitSourceAuto},
		Update:       UpdateConfig{Policy: UpdatePolicyNotify},
		RemoteServer: RemoteServerConfig{Port: DefaultRemoteServerPort},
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
	if cfg.UI != Default().UI {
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
	want := Default().UI
	want.FontSize = 18
	if err != nil || loaded.UI != want {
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

func TestHistorySortConfig(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	for _, order := range []string{"", "date", "topo"} {
		cfg := Default()
		cfg.UI.HistorySort = order
		if err := Save(path, cfg); err != nil {
			t.Fatal(err)
		}
		loaded, err := Load(path)
		if err != nil {
			t.Fatal(err)
		}
		want := order
		if want == "" {
			want = "date"
		}
		if loaded.UI.HistorySort != want {
			t.Errorf("saved sort %q loaded as %q, want %q", order, loaded.UI.HistorySort, want)
		}
	}
	cfg := Default()
	cfg.UI.HistorySort = "other"
	if err := cfg.Validate(); err == nil || !strings.Contains(err.Error(), "ui.history_sort") {
		t.Fatalf("invalid sort error = %v", err)
	}
}

func TestLayoutAndViewPreferencesRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	cfg := Default()
	cfg.UI.DiffMode = DiffUnified
	cfg.UI.FileTreeMode, cfg.UI.ShowWorkspaceTree, cfg.UI.ShowRepoNav = false, false, false
	cfg.UI.WorkspaceWidth, cfg.UI.RepoNavWidth = 322.5, 181
	cfg.UI.ChangesWidth, cfg.UI.CommitFilesWidth, cfg.UI.HistoryTopPct = 430, 221, 73.5
	cfg.UI.ChangesUnstagedPct = 61.5
	if err := Save(path, cfg); err != nil {
		t.Fatal(err)
	}
	loaded, err := Load(path)
	if err != nil || loaded.UI != cfg.UI {
		t.Fatalf("saved preferences = %+v, %v; want %+v", loaded, err, cfg.UI)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range []string{
		"[ui]", `diff_mode = "unified"`, "file_tree_mode = false",
		"show_workspace_tree = false", "show_repo_nav = false",
		"workspace_width = 322.5", "repo_nav_width = 181",
		"changes_width = 430", "commit_files_width = 221", "history_top_pct = 73.5",
		"changes_unstaged_pct = 61.5",
	} {
		if !strings.Contains(string(data), line) {
			t.Errorf("saved config is missing %q", line)
		}
	}
}

func TestPullStrategyRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	for _, tc := range []struct{ configured, want string }{
		{"", "rebase"}, {"rebase", "rebase"}, {"ff_only", "ff_only"}, {"merge", "merge"},
	} {
		cfg := Default()
		cfg.UI.PullStrategy = tc.configured
		if err := cfg.Validate(); err != nil || cfg.UI.PullStrategy != tc.want {
			t.Fatalf("validate %q = %q, %v; want %q", tc.configured, cfg.UI.PullStrategy, err, tc.want)
		}
		if err := Save(path, cfg); err != nil {
			t.Fatal(err)
		}
		loaded, err := Load(path)
		if err != nil || loaded.UI.PullStrategy != tc.want {
			t.Fatalf("load %q = %+v, %v; want %q", tc.configured, loaded, err, tc.want)
		}
	}
	cfg := Default()
	cfg.UI.PullStrategy = "ff-only"
	if err := cfg.Validate(); err == nil || !strings.Contains(err.Error(), "ui.pull_strategy") {
		t.Fatalf("invalid pull strategy error = %v", err)
	}
}

func TestMergeStrategyAndDialogDefaultsRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	for _, tc := range []struct{ configured, want string }{
		{"", "default"}, {"default", "default"}, {"no_ff", "no_ff"}, {"ff_only", "ff_only"},
	} {
		cfg := Default()
		cfg.UI.MergeStrategy = tc.configured
		if err := cfg.Validate(); err != nil || cfg.UI.MergeStrategy != tc.want {
			t.Fatalf("validate %q = %q, %v; want %q", tc.configured, cfg.UI.MergeStrategy, err, tc.want)
		}
		if err := Save(path, cfg); err != nil {
			t.Fatal(err)
		}
		loaded, err := Load(path)
		if err != nil || loaded.UI.MergeStrategy != tc.want {
			t.Fatalf("load %q = %+v, %v; want %q", tc.configured, loaded, err, tc.want)
		}
	}
	cfg := Default()
	cfg.UI.MergeStrategy = "no-ff"
	if err := cfg.Validate(); err == nil || !strings.Contains(err.Error(), "ui.merge_strategy") {
		t.Fatalf("invalid merge strategy error = %v", err)
	}

	cfg = Default()
	cfg.UI.MergeStrategy = "no_ff"
	cfg.UI.CreateTagPush = true
	cfg.UI.PushAllTags = true
	cfg.UI.SaveStashIncludeUntracked = true
	cfg.UI.StashSwitchReapply = false
	cfg.UI.NewBranchCheckout = false
	cfg.UI.CreateWorktreeNewBranch = false
	cfg.UI.GitFlowFinishDeleteBranch = false
	cfg.UI.GitFlowFinishCreateTag = false
	if err := Save(path, cfg); err != nil {
		t.Fatal(err)
	}
	loaded, err := Load(path)
	if err != nil || loaded.UI != cfg.UI {
		t.Fatalf("remembered dialog defaults round-trip = %+v, %v; want %+v", loaded, err, cfg.UI)
	}
}

func TestValidateLayoutAndDiffMode(t *testing.T) {
	cfg := Default()
	cfg.UI = UIConfig{FontSize: 12, MonoFontSize: 12}
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	want := Default().UI
	want.FileTreeMode, want.ShowWorkspaceTree, want.ShowRepoNav = false, false, false
	want.StashSwitchReapply, want.NewBranchCheckout, want.CreateWorktreeNewBranch = false, false, false
	want.GitFlowFinishDeleteBranch, want.GitFlowFinishCreateTag = false, false
	if cfg.UI != want {
		t.Fatalf("normalized partial preferences = %+v; want %+v", cfg.UI, want)
	}
	for _, tc := range []struct{ raw, want string }{
		{"", DiffAuto}, {"auto", DiffAuto}, {DiffUnified, DiffUnified}, {DiffSideBySide, DiffSideBySide},
	} {
		check := Default()
		check.UI.DiffMode = tc.raw
		if err := check.Validate(); err != nil || check.UI.DiffMode != tc.want {
			t.Fatalf("diff_mode %q validated to %q (%v), want %q", tc.raw, check.UI.DiffMode, err, tc.want)
		}
	}
	for _, tc := range []struct {
		name   string
		change func(*UIConfig)
	}{
		{"diff_mode", func(ui *UIConfig) { ui.DiffMode = "split" }},
		{"workspace_width", func(ui *UIConfig) { ui.WorkspaceWidth = 441 }},
		{"repo_nav_width", func(ui *UIConfig) { ui.RepoNavWidth = -10 }},
		{"changes_width", func(ui *UIConfig) { ui.ChangesWidth = 179 }},
		{"changes_unstaged_pct_low", func(ui *UIConfig) { ui.ChangesUnstagedPct = 19 }},
		{"changes_unstaged_pct_high", func(ui *UIConfig) { ui.ChangesUnstagedPct = 81 }},
		{"changes_unstaged_pct_nonfinite", func(ui *UIConfig) { ui.ChangesUnstagedPct = float32(math.NaN()) }},
		{"commit_files_width", func(ui *UIConfig) { ui.CommitFilesWidth = 481 }},
		{"history_top_pct", func(ui *UIConfig) { ui.HistoryTopPct = 81 }},
		{"nonfinite", func(ui *UIConfig) { ui.HistoryTopPct = float32(math.NaN()) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := Default()
			tc.change(&cfg.UI)
			if err := cfg.Validate(); err == nil {
				t.Fatalf("accepted invalid preferences: %+v", cfg.UI)
			}
		})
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

func TestExternalEditorsAndWhitespaceRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "grove.toml")
	cfg := Default()
	cfg.UI.IgnoreWhitespace = true
	cfg.External = ExternalConfig{Editor: "Antigravity IDE", ExtraEditors: []string{"Visual Studio Code", "Zed"}, GitGUI: "Tower", Terminal: "Ghostty"}
	if err := Save(path, cfg); err != nil {
		t.Fatal(err)
	}
	got, err := Load(path)
	if err != nil || !got.UI.IgnoreWhitespace || !reflect.DeepEqual(got.External, cfg.External) {
		t.Fatalf("round trip = %+v, %v", got, err)
	}
	clone := got.Clone()
	clone.External.ExtraEditors[0] = "changed"
	if got.External.ExtraEditors[0] != "Visual Studio Code" {
		t.Fatal("cloning config aliases extra editors")
	}
}

func TestShortcutsRoundTripAndClone(t *testing.T) {
	path := filepath.Join(t.TempDir(), "grove.toml")

	// Empty or nil shortcuts omit the [shortcuts] section.
	for _, empty := range []map[string]string{nil, {}} {
		cfg := Default()
		cfg.Shortcuts = empty
		if err := Save(path, cfg); err != nil {
			t.Fatal(err)
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(raw), "[shortcuts]") {
			t.Fatalf("empty shortcuts wrote [shortcuts] section:\n%s", raw)
		}
		loaded, err := Load(path)
		if err != nil || len(loaded.Shortcuts) != 0 {
			t.Fatalf("Load empty shortcuts = %+v, %v", loaded, err)
		}
	}

	// Custom overrides and explicit "" unbinds round-trip cleanly.
	cfg := Default()
	cfg.Shortcuts = map[string]string{
		"fetch":              "CmdOrCtrl+F",
		"pull":               "",
		"unknown_future_cmd": "Not+Valid",
	}
	if err := Save(path, cfg); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range []string{"[shortcuts]", `fetch = "CmdOrCtrl+F"`, `pull = ""`, `unknown_future_cmd = "Not+Valid"`} {
		if !strings.Contains(string(raw), line) {
			t.Errorf("saved config missing %q:\n%s", line, raw)
		}
	}
	loaded, err := Load(path)
	if err != nil {
		t.Fatalf("Load tolerant shortcuts failed: %v", err)
	}
	if !reflect.DeepEqual(loaded.Shortcuts, cfg.Shortcuts) {
		t.Fatalf("loaded shortcuts = %#v, want %#v", loaded.Shortcuts, cfg.Shortcuts)
	}

	// Clone deep-copies Shortcuts so edits do not alias the source.
	clone := loaded.Clone()
	clone.Shortcuts["fetch"] = "Alt+CmdOrCtrl+F"
	clone.Shortcuts["push"] = ""
	if loaded.Shortcuts["fetch"] != "CmdOrCtrl+F" {
		t.Fatalf("Clone aliased Shortcuts[fetch]: %q", loaded.Shortcuts["fetch"])
	}
	if _, exists := loaded.Shortcuts["push"]; exists {
		t.Fatal("Clone aliased Shortcuts map insertion")
	}
}

func TestGitConfigNormalizeValidateAndRoundTrip(t *testing.T) {
	home := testHome(t)
	path := filepath.Join(home, "grove.toml")

	// Empty source defaults to auto; whitespace and casing normalize; ~ expands.
	raw := `
[git]
source = "  CUSTOM "
git_path = " ~/bin/git "
ssh_key_path = " ~/.ssh/id_ed25519 "
`
	if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	loaded, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	wantGit := GitConfig{
		Source:     GitSourceCustom,
		GitPath:    filepath.Join(home, "bin", "git"),
		SSHKeyPath: filepath.Join(home, ".ssh", "id_ed25519"),
	}
	if loaded.Git != wantGit {
		t.Fatalf("loaded.Git = %+v, want %+v", loaded.Git, wantGit)
	}

	// Save & reload round-trip, and Clone copies Git independently.
	if err := Save(path, loaded); err != nil {
		t.Fatal(err)
	}
	reloaded, err := Load(path)
	if err != nil || reloaded.Git != wantGit {
		t.Fatalf("reloaded.Git = %+v, err = %v", reloaded, err)
	}
	clone := reloaded.Clone()
	clone.Git.Source = GitSourceSystem
	clone.Git.GitPath = "/other/git"
	clone.Git.SSHKeyPath = "/other/key"
	if reloaded.Git != wantGit {
		t.Fatalf("Clone mutated original GitConfig: %+v", reloaded.Git)
	}

	// Empty source defaults to auto across valid sources.
	for _, tc := range []struct {
		source string
		path   string
		want   string
	}{
		{"", "", GitSourceAuto},
		{"auto", "", GitSourceAuto},
		{"bundled", "", GitSourceBundled},
		{"system", "", GitSourceSystem},
		{"custom", "/usr/bin/git", GitSourceCustom},
	} {
		cfg := Default()
		cfg.Git = GitConfig{Source: tc.source, GitPath: tc.path}
		if err := cfg.Normalize(); err != nil || cfg.Git.Source != tc.want {
			t.Errorf("Normalize(%q) = %q, %v; want %q", tc.source, cfg.Git.Source, err, tc.want)
		}
	}

	// Invalid cases rejected.
	for _, tc := range []struct {
		name string
		git  GitConfig
		sub  string
	}{
		{"invalid_source", GitConfig{Source: "portable"}, "git.source"},
		{"custom_missing_path", GitConfig{Source: GitSourceCustom, GitPath: "   "}, "git.git_path"},
		{"nul_git_path", GitConfig{Source: GitSourceAuto, GitPath: "/bin/git\x00x"}, "git.git_path"},
		{"nul_ssh_key_path", GitConfig{Source: GitSourceAuto, SSHKeyPath: "~/.ssh/id\x00key"}, "git.ssh_key_path"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := Default()
			cfg.Git = tc.git
			if err := cfg.Validate(); err == nil || !strings.Contains(err.Error(), tc.sub) {
				t.Fatalf("Validate(%+v) = %v, want error containing %q", tc.git, err, tc.sub)
			}
		})
	}
}

func TestRemoteConfigRoundTripCloneAndNoRemoteHomeExpansion(t *testing.T) {
	home := testHome(t)
	path := filepath.Join(home, "grove.toml")

	// Omitted [remote_server] and [[hosts]] keep full backward compatibility.
	if err := os.WriteFile(path, []byte("roots = [\"~/work\"]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	legacy, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if legacy.RemoteServer.Enabled || legacy.RemoteServer.Port != DefaultRemoteServerPort || len(legacy.RemoteServer.ListenAddrs) != 0 || len(legacy.Hosts) != 0 {
		t.Fatalf("legacy load remote config = server:%+v hosts:%+v", legacy.RemoteServer, legacy.Hosts)
	}

	raw := `
roots = ["~/local-work"]

[remote_server]
enabled = true
port = 0
listen_addrs = ["100.64.0.12", "192.168.1.5:29418"]

[[hosts]]
id = "win-workstation"
name = "Windows Workstation"
kind = "PEER"
enabled = true
address = "100.64.0.12:29418"
cert_fingerprint = "sha256:9a3f"

[[hosts]]
id = "linux-build-01"
name = "Linux Build Server"
kind = "ssh"
enabled = true
ssh_target = "dev@build-01"
roots = ["~/work", "/srv/repos"]
allow_auto_start = true
remote_bin = "~/.grove/bin/grove"
upload_source = "https://mirror.internal/grove.tar.gz"
`
	if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	loaded, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.RemoteServer.Port != DefaultRemoteServerPort || !loaded.RemoteServer.Enabled {
		t.Fatalf("loaded.RemoteServer = %+v", loaded.RemoteServer)
	}
	if len(loaded.Hosts) != 2 {
		t.Fatalf("len(loaded.Hosts) = %d, want 2", len(loaded.Hosts))
	}
	if loaded.Hosts[0].Kind != HostKindPeer || loaded.Hosts[0].Address != "100.64.0.12:29418" {
		t.Fatalf("peer host = %+v", loaded.Hosts[0])
	}
	sshHost := loaded.Hosts[1]
	// Remote tildes MUST NOT be expanded using local HOME.
	if sshHost.Roots[0] != "~/work" || sshHost.RemoteBin != "~/.grove/bin/grove" {
		t.Fatalf("remote tilde paths were expanded: roots=%v remote_bin=%q", sshHost.Roots, sshHost.RemoteBin)
	}
	if loaded.Roots[0] != filepath.Join(home, "local-work") {
		t.Fatalf("local root was not expanded: %q", loaded.Roots[0])
	}

	// Save & reload round-trip.
	if err := Save(path, loaded); err != nil {
		t.Fatal(err)
	}
	reloaded, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(reloaded.RemoteServer, loaded.RemoteServer) || !reflect.DeepEqual(reloaded.Hosts, loaded.Hosts) {
		t.Fatalf("round-trip mismatch:\ngot  server=%+v hosts=%+v\nwant server=%+v hosts=%+v",
			reloaded.RemoteServer, reloaded.Hosts, loaded.RemoteServer, loaded.Hosts)
	}

	// Clone deep-copies ListenAddrs, Hosts, and each HostConfig.Roots.
	clone := reloaded.Clone()
	clone.RemoteServer.ListenAddrs[0] = "127.0.0.1"
	clone.Hosts[0].Name = "Mutated"
	clone.Hosts[1].Roots[0] = "/mutated"
	if reloaded.RemoteServer.ListenAddrs[0] != "100.64.0.12" {
		t.Fatalf("Clone aliased RemoteServer.ListenAddrs: %v", reloaded.RemoteServer.ListenAddrs)
	}
	if reloaded.Hosts[0].Name != "Windows Workstation" || reloaded.Hosts[1].Roots[0] != "~/work" {
		t.Fatalf("Clone aliased Hosts: %+v", reloaded.Hosts)
	}
}

func TestRemoteConfigValidation(t *testing.T) {
	validPeer := HostConfig{ID: "win", Name: "Win", Kind: HostKindPeer, Enabled: true, Address: "100.64.0.12:29418"}
	validSSH := HostConfig{ID: "lin", Name: "Lin", Kind: HostKindSSH, Enabled: true, SSHTarget: "dev@build-01"}

	cases := []struct {
		name   string
		mutate func(*Config)
		sub    string
	}{
		{"port_negative", func(c *Config) { c.RemoteServer.Port = -1 }, "remote_server.port"},
		{"port_too_high", func(c *Config) { c.RemoteServer.Port = 65536 }, "remote_server.port"},
		{"listen_addr_empty", func(c *Config) { c.RemoteServer.ListenAddrs = []string{"  "} }, "remote_server.listen_addrs"},
		{"listen_addr_ctrl", func(c *Config) { c.RemoteServer.ListenAddrs = []string{"127.0.0.1\n"} }, "remote_server.listen_addrs"},
		{"host_empty_id", func(c *Config) { h := validPeer; h.ID = " "; c.Hosts = []HostConfig{h} }, "hosts[0].id"},
		{"host_local_id", func(c *Config) { h := validPeer; h.ID = "local"; c.Hosts = []HostConfig{h} }, "local"},
		{"host_dup_id", func(c *Config) { c.Hosts = []HostConfig{validPeer, validPeer} }, "duplicated"},
		{"host_ctrl_id", func(c *Config) { h := validPeer; h.ID = "win\x001"; c.Hosts = []HostConfig{h} }, "hosts[0].id"},
		{"host_ctrl_name", func(c *Config) { h := validPeer; h.Name = "Win\x1b"; c.Hosts = []HostConfig{h} }, "hosts[0].name"},
		{"host_bad_kind", func(c *Config) { h := validPeer; h.Kind = "rdp"; c.Hosts = []HostConfig{h} }, "hosts[0].kind"},
		{"peer_missing_addr", func(c *Config) { h := validPeer; h.Address = ""; c.Hosts = []HostConfig{h} }, "hosts[0].address"},
		{"peer_ctrl_addr", func(c *Config) { h := validPeer; h.Address = "1.2.3.4\r"; c.Hosts = []HostConfig{h} }, "hosts[0].address"},
		{"peer_ctrl_fp", func(c *Config) { h := validPeer; h.CertFingerprint = "sha256:ab\x00"; c.Hosts = []HostConfig{h} }, "cert_fingerprint"},
		{"ssh_missing_target", func(c *Config) { h := validSSH; h.SSHTarget = ""; c.Hosts = []HostConfig{h} }, "ssh_target"},
		{"ssh_dash_target", func(c *Config) { h := validSSH; h.SSHTarget = "-oProxyCommand=evil"; c.Hosts = []HostConfig{h} }, "ssh_target"},
		{"ssh_space_target", func(c *Config) { h := validSSH; h.SSHTarget = "dev@host extra"; c.Hosts = []HostConfig{h} }, "ssh_target"},
		{"ssh_tab_target", func(c *Config) { h := validSSH; h.SSHTarget = "dev@host\t"; c.Hosts = []HostConfig{h} }, "ssh_target"},
		{"ssh_ctrl_target", func(c *Config) { h := validSSH; h.SSHTarget = "dev@host\x00"; c.Hosts = []HostConfig{h} }, "ssh_target"},
		{"remote_bin_nul", func(c *Config) { h := validSSH; h.RemoteBin = "/usr/bin/grove\x00"; c.Hosts = []HostConfig{h} }, "remote_bin"},
		{"upload_source_ctrl", func(c *Config) { h := validSSH; h.UploadSource = "https://x\n"; c.Hosts = []HostConfig{h} }, "upload_source"},
		{"host_root_empty", func(c *Config) { h := validSSH; h.Roots = []string{""}; c.Hosts = []HostConfig{h} }, "roots"},
		{"host_root_ctrl", func(c *Config) { h := validSSH; h.Roots = []string{"/work\x00a"}; c.Hosts = []HostConfig{h} }, "roots"},
		{"host_hidden_repo_empty", func(c *Config) { h := validSSH; h.HiddenRepos = []string{"  "}; c.Hosts = []HostConfig{h} }, "hidden_repos"},
		{"host_hidden_repo_ctrl", func(c *Config) { h := validSSH; h.HiddenRepos = []string{"/repo\n"}; c.Hosts = []HostConfig{h} }, "hidden_repos"},
		{"host_hidden_dir_empty", func(c *Config) { h := validSSH; h.HiddenDirs = []string{""}; c.Hosts = []HostConfig{h} }, "hidden_dirs"},
		{"host_hidden_dir_ctrl", func(c *Config) { h := validSSH; h.HiddenDirs = []string{"archive\x00"}; c.Hosts = []HostConfig{h} }, "hidden_dirs"},
		{"host_pinned_repo_empty", func(c *Config) { h := validSSH; h.PinnedRepos = []string{"\t"}; c.Hosts = []HostConfig{h} }, "pinned_repos"},
		{"host_pinned_repo_ctrl", func(c *Config) { h := validSSH; h.PinnedRepos = []string{"/repo\x1b"}; c.Hosts = []HostConfig{h} }, "pinned_repos"},
		{"host_collapsed_group_empty", func(c *Config) { h := validSSH; h.CollapsedGroups = []string{" "}; c.Hosts = []HostConfig{h} }, "collapsed_groups"},
		{"host_collapsed_group_ctrl", func(c *Config) { h := validSSH; h.CollapsedGroups = []string{"core\r"}; c.Hosts = []HostConfig{h} }, "collapsed_groups"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := Default()
			tc.mutate(cfg)
			if err := cfg.Validate(); err == nil || !strings.Contains(err.Error(), tc.sub) {
				t.Fatalf("Validate() = %v, want error containing %q", err, tc.sub)
			}
		})
	}
}

func TestRepoSortGroupsAndHostStateRoundTrip(t *testing.T) {
	home := testHome(t)
	path := filepath.Join(home, "grove.toml")

	// Empty omitempty slices are omitted on save.
	base := Default()
	if err := Save(path, base); err != nil {
		t.Fatal(err)
	}
	rawBase, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"hidden_dirs", "pinned_repos", "collapsed_groups", "collapsed_hosts"} {
		if strings.Contains(string(rawBase), key) {
			t.Errorf("empty config wrote omitempty key %q:\n%s", key, rawBase)
		}
	}

	// RepoSort validation & round-trip.
	for _, mode := range []string{"", RepoSortGroup, RepoSortActive} {
		cfg := Default()
		cfg.UI.RepoSort = mode
		if err := Save(path, cfg); err != nil {
			t.Fatal(err)
		}
		loaded, err := Load(path)
		if err != nil {
			t.Fatal(err)
		}
		want := mode
		if want == "" {
			want = RepoSortGroup
		}
		if loaded.UI.RepoSort != want {
			t.Errorf("repo_sort %q loaded as %q, want %q", mode, loaded.UI.RepoSort, want)
		}
	}
	invalid := Default()
	invalid.UI.RepoSort = "alpha"
	if err := invalid.Validate(); err == nil || !strings.Contains(err.Error(), "ui.repo_sort") {
		t.Fatalf("invalid repo_sort error = %v", err)
	}

	// Local groups and remote host slices: expansion, trimming, round-trip, and Clone isolation.
	raw := `
[ui]
repo_sort = "active"

[groups]
order = ["core", "other"]
hidden_repos = ["~/work/secret"]
hidden_dirs = ["~/work/archive", "legacy"]
pinned_repos = ["~/work/core/grove"]
collapsed_groups = ["legacy"]
collapsed_hosts = ["win-box"]

[[hosts]]
id = "win-box"
name = "Win Box"
kind = "peer"
enabled = true
address = "10.0.0.2:29418"
hidden_repos = ["  ~/remote/secret  ", "skip-me"]
hidden_dirs = ["  C:\\Work\\Archive  ", " old "]
pinned_repos = ["  ~/remote/pinned  "]
collapsed_groups = [" old "]
`
	if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	loaded, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.UI.RepoSort != RepoSortActive {
		t.Fatalf("loaded.UI.RepoSort = %q, want %q", loaded.UI.RepoSort, RepoSortActive)
	}
	wantDirs := []string{filepath.Join(home, "work", "archive"), "legacy"}
	wantPinned := []string{filepath.Join(home, "work", "core", "grove")}
	if !reflect.DeepEqual(loaded.Groups.HiddenDirs, wantDirs) || !reflect.DeepEqual(loaded.Groups.PinnedRepos, wantPinned) {
		t.Fatalf("local groups expansion mismatch: dirs=%v pinned=%v", loaded.Groups.HiddenDirs, loaded.Groups.PinnedRepos)
	}
	if !reflect.DeepEqual(loaded.Groups.CollapsedGroups, []string{"legacy"}) || !reflect.DeepEqual(loaded.Groups.CollapsedHosts, []string{"win-box"}) {
		t.Fatalf("local collapsed mismatch: groups=%v hosts=%v", loaded.Groups.CollapsedGroups, loaded.Groups.CollapsedHosts)
	}
	h := loaded.Hosts[0]
	// Remote entries are trimmed and never home-expanded.
	if !reflect.DeepEqual(h.HiddenRepos, []string{"~/remote/secret", "skip-me"}) ||
		!reflect.DeepEqual(h.HiddenDirs, []string{`C:\Work\Archive`, "old"}) ||
		!reflect.DeepEqual(h.PinnedRepos, []string{"~/remote/pinned"}) ||
		!reflect.DeepEqual(h.CollapsedGroups, []string{"old"}) {
		t.Fatalf("remote host slices = %+v", h)
	}

	if err := Save(path, loaded); err != nil {
		t.Fatal(err)
	}
	reloaded, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(reloaded, loaded) {
		t.Fatalf("round-trip mismatch:\ngot  %+v\nwant %+v", reloaded, loaded)
	}

	clone := reloaded.Clone()
	clone.Groups.HiddenDirs[0] = "mutated"
	clone.Groups.PinnedRepos[0] = "mutated"
	clone.Groups.CollapsedGroups[0] = "mutated"
	clone.Groups.CollapsedHosts[0] = "mutated"
	clone.Hosts[0].HiddenRepos[0] = "mutated"
	clone.Hosts[0].HiddenDirs[0] = "mutated"
	clone.Hosts[0].PinnedRepos[0] = "mutated"
	clone.Hosts[0].CollapsedGroups[0] = "mutated"
	if reloaded.Groups.HiddenDirs[0] == "mutated" ||
		reloaded.Groups.PinnedRepos[0] == "mutated" ||
		reloaded.Groups.CollapsedGroups[0] == "mutated" ||
		reloaded.Groups.CollapsedHosts[0] == "mutated" ||
		reloaded.Hosts[0].HiddenRepos[0] == "mutated" ||
		reloaded.Hosts[0].HiddenDirs[0] == "mutated" ||
		reloaded.Hosts[0].PinnedRepos[0] == "mutated" ||
		reloaded.Hosts[0].CollapsedGroups[0] == "mutated" {
		t.Fatalf("Clone aliased new group or host slices: %+v", reloaded)
	}
}

func TestHostIDRejectsColonAndReservedRelayFormat(t *testing.T) {
	for _, badID := range []string{"mac:1", "relay:mac:dev", ":bad"} {
		cfg := Default()
		cfg.Hosts = []HostConfig{{
			ID:        badID,
			Name:      "Bad",
			Kind:      HostKindSSH,
			SSHTarget: "dev@host",
		}}
		if err := cfg.Validate(); err == nil || !strings.Contains(err.Error(), "must not contain ':'") {
			t.Fatalf("Validate(%q) = %v, want ':' error", badID, err)
		}
	}
	cfg := Default()
	cfg.Hosts = []HostConfig{{
		ID:        "dev_01-box",
		Name:      "Dev",
		Kind:      HostKindSSH,
		SSHTarget: "dev@host",
	}}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("valid host ID rejected: %v", err)
	}
}

func TestUpdateConfigDefaultNormalizeAndRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "grove.toml")

	// Default policy is notify with empty skipped_version.
	def := Default()
	if def.Update.Policy != UpdatePolicyNotify || def.Update.SkippedVersion != "" {
		t.Fatalf("Default().Update = %+v, want policy=%q skipped=%q", def.Update, UpdatePolicyNotify, "")
	}

	// Valid policies and skipped_version round-trip cleanly.
	for _, tc := range []struct {
		rawPolicy, wantPolicy   string
		rawSkipped, wantSkipped string
	}{
		{"", UpdatePolicyNotify, "", ""},
		{"notify", UpdatePolicyNotify, "0.8.0", "0.8.0"},
		{"auto", UpdatePolicyAuto, "  0.9.0  ", "0.9.0"},
		{"  MANUAL ", UpdatePolicyManual, "\t1.0.0\n", "1.0.0"},
		{"bogus-policy", UpdatePolicyNotify, " 0.8.1 ", "0.8.1"},
	} {
		raw := "[update]\npolicy = \"" + tc.rawPolicy + "\"\nskipped_version = \"" + strings.ReplaceAll(tc.rawSkipped, "\n", "\\n") + "\"\n"
		if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
			t.Fatal(err)
		}
		loaded, err := Load(path)
		if err != nil {
			t.Fatalf("Load(%q) error: %v", tc.rawPolicy, err)
		}
		if loaded.Update.Policy != tc.wantPolicy || loaded.Update.SkippedVersion != tc.wantSkipped {
			t.Fatalf("Load(%q, %q) = %+v, want {%q %q}", tc.rawPolicy, tc.rawSkipped, loaded.Update, tc.wantPolicy, tc.wantSkipped)
		}
		if err := Save(path, loaded); err != nil {
			t.Fatalf("Save(%+v) error: %v", loaded.Update, err)
		}
		reloaded, err := Load(path)
		if err != nil || reloaded.Update != loaded.Update {
			t.Fatalf("round-trip = %+v (%v), want %+v", reloaded, err, loaded.Update)
		}
	}

	// Clone copies Update independently.
	cfg := Default()
	cfg.Update = UpdateConfig{Policy: UpdatePolicyAuto, SkippedVersion: "0.8.0"}
	clone := cfg.Clone()
	clone.Update.Policy = UpdatePolicyManual
	clone.Update.SkippedVersion = "0.9.0"
	if cfg.Update.Policy != UpdatePolicyAuto || cfg.Update.SkippedVersion != "0.8.0" {
		t.Fatalf("Clone mutated original UpdateConfig: %+v", cfg.Update)
	}
}

func TestLoadInteractiveAndNeedsOnboarding(t *testing.T) {
	home := testHome(t)
	defaultPath := filepath.Join(home, ".config", "grove", "config.toml")

	// Missing file clears default roots and triggers onboarding.
	resolved, cfg, exists, err := LoadInteractive("")
	if err != nil {
		t.Fatalf("LoadInteractive(\"\") error: %v", err)
	}
	if resolved != defaultPath || exists {
		t.Fatalf("LoadInteractive(\"\") = (%q, exists=%v), want (%q, false)", resolved, exists, defaultPath)
	}
	if len(cfg.Roots) != 0 || !cfg.NeedsOnboarding() {
		t.Fatalf("missing config should need onboarding: roots=%v hosts=%v", cfg.Roots, cfg.Hosts)
	}

	// Remote-only config (no local roots, one host) satisfies onboarding.
	remoteOnly := Default()
	remoteOnly.Roots = []string{}
	remoteOnly.Hosts = []HostConfig{{
		ID:        "linux-box",
		Name:      "Linux Box",
		Kind:      HostKindSSH,
		Enabled:   true,
		SSHTarget: "dev@linux-box",
	}}
	if err := Save(defaultPath, remoteOnly); err != nil {
		t.Fatal(err)
	}
	_, loaded, exists, err := LoadInteractive("")
	if err != nil || !exists {
		t.Fatalf("LoadInteractive(remote-only) = exists=%v err=%v", exists, err)
	}
	if len(loaded.Roots) != 0 || len(loaded.Hosts) != 1 || loaded.NeedsOnboarding() {
		t.Fatalf("remote-only config should satisfy onboarding: roots=%v hosts=%v", loaded.Roots, loaded.Hosts)
	}

	// Local-only config satisfies onboarding.
	localOnly := Default()
	localOnly.Roots = []string{filepath.Join(home, "work")}
	if err := Save(defaultPath, localOnly); err != nil {
		t.Fatal(err)
	}
	_, loaded, exists, err = LoadInteractive("")
	if err != nil || !exists || loaded.NeedsOnboarding() {
		t.Fatalf("local-only config should satisfy onboarding: exists=%v err=%v roots=%v", exists, err, loaded.Roots)
	}

	// Explicit empty roots and no hosts still needs onboarding.
	empty := Default()
	empty.Roots = []string{}
	if err := Save(defaultPath, empty); err != nil {
		t.Fatal(err)
	}
	_, loaded, exists, err = LoadInteractive("")
	if err != nil || !exists || !loaded.NeedsOnboarding() {
		t.Fatalf("empty config should need onboarding: exists=%v err=%v roots=%v hosts=%v", exists, err, loaded.Roots, loaded.Hosts)
	}

	var nilCfg *Config
	if !nilCfg.NeedsOnboarding() {
		t.Fatal("nil config should need onboarding")
	}
}
