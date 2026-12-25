import { useEffect, useRef, useState } from 'react';
import { BranchIcon, CloseIcon, WarnTriangleIcon } from '../icons/GroveIcons';
import {
  getWorkbenchState,
  makeContextKey,
  patchWorkbenchState,
  useEffectiveRepoPath,
  useWorkbenchSlice,
  type GitFlowDialogState,
} from '../store/useWorkbenchStore';
import type { ConflictCheckResult, GitFlowConfig, GitFlowKind } from '../types';
import { getBranchOpConflict, notify, rpc } from '../vscodeApi';
import { combineConflictChecks, ConflictPreviewBanner } from './ConflictPreviewBanner';
import { useDismiss, useFocusTrap } from './useDismiss';

function isStaleContext(originContextKey: string): boolean {
  const cur = getWorkbenchState();
  return makeContextKey(cur.hostId, cur.repoPath, cur.worktreePath) !== originContextKey;
}

export interface GitFlowDialogProps {
  onRefresh: () => void;
}

function flowKindInfo(cfg: GitFlowConfig, kind: GitFlowKind) {
  switch (kind) {
    case 'release':
      return {
        label: 'Release',
        field: 'Release version',
        prefix: cfg.ReleasePrefix || 'release/',
        base: cfg.DevelopBranch || 'develop',
      };
    case 'hotfix':
      return {
        label: 'Hotfix',
        field: 'Hotfix name',
        prefix: cfg.HotfixPrefix || 'hotfix/',
        base: cfg.ProductionBranch || 'main',
      };
    default:
      return {
        label: 'Feature',
        field: 'Feature name',
        prefix: cfg.FeaturePrefix || 'feature/',
        base: cfg.DevelopBranch || 'develop',
      };
  }
}

export function GitFlowDialog({ onRefresh }: GitFlowDialogProps) {
  const dialog = useWorkbenchSlice('gitFlowDialog');
  const hostId = useWorkbenchSlice('hostId');
  const repoPath = useEffectiveRepoPath();
  const repoName = useWorkbenchSlice('repoName');
  const snapshot = useWorkbenchSlice('snapshot');
  const dialogRef = useRef<HTMLDivElement>(null);

  const close = () => patchWorkbenchState({ gitFlowDialog: null });
  useDismiss(Boolean(dialog), close);
  useFocusTrap(Boolean(dialog), dialogRef);

  if (!dialog) return null;

  const originDialog = dialog;
  const originContextKey = makeContextKey(hostId, repoPath);
  const handleDone = () => {
    const cur = getWorkbenchState();
    const sameContext =
      makeContextKey(cur.hostId, cur.repoPath, cur.worktreePath) === originContextKey;
    if (sameContext && cur.gitFlowDialog === originDialog) {
      close();
    }
    if (sameContext) {
      onRefresh();
    }
  };

  const defaultCfg: GitFlowConfig = (() => {
    const existing = snapshot?.Flow;
    if (existing?.Initialized) return existing;
    const locals = (snapshot?.Branches ?? []).filter((b) => !b.IsRemote);
    const hasMain = locals.some((b) => b.Name === 'main');
    const hasMaster = locals.some((b) => b.Name === 'master');
    return {
      Initialized: false,
      ProductionBranch:
        existing?.ProductionBranch || (hasMain && !hasMaster ? 'main' : hasMaster ? 'master' : 'main'),
      DevelopBranch: existing?.DevelopBranch || 'develop',
      FeaturePrefix: existing?.FeaturePrefix || 'feature/',
      ReleasePrefix: existing?.ReleasePrefix || 'release/',
      HotfixPrefix: existing?.HotfixPrefix || 'hotfix/',
      TagPrefix: existing?.TagPrefix ?? 'v',
    };
  })();

  const isDirty = (snapshot?.Changes?.length ?? 0) > 0;

  return (
    <div
      ref={dialogRef}
      className="g-backdrop"
      role="dialog"
      aria-modal="true"
      onClick={(e) => {
        if (e.target === e.currentTarget) close();
      }}
    >
      {dialog.mode === 'init' ? (
        <InitFlowForm
          key="init"
          repoPath={repoPath}
          contextKey={originContextKey}
          repoName={repoName}
          initial={defaultCfg}
          onClose={close}
          onDone={handleDone}
        />
      ) : dialog.mode === 'start' ? (
        <StartFlowForm
          key={`start:${dialog.kind}`}
          repoPath={repoPath}
          contextKey={originContextKey}
          cfg={defaultCfg}
          kind={dialog.kind}
          dirty={isDirty}
          onClose={close}
          onDone={handleDone}
        />
      ) : (
        <FinishFlowForm
          key={`finish:${dialog.kind}:${dialog.branch}`}
          repoPath={repoPath}
          contextKey={originContextKey}
          cfg={defaultCfg}
          dialog={dialog}
          dirty={isDirty}
          onClose={close}
          onDone={handleDone}
        />
      )}
    </div>
  );
}

