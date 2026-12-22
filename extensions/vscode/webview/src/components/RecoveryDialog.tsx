import { useEffect, useState } from 'react';
import { BranchIcon, CloseIcon, WarnTriangleIcon } from '../icons/GroveIcons';
import {
  getCurrentBranch,
  getWorkbenchState,
  patchWorkbenchState,
  useEffectiveRepoPath,
  useWorkbenchSlice,
} from '../store/useWorkbenchStore';
import type { GitErrorAction, GitErrorDiagnosis } from '../types';
import { copyText, getBranchOpConflict, notify, openQuickPick, openVSCodeAction, rpc, RpcError } from '../vscodeApi';

function adaptDiagnosisForBranch(
  diag: GitErrorDiagnosis,
  branchName: string,
  upstream: string,
): GitErrorDiagnosis {
  if (diag.kind !== 'push_remote_ahead') return diag;
  if (diag.targetBranch && branchName && diag.targetBranch !== branchName) {
    return {
      ...diag,
      hint: `You pushed '${diag.targetBranch}' while '${branchName}' is checked out. Fetch remotes, then switch to '${diag.targetBranch}' before pushing again.`,
      actions: [
        {
          kind: 'fetch',
          label: 'Fetch Remotes',
          description: 'Download remote refs without modifying your checked-out branch.',
        },
      ],
    };
  }
  const dest =
    diag.targetRemote && (diag.targetRemoteRef || diag.targetBranch)
      ? `${diag.targetRemote}/${diag.targetRemoteRef || diag.targetBranch}`
      : '';
  if (upstream && dest && dest !== upstream) {
    return {
      ...diag,
      hint: `Pushed target '${dest}' differs from upstream '${upstream}'. Fetch remotes and inspect before integrating.`,
      actions: [
        {
          kind: 'fetch',
          label: 'Fetch Remotes',
          description: 'Download remote refs without integrating an unrelated upstream.',
        },
      ],
    };
  }
  return diag;
}

/**
 * Routes foreground Tier 3 (dialog) and Tier 2 (contextual banner) Git errors into
 * the Workbench UI. Returns true if handled inline so callers skip duplicate toasts.
 */
export function openRecoveryForError(err: unknown, repoPath: string): boolean {
  if (!(err instanceof RpcError) || !err.diagnosis) return false;
  const st = getWorkbenchState();
  const cur = getCurrentBranch(st.snapshot);
  const branch = cur?.Name || '';
  const upstream = cur?.Upstream || '';
  const diag = adaptDiagnosisForBranch(err.diagnosis, branch, upstream);

  if (diag.kind === 'merge_conflict' || diag.kind === 'operation_in_progress') {
    patchWorkbenchState({ mode: 'changes', recoveryDialog: null, postPullReady: null });
    notify('warn', diag.summary, diag.hint);
    return true;
  }
  if (diag.presentation === 'dialog' || diag.presentation === 'banner') {
    patchWorkbenchState({
      postPullReady: null,
      recoveryDialog: {
        open: diag.presentation === 'dialog',
        repoPath,
        branch,
        upstream,
        diagnosis: diag,
      },
    });
    return true;
  }
  return false;
}

async function executeRecoveryAction(
  action: GitErrorAction,
  repoPath: string,
  branch: string,
  upstream: string,
  onRefresh: () => void,
): Promise<void> {
  if (action.kind === 'open_git_auth') {
    patchWorkbenchState({ recoveryDialog: null });
    openVSCodeAction('openSettings', 'git');
    return;
  }
  if (action.kind === 'view_conflicts' || action.kind === 'open_lfs') {
    patchWorkbenchState({ recoveryDialog: null, mode: 'changes' });
    return;
  }
  if (action.kind === 'new_branch') {
    patchWorkbenchState({ recoveryDialog: null });
    openQuickPick('branch');
    return;
  }
  patchWorkbenchState({ recoveryDialog: null });
  try {
    let res: unknown;
    switch (action.kind) {
      case 'pull':
      case 'pull_rebase':
        res = await rpc('branch.pull', { repoPath, strategy: 'rebase' });
        break;
      case 'pull_merge':
        res = await rpc('branch.pull', { repoPath, strategy: 'merge' });
        break;
      case 'fetch':
        res = await rpc('workspace.refreshRepo', { repoPath, fetch: true });
        break;
      case 'stash':
        res = await rpc('stash.create', { repoPath, message: '' });
        break;
      case 'push':
        res = await rpc('diff.push', { repoPath });
        break;
      default:
        return;
    }
    const conflict = getBranchOpConflict(res);
    if (conflict) {
      notify('warn', `${action.label} paused with merge conflicts`, conflict.detail);
      patchWorkbenchState({
        mode: 'changes',
        postPullReady: null,
        ...(conflict.files?.[0]
          ? { selectedTarget: { filePath: conflict.files[0], staged: false } }
          : {}),
      });
    } else if (action.kind === 'pull' || action.kind === 'pull_rebase' || action.kind === 'pull_merge') {
      const destination = upstream || (branch ? `origin/${branch}` : 'remote');
      patchWorkbenchState({ postPullReady: { repoPath, branch, destination } });
      notify('info', `${action.label} succeeded`);
    } else {
      notify('info', `${action.label} succeeded`);
    }
    onRefresh();
  } catch (err) {
    if (!openRecoveryForError(err, repoPath)) {
      notify('error', `${action.label} failed`, err instanceof Error ? err.message : String(err), {
        repoPath,
        ...(branch ? { currentBranch: branch } : {}),
      });
    }
    onRefresh();
  }
}

