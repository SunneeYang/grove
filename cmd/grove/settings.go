package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	groveapp "grove/internal/app"
	"grove/internal/config"
	"grove/internal/core/model"
	"grove/internal/core/workspace"
)

const (
	settingsHosts = iota
	settingsGitAuth
	settingsWorkflow
	settingsHealth
	settingsAppearance
	settingsShortcuts
)

var settingsTabs = [...]string{"Hosts & Roots", "Git & Auth", "Workflow & Diff", "Health & Scan", "Appearance", "Shortcuts"}
var compactSettingsTabs = [...]string{"Hosts", "Git", "Flow", "Health", "Appear", "Keys"}
var appearanceModes = []string{"system", "light", "dark"}
var pullStrategyChoices = []string{"rebase", "ff_only", "merge"}
var historySortChoices = []string{"date", "topo"}
var updatePolicyChoices = []string{config.UpdatePolicyNotify, config.UpdatePolicyAuto, config.UpdatePolicyManual}

var settingsNavGroups = [...]struct {
	title string
	tabs  []int
}{
	{"Workspace", []int{settingsHosts, settingsGitAuth}},
	{"Workflow", []int{settingsWorkflow, settingsHealth}},
	{"App", []int{settingsAppearance, settingsShortcuts}},
}

type settingsState struct {
	next       config.Config
	tab, index int
	rail       bool
	edit       *settingEdit
}

type settingEdit struct {
	label, text string
	apply       func(string) error
}

type settingField struct {
	section      string
	label, value string
	set          func(string) error
	action       func() tea.Cmd
	choices      []string
	apps         []string
	app          bool
}

type installedAppsMsg struct{ apps workspace.InstalledApps }

func settingsWidth(w int) int {
	if w < 86 {
		return min(60, w-4)
	}
	return min(78, w-4)
}

func (m *app) openSettings(tab int) tea.Cmd {
	m.dialog = &dialog{kind: "settings", settings: &settingsState{next: m.cfg.Clone(), tab: tab, rail: settingsWidth(m.width) >= 62}}
	if tab == settingsHosts || tab == settingsGitAuth || tab == settingsWorkflow {
		m.dialog.settings.rail = false
	}
	var cmds []tea.Cmd
	if m.apps == nil && !m.appsBusy {
		m.appsBusy = true
		cmds = append(cmds, func() tea.Msg { return installedAppsMsg{workspace.DiscoverInstalledApps()} })
	}
	if !m.gitAuth.loading {
		if cmd := m.loadGitAuth(); cmd != nil {
			cmds = append(cmds, cmd)
		}
	}
	if tab == settingsHosts {
		if cmd := m.loadRemoteSettings(); cmd != nil {
			cmds = append(cmds, cmd)
		}
	}
	return tea.Batch(cmds...)
}

func (m *app) onSettingsTabEntered(tab int) tea.Cmd {
	switch tab {
	case settingsGitAuth:
		if !m.gitAuth.loaded && !m.gitAuth.loading {
			return m.loadGitAuth()
		}
	case settingsHosts:
		if m.remoteSettings == nil || (!m.remoteSettings.loaded && !m.remoteSettings.loading) {
			return m.loadRemoteSettings()
		}
	}
	return nil
}

