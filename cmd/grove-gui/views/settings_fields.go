package views

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"grove/cmd/grove-gui/theme"
	"grove/internal/config"
	"grove/internal/core/model"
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
			numberSetting("Max Scan Depth", "Maximum directory depth below each workspace root (default 4).", 84, 0, "levels",
				func(c *config.Config) *int { return &c.MaxScanDepth }),
			numberSetting("Scan Concurrency", "Parallel Git workers during workspace scanning (default 12).", 84, 1, "workers",
				func(c *config.Config) *int { return &c.ScanConcurrency }),
			numberSetting("Fetch Concurrency", "Parallel network fetches during batch fetch (default 8).", 84, 1, "workers",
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
			listSetting("Hidden Directories", "Comma-separated group names or directory paths excluded from the Workspace Tree.", "archive, ~/work/legacy",
				func(c *config.Config) *[]string { return &c.Groups.HiddenDirs }),
		}},
	},
	SettingsToolsDiff: {
		{"EXTERNAL APPLICATIONS", []settingField{
			textSetting("Default Editor", "Used by Open In.", "Custom app name…", 200,
				func(c *config.Config) *string { return &c.External.Editor }),
			listSetting("Additional Editors", "Comma-separated application names shown in Open In.", "Custom app names…",
				func(c *config.Config) *[]string { return &c.External.ExtraEditors }),
			textSetting("External Git GUI", "Application name used by Open In.", "App name", 112,
				func(c *config.Config) *string { return &c.External.GitGUI }),
			textSetting("Terminal", "Terminal application used by Open In.", "App name", 112,
				func(c *config.Config) *string { return &c.External.Terminal }),
		}},
		{"LARGE DIFF PROTECTION", []settingField{
			numberSetting("Large Diff Byte Limit", "Files above this byte limit collapse to preserve 60fps rendering (default 524288).", 110, 1, "bytes",
				func(c *config.Config) *int64 { return &c.Diff.MaxFileBytes }),
			numberSetting("Large Diff Line Limit", "Diffs exceeding this line count collapse until Force Load (default 5000).", 110, 1, "lines",
				func(c *config.Config) *int { return &c.Diff.MaxFileLines }),
		}},
	},
	SettingsHealth: {
		{"HEALTH THRESHOLDS", []settingField{
			numberSetting("Warn .git Size (MB)", "Flag repositories whose .git/objects exceeds this size (default 2048 MB).", 96, 0, "MB",
				func(c *config.Config) *int { return &c.Health.WarnGitMB }),
			numberSetting("Warn LFS Size (MB)", "Flag repositories whose .git/lfs cache exceeds this size (default 1024 MB).", 96, 0, "MB",
				func(c *config.Config) *int { return &c.Health.WarnLFSmb }),
			numberSetting("fsmonitor Min Files", "Recommend core.fsmonitor once tracked files reach this count (default 10000).", 96, 0, "files",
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

func settingsFieldMatches(query string, tab SettingsTab, group string, field settingField) bool {
	keywords := ""
	if group == "EXTERNAL APPLICATIONS" {
		switch field.label {
		case "Default Editor", "Additional Editors":
			keywords = "code cursor zed installed apps"
		case "External Git GUI":
			keywords = "fork tower installed apps"
		case "Terminal":
			keywords = "ghostty iterm installed apps"
		}
	}
	return settingMatches(query, settingsTitles[tab], group, field.label, field.caption, keywords)
}

func settingsRootsMatch(query string) bool {
	return settingMatches(query, "Workspace roots folders directories scan repositories choose")
}

func settingsRefsMatch(query string) bool {
	return settingMatches(query, "Health & Maintenance Agent Ref Cleanup Protected Refs Hardcoded Safe List Always Preserved refs/heads refs/remotes refs/tags refs/stash refs/orca refs/archive")
}

func settingsInspectionMatch(query string) bool {
	return settingMatches(query, "Health & Maintenance Repository Inspection Active Repository Health Inspect .git LFS worktrees")
}

func settingsDiffMatches(query, field string) bool {
	return settingMatches(query, settingsTitles[SettingsToolsDiff], "DIFF DISPLAY", field)
}

func settingsFields(read func() *ViewModel, palette settingsPalette, act Actions, d *settingsDrafts, tab SettingsTab, closeSheet func(), query string, width func() float32) {
	busy := func() bool { return read().SettingsSaving }
	if tab == SettingsWorkspace && settingsRootsMatch(query) {
		settingsSection(palette, "WORKSPACE ROOTS", "Triggers rescan", func() {
			ui.Column().Style(settingsCardStyle(palette), s.Padding(16, 18), s.Gap(12)).Children(func() {
				settingsCaption(palette, "Directories scanned recursively for Git repositories and worktrees.")
				ui.Show(func() bool { return len(d.roots.Get()) == 0 }, func() {
					settingsCaption(palette, "No workspace roots configured — choose a folder below.").Style(s.Padding(9), s.BorderWidth(1),
						s.Radius(theme.RadiusMd), s.BorderColor(func() s.Color { return palette().BorderHairline }))
				})
				workspaceRootList(palette, d.roots, busy)
				pick := settingsPickRoots(act, d.roots, busy)
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8), s.Wrap(true)).Children(func() {
					workspacePickerButton(palette, "Choose Folder…", BtnSecondary, func() bool { return busy() || act.PickWorkspaceFolders == nil }, pick)
					workspaceManualPath(palette, d.roots, d.newRoot, "Or type a path (e.g. ~/Projects)…", busy).
						Style(s.Grow(1), s.Basis(180))
				})
			})
		})
	}
	for _, group := range settingsFieldGroups[tab] {
		if group.title == "EXTERNAL APPLICATIONS" {
			settingsApplications(read, palette, d, group, busy, query, width)
			settingsDiffDisplay(read, palette, act, query)
			continue
		}
		var rows []func()
		for _, field := range group.fields {
			if !settingsFieldMatches(query, tab, group.title, field) {
				continue
			}
			rows = append(rows, func() { settingsFieldRow(palette, field, d.values[field.label], busy) })
		}
		if group.title == "AGENT REF CLEANUP" && settingsRefsMatch(query) {
			rows = append(rows, func() { settingsProtectedRefs(palette) })
		}
		hint := ""
		if group.title == "SCANNING & CONCURRENCY" {
			hint = "Triggers rescan"
		}
		settingsGroup(palette, group.title, hint, rows...)
	}
	if tab == SettingsHealth && settingsInspectionMatch(query) {
		settingsGroup(palette, "REPOSITORY INSPECTION", "", func() {
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(9), s.Wrap(true)).Children(func() {
				ui.Dynamic(func() {
					var status model.HealthStatus
					if repo := read().SelectedRepo; repo != nil {
						status = repo.HealthStatus
					}
					StatusDot(palette(), status)
				})
				ui.Column().Style(s.Grow(1), s.Basis(220), s.MinWidth(180), s.Gap(3)).Children(func() {
					ui.Text(func() string {
						if repo := read().SelectedRepo; repo != nil {
							return repo.Name
						}
						return "Active Repository Health"
					}).Style(s.FontWeight(s.Semibold), s.FontSize(func() float32 { return palette().FontBody }),
						s.TextColor(func() s.Color { return palette().TextPrimary }))
					settingsCaption(palette, func() string {
						if read().SelectedRepo == nil {
							return "Select a repository in the workspace tree to inspect its health."
						}
						return "Inspect .git size, LFS cache, prunable worktrees, and maintenance."
					})
				})
				settingsShortcutKeycap(read, palette, CmdHealthInspection)
				actionButton(palette, "Inspect Health…", func() ButtonVariant { return BtnSecondary },
					func() bool { return read().SelectedRepo == nil || act.OpenHealthModal == nil }, func() {
						closeSheet()
						act.OpenHealthModal()
					}).Style(s.Height(32))
			})
		})
	}
}

func settingsApplications(read func() *ViewModel, palette settingsPalette, d *settingsDrafts, group settingFieldsGroup, busy func() bool, query string, width func() float32) {
	var rows, tools []func()
	apps := ui.Untrack(read).InstalledApps
	for _, field := range group.fields {
		if !settingsFieldMatches(query, SettingsToolsDiff, group.title, field) {
			continue
		}
		label, values, hint := field.label, apps.Editors, ""
		compact := false
		switch label {
		case "Default Editor":
			hint = "Primary"
		case "Additional Editors":
			hint = "Multi-select"
		case "Terminal":
			values, compact = apps.Terminals, true
		case "External Git GUI":
			values, compact = apps.GitGUIs, true
		}
		row := func() {
			value := d.values[label]
			ui.Column().Style(s.Width(s.Fill), s.Gap(10)).Children(func() {
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Wrap(true), s.Gap(6)).Children(func() {
					minimum := float32(180)
					if compact {
						minimum = 110
					}
					ui.Column().Style(s.Grow(1), s.MinWidth(minimum), s.Gap(2)).Children(func() {
						ui.Row().Style(s.Align(s.Center), s.Gap(7), s.Wrap(true)).Children(func() {
							ui.Text(label).Style(s.FontWeight(s.Medium), s.FontSize(func() float32 { return palette().FontBody }),
								s.TextColor(func() s.Color { return palette().TextPrimary }))
							if hint != "" {
								settingsCaption(palette, hint).Style(s.FontSize(11))
							}
						})
						if !compact {
							if label == "Default Editor" {
								settingsCaption(palette, func() string {
									if d := ResolveShortcutsFor(read()).Display(CmdOpenEditor); d != "" {
										return "Used by Open In and " + d + "."
									}
									return "Used by Open In."
								})
							} else {
								settingsCaption(palette, field.caption)
							}
						}
					})
					inputWidth := float32(200)
					if compact {
						inputWidth = 112
					}
					ui.TextInput(value).Placeholder(field.placeholder).Label(label).Disabled(busy).
						Style(settingsInputStyle(palette, false), s.Width(inputWidth), s.Height(30))
				})
				settingsAppChips(palette, values, value, busy, label == "Additional Editors")
			})
		}
		if compact {
			tools = append(tools, row)
		} else {
			rows = append(rows, row)
		}
	}
	if len(tools) > 0 {
		slices.Reverse(tools)
		rows = append(rows, func() {
			settingsTwoColumns(palette, func() bool { return width() >= 620 && palette().UISize < 16 }, true, tools...)
		})
	}
	settingsGroup(palette, group.title, "", rows...)
}

