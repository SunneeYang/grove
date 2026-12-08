package views

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"grove/cmd/grove-gui/theme"
	"grove/internal/config"
)

type settingField struct {
	label, caption, placeholder string
	width                       float32
	mono                        bool
	suffix                      func(string) string
	value                       func(*config.Config) string
	write                       func(*config.Config, string) error
}

type settingFieldsGroup struct {
	title  string
	fields []settingField
}

var groupOrderSetting = listSetting("Group Order", "Drag group headers in the Workspace Tree to reorder, or edit comma-separated order here.",
	"pineapple, miwu, common, other", func(c *config.Config) *[]string { return &c.Groups.Order })

var settingsFieldGroups = map[SettingsTab][]settingFieldsGroup{
	SettingsWorkspace: {
		{"SCANNING & CONCURRENCY", []settingField{
			numberSetting("Max Scan Depth", "Maximum directory depth below each workspace root (default 4).", 76, 0, "",
				func(c *config.Config) *int { return &c.MaxScanDepth }),
			numberSetting("Scan Concurrency", "Parallel Git workers during workspace scanning (default 12).", 76, 1, "",
				func(c *config.Config) *int { return &c.ScanConcurrency }),
			numberSetting("Fetch Concurrency", "Parallel network fetches during batch fetch (default 8).", 76, 1, "",
				func(c *config.Config) *int { return &c.FetchConcurrency }),
			listSetting("Skip Directories", "Comma-separated directory names skipped during scanning.", "node_modules, Library, Temp, Build, vendor, dist, target",
				func(c *config.Config) *[]string { return &c.SkipDirs }),
		}},
		{"WORKTREES & GROUPING", []settingField{
			textSetting("Worktree Path Template", "Optional template for new worktrees; leave empty for Grove's default sibling directory.", "../{repo}-{branch}", 0,
				func(c *config.Config) *string { return &c.WorktreeTemplate }),
			groupOrderSetting,
			listSetting("Hidden Repositories", "Comma-separated repository paths excluded from the Workspace Tree.", "~/work/archived-repo, /path/to/repo",
				func(c *config.Config) *[]string { return &c.Groups.HiddenRepos }),
		}},
	},
	SettingsToolsDiff: {
		{"EXTERNAL APPLICATIONS", []settingField{
			textSetting("Default Editor", "Used by Open In primary click and ⇧⌘O.", "Cursor", 180,
				func(c *config.Config) *string { return &c.External.Editor }),
			textSetting("External Git GUI", "Application name or executable path.", "Fork", 180,
				func(c *config.Config) *string { return &c.External.GitGUI }),
			textSetting("Terminal", "Terminal app launched by Open In ▸ Terminal.", "Terminal", 180,
				func(c *config.Config) *string { return &c.External.Terminal }),
		}},
		{"LARGE DIFF PROTECTION", []settingField{
			numberSetting("Large Diff Byte Limit", "Files above this byte limit collapse to preserve 60fps rendering (default 524288).", 104, 1, "bytes",
				func(c *config.Config) *int64 { return &c.Diff.MaxFileBytes }),
			numberSetting("Large Diff Line Limit", "Diffs exceeding this line count collapse until Force Load (default 5000).", 104, 1, "lines",
				func(c *config.Config) *int { return &c.Diff.MaxFileLines }),
		}},
	},
	SettingsHealth: {
		{"HEALTH THRESHOLDS", []settingField{
			numberSetting("Warn .git Size (MB)", "Flag repositories whose .git/objects exceeds this size (default 2048 MB).", 88, 0, "MB",
				func(c *config.Config) *int { return &c.Health.WarnGitMB }),
			numberSetting("Warn LFS Size (MB)", "Flag repositories whose .git/lfs cache exceeds this size (default 1024 MB).", 88, 0, "MB",
				func(c *config.Config) *int { return &c.Health.WarnLFSmb }),
			numberSetting("fsmonitor Min Files", "Recommend core.fsmonitor once tracked files reach this count (default 10000).", 88, 0, "files",
				func(c *config.Config) *int { return &c.Health.FSMonitorMinFiles }),
		}},
		{"AGENT REF CLEANUP", []settingField{
			listSetting("Cleanable Agent Ref Prefixes", "Hidden ref namespaces eligible for cleanup during maintenance.", "refs/t3/, refs/jj/, refs/codex/, refs/codex-backup/",
				func(c *config.Config) *[]string { return &c.Health.CleanableRefPrefixes }),
		}},
	},
}

