import { useCallback, useEffect, useState } from 'react';
import { ChevronDownIcon, ChevronRightIcon, WarnTriangleIcon } from '../icons/GroveIcons';
import { notify, rpc } from '../vscodeApi';

export interface RawConfig {
  MaxScanDepth?: number;
  SkipDirs?: string[];
  ScanConcurrency?: number;
  FetchConcurrency?: number;
  WorktreeTemplate?: string;
  UI?: {
    PullStrategy?: string;
    HistorySort?: string;
    DiffMode?: string;
    [key: string]: unknown;
  };
  Diff?: {
    MaxFileBytes?: number;
    MaxFileLines?: number;
  };
  Health?: {
    WarnGitMB?: number;
    WarnLFSmb?: number;
    FSMonitorMinFiles?: number;
    CleanableRefPrefixes?: string[];
    ProtectedRefPrefixes?: string[];
  };
  Groups?: {
    Order?: string[];
    [key: string]: unknown;
  };
  [key: string]: unknown;
}

export interface WorkflowDraft {
  pullStrategy: string;
  historySort: string;
  diffMode: string;
  worktreeTemplate: string;
  groupOrder: string;
  maxFileBytes: string;
  maxFileLines: string;
}

export interface HealthDraft {
  maxScanDepth: string;
  scanConcurrency: string;
  fetchConcurrency: string;
  skipDirs: string;
  warnGitMB: string;
  warnLFSmb: string;
  fsMonitorMinFiles: string;
  cleanableRefPrefixes: string;
}

export interface SettingsConfigDraftController {
  loaded: boolean;
  loadError: string | null;
  saving: boolean;
  validationError: string | null;
  workflowDraft: WorkflowDraft;
  healthDraft: HealthDraft;
  protectedRefPrefixes: string[];
  workflowDirty: boolean;
  healthDirty: boolean;
  anyDirty: boolean;
  needsRescan: boolean;
  setWorkflowField: <K extends keyof WorkflowDraft>(key: K, value: WorkflowDraft[K]) => void;
  setHealthField: <K extends keyof HealthDraft>(key: K, value: HealthDraft[K]) => void;
  reload: () => Promise<void>;
  discardAll: () => void;
  saveAll: () => Promise<boolean>;
}

const DEFAULT_PROTECTED_REFS = ['main', 'master', 'HEAD', 'origin/*'];

const DEFAULT_WORKFLOW_DRAFT: WorkflowDraft = {
  pullStrategy: 'rebase',
  historySort: 'date',
  diffMode: '',
  worktreeTemplate: '',
  groupOrder: '',
  maxFileBytes: '524288',
  maxFileLines: '5000',
};

const DEFAULT_HEALTH_DRAFT: HealthDraft = {
  maxScanDepth: '4',
  scanConcurrency: '12',
  fetchConcurrency: '8',
  skipDirs: '',
  warnGitMB: '2048',
  warnLFSmb: '1024',
  fsMonitorMinFiles: '10000',
  cleanableRefPrefixes: '',
};

function parseCsv(raw: string): string[] {
  const out: string[] = [];
  for (const part of raw.split(',')) {
    const trimmed = part.trim();
    if (trimmed && !out.includes(trimmed)) {
      out.push(trimmed);
    }
  }
  return out;
}

function formatCsv(list?: string[]): string {
  return Array.isArray(list) ? list.join(', ') : '';
}

function formatBytesHelper(raw: string): string {
  const n = Number.parseInt(raw.trim(), 10);
  if (!Number.isFinite(n) || n <= 0) return '';
  if (n >= 1024 * 1024) {
    return `= ${(n / (1024 * 1024)).toFixed(n % (1024 * 1024) === 0 ? 0 : 1)} MB`;
  }
  if (n >= 1024) {
    return `= ${Math.round(n / 1024)} KB`;
  }
  return `= ${n} B`;
}