func (m *app) saveConfig(next config.Config, message string) tea.Cmd {
	if err := next.Normalize(); err != nil {
		m.configError(err)
		return nil
	}
	if m.configPath != "" {
		if m.configSaver == nil {
			m.configSaver = groveapp.NewConfigSaver()
		}
		m.configRev = m.configSaver.NextRevision()
		if err := m.configSaver.Save(m.configRev, m.configPath, &next); err != nil {
			m.configError(err)
			return nil
		}
	}
	old := m.cfg
	m.cfg = &next
	oldSvc := m.svc
	nextSvc, changes := groveapp.RebuildServices(oldSvc, old, m.cfg, m.bus)
	m.svc = nextSvc
	if m.remoteMgr != nil {
		m.remoteMgr.SetLocalServices(nextSvc, m.cfg)
	}
	oldSvc.CloseReplaced(nextSvc)
	groupOrderChanged := old != nil && !slices.Equal(old.Groups.Order, next.Groups.Order)
	if !changes.Workspace && groupOrderChanged && m.svc.Workspace != nil {
		m.svc.Workspace.SetGroupOrder(next.Groups.Order)
	}
	if old.UI.Appearance != next.UI.Appearance {
		applyAppearance(next.UI.Appearance, m.systemDark)
		m.styles = NewStyles()
	}
	m.invalidateWatchLoads()
	m.repoCache.Clear()
	m.watchRepos()
	m.groups = slices.Clone(next.Groups.Order)
	if old.UI.DiffMode != next.UI.DiffMode {
		m.diffModeManual = false
		m.setSplit(m.defaultSplitForWidth())
	}
	historySortChanged := old != nil && old.UI.HistorySort != next.UI.HistorySort
	if historySortChanged {
		if next.UI.HistorySort == "topo" {
			m.stage.sort = model.SortByTopo
		} else {
			m.stage.sort = model.SortByDate
		}
	}
	if old == nil || old.UI.RepoSort != next.UI.RepoSort ||
		!slices.Equal(old.Groups.HiddenRepos, next.Groups.HiddenRepos) ||
		!slices.Equal(old.Groups.HiddenDirs, next.Groups.HiddenDirs) ||
		!slices.Equal(old.Groups.PinnedRepos, next.Groups.PinnedRepos) {
		m.rebuildRows()
		m.syncActive()
	}
	if old == nil || old.Update.Policy != next.Update.Policy {
		m.syncUpdateScheduler()
	}
	m.setNotice(message, nil)
	remoteCmd := m.applyRemoteConfigChanges(old, &next)
	gitChanged := changes.Git || groveapp.GitConfigChanged(old, &next)
	if gitChanged {
		m.gitAuth.loaded = false
	}
	if groveapp.WorkspaceConfigChanged(old, &next) || changes.Worktree || changes.Health || groupOrderChanged || gitChanged {
		m.busy = "Scanning repositories…"
		m.stopLoads()
		cmds := []tea.Cmd{m.refreshHost(groveapp.LocalHostID), remoteCmd}
		if gitChanged {
			cmds = append(cmds, m.loadGitAuth())
		}
		return tea.Batch(cmds...)
	}
	if changes.Diff || old.UI.IgnoreWhitespace != next.UI.IgnoreWhitespace {
		cmds := []tea.Cmd{m.loadPatch(false), remoteCmd}
		if historySortChanged && m.active.target() != "" {
			cmds = append(cmds, m.loadGraph(false))
		}
		return tea.Batch(cmds...)
	}
	if old.UI.HideFormatting != next.UI.HideFormatting || old.UI.IgnoreComments != next.UI.IgnoreComments {
		m.applyDiffFilters()
	}
	if historySortChanged && m.active.target() != "" {
		return tea.Batch(m.loadGraph(false), remoteCmd)
	}
	return remoteCmd
}

type diffConfigMsg struct {
	rev uint64
	err error
}

func (m *app) toggleDiffPreference(key string) tea.Cmd {
	next := m.cfg.Clone()
	var load tea.Cmd
	switch key {
	case "w":
		next.UI.IgnoreWhitespace = !next.UI.IgnoreWhitespace
	case "f":
		next.UI.HideFormatting = !next.UI.HideFormatting
	case "I", "#":
		next.UI.IgnoreComments = !next.UI.IgnoreComments
	}
	m.cfg = &next
	if key == "w" {
		load = m.loadPatch(false)
	} else {
		m.applyDiffFilters()
	}
	if m.configPath == "" {
		return load
	}
	if m.configSaver == nil {
		m.configSaver = groveapp.NewConfigSaver()
	}
	rev := m.configSaver.NextRevision()
	m.configRev = rev
	path, saver := m.configPath, m.configSaver
	snapshot := next.Clone()
	return tea.Batch(load, func() tea.Msg {
		return diffConfigMsg{rev, saver.Save(rev, path, &snapshot)}
	})
}

func (m *app) rememberUIPref(apply func(*config.UIConfig) bool) tea.Cmd {
	if m.cfg == nil {
		return nil
	}
	next := m.cfg.Clone()
	if !apply(&next.UI) {
		return nil
	}
	m.cfg = &next
	if m.configPath == "" {
		return nil
	}
	if m.configSaver == nil {
		m.configSaver = groveapp.NewConfigSaver()
	}
	rev := m.configSaver.NextRevision()
	m.configRev = rev
	path, saver := m.configPath, m.configSaver
	fallback := next.Clone()
	return func() tea.Msg {
		snapshot := fallback
		if _, err := os.Stat(path); err == nil {
			if disk, err := config.Load(path); err == nil {
				snapshot = disk.Clone()
				apply(&snapshot.UI)
			}
		}
		return diffConfigMsg{rev, saver.Save(rev, path, &snapshot)}
	}
}

