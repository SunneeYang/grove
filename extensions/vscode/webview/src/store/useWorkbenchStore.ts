import { useSyncExternalStore } from 'react';
import type {
  ActiveGitFlow,
  BatchProgressMessage,
  CommitItem,
  DiffTarget,
  DiffViewOptions,
  FileDiff,
  GitErrorDiagnosis,
  GitFlowKind,
  HostKind,
  InitMessage,
  RepoSnapshot,
  SettingsTab,
  TagInfo,
  WorkbenchMode,
} from '../types';
import { matchGitFlowBranch } from '../types';
import { getVsCodeApi, setFileTreeMode } from '../vscodeApi';

export interface PaneSizes {
  railWidth: number;
  changesFilesWidth: number;
  changesUnstagedRatio: number;
  graphTopRatio: number;
  graphFilesWidth: number;
  compareFilesWidth: number;
}

export const DEFAULT_PANE_SIZES: PaneSizes = {
  railWidth: 224,
  changesFilesWidth: 248,
  changesUnstagedRatio: 0.5,
  graphTopRatio: 0.52,
  graphFilesWidth: 224,
  compareFilesWidth: 230,
};

const PANE_BOUNDS: Record<keyof PaneSizes, [number, number]> = {
  railWidth: [80, 640],
  changesFilesWidth: [80, 640],
  changesUnstagedRatio: [0.05, 0.95],
  graphTopRatio: [0.05, 0.95],
  graphFilesWidth: [80, 640],
  compareFilesWidth: [80, 640],
};

function sanitizePaneSizes(raw: unknown): Partial<PaneSizes> {
  if (!raw || typeof raw !== 'object') return {};
  const src = raw as Record<string, unknown>;
  const out: Partial<PaneSizes> = {};
  for (const key of Object.keys(PANE_BOUNDS) as Array<keyof PaneSizes>) {
    const val = src[key];
    if (typeof val === 'number' && Number.isFinite(val)) {
      const [lo, hi] = PANE_BOUNDS[key];
      out[key] = Math.max(lo, Math.min(hi, val));
    }
  }
  return out;
}

export type GitFlowDialogState =
  | null
  | { mode: 'init' }
  | { mode: 'start'; kind: GitFlowKind }
  | { mode: 'finish'; kind: GitFlowKind; name: string; branch: string };

export type PushDialogState = null | { preferredBranch?: string };

export type MergeRebaseDialogState =
  | null
  | {
      mode: 'merge' | 'rebase';
      source: string;
      target: string;
      sourceIsRemote?: boolean;
      targetIsRemote?: boolean;
      useExplicitTarget?: boolean;
    };

export interface RecoveryDialogState {
  open: boolean;
  repoPath: string;
  branch: string;
  upstream: string;
  diagnosis: GitErrorDiagnosis;
}

export interface PostPullReadyState {
  repoPath: string;
  branch: string;
  destination: string;
}

export type SelectionContext = {
  hostId: string;
  repoPath: string;
};

export type SavedModeTarget = {
  target: DiffTarget;
  hostId: string;
  repoPath: string;
};

export function normalizeRepoPath(p?: string): string {
  return p ? p.replace(/\\/g, '/').replace(/\/+$/, '') : '';
}

export function makeContextKey(hostId?: string, repoPath?: string, worktreePath?: string): string {
  return `${hostId || 'local'}\0${normalizeRepoPath(worktreePath || repoPath)}`;
}

export function makeDiffTargetKey(
  hostId: string | undefined,
  repoPath: string | undefined,
  target: DiffTarget | null | undefined,
): string {
  return [
    hostId || 'local',
    normalizeRepoPath(repoPath),
    target?.filePath ?? '',
    target?.staged ? '1' : '0',
    target?.commitHash ?? '',
    target?.refA ?? '',
    target?.refB ?? '',
    target?.stashRef ?? '',
  ].join('\0');
}

export function isWorkingTreeTarget(target: DiffTarget | null | undefined): target is DiffTarget {
  return Boolean(
    target?.filePath &&
      !target.commitHash &&
      !target.refA &&
      !target.refB &&
      !target.stashRef,
  );
}

export function emptyModeTargets(): Record<WorkbenchMode, SavedModeTarget | null> {
  return { changes: null, graph: null, compare: null };
}

