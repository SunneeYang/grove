import { act, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { describe, expect, it, vi } from 'vitest';
import { CommitGraphStage } from '../components/CommitGraphStage';
import { getWorkbenchState, patchWorkbenchState } from '../store/useWorkbenchStore';
import type { CommitItem, HostToWebviewMessage, RepoSnapshot, WebviewToHostMessage } from '../types';

function makeSnapshot(commits: CommitItem[], hasMore = false): RepoSnapshot {
  return {
    Branches: [
      {
        Name: 'main',
        FullRef: 'refs/heads/main',
        Upstream: 'origin/main',
        IsCurrent: true,
        IsRemote: false,
        Ahead: 1,
        Behind: 0,
        HeadSHA: commits[0]?.Hash ?? '',
      },
    ],
    Commits: commits,
    HasMore: hasMore,
    Stashes: [],
    Changes: [],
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

describe('CommitGraphStage snapshot sync and live Push refresh', () => {
  it('consumes snapshot.Commits without redundant history.listCommits and updates refs live after Push', async () => {
    const sent = installMockHost((method) => {
      if (method === 'diff.getCommitFiles') return { files: [] };
      return {};
    });

    const headBeforePush: CommitItem = {
      Hash: 'aaaa1111aaaa1111',
      ShortHash: 'aaaa111',
      Author: 'Alice',
      Date: '2026-12-11',
      Subject: 'Fix stale commit graph after push',
      Refs: ['HEAD -> main'],
    };
    const parentBeforePush: CommitItem = {
      Hash: 'bbbb2222bbbb2222',
      ShortHash: 'bbbb222',
      Author: 'Alice',
      Date: '2026-12-10',
      Subject: 'Initial commit',
      Refs: ['origin/main'],
    };

    patchWorkbenchState({
      repoPath: '/repos/grove',
      worktreePath: '/worktrees/grove-wt',
      repoName: 'grove',
      snapshot: makeSnapshot([headBeforePush, parentBeforePush], true),
      snapshotRevision: 1,
    });

    render(<CommitGraphStage onRefresh={vi.fn()} onReloadDiffOptions={vi.fn()} />);

    // Renders commits immediately from snapshot without firing history.listCommits
    await waitFor(() => {
      expect(screen.getAllByText('Fix stale commit graph after push').length).toBeGreaterThan(0);
    });
    const listCommitCalls = sent.filter(
      (m) => m.type === 'rpc' && m.method === 'history.listCommits',
    );
    expect(listCommitCalls).toHaveLength(0);

    // Commit files RPC uses worktreePath as effective repoPath
    await waitFor(() => {
      const filesCall = sent.find((m) => m.type === 'rpc' && m.method === 'diff.getCommitFiles');
      expect(filesCall && filesCall.type === 'rpc' ? filesCall.params : undefined).toEqual({
        repoPath: '/worktrees/grove-wt',
        commitHash: 'aaaa1111aaaa1111',
      });
    });

    // Selected commit starts with HEAD -> main (not yet origin/main)
    expect(getWorkbenchState().selectedCommit?.Refs).toEqual(['HEAD -> main']);

    // Simulate snapshot refresh after Push: origin/main moves up to HEAD
    const headAfterPush: CommitItem = {
      ...headBeforePush,
      Refs: ['HEAD -> main', 'origin/main'],
    };
    const parentAfterPush: CommitItem = {
      ...parentBeforePush,
      Refs: [],
    };

    act(() => {
      patchWorkbenchState({
        snapshot: makeSnapshot([headAfterPush, parentAfterPush], true),
        snapshotRevision: 2,
      });
    });

    await waitFor(() => {
      expect(getWorkbenchState().selectedCommit?.Hash).toBe('aaaa1111aaaa1111');
      expect(getWorkbenchState().selectedCommit?.Refs).toEqual(['HEAD -> main', 'origin/main']);
    });

    // Still zero redundant history.listCommits calls in default Date view
    expect(sent.filter((m) => m.type === 'rpc' && m.method === 'history.listCommits')).toHaveLength(
      0,
    );
    // And origin/main badge is rendered on the graph row
    expect(screen.getByText('origin/main')).toBeTruthy();
  });

  it('re-fetches topo view when snapshotRevision increments after a mutation', async () => {
    let callCount = 0;
    const sent = installMockHost((method) => {
      if (method === 'history.listCommits') {
        callCount++;
        return {
          commits: [
            {
              Hash: 'cccc3333cccc3333',
              ShortHash: 'cccc333',
              Author: 'Bob',
              Date: '2026-12-11',
              Subject: callCount === 1 ? 'Before push' : 'After push',
              Refs: callCount === 1 ? ['HEAD -> main'] : ['HEAD -> main', 'origin/main'],
            },
          ],
          hasMore: false,
        };
      }
      if (method === 'diff.getCommitFiles') return { files: [] };
      return {};
    });

    patchWorkbenchState({
      repoPath: '/repos/grove',
      worktreePath: '/repos/grove',
      repoName: 'grove',
      snapshot: makeSnapshot([], false),
      snapshotRevision: 1,
    });

    render(<CommitGraphStage onRefresh={vi.fn()} onReloadDiffOptions={vi.fn()} />);

    fireEvent.click(screen.getByRole('button', { name: 'Topo' }));
    await waitFor(() => {
      expect(screen.getAllByText('Before push').length).toBeGreaterThan(0);
    });

    act(() => {
      patchWorkbenchState({ snapshotRevision: 2 });
    });

    await waitFor(() => {
      expect(screen.getAllByText('After push').length).toBeGreaterThan(0);
      expect(screen.getByText('origin/main')).toBeTruthy();
    });

    const topoCalls = sent.filter((m) => m.type === 'rpc' && m.method === 'history.listCommits');
    expect(topoCalls).toHaveLength(2);
  });

  it('surfaces error+Retry on search and commit-files failures instead of collapsing to empty', async () => {
    let searchFail = true;
    let filesFail = true;
    window.acquireVsCodeApi = () => ({
      postMessage(msg: WebviewToHostMessage) {
        if (msg.type !== 'rpc') return;
        queueMicrotask(() => {
          if (msg.method === 'history.searchCommits') {
            window.dispatchEvent(
              new MessageEvent('message', {
                data: searchFail
                  ? ({
                      type: 'rpcResult',
                      id: msg.id,
                      error: { code: -32000, message: 'search timed out' },
                    } satisfies HostToWebviewMessage)
                  : ({
                      type: 'rpcResult',
                      id: msg.id,
                      result: {
                        commits: [
                          {
                            Hash: 'dddd4444dddd4444',
                            ShortHash: 'dddd444',
                            Author: 'Alice',
                            Date: '2026-12-11',
                            Subject: 'Found after retry',
                          },
                        ],
                      },
                    } satisfies HostToWebviewMessage),
              }),
            );
          } else if (msg.method === 'diff.getCommitFiles') {
            window.dispatchEvent(
              new MessageEvent('message', {
                data: filesFail
                  ? ({
                      type: 'rpcResult',
                      id: msg.id,
                      error: { code: -32000, message: 'commit files unavailable' },
                    } satisfies HostToWebviewMessage)
                  : ({
                      type: 'rpcResult',
                      id: msg.id,
                      result: {
                        files: [{ Path: 'src/fixed.ts', Status: 'M', Staged: false }],
                      },
                    } satisfies HostToWebviewMessage),
              }),
            );
          }
        });
      },
      getState: () => undefined,
      setState: () => {},
    });

    const initialCommit: CommitItem = {
      Hash: 'aaaa1111aaaa1111',
      ShortHash: 'aaaa111',
      Author: 'Alice',
      Date: '2026-12-11',
      Subject: 'Initial commit',
    };
    patchWorkbenchState({
      repoPath: '/repos/grove',
      worktreePath: '/repos/grove',
      repoName: 'grove',
      snapshot: makeSnapshot([initialCommit], false),
      snapshotRevision: 1,
    });

    render(<CommitGraphStage onRefresh={vi.fn()} onReloadDiffOptions={vi.fn()} />);

    // Commit files failure displays inline error + Retry.
    await waitFor(() => {
      expect(screen.getByText(/Failed to load files: commit files unavailable/)).toBeTruthy();
    });

    filesFail = false;
    fireEvent.click(screen.getByRole('button', { name: 'Retry' }));
    await waitFor(() => {
      expect(screen.getByText('src/fixed.ts')).toBeTruthy();
    });

    // Search failure displays inline error + Retry, never "No commits found."
    fireEvent.change(screen.getByLabelText('Search commits by SHA or message'), {
      target: { value: 'retry' },
    });
    await waitFor(() => {
      expect(screen.getByText('Failed to load commits')).toBeTruthy();
      expect(screen.getByText('search timed out')).toBeTruthy();
    });
    expect(screen.queryByText('No commits found.')).toBeNull();

    searchFail = false;
    fireEvent.click(screen.getByRole('button', { name: 'Retry' }));
    await waitFor(() => {
      expect(screen.getAllByText('Found after retry').length).toBeGreaterThan(0);
    });
  });
});