func numberSetting[T int | int64](label, caption string, width float32, minValue int64, unit string, get func(*config.Config) *T) settingField {
	field := settingField{
		label: label, caption: caption, width: width, mono: true,
		value: func(cfg *config.Config) string { return strconv.FormatInt(int64(*get(cfg)), 10) },
		write: func(cfg *config.Config, raw string) error {
			n, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
			if err != nil || n < minValue || int64(T(n)) != n {
				return fmt.Errorf("%s must be a whole number of at least %d", label, minValue)
			}
			*get(cfg) = T(n)
			return nil
		},
	}
	switch unit {
	case "":
	case "bytes":
		field.suffix = func(raw string) string {
			if n, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64); err == nil && n > 0 {
				return "= " + formatBytes(n, true)
			}
			return ""
		}
	default:
		field.suffix = func(string) string { return unit }
	}
	return field
}

func textSetting(label, caption, placeholder string, width float32, get func(*config.Config) *string) settingField {
	return settingField{
		label: label, caption: caption, placeholder: placeholder, width: width, mono: width == 0,
		value: func(cfg *config.Config) string { return *get(cfg) },
		write: func(cfg *config.Config, raw string) error { *get(cfg) = strings.TrimSpace(raw); return nil },
	}
}

func listSetting(label, caption, placeholder string, get func(*config.Config) *[]string) settingField {
	return settingField{
		label: label, caption: caption, placeholder: placeholder, mono: true,
		value: func(cfg *config.Config) string { return strings.Join(*get(cfg), ", ") },
		write: func(cfg *config.Config, raw string) error {
			list := []string{}
			for part := range strings.SplitSeq(raw, ",") {
				if part = strings.TrimSpace(part); part != "" {
					list = append(list, part)
				}
			}
			*get(cfg) = list
			return nil
		},
	}
}

type settingsDrafts struct {
	values    map[string]*ui.Signal[string]
	roots     *ui.Signal[[]string]
	newRoot   *ui.Signal[string]
	errors    [SettingsShortcuts]*ui.Signal[string]
	savingTab SettingsTab
}

func settingsConfig(read func() *ViewModel) *config.Config {
	if cfg := read().Config; cfg != nil {
		return cfg
	}
	return config.Default()
}

func newSettingsDrafts(read func() *ViewModel) *settingsDrafts {
	d := &settingsDrafts{
		values: make(map[string]*ui.Signal[string]), roots: ui.NewSignalFunc([]string(nil), slices.Equal),
		newRoot: ui.NewSignal(""),
	}
	cfg := settingsConfig(read)
	for tab, groups := range settingsFieldGroups {
		d.errors[tab] = ui.NewSignal("")
		for _, group := range groups {
			for _, field := range group.fields {
				d.values[field.label] = ui.NewSignal("")
			}
		}
		d.reset(cfg, tab)
	}
	return d
}

func (d *settingsDrafts) reset(cfg *config.Config, tab SettingsTab) {
	d.errors[tab].Set("")
	if tab == SettingsWorkspace {
		d.roots.Set(slices.Clone(cfg.Roots))
		d.newRoot.Set("")
	}
	for _, group := range settingsFieldGroups[tab] {
		for _, field := range group.fields {
			d.values[field.label].Set(field.value(cfg))
		}
	}
}

func (d *settingsDrafts) dirty(cfg *config.Config, tab SettingsTab) bool {
	if tab == SettingsWorkspace && !slices.Equal(d.roots.Get(), cfg.Roots) {
		return true
	}
	for _, group := range settingsFieldGroups[tab] {
		for _, field := range group.fields {
			if d.values[field.label].Get() != field.value(cfg) {
				return true
			}
		}
	}
	return false
}

func (d *settingsDrafts) config(cfg *config.Config, tab SettingsTab) (config.Config, error) {
	next := *cfg
	if tab == SettingsWorkspace {
		next.Roots = slices.Clone(d.roots.Get())
		if len(next.Roots) == 0 {
			return next, errors.New("Add at least one workspace root before saving")
		}
	}
	for _, group := range settingsFieldGroups[tab] {
		for _, field := range group.fields {
			if err := field.write(&next, d.values[field.label].Get()); err != nil {
				return next, err
			}
		}
	}
	return next, nil
}