export function RecoveryStrip({ onRefresh }: { onRefresh: () => void }) {
  const repoPath = useEffectiveRepoPath();
  const recovery = useWorkbenchSlice('recoveryDialog');
  const postPull = useWorkbenchSlice('postPullReady');
  const snapshot = useWorkbenchSlice('snapshot');
  const [expanded, setExpanded] = useState(false);
  const [busy, setBusy] = useState(false);

  useEffect(() => {
    setExpanded(Boolean(recovery?.diagnosis.expandDetail));
  }, [recovery?.diagnosis.summary, recovery?.diagnosis.expandDetail]);

  if (snapshot?.Operation?.InProgress || snapshot?.Operation?.HasConflicts) {
    return null;
  }

  if (recovery && !recovery.open && recovery.repoPath === repoPath) {
    const isReopen = recovery.diagnosis.presentation === 'dialog';
    const actions = recovery.diagnosis.actions ?? [];
    return (
      <div
        className="g-conflict-banner"
        role="alert"
        style={{ flexDirection: 'column', alignItems: 'stretch', gap: 6 }}
      >
        <div style={{ display: 'flex', alignItems: 'center', gap: 8, minWidth: 0 }}>
          <WarnTriangleIcon size={13} />
          <span className="g-truncate" style={{ flex: 1, fontSize: 11.5 }}>
            <strong>{recovery.diagnosis.summary}</strong>
            {recovery.diagnosis.hint ? ` — ${recovery.diagnosis.hint}` : ''}
          </span>
          {isReopen ? (
            <button
              type="button"
              className="g-btn-secondary"
              onClick={() => patchWorkbenchState({ recoveryDialog: { ...recovery, open: true } })}
            >
              Review options…
            </button>
          ) : (
            actions.map((a) => (
              <button
                key={a.kind}
                type="button"
                className="g-btn-secondary"
                disabled={busy}
                onClick={async () => {
                  setBusy(true);
                  try {
                    await executeRecoveryAction(a, recovery.repoPath, recovery.branch, recovery.upstream, onRefresh);
                  } finally {
                    setBusy(false);
                  }
                }}
              >
                {a.label}
              </button>
            ))
          )}
          {!isReopen && recovery.diagnosis.detail ? (
            <>
              <button type="button" className="g-btn-secondary" onClick={() => setExpanded((v) => !v)}>
                {expanded ? 'Hide details' : 'Details'}
              </button>
              <button
                type="button"
                className="g-btn-secondary"
                onClick={() => copyText(recovery.diagnosis.detail || recovery.diagnosis.summary, 'diagnostics')}
              >
                Copy
              </button>
            </>
          ) : null}
          <button
            type="button"
            className="g-icon-btn"
            aria-label="Dismiss notice"
            onClick={() => patchWorkbenchState({ recoveryDialog: null })}
          >
            <CloseIcon size={10} />
          </button>
        </div>
        {!isReopen && expanded && recovery.diagnosis.detail ? (
          <pre
            style={{
              margin: 0,
              padding: '7px 10px',
              borderRadius: 6,
              background: 'var(--g-bg-inset, rgba(0,0,0,0.2))',
              fontSize: 11,
              maxHeight: 140,
              overflow: 'auto',
              whiteSpace: 'pre-wrap',
              wordBreak: 'break-word',
            }}
          >
            {recovery.diagnosis.detail}
          </pre>
        ) : null}
      </div>
    );
  }

  if (postPull && postPull.repoPath === repoPath) {
    const cur = getCurrentBranch(snapshot);
    if (cur && cur.Ahead <= 0) return null;
    return (
      <div className="g-conflict-banner" role="status">
        <span className="g-truncate" style={{ flex: 1, fontSize: 11.5 }}>
          <strong>Pulled cleanly</strong>
          {cur && cur.Ahead > 0
            ? ` · ${cur.Ahead} commit${cur.Ahead === 1 ? '' : 's'} ready to push`
            : ' · Review changes and push when ready'}
        </span>
        <button
          type="button"
          className="g-btn-primary"
          disabled={busy}
          onClick={async () => {
            setBusy(true);
            patchWorkbenchState({ postPullReady: null });
            try {
              await rpc('diff.push', { repoPath: postPull.repoPath });
              notify('info', 'Push succeeded');
              onRefresh();
            } catch (err) {
              if (!openRecoveryForError(err, postPull.repoPath)) {
                notify('error', 'Push failed', err instanceof Error ? err.message : String(err), {
                  repoPath: postPull.repoPath,
                  ...(postPull.branch ? { currentBranch: postPull.branch } : {}),
                });
              }
              onRefresh();
            } finally {
              setBusy(false);
            }
          }}
        >
          Push to {postPull.destination}
        </button>
        <button
          type="button"
          className="g-icon-btn"
          aria-label="Dismiss push prompt"
          onClick={() => patchWorkbenchState({ postPullReady: null })}
        >
          <CloseIcon size={10} />
        </button>
      </div>
    );
  }

  return null;
}

