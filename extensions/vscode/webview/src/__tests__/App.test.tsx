import { act, render, screen, waitFor } from '@testing-library/react';
import { describe, expect, it, vi } from 'vitest';
import { App } from '../App';
import type { HostToWebviewMessage, WebviewToHostMessage } from '../types';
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
});
