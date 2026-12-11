import { ExternalIcon } from '../icons/GroveIcons';
import type { DiffTarget, DiffViewOptions, FileDiff, LensKind } from '../types';
import { openNativeDiff, popOutLens } from '../vscodeApi';
import { ImageLens } from './ImageLens';
import { LfsPointerCard } from './LfsPointerCard';
import { SemanticAstLens } from './SemanticAstLens';
import { TableLens } from './TableLens';

export interface DiffLensRouterProps {
  repoPath: string;
  target: DiffTarget | null;
  diff: FileDiff | null;
  loading: boolean;
  enhancing?: boolean;
  error: string | null;
  options: DiffViewOptions;
  onUpdateOptions: (partial: Partial<DiffViewOptions>) => void;
  onReloadOptions?: (opts: { tableFormat?: string; tableKeyColumn?: string }) => void;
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
  target,
  diff,
  loading,
  enhancing = false,
  error,
  options,
  onUpdateOptions,
  onReloadOptions,
  onRefresh,
  standalone = false,
}: DiffLensRouterProps) {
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

  return (
    <div style={{ flex: 1, minHeight: 0, display: 'flex', flexDirection: 'column' }}>
      {loading || enhancing ? <div className="g-phase2-bar" /> : null}
      {!standalone ? (
        <div
          className="g-subheader"
          style={{ background: 'var(--g-bg-panel)', padding: '0 10px' }}
        >
          <span className="g-mono g-truncate" style={{ fontSize: 11.5 }} title={target.filePath}>
            {target.filePath}
          </span>
          <div className="g-toolbar-group" style={{ gap: 4 }}>
            <button
              type="button"
              className="g-toolbar-btn"
              onClick={() =>
                openNativeDiff({
                  repoPath,
                  filePath: target.filePath,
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
          repoPath={repoPath}
          filePath={target.filePath}
          pointer={diff.LFS}
          onRefresh={onRefresh}
        />
      ) : kind === 'table' && diff.Table ? (
        <TableLens
          table={diff.Table}
          rawText={diff.Raw}
          filePath={target.filePath}
          enhancing={enhancing}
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
          options={options}
          onUpdateOptions={onUpdateOptions}
          onRefresh={onRefresh}
        />
      )}
    </div>
  );
}