func settingsDiffDisplay(read func() *ViewModel, palette settingsPalette, act Actions, query string) {
	var rows []func()
	if settingsDiffMatches(query, "Diff Layout show side-by-side unified") {
		rows = append(rows, func() { settingsDiffLayout(read, palette, act, "Diff Layout") })
	}
	if settingsDiffMatches(query, "Ignore Whitespace suppress whitespace-only changes") {
		rows = append(rows, func() {
			settingsRow(palette, "Ignore Whitespace", func() string { return "Suppress whitespace-only changes in diff views (-w)." }, func() {
				selected := func() bool { return read().IgnoreWhitespace }
				toggleMotion := &ui.Transition{Animation: ui.Animation{Duration: 140 * time.Millisecond, Ease: ui.EaseOut}, Colors: true, Position: true}
				ui.ButtonBase().Label("Ignore Whitespace").AccessSelected(selected).Disabled(act.ToggleIgnoreWhitespace == nil).
					OnClick(func() { safeCall(act.ToggleIgnoreWhitespace) }).
					Style(s.Width(38), s.Height(22), s.Padding(1), s.Align(s.Center), s.Radius(11), s.BorderWidth(1),
						s.Cursor(s.CursorPointer), ui.Animate(toggleMotion), palette.style(func(p theme.Palette) s.Attr {
							if selected() {
								return s.Of(s.Justify(s.End), s.Background(p.AccentFill), s.BorderColor(p.AccentFill),
									s.Hover(s.Background(p.AccentHover), s.BorderColor(p.AccentHover)))
							}
							offBg, offBorder := s.Hex("#D5D9E0"), s.RGBA(15, 23, 42, 0.12)
							if p.Dark {
								offBg, offBorder = s.Hex("#2B303B"), s.RGBA(255, 255, 255, 0.12)
							}
							return s.Of(s.Justify(s.Start), s.Background(offBg), s.BorderColor(offBorder),
								s.Shadow(insetShadowFor(p)), s.Hover(s.BorderColor(p.Accent.Alpha(.55))))
						})).Children(func() {
					ui.Box().Style(s.Width(18), s.Height(18), s.Radius(9),
						s.Background(func() s.Color { return palette().TextInverse }), s.Shadow(cardShadow), ui.Animate(toggleMotion))
				})
			})
		})
	}
	settingsGroup(palette, "DIFF DISPLAY", "Applies immediately", rows...)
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
			settingsUnit(palette, func() string { return field.suffix(value.Get()) })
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
		if field.label == "Worktree Path Template" {
			ui.Row().Style(s.Gap(6)).Children(func() {
				settingsUnit(palette, "{repo}")
				settingsUnit(palette, "{branch}")
			})
		}
	})
}