function isTargetValidForMode(
  mode: WorkbenchMode,
  target: DiffTarget | null | undefined,
): target is DiffTarget {
  if (!target?.filePath) return false;
  switch (mode) {
    case 'changes':
      return isWorkingTreeTarget(target);
    case 'graph':
      return Boolean(target.commitHash);
    case 'compare':
      return Boolean(target.refA && target.refB);
  }
}

export interface WorkbenchState {
  init: InitMessage | null;
  repoPath: string;
  worktreePath: string;
  repoName: string;
  hostId: string;
  hostName: string;
  hostKind: HostKind;
  mode: WorkbenchMode;

  snapshot: RepoSnapshot | null;
  snapshotContextKey: string | null;
  snapshotRevision: number;
  snapshotLoading: boolean;
  snapshotError: string | null;
  tags: TagInfo[];

  selectedTarget: DiffTarget | null;
  selectedTargetContext: SelectionContext | null;
  selectedTargetsByMode: Record<WorkbenchMode, SavedModeTarget | null>;
  selectedCommit: CommitItem | null;
  compareA: CommitItem | null;
  compareB: CommitItem | null;

  diff: FileDiff | null;
  diffLoading: boolean;
  diffEnhancing: boolean;
  diffError: string | null;
  diffOptions: DiffViewOptions;

  railOpen: boolean;
  fileTreeMode: boolean;
  stashSwitchReapply: boolean;
  pushAllTags: boolean;
  paneSizes: PaneSizes;
  gitFlowDialog: GitFlowDialogState;
  pushDialog: PushDialogState;
  mergeRebaseDialog: MergeRebaseDialogState;
  recoveryDialog: RecoveryDialogState | null;
  postPullReady: PostPullReadyState | null;
  healthOpen: boolean;
  authModalOpen: boolean;
  settingsTab: SettingsTab;
  needsOnboarding: boolean;
  hasRepos: boolean;
  configuredRoots?: string[];
  workspaceFolders: string[];
  batchProgress: BatchProgressMessage | null;
}

type SliceKey = keyof WorkbenchState;
type Listener = () => void;

const initialState: WorkbenchState = {
  init: null,
  repoPath: '',
  worktreePath: '',
  repoName: '',
  hostId: 'local',
  hostName: '',
  hostKind: 'local',
  mode: 'changes',

  snapshot: null,
  snapshotContextKey: null,
  snapshotRevision: 0,
  snapshotLoading: false,
  snapshotError: null,
  tags: [],

  selectedTarget: null,
  selectedTargetContext: null,
  selectedTargetsByMode: emptyModeTargets(),
  selectedCommit: null,
  compareA: null,
  compareB: null,

  diff: null,
  diffLoading: false,
  diffEnhancing: false,
  diffError: null,
  diffOptions: {
    ignoreWhitespace: false,
    showInvisibles: false,
    wordWrap: false,
    contextLines: 3,
    fullFile: false,
    sideBySide: false,
    hideFormatting: false,
    hideComments: false,
  },

  railOpen: true,
  fileTreeMode: true,
  stashSwitchReapply: true,
  pushAllTags: false,
  paneSizes: { ...DEFAULT_PANE_SIZES },
  gitFlowDialog: null,
  pushDialog: null,
  mergeRebaseDialog: null,
  recoveryDialog: null,
  postPullReady: null,
  healthOpen: false,
  authModalOpen: false,
  settingsTab: 'hosts',
  needsOnboarding: false,
  hasRepos: false,
  configuredRoots: undefined,
  workspaceFolders: [],
  batchProgress: null,
};

let state: WorkbenchState = { ...initialState };
const listenersByKey = new Map<SliceKey, Set<Listener>>();
const globalListeners = new Set<Listener>();

function emit(keys: SliceKey[]): void {
  const notified = new Set<Listener>();
  for (const key of keys) {
    const set = listenersByKey.get(key);
    if (!set) continue;
    for (const l of set) {
      if (!notified.has(l)) {
        notified.add(l);
        l();
      }
    }
  }
  for (const l of globalListeners) {
    if (!notified.has(l)) {
      notified.add(l);
      l();
    }
  }
}

export function getWorkbenchState(): WorkbenchState {
  return state;
}

