import type {
  GitErrorDiagnosis,
  HostToWebviewMessage,
  LensKind,
  QuickPickKind,
  SettingsTab,
  VSCodeHostAction,
  WebviewToHostMessage,
} from './types';

interface VsCodeApi {
  postMessage(message: WebviewToHostMessage): void;
  getState<T = unknown>(): T | undefined;
  setState<T = unknown>(state: T): void;
}

declare global {
  interface Window {
    acquireVsCodeApi?: () => VsCodeApi;
  }
}

type PendingRpc = {
  resolve: (value: unknown) => void;
  reject: (err: Error) => void;
  repoPath?: string;
  hostId?: string;
};

type CachedDiagnosis = {
  diagnosis: GitErrorDiagnosis;
  repoPath?: string;
  hostId?: string;
};

export class RpcError extends Error {
  readonly code?: number;
  readonly diagnosis?: GitErrorDiagnosis;

  constructor(message: string, code?: number, diagnosis?: GitErrorDiagnosis) {
    super(message);
    this.name = 'RpcError';
    this.code = code;
    this.diagnosis = diagnosis;
  }
}

type HostListener = (msg: HostToWebviewMessage) => void;

let cachedApi: VsCodeApi | null = null;
let listenerAttached = false;
let nextId = 1;

const pendingRpcs = new Map<string, PendingRpc>();
const recentDiagnoses = new Map<string, CachedDiagnosis>();
const pendingConfirms = new Map<string, (confirmed: boolean) => void>();

function extractDiagnosisFromRpcData(data: unknown): GitErrorDiagnosis | undefined {
  if (!data || typeof data !== 'object') return undefined;
  const diag = (data as { diagnosis?: unknown }).diagnosis;
  if (!diag || typeof diag !== 'object') return undefined;
  const rec = diag as Record<string, unknown>;
  if (typeof rec.summary !== 'string' || !rec.summary) return undefined;
  return diag as GitErrorDiagnosis;
}

function rememberDiagnosis(message: string, entry: CachedDiagnosis): void {
  if (!message) return;
  recentDiagnoses.delete(message);
  recentDiagnoses.set(message, entry);
  if (recentDiagnoses.size > 16) {
    const oldest = recentDiagnoses.keys().next().value;
    if (oldest !== undefined) recentDiagnoses.delete(oldest);
  }
}
const pendingFolderPicks = new Map<string, (paths: string[]) => void>();
const pendingHostActions = new Map<string, (res: { ok: boolean; error?: string }) => void>();
const hostListeners = new Set<HostListener>();

function createAbortError(): Error {
  const err = new Error('Request cancelled');
  err.name = 'AbortError';
  return err;
}

export function isAbortError(err: unknown): boolean {
  return err instanceof Error && err.name === 'AbortError';
}

function createDevMockApi(): VsCodeApi {
  let state: unknown;
  return {
    postMessage(msg) {
      if (msg.type === 'rpc') {
        queueMicrotask(() => {
          const result = handleDevMockRpc(msg.method, msg.params);
          window.dispatchEvent(
            new MessageEvent('message', {
              data: { type: 'rpcResult', id: msg.id, result } satisfies HostToWebviewMessage,
            }),
          );
        });
      } else if (msg.type === 'confirmAction') {
        queueMicrotask(() => {
          const confirmed =
            typeof window.confirm === 'function'
              ? window.confirm(`${msg.title}${msg.detail ? `\n\n${msg.detail}` : ''}`)
              : true;
          window.dispatchEvent(
            new MessageEvent('message', {
              data: {
                type: 'confirmResult',
                id: msg.id,
                confirmed,
              } satisfies HostToWebviewMessage,
            }),
          );
        });
      }
    },
    getState<T>() {
      return state as T | undefined;
    },
    setState<T>(next: T) {
      state = next;
    },
  };
}

