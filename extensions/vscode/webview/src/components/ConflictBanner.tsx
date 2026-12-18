import { useEffect, useState } from 'react';
import { CheckIcon, WarnTriangleIcon } from '../icons/GroveIcons';
import {
  isWorkingTreeTarget,
  patchWorkbenchState,
  useEffectiveRepoPath,
  useWorkbenchSlice,
} from '../store/useWorkbenchStore';
import type { RepoOperationKind } from '../types';
import { getBranchOpConflict, notify, rpc } from '../vscodeApi';

export interface ConflictBannerProps {
  onRefresh: () => void;
}

function operationDisplayName(kind: RepoOperationKind | undefined): { title: string; lower: string } {
  switch (kind) {
    case 'rebase':
      return { title: 'Rebase', lower: 'rebase' };
    case 'cherry-pick':
      return { title: 'Cherry-pick', lower: 'cherry-pick' };
    case 'revert':
      return { title: 'Revert', lower: 'revert' };
    default:
      return { title: 'Merge', lower: 'merge' };
  }
}

type BannerConfirmState = {
  kind: 'abort' | 'skip';
  boundRepoPath: string;
  boundOpKind: RepoOperationKind;
  boundCurrentSHA: string;
  title: string;
  target: string;
  detail: string;
  confirmLabel: string;
};