function parseNonNegInt(raw: string, label: string): { value?: number; error?: string } {
  const n = Number.parseInt(raw.trim(), 10);
  if (!Number.isFinite(n) || n < 0 || String(n) !== raw.trim()) {
    return { error: `${label} must be a non-negative whole number` };
  }
  return { value: n };
}

function parsePosInt(raw: string, label: string): { value?: number; error?: string } {
  const n = Number.parseInt(raw.trim(), 10);
  if (!Number.isFinite(n) || n < 1 || String(n) !== raw.trim()) {
    return { error: `${label} must be a positive whole number` };
  }
  return { value: n };
}

function extractWorkflow(cfg: RawConfig): WorkflowDraft {
  return {
    pullStrategy: cfg.UI?.PullStrategy || 'rebase',
    historySort: cfg.UI?.HistorySort || 'date',
    diffMode: cfg.UI?.DiffMode === 'auto' ? '' : (cfg.UI?.DiffMode ?? ''),
    worktreeTemplate: cfg.WorktreeTemplate ?? '',
    groupOrder: formatCsv(cfg.Groups?.Order),
    maxFileBytes: String(cfg.Diff?.MaxFileBytes ?? 524288),
    maxFileLines: String(cfg.Diff?.MaxFileLines ?? 5000),
  };
}

function extractHealth(cfg: RawConfig): HealthDraft {
  return {
    maxScanDepth: String(cfg.MaxScanDepth ?? 4),
    scanConcurrency: String(cfg.ScanConcurrency ?? 12),
    fetchConcurrency: String(cfg.FetchConcurrency ?? 8),
    skipDirs: formatCsv(cfg.SkipDirs),
    warnGitMB: String(cfg.Health?.WarnGitMB ?? 2048),
    warnLFSmb: String(cfg.Health?.WarnLFSmb ?? 1024),
    fsMonitorMinFiles: String(cfg.Health?.FSMonitorMinFiles ?? 10000),
    cleanableRefPrefixes: formatCsv(cfg.Health?.CleanableRefPrefixes),
  };
}