func (m *app) rememberCreateTagPush(push bool) tea.Cmd {
	return m.rememberUIPref(func(u *config.UIConfig) bool {
		if u.CreateTagPush == push {
			return false
		}
		u.CreateTagPush = push
		return true
	})
}

func (m *app) rememberPushAllTags(push bool) tea.Cmd {
	return m.rememberUIPref(func(u *config.UIConfig) bool {
		if u.PushAllTags == push {
			return false
		}
		u.PushAllTags = push
		return true
	})
}

func (m *app) rememberStashSwitchReapply(reapply bool) tea.Cmd {
	return m.rememberUIPref(func(u *config.UIConfig) bool {
		if u.StashSwitchReapply == reapply {
			return false
		}
		u.StashSwitchReapply = reapply
		return true
	})
}

func (m *app) applyDiffFilters() {
	s := &m.stage
	i, found := slices.BinarySearch(s.visibleHunks, s.hunk)
	delta := 0
	if found {
		delta = max(0, s.offset-s.marks()[i])
	}
	m.rebuildDiffRows()
	m.clampDiffHorizontal()
	i, found = slices.BinarySearch(s.visibleHunks, s.hunk)
	if marks := s.marks(); len(marks) > 0 {
		if !found {
			delta = 0
		}
		i = min(i, len(marks)-1)
		m.setPatchOffset(marks[i] + delta)
	} else {
		s.offset = 0
	}
}

func (m *app) configError(err error) {
	if m.dialog != nil {
		m.dialog.err = err
	}
	m.setNotice("Settings could not be saved", err)
}

func (m *app) setAppearance(mode string) tea.Cmd {
	next := m.cfg.Clone()
	next.UI.Appearance = mode
	cmd := m.saveConfig(next, "Appearance set to "+mode)
	if m.cfg.UI.Appearance == mode && m.dialog != nil && m.dialog.kind == "settings" {
		m.dialog.settings.next.UI.Appearance = mode
	}
	return cmd
}

func csvValues(text string) []string {
	var values []string
	for _, value := range strings.Split(text, ",") {
		if value = strings.TrimSpace(value); value != "" {
			values = append(values, value)
		}
	}
	return values
}

