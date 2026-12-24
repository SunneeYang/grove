package config

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode"

	"github.com/BurntSushi/toml"
)

const defaultPath = "~/.config/grove/config.toml"

const (
	DiffAuto       = ""
	DiffSideBySide = "side_by_side"
	DiffUnified    = "unified"

	RepoSortGroup  = "group"
	RepoSortActive = "active"

	GitSourceAuto    = "auto"
	GitSourceBundled = "bundled"
	GitSourceSystem  = "system"
	GitSourceCustom  = "custom"

	UpdatePolicyNotify = "notify"
	UpdatePolicyAuto   = "auto"
	UpdatePolicyManual = "manual"

	DefaultRemoteServerPort = 29418
	HostKindPeer            = "peer"
	HostKindSSH             = "ssh"

	WorkspaceDefaultWidth   float32 = 300
	WorkspaceMinWidth       float32 = 180
	WorkspaceMaxWidth       float32 = 440
	RepoNavDefaultWidth     float32 = 245
	RepoNavMinWidth         float32 = 170
	RepoNavMaxWidth         float32 = 380
	ChangesDefaultWidth     float32 = 260
	ChangesMinWidth         float32 = 180
	ChangesMaxWidth         float32 = 480
	CommitFilesDefaultWidth float32 = 260
	CommitFilesMinWidth     float32 = 180
	CommitFilesMaxWidth     float32 = 480
	HistoryTopDefaultPct    float32 = 52
	HistoryTopMinPct        float32 = 20
	HistoryTopMaxPct        float32 = 80

	ChangesUnstagedDefaultPct float32 = 52
	ChangesUnstagedMinPct     float32 = 20
	ChangesUnstagedMaxPct     float32 = 80
)

type Config struct {
	Roots            []string           `toml:"roots"`
	MaxScanDepth     int                `toml:"max_scan_depth"`
	SkipDirs         []string           `toml:"skip_dirs"`
	ScanConcurrency  int                `toml:"scan_concurrency"`
	FetchConcurrency int                `toml:"fetch_concurrency"`
	WorktreeTemplate string             `toml:"worktree_template,omitempty"`
	UI               UIConfig           `toml:"ui"`
	Diff             DiffConfig         `toml:"diff"`
	Health           HealthConfig       `toml:"health"`
	External         ExternalConfig     `toml:"external"`
	Groups           GroupsConfig       `toml:"groups"`
	Git              GitConfig          `toml:"git"`
	Update           UpdateConfig       `toml:"update,omitempty"`
	Shortcuts        map[string]string  `toml:"shortcuts,omitempty"`
	RemoteServer     RemoteServerConfig `toml:"remote_server,omitempty"`
	Hosts            []HostConfig       `toml:"hosts,omitempty"`
}

type RemoteServerConfig struct {
	Enabled       bool     `toml:"enabled,omitempty"`
	Port          int      `toml:"port,omitempty"`
	ListenAddrs   []string `toml:"listen_addrs,omitempty"`
	RelaySSHHosts bool     `toml:"relay_ssh_hosts,omitempty"`
}

type HostConfig struct {
	ID              string   `toml:"id"`
	Name            string   `toml:"name"`
	Kind            string   `toml:"kind"`
	Enabled         bool     `toml:"enabled"`
	Address         string   `toml:"address,omitempty"`
	CertFingerprint string   `toml:"cert_fingerprint,omitempty"`
	SSHTarget       string   `toml:"ssh_target,omitempty"`
	Roots           []string `toml:"roots,omitempty"`
	AllowAutoStart  bool     `toml:"allow_auto_start,omitempty"`
	RemoteBin       string   `toml:"remote_bin,omitempty"`
	UploadSource    string   `toml:"upload_source,omitempty"`
	HiddenRepos     []string `toml:"hidden_repos,omitempty"`
	HiddenDirs      []string `toml:"hidden_dirs,omitempty"`
	PinnedRepos     []string `toml:"pinned_repos,omitempty"`
	CollapsedGroups []string `toml:"collapsed_groups,omitempty"`
}

type GitConfig struct {
	Source     string `toml:"source,omitempty"`
	GitPath    string `toml:"git_path,omitempty"`
	SSHKeyPath string `toml:"ssh_key_path,omitempty"`
}