function resolveModeTarget(
  nextMode: WorkbenchMode,
  prevState: WorkbenchState,
  partial: Partial<WorkbenchState>,
  modeTargets: Record<WorkbenchMode, SavedModeTarget | null>,
  hostId: string,
  repoPath: string,
): DiffTarget | null {
  const saved = modeTargets[nextMode];
  const savedMatchesContext = Boolean(
    saved && saved.hostId === hostId && saved.repoPath === repoPath,
  );

  if (nextMode === 'changes') {
    const changes = (partial.snapshot ?? prevState.snapshot)?.Changes ?? [];
    if (
      savedMatchesContext &&
      saved &&
      isWorkingTreeTarget(saved.target) &&
      changes.some(
        (c) =>
          c.Path === saved.target.filePath &&
          c.Staged === Boolean(saved.target.staged),
      )
    ) {
      return saved.target;
    }
    return changes.length > 0
      ? { filePath: changes[0].Path, staged: changes[0].Staged }
      : null;
  }

  if (nextMode === 'graph') {
    const commit =
      partial.selectedCommit !== undefined ? partial.selectedCommit : prevState.selectedCommit;
    if (
      savedMatchesContext &&
      saved &&
      saved.target.filePath &&
      saved.target.commitHash &&
      (!commit || saved.target.commitHash === commit.Hash)
    ) {
      return saved.target;
    }
    return null;
  }

  const refA =
    (partial.compareA !== undefined ? partial.compareA : prevState.compareA)?.Hash ?? '';
  const refB =
    (partial.compareB !== undefined ? partial.compareB : prevState.compareB)?.Hash ?? '';
  if (
    savedMatchesContext &&
    saved &&
    saved.target.filePath &&
    refA &&
    refB &&
    saved.target.refA === refA &&
    saved.target.refB === refB
  ) {
    return saved.target;
  }
  return null;
}

export function patchWorkbenchState(partial: Partial<WorkbenchState>): void {
  const prevHost = state.hostId || 'local';
  const prevEff = normalizeRepoPath(state.worktreePath || state.repoPath);
  const nextHost = (partial.hostId ?? state.hostId) || 'local';
  const nextEff = normalizeRepoPath(
    (partial.worktreePath ?? state.worktreePath) || (partial.repoPath ?? state.repoPath),
  );
  const contextChanged = nextHost !== prevHost || nextEff !== prevEff;

  const nextPartial: Partial<WorkbenchState> = { ...partial };
  const nextModeTargets = partial.selectedTargetsByMode
    ? { ...partial.selectedTargetsByMode }
    : contextChanged
      ? emptyModeTargets()
      : { ...state.selectedTargetsByMode };

  if (contextChanged && partial.selectedTargetsByMode === undefined) {
    nextPartial.selectedTargetsByMode = nextModeTargets;
  }
  if (contextChanged && partial.gitFlowDialog === undefined && state.gitFlowDialog !== null) {
    nextPartial.gitFlowDialog = null;
  }
  if (contextChanged && partial.mergeRebaseDialog === undefined && state.mergeRebaseDialog !== null) {
    nextPartial.mergeRebaseDialog = null;
  }

  if (partial.mode !== undefined && partial.mode !== state.mode) {
    // Persist the leaving mode's valid selection before switching.
    if (
      !contextChanged &&
      isTargetValidForMode(state.mode, state.selectedTarget) &&
      (!state.selectedTargetContext ||
        (state.selectedTargetContext.hostId === prevHost &&
          state.selectedTargetContext.repoPath === prevEff))
    ) {
      nextModeTargets[state.mode] = {
        target: state.selectedTarget,
        hostId: prevHost,
        repoPath: prevEff,
      };
      nextPartial.selectedTargetsByMode = nextModeTargets;
    }

    if (!contextChanged && partial.selectedTarget === undefined) {
      const restored = resolveModeTarget(
        partial.mode,
        state,
        nextPartial,
        nextModeTargets,
        nextHost,
        nextEff,
      );
      nextPartial.selectedTarget = restored;
      nextPartial.selectedTargetContext = restored
        ? { hostId: nextHost, repoPath: nextEff }
        : null;
      if (isTargetValidForMode(partial.mode, restored)) {
        nextModeTargets[partial.mode] = {
          target: restored,
          hostId: nextHost,
          repoPath: nextEff,
        };
        nextPartial.selectedTargetsByMode = nextModeTargets;
      }
      if (partial.diff === undefined) {
        nextPartial.diff = null;
        nextPartial.diffLoading = false;
        nextPartial.diffEnhancing = false;
        nextPartial.diffError = null;
      }
    }
  }

  if (partial.selectedTarget !== undefined) {
    const targetMode = partial.mode ?? state.mode;
    nextPartial.selectedTargetContext = partial.selectedTarget
      ? { hostId: nextHost, repoPath: nextEff }
      : null;
    if (partial.selectedTarget === null) {
      nextModeTargets[targetMode] = null;
      nextPartial.selectedTargetsByMode = nextModeTargets;
    } else if (isTargetValidForMode(targetMode, partial.selectedTarget)) {
      nextModeTargets[targetMode] = {
        target: partial.selectedTarget,
        hostId: nextHost,
        repoPath: nextEff,
      };
      nextPartial.selectedTargetsByMode = nextModeTargets;
    }
  }

  const changed: SliceKey[] = [];
  for (const key of Object.keys(nextPartial) as SliceKey[]) {
    if (!Object.is(state[key], nextPartial[key])) {
      changed.push(key);
    }
  }
  if (changed.length === 0) return;
  state = { ...state, ...nextPartial };
  emit(changed);
}

