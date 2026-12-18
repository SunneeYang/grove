package views

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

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
	SettingsHosts: {
		{"Hidden items & group order", []settingField{
			groupOrderSetting,
			listSetting("Hidden Repositories", "Comma-separated repository paths excluded from the Workspace Tree.", "~/work/archived-repo, /path/to/repo",
				func(c *config.Config) *[]string { return &c.Groups.HiddenRepos }),
			listSetting("Hidden Directories", "Comma-separated group names or directory paths excluded from the Workspace Tree.", "archive, ~/work/legacy",
				func(c *config.Config) *[]string { return &c.Groups.HiddenDirs }),
		}},
	},
	SettingsWorkflowDiff: {
		{"Sync & history", []settingField{
			textSetting("Worktree Path Template", "Optional template for new worktrees; leave empty for Grove's default sibling directory.", "../{repo}-{branch}", 0,
				func(c *config.Config) *string { return &c.WorktreeTemplate }),
		}},
		{"Large-file safeguards", []settingField{
			numberSetting("Large Diff Byte Limit", "Files above this byte limit collapse to preserve 60fps rendering (default 524288).", 110, 1, "bytes",
				func(c *config.Config) *int64 { return &c.Diff.MaxFileBytes }),
			numberSetting("Large Diff Line Limit", "Diffs exceeding this line count collapse until Force Load (default 5000).", 110, 1, "lines",
				func(c *config.Config) *int { return &c.Diff.MaxFileLines }),
		}},
		{"External apps (Open In)", []settingField{
			textSetting("Default Editor", "Used by Open In.", "Custom app name…", 200,
				func(c *config.Config) *string { return &c.External.Editor }),
			listSetting("Additional Editors", "Comma-separated application names shown in Open In.", "Custom app names…",
				func(c *config.Config) *[]string { return &c.External.ExtraEditors }),
			textSetting("External Git GUI", "Application name used by Open In.", "App name", 112,
				func(c *config.Config) *string { return &c.External.GitGUI }),
			textSetting("Terminal", "Terminal application used by Open In.", "App name", 112,
				func(c *config.Config) *string { return &c.External.Terminal }),
		}},
	},
	SettingsHealth: {
		{"Discovery & concurrency", []settingField{
			numberSetting("Max Scan Depth", "Maximum directory depth below each workspace root (default 4).", 84, 0, "levels",
				func(c *config.Config) *int { return &c.MaxScanDepth }),
			numberSetting("Scan Concurrency", "Parallel Git workers during workspace scanning (default 12).", 84, 1, "workers",
				func(c *config.Config) *int { return &c.ScanConcurrency }),
			numberSetting("Fetch Concurrency", "Parallel network fetches during batch fetch (default 8).", 84, 1, "workers",
				func(c *config.Config) *int { return &c.FetchConcurrency }),
			listSetting("Skip Directories", "Comma-separated directory names skipped during scanning.", "node_modules, Library, Temp, Build, vendor, dist, target",
				func(c *config.Config) *[]string { return &c.SkipDirs }),
		}},
		{"Health thresholds", []settingField{
			numberSetting("Warn .git Size (MB)", "Flag repositories whose .git/objects exceeds this size (default 2048 MB).", 96, 0, "MB",
				func(c *config.Config) *int { return &c.Health.WarnGitMB }),
			numberSetting("Warn LFS Size (MB)", "Flag repositories whose .git/lfs cache exceeds this size (default 1024 MB).", 96, 0, "MB",
				func(c *config.Config) *int { return &c.Health.WarnLFSmb }),
			numberSetting("fsmonitor Min Files", "Recommend core.fsmonitor once tracked files reach this count (default 10000).", 96, 0, "files",
				func(c *config.Config) *int { return &c.Health.FSMonitorMinFiles }),
		}},
		{"Agent ref cleanup", []settingField{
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
	errors    [SettingsTabCount]*ui.Signal[string]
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
		values:    make(map[string]*ui.Signal[string]),
		savingTab: SettingsTabCount,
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
	if tab < SettingsTabCount && d.errors[tab] != nil {
		d.errors[tab].Set("")
	}
	for _, group := range settingsFieldGroups[tab] {
		for _, field := range group.fields {
			d.values[field.label].Set(field.value(cfg))
		}
	}
}

func (d *settingsDrafts) dirty(cfg *config.Config, tab SettingsTab) bool {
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
	next := cfg.Clone()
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
	if group == "External apps (Open In)" {
		switch field.label {
		case "Default Editor", "Additional Editors":
			keywords = "code cursor zed installed apps external applications"
		case "External Git GUI":
			keywords = "fork tower installed apps external applications"
		case "Terminal":
			keywords = "ghostty iterm installed apps external applications"
		}
	}
	return settingMatches(query, settingsTitles[tab], group, field.label, field.caption, keywords)
}

func settingsRefsMatch(query string) bool {
	return settingMatches(query, "Health & Scanning Agent ref cleanup Protected refs Safe List Always preserved refs/heads refs/remotes refs/tags refs/stash refs/orca refs/archive")
}

func settingsWorkflowMatches(query, field string) bool {
	return settingMatches(query, settingsTitles[SettingsWorkflowDiff], "Sync & history", field)
}

func settingsDiffMatches(query, field string) bool {
	return settingMatches(query, settingsTitles[SettingsWorkflowDiff], "Diff display", field)
}

func settingsFields(read func() *ViewModel, palette settingsPalette, act Actions, d *settingsDrafts, tab SettingsTab, query string, width func() float32) {
	busy := func() bool { return read().SettingsSaving }
	if tab == SettingsWorkflowDiff {
		settingsWorkflowDiff(read, palette, act, d, busy, query, width)
		return
	}
	for _, group := range settingsFieldGroups[tab] {
		var rows []func()
		for _, field := range group.fields {
			if !settingsFieldMatches(query, tab, group.title, field) {
				continue
			}
			f := field
			rows = append(rows, func() { settingsFieldRow(palette, f, d.values[f.label], busy) })
		}
		if group.title == "Agent ref cleanup" && settingsRefsMatch(query) {
			rows = append(rows, func() { settingsProtectedRefs(palette) })
		}
		hint := ""
		if group.title == "Discovery & concurrency" {
			hint = "Triggers rescan"
		}
		settingsGroup(palette, group.title, hint, rows...)
	}
}

func settingsWorkflowDiff(read func() *ViewModel, palette settingsPalette, act Actions, d *settingsDrafts, busy func() bool, query string, width func() float32) {
	groups := settingsFieldGroups[SettingsWorkflowDiff]
	syncGroup := groups[0]
	largeDiffGroup := groups[1]
	appsGroup := groups[2]

	// 1. Sync & history
	var syncRows []func()
	if settingsWorkflowMatches(query, "Default Pull Mode rebase ff only merge strategy") {
		syncRows = append(syncRows, func() {
			settingsRow(palette, "Default Pull Mode", func() string {
				if disp := ResolveShortcutsFor(read()).Display(CmdPull); disp != "" {
					return "Strategy for single-repo Pull and " + disp + " (batch Pull All stays FF-only)."
				}
				return "Strategy for single-repo Pull (batch Pull All stays FF-only)."
			}, func() {
				modes := [...]model.PullStrategy{model.PullRebase, model.PullFFOnly, model.PullMerge}
				segmentedControl(palette, []string{"Rebase", "FF Only", "Merge"}, func() int {
					return slices.Index(modes[:], read().defaultPullStrategy())
				}, false, func(i int) {
					if act.SetPullStrategy != nil {
						act.SetPullStrategy(modes[i])
					}
				})
			})
		})
	}
	if settingsWorkflowMatches(query, "Default Merge Mode ff no-ff ff-only fast-forward commit merge strategy") {
		syncRows = append(syncRows, func() {
			settingsRow(palette, "Default Merge Mode", func() string {
				return "Default type in the Merge dialog (remembers your last choice)."
			}, func() {
				modes := [...]model.MergeStrategy{model.MergeDefault, model.MergeNoFF, model.MergeFFOnly}
				segmentedControl(palette, []string{"Default", "No-FF", "FF-Only"}, func() int {
					return slices.Index(modes[:], read().defaultMergeStrategy())
				}, false, func(i int) {
					if act.SetMergeStrategy != nil {
						act.SetMergeStrategy(modes[i])
					}
				})
			})
		})
	}
	if settingsWorkflowMatches(query, "Commit Sort Order date topology graph") {
		syncRows = append(syncRows, func() {
			settingsRow(palette, "Commit Sort Order", func() string {
				return "Order commits by date (--date-order) or branch topology (--topo-order)."
			}, func() {
				orders := [...]model.CommitSortOrder{model.SortByDate, model.SortByTopo}
				segmentedControl(palette, []string{"By Date", "Topology"}, func() int {
					if read().HistorySortOrder == model.SortByTopo {
						return 1
					}
					return 0
				}, false, func(i int) {
					if act.SetHistorySortOrder != nil {
						act.SetHistorySortOrder(orders[i])
					}
				})
			})
		})
	}
	for _, field := range syncGroup.fields {
		if settingsFieldMatches(query, SettingsWorkflowDiff, syncGroup.title, field) {
			f := field
			syncRows = append(syncRows, func() { settingsFieldRow(palette, f, d.values[f.label], busy) })
		}
	}
	settingsGroup(palette, "Sync & history", "", syncRows...)

	// 2. Diff display (ONE single Diff Layout control + toggles + collapsible Large-file safeguards)
	var diffRows []func()
	if settingsDiffMatches(query, "Diff Layout Diff View Mode show side-by-side unified") {
		diffRows = append(diffRows, func() { settingsDiffLayout(read, palette, act, "Diff Layout") })
	}
	if settingsDiffMatches(query, "Ignore Whitespace suppress whitespace-only changes") {
		diffRows = append(diffRows, func() {
			settingsRow(palette, "Ignore Whitespace", func() string { return "Suppress whitespace-only changes in diff views (-w)." }, func() {
				settingsToggleSwitch(palette, "Ignore Whitespace",
					func() bool { return read().IgnoreWhitespace },
					func() bool { return act.ToggleIgnoreWhitespace == nil },
					func() { safeCall(act.ToggleIgnoreWhitespace) },
				)
			})
		})
	}
	if settingsDiffMatches(query, "Hide Formatting collapse formatting-only changes") {
		diffRows = append(diffRows, func() {
			settingsRow(palette, "Hide Formatting", func() string { return "Collapse formatting-only hunks in supported source files." }, func() {
				settingsToggleSwitch(palette, "Hide Formatting",
					func() bool { return read().HideFormatting },
					func() bool { return act.ToggleHideFormatting == nil },
					func() { safeCall(act.ToggleHideFormatting) },
				)
			})
		})
	}
	if settingsDiffMatches(query, "Ignore Comments hide comment-only changes") {
		diffRows = append(diffRows, func() {
			settingsRow(palette, "Ignore Comments", func() string { return "Suppress comment-only hunks in supported source files." }, func() {
				settingsToggleSwitch(palette, "Ignore Comments",
					func() bool { return read().IgnoreComments },
					func() bool { return act.ToggleIgnoreComments == nil },
					func() { safeCall(act.ToggleIgnoreComments) },
				)
			})
		})
	}

	var matchedLargeFields []settingField
	for _, field := range largeDiffGroup.fields {
		if settingsFieldMatches(query, SettingsWorkflowDiff, largeDiffGroup.title, field) {
			matchedLargeFields = append(matchedLargeFields, field)
		}
	}
	if len(matchedLargeFields) > 0 {
		showLargeDiff := ui.NewSignal(false)
		queryMatchesLarge := strings.TrimSpace(query) != ""
		largeDiffDirty := func() bool {
			cfg := settingsConfig(read)
			for _, f := range largeDiffGroup.fields {
				if d.values[f.label].Get() != f.value(cfg) {
					return true
				}
			}
			return false
		}
		expanded := func() bool { return showLargeDiff.Get() || queryMatchesLarge || largeDiffDirty() }
		diffRows = append(diffRows, func() {
			ui.Column().Style(s.Width(s.Fill)).Children(func() {
				ui.Dynamic(func() {
					cfg := settingsConfig(read)
					summary := fmt.Sprintf("Collapse > %s or %d lines", formatBytes(cfg.Diff.MaxFileBytes, true), cfg.Diff.MaxFileLines)
					settingsDisclosureRow(palette, "Large-file safeguards", summary, expanded, func() {
						showLargeDiff.Set(!showLargeDiff.Get())
					})
				})
				ui.Show(expanded, func() {
					ui.Column().Style(s.Width(s.Fill), s.Padding(8, 0, 2, 0), s.Gap(12)).Children(func() {
						for _, field := range matchedLargeFields {
							f := field
							settingsFieldRow(palette, f, d.values[f.label], busy)
						}
					})
				})
			})
		})
	}
	settingsGroup(palette, "Diff display", "", diffRows...)

	// 3. External apps (Open In)
	settingsApplications(read, palette, act, d, appsGroup, busy, query, width)
}

func settingsApplications(read func() *ViewModel, palette settingsPalette, act Actions, d *settingsDrafts, group settingFieldsGroup, busy func() bool, query string, width func() float32) {
	var rows, tools []func()
	apps := ui.Untrack(read).InstalledApps
	for _, field := range group.fields {
		if !settingsFieldMatches(query, SettingsWorkflowDiff, group.title, field) {
			continue
		}
		f := field
		label, values, hint := f.label, apps.Editors, ""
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
		saveChip := func(nextVal string) {
			if act.SaveConfig == nil || busy() {
				return
			}
			next := settingsConfig(read).Clone()
			if err := f.write(&next, nextVal); err == nil {
				d.savingTab = SettingsWorkflowDiff
				if err := act.SaveConfig(next, SettingsWorkflowDiff, false); err != nil {
					d.savingTab = SettingsTabCount
					d.errors[SettingsWorkflowDiff].Set(err.Error())
				}
			}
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
									if disp := ResolveShortcutsFor(read()).Display(CmdOpenEditor); disp != "" {
										return "Used by Open In and " + disp + "."
									}
									return "Used by Open In."
								})
							} else {
								settingsCaption(palette, f.caption)
							}
						}
					})
					inputWidth := float32(200)
					if compact {
						inputWidth = 112
					}
					ui.TextInput(value).Placeholder(f.placeholder).Label(label).Disabled(busy).
						Style(settingsInputStyle(palette, false), s.Width(inputWidth), s.Height(30))
				})
				settingsAppChips(palette, values, value, busy, label == "Additional Editors", saveChip)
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
		return s.Of(s.Height(height), typography, s.Padding(0, 9),
			s.TextColor(p.TextPrimary), s.Background(p.BgInput), s.BorderWidth(1), s.BorderColor(p.BorderHairline),
			s.Shadow(insetShadowFor(p)), s.Radius(theme.RadiusMd), s.Hover(s.BorderColor(p.BorderStrong)))
	})
}

