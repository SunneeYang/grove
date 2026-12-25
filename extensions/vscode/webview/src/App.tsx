import { useCallback, useEffect, useRef, useState } from 'react';
import { ChangesStage } from './components/ChangesStage';
import { CommitGraphStage } from './components/CommitGraphStage';
import { CompareStage } from './components/CompareStage';
import { ConflictBanner } from './components/ConflictBanner';
import { ControlSettingsPanel } from './components/ControlSettingsPanel';
import { GitFlowDialog } from './components/GitFlowDialog';
import { HealthDialog } from './components/HealthDialog';
import { MergeRebaseDialog } from './components/MergeRebaseDialog';
import { PushDialog } from './components/PushDialog';
import { RecoveryDialog, RecoveryStrip } from './components/RecoveryDialog';
import { RepoNavigator } from './components/RepoNavigator';
import { TopToolbar } from './components/TopToolbar';
import { GroveLogo, WarnTriangleIcon } from './icons/GroveIcons';
import { DiffLensRouter } from './lenses/DiffLensRouter';
import {
  emptyModeTargets,
  getWorkbenchState,
  hydratePaneSizes,
  isWorkingTreeTarget,
  makeContextKey,
  makeDiffTargetKey,
  normalizeRepoPath,
  patchWorkbenchState,
  updateDiffOptions,
  useWorkbenchSlice,
  type WorkbenchState,
} from './store/useWorkbenchStore';
import type {
  DiffTarget,
  FileDiff,
  InitMessage,
  RepoSnapshot,
  TableReloadOptions,
} from './types';
import { isAbortError, onHostMessage, openQuickPick, openVSCodeAction, rpc, sendReady } from './vscodeApi';

const REPO_CHANGED_DEBOUNCE_MS = 120;

const normalizePath = normalizeRepoPath;