export function RecoveryDialog({ onRefresh }: { onRefresh: () => void }) {
  const recovery = useWorkbenchSlice('recoveryDialog');
  const repoName = useWorkbenchSlice('repoName');
  const hostName = useWorkbenchSlice('hostName');
  const hostId = useWorkbenchSlice('hostId');

  const actions = recovery?.diagnosis.actions ?? [];
  const primaryOpts = actions.filter((a) => !a.secondary);
  const secondaryOpts = actions.filter((a) => a.secondary);

  const [selected, setSelected] = useState<string>('');
  const [detailsOpen, setDetailsOpen] = useState(false);
  const [busy, setBusy] = useState(false);

  useEffect(() => {
    if (!recovery?.open) return;
    const firstPrimary = (recovery.diagnosis.actions ?? []).find((a) => !a.secondary);
    setSelected(firstPrimary?.kind || '');
    setDetailsOpen(Boolean(recovery.diagnosis.expandDetail));
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === 'Escape') {
        e.preventDefault();
        patchWorkbenchState({ recoveryDialog: { ...recovery, open: false } });
      }
    };
    window.addEventListener('keydown', onKeyDown);
    return () => window.removeEventListener('keydown', onKeyDown);
  }, [recovery]);

  if (!recovery || !recovery.open) return null;

  const diag = recovery.diagnosis;
  const srcRef = diag.targetBranch || recovery.branch;
  const dstRef =
    (diag.targetRemote && (diag.targetRemoteRef || diag.targetBranch)
      ? `${diag.targetRemote}/${diag.targetRemoteRef || diag.targetBranch}`
      : '') || recovery.upstream;
  const chosenAction = primaryOpts.find((a) => a.kind === selected);

  function closeToStrip() {
    if (!recovery) return;
    patchWorkbenchState({ recoveryDialog: { ...recovery, open: false } });
  }

  async function runAction(action: GitErrorAction) {
    if (!recovery || busy) return;
    setBusy(true);
    try {
      await executeRecoveryAction(action, recovery.repoPath, recovery.branch, recovery.upstream, onRefresh);
    } finally {
      setBusy(false);
    }
  }

  return (
    <div
      className="g-modal-backdrop"
      role="dialog"
      aria-modal="true"
      aria-label={diag.summary}
      onClick={(e) => {
        if (e.target === e.currentTarget) closeToStrip();
      }}
    >
      <div className="g-modal" style={{ width: 520, maxWidth: 'calc(100vw - 32px)' }}>
        <div className="g-modal-header">
          <div style={{ display: 'flex', alignItems: 'center', gap: 8, minWidth: 0 }}>
            <WarnTriangleIcon size={14} />
            <strong className="g-truncate">{diag.summary}</strong>
            {repoName ? <span className="g-badge">{repoName}</span> : null}
          </div>
          <button type="button" className="g-icon-btn" aria-label="Close" onClick={closeToStrip}>
            <CloseIcon size={10} />
          </button>
        </div>

        <div className="g-modal-body" style={{ display: 'flex', flexDirection: 'column', gap: 12 }}>
          <div
            style={{
              padding: '10px 12px',
              borderRadius: 8,
              background: 'var(--g-bg-inset, rgba(127,127,127,0.08))',
              border: '1px solid var(--g-border-hair)',
              display: 'flex',
              flexDirection: 'column',
              gap: 5,
            }}
          >
            {hostId && hostId !== 'local' && hostName ? (
              <span className="g-badge g-badge--remote" style={{ alignSelf: 'flex-start' }}>
                {hostName}
              </span>
            ) : null}
            {srcRef ? (
              <div style={{ display: 'flex', alignItems: 'center', gap: 6, fontFamily: 'var(--g-font-mono)', fontSize: 12 }}>
                <BranchIcon size={12} />
                <strong>{dstRef ? `${srcRef} → ${dstRef}` : srcRef}</strong>
              </div>
            ) : null}
            {diag.hint ? <div style={{ fontSize: 12, color: 'var(--g-fg-2)' }}>{diag.hint}</div> : null}
          </div>

          {primaryOpts.length >= 2 ? (
            <div role="radiogroup" style={{ display: 'flex', flexDirection: 'column', gap: 6 }}>
              {primaryOpts.map((opt) => {
                const active = selected === opt.kind;
                return (
                  <button
                    key={opt.kind}
                    type="button"
                    role="radio"
                    aria-checked={active}
                    onClick={() => setSelected(opt.kind)}
                    style={{
                      textAlign: 'left',
                      padding: '9px 12px',
                      borderRadius: 8,
                      border: `1px solid ${active ? 'var(--g-pine, #14b8a6)' : 'var(--g-border-hair)'}`,
                      background: active ? 'rgba(20,184,166,0.12)' : 'transparent',
                      color: 'var(--g-fg-1)',
                      cursor: 'pointer',
                      display: 'flex',
                      flexDirection: 'column',
                      gap: 3,
                    }}
                  >
                    <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', gap: 8 }}>
                      <strong style={{ fontSize: 12.5 }}>{opt.label}</strong>
                      {opt.commandHint ? (
                        <span className="g-badge" style={{ fontFamily: 'var(--g-font-mono)', fontSize: 10.5 }}>
                          {opt.commandHint}
                        </span>
                      ) : null}
                    </div>
                    {opt.description ? (
                      <span style={{ fontSize: 11.5, color: 'var(--g-fg-2)' }}>{opt.description}</span>
                    ) : null}
                  </button>
                );
              })}
            </div>
          ) : primaryOpts.length === 1 && primaryOpts[0].description ? (
            <div style={{ fontSize: 12, color: 'var(--g-fg-2)' }}>{primaryOpts[0].description}</div>
          ) : null}

          {diag.detail ? (
            <div
              style={{
                borderRadius: 7,
                border: '1px solid var(--g-border-hair)',
                background: 'var(--g-bg-inset, rgba(127,127,127,0.08))',
                overflow: 'hidden',
              }}
            >
              <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', padding: '5px 10px' }}>
                <button
                  type="button"
                  className="g-btn-ghost"
                  style={{ fontSize: 11.5, padding: 0 }}
                  onClick={() => setDetailsOpen((v) => !v)}
                >
                  {detailsOpen ? '▾ Technical details' : '▸ Technical details'}
                </button>
                <button
                  type="button"
                  className="g-btn-secondary"
                  style={{ fontSize: 11, padding: '2px 8px' }}
                  onClick={() => copyText(diag.detail || diag.summary, 'diagnostics')}
                >
                  Copy
                </button>
              </div>
              {detailsOpen ? (
                <pre
                  style={{
                    margin: 0,
                    padding: '8px 10px',
                    borderTop: '1px solid var(--g-border-hair)',
                    fontSize: 11,
                    maxHeight: 150,
                    overflow: 'auto',
                    whiteSpace: 'pre-wrap',
                    wordBreak: 'break-word',
                  }}
                >
                  {diag.detail}
                </pre>
              ) : null}
            </div>
          ) : null}
        </div>

        <div className="g-modal-footer" style={{ display: 'flex', alignItems: 'center', gap: 8 }}>
          {secondaryOpts.map((sec) => (
            <button
              key={sec.kind}
              type="button"
              className="g-btn-ghost"
              disabled={busy}
              onClick={() => void runAction(sec)}
            >
              {sec.label}
            </button>
          ))}
          <span style={{ flex: 1 }} />
          <button type="button" className="g-btn-secondary" onClick={closeToStrip}>
            Cancel
          </button>
          {chosenAction ? (
            <button
              type="button"
              className="g-btn-primary"
              disabled={busy}
              onClick={() => void runAction(chosenAction)}
            >
              {chosenAction.label}
            </button>
          ) : null}
        </div>
      </div>
    </div>
  );
}