function handleDevMockRpc(method: string, params?: Record<string, unknown>): unknown {
  switch (method) {
    case 'repo.loadSnapshot':
      return {
        Branches: [
          {
            Name: 'feature/mooneye',
            FullRef: 'refs/heads/feature/mooneye',
            Upstream: 'origin/feature/mooneye',
            IsCurrent: true,
            IsRemote: false,
            Ahead: 1,
            Behind: 0,
            HeadSHA: '5b25aae',
            LastCommit: 'Implement Plan C workbench layout',
          },
          {
            Name: 'develop',
            FullRef: 'refs/heads/develop',
            IsCurrent: false,
            IsRemote: false,
            Ahead: 0,
            Behind: 0,
            HeadSHA: '64e80ff',
            LastCommit: 'Merge release v0.4.0',
          },
          {
            Name: 'main',
            FullRef: 'refs/heads/main',
            IsCurrent: false,
            IsRemote: false,
            Ahead: 0,
            Behind: 0,
            HeadSHA: '64e80ff',
            LastCommit: 'Release v0.4.0',
          },
        ],
        Stashes: [],
        Tags: [],
        Commits: [],
        HasMore: false,
        Changes: [
          { Path: 'src/app.ts', Status: 'M', Staged: false, Additions: 12, Deletions: 4 },
          { Path: 'config/items.csv', Status: 'M', Staged: true, Additions: 3, Deletions: 1 },
        ],
        Operation: { Kind: '', InProgress: false, HasConflicts: false },
        Flow: {
          Initialized: true,
          ProductionBranch: 'main',
          DevelopBranch: 'develop',
          FeaturePrefix: 'feature/',
          ReleasePrefix: 'release/',
          HotfixPrefix: 'hotfix/',
          TagPrefix: 'v',
        },
        LFS: { Installed: true, Enabled: false, TotalFiles: 0, PointerCount: 0 },
      };
    case 'repo.loadTags':
      return [];
    case 'history.listCommits':
      return { commits: [], hasMore: false };
    case 'diff.getFile':
      return {
        Kind: 'text',
        Path: String(params?.filePath ?? ''),
        Hunks: [],
      };
    default:
      return {};
  }
}

export function getVsCodeApi(): VsCodeApi {
  if (!cachedApi) {
    cachedApi =
      typeof window !== 'undefined' && typeof window.acquireVsCodeApi === 'function'
        ? window.acquireVsCodeApi()
        : createDevMockApi();
  }
  ensureMessageListener();
  return cachedApi;
}

function handleWindowMessage(event: MessageEvent<HostToWebviewMessage>): void {
  const msg = event.data;
  if (!msg || typeof msg !== 'object' || typeof msg.type !== 'string') return;

  if (msg.type === 'rpcResult') {
    const pending = pendingRpcs.get(msg.id);
    if (pending) {
      pendingRpcs.delete(msg.id);
      if (msg.error) {
        const message = msg.error.message || `RPC error ${msg.error.code}`;
        const diagnosis = extractDiagnosisFromRpcData(msg.error.data);
        if (diagnosis) {
          rememberDiagnosis(message, {
            diagnosis,
            ...(pending.repoPath ? { repoPath: pending.repoPath } : {}),
            ...(pending.hostId ? { hostId: pending.hostId } : {}),
          });
        }
        pending.reject(new RpcError(message, msg.error.code, diagnosis));
      } else {
        pending.resolve(msg.result);
      }
    }
    return;
  }

  if (msg.type === 'confirmResult') {
    const resolve = pendingConfirms.get(msg.id);
    if (resolve) {
      pendingConfirms.delete(msg.id);
      resolve(msg.confirmed);
    }
    return;
  }

  if (msg.type === 'pickedFolders') {
    const resolve = pendingFolderPicks.get(msg.id);
    if (resolve) {
      pendingFolderPicks.delete(msg.id);
      resolve(Array.isArray(msg.paths) ? msg.paths : []);
    }
    return;
  }

  if (msg.type === 'hostActionResult') {
    const resolve = pendingHostActions.get(msg.id);
    if (resolve) {
      pendingHostActions.delete(msg.id);
      resolve({ ok: msg.ok, ...(msg.error ? { error: msg.error } : {}) });
    }
    return;
  }

  for (const listener of hostListeners) {
    listener(msg);
  }
}

function ensureMessageListener(): void {
  if (listenerAttached || typeof window === 'undefined') return;
  window.addEventListener('message', handleWindowMessage);
  listenerAttached = true;
}

export function postToHost(msg: WebviewToHostMessage): void {
  getVsCodeApi().postMessage(msg);
}

export function onHostMessage(listener: HostListener): () => void {
  ensureMessageListener();
  hostListeners.add(listener);
  return () => {
    hostListeners.delete(listener);
  };
}

export function sendReady(): void {
  postToHost({ type: 'ready' });
}

export function rpc<T = unknown>(
  method: string,
  params?: Record<string, unknown>,
  signal?: AbortSignal,
  onRequestId?: (id: string) => void,
): Promise<T> {
  if (signal?.aborted) {
    return Promise.reject(createAbortError());
  }

  const id = `rpc_${nextId++}`;
  onRequestId?.(id);
  return new Promise<T>((resolve, reject) => {
    const onAbort = () => {
      if (pendingRpcs.delete(id)) {
        postToHost({ type: 'cancelRpc', id });
        reject(createAbortError());
      }
    };

    if (signal) {
      signal.addEventListener('abort', onAbort, { once: true });
    }

    pendingRpcs.set(id, {
      repoPath: typeof params?.repoPath === 'string' ? params.repoPath : undefined,
      hostId: typeof params?.hostId === 'string' ? params.hostId : undefined,
      resolve: (value) => {
        if (signal) signal.removeEventListener('abort', onAbort);
        resolve(value as T);
      },
      reject: (err) => {
        if (signal) signal.removeEventListener('abort', onAbort);
        reject(err);
      },
    });

    postToHost({ type: 'rpc', id, method, params });
  });
}

