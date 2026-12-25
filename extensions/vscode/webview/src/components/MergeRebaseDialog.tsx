import { useEffect, useRef, useState } from 'react';
import {
  BranchIcon,
  CloseIcon,
  MergeIcon,
  RebaseIcon,
} from '../icons/GroveIcons';
import {
  getWorkbenchState,
  makeContextKey,
  patchWorkbenchState,
  useEffectiveRepoPath,
  useWorkbenchSlice,
} from '../store/useWorkbenchStore';
import type { ConflictCheckResult, MergeStrategy } from '../types';
import { getBranchOpConflict, notify, rpc } from '../vscodeApi';
import { ConflictPreviewBanner } from './ConflictPreviewBanner';
import { openRecoveryForError } from './RecoveryDialog';
import { useDismiss, useFocusTrap } from './useDismiss';

export interface MergeRebaseDialogProps {
  onRefresh: () => void;
}

const MERGE_OPTIONS: Array<{
  mode: MergeStrategy;
  name: string;
  flag: string;
  desc: string;
}> = [
  {
    mode: 'default',
    name: 'Default',
    flag: 'git default',
    desc: "Follow Git's default merge behavior (fast-forward when allowed).",
  },
  {
    mode: 'no-ff',
    name: 'No Fast-Forward',
    flag: '--no-ff',
    desc: 'Always create a merge commit even when linear.',
  },
  {
    mode: 'ff-only',
    name: 'Fast-Forward Only',
    flag: '--ff-only',
    desc: 'Fast-forward only; abort if branches have diverged.',
  },
];