func settingsFields(read func() *ViewModel, palette settingsPalette, act Actions, d *settingsDrafts, tab SettingsTab, closeSheet func()) {
	busy := func() bool { return read().SettingsSaving }
	if tab == SettingsWorkspace {
		settingsGroup(palette, "WORKSPACE ROOTS", func() { settingsRoots(palette, d, busy) })
	}
	for _, group := range settingsFieldGroups[tab] {
		var rows []func()
		for _, field := range group.fields {
			rows = append(rows, func() { settingsFieldRow(palette, field, d.values[field.label], busy) })
		}
		if group.title == "AGENT REF CLEANUP" {
			rows = append(rows, func() { settingsProtectedRefs(palette) })
		}
		settingsGroup(palette, group.title, rows...)
	}
	if tab == SettingsHealth {
		settingsGroup(palette, "REPOSITORY INSPECTION", func() {
			settingsRow(palette, "Active Repository Health", func() string {
				if repo := read().SelectedRepo; repo != nil {
					return fmt.Sprintf("Inspect .git size, LFS cache, prunable worktrees, and maintenance for '%s'.", repo.Name)
				}
				return "Select a repository in the workspace tree to inspect its health."
			}, func() {
				actionButton(palette, "Inspect Active Repository Health…", func() ButtonVariant { return BtnSecondary },
					func() bool { return read().SelectedRepo == nil || act.OpenHealthModal == nil }, func() {
						closeSheet()
						act.OpenHealthModal()
					})
				settingsKeycap(palette, "⇧⌘E")
			})
		})
	}
}

func settingsRoots(palette settingsPalette, d *settingsDrafts, busy func() bool) {
	settingsCaption(palette, "Directories scanned recursively for Git repositories. Click Save & Rescan to apply.")
	ui.Column().Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
		ui.DynamicOn(func() string { return strings.Join(d.roots.Get(), "\x00") }, func(_ string) {
			roots := d.roots.Get()
			if len(roots) == 0 {
				settingsCaption(palette, "No roots configured — add a directory below.")
			}
			for i, root := range roots {
				ui.Row().Style(s.Width(s.Fill), s.Radius(5), s.BorderWidth(1), s.Padding(4, 6, 4, 8), s.Gap(6), s.Align(s.Center),
					s.Background(func() s.Color { return palette().BgElevated }),
					s.BorderColor(func() s.Color { return palette().BorderHairline })).Children(func() {
					ui.Text(root).Tooltip(root).Style(s.Grow(1), s.MinWidth(0), s.Font(theme.FontMono), s.SingleLine(true), s.Ellipsis("…"),
						palette.style(func(p theme.Palette) s.Attr { return s.Of(s.FontSize(p.FontCaption), s.TextColor(p.TextPrimary)) }))
					settingsMiniAction(palette, "✕", "Remove root", true, func() {
						if !busy() {
							d.roots.Set(slices.Delete(slices.Clone(roots), i, i+1))
						}
					}).Disabled(busy)
				})
			}
		})
	})
	add := func() {
		root := strings.TrimSpace(d.newRoot.Get())
		if root == "" || busy() {
			return
		}
		if !slices.Contains(d.roots.Get(), root) {
			d.roots.Set(append(slices.Clone(d.roots.Get()), root))
		}
		d.newRoot.Set("")
	}
	ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center)).Children(func() {
		input := ui.TextInput(d.newRoot).Placeholder("~/Documents/work").OnSubmit(add)
		input.Label("Add workspace root").Disabled(busy).Style(s.Grow(1), s.MinWidth(0), settingsInputStyle(palette, true))
		actionButton(palette, "Add", func() ButtonVariant { return BtnSecondary },
			func() bool { return strings.TrimSpace(d.newRoot.Get()) == "" || busy() }, add)
	})
}

func settingsFieldRow(palette settingsPalette, field settingField, value *ui.Signal[string], busy func() bool) {
	control := func() {
		input := ui.TextInput(value).Placeholder(field.placeholder)
		input.Label(field.label).Disabled(busy).Style(settingsInputStyle(palette, field.mono))
		if field.width == 0 {
			input.Style(s.Width(s.Fill))
		} else {
			input.Style(s.Width(field.width), s.NoShrink(true))
		}
		if field.suffix != nil {
			settingsCaption(palette, func() string { return field.suffix(value.Get()) }).
				Style(s.NoShrink(true), s.SingleLine(true), s.Font(theme.FontMono))
		}
	}
	caption := func() string { return field.caption }
	if field.width > 0 {
		settingsRow(palette, field.label, caption, control)
		return
	}
	ui.Column().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
		settingsLabel(palette, field.label, caption)
		control()
	})
}