func settingsProtectedRefs(palette settingsPalette) {
	ui.Column().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
		ui.Row().Style(s.Gap(8), s.Align(s.Center), s.Wrap(true)).Children(func() {
			ui.Dynamic(func() { StatusDot(palette(), model.HealthOK) })
			ui.Text("Protected refs").Style(s.FontWeight(s.Medium),
				s.FontSize(func() float32 { return palette().FontBodySm }), s.TextColor(func() s.Color { return palette().TextPrimary }))
			ui.Dynamic(func() { p := palette(); Badge(p, "Always preserved", p.HealthOK, p.HealthOK.Alpha(.12)) })
		})
		ui.Row().Style(s.Gap(6), s.Wrap(true)).Children(func() {
			for _, ref := range []string{"refs/heads/*", "refs/remotes/*", "refs/tags/*", "refs/stash", "refs/orca/*", "refs/archive/*"} {
				settingsUnit(palette, ref)
			}
		})
	})
}

func (d *settingsDrafts) needsRescan(cfg *config.Config, tab SettingsTab) bool {
	switch tab {
	case SettingsHosts:
		for _, group := range settingsFieldGroups[tab] {
			for _, field := range group.fields {
				if (field.label == "Hidden Repositories" || field.label == "Hidden Directories") &&
					d.values[field.label].Get() != field.value(cfg) {
					return true
				}
			}
		}
	case SettingsHealth:
		for _, group := range settingsFieldGroups[tab] {
			if group.title != "Discovery & concurrency" {
				continue
			}
			for _, field := range group.fields {
				if field.label != "Fetch Concurrency" && d.values[field.label].Get() != field.value(cfg) {
					return true
				}
			}
		}
	}
	return false
}

