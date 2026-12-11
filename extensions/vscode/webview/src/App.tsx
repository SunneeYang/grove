import { useCallback, useEffect, useRef, useState } from 'react';
import { AuthSettingsView } from './components/AuthSettingsView';
import { ChangesStage } from './components/ChangesStage';
import { CommitGraphStage } from './components/CommitGraphStage';
import { CompareStage } from './components/CompareStage';
import { ConflictBanner } from './components/ConflictBanner';
import { GitFlowDialog } from './components/GitFlowDialog';
import { HealthDialog } from './components/HealthDialog';
import { RepoNavigator } from './components/RepoNavigator';
import { TopToolbar } from './components/TopToolbar';
import { DiffLensRouter } from './lenses/DiffLensRouter';
import {
  getWorkbenchState,
  patchWorkbenchState,
  updateDiffOptions,
  useWorkbenchSlice,
} from './store/useWorkbenchStore';
import type {
  DiffTarget,
  FileDiff,
  InitMessage,
  RepoSnapshot,
  TagInfo,
} from './types';
import { isAbortError, onHostMessage, rpc, sendReady } from './vscodeApi';

export function App() {
  const init = useWorkbenchSlice('init');
  const repoPath = useWorkbenchSlice('repoPath');
  const mode = useWorkbenchSlice('mode');
  const railOpen = useWorkbenchSlice('railOpen');
  const selectedTarget = useWorkbenchSlice('selectedTarget');
  const diff = useWorkbenchSlice('diff');
  const diffLoading = useWorkbenchSlice('diffLoading');
  const diffError = useWorkbenchSlice('diffError');
  const diffOptions = useWorkbenchSlice('diffOptions');
  const authModalOpen = useWorkbenchSlice('authModalOpen');

  const [refreshTick, setRefreshTick] = useState(0);
  const [tableOpts, setTableOpts] = useState<{ tableFormat?: string; tableKeyColumn?: string }>({});
  const snapshotAbortRef = useRef<AbortController | null>(null);
  const diffAbortRef = useRef<AbortController | null>(null);

  const triggerRefresh = useCallback(() => {
    setRefreshTick((n) => n + 1);
  }, []);

  const applyInit = useCallback((msg: InitMessage) => {
    const target: DiffTarget | null = msg.filePath
      ? {
          filePath: msg.filePath,
          staged: msg.staged,
          commitHash: msg.commitHash,
          refA: msg.refA,
          refB: msg.refB,
        }
      : null;

    patchWorkbenchState({
      init: msg,
      repoPath: msg.repoPath,
      worktreePath: msg.worktreePath,
      repoName: msg.repoName,
      mode: msg.initialMode ?? 'changes',
      selectedTarget: target,
      selectedCommit: null,
      compareA: msg.refA ? { Hash: msg.refA, ShortHash: msg.refA.slice(0, 7), Author: '', Date: '', Subject: msg.refA } : null,
      compareB: msg.refB ? { Hash: msg.refB, ShortHash: msg.refB.slice(0, 7), Author: '', Date: '', Subject: msg.refB } : null,
      diff: null,
      diffError: null,
    });
  }, []);

  // Host <-> Webview lifecycle handshake
  useEffect(() => {
    const unsubscribe = onHostMessage((msg) => {
      switch (msg.type) {
        case 'init':
          applyInit(msg);
          break;
        case 'contextChanged': {
          patchWorkbenchState({
            repoPath: msg.repoPath,
            worktreePath: msg.worktreePath,
            repoName: msg.repoName,
            mode: msg.preferredMode ?? getWorkbenchState().mode,
            selectedTarget: null,
            selectedCommit: null,
            compareA: null,
            compareB: null,
            diff: null,
            diffError: null,
          });
          setRefreshTick((n) => n + 1);
          break;
        }
        case 'repoChanged': {
          const cur = getWorkbenchState().repoPath;
          if (!msg.path || !cur || msg.path === cur) {
            setRefreshTick((n) => n + 1);
          }
          break;
        }
        case 'batchProgress':
          patchWorkbenchState({ batchProgress: msg });
          break;
      }
    });

    sendReady();
    return unsubscribe;
  }, [applyInit]);

  // Load repository snapshot + tags for workbench view
  useEffect(() => {
    if (!init || init.view !== 'workbench' || !repoPath) return;
    snapshotAbortRef.current?.abort();
    const ctrl = new AbortController();
    snapshotAbortRef.current = ctrl;

    patchWorkbenchState({ snapshotLoading: true, snapshotError: null });
    rpc<RepoSnapshot>('repo.loadSnapshot', { repoPath }, ctrl.signal)
      .then((snap) => {
        const cur = getWorkbenchState();
        const changes = snap?.Changes ?? [];
        const patch: Parameters<typeof patchWorkbenchState>[0] = {
          snapshot: snap,
          snapshotLoading: false,
        };

        // Adaptive landing: if no explicit initialMode and clean repo on initial load, open All Commits
        if (!cur.snapshot && !init.initialMode && changes.length === 0) {
          patch.mode = 'graph';
        }

        // Auto-select first changed file when in Local Changes and none selected
        if (
          (patch.mode ?? cur.mode) === 'changes' &&
          changes.length > 0 &&
          (!cur.selectedTarget ||
            !changes.some(
              (c) =>
                c.Path === cur.selectedTarget?.filePath &&
                c.Staged === Boolean(cur.selectedTarget?.staged),
            ))
        ) {
          patch.selectedTarget = { filePath: changes[0].Path, staged: changes[0].Staged };
        }

        patchWorkbenchState(patch);
      })
      .catch((err) => {
        if (isAbortError(err)) return;
        patchWorkbenchState({
          snapshotLoading: false,
          snapshotError: err instanceof Error ? err.message : String(err),
        });
      });

    rpc<TagInfo[] | { tags?: TagInfo[] }>('repo.loadTags', { repoPath }, ctrl.signal)
      .then((res) => {
        const loadedTags = Array.isArray(res) ? res : (res?.tags ?? []);
        patchWorkbenchState({ tags: loadedTags });
      })
      .catch(() => {
        // Tags load on background lane; failures are non-fatal.
      });

    return () => ctrl.abort();
  }, [init?.view, repoPath, refreshTick]);

  // Load selected file diff (works for both Workbench and standalone Lens views)
  useEffect(() => {
    if (!init || init.view === 'auth' || !repoPath || !selectedTarget?.filePath) return;

    diffAbortRef.current?.abort();
    const ctrl = new AbortController();
    diffAbortRef.current = ctrl;

    const kind = selectedTarget.stashRef
      ? 'stash'
      : selectedTarget.refA && selectedTarget.refB
        ? 'range'
        : selectedTarget.commitHash
          ? 'commit'
          : 'working';

    patchWorkbenchState({ diffLoading: true, diffError: null });
    rpc<FileDiff | { diff?: FileDiff }>(
      'diff.getFile',
      {
        repoPath,
        path: selectedTarget.filePath,
        kind,
        staged: selectedTarget.staged,
        commitHash: selectedTarget.commitHash,
        refA: selectedTarget.refA,
        refB: selectedTarget.refB,
        stashRef: selectedTarget.stashRef,
        ignoreWhitespace: diffOptions.ignoreWhitespace,
        contextLines: diffOptions.fullFile ? 999999 : diffOptions.contextLines,
        highlight: true,
        format: tableOpts.tableFormat,
        keys: tableOpts.tableKeyColumn ? [tableOpts.tableKeyColumn] : undefined,
      },
      ctrl.signal,
    )
      .then((res) => {
        const fileDiff = res && 'diff' in res && res.diff ? res.diff : (res as FileDiff);
        patchWorkbenchState({ diff: fileDiff, diffLoading: false });
      })
      .catch((err) => {
        if (isAbortError(err)) return;
        patchWorkbenchState({
          diffLoading: false,
          diffError: err instanceof Error ? err.message : String(err),
        });
      });

    return () => ctrl.abort();
  }, [
    init?.view,
    repoPath,
    selectedTarget?.filePath,
    selectedTarget?.staged,
    selectedTarget?.commitHash,
    selectedTarget?.refA,
    selectedTarget?.refB,
    diffOptions.ignoreWhitespace,
    diffOptions.contextLines,
    diffOptions.fullFile,
    tableOpts.tableFormat,
    tableOpts.tableKeyColumn,
    refreshTick,
  ]);

  if (!init) {
    return (
      <div className="g-shell">
        <div className="g-empty">Connecting to Grove extension host...</div>
      </div>
    );
  }

  if (init.view === 'auth') {
    return (
      <div className="g-shell" data-view="auth">
        <AuthSettingsView />
      </div>
    );
  }

  if (init.view === 'tableLens' || init.view === 'imageLens' || init.view === 'semanticLens') {
    return (
      <div className="g-shell" data-view={init.view}>
        <DiffLensRouter
          standalone
          repoPath={repoPath}
          target={selectedTarget}
          diff={diff}
          loading={diffLoading}
          error={diffError}
          options={diffOptions}
          onUpdateOptions={updateDiffOptions}
          onReloadOptions={setTableOpts}
          onRefresh={triggerRefresh}
        />
      </div>
    );
  }

  return (
    <div className="g-shell" data-view="workbench">
      <TopToolbar onRefresh={triggerRefresh} />
      <ConflictBanner onRefresh={triggerRefresh} />

      <div className="g-body">
        {railOpen ? <RepoNavigator onRefresh={triggerRefresh} /> : null}

        <main className="g-stage" aria-label="Main Stage">
          {mode === 'changes' ? (
            <ChangesStage onRefresh={triggerRefresh} onReloadDiffOptions={setTableOpts} />
          ) : mode === 'graph' ? (
            <CommitGraphStage onRefresh={triggerRefresh} onReloadDiffOptions={setTableOpts} />
          ) : (
            <CompareStage onRefresh={triggerRefresh} onReloadDiffOptions={setTableOpts} />
          )}
        </main>
      </div>

      <GitFlowDialog onRefresh={triggerRefresh} />
      <HealthDialog />

      {authModalOpen ? (
        <div
          className="g-backdrop"
          role="dialog"
          aria-modal="true"
          onClick={() => patchWorkbenchState({ authModalOpen: false })}
        >
          <div
            className="g-modal"
            style={{ maxWidth: 740, height: '85vh' }}
            onClick={(e) => e.stopPropagation()}
          >
            <AuthSettingsView onClose={() => patchWorkbenchState({ authModalOpen: false })} />
          </div>
        </div>
      ) : null}
    </div>
  );
}
