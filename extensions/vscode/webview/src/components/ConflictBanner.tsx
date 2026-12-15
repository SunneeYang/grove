import { useState } from 'react';
import { WarnTriangleIcon } from '../icons/GroveIcons';
import { useEffectiveRepoPath, useWorkbenchSlice } from '../store/useWorkbenchStore';
import { confirmAction, getBranchOpConflict, notify, openMergeEditor, rpc } from '../vscodeApi';

export interface ConflictBannerProps {
  onRefresh: () => void;
}

export function ConflictBanner({ onRefresh }: ConflictBannerProps) {
  const repoPath = useEffectiveRepoPath();
  const snapshot = useWorkbenchSlice('snapshot');
  const [busy, setBusy] = useState<'continue' | 'abort' | null>(null);

  const op = snapshot?.Operation;
  if (!op || !op.InProgress) return null;

  const progress = snapshot?.Progress;
  const conflicts = op.ConflictFiles ?? [];
  const opLabel = op.Kind ? op.Kind.toUpperCase() : 'OPERATION';

  async function handleContinue() {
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
    } finally {
      setBusy(null);
    }
  }

  async function handleAbort() {
    const ok = await confirmAction(
      `Abort in-progress ${op?.Kind || 'Git operation'}?`,
      'Abort',
      'Your repository will be restored to its pre-operation state.',
    );
    if (!ok) return;
    setBusy('abort');
    try {
      await rpc('branch.abortOp', { repoPath });
      notify('info', `Aborted ${op?.Kind || 'operation'}`);
      onRefresh();
    } catch (err) {
      notify('error', 'Abort failed', err instanceof Error ? err.message : String(err));
    } finally {
      setBusy(null);
    }
  }

  return (
    <div className="g-conflict-banner" role="alert">
      <div style={{ display: 'flex', alignItems: 'center', gap: 8, minWidth: 0 }}>
        <WarnTriangleIcon size={13} />
        <strong style={{ fontSize: 11.5 }}>{opLabel} in progress</strong>
        {progress && progress.Total ? (
          <span className="g-mono">
            ({progress.Step ?? progress.Current ?? 0}/{progress.Total})
          </span>
        ) : null}
        {conflicts.length > 0 ? (
          <span className="g-nums">
            · {conflicts.length} conflicted file{conflicts.length === 1 ? '' : 's'}
          </span>
        ) : null}
      </div>
      <div className="g-toolbar-group" style={{ gap: 6 }}>
        <button
          type="button"
          className="g-btn-secondary"
          onClick={() => openMergeEditor(repoPath, conflicts[0])}
        >
          Open Merge Editor
        </button>
        <button
          type="button"
          className="g-btn-primary"
          disabled={busy !== null}
          onClick={handleContinue}
        >
          {busy === 'continue' ? 'Continuing...' : 'Continue'}
        </button>
        <button
          type="button"
          className="g-btn-danger"
          disabled={busy !== null}
          onClick={handleAbort}
        >
          {busy === 'abort' ? 'Aborting...' : 'Abort'}
        </button>
      </div>
    </div>
  );
}