export function App() {
  const init = useWorkbenchSlice('init');
  const repoPath = useWorkbenchSlice('repoPath');
  const worktreePath = useWorkbenchSlice('worktreePath');
  const hostId = useWorkbenchSlice('hostId');
  const mode = useWorkbenchSlice('mode');
  const railOpen = useWorkbenchSlice('railOpen');
  const snapshot = useWorkbenchSlice('snapshot');
  const snapshotContextKey = useWorkbenchSlice('snapshotContextKey');
  const snapshotLoading = useWorkbenchSlice('snapshotLoading');
  const snapshotError = useWorkbenchSlice('snapshotError');
  const selectedTarget = useWorkbenchSlice('selectedTarget');
  const diff = useWorkbenchSlice('diff');
  const diffLoading = useWorkbenchSlice('diffLoading');
  const diffEnhancing = useWorkbenchSlice('diffEnhancing');
  const diffError = useWorkbenchSlice('diffError');
  const diffOptions = useWorkbenchSlice('diffOptions');
  const needsOnboarding = useWorkbenchSlice('needsOnboarding');
  const hasRepos = useWorkbenchSlice('hasRepos');
  const configuredRoots = useWorkbenchSlice('configuredRoots');
  const workspaceFolders = useWorkbenchSlice('workspaceFolders');

  const effectivePath = worktreePath || repoPath;

  const [refreshTick, setRefreshTick] = useState(0);
  const tableOptsScope = makeDiffTargetKey(hostId, effectivePath, selectedTarget);
  const [tableOptsState, setTableOptsState] = useState<{
    scope: string;
    opts: TableReloadOptions;
  }>({ scope: '', opts: {} });
  const [rawFetchedScope, setRawFetchedScope] = useState('');
  const tableOpts: TableReloadOptions =
    tableOptsState.scope === tableOptsScope ? tableOptsState.opts : {};
  const wantFullFile = diffOptions.fullFile || Boolean(tableOpts.requestRaw);
  const tableRawLoading =
    Boolean(tableOpts.requestRaw) && !diff?.Raw && rawFetchedScope !== tableOptsScope;
  const setTableOpts = useCallback(
    (opts: TableReloadOptions) => {
      setTableOptsState({ scope: tableOptsScope, opts });
    },
    [tableOptsScope],
  );

  useEffect(() => {
    setTableOptsState((prev) =>
      prev.scope && prev.scope !== tableOptsScope ? { scope: '', opts: {} } : prev,
    );
    setRawFetchedScope((prev) => (prev && prev !== tableOptsScope ? '' : prev));
  }, [tableOptsScope]);
  const snapshotAbortRef = useRef<AbortController | null>(null);
  const diffAbortRef = useRef<AbortController | null>(null);
  const diffRequestIdRef = useRef<string | null>(null);
  const prevDiffTargetKeyRef = useRef<string>('');
  const refreshTickRef = useRef(0);
  const forceRefreshRef = useRef(false);
  const prefetchedKeyRef = useRef<string | null>(null);
  const repoChangedTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);

  refreshTickRef.current = refreshTick;

  const triggerRefresh = useCallback(() => {
    forceRefreshRef.current = true;
    setRefreshTick((n) => n + 1);
  }, []);

  const applySnapshot = useCallback((snap: RepoSnapshot, initMsg?: InitMessage | null) => {
    const cur = getWorkbenchState();
    const activeInit = initMsg ?? cur.init;
    const contextKey = initMsg
      ? makeContextKey(initMsg.hostId, initMsg.repoPath, initMsg.worktreePath)
      : makeContextKey(cur.hostId, cur.repoPath, cur.worktreePath);
    const changes = snap?.Changes ?? [];
    const patch: Partial<WorkbenchState> = {
      snapshot: snap,
      snapshotContextKey: contextKey,
      snapshotRevision: cur.snapshotRevision + 1,
      snapshotLoading: false,
      snapshotError: null,
    };

    if (snap?.Tags && snap.Tags.length > 0) {
      patch.tags = snap.Tags;
    }

    // Adaptive landing: if no explicit initialMode and clean repo on initial load, open All Commits
    if (!cur.snapshot && !activeInit?.initialMode && changes.length === 0) {
      patch.mode = 'graph';
    }

    // Validate or auto-select working-tree target when in Local Changes (never preserve version-scoped targets)
    const nextMode = patch.mode ?? cur.mode;
    if (nextMode === 'changes') {
      const curHost = cur.hostId || 'local';
      const curEff = normalizePath(cur.worktreePath || cur.repoPath);
      const targetContextMatches =
        cur.selectedTargetContext?.hostId === curHost &&
        cur.selectedTargetContext?.repoPath === curEff;
      const hasLiveWorkingTarget =
        isWorkingTreeTarget(cur.selectedTarget) &&
        targetContextMatches &&
        changes.some(
          (c) =>
            c.Path === cur.selectedTarget!.filePath &&
            c.Staged === Boolean(cur.selectedTarget!.staged),
        );

      if (!hasLiveWorkingTarget) {
        const saved = cur.selectedTargetsByMode.changes;
        const savedLive =
          saved &&
          saved.hostId === curHost &&
          saved.repoPath === curEff &&
          isWorkingTreeTarget(saved.target) &&
          changes.some(
            (c) =>
              c.Path === saved.target.filePath &&
              c.Staged === Boolean(saved.target.staged),
          )
            ? saved.target
            : null;
        if (savedLive) {
          patch.selectedTarget = savedLive;
        } else if (changes.length > 0) {
          patch.selectedTarget = { filePath: changes[0].Path, staged: changes[0].Staged };
        } else {
          patch.selectedTarget = null;
          patch.diff = null;
          patch.diffLoading = false;
          patch.diffEnhancing = false;
          patch.diffError = null;
        }
      }
    }

    patchWorkbenchState(patch);
  }, []);

  const applyInit = useCallback(
    (msg: InitMessage) => {
      const target: DiffTarget | null = msg.filePath
        ? {
            filePath: msg.filePath,
            staged: msg.staged,
            commitHash: msg.commitHash,
            refA: msg.refA,
            refB: msg.refB,
          }
        : null;

      const prev = getWorkbenchState();
      const needsInitialLoad =
        msg.view === 'workbench' &&
        !msg.initialSnapshot &&
        Boolean(msg.worktreePath || msg.repoPath);
      const sameWorkbenchTarget =
        needsInitialLoad &&
        prev.init?.view === msg.view &&
        (prev.hostId || 'local') === (msg.hostId || 'local') &&
        normalizePath(prev.repoPath) === normalizePath(msg.repoPath) &&
        normalizePath(prev.worktreePath) === normalizePath(msg.worktreePath);
      prevDiffTargetKeyRef.current = '';
      patchWorkbenchState({
        init: msg,
        repoPath: msg.repoPath,
        worktreePath: msg.worktreePath,
        repoName: msg.repoName,
        hostId: msg.hostId || 'local',
        hostName: msg.hostName || '',
        hostKind: msg.hostKind || 'local',
        mode: msg.initialMode ?? 'changes',
        ...(typeof msg.fileTreeMode === 'boolean' ? { fileTreeMode: msg.fileTreeMode } : {}),
        ...(typeof msg.stashSwitchReapply === 'boolean'
          ? { stashSwitchReapply: msg.stashSwitchReapply }
          : {}),
        ...(typeof msg.pushAllTags === 'boolean' ? { pushAllTags: msg.pushAllTags } : {}),
        snapshot: null,
        snapshotContextKey: null,
        snapshotLoading: needsInitialLoad,
        snapshotError: null,
        tags: [],
        selectedTarget: target,
        selectedTargetsByMode: emptyModeTargets(),
        selectedCommit: null,
        compareA: msg.refA
          ? { Hash: msg.refA, ShortHash: msg.refA.slice(0, 7), Author: '', Date: '', Subject: msg.refA }
          : null,
        compareB: msg.refB
          ? { Hash: msg.refB, ShortHash: msg.refB.slice(0, 7), Author: '', Date: '', Subject: msg.refB }
          : null,
        diff: null,
        diffLoading: false,
        diffEnhancing: false,
        diffError: null,
        gitFlowDialog: null,
        pushDialog: null,
        mergeRebaseDialog: null,
        needsOnboarding: Boolean(msg.needsOnboarding),
        hasRepos: Boolean(msg.hasRepos),
        ...(Array.isArray(msg.roots) ? { configuredRoots: msg.roots } : {}),
        workspaceFolders: Array.isArray(msg.workspaceFolders) ? msg.workspaceFolders : [],
      });

      if (msg.initialSnapshot) {
        const normEff = normalizePath(msg.worktreePath || msg.repoPath);
        prefetchedKeyRef.current = `${msg.view}|${msg.hostId || 'local'}|${normEff}|${refreshTickRef.current}`;
        applySnapshot(msg.initialSnapshot, msg);
      } else {
        prefetchedKeyRef.current = null;
        if (sameWorkbenchTarget) {
          setRefreshTick((n) => n + 1);
        }
      }
    },
    [applySnapshot],
  );

  // Host <-> Webview lifecycle handshake
  useEffect(() => {
    const unsubscribe = onHostMessage((msg) => {
      switch (msg.type) {
        case 'init':
          applyInit(msg);
          break;
        case 'snapshotPrefetched': {
          const cur = getWorkbenchState();
          const curHost = cur.hostId || 'local';
          const msgHost = msg.hostId || 'local';
          const curEff = normalizePath(cur.worktreePath || cur.repoPath);
          const curRepo = normalizePath(cur.repoPath);
          const msgEff = normalizePath(msg.worktreePath || msg.repoPath);
          const msgRepo = normalizePath(msg.repoPath);
          const matches =
            curHost === msgHost &&
            ((Boolean(msgEff) && (msgEff === curEff || msgEff === curRepo)) ||
              (Boolean(msgRepo) && (msgRepo === curEff || msgRepo === curRepo)));
          if (matches) {
            snapshotAbortRef.current?.abort();
            prefetchedKeyRef.current = `${cur.init?.view ?? ''}|${curHost}|${curEff}|${refreshTickRef.current}`;
            applySnapshot(msg.snapshot);
          }
          break;
        }
        case 'diffPreview': {
          if (msg.requestId && msg.requestId === diffRequestIdRef.current) {
            patchWorkbenchState({
              diff: msg.diff,
              diffLoading: false,
              diffEnhancing: true,
              diffError: null,
            });
          }
          break;
        }
        case 'contextChanged': {
          const cur = getWorkbenchState();
          const nextHostId = msg.hostId || 'local';
          const sameContext =
            (cur.hostId || 'local') === nextHostId &&
            normalizePath(msg.repoPath) === normalizePath(cur.repoPath) &&
            normalizePath(msg.worktreePath) === normalizePath(cur.worktreePath);
          if (sameContext) {
            patchWorkbenchState({
              repoName: msg.repoName || cur.repoName,
              hostName: msg.hostName ?? cur.hostName,
              hostKind: msg.hostKind ?? cur.hostKind,
              ...(msg.preferredMode ? { mode: msg.preferredMode } : {}),
            });
          } else {
            prevDiffTargetKeyRef.current = '';
            patchWorkbenchState({
              repoPath: msg.repoPath,
              worktreePath: msg.worktreePath,
              repoName: msg.repoName,
              hostId: nextHostId,
              hostName: msg.hostName || '',
              hostKind: msg.hostKind || 'local',
              mode: msg.preferredMode ?? cur.mode,
              snapshot: null,
              snapshotContextKey: null,
              snapshotLoading: Boolean(msg.worktreePath || msg.repoPath),
              snapshotError: null,
              tags: [],
              selectedTarget: null,
              selectedTargetsByMode: emptyModeTargets(),
              selectedCommit: null,
              compareA: null,
              compareB: null,
              diff: null,
              diffLoading: false,
              diffEnhancing: false,
              diffError: null,
              gitFlowDialog: null,
              pushDialog: null,
              recoveryDialog: null,
              postPullReady: null,
            });
          }
          setRefreshTick((n) => n + 1);
          break;
        }
        case 'onboardingStateChanged':
          patchWorkbenchState({
            needsOnboarding: msg.needsOnboarding,
            ...(typeof msg.hasRepos === 'boolean' ? { hasRepos: msg.hasRepos } : {}),
            ...(Array.isArray(msg.roots) ? { configuredRoots: msg.roots } : {}),
            ...(Array.isArray(msg.workspaceFolders) ? { workspaceFolders: msg.workspaceFolders } : {}),
          });
          break;
        case 'repoChanged': {
          const cur = getWorkbenchState();
          const curHost = cur.hostId || 'local';
          const msgHost = msg.hostId || 'local';
          const incoming = normalizePath(msg.path);
          const curRepo = normalizePath(cur.repoPath);
          const curWorktree = normalizePath(cur.worktreePath);
          const hostMatches = !msg.hostId || curHost === msgHost;
          if (
            hostMatches &&
            (!incoming ||
              (!curRepo && !curWorktree) ||
              incoming === curRepo ||
              incoming === curWorktree)
          ) {
            if (repoChangedTimerRef.current !== null) {
              clearTimeout(repoChangedTimerRef.current);
            }
            repoChangedTimerRef.current = setTimeout(() => {
              repoChangedTimerRef.current = null;
              setRefreshTick((n) => n + 1);
            }, REPO_CHANGED_DEBOUNCE_MS);
          }
          break;
        }
        case 'fileTreeModeChanged':
          patchWorkbenchState({ fileTreeMode: msg.enabled });
          break;
        case 'batchProgress':
          patchWorkbenchState({ batchProgress: msg });
          break;
      }
    });

    hydratePaneSizes();
    sendReady();
    return () => {
      if (repoChangedTimerRef.current !== null) {
        clearTimeout(repoChangedTimerRef.current);
        repoChangedTimerRef.current = null;
      }
      unsubscribe();
    };
  }, [applyInit, applySnapshot]);

  // Load repository snapshot for workbench view (tags are loaded from snapshot or lazily in RepoNavigator)
  useEffect(() => {
    if (!init || init.view !== 'workbench' || !effectivePath) return;

    const effectKey = `${init.view}|${hostId || 'local'}|${normalizePath(effectivePath)}|${refreshTick}`;
    if (prefetchedKeyRef.current === effectKey && !forceRefreshRef.current) {
      prefetchedKeyRef.current = null;
      return;
    }
    prefetchedKeyRef.current = null;

    const forceRefresh = forceRefreshRef.current;
    forceRefreshRef.current = false;

    snapshotAbortRef.current?.abort();
    const ctrl = new AbortController();
    snapshotAbortRef.current = ctrl;
    const reqContextKey = makeContextKey(hostId, repoPath, worktreePath);

    // SWR: only retain previous snapshot when it belongs to the same host and repo/worktree.
    const cur = getWorkbenchState();
    const hasSameRepoSnapshot = Boolean(cur.snapshot) && cur.snapshotContextKey === reqContextKey;
    patchWorkbenchState({
      ...(hasSameRepoSnapshot ? {} : { snapshot: null, snapshotContextKey: null }),
      snapshotLoading: !hasSameRepoSnapshot,
      snapshotError: null,
    });
    rpc<RepoSnapshot>(
      'repo.loadSnapshot',
      forceRefresh ? { repoPath: effectivePath, forceRefresh: true } : { repoPath: effectivePath },
      ctrl.signal,
    )
      .then((snap) => {
        if (ctrl.signal.aborted) return;
        const latest = getWorkbenchState();
        if (makeContextKey(latest.hostId, latest.repoPath, latest.worktreePath) !== reqContextKey) {
          return;
        }
        applySnapshot(snap);
      })
      .catch((err) => {
        if (ctrl.signal.aborted || isAbortError(err)) return;
        const latest = getWorkbenchState();
        if (makeContextKey(latest.hostId, latest.repoPath, latest.worktreePath) !== reqContextKey) {
          return;
        }
        const retainSnapshot =
          Boolean(latest.snapshot) && latest.snapshotContextKey === reqContextKey;
        patchWorkbenchState({
          ...(retainSnapshot ? {} : { snapshot: null, snapshotContextKey: null }),
          snapshotLoading: false,
          snapshotError: err instanceof Error ? err.message : String(err),
        });
      });

    return () => ctrl.abort();
  }, [init?.view, hostId, repoPath, worktreePath, effectivePath, refreshTick, applySnapshot]);

  // Load selected file diff (works for both Workbench and standalone Lens views)
  useEffect(() => {
    if (!init || init.view === 'auth' || init.view === 'remote' || !effectivePath) return;

    if (!selectedTarget?.filePath) {
      diffAbortRef.current?.abort();
      diffAbortRef.current = null;
      diffRequestIdRef.current = null;
      prevDiffTargetKeyRef.current = '';
      patchWorkbenchState({
        diff: null,
        diffLoading: false,
        diffEnhancing: false,
        diffError: null,
      });
      return;
    }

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

    const targetKey = makeDiffTargetKey(hostId, effectivePath, selectedTarget);
    const isSameTarget =
      targetKey === prevDiffTargetKeyRef.current && Boolean(getWorkbenchState().diff);
    prevDiffTargetKeyRef.current = targetKey;

    if (wantFullFile && !getWorkbenchState().diff?.Raw) {
      setRawFetchedScope((prev) => (prev === targetKey ? '' : prev));
    }

    if (isSameTarget) {
      patchWorkbenchState({
        diffLoading: Boolean(tableOpts.requestRaw) && !getWorkbenchState().diff?.Raw,
        diffEnhancing: false,
        diffError: null,
      });
    } else {
      patchWorkbenchState({ diff: null, diffLoading: true, diffEnhancing: false, diffError: null });
    }

    const matched =
      kind === 'working'
        ? getWorkbenchState().snapshot?.Changes?.find(
            (c) =>
              c.Path === selectedTarget.filePath &&
              c.Staged === Boolean(selectedTarget.staged),
          )
        : undefined;

    let reqId: string | null = null;
    rpc<FileDiff | { diff?: FileDiff }>(
      'diff.getFile',
      {
        repoPath: effectivePath,
        path: selectedTarget.filePath,
        ...(matched?.Status ? { status: matched.Status } : {}),
        ...(matched?.OldPath ? { oldPath: matched.OldPath } : {}),
        kind,
        staged: selectedTarget.staged,
        commitHash: selectedTarget.commitHash,
        refA: selectedTarget.refA,
        refB: selectedTarget.refB,
        stashRef: selectedTarget.stashRef,
        ignoreWhitespace: diffOptions.ignoreWhitespace,
        contextLines: diffOptions.fullFile ? 999999 : diffOptions.contextLines,
        fullFile: wantFullFile,
        highlight: true,
        format: tableOpts.tableFormat,
        keys: !tableOpts.alignByRow && tableOpts.tableKeyColumn ? [tableOpts.tableKeyColumn] : undefined,
        alignByRow: Boolean(tableOpts.alignByRow),
      },
      ctrl.signal,
      (id) => {
        reqId = id;
        diffRequestIdRef.current = id;
      },
    )
      .then((res) => {
        if (diffRequestIdRef.current === reqId) {
          diffRequestIdRef.current = null;
        }
        if (ctrl.signal.aborted) return;
        const fileDiff = res && 'diff' in res && res.diff ? res.diff : (res as FileDiff);
        if (wantFullFile) {
          setRawFetchedScope(targetKey);
        }
        patchWorkbenchState({ diff: fileDiff, diffLoading: false, diffEnhancing: false });
      })
      .catch((err) => {
        if (diffRequestIdRef.current === reqId) {
          diffRequestIdRef.current = null;
        }
        if (isAbortError(err)) return;
        if (wantFullFile) {
          setRawFetchedScope(targetKey);
        }
        patchWorkbenchState({
          diffLoading: false,
          diffEnhancing: false,
          diffError: err instanceof Error ? err.message : String(err),
        });
      });

    return () => {
      if (diffRequestIdRef.current === reqId) {
        diffRequestIdRef.current = null;
      }
      ctrl.abort();
    };
  }, [
    init?.view,
    hostId,
    effectivePath,
    selectedTarget?.filePath,
    selectedTarget?.staged,
    selectedTarget?.commitHash,
    selectedTarget?.refA,
    selectedTarget?.refB,
    selectedTarget?.stashRef,
    diffOptions.ignoreWhitespace,
    diffOptions.contextLines,
    diffOptions.fullFile,
    wantFullFile,
    tableOpts.tableFormat,
    tableOpts.tableKeyColumn,
    tableOpts.alignByRow,
    refreshTick,
  ]);

  if (!init) {
    return (
      <div className="g-shell">
        <div className="g-empty">Connecting to Grove extension host...</div>
      </div>
    );
  }

  if (init.view === 'settings') {
    return (
      <div className="g-shell" data-view="settings">
        <ControlSettingsPanel
          initialTab={init.settingsTab ?? 'hosts'}
          initialMode={init.settingsMode ?? 'settings'}
          initialAction={init.settingsAction}
          initialRoots={init.roots ?? configuredRoots}
          workspaceFolders={workspaceFolders}
        />
      </div>
    );
  }

  if (init.view === 'auth') {
    return (
      <div className="g-shell" data-view="auth">
        <ControlSettingsPanel
          initialTab="git"
          initialRoots={init.roots ?? configuredRoots}
          workspaceFolders={workspaceFolders}
        />
      </div>
    );
  }

  if (init.view === 'remote') {
    return (
      <div className="g-shell" data-view="remote">
        <ControlSettingsPanel
          initialTab="hosts"
          initialRoots={init.roots ?? configuredRoots}
          workspaceFolders={workspaceFolders}
        />
      </div>
    );
  }

  if (init.view === 'tableLens' || init.view === 'imageLens' || init.view === 'semanticLens') {
    return (
      <div className="g-shell" data-view={init.view}>
        <DiffLensRouter
          standalone
          repoPath={effectivePath}
          target={selectedTarget}
          diff={diff}
          loading={diffLoading}
          enhancing={diffEnhancing}
          error={diffError}
          options={diffOptions}
          tableOptions={tableOpts}
          rawLoading={tableRawLoading}
          onUpdateOptions={updateDiffOptions}
          onReloadOptions={setTableOpts}
          onRefresh={triggerRefresh}
        />
      </div>
    );
  }

  const currentContextKey = makeContextKey(hostId, repoPath, worktreePath);
  const hasCurrentSnapshot =
    Boolean(snapshot) && (!snapshotContextKey || snapshotContextKey === currentContextKey);

  return (
    <div className="g-shell" data-view="workbench">
      <TopToolbar onRefresh={triggerRefresh} />
      <ConflictBanner onRefresh={triggerRefresh} />
      <RecoveryStrip onRefresh={triggerRefresh} />
      {hasCurrentSnapshot && snapshotError ? (
        <div className="g-conflict-banner" role="alert">
          <div style={{ display: 'flex', alignItems: 'center', gap: 8, minWidth: 0 }}>
            <WarnTriangleIcon size={13} />
            <strong style={{ fontSize: 11.5, flexShrink: 0 }}>Showing stale data</strong>
            <span className="g-truncate" title={snapshotError}>
              Refresh failed: {snapshotError}
            </span>
          </div>
          <button type="button" className="g-btn-secondary" onClick={triggerRefresh}>
            Retry
          </button>
        </div>
      ) : null}

      <div className="g-body">
        {railOpen && effectivePath ? (
          <RepoNavigator key={currentContextKey} onRefresh={triggerRefresh} />
        ) : null}

        <main className="g-stage" aria-label="Main Stage">
          {(mode === 'changes' || mode === 'graph') && !hasCurrentSnapshot ? (
            snapshotError ? (
              <div className="g-empty" role="alert">
                <strong style={{ fontSize: 13 }}>Failed to load repository</strong>
                <span style={{ color: 'var(--g-fg-2)' }}>{snapshotError}</span>
                <button type="button" className="g-btn-primary" onClick={triggerRefresh}>
                  Retry
                </button>
              </div>
            ) : snapshotLoading ? (
              <div className="g-empty" role="status">
                <span>Loading repository...</span>
              </div>
            ) : needsOnboarding && !effectivePath ? (
              <div
                className="g-empty"
                role="status"
                style={{ gap: 12, maxWidth: 420, margin: '0 auto', textAlign: 'center' }}
              >
                <div className="g-logo-tile g-logo-tile--lg">
                  <GroveLogo size={22} />
                </div>
                <strong style={{ fontSize: 17, color: 'var(--g-fg-1)', letterSpacing: '-0.01em' }}>
                  Welcome to Grove
                </strong>
                <span style={{ color: 'var(--g-fg-2)', lineHeight: 1.5 }}>
                  Add local workspace folders or pair a remote computer to manage your repositories and worktrees here.
                </span>
                <div style={{ display: 'flex', gap: 8, flexWrap: 'wrap', justifyContent: 'center', marginTop: 4 }}>
                  <button
                    type="button"
                    className="g-btn-primary"
                    onClick={() => openVSCodeAction('openSetup')}
                  >
                    Open Grove Setup
                  </button>
                  <button
                    type="button"
                    className="g-btn-remote"
                    onClick={() => openVSCodeAction('addRemote')}
                  >
                    Pair Remote Computer
                  </button>
                </div>
              </div>
            ) : (
              <div className="g-empty" role="status" style={{ gap: 10, maxWidth: 380, margin: '0 auto', textAlign: 'center' }}>
                <span style={{ color: 'var(--g-fg-2)' }}>
                  {hasRepos
                    ? 'Select a repository from the Grove sidebar or quick switcher.'
                    : 'No Git repositories found in your configured workspace folders.'}
                </span>
                <div style={{ display: 'flex', gap: 8, flexWrap: 'wrap', justifyContent: 'center' }}>
                  {hasRepos ? (
                    <button
                      type="button"
                      className="g-btn-primary"
                      onClick={() => openQuickPick('repo')}
                    >
                      Switch Repository…
                    </button>
                  ) : null}
                  <button
                    type="button"
                    className="g-btn-secondary"
                    onClick={() => openVSCodeAction('openSettings')}
                  >
                    Open Grove Settings
                  </button>
                </div>
              </div>
            )
          ) : mode === 'changes' ? (
            <ChangesStage
              onRefresh={triggerRefresh}
              tableOptions={tableOpts}
              rawLoading={tableRawLoading}
              onReloadDiffOptions={setTableOpts}
            />
          ) : mode === 'graph' ? (
            <CommitGraphStage
              onRefresh={triggerRefresh}
              tableOptions={tableOpts}
              rawLoading={tableRawLoading}
              onReloadDiffOptions={setTableOpts}
            />
          ) : (
            <CompareStage
              onRefresh={triggerRefresh}
              tableOptions={tableOpts}
              rawLoading={tableRawLoading}
              onReloadDiffOptions={setTableOpts}
            />
          )}
        </main>
      </div>

      <GitFlowDialog onRefresh={triggerRefresh} />
      <PushDialog onRefresh={triggerRefresh} />
      <MergeRebaseDialog onRefresh={triggerRefresh} />
      <HealthDialog />
      <RecoveryDialog onRefresh={triggerRefresh} />
    </div>
  );
}