type UpdateConfig struct {
	Policy         string `toml:"policy,omitempty"`
	SkippedVersion string `toml:"skipped_version,omitempty"`
}

type UIConfig struct {
	IgnoreWhitespace  bool    `toml:"ignore_whitespace,omitempty"`
	IgnoreComments    bool    `toml:"ignore_comments,omitempty"`
	HideFormatting    bool    `toml:"hide_formatting,omitempty"`
	ShowInvisibles    bool    `toml:"show_invisibles,omitempty"`
	WordWrap          bool    `toml:"word_wrap,omitempty"`
	FontSize          int     `toml:"font_size"`
	MonoFontSize      int     `toml:"mono_font_size"`
	Appearance        string  `toml:"appearance,omitempty"`
	HistorySort       string  `toml:"history_sort,omitempty"`
	RepoSort          string  `toml:"repo_sort,omitempty"`
	DiffMode                  string  `toml:"diff_mode,omitempty"`
	PullStrategy              string  `toml:"pull_strategy,omitempty"`
	MergeStrategy             string  `toml:"merge_strategy,omitempty"`
	CreateTagPush             bool    `toml:"create_tag_push,omitempty"`
	PushAllTags               bool    `toml:"push_all_tags,omitempty"`
	SaveStashIncludeUntracked bool    `toml:"save_stash_include_untracked,omitempty"`
	StashSwitchReapply        bool    `toml:"stash_switch_reapply"`
	NewBranchCheckout         bool    `toml:"new_branch_checkout"`
	CreateWorktreeNewBranch   bool    `toml:"create_worktree_new_branch"`
	GitFlowFinishDeleteBranch bool    `toml:"gitflow_finish_delete_branch"`
	GitFlowFinishCreateTag    bool    `toml:"gitflow_finish_create_tag"`
	FileTreeMode              bool    `toml:"file_tree_mode"`
	ShowWorkspaceTree bool    `toml:"show_workspace_tree"`
	ShowRepoNav       bool    `toml:"show_repo_nav"`
	WorkspaceWidth    float32 `toml:"workspace_width"`
	RepoNavWidth      float32 `toml:"repo_nav_width"`
	ChangesWidth      float32 `toml:"changes_width"`
	CommitFilesWidth  float32 `toml:"commit_files_width"`
	HistoryTopPct     float32 `toml:"history_top_pct"`

	ChangesUnstagedPct float32 `toml:"changes_unstaged_pct"`
}

type DiffConfig struct {
	MaxFileBytes int64 `toml:"max_file_bytes"`
	MaxFileLines int   `toml:"max_file_lines"`
}

type HealthConfig struct {
	WarnGitMB            int      `toml:"warn_git_mb"`
	WarnLFSmb            int      `toml:"warn_lfs_mb"`
	FSMonitorMinFiles    int      `toml:"fsmonitor_min_files"`
	CleanableRefPrefixes []string `toml:"cleanable_ref_prefixes"`
	ProtectedRefPrefixes []string `toml:"protected_ref_prefixes"`
}

type ExternalConfig struct {
	ExtraEditors []string `toml:"extra_editors,omitempty"`
	Editor       string   `toml:"editor"`
	GitGUI       string   `toml:"git_gui"`
	Terminal     string   `toml:"terminal"`
}

type GroupsConfig struct {
	Order           []string `toml:"order"`
	HiddenRepos     []string `toml:"hidden_repos"`
	HiddenDirs      []string `toml:"hidden_dirs,omitempty"`
	PinnedRepos     []string `toml:"pinned_repos,omitempty"`
	CollapsedGroups []string `toml:"collapsed_groups,omitempty"`
	CollapsedHosts  []string `toml:"collapsed_hosts,omitempty"`
}