function InitFlowForm({
  repoPath,
  contextKey,
  repoName,
  initial,
  onClose,
  onDone,
}: {
  repoPath: string;
  contextKey: string;
  repoName: string;
  initial: GitFlowConfig;
  onClose: () => void;
  onDone: () => void;
}) {
  const [originContextKey] = useState(contextKey);
  const [prod, setProd] = useState(initial.ProductionBranch);
  const [dev, setDev] = useState(initial.DevelopBranch);
  const [featurePrefix, setFeaturePrefix] = useState(initial.FeaturePrefix);
  const [releasePrefix, setReleasePrefix] = useState(initial.ReleasePrefix);
  const [hotfixPrefix, setHotfixPrefix] = useState(initial.HotfixPrefix);
  const [tagPrefix, setTagPrefix] = useState(initial.TagPrefix);
  const [busy, setBusy] = useState(false);

  const trimmedProd = prod.trim();
  const trimmedDev = dev.trim();
  const invalid = !trimmedProd || !trimmedDev || trimmedProd === trimmedDev;
  const title = initial.Initialized ? 'Configure Git Flow' : 'Initialize Git Flow';

  async function submit() {
    if (invalid) return;
    if (isStaleContext(originContextKey)) {
      notify('warn', 'Repository changed — cancelled Git Flow action');
      onClose();
      return;
    }
    const submitContextKey = originContextKey;
    setBusy(true);
    try {
      await rpc('gitflow.init', {
        repoPath,
        config: {
          Initialized: true,
          ProductionBranch: trimmedProd,
          DevelopBranch: trimmedDev,
          FeaturePrefix: featurePrefix.trim() || 'feature/',
          ReleasePrefix: releasePrefix.trim() || 'release/',
          HotfixPrefix: hotfixPrefix.trim() || 'hotfix/',
          TagPrefix: tagPrefix.trim(),
        },
      });
      notify('info', initial.Initialized ? 'Git Flow configuration saved' : 'Git Flow initialized');
      if (!isStaleContext(submitContextKey)) onDone();
    } catch (err) {
      notify('error', 'Git Flow init failed', err instanceof Error ? err.message : String(err));
    } finally {
      setBusy(false);
    }
  }

  return (
    <div className="g-modal">
      <div className="g-modal-header">
        <div style={{ display: 'flex', alignItems: 'center', gap: 8 }}>
          <BranchIcon size={13} />
          <strong>{title}</strong>
          {repoName ? <span className="g-badge">{repoName}</span> : null}
        </div>
        <button type="button" className="g-icon-btn" aria-label="Close" onClick={onClose}>
          <CloseIcon size={10} />
        </button>
      </div>
      <div className="g-modal-body">
        <div style={{ display: 'grid', gridTemplateColumns: '1fr 1fr', gap: 10 }}>
          <label style={{ display: 'flex', flexDirection: 'column', gap: 4 }}>
            <span style={{ fontSize: 11, color: 'var(--g-fg-2)' }}>Production branch</span>
            <input
              aria-label="Production branch"
              className="g-input"
              value={prod}
              placeholder="main"
              onChange={(e) => setProd(e.target.value)}
            />
          </label>
          <label style={{ display: 'flex', flexDirection: 'column', gap: 4 }}>
            <span style={{ fontSize: 11, color: 'var(--g-fg-2)' }}>Development branch</span>
            <input
              aria-label="Development branch"
              className="g-input"
              value={dev}
              placeholder="develop"
              onChange={(e) => setDev(e.target.value)}
            />
          </label>
          <label style={{ display: 'flex', flexDirection: 'column', gap: 4 }}>
            <span style={{ fontSize: 11, color: 'var(--g-fg-2)' }}>Feature prefix</span>
            <input
              aria-label="Feature prefix"
              className="g-input"
              value={featurePrefix}
              placeholder="feature/"
              onChange={(e) => setFeaturePrefix(e.target.value)}
            />
          </label>
          <label style={{ display: 'flex', flexDirection: 'column', gap: 4 }}>
            <span style={{ fontSize: 11, color: 'var(--g-fg-2)' }}>Release prefix</span>
            <input
              aria-label="Release prefix"
              className="g-input"
              value={releasePrefix}
              placeholder="release/"
              onChange={(e) => setReleasePrefix(e.target.value)}
            />
          </label>
          <label style={{ display: 'flex', flexDirection: 'column', gap: 4 }}>
            <span style={{ fontSize: 11, color: 'var(--g-fg-2)' }}>Hotfix prefix</span>
            <input
              aria-label="Hotfix prefix"
              className="g-input"
              value={hotfixPrefix}
              placeholder="hotfix/"
              onChange={(e) => setHotfixPrefix(e.target.value)}
            />
          </label>
          <label style={{ display: 'flex', flexDirection: 'column', gap: 4 }}>
            <span style={{ fontSize: 11, color: 'var(--g-fg-2)' }}>Version tag prefix</span>
            <input
              aria-label="Version tag prefix"
              className="g-input"
              value={tagPrefix}
              placeholder="e.g. v (optional)"
              onChange={(e) => setTagPrefix(e.target.value)}
            />
          </label>
        </div>

        {trimmedProd && trimmedProd === trimmedDev ? (
          <div className="g-callout-warn">
            <WarnTriangleIcon size={12} />
            <span>Production and development branches must be different.</span>
          </div>
        ) : null}

        <div style={{ fontSize: 11, color: 'var(--g-fg-3)' }}>
          Writes standard gitflow.* entries to repository .git/config.
        </div>
      </div>
      <div className="g-modal-footer">
        <button type="button" className="g-btn-secondary" onClick={onClose}>
          Cancel
        </button>
        <button
          type="button"
          className="g-btn-primary"
          disabled={invalid || busy}
          onClick={submit}
        >
          {busy ? 'Saving...' : initial.Initialized ? 'Save Configuration' : 'Initialize Git Flow'}
        </button>
      </div>
    </div>
  );
}