export function MergeRebaseDialog({ onRefresh }: MergeRebaseDialogProps) {
  const dialog = useWorkbenchSlice('mergeRebaseDialog');
  const hostId = useWorkbenchSlice('hostId');
  const repoPath = useEffectiveRepoPath();
  const snapshot = useWorkbenchSlice('snapshot');
  const dialogRef = useRef<HTMLDivElement>(null);

  const close = () => patchWorkbenchState({ mergeRebaseDialog: null });
  useDismiss(Boolean(dialog), close);
  useFocusTrap(Boolean(dialog), dialogRef);

  const [strategy, setStrategy] = useState<MergeStrategy>('default');
  const [checkLoading, setCheckLoading] = useState(false);
  const [checkResult, setCheckResult] = useState<ConflictCheckResult | null>(null);
  const [busy, setBusy] = useState(false);

  const currentBranchName = snapshot?.Branches?.find((b) => b.IsCurrent)?.Name ?? '';

  useEffect(() => {
    if (!dialog || !repoPath) return;
    setStrategy('default');
    setBusy(false);
    setCheckLoading(true);
    setCheckResult(null);

    let cancelled = false;
    rpc<ConflictCheckResult>('branch.checkConflicts', {
      repoPath,
      kind: dialog.mode,
      sourceRef: dialog.source,
      targetRef: dialog.target,
    })
      .then((res) => {
        if (!cancelled) {
          setCheckLoading(false);
          setCheckResult(res ?? null);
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
  }, [dialog, repoPath]);

  if (!dialog) return null;

  const isMerge = dialog.mode === 'merge';
  const originContextKey = makeContextKey(hostId, repoPath);
  const submitLabel = isMerge
    ? strategy === 'no-ff'
      ? 'Merge (--no-ff)'
      : strategy === 'ff-only'
        ? 'Fast-Forward'
        : 'Merge'
    : 'Rebase';

  async function handleSubmit() {
    if (!dialog || !repoPath || busy) return;
    const cur = getWorkbenchState();
    if (makeContextKey(cur.hostId, cur.repoPath, cur.worktreePath) !== originContextKey) {
      notify('warn', `Repository changed — cancelled ${dialog.mode}`);
      close();
      return;
    }
    setBusy(true);
    try {
      let method: string;
      let params: Record<string, unknown>;
      let opLabel: string;
      let opTargetDesc: string;

      if (dialog.mode === 'merge') {
        if (strategy === 'ff-only') {
          method = 'branch.fastForward';
          params = dialog.useExplicitTarget
            ? { repoPath, branch: dialog.target, target: dialog.source }
            : { repoPath, target: dialog.source };
          opLabel = 'Fast-Forward';
          opTargetDesc = dialog.useExplicitTarget
            ? `'${dialog.target}' to '${dialog.source}'`
            : `'${dialog.source}'`;
        } else {
          method = 'branch.merge';
          params = {
            repoPath,
            source: dialog.source,
            ...(dialog.useExplicitTarget ? { target: dialog.target } : {}),
            ...(strategy === 'no-ff' ? { noFF: true } : {}),
          };
          opLabel = 'Merge';
          opTargetDesc = dialog.useExplicitTarget
            ? `'${dialog.source}' into '${dialog.target}'`
            : `'${dialog.source}'`;
        }
      } else {
        method = 'branch.rebase';
        params = dialog.useExplicitTarget
          ? { repoPath, branch: dialog.source, onto: dialog.target }
          : { repoPath, onto: dialog.target };
        opLabel = 'Rebase';
        opTargetDesc = dialog.useExplicitTarget
          ? `'${dialog.source}' onto '${dialog.target}'`
          : `'${dialog.target}'`;
      }

      const res = await rpc(method, params);
      close();
      const conflict = getBranchOpConflict(res);
      if (conflict) {
        notify('warn', `${opLabel} ${opTargetDesc} paused with merge conflicts`, conflict.detail);
      } else {
        notify('info', `${opLabel} ${opTargetDesc} succeeded`);
      }
      onRefresh();
    } catch (err) {
      close();
      if (!openRecoveryForError(err, repoPath)) {
        notify(
          'error',
          `${isMerge ? 'Merge' : 'Rebase'} failed`,
          err instanceof Error ? err.message : String(err),
          { repoPath, currentBranch: currentBranchName },
        );
      }
      onRefresh();
    } finally {
      setBusy(false);
    }
  }

  return (
    <div
      ref={dialogRef}
      className="g-backdrop"
      role="dialog"
      aria-modal="true"
      aria-label={isMerge ? 'Merge' : 'Rebase'}
      onClick={(e) => {
        if (e.target === e.currentTarget) close();
      }}
    >
      <div className="g-modal g-push-modal" onClick={(e) => e.stopPropagation()}>
        <div className="g-push-header">
          <div className="g-push-icon">
            {isMerge ? <MergeIcon size={13} /> : <RebaseIcon size={13} />}
          </div>
          <div className="g-push-title-group">
            <div className="g-push-title">{isMerge ? 'Merge' : 'Rebase'}</div>
          </div>
          <button type="button" className="g-icon-btn" aria-label="Close" onClick={close}>
            <CloseIcon size={11} />
          </button>
        </div>

        <form
          onSubmit={(e) => {
            e.preventDefault();
            void handleSubmit();
          }}
        >
          <div className="g-push-body">
            <div className="g-push-route">
              <div className="g-push-row" style={{ cursor: 'default' }}>
                <span className="g-push-row-label">{isMerge ? 'Merge' : 'Rebase'}</span>
                <span className={`g-push-row-icon${!isMerge ? ' g-push-row-icon--accent' : ''}`}>
                  <BranchIcon size={12} />
                </span>
                <span className="g-push-row-value g-mono" title={dialog.source}>
                  {dialog.source}
                </span>
                {dialog.sourceIsRemote ? (
                  <span className="g-badge">remote</span>
                ) : dialog.source === currentBranchName ? (
                  <span className="g-badge g-badge--pine">current</span>
                ) : null}
              </div>

              <div className="g-push-divider" />

              <div className="g-push-row" style={{ cursor: 'default' }}>
                <span className="g-push-row-label">{isMerge ? 'Into' : 'Onto'}</span>
                <span className={`g-push-row-icon${isMerge ? ' g-push-row-icon--accent' : ''}`}>
                  <BranchIcon size={12} />
                </span>
                <span className="g-push-row-value g-mono" title={dialog.target}>
                  {dialog.target}
                </span>
                {dialog.targetIsRemote ? (
                  <span className="g-badge">remote</span>
                ) : dialog.target === currentBranchName ? (
                  <span className="g-badge g-badge--pine">current</span>
                ) : null}
              </div>
            </div>

            {isMerge ? (
              <div className="g-merge-radio-group" role="radiogroup" aria-label="Merge type">
                {MERGE_OPTIONS.map((opt) => {
                  const selected = strategy === opt.mode;
                  return (
                    <label
                      key={opt.mode}
                      className={`g-merge-radio${selected ? ' is-selected' : ''}`}
                    >
                      <span className="g-merge-radio-head">
                        <input
                          type="radio"
                          name="merge-strategy"
                          value={opt.mode}
                          checked={selected}
                          onChange={() => setStrategy(opt.mode)}
                        />
                        <strong style={{ fontSize: 12 }}>{opt.name}</strong>
                        <span className="g-badge g-mono" style={{ marginLeft: 'auto' }}>
                          {opt.flag}
                        </span>
                      </span>
                      <span className="g-merge-radio-desc">{opt.desc}</span>
                    </label>
                  );
                })}
              </div>
            ) : null}

            <ConflictPreviewBanner
              kind={dialog.mode}
              mergeStrategy={isMerge ? strategy : undefined}
              loading={checkLoading}
              result={checkResult}
            />
          </div>

          <div className="g-modal-footer g-push-footer">
            <button type="button" className="g-btn-secondary" onClick={close}>
              Cancel
            </button>
            <button type="submit" className="g-btn-primary" disabled={busy}>
              {busy ? (isMerge ? 'Merging…' : 'Rebasing…') : submitLabel}
            </button>
          </div>
        </form>
      </div>
    </div>
  );
}
