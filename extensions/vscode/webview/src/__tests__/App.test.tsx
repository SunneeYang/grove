import { act, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { describe, expect, it, vi } from 'vitest';
import { App } from '../App';
import { getWorkbenchState } from '../store/useWorkbenchStore';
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
      expect(screen.getByText('Grove: Git & Auth')).toBeTruthy();
      expect(screen.getByRole('tab', { name: /Git & Auth/i }).getAttribute('aria-selected')).toBe(
        'true',
      );
      expect(
        screen.getByRole('tab', { name: /Hosts & Sharing/i }).getAttribute('aria-selected'),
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

    // Explicit Push mutation passes forceRefresh: true to repo.loadSnapshot with worktreePath
    fireEvent.click(screen.getByRole('button', { name: /Push/i }));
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
});