func Default() *Config {
	root := "~/Documents/work"
	if expanded, err := expandHome(root); err == nil {
		root = expanded
	}
	return &Config{
		Roots:            []string{root},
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
			WorkspaceWidth: WorkspaceDefaultWidth, RepoNavWidth: RepoNavDefaultWidth,
			ChangesWidth: ChangesDefaultWidth, ChangesUnstagedPct: ChangesUnstagedDefaultPct,
			CommitFilesWidth: CommitFilesDefaultWidth, HistoryTopPct: HistoryTopDefaultPct,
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
}

func DefaultPath() (string, error) {
	return expandHome(defaultPath)
}

func LoadDefault() (*Config, error) {
	return Load(defaultPath)
}

func SaveDefault(cfg *Config) error {
	return Save(defaultPath, cfg)
}

func Load(path string) (*Config, error) {
	path, err := expandHome(path)
	if err != nil {
		return nil, err
	}
	cfg := Default()
	if _, err := toml.DecodeFile(path, cfg); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("load config %q: %w", path, err)
	}
	if err := cfg.Normalize(); err != nil {
		return nil, fmt.Errorf("load config %q: %w", path, err)
	}
	return cfg, nil
}

// LoadInteractive resolves path (defaulting to ~/.config/grove/config.toml), loads the
// config, and clears default Roots when no config file exists yet so interactive clients
// enter onboarding instead of scanning an assumed directory.
func LoadInteractive(path string) (resolved string, cfg *Config, exists bool, err error) {
	if strings.TrimSpace(path) == "" {
		path = defaultPath
	}
	resolved, err = expandHome(path)
	if err != nil {
		return "", nil, false, err
	}
	cfg, err = Load(resolved)
	if err != nil {
		return "", nil, false, err
	}
	if _, statErr := os.Stat(resolved); errors.Is(statErr, fs.ErrNotExist) {
		cfg.Roots = nil
		return resolved, cfg, false, nil
	} else if statErr != nil {
		return "", nil, false, statErr
	}
	return resolved, cfg, true, nil
}

// NeedsOnboarding reports whether neither local workspace roots nor remote hosts are configured.
func (c *Config) NeedsOnboarding() bool {
	return c == nil || (len(c.Roots) == 0 && len(c.Hosts) == 0)
}

// Clone makes the slice fields safe to edit independently of the original.
func (c Config) Clone() Config {
	c.Roots = slices.Clone(c.Roots)
	c.External.ExtraEditors = slices.Clone(c.External.ExtraEditors)
	c.SkipDirs = slices.Clone(c.SkipDirs)
	c.Health.CleanableRefPrefixes = slices.Clone(c.Health.CleanableRefPrefixes)
	c.Health.ProtectedRefPrefixes = slices.Clone(c.Health.ProtectedRefPrefixes)
	c.Groups.Order = slices.Clone(c.Groups.Order)
	c.Groups.HiddenRepos = slices.Clone(c.Groups.HiddenRepos)
	c.Groups.HiddenDirs = slices.Clone(c.Groups.HiddenDirs)
	c.Groups.PinnedRepos = slices.Clone(c.Groups.PinnedRepos)
	c.Groups.CollapsedGroups = slices.Clone(c.Groups.CollapsedGroups)
	c.Groups.CollapsedHosts = slices.Clone(c.Groups.CollapsedHosts)
	c.Shortcuts = maps.Clone(c.Shortcuts)
	c.RemoteServer.ListenAddrs = slices.Clone(c.RemoteServer.ListenAddrs)
	if c.Hosts != nil {
		hosts := make([]HostConfig, len(c.Hosts))
		for i, h := range c.Hosts {
			h.Roots = slices.Clone(h.Roots)
			h.HiddenRepos = slices.Clone(h.HiddenRepos)
			h.HiddenDirs = slices.Clone(h.HiddenDirs)
			h.PinnedRepos = slices.Clone(h.PinnedRepos)
			h.CollapsedGroups = slices.Clone(h.CollapsedGroups)
			hosts[i] = h
		}
		c.Hosts = hosts
	}
	return c
}

// Normalize validates a config and expands home-relative paths for live use.
func (c *Config) Normalize() error {
	if err := c.Validate(); err != nil {
		return err
	}
	var err error
	for _, paths := range [][]string{c.Roots, c.Groups.HiddenRepos, c.Groups.HiddenDirs, c.Groups.PinnedRepos} {
		for i := range paths {
			paths[i], err = expandHome(paths[i])
			if err != nil {
				return err
			}
		}
	}
	for _, value := range []*string{
		&c.WorktreeTemplate, &c.External.Editor, &c.External.GitGUI, &c.External.Terminal,
		&c.Git.GitPath, &c.Git.SSHKeyPath,
	} {
		*value, err = expandHome(*value)
		if err != nil {
			return err
		}
	}
	return nil
}