func (m *app) settingsFields(state *settingsState) []settingField {
	c := &state.next
	text := func(label string, value *string) settingField {
		return settingField{label: label, value: *value, set: func(s string) error { *value = s; return nil }}
	}
	number := func(label string, value *int) settingField {
		return settingField{label: label, value: strconv.Itoa(*value), set: func(s string) error {
			n, err := strconv.Atoi(s)
			if err != nil || n < 0 {
				return errors.New("Enter a non-negative whole number")
			}
			*value = n
			return nil
		}}
	}
	list := func(label string, value *[]string) settingField {
		return settingField{label: label, value: strings.Join(*value, ", "), set: func(s string) error { *value = csvValues(s); return nil }}
	}
	flag := func(label string, value *bool) settingField {
		return settingField{label: label, value: strconv.FormatBool(*value), choices: []string{"false", "true"},
			set: func(s string) error { *value = s == "true"; return nil }}
	}
	switch state.tab {
	case settingsHosts:
		fields := make([]settingField, 0, len(c.Roots)+10)
		for i := range c.Roots {
			fields = append(fields, text("Workspace root", &c.Roots[i]))
		}
		fields = append(fields,
			list("Hidden repos", &c.Groups.HiddenRepos),
			list("Hidden dirs", &c.Groups.HiddenDirs),
			list("Group order", &c.Groups.Order),
		)
		if len(fields) > 0 {
			fields[0].section = "This computer"
		}
		return append(fields, m.remoteSettingsFields(m.dialog, state)...)
	case settingsGitAuth:
		fields := m.gitAuthFields(m.dialog, state)
		if defaultText(c.Git.Source, config.GitSourceAuto) != config.GitSourceCustom {
			fields = slices.DeleteFunc(fields, func(f settingField) bool { return f.label == "Custom git path" })
		}
		return fields
	case settingsWorkflow:
		var apps workspace.InstalledApps
		if m.apps != nil {
			apps = *m.apps
		}
		app := func(label string, value *string, installed []string) settingField {
			field := text(label, value)
			field.app, field.apps = true, installed
			return field
		}
		editor := app("Default editor", &c.External.Editor, apps.Editors)
		editor.section = "External apps"
		pull := settingField{
			section: "Sync & history",
			label:   "Default pull mode",
			value:   defaultText(c.UI.PullStrategy, "rebase"),
			choices: pullStrategyChoices,
			set:     func(s string) error { c.UI.PullStrategy = s; return nil },
		}
		sortOrder := settingField{
			label:   "Commit sort order",
			value:   defaultText(c.UI.HistorySort, "date"),
			choices: historySortChoices,
			set:     func(s string) error { c.UI.HistorySort = s; return nil },
		}
		mode := text("Default diff mode", &c.UI.DiffMode)
		mode.section = "Diff display"
		mode.value = c.UI.DiffMode
		mode.choices = []string{config.DiffAuto, config.DiffUnified, config.DiffSideBySide}
		return []settingField{
			editor,
			app("External Git GUI", &c.External.GitGUI, apps.GitGUIs),
			app("Terminal", &c.External.Terminal, apps.Terminals),
			list("Extra editors", &c.External.ExtraEditors),
			pull,
			sortOrder,
			text("Worktree template", &c.WorktreeTemplate),
			mode,
			flag("Ignore whitespace (-w)", &c.UI.IgnoreWhitespace),
			flag("Hide formatting hunks", &c.UI.HideFormatting),
			flag("Ignore comment hunks", &c.UI.IgnoreComments),
			{label: "Max file bytes", value: strconv.FormatInt(c.Diff.MaxFileBytes, 10), set: func(s string) error {
				n, err := strconv.ParseInt(s, 10, 64)
				if err != nil || n <= 0 {
					return errors.New("Enter a positive byte limit")
				}
				c.Diff.MaxFileBytes = n
				return nil
			}},
			number("Max file lines", &c.Diff.MaxFileLines),
		}
	case settingsHealth:
		depth := number("Max scan depth", &c.MaxScanDepth)
		depth.section = "Scanning"
		warnGit := number("Warn .git size (MB)", &c.Health.WarnGitMB)
		warnGit.section = "Health thresholds"
		return []settingField{
			depth,
			number("Scan concurrency", &c.ScanConcurrency),
			number("Fetch concurrency", &c.FetchConcurrency),
			list("Skip dirs", &c.SkipDirs),
			warnGit,
			number("Warn LFS size (MB)", &c.Health.WarnLFSmb),
			number("fsmonitor min files", &c.Health.FSMonitorMinFiles),
			list("Cleanable ref prefixes", &c.Health.CleanableRefPrefixes),
		}
	case settingsAppearance:
		policy := defaultText(c.Update.Policy, config.UpdatePolicyNotify)
		fields := []settingField{
			{label: "Theme", value: c.UI.Appearance, choices: appearanceModes},
			{
				section: "Updates",
				label:   "Update policy",
				value:   policy,
				choices: updatePolicyChoices,
				set:     func(s string) error { c.Update.Policy = s; return nil },
			},
		}
		if strings.TrimSpace(c.Update.SkippedVersion) != "" {
			skipped := c.Update.SkippedVersion
			fields = append(fields, settingField{
				label: "Skipped version",
				value: formatUpdateVersion(skipped) + " · Enter to reset",
				action: func() tea.Cmd {
					c.Update.SkippedVersion = ""
					return nil
				},
			})
		}
		return fields
	}
	return nil
}

func setSettingsTab(s *settingsState, tab int) {
	s.tab, s.index = (tab+len(settingsTabs))%len(settingsTabs), 0
}

func (m *app) cancelSettingsInput(d *dialog) bool {
	if d.settings == nil || d.settings.edit == nil {
		return false
	}
	d.settings.edit, d.err = nil, nil
	return true
}

