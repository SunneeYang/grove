import { useCallback, useEffect, useRef, useState } from 'react';
import {
  ActivityIcon,
  CheckIcon,
  CloseIcon,
  GroveLogo,
  KeyIcon,
  RemoteGlobeIcon,
  SettingsGearIcon,
  SlidersIcon,
  WarnTriangleIcon,
} from '../icons/GroveIcons';
import type { SettingsTab, SettingsViewMode } from '../types';
import { onHostMessage, openVSCodeAction, runVSCodeAction } from '../vscodeApi';
import { AuthSettingsView } from './AuthSettingsView';
import {
  HealthScanSettingsView,
  WorkflowDiffSettingsView,
  useSettingsConfigDrafts,
} from './ConfigSettingsViews';
import { RemoteSettingsView, type RemoteReadinessSummary } from './RemoteSettingsView';

export type ControlSettingsTab = SettingsTab | 'remote' | 'auth';

function normalizeSettingsTab(tab: ControlSettingsTab | undefined): SettingsTab {
  switch (tab) {
    case 'git':
    case 'auth':
      return 'git';
    case 'workflow':
      return 'workflow';
    case 'health':
      return 'health';
    case 'hosts':
    case 'remote':
    default:
      return 'hosts';
  }
}

export interface ControlSettingsPanelProps {
  initialTab: ControlSettingsTab;
  initialMode?: SettingsViewMode;
  initialAction?: 'addRemote';
  initialRoots?: string[];
  workspaceFolders?: string[];
  onClose?: () => void;
}

const TAB_META: Array<{
  id: SettingsTab;
  label: string;
  shortLabel: string;
  subtitle: string;
  renderIcon: () => React.ReactNode;
}> = [
  {
    id: 'hosts',
    label: 'Hosts & Roots',
    shortLabel: 'Hosts',
    subtitle: 'Workspace folders, paired remote computers, and Peer mTLS sharing.',
    renderIcon: () => <RemoteGlobeIcon size={12} />,
  },
  {
    id: 'git',
    label: 'Git & Auth',
    shortLabel: 'Git',
    subtitle: 'Git executable, global commit identity, OS keychain credentials, and SSH keys.',
    renderIcon: () => <KeyIcon size={12} />,
  },
  {
    id: 'workflow',
    label: 'Workflow & Diff',
    shortLabel: 'Flow',
    subtitle: 'Pull strategy, commit graph order, sidebar groups, and diff viewer defaults.',
    renderIcon: () => <SlidersIcon size={12} />,
  },
  {
    id: 'health',
    label: 'Health & Scan',
    shortLabel: 'Health',
    subtitle: 'Discovery depth, concurrency limits, repository health thresholds, and guardrails.',
    renderIcon: () => <ActivityIcon size={12} />,
  },
];

