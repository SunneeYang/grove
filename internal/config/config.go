package config

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/BurntSushi/toml"
)

const defaultPath = "~/.config/grove/config.toml"

type Config struct {
	Roots            []string       `toml:"roots"`
	MaxScanDepth     int            `toml:"max_scan_depth"`
	SkipDirs         []string       `toml:"skip_dirs"`
	ScanConcurrency  int            `toml:"scan_concurrency"`
	FetchConcurrency int            `toml:"fetch_concurrency"`
	WorktreeTemplate string         `toml:"worktree_template,omitempty"`
	UI               UIConfig       `toml:"ui"`
	Diff             DiffConfig     `toml:"diff"`
	Health           HealthConfig   `toml:"health"`
	External         ExternalConfig `toml:"external"`
	Groups           GroupsConfig   `toml:"groups"`
}

type UIConfig struct {
	FontSize     int    `toml:"font_size"`
	MonoFontSize int    `toml:"mono_font_size"`
	Appearance   string `toml:"appearance,omitempty"`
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
	Editor   string `toml:"editor"`
	GitGUI   string `toml:"git_gui"`
	Terminal string `toml:"terminal"`
}

type GroupsConfig struct {
	Order       []string `toml:"order"`
	HiddenRepos []string `toml:"hidden_repos"`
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

// Clone makes the slice fields safe to edit independently of the original.
func (c Config) Clone() Config {
	c.Roots = slices.Clone(c.Roots)
	c.SkipDirs = slices.Clone(c.SkipDirs)
	c.Health.CleanableRefPrefixes = slices.Clone(c.Health.CleanableRefPrefixes)
	c.Health.ProtectedRefPrefixes = slices.Clone(c.Health.ProtectedRefPrefixes)
	c.Groups.Order = slices.Clone(c.Groups.Order)
	c.Groups.HiddenRepos = slices.Clone(c.Groups.HiddenRepos)
	return c
}

// Normalize validates a config and expands home-relative paths for live use.
func (c *Config) Normalize() error {
	if err := c.Validate(); err != nil {
		return err
	}
	var err error
	for _, paths := range [][]string{c.Roots, c.Groups.HiddenRepos} {
		for i := range paths {
			paths[i], err = expandHome(paths[i])
			if err != nil {
				return err
			}
		}
	}
	for _, value := range []*string{&c.WorktreeTemplate, &c.External.Editor, &c.External.GitGUI, &c.External.Terminal} {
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

// Validate checks configuration values and normalizes an omitted appearance.
func (c *Config) Validate() error {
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
	if c.UI.Appearance == "" {
		c.UI.Appearance = "system"
	}
	return nil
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