func settingsInputStyle(palette settingsPalette, mono bool) s.Attr {
	return palette.style(func(p theme.Palette) s.Attr {
		typography := s.FontSize(p.FontBodySm)
		height := settingsControlHeight(p)
		if mono {
			typography = s.Of(s.Font(theme.FontMono), s.FontSize(p.FontMono), s.FontFeatures("tnum"))
			height = max(height, p.FontMono+10)
		}
		border := s.RGBA(15, 23, 42, 0.11)
		if p.Dark {
			border = s.RGBA(255, 255, 255, 0.09)
		}
		return s.Of(s.Height(height), typography, s.Padding(0, 9),
			s.TextColor(p.TextPrimary), s.Background(p.BgInput), s.BorderWidth(1), s.BorderColor(border),
			s.Shadow(insetShadowFor(p)), s.Radius(theme.RadiusMd), s.Hover(s.BorderColor(p.BorderStrong)))
	})
}

func settingsProtectedRefs(palette settingsPalette) {
	ui.Column().Style(s.Width(s.Fill), s.Padding(12, 14), s.Gap(8), s.BorderWidth(1), s.Radius(8),
		palette.style(func(p theme.Palette) s.Attr {
			bg := s.Hex("#F5F7FA")
			if p.Dark {
				bg = s.Hex("#16181E")
			}
			return s.Of(s.Background(bg), s.BorderColor(p.BorderHairline), s.Shadow(insetShadowFor(p)))
		})).Children(func() {
		ui.Row().Style(s.Gap(8), s.Align(s.Center), s.Wrap(true)).Children(func() {
			ui.Dynamic(func() { StatusDot(palette(), model.HealthOK) })
			ui.Text("Protected Refs (Hardcoded Safe List)").Style(s.FontWeight(s.Semibold),
				s.FontSize(func() float32 { return palette().FontBodySm }), s.TextColor(func() s.Color { return palette().TextPrimary }))
			ui.Dynamic(func() { p := palette(); Badge(p, "Always Preserved", p.HealthOK, p.HealthOK.Alpha(.12)) })
		})
		ui.Row().Style(s.Gap(6), s.Wrap(true)).Children(func() {
			for _, ref := range []string{"refs/heads/*", "refs/remotes/*", "refs/tags/*", "refs/stash", "refs/orca/*", "refs/archive/*"} {
				settingsUnit(palette, ref)
			}
		})
	})
}