export function updateDiffOptions(partial: Partial<DiffViewOptions>): void {
  patchWorkbenchState({
    diffOptions: { ...state.diffOptions, ...partial },
  });
}

export function updateFileTreeMode(enabled: boolean): void {
  if (state.fileTreeMode === enabled) return;
  patchWorkbenchState({ fileTreeMode: enabled });
  setFileTreeMode(enabled);
}

export function hydratePaneSizes(): void {
  try {
    const saved = getVsCodeApi().getState<{ paneSizes?: unknown }>();
    const valid = sanitizePaneSizes(saved?.paneSizes);
    if (Object.keys(valid).length > 0) {
      patchWorkbenchState({ paneSizes: { ...state.paneSizes, ...valid } });
    }
  } catch {
    // Non-fatal if webview state storage is unavailable.
  }
}

export function updatePaneSizes(partial: Partial<PaneSizes>): void {
  const valid = sanitizePaneSizes(partial);
  if (Object.keys(valid).length === 0) return;
  const next = { ...state.paneSizes, ...valid };
  patchWorkbenchState({ paneSizes: next });
  try {
    const api = getVsCodeApi();
    const prev = api.getState<Record<string, unknown>>();
    api.setState({ ...(prev && typeof prev === 'object' ? prev : {}), paneSizes: next });
  } catch {
    // Non-fatal if webview state storage is unavailable.
  }
}

export function resetWorkbenchStore(): void {
  state = {
    ...initialState,
    selectedTargetsByMode: emptyModeTargets(),
    diffOptions: { ...initialState.diffOptions },
    paneSizes: { ...DEFAULT_PANE_SIZES },
  };
  emit(Object.keys(initialState) as SliceKey[]);
}

/** Subscribe to a single state slice without triggering re-renders on unrelated slices. */
export function useWorkbenchSlice<K extends SliceKey>(key: K): WorkbenchState[K] {
  return useSyncExternalStore(
    (listener) => {
      let set = listenersByKey.get(key);
      if (!set) {
        set = new Set();
        listenersByKey.set(key, set);
      }
      set.add(listener);
      return () => {
        set!.delete(listener);
      };
    },
    () => state[key],
  );
}

export function useEffectiveRepoPath(): string {
  const worktreePath = useWorkbenchSlice('worktreePath');
  const repoPath = useWorkbenchSlice('repoPath');
  return worktreePath || repoPath;
}

/** Derived helper: returns the active Git Flow branch info for the current branch if any. */
export function getActiveGitFlow(snapshot: RepoSnapshot | null): ActiveGitFlow | null {
  if (!snapshot) return null;
  const current = snapshot.Branches?.find((b) => b.IsCurrent && !b.IsRemote);
  if (snapshot.HasFlowBranch && snapshot.FlowKind && snapshot.FlowName) {
    return {
      kind: snapshot.FlowKind,
      name: snapshot.FlowName,
      branch: current?.Name ?? `${snapshot.FlowKind}/${snapshot.FlowName}`,
    };
  }
  if (!current) return null;
  return matchGitFlowBranch(snapshot.Flow, current.Name);
}

export function getCurrentBranch(snapshot: RepoSnapshot | null) {
  return snapshot?.Branches?.find((b) => b.IsCurrent && !b.IsRemote) ?? null;
}

export function hasFlowBranchActive(snapshot: RepoSnapshot | null): boolean {
  if (!snapshot) return false;
  return Boolean(snapshot.HasFlowBranch || getActiveGitFlow(snapshot));
}