func (m *app) settingsKey(d *dialog, key tea.KeyMsg) tea.Cmd {
	s, k := d.settings, key.String()
	if s.edit != nil {
		if k != "enter" {
			s.edit.text = editInput(s.edit.text, key)
			return nil
		}
		d.err = s.edit.apply(strings.TrimSpace(s.edit.text))
		if d.err == nil {
			s.edit = nil
		}
		return nil
	}
	if k == "ctrl+s" || d.kind == "onboarding" && k == "enter" {
		if d.kind == "onboarding" && s.next.NeedsOnboarding() {
			d.err = errors.New("Add a workspace folder or connect a remote computer")
			return nil
		}
		d.err = nil
		nextCfg := s.next.Clone()
		if m.cfg != nil {
			for i := range nextCfg.Hosts {
				if j := slices.IndexFunc(m.cfg.Hosts, func(h config.HostConfig) bool { return h.ID == nextCfg.Hosts[i].ID }); j >= 0 {
					if m.cfg.Hosts[j].AllowAutoStart && !nextCfg.Hosts[i].AllowAutoStart {
						nextCfg.Hosts[i].AllowAutoStart = true
					}
				}
			}
		}
		if d.kind == "onboarding" {
			m.dialog = nil
			cmd := m.saveConfig(nextCfg, "Settings saved")
			if m.cfg.NeedsOnboarding() {
				msg := "Settings could not be saved"
				if m.lastErr != nil && m.lastErr.detail != "" {
					msg = m.lastErr.detail
				}
				m.dialog, d.err = d, errors.New(msg)
			}
			return cmd
		}
		cmd := m.saveConfig(nextCfg, "Settings saved")
		if d.err == nil {
			m.dialog = nil
		}
		return cmd
	}
	switch k {
	case "[":
		setSettingsTab(s, s.tab-1)
		return m.onSettingsTabEntered(s.tab)
	case "]":
		setSettingsTab(s, s.tab+1)
		return m.onSettingsTabEntered(s.tab)
	case "tab", "shift+tab":
		if settingsWidth(m.width) < 62 {
			step := 1
			if k == "shift+tab" {
				step = -1
			}
			setSettingsTab(s, s.tab+step)
			return m.onSettingsTabEntered(s.tab)
		} else {
			s.rail = !s.rail
		}
	case "r":
		if d.kind == "settings" {
			s.next = m.cfg.Clone()
			s.index, d.err = 0, nil
			if s.tab == settingsGitAuth {
				return m.loadGitAuth()
			}
			if s.tab == settingsHosts {
				return m.loadRemoteSettings()
			}
		}
	}
	if d.kind == "onboarding" || s.tab == settingsHosts && !s.rail {
		switch k {
		case "a":
			s.edit = &settingEdit{label: "Workspace path", apply: s.addRoot}
			return nil
		case ".":
			cwd, err := os.Getwd()
			if err == nil {
				err = s.addRoot(cwd)
			}
			d.err = err
			return nil
		case "p":
			if d.kind == "onboarding" {
				d.err = nil
				m.openAddPeerHostDialog(d, s)
				return nil
			}
		case "s":
			if d.kind == "onboarding" {
				d.err = nil
				m.openAddSSHHostDialog(d, s)
				return nil
			}
		case "d":
			if s.index < len(s.next.Roots) {
				s.next.Roots = slices.Delete(s.next.Roots, s.index, s.index+1)
			} else if d.kind == "onboarding" {
				hostIdx := s.index - len(s.next.Roots)
				if hostIdx >= 0 && hostIdx < len(s.next.Hosts) {
					s.next.Hosts = slices.Delete(s.next.Hosts, hostIdx, hostIdx+1)
				}
			}
			total := len(s.next.Roots)
			if d.kind == "onboarding" {
				total += len(s.next.Hosts)
			}
			s.index = min(s.index, max(0, total-1))
			return nil
		}
		if d.kind == "onboarding" {
			s.index, _ = listMove(k, s.index, len(s.next.Roots)+len(s.next.Hosts), 8)
			return nil
		}
	}
	if s.rail && settingsWidth(m.width) >= 62 {
		if tab, ok := listMove(k, s.tab, len(settingsTabs), 5); ok {
			setSettingsTab(s, tab)
			return m.onSettingsTabEntered(s.tab)
		} else if k == "enter" || k == "right" {
			s.rail = false
		}
		return nil
	}
	if s.tab == settingsShortcuts {
		s.index, _ = listMove(k, s.index, len(helpRows(m.settingsFieldWidth())), 8)
		return nil
	}
	fields := m.settingsFields(s)
	if len(fields) > 0 && s.index >= len(fields) {
		s.index = len(fields) - 1
	}
	if index, ok := listMove(k, s.index, len(fields), 8); ok {
		s.index = index
		return nil
	}
	if len(fields) == 0 || s.index >= len(fields) {
		return nil
	}
	field := fields[s.index]
	if len(field.choices) > 0 && (k == " " || k == "enter" || k == "left" || k == "right") {
		offset := 1
		if k == "left" {
			offset = len(field.choices) - 1
		}
		next := field.choices[(max(0, slices.Index(field.choices, field.value))+offset)%len(field.choices)]
		if s.tab == settingsAppearance && field.label == "Theme" {
			return m.setAppearance(next)
		}
		d.err = field.set(next)
		if nextFields := m.settingsFields(s); len(nextFields) > 0 && s.index >= len(nextFields) {
			s.index = len(nextFields) - 1
		}
	} else if k == "enter" {
		if field.action != nil {
			cmd := field.action()
			if nextFields := m.settingsFields(s); len(nextFields) > 0 && s.index >= len(nextFields) {
				s.index = len(nextFields) - 1
			}
			return cmd
		}
		if field.set == nil {
			return nil
		}
		if field.app {
			options := append([]string{"Custom…", "Clear"}, field.apps...)
			m.dialog = &dialog{kind: "settings-app", title: field.label, parent: d, paths: options,
				submit: func(picker *dialog) tea.Cmd {
					m.dialog = d
					switch picker.index {
					case 0:
						s.edit = &settingEdit{field.label, field.value, field.set}
					case 1:
						d.err = field.set("")
					default:
						d.err = field.set(options[picker.index])
					}
					return nil
				}}
		} else {
			s.edit = &settingEdit{field.label, field.value, field.set}
		}
	}
	return nil
}