export function ControlSettingsPanel({
  initialTab,
  initialMode = 'settings',
  initialAction,
  initialRoots,
  workspaceFolders: initialWorkspaceFolders = [],
  onClose,
}: ControlSettingsPanelProps) {
  const [activeTab, setActiveTab] = useState<SettingsTab>(() => normalizeSettingsTab(initialTab));
  const [mode, setMode] = useState<SettingsViewMode>(initialMode);
  const [addRemoteSignal, setAddRemoteSignal] = useState(initialAction === 'addRemote' ? 1 : 0);
  const [workspaceFolders, setWorkspaceFolders] = useState<string[]>(initialWorkspaceFolders);
  const [authoritativeRoots, setAuthoritativeRoots] = useState<string[] | undefined>(initialRoots);
  const [readiness, setReadiness] = useState<RemoteReadinessSummary>({
    localCount: Array.isArray(initialRoots) ? initialRoots.length : 0,
    remoteCount: 0,
    onlineRemoteCount: 0,
  });
  const [finishingSetup, setFinishingSetup] = useState(false);
  const [setupError, setSetupError] = useState<string | null>(null);
  const [statusNotice, setStatusNotice] = useState<string | null>(null);
  const statusTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);
  const tabButtonRefs = useRef<Array<HTMLButtonElement | null>>([]);

  const flashStatus = useCallback((label = 'Auto-saved') => {
    setStatusNotice(label);
    if (statusTimerRef.current !== null) {
      clearTimeout(statusTimerRef.current);
    }
    statusTimerRef.current = setTimeout(() => {
      statusTimerRef.current = null;
      setStatusNotice(null);
    }, 2600);
  }, []);

  useEffect(() => {
    return () => {
      if (statusTimerRef.current !== null) {
        clearTimeout(statusTimerRef.current);
      }
    };
  }, []);

  const configDrafts = useSettingsConfigDrafts(mode === 'settings', flashStatus);

  useEffect(() => {
    setActiveTab(normalizeSettingsTab(initialTab));
  }, [initialTab]);

  useEffect(() => {
    setMode(initialMode);
  }, [initialMode]);

  useEffect(() => {
    if (initialAction === 'addRemote') {
      setAddRemoteSignal((n) => n + 1);
    }
  }, [initialAction]);

  useEffect(() => {
    setWorkspaceFolders(initialWorkspaceFolders);
  }, [initialWorkspaceFolders]);

  useEffect(() => {
    if (Array.isArray(initialRoots)) {
      setAuthoritativeRoots(initialRoots);
    }
  }, [initialRoots]);

  useEffect(() => {
    return onHostMessage((msg) => {
      if (msg.type === 'settingsNavigate') {
        if (msg.tab) setActiveTab(normalizeSettingsTab(msg.tab));
        if (msg.mode) setMode(msg.mode);
        if (msg.action === 'addRemote') setAddRemoteSignal((n) => n + 1);
        if (Array.isArray(msg.workspaceFolders)) setWorkspaceFolders(msg.workspaceFolders);
        if (Array.isArray(msg.roots)) setAuthoritativeRoots(msg.roots);
      } else if (msg.type === 'onboardingStateChanged') {
        if (Array.isArray(msg.workspaceFolders)) setWorkspaceFolders(msg.workspaceFolders);
        if (Array.isArray(msg.roots)) setAuthoritativeRoots(msg.roots);
      }
    });
  }, []);

  const consumeAddRemoteSignal = useCallback(() => {
    setAddRemoteSignal(0);
  }, []);

  const setupReady = readiness.localCount > 0 || readiness.remoteCount > 0;

  async function handleFinishSetup() {
    if (!setupReady || finishingSetup) return;
    if (onClose) {
      onClose();
      return;
    }
    setFinishingSetup(true);
    setSetupError(null);
    const res = await runVSCodeAction('finishSetup');
    setFinishingSetup(false);
    if (!res.ok) {
      setSetupError(res.error || 'Workspace scan failed. Adjust your folders or retry.');
    }
  }

  function handleTabKeyDown(e: React.KeyboardEvent<HTMLButtonElement>, index: number) {
    let nextIdx: number | null = null;
    if (e.key === 'ArrowRight') {
      nextIdx = (index + 1) % TAB_META.length;
    } else if (e.key === 'ArrowLeft') {
      nextIdx = (index - 1 + TAB_META.length) % TAB_META.length;
    } else if (e.key === 'Home') {
      nextIdx = 0;
    } else if (e.key === 'End') {
      nextIdx = TAB_META.length - 1;
    }
    if (nextIdx !== null) {
      e.preventDefault();
      setActiveTab(TAB_META[nextIdx].id);
      tabButtonRefs.current[nextIdx]?.focus();
    }
  }

  if (mode === 'setup') {
    const summaryParts: string[] = [];
    if (readiness.localCount > 0) {
      summaryParts.push(
        `${readiness.localCount} local ${readiness.localCount === 1 ? 'folder' : 'folders'}`,
      );
    }
    if (readiness.remoteCount > 0) {
      const offlineNote =
        readiness.onlineRemoteCount === 0
          ? ' (configured)'
          : readiness.onlineRemoteCount < readiness.remoteCount
            ? ` (${readiness.onlineRemoteCount} online)`
            : ' (online)';
      summaryParts.push(
        `${readiness.remoteCount} remote${offlineNote}`,
      );
    }

    return (
      <div className="g-settings-shell" data-settings-mode="setup">
        <div className="g-settings-scroll">
          <div className="g-settings-container g-settings-container--setup">
            <div className="g-settings-header" style={{ alignItems: 'flex-start' }}>
              <div className="g-settings-title g-setup-title">
                <div className="g-logo-tile" aria-hidden="true">
                  <GroveLogo size={18} />
                </div>
                <div style={{ minWidth: 0 }}>
                  <h1>Welcome to Grove</h1>
                  <p className="g-row-desc" style={{ margin: '2px 0 0' }}>
                    Add local folders, connect a remote computer, or do both.
                  </p>
                </div>
              </div>
              <div style={{ display: 'flex', alignItems: 'center', gap: 6, flexShrink: 0 }}>
                <button
                  type="button"
                  className="g-btn-ghost"
                  onClick={() => {
                    setMode('settings');
                    openVSCodeAction('openSettings', 'hosts');
                  }}
                >
                  All Settings
                </button>
                {onClose ? (
                  <button
                    type="button"
                    className="g-icon-btn"
                    aria-label="Close Setup"
                    onClick={onClose}
                  >
                    <CloseIcon size={11} />
                  </button>
                ) : null}
              </div>
            </div>

            <RemoteSettingsView
              embedded
              setupMode
              hidePeerSharing
              initialRoots={authoritativeRoots}
              workspaceFolders={workspaceFolders}
              addRemoteSignal={addRemoteSignal}
              onAddRemoteConsumed={consumeAddRemoteSignal}
              onReadinessSummaryChange={setReadiness}
            />

            {setupError ? (
              <div className="g-callout-warn" role="alert" style={{ justifyContent: 'space-between', alignItems: 'center' }}>
                <span style={{ display: 'inline-flex', alignItems: 'center', gap: 6 }}>
                  <WarnTriangleIcon size={12} />
                  <span>{setupError}</span>
                </span>
                <button
                  type="button"
                  className="g-btn-secondary"
                  disabled={finishingSetup}
                  onClick={() => void handleFinishSetup()}
                >
                  Retry
                </button>
              </div>
            ) : null}
          </div>
        </div>

        <div className="g-settings-sticky-footer g-settings-sticky-footer--setup">
          <div className="g-settings-sticky-footer-inner">
            <span
              role="status"
              style={{
                display: 'inline-flex',
                alignItems: 'center',
                gap: 6,
                fontSize: 11.5,
                color: 'var(--g-fg-2)',
                minWidth: 0,
              }}
            >
              {setupReady ? (
                <>
                  <span style={{ color: 'var(--g-add)', display: 'inline-flex' }}>
                    <CheckIcon size={12} />
                  </span>
                  <span className="g-nums" style={{ color: 'var(--g-fg-1)', fontWeight: 500 }}>
                    {summaryParts.join(' · ')}
                  </span>
                  <span aria-hidden="true">·</span>
                  <code className="g-mono">~/.config/grove/config.toml</code>
                </>
              ) : (
                <span>
                  Add a local folder or remote computer · <code className="g-mono">config.toml</code>
                </span>
              )}
            </span>
            <button
              type="button"
              className="g-btn-primary"
              disabled={!setupReady || finishingSetup}
              onClick={() => void handleFinishSetup()}
            >
              {finishingSetup ? 'Scanning…' : 'Open Workspaces'}
            </button>
          </div>
        </div>
      </div>
    );
  }

  const activeMeta = TAB_META.find((t) => t.id === activeTab) ?? TAB_META[0];

  return (
    <div className="g-settings-shell" data-settings-mode="settings">
      {/* Fixed top shell header + 4-tab bar */}
      <div className="g-settings-shell-head">
        <div className="g-settings-shell-head-inner">
          <div className="g-settings-header">
            <div className="g-settings-title">
              <div className="g-logo-tile g-logo-tile--sm" aria-hidden="true">
                <SettingsGearIcon size={13} />
              </div>
              <h1>Grove Settings</h1>
            </div>
            <div style={{ display: 'flex', alignItems: 'center', gap: 8, flexShrink: 0 }}>
              {statusNotice ? (
                <span
                  role="status"
                  style={{
                    display: 'inline-flex',
                    alignItems: 'center',
                    gap: 4,
                    fontSize: 11.5,
                    color: 'var(--g-add)',
                    fontWeight: 500,
                  }}
                >
                  <CheckIcon size={11} />
                  <span>{statusNotice}</span>
                </span>
              ) : null}
              {onClose ? (
                <button
                  type="button"
                  className="g-icon-btn"
                  aria-label="Close Settings"
                  onClick={onClose}
                >
                  <CloseIcon size={11} />
                </button>
              ) : null}
            </div>
          </div>

          <div className="g-settings-tabs" role="tablist" aria-label="Grove Settings">
            {TAB_META.map((tab, idx) => {
              const selected = activeTab === tab.id;
              const isDirty =
                (tab.id === 'workflow' && configDrafts.workflowDirty) ||
                (tab.id === 'health' && configDrafts.healthDirty);
              const isRescanDirty = tab.id === 'health' && configDrafts.needsRescan;
              return (
                <button
                  key={tab.id}
                  ref={(el) => {
                    tabButtonRefs.current[idx] = el;
                  }}
                  id={`settings-tab-${tab.id}`}
                  type="button"
                  role="tab"
                  aria-label={tab.label}
                  aria-selected={selected}
                  aria-controls={`settings-panel-${tab.id}`}
                  tabIndex={selected ? 0 : -1}
                  className={selected ? 'is-active' : ''}
                  onClick={() => setActiveTab(tab.id)}
                  onKeyDown={(e) => handleTabKeyDown(e, idx)}
                >
                  <span className="g-tab-icon" aria-hidden="true" style={{ display: 'inline-flex' }}>
                    {tab.renderIcon()}
                  </span>
                  <span className="g-tab-full">{tab.label}</span>
                  <span className="g-tab-short" aria-hidden="true">
                    {tab.shortLabel}
                  </span>
                  {isDirty ? (
                    <span
                      className={`g-tab-dirty-dot${isRescanDirty ? ' g-tab-dirty-dot--rescan' : ''}`}
                      title={isRescanDirty ? 'Unsaved changes (triggers rescan)' : 'Unsaved changes'}
                    />
                  ) : null}
                </button>
              );
            })}
          </div>
        </div>
      </div>

      {/* Tab subtitle subbar */}
      <div className="g-settings-subbar">
        <div className="g-settings-subbar-inner">
          <span>{activeMeta.subtitle}</span>
          <code className="g-mono" style={{ fontSize: 10.5 }}>
            ~/.config/grove/config.toml
          </code>
        </div>
      </div>

      {/* Scrollable panel body */}
      <div className="g-settings-scroll">
        <div className="g-settings-container">
          <div
            id={`settings-panel-${activeMeta.id}`}
            role="tabpanel"
            aria-labelledby={`settings-tab-${activeMeta.id}`}
          >
            {activeTab === 'hosts' ? (
              <RemoteSettingsView
                embedded
                initialRoots={authoritativeRoots}
                workspaceFolders={workspaceFolders}
                addRemoteSignal={addRemoteSignal}
                onAddRemoteConsumed={consumeAddRemoteSignal}
                onAutoSaved={flashStatus}
              />
            ) : activeTab === 'git' ? (
              <AuthSettingsView embedded onAutoSaved={flashStatus} />
            ) : activeTab === 'workflow' ? (
              <WorkflowDiffSettingsView controller={configDrafts} />
            ) : (
              <HealthScanSettingsView controller={configDrafts} />
            )}
          </div>

          <footer className="g-settings-footer">
            <span style={{ display: 'inline-flex', alignItems: 'center', gap: 6, flexWrap: 'wrap' }}>
              <span style={{ display: 'inline-flex', alignItems: 'center', gap: 6, color: 'var(--g-fg-1)', fontWeight: 500 }}>
                <GroveLogo size={13} />
                <span>Grove for VS Code</span>
              </span>
              <span aria-hidden="true">·</span>
              <button
                type="button"
                className="g-btn-ghost"
                style={{ fontSize: 11, padding: '1px 5px', height: 22, minHeight: 22 }}
                onClick={() => openVSCodeAction('extensionSettings')}
              >
                VS Code Settings
              </button>
              <button
                type="button"
                className="g-btn-ghost"
                style={{ fontSize: 11, padding: '1px 5px', height: 22, minHeight: 22 }}
                onClick={() => openVSCodeAction('keybindings')}
              >
                Shortcuts
              </button>
              <button
                type="button"
                className="g-btn-ghost g-mono"
                style={{ fontSize: 11, padding: '1px 5px', height: 22, minHeight: 22 }}
                onClick={() => openVSCodeAction('openConfig')}
              >
                config.toml
              </button>
            </span>
            <span style={{ display: 'inline-flex', alignItems: 'center', gap: 8, flexWrap: 'wrap' }}>
              <a
                href="https://marketplace.visualstudio.com/items?itemName=sunneeyang.grove-git&ssr=false#review-details"
                target="_blank"
                rel="noreferrer"
                style={{ color: 'var(--g-fg-2)', textDecoration: 'none' }}
              >
                Rate on Marketplace
              </a>
              <span aria-hidden="true">·</span>
              <a
                href="https://github.com/SunneeYang/grove"
                target="_blank"
                rel="noreferrer"
                className="g-star-link"
              >
                <span aria-hidden="true" style={{ color: 'var(--g-mod)' }}>
                  ★
                </span>
                <span>Star on GitHub</span>
              </a>
            </span>
          </footer>
        </div>
      </div>

      {/* Floating Sticky Dirty Bar for Workflow & Health drafts */}
      {configDrafts.anyDirty ? (
        <div
          className={`g-settings-sticky-footer g-settings-dirty-bar${
            configDrafts.needsRescan ? ' g-settings-dirty-bar--rescan' : ''
          }`}
          role="region"
          aria-label="Unsaved settings changes"
        >
          <div className="g-settings-sticky-footer-inner">
            <div style={{ display: 'flex', alignItems: 'center', gap: 8, minWidth: 0, flexWrap: 'wrap' }}>
              <span
                className={`g-tab-dirty-dot${configDrafts.needsRescan ? ' g-tab-dirty-dot--rescan' : ''}`}
                aria-hidden="true"
              />
              <span
                style={{
                  fontSize: 12,
                  fontWeight: 500,
                  color: configDrafts.needsRescan ? 'var(--g-mod)' : 'var(--g-fg-1)',
                }}
              >
                {configDrafts.needsRescan
                  ? 'Unsaved changes · triggers rescan'
                  : 'Unsaved changes'}
              </span>
              {configDrafts.validationError ? (
                <span role="alert" style={{ fontSize: 11.5, color: 'var(--g-danger)' }}>
                  {configDrafts.validationError}
                </span>
              ) : null}
            </div>
            <div style={{ display: 'flex', alignItems: 'center', gap: 8 }}>
              <button
                type="button"
                className="g-btn-secondary"
                disabled={configDrafts.saving}
                onClick={configDrafts.discardAll}
              >
                Discard
              </button>
              <button
                type="button"
                className="g-btn-primary"
                disabled={configDrafts.saving}
                onClick={() => void configDrafts.saveAll()}
              >
                {configDrafts.saving
                  ? 'Saving…'
                  : configDrafts.needsRescan
                    ? 'Save & Rescan'
                    : 'Save Changes'}
              </button>
            </div>
          </div>
        </div>
      ) : null}
    </div>
  );
}