func settingsInputStyle(palette settingsPalette, mono bool) s.Attr {
	return palette.style(func(p theme.Palette) s.Attr {
		typography := s.FontSize(p.FontBodySm)
		height := max(26, p.SearchHeight+2)
		if mono {
			typography = s.Of(s.Font(theme.FontMono), s.FontSize(p.FontMono), s.FontFeatures("tnum"))
			height = max(height, p.FontMono+10)
		}
		return s.Of(s.Height(height), typography, s.Padding(0, 8),
			s.TextColor(p.TextPrimary), s.Background(p.BgInput), s.BorderWidth(1), s.BorderColor(p.BorderStrong), s.Radius(6))
	})
}

func settingsProtectedRefs(palette settingsPalette) {
	ui.Column().Style(s.Width(s.Fill), s.Padding(10, 12), s.Gap(4), s.BorderWidth(1), s.Radius(theme.RadiusMd),
		s.Background(func() s.Color { return palette().BgPane }),
		s.BorderColor(func() s.Color { return palette().BorderHairline })).Children(func() {
		settingsCaption(palette, "Protected Refs (Hardcoded Safe List)").Style(s.FontWeight(s.Semibold),
			s.TextColor(func() s.Color { return palette().TextPrimary }))
		settingsCaption(palette, "Always preserved by Grove maintenance and never pruned:")
		settingsCaption(palette, "refs/heads/*, refs/remotes/*, refs/tags/*, refs/stash, refs/orca/*, refs/archive/*").
			Style(s.Font(theme.FontMono), s.TextColor(func() s.Color { return palette().TextSecondary }))
	})
}

func settingsFooter(read func() *ViewModel, palette settingsPalette, act Actions, d *settingsDrafts, tab SettingsTab) {
	errorText := d.errors[tab]
	dirty := func() bool { return d.dirty(settingsConfig(read), tab) }
	disabled := func() bool {
		vm := read()
		return act.SaveConfig == nil || vm.SettingsSaving || vm.Scanning || !dirty()
	}
	save := func(rescan bool) {
		next, err := d.config(settingsConfig(read), tab)
		errorText.Set("")
		if err == nil {
			d.savingTab = tab
			err = act.SaveConfig(next, tab, rescan)
		}
		if err != nil {
			d.savingTab = SettingsAppearance
			errorText.Set(err.Error())
		}
	}
	settingsHairline(palette)
	ui.Show(func() bool { return errorText.Get() != "" }, func() {
		settingsCaption(palette, errorText).Style(s.Width(s.Fill), s.Padding(6, 16), s.NoShrink(true),
			s.Background(func() s.Color { return palette().DangerBg }), s.TextColor(func() s.Color { return palette().Danger }))
	})
	ui.Row().Style(s.Width(s.Fill), s.Padding(10, 16, 10, 20), s.Gap(8), s.Align(s.Center), s.NoShrink(true),
		s.Background(func() s.Color { return palette().BgPane })).Children(func() {
		settingsCaption(palette, func() string { return settingsDisplayPath(read().ConfigPath) }).
			Tooltip(func() string { return cmp.Or(read().ConfigPath, settingsDefaultPath) }).
			Style(s.Grow(1), s.MinWidth(0), s.SingleLine(true), s.Ellipsis("…"), s.Font(theme.FontMono))
		ui.Row().Style(s.Gap(6), s.Align(s.Center), s.NoShrink(true)).Children(func() {
			ui.Show(dirty, func() {
				actionButton(palette, "Revert", func() ButtonVariant { return BtnGhost },
					func() bool { return read().SettingsSaving }, func() { d.reset(settingsConfig(read), tab) })
			})
			if tab != SettingsWorkspace {
				actionButton(palette, "Save", func() ButtonVariant { return BtnSecondary }, disabled, func() { save(false) })
			}
			actionButton(palette, "Save & Rescan", func() ButtonVariant {
				if dirty() {
					return BtnPrimary
				}
				return BtnSecondary
			}, disabled, func() { save(true) })
		})
	})
}