func (s *settingsState) addRoot(path string) error {
	if path == "" {
		return errors.New("Enter a workspace folder")
	}
	path, err := expandConfigPath(path)
	if err != nil {
		return err
	}
	path, err = filepath.Abs(path)
	if err != nil {
		return err
	}
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("%s is not a folder", path)
	}
	if !slices.Contains(s.next.Roots, path) {
		s.next.Roots = append(s.next.Roots, path)
	}
	s.index = slices.Index(s.next.Roots, path)
	return nil
}

func (m *app) settingsFieldWidth() int {
	w := settingsWidth(m.width) - 6
	if settingsWidth(m.width) >= 62 {
		w -= 19
	}
	return max(1, w)
}

func (m *app) settingsCapacity() int {
	maxH := min(24, m.height-4)
	chrome := 3
	if maxH >= 5 {
		chrome = 4
	}
	return max(1, maxH-chrome)
}

func (m *app) settingsContent(d *dialog, w int) (string, string, []string, int, string) {
	s, styles := d.settings, m.styles
	if s.edit != nil {
		lines := []string{styles.RepoName.Render(s.edit.label), onSurface(fit(terminalText(s.edit.text)+"█", w), tuiBgInput)}
		editHint := "Enter apply · Esc cancel"
		if d.kind == "onboarding" {
			editHint = "Enter apply path (then Enter to save) · Esc cancel"
		}
		return "Edit " + s.edit.label, "", lines, 1, editHint
	}
	if d.kind == "onboarding" {
		cwd, _ := os.Getwd()
		lines := []string{
			styles.Muted.Render("Add local workspace folders or connect a remote computer."),
			"",
			styles.Brand.Render("[.]") + " Add Current Directory (" + terminalText(cwd) + ")",
			styles.Brand.Render("[a]") + " Enter Path Manually",
			styles.HostRemoteAccent.Render("[p]") + " Pair Remote Computer (grove-pair://)",
			styles.HostRemoteAccent.Render("[s]") + " Connect Linux Server (SSH)",
			"",
		}
		totalItems := len(s.next.Roots) + len(s.next.Hosts)
		if totalItems > 0 && s.index >= totalItems {
			s.index = totalItems - 1
		}
		for i, root := range s.next.Roots {
			rs, mark := rowStyle(styles, i == s.index, true)
			lines = append(lines, fitStyled(mark+rs.Brand.Render("[Local]")+" "+rs.RepoRow.Render(terminalText(root)), w, rs.RowSpace))
		}
		for j, hc := range s.next.Hosts {
			idx := len(s.next.Roots) + j
			rs, mark := rowStyle(styles, idx == s.index, true)
			tag := "Peer"
			detail := hc.Address
			if strings.EqualFold(hc.Kind, config.HostKindSSH) {
				tag = "SSH"
				detail = hc.SSHTarget
			}
			rest := defaultText(hc.Name, hc.ID)
			if detail != "" && detail != hc.Name {
				rest += " (" + detail + ")"
			}
			lines = append(lines, fitStyled(mark+rs.HostRemoteAccent.Render("["+tag+"]")+" "+rs.RepoRow.Render(terminalText(rest)), w, rs.RowSpace))
		}
		hint := "[Enter] Save & Scan · [d] Remove · [Esc] Close"
		if len(s.next.Roots) == 0 && len(s.next.Hosts) > 0 {
			hint = "[Enter] Save & Connect · [d] Remove · [Esc] Close"
		}
		return "◆ Welcome to Grove", "", lines, 7 + s.index, hint
	}
	wide := w+6 >= 62
	fieldW := w
	if wide {
		fieldW -= 19
	}
	capacity := m.settingsCapacity()
	if !wide {
		capacity = max(0, capacity-2)
	}
	if d.err != nil {
		capacity = max(0, capacity-1)
	}
	lines, selected, _ := m.settingsFieldRows(s, max(1, fieldW), capacity)
	if wide {
		nav, _ := settingsNavRows(s.tab, capacity, styles)
		h := min(capacity, max(len(nav), len(lines)))
		nav, lines = fillLines(nav, 18, h), fillLines(lines, fieldW, h)
		for i := range lines {
			lines[i] = onSurface(nav[i], tuiBgSidebar) + styles.PaneDivider.Render("│") + lines[i]
		}
	} else {
		lines = append([]string{m.settingsTabBar(s.tab), ""}, lines...)
		selected += 2
	}
	hint := "Ctrl+S Save & Rescan · Esc close"
	if !reflect.DeepEqual(*m.cfg, s.next) {
		hint = "Ctrl+S Save & Rescan · r Revert · Esc close"
	}
	path := m.configPath
	if home, err := os.UserHomeDir(); err == nil && (strings.HasPrefix(path, home+"/") || strings.HasPrefix(path, home+string(filepath.Separator))) {
		path = "~" + strings.TrimPrefix(path, home)
	}
	if path != "" {
		withPath := terminalText(path) + " · " + hint
		if lipgloss.Width(withPath) <= w {
			hint = withPath
		}
	}
	return "Settings", settingsTabs[s.tab], lines, selected, hint
}