function StartFlowForm({
  repoPath,
  contextKey,
  cfg,
  kind,
  dirty,
  onClose,
  onDone,
}: {
  repoPath: string;
  contextKey: string;
  cfg: GitFlowConfig;
  kind: GitFlowKind;
  dirty: boolean;
  onClose: () => void;
  onDone: () => void;
}) {
  const [originContextKey] = useState(contextKey);
  const [name, setName] = useState('');
  const [busy, setBusy] = useState(false);

  const info = flowKindInfo(cfg, kind);
  const shortName = name.trim().startsWith(info.prefix)
    ? name.trim().slice(info.prefix.length)
    : name.trim();
  const canSubmit = !dirty && shortName.length > 0 && !busy;

  async function submit() {
    if (!canSubmit) return;
    if (isStaleContext(originContextKey)) {
      notify('warn', 'Repository changed — cancelled Git Flow action');
      onClose();
      return;
    }
    const submitContextKey = originContextKey;
    setBusy(true);
    try {
      await rpc('gitflow.start', { repoPath, kind, name: shortName });
      notify('info', `Started ${info.prefix}${shortName}`);
      if (!isStaleContext(submitContextKey)) onDone();
    } catch (err) {
      notify('error', `Start ${info.label} failed`, err instanceof Error ? err.message : String(err));
    } finally {
      setBusy(false);
    }
  }

  return (
    <div className="g-modal">
      <div className="g-modal-header">
        <div style={{ display: 'flex', alignItems: 'center', gap: 8 }}>
          <BranchIcon size={13} />
          <strong>Start {info.label}</strong>
          <span className="g-badge">from {info.base}</span>
        </div>
        <button type="button" className="g-icon-btn" aria-label="Close" onClick={onClose}>
          <CloseIcon size={10} />
        </button>
      </div>
      <div className="g-modal-body">
        <label style={{ display: 'flex', flexDirection: 'column', gap: 4 }}>
          <span style={{ fontSize: 11, color: 'var(--g-fg-2)' }}>{info.field}</span>
          <input
            aria-label={info.field}
            className="g-input"
            autoFocus
            value={name}
            placeholder="Name"
            onChange={(e) => setName(e.target.value)}
            onKeyDown={(e) => {
              if (e.key === 'Enter') submit();
            }}
          />
        </label>

        <div
          style={{
            display: 'flex',
            alignItems: 'center',
            gap: 6,
            padding: '8px 10px',
            borderRadius: 'var(--g-radius-md)',
            background: 'var(--g-bg-panel)',
            border: '1px solid var(--g-border)',
            fontSize: 11.5,
          }}
        >
          <span style={{ color: 'var(--g-fg-3)' }}>Creates</span>
          <span className="g-badge g-badge--pine g-mono">
            {info.prefix}
            {shortName || '<name>'}
          </span>
          <span style={{ color: 'var(--g-fg-3)' }}>from {info.base}</span>
        </div>

        {dirty ? (
          <div className="g-callout-warn">
            <WarnTriangleIcon size={12} />
            <span>
              Working tree has uncommitted changes — commit or stash before starting a Git Flow
              branch.
            </span>
          </div>
        ) : null}
      </div>
      <div className="g-modal-footer">
        <button type="button" className="g-btn-secondary" onClick={onClose}>
          Cancel
        </button>
        <button type="button" className="g-btn-primary" disabled={!canSubmit} onClick={submit}>
          {busy ? 'Starting...' : `Start ${info.label}`}
        </button>
      </div>
    </div>
  );
}

