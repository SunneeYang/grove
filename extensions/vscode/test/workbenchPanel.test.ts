import { EventEmitter } from 'node:events';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import type { ActiveRepoContext, FileDiff, RepoSnapshot } from '../shared/protocol.js';
import type { GroveSidecar } from '../src/sidecar.js';
import { WorkbenchManager } from '../src/workbenchPanel.js';
import { createdWebviewPanels, resetCreatedWebviewPanels, Uri } from './vscodeMock.js';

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

  it('forwards diffPreview with rewritten image URIs and routes notifyRepoChanged only to other panels', () => {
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
    manager.openLensPanel({
      repoPath: repoA.repoPath,
      repoName: repoA.repoName,
      filePath: 'assets/logo.png',
      kind: 'image',
    });

    const [wbPanel, lensPanel] = createdWebviewPanels;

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
      requestId: 'diff-1',
      repoPath: repoA.repoPath,
      path: 'assets/logo.png',
      diff: previewDiff,
    });

    for (const panel of [wbPanel, lensPanel]) {
      expect(panel.webview.postedMessages).toHaveLength(1);
      expect(panel.webview.postedMessages[0]).toMatchObject({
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
    }

    // notifyRepoChanged notifies lensPanel without double-refreshing wbPanel
    manager.notifyRepoChanged(repoA.repoPath);
    expect(wbPanel.webview.postedMessages).toHaveLength(1);
    expect(lensPanel.webview.postedMessages).toHaveLength(2);
    expect(lensPanel.webview.postedMessages[1]).toEqual({
      type: 'repoChanged',
      path: repoA.repoPath,
    });

    manager.dispose();
  });
});
