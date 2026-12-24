import { EventEmitter } from 'node:events';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type { ActiveRepoContext, FileDiff, RepoSnapshot } from '../shared/protocol.js';
import { JsonRpcClientError, type GroveSidecar } from '../src/sidecar.js';
import { openRemoteSSHTerminal, WorkbenchManager } from '../src/workbenchPanel.js';
import {
  commands,
  createdTerminals,
  createdWebviewPanels,
  resetCreatedTerminals,
  resetCreatedWebviewPanels,
  Uri,
  window as vscodeWindow,
  workspace as vscodeWorkspace,
} from './vscodeMock.js';

class FakeSidecar extends EventEmitter {
  tempMediaDir: string | undefined = '/tmp/grove-media';
  readonly requests: Array<{
    method: string;
    params?: Record<string, unknown>;
    options?: { id?: string | number; signal?: AbortSignal };
  }> = [];
  readonly cancelled: Array<string | number> = [];
  private handler: (
    method: string,
    params?: Record<string, unknown>,
    options?: { id?: string | number; signal?: AbortSignal },
  ) => Promise<unknown>;

  constructor(
    handler?: (
      method: string,
      params?: Record<string, unknown>,
      options?: { id?: string | number; signal?: AbortSignal },
    ) => Promise<unknown>,
  ) {
    super();
    this.handler = handler ?? (async () => ({}));
  }

  request<T = unknown>(
    method: string,
    params?: Record<string, unknown>,
    options?: { id?: string | number; signal?: AbortSignal },
  ): Promise<T> {
    this.requests.push({ method, params, options });
    return this.handler(method, params, options) as Promise<T>;
  }

  cancelRequest(id: number | string): void {
    this.cancelled.push(id);
  }
}

const repoA: ActiveRepoContext = {
  repoPath: '/work/repo-a',
  worktreePath: '/work/repo-a',
  repoName: 'repo-a',
};

const repoB: ActiveRepoContext = {
  repoPath: '/work/repo-b',
  worktreePath: '/work/repo-b',
  repoName: 'repo-b',
};

const sampleSnapshot: RepoSnapshot = {
  Branches: [],
  Stashes: [],
  Changes: [],
};