func Save(path string, cfg *Config) error {
	if err := cfg.Validate(); err != nil {
		return fmt.Errorf("save config %q: %w", path, err)
	}
	path, err := expandHome(path)
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	file, err := os.CreateTemp(dir, ".grove-*.toml")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	saved := *cfg
	// Encode cleared lists explicitly so loading does not restore their defaults.
	for _, list := range []*[]string{
		&saved.Roots, &saved.SkipDirs, &saved.Health.CleanableRefPrefixes,
		&saved.Health.ProtectedRefPrefixes, &saved.Groups.Order, &saved.Groups.HiddenRepos,
	} {
		if *list == nil {
			*list = []string{}
		}
	}
	encodeErr := toml.NewEncoder(file).Encode(saved)
	closeErr := file.Close()
	if err := errors.Join(encodeErr, closeErr); err != nil {
		return fmt.Errorf("save config %q: %w", path, err)
	}
	return os.Rename(file.Name(), path)
}

// Validate checks configuration values and fills in omitted preferences.
func (c *Config) Validate() error {
	if c != nil && c.UI.DiffMode == "auto" {
		c.UI.DiffMode = DiffAuto
	}
	switch {
	case c == nil:
		return errors.New("config is nil")
	case c.MaxScanDepth < 0:
		return errors.New("max_scan_depth must be non-negative")
	case c.ScanConcurrency < 1 || c.FetchConcurrency < 1:
		return errors.New("scan_concurrency and fetch_concurrency must be positive")
	case c.UI.FontSize < 10 || c.UI.FontSize > 18:
		return errors.New("ui.font_size must be between 10 and 18")
	case c.UI.MonoFontSize < 10 || c.UI.MonoFontSize > 20:
		return errors.New("ui.mono_font_size must be between 10 and 20")
	case c.UI.Appearance != "" && c.UI.Appearance != "system" && c.UI.Appearance != "light" && c.UI.Appearance != "dark":
		return errors.New("ui.appearance must be system, light, or dark")
	case c.UI.HistorySort != "" && c.UI.HistorySort != "date" && c.UI.HistorySort != "topo":
		return errors.New("ui.history_sort must be date or topo")
	case c.UI.RepoSort != "" && c.UI.RepoSort != RepoSortGroup && c.UI.RepoSort != RepoSortActive:
		return errors.New("ui.repo_sort must be group or active")
	case c.UI.DiffMode != DiffAuto && c.UI.DiffMode != DiffSideBySide && c.UI.DiffMode != DiffUnified:
		return errors.New("ui.diff_mode must be auto, side_by_side, or unified")
	case c.UI.PullStrategy != "" && c.UI.PullStrategy != "rebase" && c.UI.PullStrategy != "ff_only" && c.UI.PullStrategy != "merge":
		return errors.New("ui.pull_strategy must be rebase, ff_only, or merge")
	case c.UI.MergeStrategy != "" && c.UI.MergeStrategy != "default" && c.UI.MergeStrategy != "no_ff" && c.UI.MergeStrategy != "ff_only":
		return errors.New("ui.merge_strategy must be default, no_ff, or ff_only")
	case c.Diff.MaxFileBytes < 1 || c.Diff.MaxFileLines < 1:
		return errors.New("diff.max_file_bytes and diff.max_file_lines must be positive")
	case c.Health.WarnGitMB < 0 || c.Health.WarnLFSmb < 0 || c.Health.FSMonitorMinFiles < 0:
		return errors.New("health thresholds must be non-negative")
	}
	for _, root := range c.Roots {
		if strings.TrimSpace(root) == "" {
			return errors.New("roots must not contain an empty path")
		}
	}
	c.Git.Source = strings.ToLower(strings.TrimSpace(c.Git.Source))
	c.Git.GitPath = strings.TrimSpace(c.Git.GitPath)
	c.Git.SSHKeyPath = strings.TrimSpace(c.Git.SSHKeyPath)
	switch c.Git.Source {
	case "":
		c.Git.Source = GitSourceAuto
	case GitSourceAuto, GitSourceBundled, GitSourceSystem, GitSourceCustom:
	default:
		return errors.New("git.source must be auto, bundled, system, or custom")
	}
	if strings.IndexByte(c.Git.GitPath, 0) >= 0 {
		return errors.New("git.git_path must not contain NUL bytes")
	}
	if strings.IndexByte(c.Git.SSHKeyPath, 0) >= 0 {
		return errors.New("git.ssh_key_path must not contain NUL bytes")
	}
	if c.Git.Source == GitSourceCustom && c.Git.GitPath == "" {
		return errors.New("git.git_path is required when git.source is custom")
	}
	c.Update.Policy = strings.ToLower(strings.TrimSpace(c.Update.Policy))
	switch c.Update.Policy {
	case UpdatePolicyNotify, UpdatePolicyAuto, UpdatePolicyManual:
	default:
		c.Update.Policy = UpdatePolicyNotify
	}
	c.Update.SkippedVersion = strings.TrimSpace(c.Update.SkippedVersion)
	if err := c.validateRemote(); err != nil {
		return err
	}
	if c.UI.Appearance == "" {
		c.UI.Appearance = "system"
	}
	if c.UI.HistorySort == "" {
		c.UI.HistorySort = "date"
	}
	if c.UI.RepoSort == "" {
		c.UI.RepoSort = RepoSortGroup
	}
	if c.UI.PullStrategy == "" {
		c.UI.PullStrategy = "rebase"
	}
	if c.UI.MergeStrategy == "" {
		c.UI.MergeStrategy = "default"
	}
	for _, field := range []struct {
		name                   string
		value                  *float32
		fallback, lower, upper float32
	}{
		{"workspace_width", &c.UI.WorkspaceWidth, WorkspaceDefaultWidth, WorkspaceMinWidth, WorkspaceMaxWidth},
		{"repo_nav_width", &c.UI.RepoNavWidth, RepoNavDefaultWidth, RepoNavMinWidth, RepoNavMaxWidth},
		{"changes_width", &c.UI.ChangesWidth, ChangesDefaultWidth, ChangesMinWidth, ChangesMaxWidth},
		{"changes_unstaged_pct", &c.UI.ChangesUnstagedPct, ChangesUnstagedDefaultPct, ChangesUnstagedMinPct, ChangesUnstagedMaxPct},
		{"commit_files_width", &c.UI.CommitFilesWidth, CommitFilesDefaultWidth, CommitFilesMinWidth, CommitFilesMaxWidth},
		{"history_top_pct", &c.UI.HistoryTopPct, HistoryTopDefaultPct, HistoryTopMinPct, HistoryTopMaxPct},
	} {
		if *field.value == 0 {
			*field.value = field.fallback
		}
		if !(*field.value >= field.lower && *field.value <= field.upper) {
			return fmt.Errorf("ui.%s must be between %g and %g", field.name, field.lower, field.upper)
		}
	}
	return nil
}

