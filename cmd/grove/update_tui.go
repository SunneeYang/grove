package main

import (
	"context"
	"runtime"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"grove/internal/buildinfo"
	"grove/internal/config"
	"grove/internal/core/workspace"
	"grove/internal/updater"
)

type updateChecker interface {
	Check(ctx context.Context, opts updater.CheckOptions) (*updater.AvailableUpdate, error)
}

type defaultUpdateChecker struct {
	client *updater.Client
}

func (c defaultUpdateChecker) Check(ctx context.Context, opts updater.CheckOptions) (*updater.AvailableUpdate, error) {
	if err := buildinfo.ValidateUpdateKey(); err != nil {
		return nil, err
	}
	client := c.client
	if client == nil {
		client = updater.NewClient()
	}
	return client.Check(ctx, opts)
}

// newDefaultUpdateChecker allows tests to verify CLI subcommands never initiate update checks.
var newDefaultUpdateChecker = func() updateChecker {
	return defaultUpdateChecker{client: updater.NewClient()}
}

const dialogUpdateDetails = "update-details"

type updateCheckMsg struct {
	seq    uint64
	manual bool
	update *updater.AvailableUpdate
	err    error
}

type updateURLOpenedMsg struct{}

func defaultUpdateCheckOptions() updater.CheckOptions {
	target := runtime.GOOS + "-" + runtime.GOARCH
	return updater.CheckOptions{
		FeedURL:               buildinfo.ManifestURL(target),
		Target:                target,
		CurrentVersion:        buildinfo.NormalizedVersion(),
		PublicKey:             buildinfo.UpdatePublicKey,
		AllowUnsignedDevCheck: !buildinfo.HasConfiguredUpdateKey(),
		AppID:                 buildinfo.AppIdentifier,
		ReleasePageURL:        buildinfo.EffectiveReleasePageURL(),
	}
}

func formatUpdateVersion(v string) string {
	v = strings.TrimSpace(v)
	if strings.HasPrefix(v, "v") || strings.HasPrefix(v, "V") {
		v = v[1:]
	}
	if v == "" {
		return ""
	}
	return "v" + terminalText(v)
}

func (m *app) effectiveUpdateChecker() updateChecker {
	m.updateMu.Lock()
	defer m.updateMu.Unlock()
	if m.updateChecker == nil {
		m.updateChecker = newDefaultUpdateChecker()
	}
	return m.updateChecker
}

func (m *app) setUpdatePolicy(policy string) {
	policy = strings.ToLower(strings.TrimSpace(policy))
	if policy == "" {
		policy = config.UpdatePolicyNotify
	}
	m.updateMu.Lock()
	m.updatePolicy = policy
	m.updateMu.Unlock()
}

func (m *app) updatePolicyValue() string {
	m.updateMu.Lock()
	p := m.updatePolicy
	m.updateMu.Unlock()
	if p == "" {
		return config.UpdatePolicyNotify
	}
	return p
}

func (m *app) startUpdateScheduler() {
	m.updateMu.Lock()
	m.updateSchedulerArmed = true
	m.updateMu.Unlock()
	m.syncUpdateScheduler()
}

func (m *app) hasUpdateDialog() bool {
	for d := m.dialog; d != nil; d = d.parent {
		if d.kind == dialogUpdateDetails {
			return true
		}
	}
	return false
}

func (m *app) syncUpdateDialogState() {
	open := m.hasUpdateDialog()
	m.updateMu.Lock()
	m.updateDialogOpen = open
	m.updateMu.Unlock()
}

func (m *app) beginBackgroundUpdateCheck() (uint64, bool) {
	m.updateMu.Lock()
	defer m.updateMu.Unlock()
	if m.updateManualActive || m.updateDialogOpen {
		return 0, false
	}
	m.updateReqSeq++
	return m.updateReqSeq, true
}