func (m *app) settingsTabBar(tab int) string {
	tabs := make([]string, len(compactSettingsTabs))
	for i, name := range compactSettingsTabs {
		tabs[i] = " " + name + " "
		if i == tab {
			tabs[i] = m.styles.Brand.Background(tuiAccentSubtle).Render(tabs[i])
		}
	}
	return strings.Join(tabs, " ")
}

func settingsLabelWidth(tab, w int) int {
	if tab == settingsAppearance {
		return 11
	}
	return min(25, max(12, w/2))
}

func settingsNavRows(selected, capacity int, s Styles) ([]string, []int) {
	const w = 18
	if capacity > 0 && capacity < len(settingsTabs)+len(settingsNavGroups) {
		rows := choiceRows(settingsTabs[:], selected, w, s, func(rs Styles, label string) string {
			return rs.RepoRow.Render(label)
		})
		tabs := make([]int, len(settingsTabs))
		for i := range tabs {
			tabs[i] = i
		}
		return rows, tabs
	}
	gaps := capacity <= 0 || capacity >= len(settingsTabs)+len(settingsNavGroups)*2-1
	rows := make([]string, 0, len(settingsTabs)+len(settingsNavGroups)*2)
	tabs := make([]int, 0, len(settingsTabs)+len(settingsNavGroups)*2)
	for gi, g := range settingsNavGroups {
		if gi > 0 && gaps {
			rows = append(rows, fit("", w))
			tabs = append(tabs, -1)
		}
		rows = append(rows, fitStyled("  "+s.Muted.Render(g.title), w, s.RowSpace))
		tabs = append(tabs, -1)
		for _, tab := range g.tabs {
			rs, mark := rowStyle(s, tab == selected, true)
			rows = append(rows, fitStyled(mark+rs.RepoRow.Render(settingsTabs[tab]), w, rs.RowSpace))
			tabs = append(tabs, tab)
		}
	}
	return rows, tabs
}

func settingsChoiceLabel(v string) string {
	switch v {
	case config.DiffAuto:
		return "Auto (by width)"
	case config.DiffSideBySide:
		return "Side by side"
	case config.DiffUnified:
		return "Unified"
	case "rebase":
		return "Rebase"
	case "ff_only":
		return "Fast-forward only"
	case "merge":
		return "Merge"
	case "date":
		return "By date"
	case "topo":
		return "Topological"
	case config.UpdatePolicyNotify:
		return "Notify only"
	case config.UpdatePolicyAuto:
		return "Auto (GUI) / Notify (TUI)"
	case config.UpdatePolicyManual:
		return "Manual (off)"
	default:
		return terminalText(v)
	}
}

