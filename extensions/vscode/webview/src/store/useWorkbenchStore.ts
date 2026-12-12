import { useSyncExternalStore } from 'react';
import type {
  ActiveGitFlow,
  BatchProgressMessage,
  CommitItem,
  DiffTarget,
  DiffViewOptions,
  FileDiff,
  GitFlowKind,
  HostKind,
  InitMessage,
  RepoSnapshot,
  TagInfo,
  WorkbenchMode,
} from '../types';
import { matchGitFlowBranch } from '../types';

export type GitFlowDialogState =
  | null
  | { mode: 'init' }
  | { mode: 'start'; kind: GitFlowKind }
  | { mode: 'finish'; kind: GitFlowKind; name: string; branch: string };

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
  selectedCommit: CommitItem | null;
  compareA: CommitItem | null;
  compareB: CommitItem | null;

  diff: FileDiff | null;
  diffLoading: boolean;
  diffEnhancing: boolean;
  diffError: string | null;
  diffOptions: DiffViewOptions;

  railOpen: boolean;
  gitFlowDialog: GitFlowDialogState;
  healthOpen: boolean;
  authModalOpen: boolean;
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
  gitFlowDialog: null,
  healthOpen: false,
  authModalOpen: false,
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

export function patchWorkbenchState(partial: Partial<WorkbenchState>): void {
  const changed: SliceKey[] = [];
  for (const key of Object.keys(partial) as SliceKey[]) {
    if (!Object.is(state[key], partial[key])) {
      changed.push(key);
    }
  }
  if (changed.length === 0) return;
  state = { ...state, ...partial };
  emit(changed);
}

export function updateDiffOptions(partial: Partial<DiffViewOptions>): void {
  patchWorkbenchState({
    diffOptions: { ...state.diffOptions, ...partial },
  });
}

export function resetWorkbenchStore(): void {
  state = { ...initialState, diffOptions: { ...initialState.diffOptions } };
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
