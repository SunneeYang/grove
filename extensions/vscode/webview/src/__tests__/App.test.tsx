import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { describe, expect, it, vi } from 'vitest';
import { App } from '../App';
import { ErrorBoundary } from '../components/ErrorBoundary';
import { getWorkbenchState, resetWorkbenchStore } from '../store/useWorkbenchStore';
import type { FileDiff, HostToWebviewMessage, RepoSnapshot, WebviewToHostMessage } from '../types';
import { rpc } from '../vscodeApi';

function installMockHost(
  rpcHandler: (method: string, params?: Record<string, unknown>) => unknown = () => ({}),
) {
  const sent: WebviewToHostMessage[] = [];
  window.acquireVsCodeApi = () => ({
    postMessage(msg: WebviewToHostMessage) {
      sent.push(msg);
      if (msg.type === 'rpc') {
        const result = rpcHandler(msg.method, msg.params);
        queueMicrotask(() => {
          window.dispatchEvent(
            new MessageEvent('message', {
              data: { type: 'rpcResult', id: msg.id, result } satisfies HostToWebviewMessage,
            }),
          );
        });
      }
    },
    getState: () => undefined,
    setState: () => {},
  });
  return sent;
}

function sendHostMessage(msg: HostToWebviewMessage) {
  act(() => {
    window.dispatchEvent(new MessageEvent('message', { data: msg }));
  });
}