func (m *app) syncUpdateScheduler() {
	m.syncUpdateDialogState()
	policy := config.UpdatePolicyNotify
	if m.cfg != nil && m.cfg.Update.Policy != "" {
		policy = m.cfg.Update.Policy
	}
	m.setUpdatePolicy(policy)

	m.updateMu.Lock()
	if !m.updateSchedulerArmed {
		m.updateMu.Unlock()
		return
	}
	if m.updatePolicy == config.UpdatePolicyManual {
		sched := m.updateSched
		m.updateSched = nil
		m.updateMu.Unlock()
		if sched != nil {
			sched.Stop()
		}
		return
	}
	if m.updateSched != nil {
		m.updateMu.Unlock()
		return
	}
	if m.updateChecker == nil {
		m.updateChecker = newDefaultUpdateChecker()
	}
	checker := m.updateChecker
	sched := &updater.Scheduler{
		StartupDelay:  m.updateStartupDelay,
		CheckInterval: m.updateCheckInterval,
		Policy:        m.updatePolicyValue,
		Check: func(ctx context.Context) {
			seq, ok := m.beginBackgroundUpdateCheck()
			if !ok {
				return
			}
			// TUI is strictly notify-only even when shared config.toml has policy = "auto".
			up, err := checker.Check(ctx, defaultUpdateCheckOptions())
			m.postMsg(updateCheckMsg{seq: seq, manual: false, update: up, err: err})
		},
	}
	m.updateSched = sched
	ctx := m.ctx
	m.updateMu.Unlock()

	if ctx == nil {
		ctx = context.Background()
	}
	sched.Start(ctx)
}

func (m *app) stopUpdateScheduler() {
	m.updateMu.Lock()
	m.updateSchedulerArmed = false
	sched := m.updateSched
	m.updateSched = nil
	m.updateMu.Unlock()
	if sched != nil {
		sched.Stop()
	}
}

func (m *app) checkForUpdatesManual() tea.Cmd {
	m.updateMu.Lock()
	if m.updateManualActive {
		m.updateMu.Unlock()
		return nil
	}
	m.updateManualActive = true
	m.updateReqSeq++
	seq := m.updateReqSeq
	m.updateMu.Unlock()
	checker := m.effectiveUpdateChecker()
	ctx := m.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	m.setNotice("Checking for updates…", nil)
	return func() tea.Msg {
		up, err := checker.Check(ctx, defaultUpdateCheckOptions())
		return updateCheckMsg{seq: seq, manual: true, update: up, err: err}
	}
}

func (m *app) applyUpdateCheck(msg updateCheckMsg) {
	m.updateMu.Lock()
	stale := msg.seq != m.updateReqSeq
	if !stale && msg.manual {
		m.updateManualActive = false
	}
	m.updateMu.Unlock()
	if stale {
		return
	}
	// Never let a background check clear or disrupt an open update details dialog.
	if !msg.manual && m.hasUpdateDialog() {
		return
	}
	if msg.err != nil {
		if msg.manual {
			m.setNotice("Update check failed: "+msg.err.Error(), msg.err)
		}
		return
	}
	if msg.update == nil {
		m.availableUpdate = nil
		m.updateManualPending = false
		if msg.manual {
			m.setNotice("Grove "+formatUpdateVersion(buildinfo.NormalizedVersion())+" is up to date", nil)
		}
		return
	}
	skipped := ""
	if m.cfg != nil {
		skipped = m.cfg.Update.SkippedVersion
	}
	if !updater.ShouldNotify(msg.update.Version, skipped, m.updateDismissed, msg.manual) {
		return
	}
	m.availableUpdate = msg.update.Clone()
	if msg.manual {
		if !m.openUpdateDialog() {
			m.updateManualPending = true
			if ver := formatUpdateVersion(m.availableUpdate.Version); ver != "" {
				m.setNotice("Update "+ver+" available — open Command Palette when ready", nil)
			} else {
				m.setNotice("Update available — open Command Palette when ready", nil)
			}
		}
	} else {
		m.updateManualPending = false
	}
}

func (m *app) notifiableUpdate() *updater.AvailableUpdate {
	if m.availableUpdate == nil {
		return nil
	}
	skipped := ""
	if m.cfg != nil {
		skipped = m.cfg.Update.SkippedVersion
	}
	if !updater.ShouldNotify(m.availableUpdate.Version, skipped, m.updateDismissed, false) {
		return nil
	}
	return m.availableUpdate
}

func (m *app) topBarUpdateBadge() string {
	up := m.notifiableUpdate()
	if up == nil {
		return ""
	}
	ver := formatUpdateVersion(up.Version)
	if ver == "" {
		return ""
	}
	return m.styles.FilterBadge.Background(tuiAccentSubtle).Render(" ↑ " + ver + " ")
}