export function ConflictBanner({ onRefresh }: ConflictBannerProps) {
  const repoPath = useEffectiveRepoPath();
  const snapshot = useWorkbenchSlice('snapshot');
  const mode = useWorkbenchSlice('mode');
  const selectedTarget = useWorkbenchSlice('selectedTarget');
  const [busy, setBusy] = useState<'continue' | 'skip' | 'abort' | null>(null);
  const [confirmDlg, setConfirmDlg] = useState<BannerConfirmState | null>(null);

  const op = snapshot?.Operation;
  const opKind = op?.Kind ?? '';
  const opInProgress = Boolean(op?.InProgress);
  const currentSHA = op?.CurrentSHA ?? '';

  // Auto-close banner confirmation modal on operation / repo / SHA drift.
  useEffect(() => {
    if (!confirmDlg) return;
    if (
      !opInProgress ||
      confirmDlg.boundRepoPath !== repoPath ||
      confirmDlg.boundOpKind !== opKind ||
      confirmDlg.boundCurrentSHA !== currentSHA
    ) {
      setConfirmDlg(null);
    }
  }, [confirmDlg, opInProgress, repoPath, opKind, currentSHA]);

  if (!op || (!op.InProgress && !op.HasConflicts)) return null;

  const progress = snapshot?.Progress;
  const conflicts = op.ConflictFiles ?? [];
  const hasConflicts = Boolean(op.HasConflicts || conflicts.length > 0);
  const ready = op.InProgress && !hasConflicts;
  const { title: opTitle, lower: opLower } = operationDisplayName(op.Kind);
  const canSkip =
    op.InProgress && (op.Kind === 'rebase' || op.Kind === 'cherry-pick' || op.Kind === 'revert');
  const activeConflictFile =
    isWorkingTreeTarget(selectedTarget) && conflicts.includes(selectedTarget.filePath)
      ? selectedTarget.filePath
      : conflicts[0];

  const bannerVariant = ready
    ? 'g-conflict-banner--ready'
    : op.InProgress
      ? 'g-conflict-banner--blocked'
      : 'g-conflict-banner--noop';

  async function handleContinue() {
    if (busy !== null || hasConflicts || !op?.InProgress) return;
    setBusy('continue');
    try {
      const res = await rpc('branch.continueOp', { repoPath });
      const conflict = getBranchOpConflict(res);
      if (conflict) {
        notify('warn', `Continue ${op?.Kind || 'operation'} paused with merge conflicts`, conflict.detail);
      } else {
        notify('info', `Continued ${op?.Kind || 'operation'}`);
      }
      onRefresh();
    } catch (err) {
      notify('error', 'Continue failed', err instanceof Error ? err.message : String(err));
      onRefresh();
    } finally {
      setBusy(null);
    }
  }

  async function executeSkip() {
    setBusy('skip');
    try {
      const res = await rpc('branch.skipOp', { repoPath });
      const conflict = getBranchOpConflict(res);
      if (conflict) {
        notify('warn', `Skip ${op?.Kind || 'operation'} paused with merge conflicts`, conflict.detail);
      } else {
        notify('info', `Skipped ${op?.Kind || 'operation'} commit`);
      }
      onRefresh();
    } catch (err) {
      notify('error', 'Skip failed', err instanceof Error ? err.message : String(err));
      onRefresh();
    } finally {
      setBusy(null);
    }
  }

  async function executeAbort() {
    setBusy('abort');
    try {
      await rpc('branch.abortOp', { repoPath });
      notify('info', `Aborted ${op?.Kind || 'operation'}`);
      onRefresh();
    } catch (err) {
      notify('error', 'Abort failed', err instanceof Error ? err.message : String(err));
      onRefresh();
    } finally {
      setBusy(null);
    }
  }

  function requestAbort() {
    setConfirmDlg({
      kind: 'abort',
      boundRepoPath: repoPath,
      boundOpKind: opKind,
      boundCurrentSHA: currentSHA,
      title: `Abort ${opTitle}?`,
      target: currentSHA
        ? `${opTitle} at ${currentSHA}${op?.CurrentSubject ? ` · ${op.CurrentSubject}` : ''}`
        : `${opTitle} in progress`,
      detail: `Restores the repository to its pre-${opLower} state. Unresolved conflict edits may be lost.`,
      confirmLabel: `Abort ${opTitle}`,
    });
  }

  function requestSkip() {
    setConfirmDlg({
      kind: 'skip',
      boundRepoPath: repoPath,
      boundOpKind: opKind,
      boundCurrentSHA: currentSHA,
      title: 'Skip Commit?',
      target: currentSHA
        ? `${currentSHA}${op?.CurrentSubject ? ` · ${op.CurrentSubject}` : ''}`
        : `Current ${opLower} commit`,
      detail: 'Drops this commit from the sequence and continues with the next step.',
      confirmLabel: 'Skip Commit',
    });
  }

  async function handleConfirm() {
    if (!confirmDlg) return;
    if (
      !opInProgress ||
      confirmDlg.boundRepoPath !== repoPath ||
      confirmDlg.boundOpKind !== opKind ||
      confirmDlg.boundCurrentSHA !== currentSHA
    ) {
      setConfirmDlg(null);
      return;
    }
    const kind = confirmDlg.kind;
    setConfirmDlg(null);
    if (kind === 'abort') {
      await executeAbort();
    } else {
      await executeSkip();
    }
  }

  const stepNum = progress?.Step ?? progress?.Current ?? 0;
  const stepTotal = progress?.Total ?? 0;

  return (
    <>
      <div className={`g-conflict-banner ${bannerVariant}`} role="alert">
        <div style={{ display: 'flex', alignItems: 'center', gap: 8, minWidth: 0, overflow: 'hidden' }}>
          {ready ? (
            <>
              <span style={{ color: 'var(--g-add)', display: 'inline-flex', flexShrink: 0 }}>
                <CheckIcon size={12} />
              </span>
              <strong style={{ fontSize: 11.5, color: 'var(--g-add)', flexShrink: 0 }}>
                Ready to continue
              </strong>
              <span className="g-mono" style={{ color: 'var(--g-fg-2)', flexShrink: 0 }}>
                {opTitle}
                {op.Kind === 'rebase' && stepNum > 0 && stepTotal >= stepNum
                  ? ` (${stepNum}/${stepTotal})`
                  : ''}
              </span>
            </>
          ) : op.InProgress ? (
            <>
              <span style={{ color: 'var(--g-mod)', display: 'inline-flex', flexShrink: 0 }}>
                <WarnTriangleIcon size={13} />
              </span>
              <strong style={{ fontSize: 11.5, flexShrink: 0 }}>{opTitle}</strong>
              {stepNum > 0 && stepTotal >= stepNum ? (
                <span className="g-mono" style={{ color: 'var(--g-fg-2)', flexShrink: 0 }}>
                  ({stepNum}/{stepTotal})
                </span>
              ) : null}
              <span className="g-badge g-badge--mod g-nums" style={{ flexShrink: 0 }}>
                {conflicts.length === 1
                  ? '1 file unresolved'
                  : conflicts.length > 1
                    ? `${conflicts.length} files unresolved`
                    : 'Unresolved conflicts'}
              </span>
            </>
          ) : (
            <>
              <span style={{ color: 'var(--g-mod)', display: 'inline-flex', flexShrink: 0 }}>
                <WarnTriangleIcon size={13} />
              </span>
              <strong style={{ fontSize: 11.5, flexShrink: 0 }}>Unresolved conflicts</strong>
              {conflicts.length > 0 ? (
                <span className="g-badge g-badge--mod g-nums" style={{ flexShrink: 0 }}>
                  {conflicts.length} {conflicts.length === 1 ? 'file' : 'files'}
                </span>
              ) : null}
              <span className="g-truncate" style={{ color: 'var(--g-fg-2)' }}>
                No operation in progress. Resolve files, then review staged changes.
              </span>
            </>
          )}

          {op.InProgress && (op.CurrentSHA || op.CurrentSubject) ? (
            <span
              className="g-truncate"
              style={{ display: 'inline-flex', alignItems: 'center', gap: 5, minWidth: 0, color: 'var(--g-fg-2)' }}
              title={[op.CurrentSHA, op.CurrentSubject].filter(Boolean).join(' · ')}
            >
              {op.CurrentSHA ? (
                <span className="g-mono" style={{ fontSize: 10.5, padding: '0 4px', borderRadius: 3, background: 'var(--g-bg-input)', flexShrink: 0 }}>
                  {op.CurrentSHA}
                </span>
              ) : null}
              {op.CurrentSubject ? <span className="g-truncate">{op.CurrentSubject}</span> : null}
            </span>
          ) : null}
        </div>

        <div className="g-toolbar-group" style={{ gap: 6, flexShrink: 0 }}>
          {mode !== 'changes' && hasConflicts ? (
            <button
              type="button"
              className="g-btn-primary"
              onClick={() =>
                patchWorkbenchState({
                  mode: 'changes',
                  ...(activeConflictFile
                    ? { selectedTarget: { filePath: activeConflictFile, staged: false } }
                    : {}),
                })
              }
            >
              View Conflicts
            </button>
          ) : null}
          {op.InProgress ? (
            <>
              <button
                type="button"
                className={ready ? 'g-btn-primary' : 'g-btn-secondary'}
                disabled={busy !== null || hasConflicts}
                title={hasConflicts ? 'Resolve all conflicts to continue' : `Continue ${opTitle}`}
                onClick={handleContinue}
              >
                {busy === 'continue' ? 'Continuing...' : ready ? `Continue ${opTitle}` : 'Continue'}
              </button>
              {canSkip ? (
                <button
                  type="button"
                  className="g-btn-secondary"
                  disabled={busy !== null}
                  title={
                    currentSHA
                      ? `Skip commit ${currentSHA} and continue`
                      : 'Skip current commit and continue'
                  }
                  onClick={requestSkip}
                >
                  {busy === 'skip' ? 'Skipping...' : 'Skip…'}
                </button>
              ) : null}
              <button
                type="button"
                className="g-btn-ghost-danger"
                disabled={busy !== null}
                onClick={requestAbort}
              >
                {busy === 'abort' ? 'Aborting...' : `Abort ${opLower}…`}
              </button>
            </>
          ) : null}
        </div>
      </div>

      {confirmDlg ? (
        <div
          className="g-conflict-modal-backdrop"
          role="dialog"
          aria-modal="true"
          aria-label={confirmDlg.title}
          onKeyDown={(e) => {
            if (e.key === 'Escape') {
              e.preventDefault();
              setConfirmDlg(null);
            }
          }}
        >
          <div className="g-conflict-modal">
            <div style={{ padding: '12px 16px', borderBottom: '1px solid var(--g-border)', display: 'flex', alignItems: 'center', gap: 8 }}>
              <span style={{ color: 'var(--g-danger)', display: 'inline-flex' }}>
                <WarnTriangleIcon size={14} />
              </span>
              <strong style={{ fontSize: 13 }}>{confirmDlg.title}</strong>
            </div>
            <div style={{ padding: '12px 16px', display: 'flex', flexDirection: 'column', gap: 8 }}>
              <div className="g-mono" style={{ padding: '8px 10px', borderRadius: 4, background: 'var(--g-bg-panel)', fontSize: 11.5 }}>
                {confirmDlg.target}
              </div>
              <p style={{ margin: 0, fontSize: 12, color: 'var(--g-fg-2)' }}>{confirmDlg.detail}</p>
            </div>
            <div style={{ padding: '10px 16px', borderTop: '1px solid var(--g-border)', display: 'flex', justifyContent: 'flex-end', gap: 8 }}>
              <button type="button" className="g-btn-secondary" autoFocus onClick={() => setConfirmDlg(null)}>
                Cancel
              </button>
              <button type="button" className="g-btn-danger" onClick={handleConfirm}>
                {confirmDlg.confirmLabel}
              </button>
            </div>
          </div>
        </div>
      ) : null}
    </>
  );
}