func (m *app) settingsFieldRows(s *settingsState, w, h int) ([]string, int, []int) {
	if s.tab == settingsShortcuts {
		lines := helpRows(w)
		start := min(s.index, max(0, len(lines)-h))
		visible := lines[start:min(len(lines), start+h)]
		lineFields := make([]int, len(visible))
		for i := range lineFields {
			lineFields[i] = -1
		}
		return visible, 0, lineFields
	}
	fields, styles := m.settingsFields(s), m.styles
	lines := make([]string, 0, len(fields)+12)
	lineFields := make([]int, 0, len(fields)+12)
	appendLine := func(line string, fieldIdx int) {
		lines = append(lines, line)
		lineFields = append(lineFields, fieldIdx)
	}
	if s.tab == settingsGitAuth {
		appendLine(styles.Muted.Render(clip("Local computer Git toolchain & auth", w)), -1)
	}
	selectedLine := 0
	for i, field := range fields {
		if field.section != "" {
			if len(lines) > 0 {
				appendLine("", -1)
			}
			appendLine(styles.GroupHeader.Render(clip(field.section, w)), -1)
		}
		if i == s.index {
			selectedLine = len(lines)
		}
		rs, mark := rowStyle(styles, i == s.index, !s.rail || settingsWidth(m.width) < 62)
		label, display := field.label, terminalText(field.value)
		if s.tab == settingsAppearance && field.label == "Theme" {
			parts := make([]string, len(appearanceModes))
			for j, mode := range appearanceModes {
				name := strings.ToUpper(mode[:1]) + mode[1:]
				parts[j] = checkLabel(rs, mode == field.value, name)
			}
			display = strings.Join(parts, "  ")
		} else if field.value == "true" || field.value == "false" {
			label, display = checkLabel(rs, field.value == "true", label), ""
		} else if len(field.choices) > 0 {
			display = settingsChoiceLabel(field.value)
		}
		prefix := mark + rs.RepoName.Render(label)
		column := settingsLabelWidth(s.tab, w)
		if s.tab == settingsAppearance && field.label != "Theme" {
			column = min(22, max(12, w/2))
		}
		if display != "" {
			prefix = fitStyled(prefix, column, rs.RowSpace) + rs.RowSpace.Render(" ") + display
		}
		appendLine(fitStyled(prefix, w, rs.RowSpace), i)
	}
	switch s.tab {
	case settingsAppearance:
		for _, noteLine := range wrapText("TUI checks notify only; desktop GUI honors auto-download.", w) {
			appendLine(styles.Muted.Render(noteLine), -1)
		}
		preview := styles.DiffGutter.Render(" 42 │ ") + styles.DiffAddSign.Render("+ ") +
			lipgloss.NewStyle().Foreground(tuiSynKeyword).Render("func ") +
			lipgloss.NewStyle().Foreground(tuiSynFunction).Render("LoadConfig(") +
			lipgloss.NewStyle().Foreground(tuiSynString).Background(tuiAddedWordBg).Render("\"config.toml\"") + ")"
		preview = onSurface(fit(preview, w), tuiAddedBg)
		appendLine("", -1)
		appendLine(styles.GroupHeader.Render("LIVE PREVIEW"), -1)
		appendLine(onSurface(fit(styles.RepoName.Render(" grove / main")+"   "+styles.Muted.Render("3 changed files")+"   "+styles.RenderAheadBehind(2, 0), w), tuiBgCanvas), -1)
		appendLine(preview, -1)
	case settingsHosts:
		appendLine("", -1)
		appendLine(styles.Muted.Render(clip("[a] Add path   [.] Current dir   [d] Remove", w)), -1)
		for _, line := range m.remoteSettingsSummaryLines(s, w) {
			appendLine(line, -1)
		}
	case settingsHealth:
		appendLine("", -1)
		appendLine(styles.GroupHeader.Render("PROTECTED REFS"), -1)
		protected := config.Default().Health.ProtectedRefPrefixes
		for _, prefix := range s.next.Health.ProtectedRefPrefixes {
			if !slices.Contains(protected, prefix) {
				protected = append(protected, prefix)
			}
		}
		for _, line := range wrapText(terminalText(strings.Join(protected, ", ")), w) {
			appendLine(styles.Muted.Render(line), -1)
		}
	case settingsGitAuth:
		for _, line := range m.gitAuthSummaryLines(w) {
			appendLine(line, -1)
		}
	}
	start := visibleStart(selectedLine, len(lines), h)
	if s.index == 0 && selectedLine < h {
		start = 0
	}
	end := min(len(lines), start+h)
	return lines[start:end], selectedLine - start, lineFields[start:end]
}