func (m *app) openUpdateDialog() bool {
	if m.availableUpdate == nil {
		return false
	}
	if m.dialog != nil && m.dialog.kind != dialogUpdateDetails {
		return false
	}
	m.updateManualPending = false
	m.dialog = &dialog{kind: dialogUpdateDetails}
	m.syncUpdateDialogState()
	return true
}

func (m *app) updateReleaseURL() string {
	if m.availableUpdate != nil {
		if u := strings.TrimSpace(m.availableUpdate.ReleasePageURL); u != "" {
			return u
		}
	}
	return strings.TrimSpace(buildinfo.EffectiveReleasePageURL())
}

func (m *app) openUpdateURL() tea.Cmd {
	rawURL := m.updateReleaseURL()
	if rawURL == "" {
		m.setNotice("Release URL is unavailable.", nil)
		return nil
	}
	openFn := m.openURLFn
	if openFn == nil {
		openFn = workspace.OpenURL
	}
	ctx := m.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	return func() tea.Msg {
		if err := openFn(ctx, rawURL); err != nil {
			return externalErrorMsg{err}
		}
		return updateURLOpenedMsg{}
	}
}

func (m *app) updateDialogRows(w int) []string {
	s := m.styles
	up := m.availableUpdate
	if up == nil {
		return []string{s.Muted.Render("No update details available.")}
	}
	w = max(1, w)
	curVer := formatUpdateVersion(buildinfo.NormalizedVersion())
	availVer := formatUpdateVersion(up.Version)
	availLine := s.Brand.Render(availVer)
	if !up.Date.IsZero() {
		availLine += s.Muted.Render(" · " + up.Date.UTC().Format("2006-01-02"))
	}
	lines := []string{
		s.Muted.Render("Current   ") + s.RepoRow.Render(curVer),
		s.Muted.Render("Available ") + availLine,
	}
	if releaseURL := m.updateReleaseURL(); releaseURL != "" {
		lines = append(lines, wrapText("Release   "+terminalText(releaseURL), w)...)
	}
	for _, noteLine := range wrapText("TUI notifies only — download or upgrade from the release page.", w) {
		lines = append(lines, s.Muted.Render(noteLine))
	}
	lines = append(lines, "", s.GroupHeader.Render("Release Notes"))
	notes := strings.TrimSpace(up.Notes)
	if notes == "" {
		lines = append(lines, s.Muted.Render("No release notes included."))
	} else {
		for _, line := range strings.Split(notes, "\n") {
			lines = append(lines, wrapText(terminalText(strings.TrimSuffix(line, "\r")), w)...)
		}
	}
	return lines
}

func (m *app) updateDialogContent(d *dialog, w int) (string, string, []string, int, string) {
	ctxLabel := ""
	if m.availableUpdate != nil {
		ctxLabel = formatUpdateVersion(buildinfo.NormalizedVersion()) + " → " + formatUpdateVersion(m.availableUpdate.Version)
	}
	return "Update Available", ctxLabel, m.updateDialogRows(w), d.index,
		"o Open · y Copy URL · l Later · s Skip · j/k Scroll · Esc Close"
}

func (m *app) updateDialogKey(d *dialog, k string) tea.Cmd {
	if m.availableUpdate == nil {
		m.dialog = nil
		m.syncUpdateDialogState()
		return nil
	}
	switch k {
	case "o", "enter":
		return m.openUpdateURL()
	case "y":
		if releaseURL := m.updateReleaseURL(); releaseURL != "" {
			return m.copyText(releaseURL, "release URL")
		}
		m.setNotice("Release URL is unavailable.", nil)
		return nil
	case "l":
		m.updateDismissed = m.availableUpdate.Version
		m.updateManualPending = false
		m.dialog = nil
		m.syncUpdateDialogState()
		m.setNotice("Update reminder dismissed for this session", nil)
		return nil
	case "s":
		ver := m.availableUpdate.Version
		next := m.cfg.Clone()
		next.Update.SkippedVersion = ver
		d.err = nil
		cmd := m.saveConfig(next, "Skipped Grove "+formatUpdateVersion(ver))
		if d.err == nil {
			m.updateManualPending = false
			m.dialog = nil
			m.syncUpdateDialogState()
		}
		return cmd
	default:
		d.index, _ = listMove(k, d.index, len(m.updateDialogRows(max(1, min(74, m.width-4)-6))), 8)
		return nil
	}
}
