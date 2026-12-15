import { ExternalIcon } from '../icons/GroveIcons';
import { makeDiffTargetKey, useWorkbenchSlice } from '../store/useWorkbenchStore';
import type { DiffTarget, DiffViewOptions, FileDiff, LensKind, TableReloadOptions } from '../types';
import { openNativeDiff, popOutLens } from '../vscodeApi';
import { ImageLens } from './ImageLens';
import { LfsPointerCard } from './LfsPointerCard';
import { SemanticAstLens } from './SemanticAstLens';
import { TableLens } from './TableLens';

export interface DiffLensRouterProps {
  repoPath: string;
  hostId?: string;
  target: DiffTarget | null;
  diff: FileDiff | null;
  loading: boolean;
  enhancing?: boolean;
  error: string | null;
  options: DiffViewOptions;
  tableOptions?: TableReloadOptions;
  rawLoading?: boolean;
  onUpdateOptions: (partial: Partial<DiffViewOptions>) => void;
  onReloadOptions?: (opts: TableReloadOptions) => void;
  onRefresh?: () => void;
  standalone?: boolean;
}

function detectLensKind(diff: FileDiff): LensKind {
  if (diff.Kind === 'table' || diff.Table) return 'table';
  if (diff.Kind === 'image' || diff.Image) return 'image';
  return 'semantic';
}

export function DiffLensRouter({
  repoPath,
  hostId: hostIdProp,
  target,
  diff,
  loading,
  enhancing = false,
  error,
  options,
  tableOptions,
  rawLoading = false,
  onUpdateOptions,
  onReloadOptions,
  onRefresh,
  standalone = false,
}: DiffLensRouterProps) {
  const storeHostId = useWorkbenchSlice('hostId');
  const hostId = hostIdProp ?? storeHostId;
  if (!target) {
    return (
      <div className="g-empty">
        <span>Select a file to inspect its diff.</span>
      </div>
    );
  }

  if (error) {
    return (
      <div className="g-empty">
        <strong>Could not load diff</strong>
        <span>{error}</span>
      </div>
    );
  }

  if (!diff && loading) {
    return (
      <div style={{ flex: 1, display: 'flex', flexDirection: 'column' }}>
        <div className="g-phase2-bar" />
        <div className="g-empty">Loading diff for {target.filePath}...</div>
      </div>
    );
  }

  if (!diff) {
    return <div className="g-empty">No diff available for {target.filePath}.</div>;
  }

  const kind = detectLensKind(diff);
  const targetKey = makeDiffTargetKey(hostId, repoPath, target);

  return (
    <div style={{ flex: 1, minHeight: 0, display: 'flex', flexDirection: 'column' }}>
      {loading || enhancing ? <div className="g-phase2-bar" /> : null}
      {!standalone ? (
        <div
          className="g-subheader g-diff-subheader"
          style={{ background: 'var(--g-bg-panel)' }}
        >
          <span
            className="g-mono g-truncate"
            style={{ fontSize: 11.5, minWidth: 0, flex: '1 1 80px' }}
            title={target.filePath}
          >
            {target.filePath}
          </span>
          <div className="g-toolbar-group" style={{ gap: 4, flexWrap: 'wrap', maxWidth: '100%' }}>
            <button
              type="button"
              className="g-toolbar-btn"
              onClick={() =>
                openNativeDiff({
                  repoPath,
                  filePath: target.filePath,
                  status: diff.Status,
                  oldPath: diff.OldPath,
                  staged: target.staged,
                  commitHash: target.commitHash,
                  refA: target.refA,
                  refB: target.refB,
                })
              }
            >
              <ExternalIcon size={11} />
              <span>Open in VS Code Diff</span>
            </button>
            <button
              type="button"
              className="g-toolbar-btn"
              onClick={() =>
                popOutLens({
                  repoPath,
                  filePath: target.filePath,
                  kind,
                  staged: target.staged,
                  commitHash: target.commitHash,
                  refA: target.refA,
                  refB: target.refB,
                })
              }
            >
              <span>Pop Out Tab</span>
            </button>
          </div>
        </div>
      ) : null}

      {diff.LFS ? (
        <LfsPointerCard
          key={`${repoPath}\0${target.filePath}`}
          repoPath={repoPath}
          filePath={target.filePath}
          pointer={diff.LFS}
          onRefresh={onRefresh}
        />
      ) : kind === 'table' && diff.Table ? (
        <TableLens
          key={targetKey}
          table={diff.Table}
          rawText={diff.Raw}
          isBinary={Boolean(diff.IsBinary)}
          rawLoading={rawLoading}
          filePath={target.filePath}
          enhancing={enhancing}
          tableOptions={tableOptions}
          onReloadOptions={onReloadOptions}
        />
      ) : kind === 'image' && diff.Image ? (
        <ImageLens repoPath={repoPath} target={target} image={diff.Image} />
      ) : (
        <SemanticAstLens
          repoPath={repoPath}
          target={target}
          diff={diff}
          enhancing={enhancing}
          standalone={standalone}
          options={options}
          onUpdateOptions={onUpdateOptions}
          onRefresh={onRefresh}
        />
      )}
    </div>
  );
}