func (d *settingsDrafts) save(read func() *ViewModel, act Actions, tab SettingsTab) {
	cfg := settingsConfig(read)
	if !settingsHasDrafts(tab) || act.SaveConfig == nil || read().SettingsSaving || !d.dirty(cfg, tab) && d.errors[tab].Peek() == "" {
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
		d.savingTab = SettingsTabCount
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
					return s.Of(s.Shadow(cardShadowFor(p)), s.BorderColor(p.BorderStrong), s.Background(p.BgCard))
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
					Style(s.Height(30))
				ui.DynamicOn(rescan, func(scan bool) {
					label := "Save Changes"
					if scan {
						label = "Save & Rescan"
					}
					actionButton(palette, label, func() ButtonVariant { return BtnPrimary }, func() bool { return busy() || act.SaveConfig == nil },
						func() { d.save(read, act, tab) }).Style(s.Height(30), s.Padding(0, 13))
				})
			})
		})
	})
}

func settingsAppChips(palette settingsPalette, apps []string, value *ui.Signal[string], busy func() bool, multiple bool, onCommit func(string)) {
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
			appName := name
			active := func() bool {
				if multiple {
					return selected(appName)
				}
				return strings.EqualFold(strings.TrimSpace(value.Get()), appName)
			}
			styledActionButton(palette, func() ButtonVariant { return BtnSecondary }, busy, func() {
				var nextVal string
				if !multiple {
					nextVal = appName
				} else {
					var items []string
					on := active()
					for item := range strings.SplitSeq(value.Get(), ",") {
						if item = strings.TrimSpace(item); item != "" && !strings.EqualFold(item, appName) {
							items = append(items, item)
						}
					}
					if !on {
						items = append(items, appName)
					}
					nextVal = strings.Join(items, ", ")
				}
				value.Set(nextVal)
				if onCommit != nil {
					onCommit(nextVal)
				}
			}).Label(appName).AccessSelected(active).Style(s.Padding(0, 10), s.Gap(6), s.Radius(theme.RadiusMd), palette.style(func(p theme.Palette) s.Attr {
				bg, fg, border, weight := p.BgInset, p.TextSecondary, s.Transparent, s.Medium
				var shadow []s.BoxShadow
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
				ui.Text(appName).Style(s.SingleLine(true), s.FontSize(func() float32 { return min(palette().FontBodySm, 14) }))
			})
		}
	})
}