function FinishFlowForm({
  repoPath,
  contextKey,
  cfg,
  dialog,
  dirty,
  onClose,
  onDone,
}: {
  repoPath: string;
  contextKey: string;
  cfg: GitFlowConfig;
  dialog: Extract<GitFlowDialogState, { mode: 'finish' }>;
  dirty: boolean;
  onClose: () => void;
  onDone: () => void;
}) {
  const [originContextKey] = useState(contextKey);
  const [deleteBranch, setDeleteBranch] = useState(true);
  const [noTag, setNoTag] = useState(false);
  const [tagMessage, setTagMessage] = useState('');
  const [busy, setBusy] = useState(false);
  const [checkLoading, setCheckLoading] = useState(false);
  const [checkResult, setCheckResult] = useState<ConflictCheckResult | null>(null);

  const info = flowKindInfo(cfg, dialog.kind);
  const versioned = dialog.kind === 'release' || dialog.kind === 'hotfix';
  const tagName = `${cfg.TagPrefix || ''}${dialog.name}`;

  useEffect(() => {
    if (!repoPath || !dialog.branch) return;
    const targets = versioned
      ? [cfg.ProductionBranch, cfg.DevelopBranch].filter(Boolean)
      : [cfg.DevelopBranch].filter(Boolean);
    if (targets.length === 0) return;

    let cancelled = false;
    setCheckLoading(true);
    setCheckResult(null);
    Promise.all(
      targets.map((dst) =>
        rpc<ConflictCheckResult>('branch.checkConflicts', {
          repoPath,
          kind: 'merge',
          sourceRef: dialog.branch,
          targetRef: dst,
        }),
      ),
    )
      .then((results) => {
        if (!cancelled) {
          setCheckLoading(false);
          setCheckResult(combineConflictChecks(results.filter(Boolean)));
        }
      })
      .catch(() => {
        if (!cancelled) {
          setCheckLoading(false);
          setCheckResult(null);
        }
      });
    return () => {
      cancelled = true;
    };
  }, [repoPath, dialog.branch, versioned, cfg.ProductionBranch, cfg.DevelopBranch]);

  const mergePlan = (() => {
    let plan = `Merge ${dialog.branch} → ${cfg.DevelopBranch}`;
    if (versioned) {
      plan = `Merge ${dialog.branch} → ${cfg.ProductionBranch}`;
      if (!noTag) plan += ` → Tag ${tagName}`;
      plan += ` → Back-merge into ${cfg.DevelopBranch}`;
    }
    if (deleteBranch) {
      plan += ` → Delete ${dialog.branch}`;
    }
    return plan;
  })();

  async function submit() {
    if (dirty || busy) return;
    if (isStaleContext(originContextKey)) {
      notify('warn', 'Repository changed — cancelled Git Flow action');
      onClose();
      return;
    }
    const submitContextKey = originContextKey;
    setBusy(true);
    try {
      const res = await rpc('gitflow.finish', {
        repoPath,
        kind: dialog.kind,
        name: dialog.name,
        deleteBranch,
        noTag: versioned ? noTag : true,
        tagMessage: tagMessage.trim(),
      });
      const conflict = getBranchOpConflict(res);
      if (conflict) {
        notify('warn', `Finish ${dialog.branch} paused with merge conflicts`, conflict.detail);
      } else {
        notify('info', `Finished ${dialog.branch}`);
      }
      if (!isStaleContext(submitContextKey)) onDone();
    } catch (err) {
      notify('error', `Finish ${info.label} failed`, err instanceof Error ? err.message : String(err));
      if (!isStaleContext(submitContextKey)) onDone();
    } finally {
      setBusy(false);
    }
  }

  return (
    <div className="g-modal">
      <div className="g-modal-header">
        <div style={{ display: 'flex', alignItems: 'center', gap: 8 }}>
          <BranchIcon size={13} />
          <strong>Finish {info.label}</strong>
          <span className="g-badge g-mono">{dialog.branch}</span>
        </div>
        <button type="button" className="g-icon-btn" aria-label="Close" onClick={onClose}>
          <CloseIcon size={10} />
        </button>
      </div>
      <div className="g-modal-body">
        <div
          style={{
            padding: '8px 10px',
            borderRadius: 'var(--g-radius-md)',
            background: 'var(--g-bg-panel)',
            border: '1px solid var(--g-border)',
            display: 'flex',
            flexDirection: 'column',
            gap: 4,
          }}
        >
          <span style={{ fontSize: 10.5, fontWeight: 600, color: 'var(--g-fg-3)' }}>MERGE PLAN</span>
          <span className="g-mono" style={{ fontSize: 11.5 }}>
            {mergePlan}
          </span>
        </div>

        <label style={{ display: 'flex', alignItems: 'center', gap: 7, cursor: 'pointer' }}>
          <input
            type="checkbox"
            checked={deleteBranch}
            onChange={(e) => setDeleteBranch(e.target.checked)}
          />
          <span>Delete branch &apos;{dialog.branch}&apos; after finish</span>
        </label>

        {versioned ? (
          <>
            <label style={{ display: 'flex', alignItems: 'center', gap: 7, cursor: 'pointer' }}>
              <input
                type="checkbox"
                checked={noTag}
                onChange={(e) => setNoTag(e.target.checked)}
              />
              <span>No tag (skip creating tag {tagName})</span>
            </label>
            {!noTag ? (
              <label style={{ display: 'flex', flexDirection: 'column', gap: 4 }}>
                <span style={{ fontSize: 11, color: 'var(--g-fg-2)' }}>
                  Tag message (optional · {tagName})
                </span>
                <textarea
                  aria-label="Tag message"
                  className="g-textarea"
                  rows={2}
                  value={tagMessage}
                  placeholder="Release notes or tag annotation..."
                  onChange={(e) => setTagMessage(e.target.value)}
                />
              </label>
            ) : null}
          </>
        ) : null}

        <ConflictPreviewBanner
          kind="merge"
          mergeStrategy="no-ff"
          loading={checkLoading}
          result={checkResult}
        />

        {dirty ? (
          <div className="g-callout-warn">
            <WarnTriangleIcon size={12} />
            <span>
              Working tree has uncommitted changes — commit or stash before finishing a Git Flow
              branch.
            </span>
          </div>
        ) : null}
      </div>
      <div className="g-modal-footer">
        <button type="button" className="g-btn-secondary" onClick={onClose}>
          Cancel
        </button>
        <button type="button" className="g-btn-primary" disabled={dirty || busy} onClick={submit}>
          {busy ? 'Finishing...' : `Finish ${info.label}`}
        </button>
      </div>
    </div>
  );
}