describe('App view routing and RPC bridge', () => {
  it('posts ready on mount and routes to workbench view', async () => {
    const sent = installMockHost((method) => {
      if (method === 'repo.loadSnapshot') {
        return {
          Branches: [
            {
              Name: 'main',
              FullRef: 'refs/heads/main',
              IsCurrent: true,
              IsRemote: false,
              Ahead: 0,
              Behind: 0,
              HeadSHA: 'abc1234',
            },
          ],
          Stashes: [],
          Changes: [{ Path: 'README.md', Status: 'M', Staged: false }],
          Operation: { Kind: '', InProgress: false, HasConflicts: false },
          Flow: {
            Initialized: false,
            ProductionBranch: 'main',
            DevelopBranch: 'develop',
            FeaturePrefix: 'feature/',
            ReleasePrefix: 'release/',
            HotfixPrefix: 'hotfix/',
            TagPrefix: 'v',
          },
          LFS: { Installed: false, Enabled: false, TotalFiles: 0, PointerCount: 0 },
        };
      }
      if (method === 'diff.getFile') {
        return { Kind: 'text', Path: 'README.md', Hunks: [] };
      }
      return [];
    });

    const { container } = render(<App />);
    expect(sent.some((m) => m.type === 'ready')).toBe(true);

    sendHostMessage({
      type: 'init',
      view: 'workbench',
      repoPath: '/repos/grove',
      worktreePath: '/repos/grove',
      repoName: 'grove',
      initialMode: 'changes',
    });

    await waitFor(() => {
      expect(container.querySelector('[data-view="workbench"]')).toBeTruthy();
      expect(screen.getByText('Local Changes')).toBeTruthy();
    });
  });

  it('routes to auth view cleanly', async () => {
    installMockHost((method) => {
      if (method === 'auth.toolchainStatus') {
        return { Source: 'bundled', GitPath: '/git', GitVersion: '2.56.1' };
      }
      if (method === 'auth.sshKeys') return [];
      return {};
    });

    const { container } = render(<App />);
    sendHostMessage({
      type: 'init',
      view: 'auth',
      repoPath: '',
      worktreePath: '',
      repoName: '',
    });

    await waitFor(() => {
      expect(container.querySelector('[data-view="auth"]')).toBeTruthy();
      expect(screen.getByText('Grove Settings')).toBeTruthy();
      expect(screen.getByRole('tab', { name: /Git & Auth/i }).getAttribute('aria-selected')).toBe(
        'true',
      );
      expect(
        screen.getByRole('tab', { name: /Hosts & Roots/i }).getAttribute('aria-selected'),
      ).toBe('false');
    });
  });

  it('routes to standalone tableLens, imageLens, and semanticLens views', async () => {
    installMockHost((method, params) => {
      if (method === 'diff.getFile' && params?.path === 'data.xlsx') {
        return {
          diff: {
            Kind: 'table',
            Path: 'data.xlsx',
            Table: {
              Sheets: [
                {
                  Name: 'Items',
                  Columns: [{ Name: 'ID' }, { Name: 'Price' }],
                  Rows: [
                    {
                      Key: '1',
                      OldRow: 1,
                      NewRow: 1,
                      Status: 'modified',
                      Cells: [
                        { Old: '1', New: '1', Changed: false },
                        { Old: '10', New: '20', Changed: true },
                      ],
                    },
                  ],
                  Added: 0,
                  Removed: 0,
                  Modified: 1,
                  Moved: 0,
                },
              ],
            },
          },
        };
      }
      if (method === 'diff.getFile' && params?.path === 'logo.png') {
        return {
          diff: {
            Kind: 'image',
            Path: 'logo.png',
            Image: {
              OldUri: 'vscode-webview://old/logo.png',
              NewUri: 'vscode-webview://new/logo.png',
            },
          },
        };
      }
      if (method === 'diff.getFile' && params?.path === 'main.go') {
        return {
          diff: {
            Kind: 'text',
            Path: 'main.go',
            Hunks: [],
          },
        };
      }
      return {};
    });

    const { container } = render(<App />);

    sendHostMessage({
      type: 'init',
      view: 'tableLens',
      repoPath: '/repos/grove',
      worktreePath: '/repos/grove',
      repoName: 'grove',
      filePath: 'data.xlsx',
    });
    await waitFor(() => {
      expect(container.querySelector('[data-view="tableLens"]')).toBeTruthy();
      expect(screen.getByRole('button', { name: 'Changed Only' })).toBeTruthy();
    });

    sendHostMessage({
      type: 'init',
      view: 'imageLens',
      repoPath: '/repos/grove',
      worktreePath: '/repos/grove',
      repoName: 'grove',
      filePath: 'logo.png',
    });
    await waitFor(() => {
      expect(container.querySelector('[data-view="imageLens"]')).toBeTruthy();
      expect(screen.getByRole('tab', { name: 'Onion Skin' })).toBeTruthy();
    });

    sendHostMessage({
      type: 'init',
      view: 'semanticLens',
      repoPath: '/repos/grove',
      worktreePath: '/repos/grove',
      repoName: 'grove',
      filePath: 'main.go',
    });
    await waitFor(() => {
      expect(container.querySelector('[data-view="semanticLens"]')).toBeTruthy();
      expect(screen.getByRole('button', { name: 'VS Code Native' })).toBeTruthy();
    });
  });

  it('sends cancelRpc when an AbortSignal aborts an in-flight RPC', async () => {
    const sent: WebviewToHostMessage[] = [];
    window.acquireVsCodeApi = () => ({
      postMessage: vi.fn((msg: WebviewToHostMessage) => {
        sent.push(msg);
      }),
      getState: () => undefined,
      setState: () => {},
    });

    const ctrl = new AbortController();
    const promise = rpc('diff.getFile', { filePath: 'big.ts' }, ctrl.signal);
    ctrl.abort();

    await expect(promise).rejects.toThrow('Request cancelled');
    const rpcMsg = sent.find((m) => m.type === 'rpc');
    const cancelMsg = sent.find((m) => m.type === 'cancelRpc');
    expect(rpcMsg).toBeTruthy();
    expect(cancelMsg).toEqual({
      type: 'cancelRpc',
      id: rpcMsg && rpcMsg.type === 'rpc' ? rpcMsg.id : '',
    });
  });

  it('renders init.initialSnapshot immediately without duplicate repo.loadSnapshot/loadTags and forwards status, oldPath, fullFile, and worktreePath to diff.getFile', async () => {
    const initialSnapshot: RepoSnapshot = {
      Branches: [
        {
          Name: 'feature/perf',
          FullRef: 'refs/heads/feature/perf',
          IsCurrent: true,
          IsRemote: false,
          Ahead: 1,
          Behind: 0,
          HeadSHA: '111aaaa',
        },
      ],
      Tags: [{ Name: 'v1.0.0', HeadSHA: '111aaaa' }],
      Commits: [
        {
          Hash: '111aaaa',
          ShortHash: '111aaaa',
          Author: 'Alice',
          Date: '2026-12-11',
          Subject: 'Speed up webview',
          Refs: ['HEAD -> feature/perf'],
        },
      ],
      HasMore: false,
      Stashes: [],
      Changes: [
        {
          Path: 'src/newName.ts',
          OldPath: 'src/oldName.ts',
          Status: 'R',
          Staged: true,
        },
      ],
      Operation: { Kind: '', InProgress: false, HasConflicts: false },
      Flow: {
        Initialized: false,
        ProductionBranch: 'main',
        DevelopBranch: 'develop',
        FeaturePrefix: 'feature/',
        ReleasePrefix: 'release/',
        HotfixPrefix: 'hotfix/',
        TagPrefix: 'v',
      },
      LFS: { Installed: false, Enabled: false, TotalFiles: 0, PointerCount: 0 },
    };

    const sent = installMockHost((method) => {
      if (method === 'diff.getFile') {
        return {
          Kind: 'text',
          Path: 'src/newName.ts',
          Hunks: [
            {
              Header: '@@ -1,1 +1,1 @@',
              OldStart: 1,
              OldCount: 1,
              NewStart: 1,
              NewCount: 1,
              Lines: [{ Kind: 'addition', Text: 'export const fast = true;', OldLine: 0, NewLine: 1 }],
            },
          ],
        } satisfies FileDiff;
      }
      return {};
    });

    render(<App />);
    sendHostMessage({
      type: 'init',
      view: 'workbench',
      repoPath: '/repos/grove',
      worktreePath: '/worktrees/grove-perf',
      repoName: 'grove',
      initialMode: 'changes',
      initialSnapshot,
    });

    await waitFor(() => {
      expect(screen.getByText('export const fast = true;')).toBeTruthy();
    });

    // Zero duplicate repo.loadSnapshot or repo.loadTags calls when initialSnapshot is provided
    const rpcCalls = sent.filter(
      (m): m is Extract<WebviewToHostMessage, { type: 'rpc' }> => m.type === 'rpc',
    );
    expect(rpcCalls.filter((m) => m.method === 'repo.loadSnapshot')).toHaveLength(0);
    expect(rpcCalls.filter((m) => m.method === 'repo.loadTags')).toHaveLength(0);

    // Tags populated directly from initialSnapshot
    expect(getWorkbenchState().tags).toEqual([{ Name: 'v1.0.0', HeadSHA: '111aaaa' }]);

    // diff.getFile receives worktreePath, status, oldPath, and fullFile
    const diffCall = rpcCalls.find((m) => m.method === 'diff.getFile');
    expect(diffCall?.params).toMatchObject({
      repoPath: '/worktrees/grove-perf',
      path: 'src/newName.ts',
      status: 'R',
      oldPath: 'src/oldName.ts',
      staged: true,
      fullFile: false,
    });

    // Explicit Push mutation opens Push confirmation dialog and passes forceRefresh: true to repo.loadSnapshot with worktreePath
    fireEvent.click(screen.getByRole('button', { name: /Push/i }));
    const pushDialog = await screen.findByRole('dialog', { name: 'Push' });
    fireEvent.click(within(pushDialog).getByRole('button', { name: 'Push' }));
    await waitFor(() => {
      const snapCalls = sent.filter(
        (m): m is Extract<WebviewToHostMessage, { type: 'rpc' }> =>
          m.type === 'rpc' && m.method === 'repo.loadSnapshot',
      );
      expect(snapCalls).toHaveLength(1);
      expect(snapCalls[0].params).toEqual({
        repoPath: '/worktrees/grove-perf',
        forceRefresh: true,
      });
    });
  });

  it('preserves diff and selectedTarget on same-repo contextChanged (SWR zero-flash)', async () => {
    const baseSnapshot: RepoSnapshot = {
      Branches: [
        {
          Name: 'main',
          FullRef: 'refs/heads/main',
          IsCurrent: true,
          IsRemote: false,
          Ahead: 0,
          Behind: 0,
          HeadSHA: 'abc1234',
        },
      ],
      Stashes: [],
      Changes: [{ Path: 'README.md', Status: 'M', Staged: false }],
      Operation: { Kind: '', InProgress: false, HasConflicts: false },
      Flow: {
        Initialized: false,
        ProductionBranch: 'main',
        DevelopBranch: 'develop',
        FeaturePrefix: 'feature/',
        ReleasePrefix: 'release/',
        HotfixPrefix: 'hotfix/',
        TagPrefix: 'v',
      },
      LFS: { Installed: false, Enabled: false, TotalFiles: 0, PointerCount: 0 },
    };

    // Hold second diff.getFile open to prove existing diff stays visible while revalidating
    let diffCalls = 0;
    const pendingResolvers: Array<() => void> = [];
    window.acquireVsCodeApi = () => ({
      postMessage(msg: WebviewToHostMessage) {
        if (msg.type !== 'rpc') return;
        if (msg.method === 'repo.loadSnapshot') {
          queueMicrotask(() => {
            window.dispatchEvent(
              new MessageEvent('message', {
                data: {
                  type: 'rpcResult',
                  id: msg.id,
                  result: baseSnapshot,
                } satisfies HostToWebviewMessage,
              }),
            );
          });
        } else if (msg.method === 'diff.getFile') {
          diffCalls++;
          const respond = () => {
            window.dispatchEvent(
              new MessageEvent('message', {
                data: {
                  type: 'rpcResult',
                  id: msg.id,
                  result: {
                    Kind: 'text',
                    Path: 'README.md',
                    Hunks: [
                      {
                        Header: '@@ -1,1 +1,1 @@',
                        OldStart: 1,
                        OldCount: 1,
                        NewStart: 1,
                        NewCount: 1,
                        Lines: [
                          { Kind: 'addition', Text: 'hello grove', OldLine: 0, NewLine: 1 },
                        ],
                      },
                    ],
                  } satisfies FileDiff,
                } satisfies HostToWebviewMessage,
              }),
            );
          };
          if (diffCalls === 1) {
            queueMicrotask(respond);
          } else {
            pendingResolvers.push(respond);
          }
        }
      },
      getState: () => undefined,
      setState: () => {},
    });

    render(<App />);
    sendHostMessage({
      type: 'init',
      view: 'workbench',
      repoPath: '/repos/grove',
      worktreePath: '/repos/grove',
      repoName: 'grove',
      initialMode: 'changes',
      initialSnapshot: baseSnapshot,
    });

    await waitFor(() => {
      expect(screen.getByText('hello grove')).toBeTruthy();
    });

    // Same-repo contextChanged keeps diff & selectedTarget intact (no flash to loading skeleton)
    sendHostMessage({
      type: 'contextChanged',
      repoPath: '/repos/grove',
      worktreePath: '/repos/grove',
      repoName: 'grove',
    });

    await waitFor(() => {
      expect(pendingResolvers.length).toBe(1);
    });
    expect(getWorkbenchState().selectedTarget).toEqual({ filePath: 'README.md', staged: false });
    expect(getWorkbenchState().diff?.Path).toBe('README.md');
    expect(screen.getByText('hello grove')).toBeTruthy();
    expect(screen.queryByText(/Loading diff/i)).toBeNull();

    await act(async () => {
      pendingResolvers.forEach((fn) => fn());
    });
  });

  it('renders Phase 1 diffPreview immediately with Enhancing pill before Phase 2 rpcResult settles', async () => {
    let diffRpcId = '';
    window.acquireVsCodeApi = () => ({
      postMessage(msg: WebviewToHostMessage) {
        if (msg.type === 'rpc' && msg.method === 'diff.getFile') {
          diffRpcId = msg.id;
        }
      },
      getState: () => undefined,
      setState: () => {},
    });

    render(<App />);
    sendHostMessage({
      type: 'init',
      view: 'semanticLens',
      repoPath: '/repos/grove',
      worktreePath: '/repos/grove',
      repoName: 'grove',
      filePath: 'src/app.ts',
    });

    await waitFor(() => {
      expect(diffRpcId).not.toBe('');
    });

    // Phase 1 preview arrives while Phase 2 is still in flight
    sendHostMessage({
      type: 'diffPreview',
      requestId: diffRpcId,
      repoPath: '/repos/grove',
      path: 'src/app.ts',
      diff: {
        Kind: 'text',
        Path: 'src/app.ts',
        Hunks: [
          {
            Header: '@@ -1,1 +1,1 @@',
            OldStart: 1,
            OldCount: 1,
            NewStart: 1,
            NewCount: 1,
            Lines: [{ Kind: 'addition', Text: 'const previewLine = 1;', OldLine: 0, NewLine: 1 }],
          },
        ],
      },
    });

    expect(screen.getByText('const previewLine = 1;')).toBeTruthy();
    expect(screen.getByText('Enhancing…')).toBeTruthy();

    // Phase 2 full enhanced diff arrives and clears Enhancing pill
    sendHostMessage({
      type: 'rpcResult',
      id: diffRpcId,
      result: {
        Kind: 'text',
        Path: 'src/app.ts',
        Structure: { Language: 'typescript' },
        Hunks: [
          {
            Header: '@@ -1,1 +1,1 @@',
            OldStart: 1,
            OldCount: 1,
            NewStart: 1,
            NewCount: 1,
            Lines: [{ Kind: 'addition', Text: 'const enhancedLine = 2;', OldLine: 0, NewLine: 1 }],
          },
        ],
      } satisfies FileDiff,
    });

    await waitFor(() => {
      expect(screen.getByText('const enhancedLine = 2;')).toBeTruthy();
      expect(screen.queryByText('Enhancing…')).toBeNull();
      expect(screen.getByText('typescript')).toBeTruthy();
    });
  });

  it('shows loading then error+Retry (never clean/empty) on failed initial load in Changes and All Commits, and recovers cleanly', async () => {
    let attempt = 0;
    const pendingSnapIds: string[] = [];
    window.acquireVsCodeApi = () => ({
      postMessage(msg: WebviewToHostMessage) {
        if (msg.type === 'rpc' && msg.method === 'repo.loadSnapshot') {
          attempt++;
          pendingSnapIds.push(msg.id);
        }
      },
      getState: () => undefined,
      setState: () => {},
    });

    render(<App />);
    sendHostMessage({
      type: 'init',
      view: 'workbench',
      repoPath: '/repos/offline',
      worktreePath: '/repos/offline',
      repoName: 'offline',
      initialMode: 'changes',
    });

    // First load in progress: shows loading, never "Working tree is clean" or "No commits found."
    await waitFor(() => {
      expect(pendingSnapIds).toHaveLength(1);
      expect(screen.getByText('Loading repository...')).toBeTruthy();
    });
    expect(screen.queryByText('Working tree is clean')).toBeNull();
    expect(screen.queryByText('No commits found.')).toBeNull();

    // First load fails with offline error.
    sendHostMessage({
      type: 'rpcResult',
      id: pendingSnapIds[0],
      error: { code: -32000, message: 'remote host "build-box" is not connected' },
    });

    await waitFor(() => {
      expect(screen.getByText('Failed to load repository')).toBeTruthy();
      expect(screen.getByText('remote host "build-box" is not connected')).toBeTruthy();
      expect(screen.getByRole('button', { name: 'Retry' })).toBeTruthy();
    });
    expect(screen.queryByText('Working tree is clean')).toBeNull();

    // Switching to All Commits while failed still shows error+Retry, never "No commits found."
    fireEvent.click(screen.getByRole('button', { name: /All Commits/i }));
    expect(screen.getByText('Failed to load repository')).toBeTruthy();
    expect(screen.getByRole('button', { name: 'Retry' })).toBeTruthy();
    expect(screen.queryByText('No commits found.')).toBeNull();

    // Switch back to Local Changes, click Retry, and resolve with a clean snapshot (0 changes).
    fireEvent.click(screen.getByRole('button', { name: /Local Changes/i }));
    fireEvent.click(screen.getByRole('button', { name: 'Retry' }));

    await waitFor(() => {
      expect(attempt).toBe(2);
      expect(pendingSnapIds).toHaveLength(2);
    });

    sendHostMessage({
      type: 'rpcResult',
      id: pendingSnapIds[1],
      result: {
        Branches: [],
        Stashes: [],
        Changes: [],
        Commits: [],
        Operation: { Kind: '', InProgress: false, HasConflicts: false },
        Flow: {
          Initialized: false,
          ProductionBranch: 'main',
          DevelopBranch: 'develop',
          FeaturePrefix: 'feature/',
          ReleasePrefix: 'release/',
          HotfixPrefix: 'hotfix/',
          TagPrefix: 'v',
        },
        LFS: { Installed: false, Enabled: false, TotalFiles: 0, PointerCount: 0 },
      } satisfies RepoSnapshot,
    });

    await waitFor(() => {
      expect(screen.getByText('Working tree is clean')).toBeTruthy();
    });
  });

  it('retains snapshot with persistent stale banner on same-repo refresh failure, but clears snapshot when switching to another failing repo', async () => {
    const repoASnapshot: RepoSnapshot = {
      Branches: [
        {
          Name: 'main',
          FullRef: 'refs/heads/main',
          IsCurrent: true,
          IsRemote: false,
          Ahead: 0,
          Behind: 0,
          HeadSHA: '111aaaa',
        },
      ],
      Stashes: [],
      Changes: [{ Path: 'repo-a-file.ts', Status: 'M', Staged: false }],
      Operation: { Kind: '', InProgress: false, HasConflicts: false },
      Flow: {
        Initialized: false,
        ProductionBranch: 'main',
        DevelopBranch: 'develop',
        FeaturePrefix: 'feature/',
        ReleasePrefix: 'release/',
        HotfixPrefix: 'hotfix/',
        TagPrefix: 'v',
      },
      LFS: { Installed: false, Enabled: false, TotalFiles: 0, PointerCount: 0 },
    };

    window.acquireVsCodeApi = () => ({
      postMessage(msg: WebviewToHostMessage) {
        if (msg.type !== 'rpc') return;
        if (msg.method === 'repo.loadSnapshot') {
          queueMicrotask(() => {
            window.dispatchEvent(
              new MessageEvent('message', {
                data: {
                  type: 'rpcResult',
                  id: msg.id,
                  error: { code: -32000, message: `failed for ${String(msg.params?.repoPath ?? '')}` },
                } satisfies HostToWebviewMessage,
              }),
            );
          });
        } else if (msg.method === 'diff.getFile') {
          queueMicrotask(() => {
            window.dispatchEvent(
              new MessageEvent('message', {
                data: {
                  type: 'rpcResult',
                  id: msg.id,
                  result: { Kind: 'text', Path: 'repo-a-file.ts', Hunks: [] },
                } satisfies HostToWebviewMessage,
              }),
            );
          });
        }
      },
      getState: () => undefined,
      setState: () => {},
    });

    render(<App />);
    sendHostMessage({
      type: 'init',
      view: 'workbench',
      repoPath: '/repos/repo-a',
      worktreePath: '/repos/repo-a',
      repoName: 'repo-a',
      initialMode: 'changes',
      initialSnapshot: repoASnapshot,
    });

    await waitFor(() => {
      expect(screen.getAllByText('repo-a-file.ts').length).toBeGreaterThan(0);
    });

    // Trigger same-repo refresh that fails -> retains repo-a snapshot + shows persistent stale banner.
    sendHostMessage({
      type: 'contextChanged',
      repoPath: '/repos/repo-a',
      worktreePath: '/repos/repo-a',
      repoName: 'repo-a',
    });

    await waitFor(() => {
      expect(screen.getByText('Showing stale data')).toBeTruthy();
      expect(screen.getByText(/failed for \/repos\/repo-a/)).toBeTruthy();
      expect(screen.getByRole('button', { name: 'Retry' })).toBeTruthy();
    });
    expect(screen.getAllByText('repo-a-file.ts').length).toBeGreaterThan(0);

    // Switching to another repo whose load fails must NOT show repo-a's snapshot.
    sendHostMessage({
      type: 'contextChanged',
      repoPath: '/repos/repo-b',
      worktreePath: '/repos/repo-b',
      repoName: 'repo-b',
    });

    await waitFor(() => {
      expect(screen.getByText('Failed to load repository')).toBeTruthy();
      expect(screen.getByText('failed for /repos/repo-b')).toBeTruthy();
    });
    expect(screen.queryByText('repo-a-file.ts')).toBeNull();
    expect(screen.queryByText('Showing stale data')).toBeNull();
    expect(screen.queryByText('Working tree is clean')).toBeNull();
  });

  it('isolates selection across History and Local Changes for same-name and different-name files (repeated twice)', async () => {
    const snap: RepoSnapshot = {
      Branches: [
        {
          Name: 'main',
          FullRef: 'refs/heads/main',
          IsCurrent: true,
          IsRemote: false,
          Ahead: 0,
          Behind: 0,
          HeadSHA: 'c1111111',
        },
      ],
      Commits: [
        {
          Hash: 'c1111111',
          ShortHash: 'c111111',
          Author: 'Alice',
          Date: '2026-12-11',
          Subject: 'Touch README and history-only file',
          Refs: ['HEAD -> main'],
        },
      ],
      HasMore: false,
      Stashes: [],
      Changes: [
        { Path: 'README.md', Status: 'M', Staged: false },
        { Path: 'local-only.ts', Status: 'M', Staged: false },
      ],
      Operation: { Kind: '', InProgress: false, HasConflicts: false },
      Flow: {
        Initialized: false,
        ProductionBranch: 'main',
        DevelopBranch: 'develop',
        FeaturePrefix: 'feature/',
        ReleasePrefix: 'release/',
        HotfixPrefix: 'hotfix/',
        TagPrefix: 'v',
      },
      LFS: { Installed: false, Enabled: false, TotalFiles: 0, PointerCount: 0 },
    };

    const diffRequests: Array<Record<string, unknown>> = [];
    installMockHost((method, params) => {
      if (method === 'diff.getCommitFiles') {
        return {
          files: [
            { Path: 'README.md', Status: 'M', Staged: false },
            { Path: 'history-only.ts', Status: 'A', Staged: false },
          ],
        };
      }
      if (method === 'diff.getFile') {
        diffRequests.push(params ?? {});
        const kind = String(params?.kind ?? 'working');
        const path = String(params?.path ?? '');
        return {
          Kind: 'text',
          Path: path,
          Hunks: [
            {
              Header: '@@ -1,1 +1,1 @@',
              OldStart: 1,
              OldCount: 1,
              NewStart: 1,
              NewCount: 1,
              Lines: [
                {
                  Kind: 'addition',
                  Text: `${kind}:${path}:${String(params?.commitHash ?? '')}`,
                  OldLine: 0,
                  NewLine: 1,
                },
              ],
            },
          ],
        } satisfies FileDiff;
      }
      return {};
    });

    const { container } = render(<App />);
    sendHostMessage({
      type: 'init',
      view: 'workbench',
      repoPath: '/repos/grove',
      worktreePath: '/repos/grove',
      repoName: 'grove',
      initialMode: 'changes',
      initialSnapshot: snap,
    });

    await waitFor(() => {
      expect(screen.getByText('working:README.md:')).toBeTruthy();
    });

    // Repeat twice: same-name file (README.md) on pass 1, different-name file (history-only.ts) on pass 2
    for (const commitFile of ['README.md', 'history-only.ts']) {
      fireEvent.click(screen.getByRole('button', { name: /All Commits/i }));

      let fileRow: Element | null = null;
      await waitFor(() => {
        fileRow =
          Array.from(container.querySelectorAll('.g-files-pane .g-tree-row')).find((el) =>
            el.textContent?.includes(commitFile),
          ) ?? null;
        expect(fileRow).toBeTruthy();
      });
      fireEvent.click(fileRow!);

      await waitFor(() => {
        expect(screen.getByText(`commit:${commitFile}:c1111111`)).toBeTruthy();
      });

      const beforeSwitch = diffRequests.length;
      fireEvent.click(screen.getByRole('button', { name: /Local Changes/i }));

      await waitFor(() => {
        expect(screen.getByText('working:README.md:')).toBeTruthy();
      });

      expect(getWorkbenchState().selectedTarget).toEqual({
        filePath: 'README.md',
        staged: false,
      });
      const workingReq = diffRequests.slice(beforeSwitch).at(-1);
      expect(workingReq).toMatchObject({
        kind: 'working',
        path: 'README.md',
        staged: false,
      });
      expect(workingReq?.commitHash).toBeUndefined();

      const selectedRows = container.querySelectorAll('.g-files-pane .g-tree-row.is-selected');
      expect(selectedRows).toHaveLength(1);
      expect(selectedRows[0].textContent).toContain('README.md');
      const diffHeaderTitle = container.querySelector('.g-diff-pane .g-subheader .g-mono');
      expect(diffHeaderTitle?.textContent).toBe('README.md');
    }
  });

  it('clears stale compare diff when switching from Compare to Local Changes (with and without working changes)', async () => {
    const makeSnap = (changes: RepoSnapshot['Changes']): RepoSnapshot => ({
      Branches: [
        {
          Name: 'main',
          FullRef: 'refs/heads/main',
          IsCurrent: true,
          IsRemote: false,
          Ahead: 0,
          Behind: 0,
          HeadSHA: 'bbb22222',
        },
      ],
      Commits: [
        {
          Hash: 'bbb22222',
          ShortHash: 'bbb2222',
          Author: 'Alice',
          Date: '2026-12-11',
          Subject: 'Commit B',
          Refs: ['HEAD -> main'],
        },
        {
          Hash: 'aaa11111',
          ShortHash: 'aaa1111',
          Author: 'Alice',
          Date: '2026-12-10',
          Subject: 'Commit A',
        },
      ],
      HasMore: false,
      Stashes: [],
      Changes: changes,
      Operation: { Kind: '', InProgress: false, HasConflicts: false },
      Flow: {
        Initialized: false,
        ProductionBranch: 'main',
        DevelopBranch: 'develop',
        FeaturePrefix: 'feature/',
        ReleasePrefix: 'release/',
        HotfixPrefix: 'hotfix/',
        TagPrefix: 'v',
      },
      LFS: { Installed: false, Enabled: false, TotalFiles: 0, PointerCount: 0 },
    });

    installMockHost((method, params) => {
      if (method === 'diff.getRangeDiff') {
        return { files: [{ Path: 'compare.ts', Status: 'M', Staged: false }] };
      }
      if (method === 'diff.getFile') {
        return {
          Kind: 'text',
          Path: String(params?.path ?? ''),
          Hunks: [
            {
              Header: '@@ -1,1 +1,1 @@',
              OldStart: 1,
              OldCount: 1,
              NewStart: 1,
              NewCount: 1,
              Lines: [
                {
                  Kind: 'addition',
                  Text: `${String(params?.kind)}:${String(params?.path)}`,
                  OldLine: 0,
                  NewLine: 1,
                },
              ],
            },
          ],
        } satisfies FileDiff;
      }
      return {};
    });

    render(<App />);
    sendHostMessage({
      type: 'init',
      view: 'workbench',
      repoPath: '/repos/grove',
      worktreePath: '/repos/grove',
      repoName: 'grove',
      initialMode: 'compare',
      refA: 'aaa11111',
      refB: 'bbb22222',
      initialSnapshot: makeSnap([{ Path: 'local.ts', Status: 'M', Staged: false }]),
    });

    await waitFor(() => {
      expect(screen.getByText('range:compare.ts')).toBeTruthy();
    });

    // Switch to Local Changes with a working-tree file -> loads working diff, drops compare refA/refB
    fireEvent.click(screen.getByRole('button', { name: /Local Changes/i }));
    await waitFor(() => {
      expect(screen.getByText('working:local.ts')).toBeTruthy();
    });
    expect(getWorkbenchState().selectedTarget).toEqual({ filePath: 'local.ts', staged: false });

    // Switch back to Compare, then refresh snapshot to clean working tree and switch to Local Changes
    fireEvent.click(screen.getByRole('button', { name: /Compare A↔B/i }));
    await waitFor(() => {
      expect(screen.getByText('range:compare.ts')).toBeTruthy();
    });

    sendHostMessage({
      type: 'snapshotPrefetched',
      repoPath: '/repos/grove',
      worktreePath: '/repos/grove',
      snapshot: makeSnap([]),
    });

    fireEvent.click(screen.getByRole('button', { name: /Local Changes/i }));
    await waitFor(() => {
      expect(screen.getByText('Working tree is clean')).toBeTruthy();
    });
    expect(getWorkbenchState().selectedTarget).toBeNull();
    expect(getWorkbenchState().diff).toBeNull();
    expect(screen.queryByText('range:compare.ts')).toBeNull();
  });

  it('resets tableOpts when switching files and closes auth modal on Escape', async () => {
    const diffCalls: Array<Record<string, unknown>> = [];
    const makeTableDiff = (file: string, col: string): FileDiff => ({
      Kind: 'table',
      Path: file,
      Table: {
        Sheets: [
          {
            Name: 'Sheet1',
            Columns: [{ Name: col }],
            Rows: [
              {
                Key: '1',
                OldRow: 1,
                NewRow: 1,
                Status: 'modified',
                Cells: [{ Old: '1', New: '2', Changed: true }],
              },
            ],
            Added: 0,
            Removed: 0,
            Modified: 1,
            Moved: 0,
          },
        ],
      },
    });
    const snap: RepoSnapshot = {
      Branches: [
        { Name: 'main', FullRef: 'refs/heads/main', IsCurrent: true, IsRemote: false, Ahead: 0, Behind: 0, HeadSHA: '1' },
      ],
      Stashes: [],
      Changes: [
        { Path: 'a.csv', Status: 'M', Staged: false },
        { Path: 'b.csv', Status: 'M', Staged: false },
      ],
      Operation: { Kind: '', InProgress: false, HasConflicts: false },
      Flow: { Initialized: false, ProductionBranch: 'main', DevelopBranch: 'develop', FeaturePrefix: 'feature/', ReleasePrefix: 'release/', HotfixPrefix: 'hotfix/', TagPrefix: 'v' },
      LFS: { Installed: false, Enabled: false, TotalFiles: 0, PointerCount: 0 },
    };

    const sent = installMockHost((method, params) => {
      if (method === 'diff.getFile') {
        diffCalls.push(params ?? {});
        const p = String(params?.path ?? '');
        return makeTableDiff(p, p === 'a.csv' ? 'hero_id' : 'item_id');
      }
      if (method === 'auth.credentialsList') {
        return { helper: { Helper: 'osxkeychain', DefaultHelper: 'osxkeychain', OSStoreDetected: true }, entries: [] };
      }
      if (method === 'auth.sshKeysList') return [];
      return {};
    });

    render(<App />);
    sendHostMessage({
      type: 'init',
      view: 'workbench',
      repoPath: '/repos/grove',
      worktreePath: '/repos/grove',
      repoName: 'grove',
      initialMode: 'changes',
      initialSnapshot: snap,
    });

    await waitFor(() => expect(screen.getByLabelText('Key column')).toBeTruthy());
    fireEvent.change(screen.getByLabelText('Key column'), { target: { value: 'col:hero_id' } });
    await waitFor(() => expect(diffCalls.some((c) => c.path === 'a.csv' && Array.isArray(c.keys))).toBe(true));

    // Switch to b.csv -> first diff.getFile for b.csv must NOT carry hero_id or format from a.csv
    fireEvent.click(screen.getByText('b.csv'));
    await waitFor(() => expect(diffCalls.some((c) => c.path === 'b.csv')).toBe(true));
    const bCalls = diffCalls.filter((c) => c.path === 'b.csv');
    expect(bCalls[0].keys).toBeUndefined();
    expect(bCalls[0].format).toBeUndefined();

    // Settings gear routes directly to singleton Settings panel (no nested Workbench modal);
    // Health modal from More menu still closes on Escape and restores focus to More button.
    const gearBtn = screen.getByRole('button', { name: 'Grove Settings' });
    fireEvent.click(gearBtn);
    expect(sent).toContainEqual({ type: 'openVSCodeAction', action: 'openSettings' });

    const moreBtn = screen.getByRole('button', { name: 'More repository actions' });
    fireEvent.click(moreBtn);
    expect(screen.queryByRole('menuitem', { name: /Git & Auth Settings/i })).toBeNull();
    fireEvent.click(screen.getByRole('menuitem', { name: /Repository Health Check/i }));
    await waitFor(() => expect(getWorkbenchState().healthOpen).toBe(true));
    fireEvent.keyDown(window, { key: 'Escape' });
    expect(getWorkbenchState().healthOpen).toBe(false);
    expect(document.activeElement).toBe(moreBtn);
  });

  it('scopes tableOpts by staged state, sends alignByRow for Row #, and fetches raw text on demand without mutating global fullFile (F-17/F-18/F-19)', async () => {
    const diffCalls: Array<Record<string, unknown>> = [];
    const makeTableDiff = (staged: boolean, raw?: string): FileDiff => ({
      Kind: 'table',
      Path: 'a.csv',
      Raw: raw,
      Table: {
        Sheets: [
          {
            Name: 'Sheet1',
            KeyColumn: 'id',
            Columns: [{ Name: 'id' }, { Name: 'val' }],
            Rows: [
              {
                Key: '1',
                OldRow: 1,
                NewRow: 1,
                Status: 'modified',
                Cells: [
                  { Old: '1', New: '1', Changed: false },
                  { Old: staged ? 's0' : 'u0', New: staged ? 's1' : 'u1', Changed: true },
                ],
              },
            ],
            Added: 0,
            Removed: 0,
            Modified: 1,
            Moved: 0,
          },
        ],
      },
    });
    const snap: RepoSnapshot = {
      Branches: [{ Name: 'main', FullRef: 'refs/heads/main', IsCurrent: true, IsRemote: false, Ahead: 0, Behind: 0, HeadSHA: '1' }],
      Stashes: [],
      Changes: [
        { Path: 'a.csv', Status: 'M', Staged: false },
        { Path: 'a.csv', Status: 'M', Staged: true },
      ],
      Operation: { Kind: '', InProgress: false, HasConflicts: false },
      Flow: { Initialized: false, ProductionBranch: 'main', DevelopBranch: 'develop', FeaturePrefix: 'feature/', ReleasePrefix: 'release/', HotfixPrefix: 'hotfix/', TagPrefix: 'v' },
      LFS: { Installed: false, Enabled: false, TotalFiles: 0, PointerCount: 0 },
    };

    installMockHost((method, params) => {
      if (method === 'diff.getFile') {
        diffCalls.push(params ?? {});
        const staged = Boolean(params?.staged);
        return makeTableDiff(staged, params?.fullFile ? 'id,val\n1,u1' : undefined);
      }
      return {};
    });

    render(<App />);
    sendHostMessage({
      type: 'init',
      view: 'workbench',
      repoPath: '/repos/grove',
      worktreePath: '/repos/grove',
      repoName: 'grove',
      initialMode: 'changes',
      initialSnapshot: snap,
    });

    await waitFor(() => expect(screen.getByText('u1')).toBeTruthy());

    // Select Row # on unstaged a.csv -> sends alignByRow: true, omits keys, stays selected
    fireEvent.change(screen.getByLabelText('Key column'), { target: { value: 'row' } });
    await waitFor(() =>
      expect(diffCalls.some((c) => c.staged === false && c.alignByRow === true && c.keys === undefined)).toBe(true),
    );
    expect((screen.getByLabelText('Key column') as HTMLSelectElement).value).toBe('row');

    // Click Raw on unstaged a.csv -> fetches fullFile: true without toggling global diffOptions.fullFile
    fireEvent.click(screen.getByRole('button', { name: 'Raw' }));
    await waitFor(() => expect(screen.getByText(/id,val/)).toBeTruthy());
    expect(diffCalls.some((c) => c.staged === false && c.fullFile === true)).toBe(true);
    expect(getWorkbenchState().diffOptions.fullFile).toBe(false);

    // Switch to staged a.csv (same filePath!) -> resets tableOpts and remounts TableLens to Auto + Table view
    const rows = screen.getAllByText('a.csv');
    fireEvent.click(rows[1]);
    await waitFor(() => expect(diffCalls.some((c) => c.staged === true)).toBe(true));
    const stagedCall = diffCalls.find((c) => c.staged === true)!;
    expect(stagedCall.alignByRow).toBe(false);
    expect(stagedCall.keys).toBeUndefined();
    expect(stagedCall.fullFile).toBe(false);
    await waitFor(() => expect((screen.getByLabelText('Key column') as HTMLSelectElement).value).toBe('auto'));
  });

  it('sends ready once on root ErrorBoundary retry and reloads on delayed duplicate init (R-02)', async () => {
    vi.spyOn(console, 'error').mockImplementation(() => {});
    const sent: WebviewToHostMessage[] = [];
    let snapshotCount = 0;
    const makeSnap = (file: string): RepoSnapshot => ({
      Branches: [{ Name: 'main', FullRef: 'refs/heads/main', IsCurrent: true, IsRemote: false, Ahead: 0, Behind: 0, HeadSHA: '1' }],
      Stashes: [],
      Changes: [{ Path: file, Status: 'M', Staged: false }],
      Operation: { Kind: '', InProgress: false, HasConflicts: false },
      Flow: { Initialized: false, ProductionBranch: 'main', DevelopBranch: 'develop', FeaturePrefix: 'feature/', ReleasePrefix: 'release/', HotfixPrefix: 'hotfix/', TagPrefix: 'v' },
      LFS: { Installed: false, Enabled: false, TotalFiles: 0, PointerCount: 0 },
    });

    window.acquireVsCodeApi = () => ({
      postMessage(msg: WebviewToHostMessage) {
        sent.push(msg);
        if (msg.type === 'rpc' && msg.method === 'repo.loadSnapshot') {
          snapshotCount += 1;
          const file = snapshotCount === 1 ? 'first.ts' : 'second.ts';
          queueMicrotask(() => {
            window.dispatchEvent(
              new MessageEvent('message', {
                data: { type: 'rpcResult', id: msg.id, result: makeSnap(file) } satisfies HostToWebviewMessage,
              }),
            );
          });
        } else if (msg.type === 'rpc' && msg.method === 'diff.getFile') {
          queueMicrotask(() => {
            window.dispatchEvent(
              new MessageEvent('message', {
                data: {
                  type: 'rpcResult',
                  id: msg.id,
                  result: { Kind: 'text', Path: String(msg.params?.path ?? ''), Hunks: [] },
                } satisfies HostToWebviewMessage,
              }),
            );
          });
        }
      },
      getState: () => undefined,
      setState: () => {},
    });

    let shouldCrash = true;
    function GuardedApp() {
      if (shouldCrash) throw new Error('boom');
      return <App />;
    }

    render(
      <ErrorBoundary onReset={() => resetWorkbenchStore()}>
        <GuardedApp />
      </ErrorBoundary>,
    );
    expect(screen.getByRole('alert')).toBeTruthy();

    shouldCrash = false;
    fireEvent.click(screen.getByRole('button', { name: 'Retry' }));
    expect(sent.filter((m) => m.type === 'ready')).toHaveLength(1);

    const initMsg: HostToWebviewMessage = {
      type: 'init',
      view: 'workbench',
      repoPath: '/repos/grove',
      worktreePath: '/repos/grove',
      repoName: 'grove',
      initialMode: 'changes',
    };
    sendHostMessage(initMsg);
    await waitFor(() => expect(screen.getByText('first.ts')).toBeTruthy());
    expect(snapshotCount).toBe(1);

    // Delayed duplicate init without initialSnapshot must trigger a reload instead of hanging
    sendHostMessage({ ...initMsg });
    await waitFor(() => expect(screen.getByText('second.ts')).toBeTruthy());
    expect(snapshotCount).toBe(2);
    expect(screen.queryByText('Loading repository...')).toBeNull();
  });

  it('applies init.fileTreeMode, preserves it across mode switches, and updates on fileTreeModeChanged', async () => {
    const sent = installMockHost((method) => {
      if (method === 'diff.getFile') {
        return { Kind: 'text', Path: 'src/app.ts', Hunks: [] } satisfies FileDiff;
      }
      if (method === 'history.listCommits') {
        return { commits: [], hasMore: false };
      }
      return {};
    });

    const snap: RepoSnapshot = {
      Branches: [{ Name: 'main', FullRef: 'refs/heads/main', IsCurrent: true, IsRemote: false, Ahead: 0, Behind: 0, HeadSHA: '1' }],
      Stashes: [],
      Changes: [{ Path: 'src/app.ts', Status: 'M', Staged: false }],
      Operation: { Kind: '', InProgress: false, HasConflicts: false },
      Flow: { Initialized: false, ProductionBranch: 'main', DevelopBranch: 'develop', FeaturePrefix: 'feature/', ReleasePrefix: 'release/', HotfixPrefix: 'hotfix/', TagPrefix: 'v' },
      LFS: { Installed: false, Enabled: false, TotalFiles: 0, PointerCount: 0 },
    };

    const { container } = render(<App />);
    sendHostMessage({
      type: 'init',
      view: 'workbench',
      repoPath: '/repos/grove',
      worktreePath: '/repos/grove',
      repoName: 'grove',
      initialMode: 'changes',
      fileTreeMode: false,
      initialSnapshot: snap,
    });

    const filesPane = () => container.querySelector('.g-files-pane') as HTMLElement;
    await waitFor(() => {
      expect(screen.getByRole('button', { name: 'Switch to tree view' })).toBeTruthy();
      expect(filesPane().textContent).toContain('src/app.ts');
    });

    fireEvent.click(screen.getByRole('button', { name: /All Commits/i }));
    await waitFor(() => {
      expect(container.querySelector('.g-files-pane')).toBeNull();
    });
    fireEvent.click(screen.getByRole('button', { name: /Local Changes/i }));
    await waitFor(() => {
      expect(screen.getByRole('button', { name: 'Switch to tree view' })).toBeTruthy();
      expect(filesPane().textContent).toContain('src/app.ts');
    });

    sendHostMessage({ type: 'fileTreeModeChanged', enabled: true });
    await waitFor(() => {
      expect(screen.getByRole('button', { name: 'Switch to flat list' })).toBeTruthy();
      expect(filesPane().textContent).not.toContain('src/app.ts');
      expect(filesPane().textContent).toContain('src');
      expect(filesPane().textContent).toContain('app.ts');
    });
    expect(sent.some((m) => m.type === 'setFileTreeMode')).toBe(false);
  });
});