export function useSettingsConfigDrafts(
  enabled = true,
  onSaved?: (label?: string) => void,
): SettingsConfigDraftController {
  const [loaded, setLoaded] = useState(false);
  const [loadError, setLoadError] = useState<string | null>(null);
  const [saving, setSaving] = useState(false);
  const [validationError, setValidationError] = useState<string | null>(null);

  const [workflowSaved, setWorkflowSaved] = useState<WorkflowDraft>(DEFAULT_WORKFLOW_DRAFT);
  const [workflowDraft, setWorkflowDraft] = useState<WorkflowDraft>(DEFAULT_WORKFLOW_DRAFT);
  const [healthSaved, setHealthSaved] = useState<HealthDraft>(DEFAULT_HEALTH_DRAFT);
  const [healthDraft, setHealthDraft] = useState<HealthDraft>(DEFAULT_HEALTH_DRAFT);
  const [protectedRefPrefixes, setProtectedRefPrefixes] = useState<string[]>(DEFAULT_PROTECTED_REFS);

  const hydrate = useCallback((cfg: RawConfig) => {
    const nextWf = extractWorkflow(cfg);
    const nextHl = extractHealth(cfg);
    setWorkflowSaved(nextWf);
    setWorkflowDraft(nextWf);
    setHealthSaved(nextHl);
    setHealthDraft(nextHl);
    const prot = cfg.Health?.ProtectedRefPrefixes;
    setProtectedRefPrefixes(Array.isArray(prot) && prot.length > 0 ? prot : DEFAULT_PROTECTED_REFS);
    setValidationError(null);
  }, []);

  const reload = useCallback(async () => {
    try {
      const res = await rpc<{ config?: RawConfig }>('config.get');
      hydrate(res?.config ?? {});
      setLoaded(true);
      setLoadError(null);
    } catch (err) {
      setLoadError(err instanceof Error ? err.message : String(err));
      setLoaded(false);
    }
  }, [hydrate]);

  useEffect(() => {
    if (!enabled) return;
    void reload();
  }, [enabled, reload]);

  const workflowDirty = loaded && JSON.stringify(workflowDraft) !== JSON.stringify(workflowSaved);
  const healthDirty = loaded && JSON.stringify(healthDraft) !== JSON.stringify(healthSaved);
  const anyDirty = workflowDirty || healthDirty;
  const needsRescan =
    healthDirty &&
    (healthDraft.maxScanDepth !== healthSaved.maxScanDepth ||
      healthDraft.skipDirs !== healthSaved.skipDirs ||
      healthDraft.scanConcurrency !== healthSaved.scanConcurrency);

  const setWorkflowField = useCallback(
    <K extends keyof WorkflowDraft>(key: K, value: WorkflowDraft[K]) => {
      setWorkflowDraft((prev) => ({ ...prev, [key]: value }));
      setValidationError(null);
    },
    [],
  );

  const setHealthField = useCallback(
    <K extends keyof HealthDraft>(key: K, value: HealthDraft[K]) => {
      setHealthDraft((prev) => ({ ...prev, [key]: value }));
      setValidationError(null);
    },
    [],
  );

  const discardAll = useCallback(() => {
    setWorkflowDraft(workflowSaved);
    setHealthDraft(healthSaved);
    setValidationError(null);
  }, [workflowSaved, healthSaved]);

  const saveAll = useCallback(async (): Promise<boolean> => {
    if (!anyDirty || saving) return false;
    const bytes = parsePosInt(workflowDraft.maxFileBytes, 'Max file bytes');
    if (bytes.error) {
      setValidationError(bytes.error);
      return false;
    }
    const lines = parsePosInt(workflowDraft.maxFileLines, 'Max file lines');
    if (lines.error) {
      setValidationError(lines.error);
      return false;
    }
    const depth = parseNonNegInt(healthDraft.maxScanDepth, 'Max scan depth');
    if (depth.error) {
      setValidationError(depth.error);
      return false;
    }
    const scan = parsePosInt(healthDraft.scanConcurrency, 'Scan concurrency');
    if (scan.error) {
      setValidationError(scan.error);
      return false;
    }
    const fetch = parsePosInt(healthDraft.fetchConcurrency, 'Fetch concurrency');
    if (fetch.error) {
      setValidationError(fetch.error);
      return false;
    }
    const gitMB = parseNonNegInt(healthDraft.warnGitMB, 'Warn .git size (MB)');
    if (gitMB.error) {
      setValidationError(gitMB.error);
      return false;
    }
    const lfsMB = parseNonNegInt(healthDraft.warnLFSmb, 'Warn LFS size (MB)');
    if (lfsMB.error) {
      setValidationError(lfsMB.error);
      return false;
    }
    const fsMon = parseNonNegInt(healthDraft.fsMonitorMinFiles, 'FSMonitor min files');
    if (fsMon.error) {
      setValidationError(fsMon.error);
      return false;
    }

    setValidationError(null);
    setSaving(true);
    try {
      const fresh = await rpc<{ config?: RawConfig }>('config.get');
      const base: RawConfig = fresh?.config ?? {};
      const next: RawConfig = {
        ...base,
        ...(workflowDirty
          ? {
              WorktreeTemplate: workflowDraft.worktreeTemplate.trim(),
              UI: {
                ...(base.UI ?? {}),
                PullStrategy: workflowDraft.pullStrategy,
                HistorySort: workflowDraft.historySort,
                DiffMode: workflowDraft.diffMode,
              },
              Diff: {
                ...(base.Diff ?? {}),
                MaxFileBytes: bytes.value,
                MaxFileLines: lines.value,
              },
              Groups: {
                ...(base.Groups ?? {}),
                Order: parseCsv(workflowDraft.groupOrder),
              },
            }
          : {}),
        ...(healthDirty
          ? {
              MaxScanDepth: depth.value,
              ScanConcurrency: scan.value,
              FetchConcurrency: fetch.value,
              SkipDirs: parseCsv(healthDraft.skipDirs),
              Health: {
                ...(base.Health ?? {}),
                WarnGitMB: gitMB.value,
                WarnLFSmb: lfsMB.value,
                FSMonitorMinFiles: fsMon.value,
                CleanableRefPrefixes: parseCsv(healthDraft.cleanableRefPrefixes),
              },
            }
          : {}),
      };
      const res = await rpc<{ config?: RawConfig }>('config.save', { config: next });
      hydrate(res?.config ?? next);
      onSaved?.(needsRescan ? 'Saved & rescanned' : 'Saved');
      notify('info', needsRescan ? 'Saved settings and rescanned workspaces' : 'Saved Grove settings');
      return true;
    } catch (err) {
      const msg = err instanceof Error ? err.message : String(err);
      setValidationError(msg);
      notify('error', 'Failed to save Grove settings', msg);
      return false;
    } finally {
      setSaving(false);
    }
  }, [anyDirty, saving, workflowDirty, healthDirty, workflowDraft, healthDraft, needsRescan, hydrate, onSaved]);

  return {
    loaded,
    loadError,
    saving,
    validationError,
    workflowDraft,
    healthDraft,
    protectedRefPrefixes,
    workflowDirty,
    healthDirty,
    anyDirty,
    needsRescan,
    setWorkflowField,
    setHealthField,
    reload,
    discardAll,
    saveAll,
  };
}