export function confirmAction(
  title: string,
  confirmLabel: string,
  detail?: string,
): Promise<boolean> {
  const id = `confirm_${nextId++}`;
  return new Promise<boolean>((resolve) => {
    pendingConfirms.set(id, resolve);
    postToHost({ type: 'confirmAction', id, title, detail, confirmLabel });
  });
}

export function getBranchOpConflict(res: unknown): { detail?: string; files?: string[] } | null {
  if (!res || typeof res !== 'object') return null;
  const obj = res as {
    error?: string;
    HasConflicts?: boolean;
    ConflictFiles?: string[];
    result?: { HasConflicts?: boolean; ConflictFiles?: string[] };
  };
  const inner = obj.result ?? obj;
  if (!inner?.HasConflicts) return null;
  const files = Array.isArray(inner.ConflictFiles) ? inner.ConflictFiles : undefined;
  const detail =
    obj.error ||
    (files && files.length > 0
      ? `${files.length} conflicted file${files.length === 1 ? '' : 's'}`
      : undefined);
  return { detail, files };
}

export function openNativeDiff(args: {
  repoPath: string;
  filePath: string;
  status?: string;
  oldPath?: string;
  staged?: boolean;
  commitHash?: string;
  refA?: string;
  refB?: string;
}): void {
  postToHost({ type: 'openNativeDiff', ...args });
}

export function openWorkingFile(repoPath: string, filePath: string, line?: number): void {
  postToHost({ type: 'openWorkingFile', repoPath, filePath, line });
}

export function openMergeEditor(repoPath: string, filePath?: string): void {
  postToHost({ type: 'openMergeEditor', repoPath, filePath });
}

export function openQuickPick(kind: QuickPickKind): void {
  postToHost({ type: 'openQuickPick', kind });
}

export function popOutLens(args: {
  repoPath: string;
  filePath: string;
  kind: LensKind;
  staged?: boolean;
  commitHash?: string;
  refA?: string;
  refB?: string;
}): void {
  postToHost({ type: 'popOutLens', ...args });
}

export function copyText(text: string, label?: string): void {
  postToHost({ type: 'copyText', text, label });
}

export function setFileTreeMode(enabled: boolean): void {
  postToHost({ type: 'setFileTreeMode', enabled });
}

export function notify(
  level: 'info' | 'warn' | 'error',
  message: string,
  detail?: string,
  meta?: {
    diagnosis?: GitErrorDiagnosis;
    repoPath?: string;
    hostId?: string;
    currentBranch?: string;
  },
): void {
  const cached = level === 'error' && detail ? recentDiagnoses.get(detail) : undefined;
  const diagnosis = meta?.diagnosis ?? cached?.diagnosis;
  const repoPath = meta?.repoPath ?? cached?.repoPath;
  const hostId = meta?.hostId ?? cached?.hostId;
  postToHost({
    type: 'notify',
    level,
    message,
    detail,
    ...(diagnosis ? { diagnosis } : {}),
    ...(repoPath ? { repoPath } : {}),
    ...(hostId ? { hostId } : {}),
    ...(meta?.currentBranch ? { currentBranch: meta.currentBranch } : {}),
  });
}

export function pickWorkspaceFolders(): Promise<string[]> {
  const id = `pick_${nextId++}`;
  return new Promise<string[]>((resolve) => {
    pendingFolderPicks.set(id, resolve);
    postToHost({ type: 'pickWorkspaceFolders', id });
  });
}

export function openVSCodeAction(action: VSCodeHostAction, tab?: SettingsTab): void {
  postToHost({ type: 'openVSCodeAction', action, ...(tab ? { tab } : {}) });
}

export function runVSCodeAction(
  action: VSCodeHostAction,
  tab?: SettingsTab,
): Promise<{ ok: boolean; error?: string }> {
  const id = `action_${nextId++}`;
  return new Promise<{ ok: boolean; error?: string }>((resolve) => {
    pendingHostActions.set(id, resolve);
    postToHost({ type: 'openVSCodeAction', action, ...(tab ? { tab } : {}), id });
  });
}

// Test helper: resets singleton API cache between unit tests
export function __resetVsCodeApiForTests(): void {
  cachedApi = null;
  pendingRpcs.clear();
  recentDiagnoses.clear();
  pendingConfirms.clear();
  pendingFolderPicks.clear();
  pendingHostActions.clear();
  hostListeners.clear();
}
