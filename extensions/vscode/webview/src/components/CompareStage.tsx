import { useEffect, useState } from 'react';
import { CompareIcon } from '../icons/GroveIcons';
import { DiffLensRouter } from '../lenses/DiffLensRouter';
import {
  getWorkbenchState,
  patchWorkbenchState,
  updateDiffOptions,
  useEffectiveRepoPath,
  useWorkbenchSlice,
} from '../store/useWorkbenchStore';
import type { FileChange } from '../types';
import { isAbortError, notify, rpc } from '../vscodeApi';

export interface CompareStageProps {
  onRefresh: () => void;
  onReloadDiffOptions: (opts: { tableFormat?: string; tableKeyColumn?: string }) => void;
}

export function CompareStage({ onRefresh, onReloadDiffOptions }: CompareStageProps) {
  const repoPath = useEffectiveRepoPath();
  const compareA = useWorkbenchSlice('compareA');
  const compareB = useWorkbenchSlice('compareB');
  const selectedTarget = useWorkbenchSlice('selectedTarget');
  const diff = useWorkbenchSlice('diff');
  const diffLoading = useWorkbenchSlice('diffLoading');
  const diffEnhancing = useWorkbenchSlice('diffEnhancing');
  const diffError = useWorkbenchSlice('diffError');
  const diffOptions = useWorkbenchSlice('diffOptions');

  const [files, setFiles] = useState<FileChange[]>([]);
  const [loading, setLoading] = useState(false);

  const refA = compareA?.Hash ?? '';
  const refB = compareB?.Hash ?? '';

  useEffect(() => {
    if (!repoPath || !refA || !refB) {
      setFiles([]);
      return;
    }
    const ctrl = new AbortController();
    setLoading(true);
    rpc<{ files?: FileChange[] } | FileChange[]>(
      'diff.getRangeDiff',
      { repoPath, refA, refB },
      ctrl.signal,
    )
      .then((res) => {
        if (ctrl.signal.aborted || getWorkbenchState().mode !== 'compare') return;
        const list = Array.isArray(res) ? res : (res?.files ?? []);
        setFiles(list);
        const curTarget = getWorkbenchState().selectedTarget;
        if (
          curTarget?.refA === refA &&
          curTarget?.refB === refB &&
          list.some((f) => f.Path === curTarget.filePath)
        ) {
          return;
        }
        if (list.length > 0) {
          patchWorkbenchState({
            selectedTarget: { filePath: list[0].Path, refA, refB },
          });
        } else {
          patchWorkbenchState({ selectedTarget: null });
        }
      })
      .catch((err) => {
        if (!ctrl.signal.aborted && !isAbortError(err)) {
          notify('error', 'Range diff failed', err instanceof Error ? err.message : String(err));
        }
      })
      .finally(() => {
        if (!ctrl.signal.aborted) {
          setLoading(false);
        }
      });
    return () => ctrl.abort();
  }, [repoPath, refA, refB]);

  if (!compareA || !compareB) {
    return (
      <div className="g-empty">
        <strong>No comparison range selected</strong>
        <span>Shift/Cmd+Click two commits in All Commits to compare A ↔ B.</span>
        <button
          type="button"
          className="g-btn-primary"
          onClick={() => patchWorkbenchState({ mode: 'graph' })}
        >
          Open Commit Graph
        </button>
      </div>
    );
  }

  return (
    <div className="g-split-v">
      <div className="g-lens-bar">
        <div className="g-toolbar-group" style={{ gap: 8 }}>
          <CompareIcon size={12} />
          <span className="g-badge g-badge--pine g-mono">
            A: {compareA.ShortHash || compareA.Hash.slice(0, 7)}
          </span>
          <span style={{ color: 'var(--g-fg-3)' }}>↔</span>
          <span className="g-badge g-badge--move g-mono">
            B: {compareB.ShortHash || compareB.Hash.slice(0, 7)}
          </span>
          <span className="g-nums" style={{ fontSize: 11, color: 'var(--g-fg-2)' }}>
            {files.length} changed file{files.length === 1 ? '' : 's'}
          </span>
        </div>

        <div className="g-toolbar-group" style={{ gap: 6 }}>
          <button
            type="button"
            className="g-toolbar-btn"
            onClick={() =>
              patchWorkbenchState({
                compareA: compareB,
                compareB: compareA,
              })
            }
          >
            Swap A ↔ B
          </button>
          <button
            type="button"
            className="g-toolbar-btn"
            onClick={() => patchWorkbenchState({ mode: 'graph' })}
          >
            Back to Graph
          </button>
        </div>
      </div>

      <div className="g-split-h">
        <div className="g-files-pane" style={{ width: 230 }}>
          <div style={{ padding: '4px 8px', fontSize: 10.5, fontWeight: 600, color: 'var(--g-fg-3)' }}>
            RANGE FILES ({files.length})
          </div>
          <div style={{ flex: 1, overflowY: 'auto', padding: '0 4px 4px' }}>
            {loading ? (
              <div style={{ padding: 8, color: 'var(--g-fg-3)' }}>Loading range files...</div>
            ) : (
              files.map((f) => {
                const active =
                  selectedTarget?.filePath === f.Path &&
                  selectedTarget?.refA === refA &&
                  selectedTarget?.refB === refB;
                return (
                  <div
                    key={f.Path}
                    className={`g-tree-row ${active ? 'is-selected' : ''}`}
                    style={{ paddingLeft: 8 }}
                    onClick={() =>
                      patchWorkbenchState({
                        selectedTarget: { filePath: f.Path, refA, refB },
                      })
                    }
                  >
                    <span className="g-mono" style={{ width: 14, fontWeight: 700 }}>
                      {f.Status}
                    </span>
                    <span className="g-truncate" title={f.Path}>
                      {f.Path}
                    </span>
                  </div>
                );
              })
            )}
          </div>
        </div>

        <div className="g-diff-pane">
          <DiffLensRouter
            repoPath={repoPath}
            target={
              selectedTarget?.refA === refA && selectedTarget?.refB === refB
                ? selectedTarget
                : null
            }
            diff={diff}
            loading={diffLoading}
            enhancing={diffEnhancing}
            error={diffError}
            options={diffOptions}
            onUpdateOptions={updateDiffOptions}
            onReloadOptions={onReloadDiffOptions}
            onRefresh={onRefresh}
          />
        </div>
      </div>
    </div>
  );
}