export interface ConfigSettingsViewProps {
  controller?: SettingsConfigDraftController;
}

export function WorkflowDiffSettingsView({ controller }: ConfigSettingsViewProps = {}) {
  const internal = useSettingsConfigDrafts(!controller);
  const ctrl = controller ?? internal;
  const [limitsOpen, setLimitsOpen] = useState(false);

  if (ctrl.loadError) {
    return (
      <div className="g-callout-warn" role="alert" style={{ justifyContent: 'space-between', alignItems: 'center' }}>
        <span style={{ display: 'inline-flex', alignItems: 'center', gap: 6 }}>
          <WarnTriangleIcon size={12} />
          <span>Failed to load configuration: {ctrl.loadError}</span>
        </span>
        <button type="button" className="g-btn-secondary" onClick={() => void ctrl.reload()}>
          Retry
        </button>
      </div>
    );
  }

  const wf = ctrl.workflowDraft;
  const bytesHelper = formatBytesHelper(wf.maxFileBytes);
  const disabled = !ctrl.loaded || ctrl.saving;

  return (
    <div style={{ display: 'flex', flexDirection: 'column', gap: 16 }}>
      <section className="g-settings-section" aria-label="Workflow defaults">
        <div className="g-settings-section-bar">
          <h2 className="g-section-heading">Workflow defaults</h2>
        </div>
        <div className="g-settings-surface">
          <div className="g-settings-row g-settings-row--responsive">
            <div style={{ minWidth: 0 }}>
              <div className="g-row-title">Default pull strategy</div>
              <div className="g-row-desc">
                Default strategy for Desktop / TUI Pull and quick pull commands (VS Code toolbar lets you pick per pull).
              </div>
            </div>
            <div className="g-segmented" role="radiogroup" aria-label="Default pull strategy">
              {(
                [
                  ['rebase', 'Rebase'],
                  ['ff_only', 'FF-only'],
                  ['merge', 'Merge'],
                ] as const
              ).map(([val, label]) => (
                <button
                  key={val}
                  type="button"
                  role="radio"
                  aria-checked={wf.pullStrategy === val}
                  className={wf.pullStrategy === val ? 'is-active' : ''}
                  disabled={disabled}
                  onClick={() => ctrl.setWorkflowField('pullStrategy', val)}
                >
                  {label}
                </button>
              ))}
            </div>
          </div>

          <div className="g-settings-row g-settings-row--responsive">
            <div style={{ minWidth: 0 }}>
              <div className="g-row-title">Commit graph sort order</div>
              <div className="g-row-desc">
                Chronological date order or topological branch grouping.
              </div>
            </div>
            <div className="g-segmented" role="radiogroup" aria-label="Commit graph sort order">
              {(
                [
                  ['date', 'Date'],
                  ['topo', 'Topological'],
                ] as const
              ).map(([val, label]) => (
                <button
                  key={val}
                  type="button"
                  role="radio"
                  aria-checked={wf.historySort === val}
                  className={wf.historySort === val ? 'is-active' : ''}
                  disabled={disabled}
                  onClick={() => ctrl.setWorkflowField('historySort', val)}
                >
                  {label}
                </button>
              ))}
            </div>
          </div>

          <div className="g-settings-row g-settings-row--stack">
            <div>
              <label htmlFor="grove-group-order" className="g-row-title" style={{ display: 'block' }}>
                Sidebar group order
              </label>
              <div className="g-row-desc">
                Comma-separated folder group names pinned to the top of the sidebar.
              </div>
            </div>
            <input
              id="grove-group-order"
              aria-label="Sidebar group order"
              className="g-input g-mono"
              placeholder="e.g. work, libs, other"
              value={wf.groupOrder}
              disabled={disabled}
              onChange={(e) => ctrl.setWorkflowField('groupOrder', e.target.value)}
            />
          </div>

          <div className="g-settings-row g-settings-row--stack">
            <div>
              <label htmlFor="grove-wt-template" className="g-row-title" style={{ display: 'block' }}>
                Worktree path template
              </label>
              <div className="g-row-desc">
                Optional path template for new worktrees (leave empty for Grove default).
              </div>
            </div>
            <input
              id="grove-wt-template"
              aria-label="Worktree path template"
              className="g-input g-mono"
              placeholder="e.g. ../{repo}-{branch}"
              value={wf.worktreeTemplate}
              disabled={disabled}
              onChange={(e) => ctrl.setWorkflowField('worktreeTemplate', e.target.value)}
            />
          </div>
        </div>
      </section>

      <section className="g-settings-section" aria-label="Diff limits and layout">
        <div className="g-settings-section-bar">
          <h2 className="g-section-heading">Diff display &amp; limits</h2>
        </div>
        <div className="g-settings-surface">
          <div className="g-settings-row g-settings-row--responsive">
            <div style={{ minWidth: 0 }}>
              <div className="g-row-title">Default diff layout</div>
              <div className="g-row-desc">
                Choose Auto (responsive), Side-by-Side, or Unified diff mode.
              </div>
            </div>
            <div className="g-segmented" role="radiogroup" aria-label="Default diff layout">
              {(
                [
                  ['', 'Auto'],
                  ['side_by_side', 'Side-by-Side'],
                  ['unified', 'Unified'],
                ] as const
              ).map(([val, label]) => (
                <button
                  key={val || 'auto'}
                  type="button"
                  role="radio"
                  aria-checked={wf.diffMode === val}
                  className={wf.diffMode === val ? 'is-active' : ''}
                  disabled={disabled}
                  onClick={() => ctrl.setWorkflowField('diffMode', val)}
                >
                  {label}
                </button>
              ))}
            </div>
          </div>

          <div className="g-settings-row" style={{ padding: 0 }}>
            <button
              type="button"
              className="g-disclosure-btn"
              aria-expanded={limitsOpen}
              onClick={() => setLimitsOpen((v) => !v)}
            >
              <span style={{ display: 'inline-flex', alignItems: 'center', gap: 6 }}>
                {limitsOpen ? <ChevronDownIcon size={9} /> : <ChevronRightIcon size={9} />}
                <span>Large file &amp; diff limits</span>
              </span>
              <span className="g-mono" style={{ fontSize: 11, color: 'var(--g-fg-2)' }}>
                {wf.maxFileLines} lines {bytesHelper ? `· ${bytesHelper.replace(/^=\s*/, '')}` : ''}
              </span>
            </button>
          </div>

          {limitsOpen ? (
            <div className="g-settings-drawer">
              <div className="g-settings-row g-settings-row--responsive" style={{ padding: 0 }}>
                <div style={{ minWidth: 0 }}>
                  <label htmlFor="grove-max-file-bytes" className="g-row-title">
                    Max diff file size
                  </label>
                  <div className="g-row-desc">
                    Larger files fall back to safe truncation before full-file load
                    {bytesHelper ? ` · ${bytesHelper}` : ''}.
                  </div>
                </div>
                <div className="g-input-unit">
                  <input
                    id="grove-max-file-bytes"
                    aria-label="Max diff file size (bytes)"
                    type="number"
                    min={1}
                    style={{ width: 82 }}
                    value={wf.maxFileBytes}
                    disabled={disabled}
                    onChange={(e) => ctrl.setWorkflowField('maxFileBytes', e.target.value)}
                  />
                  <span className="g-input-unit-tag">bytes</span>
                </div>
              </div>

              <div
                className="g-settings-row g-settings-row--responsive"
                style={{ padding: '10px 0 0', borderTop: '1px solid var(--g-border)' }}
              >
                <div style={{ minWidth: 0 }}>
                  <label htmlFor="grove-max-file-lines" className="g-row-title">
                    Max diff file lines
                  </label>
                  <div className="g-row-desc">Upper line limit for inline diff rendering.</div>
                </div>
                <div className="g-input-unit">
                  <input
                    id="grove-max-file-lines"
                    aria-label="Max diff file lines"
                    type="number"
                    min={1}
                    style={{ width: 82 }}
                    value={wf.maxFileLines}
                    disabled={disabled}
                    onChange={(e) => ctrl.setWorkflowField('maxFileLines', e.target.value)}
                  />
                  <span className="g-input-unit-tag">lines</span>
                </div>
              </div>
            </div>
          ) : null}
        </div>
      </section>

      {!controller && ctrl.validationError ? (
        <div className="g-callout-warn" role="alert">
          <WarnTriangleIcon size={12} />
          <span>{ctrl.validationError}</span>
        </div>
      ) : null}

      {!controller ? (
        <div style={{ display: 'flex', alignItems: 'center', gap: 8 }}>
          <button
            type="button"
            className="g-btn-primary"
            disabled={!ctrl.workflowDirty || ctrl.saving}
            onClick={() => void ctrl.saveAll()}
          >
            {ctrl.saving ? 'Saving…' : 'Save Changes'}
          </button>
          {ctrl.workflowDirty ? (
            <button
              type="button"
              className="g-btn-secondary"
              disabled={ctrl.saving}
              onClick={ctrl.discardAll}
            >
              Discard
            </button>
          ) : null}
        </div>
      ) : null}
    </div>
  );
}