func (d *settingsDrafts) needsRescan(cfg *config.Config, tab SettingsTab) bool {
	if tab != SettingsWorkspace {
		return false
	}
	if !slices.Equal(d.roots.Get(), cfg.Roots) {
		return true
	}
	for _, group := range settingsFieldGroups[tab] {
		for _, field := range group.fields {
			scans := group.title == "SCANNING & CONCURRENCY" && field.label != "Fetch Concurrency" ||
				field.label == "Hidden Repositories" || field.label == "Hidden Directories"
			if scans && d.values[field.label].Get() != field.value(cfg) {
				return true
			}
		}
	}
	return false
}

func (d *settingsDrafts) save(read func() *ViewModel, act Actions, tab SettingsTab) {
	cfg := settingsConfig(read)
	if act.SaveConfig == nil || read().SettingsSaving || !d.dirty(cfg, tab) && d.errors[tab].Peek() == "" {
		return
	}
	errText := d.errors[tab]
	next, err := d.config(cfg, tab)
	errText.Set("")
	if err == nil {
		d.savingTab = tab
		err = act.SaveConfig(next, tab, d.needsRescan(cfg, tab))
	}
	if err != nil {
		d.savingTab = SettingsAppearance
		errText.Set(err.Error())
	}
}

func settingsErrorStrip(palette settingsPalette, message func() string) {
	settingsCaption(palette, message).Style(s.Width(s.Fill), s.Padding(8, 10), s.NoShrink(true), s.Radius(theme.RadiusMd),
		s.Background(func() s.Color { return palette().DangerBg }), s.TextColor(func() s.Color { return palette().Danger }))
}