func (c *Config) validateRemote() error {
	if c.RemoteServer.Port == 0 {
		c.RemoteServer.Port = DefaultRemoteServerPort
	}
	if c.RemoteServer.Port < 1 || c.RemoteServer.Port > 65535 {
		return errors.New("remote_server.port must be between 1 and 65535")
	}
	for i := range c.RemoteServer.ListenAddrs {
		raw := c.RemoteServer.ListenAddrs[i]
		if hasControlChar(raw) {
			return errors.New("remote_server.listen_addrs must not contain control characters")
		}
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			return errors.New("remote_server.listen_addrs must not contain an empty address")
		}
		c.RemoteServer.ListenAddrs[i] = trimmed
	}
	seenIDs := make(map[string]struct{}, len(c.Hosts))
	for i := range c.Hosts {
		h := &c.Hosts[i]
		if hasControlChar(h.ID) {
			return fmt.Errorf("hosts[%d].id must not contain control characters", i)
		}
		h.ID = strings.TrimSpace(h.ID)
		if h.ID == "" {
			return fmt.Errorf("hosts[%d].id is required", i)
		}
		if h.ID == "local" {
			return fmt.Errorf("hosts[%d].id must not be %q", i, "local")
		}
		if strings.ContainsRune(h.ID, ':') {
			return fmt.Errorf("hosts[%d].id %q must not contain ':' (replace ':' with '-' in config.toml)", i, h.ID)
		}
		if _, dup := seenIDs[h.ID]; dup {
			return fmt.Errorf("hosts[%d].id %q is duplicated", i, h.ID)
		}
		seenIDs[h.ID] = struct{}{}
		if hasControlChar(h.Name) {
			return fmt.Errorf("hosts[%d].name must not contain control characters", i)
		}
		h.Name = strings.TrimSpace(h.Name)
		h.Kind = strings.ToLower(strings.TrimSpace(h.Kind))
		switch h.Kind {
		case HostKindPeer:
			if hasControlChar(h.Address) {
				return fmt.Errorf("hosts[%d].address must not contain control characters", i)
			}
			h.Address = strings.TrimSpace(h.Address)
			if h.Address == "" {
				return fmt.Errorf("hosts[%d].address is required for peer host %q", i, h.ID)
			}
			if hasControlChar(h.CertFingerprint) {
				return fmt.Errorf("hosts[%d].cert_fingerprint must not contain control characters", i)
			}
			h.CertFingerprint = strings.TrimSpace(h.CertFingerprint)
		case HostKindSSH:
			if hasControlChar(h.SSHTarget) || hasWhitespace(h.SSHTarget) {
				return fmt.Errorf("hosts[%d].ssh_target must not contain whitespace or control characters", i)
			}
			if h.SSHTarget == "" {
				return fmt.Errorf("hosts[%d].ssh_target is required for ssh host %q", i, h.ID)
			}
			if strings.HasPrefix(h.SSHTarget, "-") {
				return fmt.Errorf("hosts[%d].ssh_target must not start with '-'", i)
			}
		default:
			return fmt.Errorf("hosts[%d].kind must be %q or %q", i, HostKindPeer, HostKindSSH)
		}
		if hasControlChar(h.RemoteBin) {
			return fmt.Errorf("hosts[%d].remote_bin must not contain control characters", i)
		}
		h.RemoteBin = strings.TrimSpace(h.RemoteBin)
		if hasControlChar(h.UploadSource) {
			return fmt.Errorf("hosts[%d].upload_source must not contain control characters", i)
		}
		h.UploadSource = strings.TrimSpace(h.UploadSource)
		for j := range h.Roots {
			if hasControlChar(h.Roots[j]) {
				return fmt.Errorf("hosts[%d].roots[%d] must not contain control characters", i, j)
			}
			if strings.TrimSpace(h.Roots[j]) == "" {
				return fmt.Errorf("hosts[%d].roots must not contain an empty path", i)
			}
		}
		for _, list := range []struct {
			name   string
			values []string
		}{
			{"hidden_repos", h.HiddenRepos},
			{"hidden_dirs", h.HiddenDirs},
			{"pinned_repos", h.PinnedRepos},
			{"collapsed_groups", h.CollapsedGroups},
		} {
			for j := range list.values {
				if hasControlChar(list.values[j]) {
					return fmt.Errorf("hosts[%d].%s[%d] must not contain control characters", i, list.name, j)
				}
				trimmed := strings.TrimSpace(list.values[j])
				if trimmed == "" {
					return fmt.Errorf("hosts[%d].%s must not contain an empty value", i, list.name)
				}
				if list.name == "pinned_repos" && strings.HasPrefix(list.values[j], "@relay:") {
					continue
				}
				list.values[j] = trimmed
			}
		}
	}
	return nil
}

func hasControlChar(s string) bool {
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return true
		}
	}
	return false
}

func hasWhitespace(s string) bool {
	for _, r := range s {
		if unicode.IsSpace(r) {
			return true
		}
	}
	return false
}

func expandHome(path string) (string, error) {
	if path != "~" && !strings.HasPrefix(path, "~/") && !strings.HasPrefix(path, "~"+string(filepath.Separator)) {
		return path, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("expand %q: %w", path, err)
	}
	return home + filepath.FromSlash(path[1:]), nil
}