export function HealthScanSettingsView({ controller }: ConfigSettingsViewProps = {}) {
  const internal = useSettingsConfigDrafts(!controller);
  const ctrl = controller ?? internal;
  const [cleanupOpen, setCleanupOpen] = useState(false);

  if (ctrl.loadError) {
    return (
      <div className="g-callout-warn" role="alert" style={{ justifyContent: 'space-between', alignItems: 'center' }}>
        <span style={{ display: 'inline-flex', alignItems: 'center', gap: 6 }}>
          <WarnTriangleIcon size={12} />
          <span>Failed to load configuration: {ctrl.loadError}</span>
        </span>
        <button type="button" className="g-btn-secondary" onClick={() => void ctrl.reload()}>
          Retry
        </button>
      </div>
    );
  }

  const hl = ctrl.healthDraft;
  const disabled = !ctrl.loaded || ctrl.saving;

  return (
    <div style={{ display: 'flex', flexDirection: 'column', gap: 16 }}>
      <section className="g-settings-section" aria-label="Workspace scanning">
        <div className="g-settings-section-bar">
          <h2 className="g-section-heading">Discovery &amp; scanning</h2>
        </div>
        <div className="g-settings-surface">
          <div className="g-settings-row g-settings-row--responsive">
            <div style={{ minWidth: 0 }}>
              <label htmlFor="grove-scan-depth" className="g-row-title">
                Max scan depth
              </label>
              <div className="g-row-desc">
                Directory nesting levels scanned under each local root (triggers rescan).
              </div>
            </div>
            <div className="g-input-unit">
              <input
                id="grove-scan-depth"
                aria-label="Max scan depth"
                type="number"
                min={0}
                value={hl.maxScanDepth}
                disabled={disabled}
                onChange={(e) => ctrl.setHealthField('maxScanDepth', e.target.value)}
              />
              <span className="g-input-unit-tag">levels</span>
            </div>
          </div>

          <div className="g-settings-row g-settings-row--responsive">
            <div style={{ minWidth: 0 }}>
              <label htmlFor="grove-scan-conc" className="g-row-title">
                Scan concurrency
              </label>
              <div className="g-row-desc">
                Parallel workers inspecting repository status during workspace discovery.
              </div>
            </div>
            <div className="g-input-unit">
              <input
                id="grove-scan-conc"
                aria-label="Scan concurrency"
                type="number"
                min={1}
                value={hl.scanConcurrency}
                disabled={disabled}
                onChange={(e) => ctrl.setHealthField('scanConcurrency', e.target.value)}
              />
              <span className="g-input-unit-tag">workers</span>
            </div>
          </div>

          <div className="g-settings-row g-settings-row--responsive">
            <div style={{ minWidth: 0 }}>
              <label htmlFor="grove-fetch-conc" className="g-row-title">
                Fetch concurrency
              </label>
              <div className="g-row-desc">
                Maximum simultaneous Git remotes queried during Fetch All.
              </div>
            </div>
            <div className="g-input-unit">
              <input
                id="grove-fetch-conc"
                aria-label="Fetch concurrency"
                type="number"
                min={1}
                value={hl.fetchConcurrency}
                disabled={disabled}
                onChange={(e) => ctrl.setHealthField('fetchConcurrency', e.target.value)}
              />
              <span className="g-input-unit-tag">workers</span>
            </div>
          </div>

          <div className="g-settings-row g-settings-row--stack">
            <div>
              <label htmlFor="grove-skip-dirs" className="g-row-title" style={{ display: 'block' }}>
                Skip directories
              </label>
              <div className="g-row-desc">
                Comma-separated directory names skipped during recursive scans (triggers rescan).
              </div>
            </div>
            <input
              id="grove-skip-dirs"
              aria-label="Skip directories"
              className="g-input g-mono"
              placeholder="node_modules, vendor, dist, target"
              value={hl.skipDirs}
              disabled={disabled}
              onChange={(e) => ctrl.setHealthField('skipDirs', e.target.value)}
            />
          </div>
        </div>
      </section>

      <section className="g-settings-section" aria-label="Repository health thresholds">
        <div className="g-settings-section-bar">
          <h2 className="g-section-heading">Repository health thresholds</h2>
        </div>
        <div className="g-settings-surface">
          <div className="g-settings-row g-settings-row--responsive">
            <div style={{ minWidth: 0 }}>
              <label htmlFor="grove-warn-git-mb" className="g-row-title">
                Warn .git size
              </label>
              <div className="g-row-desc">
                Flag repositories whose .git directory exceeds this threshold (0 disables).
              </div>
            </div>
            <div className="g-input-unit">
              <input
                id="grove-warn-git-mb"
                aria-label="Warn .git size (MB)"
                type="number"
                min={0}
                value={hl.warnGitMB}
                disabled={disabled}
                onChange={(e) => ctrl.setHealthField('warnGitMB', e.target.value)}
              />
              <span className="g-input-unit-tag">MB</span>
            </div>
          </div>

          <div className="g-settings-row g-settings-row--responsive">
            <div style={{ minWidth: 0 }}>
              <label htmlFor="grove-warn-lfs-mb" className="g-row-title">
                Warn LFS cache size
              </label>
              <div className="g-row-desc">
                Warn when local Git LFS object cache grows past this size (0 disables).
              </div>
            </div>
            <div className="g-input-unit">
              <input
                id="grove-warn-lfs-mb"
                aria-label="Warn LFS size (MB)"
                type="number"
                min={0}
                value={hl.warnLFSmb}
                disabled={disabled}
                onChange={(e) => ctrl.setHealthField('warnLFSmb', e.target.value)}
              />
              <span className="g-input-unit-tag">MB</span>
            </div>
          </div>

          <div className="g-settings-row g-settings-row--responsive">
            <div style={{ minWidth: 0 }}>
              <label htmlFor="grove-fsmon-files" className="g-row-title">
                FSMonitor recommendation
              </label>
              <div className="g-row-desc">
                Suggest enabling Git FSMonitor when tracked files exceed this count.
              </div>
            </div>
            <div className="g-input-unit">
              <input
                id="grove-fsmon-files"
                aria-label="FSMonitor min files"
                type="number"
                min={0}
                value={hl.fsMonitorMinFiles}
                disabled={disabled}
                onChange={(e) => ctrl.setHealthField('fsMonitorMinFiles', e.target.value)}
              />
              <span className="g-input-unit-tag">files</span>
            </div>
          </div>

          <div className="g-settings-row" style={{ padding: 0 }}>
            <button
              type="button"
              className="g-disclosure-btn"
              aria-expanded={cleanupOpen}
              onClick={() => setCleanupOpen((v) => !v)}
            >
              <span style={{ display: 'inline-flex', alignItems: 'center', gap: 6 }}>
                {cleanupOpen ? <ChevronDownIcon size={9} /> : <ChevronRightIcon size={9} />}
                <span>Cleanable ref prefixes</span>
              </span>
              <span className="g-mono" style={{ fontSize: 11, color: 'var(--g-fg-2)' }}>
                {parseCsv(hl.cleanableRefPrefixes).length} configured
              </span>
            </button>
          </div>

          {cleanupOpen ? (
            <div className="g-settings-drawer">
              <div className="g-row-desc" style={{ marginTop: 0 }}>
                Comma-separated temporary ref prefixes eligible for maintenance cleanup.
              </div>
              <input
                id="grove-cleanable-refs"
                aria-label="Cleanable ref prefixes"
                className="g-input g-mono"
                placeholder="refs/t3/, refs/jj/, refs/codex/"
                value={hl.cleanableRefPrefixes}
                disabled={disabled}
                onChange={(e) => ctrl.setHealthField('cleanableRefPrefixes', e.target.value)}
              />
            </div>
          ) : null}

          <div className="g-settings-row g-settings-row--stack">
            <div>
              <div className="g-row-title">
                Protected refs{' '}
                <span style={{ fontWeight: 400, fontSize: 11, color: 'var(--g-fg-2)' }}>
                  (read-only guardrail)
                </span>
              </div>
              <div className="g-row-desc">
                Never pruned or auto-cleaned during repository health maintenance.
              </div>
            </div>
            <div style={{ display: 'flex', flexWrap: 'wrap', gap: 6 }}>
              {ctrl.protectedRefPrefixes.map((ref) => (
                <span key={ref} className="g-badge g-mono">
                  {ref}
                </span>
              ))}
            </div>
          </div>
        </div>
      </section>

      {!controller && ctrl.validationError ? (
        <div className="g-callout-warn" role="alert">
          <WarnTriangleIcon size={12} />
          <span>{ctrl.validationError}</span>
        </div>
      ) : null}

      {!controller ? (
        <div style={{ display: 'flex', alignItems: 'center', gap: 8 }}>
          <button
            type="button"
            className="g-btn-primary"
            disabled={!ctrl.healthDirty || ctrl.saving}
            onClick={() => void ctrl.saveAll()}
          >
            {ctrl.saving ? 'Saving…' : ctrl.needsRescan ? 'Save & Rescan' : 'Save Changes'}
          </button>
          {ctrl.healthDirty ? (
            <button
              type="button"
              className="g-btn-secondary"
              disabled={ctrl.saving}
              onClick={ctrl.discardAll}
            >
              Discard
            </button>
          ) : null}
        </div>
      ) : null}
    </div>
  );
}