func settingsFooter(read func() *ViewModel, palette settingsPalette, act Actions, d *settingsDrafts, tab SettingsTab) {
	errorText := d.errors[tab]
	busy := func() bool { return read().SettingsSaving }
	dirty := func() bool { return d.dirty(settingsConfig(read), tab) }
	rescan := func() bool { return d.needsRescan(settingsConfig(read), tab) }
	ui.Show(func() bool { return dirty() || busy() || errorText.Get() != "" }, func() {
		ui.Column().Style(s.Width(s.Fill), s.NoShrink(true), s.Padding(10, 24, 16, 24), s.Gap(6)).Children(func() {
			ui.Show(func() bool { return errorText.Get() != "" }, func() { settingsErrorStrip(palette, errorText.Get) })
			ui.Row().Style(s.Width(s.Fill), s.Padding(10, 14), s.Gap(8), s.Align(s.Center), s.NoShrink(true),
				s.BorderWidth(1), s.Radius(theme.RadiusLg),
				palette.style(func(p theme.Palette) s.Attr {
					return s.Of(s.Shadow(cardShadowFor(p)), s.BorderColor(p.BorderStrong), s.Background(settingsCardBg(p)))
				})).Children(func() {
				ui.DynamicOn(busy, func(saving bool) {
					if saving {
						ui.Spinner().Style(s.Width(14), s.Height(14))
					} else {
						ui.Box().Style(s.Width(6), s.Height(6), s.NoShrink(true), s.Radius(3), s.Background(func() s.Color {
							if rescan() {
								return palette().Modified
							}
							return palette().Accent
						}))
					}
					settingsCaption(palette, func() string {
						switch {
						case saving:
							return "Saving changes…"
						case rescan():
							return "Unsaved changes · will rescan workspace"
						default:
							return "Unsaved changes"
						}
					}).Style(s.Grow(1), s.MinWidth(0), s.SingleLine(true), s.Ellipsis("…"))
				})
				actionButton(palette, "Discard", func() ButtonVariant { return BtnGhost }, busy, func() { d.reset(settingsConfig(read), tab) }).
					Style(s.Height(32))
				ui.DynamicOn(rescan, func(scan bool) {
					label := "Save Changes"
					if scan {
						label = "Save & Rescan"
					}
					actionButton(palette, label, func() ButtonVariant { return BtnPrimary }, func() bool { return busy() || act.SaveConfig == nil },
						func() { d.save(read, act, tab) }).Style(s.Height(32), s.Padding(0, 13))
				})
			})
		})
	})
}

func settingsAppChips(palette settingsPalette, apps []string, value *ui.Signal[string], busy func() bool, multiple bool) {
	if len(apps) == 0 {
		return
	}
	selected := func(name string) bool {
		for item := range strings.SplitSeq(value.Get(), ",") {
			if strings.EqualFold(strings.TrimSpace(item), name) {
				return true
			}
		}
		return false
	}
	ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Wrap(true)).Children(func() {
		for _, name := range apps {
			active := func() bool {
				if multiple {
					return selected(name)
				}
				return strings.EqualFold(strings.TrimSpace(value.Get()), name)
			}
			styledActionButton(palette, func() ButtonVariant { return BtnSecondary }, busy, func() {
				if !multiple {
					value.Set(name)
					return
				}
				var items []string
				on := active()
				for item := range strings.SplitSeq(value.Get(), ",") {
					if item = strings.TrimSpace(item); item != "" && !strings.EqualFold(item, name) {
						items = append(items, item)
					}
				}
				if !on {
					items = append(items, name)
				}
				value.Set(strings.Join(items, ", "))
			}).Label(name).AccessSelected(active).Style(s.Padding(0, 10), s.Gap(6), s.Radius(theme.RadiusMd), palette.style(func(p theme.Palette) s.Attr {
				bg, fg, border, weight := s.RGBA(15, 23, 42, 0.04), p.TextSecondary, s.Transparent, s.Medium
				var shadow []s.BoxShadow
				if p.Dark {
					bg = s.RGBA(255, 255, 255, 0.045)
				}
				if active() {
					bg, fg, border, weight = p.AccentSubtle, p.TextPrimary, p.Accent.Alpha(.45), s.Semibold
					shadow = controlShadowFor(p)
				}
				return s.Of(s.Height(max(28, settingsControlHeight(p)-2)), s.Background(bg), s.TextColor(fg), s.BorderColor(border),
					s.Shadow(shadow), s.FontWeight(weight),
					s.Hover(s.Background(p.BgHover), s.BorderColor(p.BorderHairline)))
			})).Children(func() {
				ui.Dynamic(func() {
					p := palette()
					switch {
					case active():
						vecCheck(p.Accent)
					case multiple:
						ui.Text("+").Style(s.TextColor(p.TextMuted))
					}
				})
				ui.Text(name).Style(s.SingleLine(true), s.FontSize(func() float32 { return min(palette().FontBodySm, 14) }))
			})
		}
	})
}