describe('WorkbenchManager perf & sync behaviors', () => {
  beforeEach(() => {
    resetCreatedWebviewPanels();
    resetCreatedTerminals();
  });

  afterEach(() => {
    vi.restoreAllMocks();
  });

  it('reveals without posting contextChanged when openWorkbench or syncContext targets the same repo', () => {
    const sidecar = new FakeSidecar();
    const manager = new WorkbenchManager(
      Uri.file('/ext') as unknown as import('vscode').Uri,
      sidecar as unknown as GroveSidecar,
      {
        onOpenQuickPick: async () => {},
        onOpenMergeEditor: async () => {},
        getActiveContext: () => repoA,
      },
    );

    manager.openWorkbench(repoA);
    expect(createdWebviewPanels).toHaveLength(1);
    const panel = createdWebviewPanels[0];

    // Re-opening same repo/worktree without initialMode must be a reveal-only no-op
    manager.openWorkbench(repoA);
    expect(panel.revealCount).toBe(1);
    expect(panel.webview.postedMessages).toEqual([]);

    // syncContext with same repo/worktree without preferredMode must also be a no-op
    manager.syncContext(repoA);
    expect(panel.webview.postedMessages).toEqual([]);

    // Switching to another repo posts contextChanged
    manager.syncContext(repoB);
    expect(panel.webview.postedMessages).toEqual([
      {
        type: 'contextChanged',
        repoPath: repoB.repoPath,
        worktreePath: repoB.worktreePath,
        repoName: repoB.repoName,
      },
    ]);

    // Same repo with explicit initialMode still posts contextChanged with preferredMode
    manager.openWorkbench(repoB, 'graph');
    expect(panel.revealCount).toBe(2);
    expect(panel.webview.postedMessages).toHaveLength(2);
    expect(panel.webview.postedMessages[1]).toMatchObject({
      type: 'contextChanged',
      repoPath: repoB.repoPath,
      preferredMode: 'graph',
    });

    manager.dispose();
  });

  it('embeds prefetched snapshot into init when prefetch resolves before ready', async () => {
    const sidecar = new FakeSidecar(async (method) => {
      if (method === 'repo.loadSnapshot') {
        return sampleSnapshot;
      }
      return {};
    });

    const manager = new WorkbenchManager(
      Uri.file('/ext') as unknown as import('vscode').Uri,
      sidecar as unknown as GroveSidecar,
      {
        onOpenQuickPick: async () => {},
        onOpenMergeEditor: async () => {},
        getActiveContext: () => repoA,
      },
    );

    manager.openWorkbench(repoA);
    expect(sidecar.requests[0]).toMatchObject({
      method: 'repo.loadSnapshot',
      params: { repoPath: repoA.repoPath, worktreePath: repoA.worktreePath },
    });

    // Wait for prefetch microtask to settle before webview posts ready
    await Promise.resolve();
    await Promise.resolve();

    const panel = createdWebviewPanels[0];
    panel.webview.emitMessage({ type: 'ready' });

    await vi.waitFor(() => {
      expect(panel.webview.postedMessages).toEqual([
        {
          type: 'init',
          view: 'workbench',
          repoPath: repoA.repoPath,
          worktreePath: repoA.worktreePath,
          repoName: repoA.repoName,
          fileTreeMode: true,
          stashSwitchReapply: true,
          pushAllTags: false,
          initialSnapshot: sampleSnapshot,
        },
      ]);
    });

    manager.dispose();
  });

  it('posts snapshotPrefetched when ready arrives before prefetch resolves, and discards stale prefetches', async () => {
    let resolvePrefetch!: (snap: RepoSnapshot) => void;
    const sidecar = new FakeSidecar((method) => {
      if (method === 'repo.loadSnapshot') {
        return new Promise<RepoSnapshot>((resolve) => {
          resolvePrefetch = resolve;
        });
      }
      return Promise.resolve({});
    });

    const manager = new WorkbenchManager(
      Uri.file('/ext') as unknown as import('vscode').Uri,
      sidecar as unknown as GroveSidecar,
      {
        onOpenQuickPick: async () => {},
        onOpenMergeEditor: async () => {},
        getActiveContext: () => repoA,
      },
    );

    manager.openWorkbench(repoA);
    const panel = createdWebviewPanels[0];
    panel.webview.emitMessage({ type: 'ready' });

    await vi.waitFor(() => {
      expect(panel.webview.postedMessages).toHaveLength(1);
    });
    expect(panel.webview.postedMessages[0]).toEqual({
      type: 'init',
      view: 'workbench',
      repoPath: repoA.repoPath,
      worktreePath: repoA.worktreePath,
      repoName: repoA.repoName,
      fileTreeMode: true,
      stashSwitchReapply: true,
      pushAllTags: false,
    });

    resolvePrefetch(sampleSnapshot);

    await vi.waitFor(() => {
      expect(panel.webview.postedMessages).toHaveLength(2);
    });
    expect(panel.webview.postedMessages[1]).toEqual({
      type: 'snapshotPrefetched',
      repoPath: repoA.repoPath,
      worktreePath: repoA.worktreePath,
      snapshot: sampleSnapshot,
    });
    manager.dispose();

    // Now test stale prefetch discard when context switches before resolution
    resetCreatedWebviewPanels();
    let resolveStale!: (snap: RepoSnapshot) => void;
    const sidecar2 = new FakeSidecar(
      () =>
        new Promise<RepoSnapshot>((resolve) => {
          resolveStale = resolve;
        }),
    );
    const manager2 = new WorkbenchManager(
      Uri.file('/ext') as unknown as import('vscode').Uri,
      sidecar2 as unknown as GroveSidecar,
      {
        onOpenQuickPick: async () => {},
        onOpenMergeEditor: async () => {},
        getActiveContext: () => repoA,
      },
    );

    manager2.openWorkbench(repoA);
    const panel2 = createdWebviewPanels[0];
    panel2.webview.emitMessage({ type: 'ready' });
    manager2.syncContext(repoB);
    resolveStale(sampleSnapshot);
    await Promise.resolve();
    await Promise.resolve();

    expect(
      panel2.webview.postedMessages.some(
        (m) => (m as { type?: string }).type === 'snapshotPrefetched',
      ),
    ).toBe(false);

    manager2.dispose();
  });

  it('invokes onRepoMutated on diff.push, diff.commit, and refreshRepo(fetch=true), but not on read-only or failed RPCs', async () => {
    const onRepoMutated = vi.fn();
    const sidecar = new FakeSidecar(async (method) => {
      if (method === 'diff.stage') {
        throw new Error('git index locked');
      }
      return { ok: true };
    });

    const manager = new WorkbenchManager(
      Uri.file('/ext') as unknown as import('vscode').Uri,
      sidecar as unknown as GroveSidecar,
      {
        onOpenQuickPick: async () => {},
        onOpenMergeEditor: async () => {},
        getActiveContext: () => repoA,
        onRepoMutated,
      },
    );

    manager.openWorkbench(repoA);
    const panel = createdWebviewPanels[0];

    panel.webview.emitMessage({
      type: 'rpc',
      id: '1',
      method: 'diff.push',
      params: { repoPath: '/work/repo-a' },
    });
    panel.webview.emitMessage({
      type: 'rpc',
      id: '2',
      method: 'diff.commit',
      params: { message: 'feat: test' }, // falls back to currentContext
    });
    panel.webview.emitMessage({
      type: 'rpc',
      id: '3',
      method: 'history.listCommits',
      params: { repoPath: '/work/repo-a' },
    });
    panel.webview.emitMessage({
      type: 'rpc',
      id: '4',
      method: 'workspace.refreshRepo',
      params: { repoPath: '/work/repo-a', fetch: false },
    });
    panel.webview.emitMessage({
      type: 'rpc',
      id: '5',
      method: 'workspace.refreshRepo',
      params: { repoPath: '/work/repo-a', fetch: true },
    });
    panel.webview.emitMessage({
      type: 'rpc',
      id: '6',
      method: 'diff.stage',
      params: { repoPath: '/work/repo-a' },
    });
    panel.webview.emitMessage({
      type: 'rpc',
      id: '7',
      method: 'workspace.batchFetch',
      params: {},
    });

    await vi.waitFor(() => {
      const rpcReplies = panel.webview.postedMessages.filter(
        (m) => (m as { type?: string }).type === 'rpcResult',
      );
      expect(rpcReplies).toHaveLength(7);
    });

    expect(onRepoMutated).toHaveBeenCalledTimes(4);
    expect(onRepoMutated).toHaveBeenNthCalledWith(1, '/work/repo-a');
    expect(onRepoMutated).toHaveBeenNthCalledWith(2, '/work/repo-a');
    expect(onRepoMutated).toHaveBeenNthCalledWith(3, '/work/repo-a');
    expect(onRepoMutated).toHaveBeenNthCalledWith(4, '');

    manager.dispose();
  });

  it('routes diffPreview only to the owning panel with restored localId and rewritten image URIs, and routes notifyRepoChanged only to other panels', async () => {
    const pendingResolvers: Array<{ id: string; resolve: (v: unknown) => void }> = [];
    const sidecar = new FakeSidecar((method, _params, options) => {
      if (method === 'diff.getFile') {
        return new Promise((resolve) => {
          pendingResolvers.push({ id: String(options?.id ?? ''), resolve });
        });
      }
      return Promise.resolve({});
    });
    const manager = new WorkbenchManager(
      Uri.file('/ext') as unknown as import('vscode').Uri,
      sidecar as unknown as GroveSidecar,
      {
        onOpenQuickPick: async () => {},
        onOpenMergeEditor: async () => {},
        getActiveContext: () => repoA,
      },
    );

    manager.openWorkbench(repoA);
    manager.openLensPanel({
      repoPath: repoA.repoPath,
      repoName: repoA.repoName,
      filePath: 'assets/logo.png',
      kind: 'image',
    });

    const [wbPanel, lensPanel] = createdWebviewPanels;

    lensPanel.webview.emitMessage({
      type: 'rpc',
      id: 'diff-1',
      method: 'diff.getFile',
      params: { repoPath: repoA.repoPath, path: 'assets/logo.png' },
    });

    await vi.waitFor(() => {
      expect(pendingResolvers).toHaveLength(1);
    });
    const hostReqId = pendingResolvers[0].id;
    expect(hostReqId).not.toBe('diff-1');

    const previewDiff: FileDiff = {
      Kind: 'image',
      Path: 'assets/logo.png',
      OldPath: '',
      Status: 'M',
      IsBinary: true,
      Truncated: false,
      TooLarge: false,
      FileBytes: 500,
      TotalLines: 0,
      Raw: '',
      Image: {
        OldPath: '/tmp/grove-media/old.png',
        NewPath: '/work/repo-a/assets/logo.png',
        ChangedPixels: 10,
        TotalPixels: 100,
        ChangedPercent: 10,
        TooLarge: false,
        Error: '',
      },
    };

    sidecar.emit('diffPreview', {
      requestId: hostReqId,
      repoPath: repoA.repoPath,
      path: 'assets/logo.png',
      diff: previewDiff,
    });

    // Only owning lensPanel receives the preview, with requestId restored to local 'diff-1'.
    expect(wbPanel.webview.postedMessages).toHaveLength(0);
    expect(lensPanel.webview.postedMessages).toHaveLength(1);
    expect(lensPanel.webview.postedMessages[0]).toMatchObject({
      type: 'diffPreview',
      requestId: 'diff-1',
      repoPath: repoA.repoPath,
      path: 'assets/logo.png',
      diff: {
        Image: {
          OldUri: 'https://vscode-cdn.test/tmp/grove-media/old.png',
          NewUri: 'https://vscode-cdn.test/work/repo-a/assets/logo.png',
        },
      },
    });

    // Finish the request so pending maps clean up cleanly.
    pendingResolvers[0].resolve({ diff: previewDiff });
    await vi.waitFor(() => {
      expect(lensPanel.webview.postedMessages).toHaveLength(2);
    });

    // notifyRepoChanged notifies lensPanel without double-refreshing wbPanel.
    manager.notifyRepoChanged(repoA.repoPath);
    expect(wbPanel.webview.postedMessages).toHaveLength(0);
    expect(lensPanel.webview.postedMessages).toHaveLength(3);
    expect(lensPanel.webview.postedMessages[2]).toEqual({
      type: 'repoChanged',
      path: repoA.repoPath,
    });

    manager.dispose();
  });

  it('isolates concurrent identical webview RPC IDs across panels for previews, results, cancelRpc, and panel dispose', async () => {
    type Deferred = {
      id: string;
      signal?: AbortSignal;
      resolve: (v: unknown) => void;
      reject: (e: Error) => void;
    };
    const deferredByHostId = new Map<string, Deferred>();
    const sidecar = new FakeSidecar((method, _params, options) => {
      if (method === 'diff.getFile') {
        const hostId = String(options?.id ?? '');
        return new Promise((resolve, reject) => {
          const entry: Deferred = { id: hostId, signal: options?.signal, resolve, reject };
          deferredByHostId.set(hostId, entry);
          options?.signal?.addEventListener(
            'abort',
            () => {
              sidecar.cancelRequest(hostId);
              reject(new Error(`cancelled ${hostId}`));
            },
            { once: true },
          );
        });
      }
      return Promise.resolve({});
    });

    const manager = new WorkbenchManager(
      Uri.file('/ext') as unknown as import('vscode').Uri,
      sidecar as unknown as GroveSidecar,
      {
        onOpenQuickPick: async () => {},
        onOpenMergeEditor: async () => {},
        getActiveContext: () => repoA,
      },
    );

    manager.openWorkbench(repoA);
    manager.openLensPanel({
      repoPath: repoA.repoPath,
      repoName: repoA.repoName,
      filePath: 'src/b.ts',
      kind: 'semantic',
    });

    const [panelA, panelB] = createdWebviewPanels;

    // Both panels concurrently emit the exact same local RPC id 'rpc_1'.
    panelA.webview.emitMessage({
      type: 'rpc',
      id: 'rpc_1',
      method: 'diff.getFile',
      params: { repoPath: repoA.repoPath, path: 'src/a.ts' },
    });
    panelB.webview.emitMessage({
      type: 'rpc',
      id: 'rpc_1',
      method: 'diff.getFile',
      params: { repoPath: repoA.repoPath, path: 'src/b.ts' },
    });

    await vi.waitFor(() => {
      expect(deferredByHostId.size).toBe(2);
    });
    const [hostIdA, hostIdB] = [...deferredByHostId.keys()];
    expect(hostIdA).not.toBe(hostIdB);
    expect(hostIdA).not.toBe('rpc_1');
    expect(hostIdB).not.toBe('rpc_1');

    // Emit previews out of order (panel B first, then panel A).
    sidecar.emit('diffPreview', {
      requestId: hostIdB,
      repoPath: repoA.repoPath,
      path: 'src/b.ts',
      diff: { Kind: 'text', Path: 'src/b.ts' } as FileDiff,
    });
    sidecar.emit('diffPreview', {
      requestId: hostIdA,
      repoPath: repoA.repoPath,
      path: 'src/a.ts',
      diff: { Kind: 'text', Path: 'src/a.ts' } as FileDiff,
    });

    expect(panelA.webview.postedMessages).toEqual([
      expect.objectContaining({ type: 'diffPreview', requestId: 'rpc_1', path: 'src/a.ts' }),
    ]);
    expect(panelB.webview.postedMessages).toEqual([
      expect.objectContaining({ type: 'diffPreview', requestId: 'rpc_1', path: 'src/b.ts' }),
    ]);

    // Panel A cancels 'rpc_1' (and sends an extra duplicate cancelRpc for 'rpc_1' that must be ignored).
    panelA.webview.emitMessage({ type: 'cancelRpc', id: 'rpc_1' });
    panelA.webview.emitMessage({ type: 'cancelRpc', id: 'rpc_1' });

    expect(deferredByHostId.get(hostIdA)?.signal?.aborted).toBe(true);
    expect(deferredByHostId.get(hostIdB)?.signal?.aborted).toBe(false);
    expect(sidecar.cancelled).toEqual([hostIdA]);

    // Panel B still completes with its own rpcResult using restored local id 'rpc_1'.
    deferredByHostId.get(hostIdB)?.resolve({ diff: { Kind: 'text', Path: 'src/b.ts' } });
    await vi.waitFor(() => {
      expect(
        panelB.webview.postedMessages.some(
          (m) => (m as { type?: string; id?: string }).type === 'rpcResult' && (m as { id?: string }).id === 'rpc_1',
        ),
      ).toBe(true);
    });

    // Now test panel A dispose while both panels have concurrent 'rpc_2' in flight.
    deferredByHostId.clear();
    sidecar.cancelled.length = 0;

    panelA.webview.emitMessage({
      type: 'rpc',
      id: 'rpc_2',
      method: 'diff.getFile',
      params: { repoPath: repoA.repoPath, path: 'src/a2.ts' },
    });
    panelB.webview.emitMessage({
      type: 'rpc',
      id: 'rpc_2',
      method: 'diff.getFile',
      params: { repoPath: repoA.repoPath, path: 'src/b2.ts' },
    });

    await vi.waitFor(() => {
      expect(deferredByHostId.size).toBe(2);
    });
    const [hostIdA2, hostIdB2] = [...deferredByHostId.keys()];

    // Disposing panel A cancels only panel A's hostId, leaving panel B intact.
    panelA.dispose();
    expect(deferredByHostId.get(hostIdA2)?.signal?.aborted).toBe(true);
    expect(deferredByHostId.get(hostIdB2)?.signal?.aborted).toBe(false);
    expect(sidecar.cancelled).not.toContain('rpc_2');
    expect(sidecar.cancelled).not.toContain(hostIdB2);
    expect(sidecar.cancelled).toContain(hostIdA2);

    // Panel B still receives its preview & result for 'rpc_2'.
    sidecar.emit('diffPreview', {
      requestId: hostIdB2,
      repoPath: repoA.repoPath,
      path: 'src/b2.ts',
      diff: { Kind: 'text', Path: 'src/b2.ts' } as FileDiff,
    });
    deferredByHostId.get(hostIdB2)?.resolve({ diff: { Kind: 'text', Path: 'src/b2.ts' } });

    await vi.waitFor(() => {
      expect(
        panelB.webview.postedMessages.some(
          (m) => (m as { type?: string; id?: string }).type === 'rpcResult' && (m as { id?: string }).id === 'rpc_2',
        ),
      ).toBe(true);
    });
    expect(
      panelB.webview.postedMessages.some(
        (m) =>
          (m as { type?: string; requestId?: string; path?: string }).type === 'diffPreview' &&
          (m as { requestId?: string }).requestId === 'rpc_2' &&
          (m as { path?: string }).path === 'src/b2.ts',
      ),
    ).toBe(true);

    // Verify internal pending maps end completely empty.
    const internals = manager as unknown as {
      pendingRpcs: Map<string, unknown>;
      activeWebviews: Set<{ pendingByLocalId: Map<string, unknown> }>;
    };
    await vi.waitFor(() => {
      expect(internals.pendingRpcs.size).toBe(0);
      for (const managed of internals.activeWebviews) {
        expect(managed.pendingByLocalId.size).toBe(0);
      }
    });

    manager.dispose();
  });

  it('does not inject remote hostId into auth.* RPCs on a remote workbench panel', async () => {
    const sidecar = new FakeSidecar(async () => ({ ok: true }));
    const remoteRepo: ActiveRepoContext = {
      repoPath: '/srv/grove',
      worktreePath: '/srv/grove',
      repoName: 'grove',
      hostId: 'linux-01',
      hostName: 'build-01',
      hostKind: 'ssh',
    };
    const manager = new WorkbenchManager(
      Uri.file('/ext') as unknown as import('vscode').Uri,
      sidecar as unknown as GroveSidecar,
      {
        onOpenQuickPick: async () => {},
        onOpenMergeEditor: async () => {},
        getActiveContext: () => remoteRepo,
      },
    );

    manager.openWorkbench(remoteRepo);
    const panel = createdWebviewPanels[0];

    panel.webview.emitMessage({ type: 'rpc', id: 'a1', method: 'auth.toolchainStatus' });
    panel.webview.emitMessage({
      type: 'rpc',
      id: 'a2',
      method: 'auth.credentialsList',
      params: { host: 'github.com' },
    });
    panel.webview.emitMessage({
      type: 'rpc',
      id: 'r1',
      method: 'history.listCommits',
      params: { repoPath: '/srv/grove' },
    });

    await vi.waitFor(() => {
      const replies = panel.webview.postedMessages.filter(
        (m) => (m as { type?: string }).type === 'rpcResult',
      );
      expect(replies).toHaveLength(3);
    });

    const tcReq = sidecar.requests.find((r) => r.method === 'auth.toolchainStatus');
    const credReq = sidecar.requests.find((r) => r.method === 'auth.credentialsList');
    const histReq = sidecar.requests.find((r) => r.method === 'history.listCommits');
    expect(tcReq?.params).toBeUndefined();
    expect(credReq?.params).toEqual({ host: 'github.com' });
    expect(histReq?.params).toEqual({ repoPath: '/srv/grove', hostId: 'linux-01' });

    manager.dispose();
  });

  it('registers onDidReceiveMessage before assigning webview.html in bindWebview', () => {
    const order: string[] = [];
    const sidecar = new FakeSidecar();
    const manager = new WorkbenchManager(
      Uri.file('/ext') as unknown as import('vscode').Uri,
      sidecar as unknown as GroveSidecar,
      {
        onOpenQuickPick: async () => {},
        onOpenMergeEditor: async () => {},
        getActiveContext: () => repoA,
      },
    );

    let htmlValue = '';
    const webview = {
      cspSource: 'https://vscode-cdn.test',
      options: {},
      asWebviewUri: (uri: Uri) =>
        Uri.from({ scheme: 'https', authority: 'vscode-cdn.test', path: uri.path }),
      postMessage: async () => true,
      onDidReceiveMessage: () => {
        order.push('onDidReceiveMessage');
        return { dispose: () => {} };
      },
      get html() {
        return htmlValue;
      },
      set html(v: string) {
        order.push('setHtml');
        htmlValue = v;
      },
    } as unknown as import('vscode').Webview;

    const managed = manager.bindWebview(
      webview,
      () => ({
        type: 'init',
        view: 'workbench',
        repoPath: repoA.repoPath,
        worktreePath: repoA.worktreePath,
        repoName: repoA.repoName,
      }),
      'Grove',
      'workbench',
    );

    expect(order).toEqual(['onDidReceiveMessage', 'setHtml']);
    managed.dispose();
    manager.dispose();
  });

  it('spawns SSH terminal via shellPath/shellArgs with POSIX-quoted path and no sendText', () => {
    const repoPath = `/srv/my repo/it's $(id); echo hi`;
    const term = openRemoteSSHTerminal('SSH: build-01', 'dev@build-01', repoPath) as unknown as (typeof createdTerminals)[number];

    expect(createdTerminals).toHaveLength(1);
    expect(term.options).toEqual({
      name: 'SSH: build-01',
      shellPath: 'ssh',
      shellArgs: [
        '-t',
        '--',
        'dev@build-01',
        `cd '/srv/my repo/it'\\''s $(id); echo hi' && exec \${SHELL:-sh} -l`,
      ],
    });
    expect(term.showCount).toBe(1);
    expect(term.sentTexts).toEqual([]);
  });

  it('uses openRemoteSSHTerminal on remote openWorkingFile fallback and catches editor action errors', async () => {
    const showInfo = vi.spyOn(vscodeWindow, 'showInformationMessage').mockResolvedValue('Open SSH Terminal');
    const showError = vi.spyOn(vscodeWindow, 'showErrorMessage').mockResolvedValue(undefined);
    const execSpy = vi.spyOn(commands, 'executeCommand').mockRejectedValue(new Error('diff boom'));
    const openDocSpy = vi.spyOn(vscodeWorkspace, 'openTextDocument').mockRejectedValue(new Error('missing file'));
    const onOpenMergeEditor = vi.fn().mockRejectedValue(new Error('merge boom'));

    const sidecar = new FakeSidecar();
    const manager = new WorkbenchManager(
      Uri.file('/ext') as unknown as import('vscode').Uri,
      sidecar as unknown as GroveSidecar,
      {
        onOpenQuickPick: async () => {},
        onOpenMergeEditor,
        getActiveContext: () => repoA,
        getHost: (id) =>
          id === 'linux-01'
            ? ({
                meta: { id: 'linux-01', name: 'build-01', kind: 'ssh', os: 'linux', arch: 'amd64', pathSep: '/', version: '0.8.1', protocolVersion: 1 },
                config: { id: 'linux-01', name: 'build-01', kind: 'ssh', enabled: true, sshTarget: 'dev@build-01' },
                status: 'online',
                versionBehind: false,
                repos: [],
                isLocal: false,
              } satisfies import('../shared/protocol.js').HostSnapshot)
            : undefined,
      },
    );

    manager.openWorkbench(repoA);
    const panel = createdWebviewPanels[0];

    panel.webview.emitMessage({
      type: 'openWorkingFile',
      hostId: 'linux-01',
      repoPath: "/srv/it's here",
      filePath: 'a.ts',
    });
    await vi.waitFor(() => expect(createdTerminals).toHaveLength(1));
    expect(showInfo).toHaveBeenCalledTimes(1);
    expect(createdTerminals[0].options.shellPath).toBe('ssh');
    expect(createdTerminals[0].sentTexts).toEqual([]);

    panel.webview.emitMessage({
      type: 'openNativeDiff',
      repoPath: repoA.repoPath,
      filePath: 'new.ts',
      oldPath: 'old.ts',
      status: 'R',
      staged: true,
    });
    panel.webview.emitMessage({
      type: 'openWorkingFile',
      repoPath: repoA.repoPath,
      filePath: 'missing.ts',
    });
    panel.webview.emitMessage({
      type: 'openMergeEditor',
      repoPath: repoA.repoPath,
      filePath: 'conflict.ts',
    });

    await vi.waitFor(() => expect(showError).toHaveBeenCalledTimes(3));
    expect(execSpy).toHaveBeenCalledTimes(1);
    const [, leftUri] = execSpy.mock.calls[0] as [string, Uri];
    expect(leftUri.query).toContain('file=old.ts');
    expect(openDocSpy).toHaveBeenCalledTimes(1);
    expect(onOpenMergeEditor).toHaveBeenCalledTimes(1);
    expect(showError.mock.calls.map((c) => String(c[0])).sort()).toEqual([
      'Grove action failed: diff boom',
      'Grove action failed: merge boom',
      'Grove action failed: missing file',
    ]);

    manager.dispose();
  });

  it('preserves explicit hostId "local" for RPC and onRepoMutated after switching panel to remote host (R-01)', async () => {
    const sidecar = new FakeSidecar(async () => ({ outcome: { Kind: 'succeeded' } }));
    const onRepoMutated = vi.fn();
    const remoteSamePath: ActiveRepoContext = {
      repoPath: repoA.repoPath,
      worktreePath: repoA.repoPath,
      repoName: repoA.repoName,
      hostId: 'ssh-b',
      hostName: 'Host B',
      hostKind: 'ssh',
    };
    const manager = new WorkbenchManager(
      Uri.file('/ext') as unknown as import('vscode').Uri,
      sidecar as unknown as GroveSidecar,
      {
        onOpenQuickPick: async () => {},
        onOpenMergeEditor: async () => {},
        getActiveContext: () => repoA,
        onRepoMutated,
      },
    );

    manager.openWorkbench(repoA);
    manager.syncContext(remoteSamePath);
    const panel = createdWebviewPanels[0];

    panel.webview.emitMessage({
      type: 'rpc',
      id: 'local-op',
      method: 'branch.stashAndSwitch',
      params: { hostId: 'local', repoPath: repoA.repoPath, target: 'dev' },
    });
    panel.webview.emitMessage({
      type: 'rpc',
      id: 'implicit-op',
      method: 'branch.checkout',
      params: { repoPath: repoA.repoPath, target: 'main' },
    });

    await vi.waitFor(() => {
      const replies = panel.webview.postedMessages.filter(
        (m) => (m as { type?: string }).type === 'rpcResult',
      );
      expect(replies).toHaveLength(2);
    });

    const localReq = sidecar.requests.find((r) => r.method === 'branch.stashAndSwitch');
    const implicitReq = sidecar.requests.find((r) => r.method === 'branch.checkout');
    expect(localReq?.params).toEqual({ hostId: 'local', repoPath: repoA.repoPath, target: 'dev' });
    expect(implicitReq?.params).toEqual({ hostId: 'ssh-b', repoPath: repoA.repoPath, target: 'main' });
    expect(onRepoMutated).toHaveBeenNthCalledWith(1, repoA.repoPath);
    expect(onRepoMutated).toHaveBeenNthCalledWith(2, repoA.repoPath, 'ssh-b');

    manager.dispose();
  });

  it('syncs fileTreeMode into init and open panel, ignoring unchanged values', async () => {
    const sidecar = new FakeSidecar();
    const manager = new WorkbenchManager(
      Uri.file('/ext') as unknown as import('vscode').Uri,
      sidecar as unknown as GroveSidecar,
      {
        onOpenQuickPick: async () => {},
        onOpenMergeEditor: async () => {},
        getActiveContext: () => repoA,
      },
    );

    manager.syncFileTreeMode(false);
    manager.openWorkbench(repoA);
    const panel = createdWebviewPanels[0];
    panel.webview.emitMessage({ type: 'ready' });

    await vi.waitFor(() => {
      expect(panel.webview.postedMessages.some((m) => (m as { type?: string }).type === 'init')).toBe(true);
    });
    expect(panel.webview.postedMessages.find((m) => (m as { type?: string }).type === 'init')).toMatchObject({
      type: 'init',
      fileTreeMode: false,
    });

    const modeMessages = () =>
      panel.webview.postedMessages.filter((m) => (m as { type?: string }).type === 'fileTreeModeChanged');
    manager.syncFileTreeMode(false);
    expect(modeMessages()).toEqual([]);

    manager.syncFileTreeMode(true);
    expect(modeMessages()).toEqual([{ type: 'fileTreeModeChanged', enabled: true }]);

    manager.dispose();
  });

  it('persists setFileTreeMode without hostId on remote repos and survives panel dispose and reopen', async () => {
    let resolveWrite!: () => void;
    const sidecar = new FakeSidecar((method) => {
      if (method === 'config.setFileTreeMode') {
        return new Promise<unknown>((resolve) => {
          resolveWrite = () => resolve({ fileTreeMode: false });
        });
      }
      return Promise.resolve({});
    });
    const remoteRepo: ActiveRepoContext = {
      repoPath: '/srv/grove',
      worktreePath: '/srv/grove',
      repoName: 'grove',
      hostId: 'linux-01',
      hostName: 'build-01',
      hostKind: 'ssh',
    };
    const manager = new WorkbenchManager(
      Uri.file('/ext') as unknown as import('vscode').Uri,
      sidecar as unknown as GroveSidecar,
      {
        onOpenQuickPick: async () => {},
        onOpenMergeEditor: async () => {},
        getActiveContext: () => remoteRepo,
      },
    );

    manager.openWorkbench(remoteRepo);
    const firstPanel = createdWebviewPanels[0];
    // Non-boolean and redundant default writes are ignored.
    firstPanel.webview.emitMessage({ type: 'setFileTreeMode', enabled: 'yes' } as unknown as import('../shared/protocol.js').WebviewToHostMessage);
    firstPanel.webview.emitMessage({ type: 'setFileTreeMode', enabled: true });
    firstPanel.webview.emitMessage({ type: 'setFileTreeMode', enabled: false });

    await vi.waitFor(() => {
      expect(sidecar.requests.filter((r) => r.method === 'config.setFileTreeMode')).toHaveLength(1);
    });
    const writeReq = sidecar.requests.find((r) => r.method === 'config.setFileTreeMode')!;
    expect(writeReq.params).toEqual({ enabled: false });
    expect(writeReq.options?.signal).toBeUndefined();

    // Closing the panel immediately must not cancel the in-flight persistence request.
    firstPanel.dispose();
    expect(sidecar.cancelled).toEqual([]);
    resolveWrite();
    await Promise.resolve();
    await Promise.resolve();

    manager.openWorkbench(remoteRepo);
    const reopenedPanel = createdWebviewPanels[1];
    reopenedPanel.webview.emitMessage({ type: 'ready' });
    await vi.waitFor(() => {
      expect(reopenedPanel.webview.postedMessages.some((m) => (m as { type?: string }).type === 'init')).toBe(true);
    });
    expect(reopenedPanel.webview.postedMessages.find((m) => (m as { type?: string }).type === 'init')).toMatchObject({
      type: 'init',
      fileTreeMode: false,
    });

    manager.dispose();
  });

  it('unifies Setup, Remote, and Git & Auth into one singleton Settings panel and bridges folder picking & config refresh', async () => {
    const sidecar = new FakeSidecar(async () => ({ config: { Roots: ['/work'] }, needsOnboarding: false }));
    const onConfigMutated = vi.fn();
    const onHostAction = vi.fn();
    const openDialog = vi
      .spyOn(vscodeWindow, 'showOpenDialog')
      .mockResolvedValue([Uri.file('/work/a'), Uri.file('/work/b')]);

    const manager = new WorkbenchManager(
      Uri.file('/ext') as unknown as import('vscode').Uri,
      sidecar as unknown as GroveSidecar,
      {
        onOpenQuickPick: async () => {},
        onOpenMergeEditor: async () => {},
        getActiveContext: () => repoA,
        getNeedsOnboarding: () => true,
        getWorkspaceFolders: () => ['/work/current'],
        onConfigMutated,
        onHostAction,
      },
    );

    manager.openSetupPanel();
    expect(createdWebviewPanels).toHaveLength(1);
    const panel = createdWebviewPanels[0];
    expect(panel.viewType).toBe('grove.settings');
    expect(panel.title).toBe('Grove: Setup');

    panel.webview.emitMessage({ type: 'ready' });
    await vi.waitFor(() => {
      expect(panel.webview.postedMessages[0]).toMatchObject({
        type: 'init',
        view: 'settings',
        settingsTab: 'hosts',
        settingsMode: 'setup',
        needsOnboarding: true,
        workspaceFolders: ['/work/current'],
      });
    });

    // Opening Git & Auth or Add Remote reuses the exact same singleton panel via settingsNavigate
    manager.openAuthPanel();
    expect(createdWebviewPanels).toHaveLength(1);
    expect(panel.title).toBe('Grove: Settings');
    expect(panel.webview.postedMessages.at(-1)).toMatchObject({
      type: 'settingsNavigate',
      tab: 'git',
      mode: 'settings',
    });

    manager.openRemotePanel(true);
    expect(createdWebviewPanels).toHaveLength(1);
    expect(panel.webview.postedMessages.at(-1)).toMatchObject({
      type: 'settingsNavigate',
      tab: 'hosts',
      mode: 'settings',
      action: 'addRemote',
    });

    // pickWorkspaceFolders bridges native open dialog
    panel.webview.emitMessage({ type: 'pickWorkspaceFolders', id: 'pick-1' });
    await vi.waitFor(() => {
      expect(panel.webview.postedMessages.at(-1)).toEqual({
        type: 'pickedFolders',
        id: 'pick-1',
        paths: ['/work/a', '/work/b'],
      });
    });
    expect(openDialog).toHaveBeenCalledTimes(1);

    // workspace.setRoots triggers onConfigMutated and openVSCodeAction calls onHostAction
    panel.webview.emitMessage({
      type: 'rpc',
      id: 'set-roots',
      method: 'workspace.setRoots',
      params: { roots: ['/work/a'] },
    });
    panel.webview.emitMessage({ type: 'openVSCodeAction', action: 'extensionSettings' });
    panel.webview.emitMessage({ type: 'openVSCodeAction', action: 'finishSetup', id: 'act-1' });
    await vi.waitFor(() => {
      expect(onConfigMutated).toHaveBeenCalledTimes(1);
      expect(onHostAction).toHaveBeenCalledWith('extensionSettings');
      expect(panel.webview.postedMessages).toContainEqual({
        type: 'hostActionResult',
        id: 'act-1',
        ok: true,
      });
    });

    manager.dispose();
  });

  it('ignores syncFileTreeMode while a write is pending or expectedSeq is stale', async () => {
    let resolveWrite!: () => void;
    const sidecar = new FakeSidecar((method) => {
      if (method === 'config.setFileTreeMode') {
        return new Promise<unknown>((resolve) => {
          resolveWrite = () => resolve({ fileTreeMode: false });
        });
      }
      return Promise.resolve({});
    });
    const manager = new WorkbenchManager(
      Uri.file('/ext') as unknown as import('vscode').Uri,
      sidecar as unknown as GroveSidecar,
      {
        onOpenQuickPick: async () => {},
        onOpenMergeEditor: async () => {},
        getActiveContext: () => repoA,
      },
    );

    const seqBeforeToggle = manager.getFileTreeModeSeq();
    manager.openWorkbench(repoA);
    const panel = createdWebviewPanels[0];
    panel.webview.emitMessage({ type: 'setFileTreeMode', enabled: false });
    await vi.waitFor(() => {
      expect(sidecar.requests.some((r) => r.method === 'config.setFileTreeMode')).toBe(true);
    });

    // Ignored while pending even with current seq.
    manager.syncFileTreeMode(true, manager.getFileTreeModeSeq());
    expect(panel.webview.postedMessages).toEqual([]);

    resolveWrite();
    await new Promise((r) => setTimeout(r, 0));

    // Ignored with stale expectedSeq after write settles.
    manager.syncFileTreeMode(true, seqBeforeToggle);
    expect(panel.webview.postedMessages).toEqual([]);

    // Accepted once idle with current seq.
    manager.syncFileTreeMode(true, manager.getFileTreeModeSeq());
    expect(panel.webview.postedMessages).toEqual([{ type: 'fileTreeModeChanged', enabled: true }]);

    manager.dispose();
  });

  it('supersedes queued rapid toggles and reverts only when the latest write fails', async () => {
    const showError = vi.spyOn(vscodeWindow, 'showErrorMessage').mockResolvedValue(undefined);
    const writes: Array<{
      enabled: boolean;
      resolve: (v: unknown) => void;
      reject: (e: Error) => void;
    }> = [];
    const sidecar = new FakeSidecar((method, params) => {
      if (method === 'config.setFileTreeMode') {
        return new Promise((resolve, reject) => {
          writes.push({ enabled: Boolean(params?.enabled), resolve, reject });
        });
      }
      return Promise.resolve({});
    });
    const manager = new WorkbenchManager(
      Uri.file('/ext') as unknown as import('vscode').Uri,
      sidecar as unknown as GroveSidecar,
      {
        onOpenQuickPick: async () => {},
        onOpenMergeEditor: async () => {},
        getActiveContext: () => repoA,
      },
    );

    manager.openWorkbench(repoA);
    const panel = createdWebviewPanels[0];

    panel.webview.emitMessage({ type: 'setFileTreeMode', enabled: false });
    await vi.waitFor(() => expect(writes).toHaveLength(1));

    // Rapidly toggle true then false while write #1 is in flight; intermediate true is superseded.
    panel.webview.emitMessage({ type: 'setFileTreeMode', enabled: true });
    panel.webview.emitMessage({ type: 'setFileTreeMode', enabled: false });

    // Failure of superseded write #1 must not revert or notify.
    writes[0].reject(new Error('transient'));
    await vi.waitFor(() => expect(writes).toHaveLength(2));
    expect(writes.map((w) => w.enabled)).toEqual([false, false]);
    expect(showError).not.toHaveBeenCalled();
    expect(panel.webview.postedMessages).toEqual([]);

    // Write #2 succeeds -> persisted value is now false.
    writes[1].resolve({ fileTreeMode: false });
    await new Promise((r) => setTimeout(r, 0));

    // Latest write #3 fails -> reverts to persisted false, notifies panel and user.
    panel.webview.emitMessage({ type: 'setFileTreeMode', enabled: true });
    await vi.waitFor(() => expect(writes).toHaveLength(3));
    writes[2].reject(new Error('disk full'));

    await vi.waitFor(() => {
      expect(panel.webview.postedMessages).toEqual([{ type: 'fileTreeModeChanged', enabled: false }]);
    });
    expect(showError).toHaveBeenCalledTimes(1);
    expect(showError).toHaveBeenCalledWith('Failed to save file tree view mode: disk full');

    panel.dispose();
    manager.openWorkbench(repoA);
    const reopened = createdWebviewPanels[1];
    reopened.webview.emitMessage({ type: 'ready' });
    await vi.waitFor(() => {
      expect(reopened.webview.postedMessages.some((m) => (m as { type?: string }).type === 'init')).toBe(true);
    });
    expect(reopened.webview.postedMessages.find((m) => (m as { type?: string }).type === 'init')).toMatchObject({
      type: 'init',
      fileTreeMode: false,
    });

    manager.dispose();
  });

  it('does not show an error message when a fileTreeMode write fails after manager dispose', async () => {
    const showError = vi.spyOn(vscodeWindow, 'showErrorMessage').mockResolvedValue(undefined);
    let rejectWrite!: (err: Error) => void;
    const sidecar = new FakeSidecar((method) => {
      if (method === 'config.setFileTreeMode') {
        return new Promise((_resolve, reject) => {
          rejectWrite = reject;
        });
      }
      return Promise.resolve({});
    });
    const manager = new WorkbenchManager(
      Uri.file('/ext') as unknown as import('vscode').Uri,
      sidecar as unknown as GroveSidecar,
      {
        onOpenQuickPick: async () => {},
        onOpenMergeEditor: async () => {},
        getActiveContext: () => repoA,
      },
    );

    manager.openWorkbench(repoA);
    createdWebviewPanels[0].webview.emitMessage({ type: 'setFileTreeMode', enabled: false });
    await vi.waitFor(() => {
      expect(sidecar.requests.some((r) => r.method === 'config.setFileTreeMode')).toBe(true);
    });

    manager.dispose();
    rejectWrite(new Error('sidecar closed'));
    await new Promise((r) => setTimeout(r, 0));

    expect(showError).not.toHaveBeenCalled();
  });

  it('forwards RPC error diagnosis and executes recovery action via native QuickPick', async () => {
    const diagnosis = {
      kind: 'push_remote_ahead',
      presentation: 'dialog' as const,
      severity: 'warn' as const,
      summary: 'Push rejected: remote has newer commits.',
      hint: 'Pull remote updates first, then review before pushing again.',
      detail: 'git push --porcelain -- origin refs/heads/main:refs/heads/main',
      targetBranch: 'main',
      targetRemote: 'origin',
      targetRemoteRef: 'main',
      actions: [
        {
          kind: 'pull_rebase' as const,
          label: 'Pull (Rebase)',
          description: 'Replay local commits',
          commandHint: '--rebase --autostash',
        },
        {
          kind: 'pull_merge' as const,
          label: 'Pull (Merge)',
          description: 'Create merge commit',
          commandHint: '--no-rebase',
        },
        {
          kind: 'fetch' as const,
          label: 'Fetch only',
          description: 'Inspect remote refs',
          secondary: true,
        },
      ],
    };
    const showQuickPick = vi
      .spyOn(vscodeWindow, 'showQuickPick')
      .mockImplementation(async (items) => (items as Array<{ label: string }>)[0]);
    const showInfo = vi.spyOn(vscodeWindow, 'showInformationMessage').mockResolvedValue(undefined);
    const onRepoMutated = vi.fn();

    const sidecar = new FakeSidecar((method) => {
      if (method === 'diff.push') {
        return Promise.reject(new JsonRpcClientError(-32000, 'push failed', { diagnosis }));
      }
      if (method === 'branch.pull') {
        return Promise.resolve({ HasConflicts: false });
      }
      return Promise.resolve({});
    });
    const manager = new WorkbenchManager(
      Uri.file('/ext') as unknown as import('vscode').Uri,
      sidecar as unknown as GroveSidecar,
      {
        onOpenQuickPick: async () => {},
        onOpenMergeEditor: async () => {},
        getActiveContext: () => repoA,
        onRepoMutated,
      },
    );

    manager.openWorkbench(repoA);
    const panel = createdWebviewPanels[0];

    // 1. RPC error forwards data.diagnosis to webview.
    panel.webview.emitMessage({ type: 'rpc', id: 'req_1', method: 'diff.push', params: { repoPath: repoA.repoPath } });
    await vi.waitFor(() => {
      expect(panel.webview.postedMessages.some((m) => (m as { type?: string }).type === 'rpcResult')).toBe(true);
    });
    expect(panel.webview.postedMessages.find((m) => (m as { type?: string }).type === 'rpcResult')).toEqual({
      type: 'rpcResult',
      id: 'req_1',
      error: { code: -32000, message: 'push failed', data: { diagnosis } },
    });

    // 2. Multi-action dialog diagnosis opens native QuickPick and runs Pull (Rebase) on pick.
    panel.webview.emitMessage({
      type: 'notify',
      level: 'error',
      message: 'Push failed',
      detail: 'push failed',
      diagnosis,
      repoPath: repoA.repoPath,
      currentBranch: 'main',
    });

    await vi.waitFor(() => {
      expect(sidecar.requests.some((r) => r.method === 'branch.pull')).toBe(true);
    });
    expect(showQuickPick).toHaveBeenCalledTimes(1);
    expect(sidecar.requests.find((r) => r.method === 'branch.pull')?.params).toEqual({
      repoPath: repoA.repoPath,
      strategy: 'rebase',
    });
    expect(showInfo).toHaveBeenCalledWith(
      'Pull (Rebase) succeeded. Review changes and push when ready.',
      'Push to origin/main',
    );
    expect(onRepoMutated).toHaveBeenCalledWith(repoA.repoPath, undefined);

    manager.dispose();
  });

  it('defers repoChanged notifications for hidden panels and unfocused windows and flushes once visible and focused', () => {
    const sidecar = new FakeSidecar();
    const manager = new WorkbenchManager(
      Uri.file('/ext') as unknown as import('vscode').Uri,
      sidecar as unknown as GroveSidecar,
      {
        onOpenQuickPick: async () => {},
        onOpenMergeEditor: async () => {},
        getActiveContext: () => repoA,
      },
    );

    manager.openWorkbench(repoA);
    const panel = createdWebviewPanels[0];

    // Hidden panel buffers and deduplicates repoChanged events.
    panel.setVisible(false);
    expect(manager.isRepoInVisiblePanel(repoA.repoPath)).toBe(false);
    manager.broadcastRepoChanged(repoA.repoPath);
    manager.broadcastRepoChanged(repoA.repoPath);
    expect(panel.webview.postedMessages).toEqual([]);

    // Becoming visible flushes once.
    panel.setVisible(true);
    expect(manager.isRepoInVisiblePanel(repoA.repoPath)).toBe(true);
    expect(panel.webview.postedMessages).toEqual([{ type: 'repoChanged', path: repoA.repoPath }]);

    // Unfocused window defers even when panel is visible, then flushes once focused.
    panel.webview.postedMessages.length = 0;
    manager.setWindowFocused(false);
    manager.broadcastRepoChanged(repoA.repoPath);
    manager.broadcastRepoChanged(repoA.repoPath);
    expect(panel.webview.postedMessages).toEqual([]);

    manager.setWindowFocused(true);
    expect(panel.webview.postedMessages).toEqual([{ type: 'repoChanged', path: repoA.repoPath }]);

    manager.dispose();
  });
});
