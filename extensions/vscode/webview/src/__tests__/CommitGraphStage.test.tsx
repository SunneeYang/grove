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
      mode: 'graph',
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

  it('paginates search results via history.searchCommits with query and skip on Load More', async () => {
    const sent = installMockHost((method, params) => {
      if (method === 'history.searchCommits') {
        if (params?.skip === 0) {
          return {
            commits: [
              {
                Hash: '1111aaaa1111aaaa',
                ShortHash: '1111aaa',
                Author: 'Alice',
                Date: '2026-12-11',
                Subject: 'needle match 1',
              },
              {
                Hash: '2222bbbb2222bbbb',
                ShortHash: '2222bbb',
                Author: 'Alice',
                Date: '2026-12-10',
                Subject: 'needle match 2',
              },
            ],
            hasMore: true,
          };
        }
        return {
          commits: [
            {
              Hash: '3333cccc3333cccc',
              ShortHash: '3333ccc',
              Author: 'Alice',
              Date: '2026-12-09',
              Subject: 'needle match 3',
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
      mode: 'graph',
      snapshot: makeSnapshot([], false),
      snapshotRevision: 1,
    });

    render(<CommitGraphStage onRefresh={vi.fn()} onReloadDiffOptions={vi.fn()} />);

    const input = screen.getByLabelText('Search commits by SHA or message');
    fireEvent.change(input, { target: { value: 'needle' } });

    await waitFor(() => {
      expect(screen.getAllByText('needle match 1').length).toBeGreaterThan(0);
      expect(screen.getByRole('button', { name: 'Load More Commits' })).toBeTruthy();
    });

    fireEvent.click(screen.getByRole('button', { name: 'Load More Commits' }));

    await waitFor(() => {
      expect(screen.getAllByText('needle match 3').length).toBeGreaterThan(0);
      expect(screen.queryByRole('button', { name: 'Load More Commits' })).toBeNull();
    });

    const searchCalls = sent.filter(
      (m): m is Extract<WebviewToHostMessage, { type: 'rpc' }> =>
        m.type === 'rpc' && m.method === 'history.searchCommits',
    );
    expect(searchCalls).toHaveLength(2);
    expect(searchCalls[1].params).toMatchObject({
      repoPath: '/repos/grove',
      query: 'needle',
      sort: 'date',
      limit: 200,
      skip: 2,
    });
    expect(sent.filter((m) => m.type === 'rpc' && m.method === 'history.listCommits')).toHaveLength(0);
  });

  it('aborts and discards late loadMore response when search query changes mid-flight', async () => {
    const sent: WebviewToHostMessage[] = [];
    let staleLoadMoreId = '';
    window.acquireVsCodeApi = () => ({
      postMessage(msg: WebviewToHostMessage) {
        sent.push(msg);
        if (msg.type !== 'rpc') return;
        if (msg.method === 'diff.getCommitFiles') {
          queueMicrotask(() => {
            window.dispatchEvent(
              new MessageEvent('message', {
                data: { type: 'rpcResult', id: msg.id, result: { files: [] } } satisfies HostToWebviewMessage,
              }),
            );
          });
          return;
        }
        if (msg.method === 'history.searchCommits') {
          if (msg.params?.query === 'alpha' && msg.params?.skip === 0) {
            queueMicrotask(() => {
              window.dispatchEvent(
                new MessageEvent('message', {
                  data: {
                    type: 'rpcResult',
                    id: msg.id,
                    result: {
                      commits: [
                        {
                          Hash: 'aaaa1111',
                          ShortHash: 'aaaa111',
                          Author: 'Alice',
                          Date: '2026-12-11',
                          Subject: 'alpha page 1',
                        },
                      ],
                      hasMore: true,
                    },
                  } satisfies HostToWebviewMessage,
                }),
              );
            });
          } else if (msg.params?.query === 'alpha' && msg.params?.skip === 1) {
            // Hold page 2 open to simulate slow response arriving after query changes
            staleLoadMoreId = msg.id;
          } else if (msg.params?.query === 'beta' && msg.params?.skip === 0) {
            queueMicrotask(() => {
              window.dispatchEvent(
                new MessageEvent('message', {
                  data: {
                    type: 'rpcResult',
                    id: msg.id,
                    result: {
                      commits: [
                        {
                          Hash: 'bbbb1111',
                          ShortHash: 'bbbb111',
                          Author: 'Bob',
                          Date: '2026-12-11',
                          Subject: 'beta fresh result',
                        },
                      ],
                      hasMore: false,
                    },
                  } satisfies HostToWebviewMessage,
                }),
              );
            });
          }
        }
      },
      getState: () => undefined,
      setState: () => {},
    });

    patchWorkbenchState({
      repoPath: '/repos/grove',
      worktreePath: '/repos/grove',
      repoName: 'grove',
      mode: 'graph',
      snapshot: makeSnapshot([], false),
      snapshotRevision: 1,
    });

    render(<CommitGraphStage onRefresh={vi.fn()} onReloadDiffOptions={vi.fn()} />);
    const input = screen.getByLabelText('Search commits by SHA or message');
    fireEvent.change(input, { target: { value: 'alpha' } });

    await waitFor(() => {
      expect(screen.getAllByText('alpha page 1').length).toBeGreaterThan(0);
      expect(screen.getByRole('button', { name: 'Load More Commits' })).toBeTruthy();
    });

    // Start Load More for 'alpha'
    fireEvent.click(screen.getByRole('button', { name: 'Load More Commits' }));
    await waitFor(() => {
      expect(staleLoadMoreId).not.toBe('');
    });

    // Change query mid-flight to 'beta'
    fireEvent.change(input, { target: { value: 'beta' } });

    await waitFor(() => {
      expect(screen.getAllByText('beta fresh result').length).toBeGreaterThan(0);
    });

    // Verify cancelRpc was posted for the stale loadMore request
    expect(sent.some((m) => m.type === 'cancelRpc' && m.id === staleLoadMoreId)).toBe(true);

    // Simulate a late response arriving for the stale loadMore ID
    act(() => {
      window.dispatchEvent(
        new MessageEvent('message', {
          data: {
            type: 'rpcResult',
            id: staleLoadMoreId,
            result: {
              commits: [
                {
                  Hash: 'aaaa2222',
                  ShortHash: 'aaaa222',
                  Author: 'Alice',
                  Date: '2026-12-10',
                  Subject: 'alpha stale page 2',
                },
              ],
              hasMore: true,
            },
          } satisfies HostToWebviewMessage,
        }),
      );
    });

    expect(screen.queryByText('alpha stale page 2')).toBeNull();
    expect(screen.getAllByText('beta fresh result').length).toBeGreaterThan(0);
    expect(screen.queryByRole('button', { name: 'Load More Commits' })).toBeNull();
  });

  it('aligns commit graph SVG width via shared maxLanes and renders dashed stub when Disconnected', async () => {
    installMockHost((method) => {
      if (method === 'diff.getCommitFiles') return { files: [] };
      return {};
    });

    const commits: CommitItem[] = [
      {
        Hash: '1111aaaa',
        ShortHash: '1111aaa',
        Author: 'Alice',
        Date: '2026-12-11',
        Subject: 'Narrow lane commit',
        Graph: { Lane: 0, Color: 0, ActiveLanes: 1, Disconnected: true },
      },
      {
        Hash: '2222bbbb',
        ShortHash: '2222bbb',
        Author: 'Bob',
        Date: '2026-12-10',
        Subject: 'Wide lane commit',
        Graph: { Lane: 3, Color: 3, ActiveLanes: 5 },
      },
    ];

    patchWorkbenchState({
      repoPath: '/repos/grove',
      worktreePath: '/repos/grove',
      repoName: 'grove',
      mode: 'graph',
      snapshot: makeSnapshot(commits, false),
      snapshotRevision: 1,
    });

    const { container } = render(<CommitGraphStage onRefresh={vi.fn()} onReloadDiffOptions={vi.fn()} />);

    await waitFor(() => {
      expect(screen.getAllByText('Narrow lane commit').length).toBeGreaterThan(0);
      expect(screen.getAllByText('Wide lane commit').length).toBeGreaterThan(0);
    });

    const svgs = Array.from(container.querySelectorAll('svg[aria-hidden="true"]')).filter(
      (svg) => svg.getAttribute('height') === '24',
    );
    expect(svgs).toHaveLength(2);
    // Both rows use the same width computed from maxLanes (5 * 13 + 14 = 79)
    expect(svgs[0].getAttribute('width')).toBe('79');
    expect(svgs[1].getAttribute('width')).toBe('79');

    const stubs = container.querySelectorAll('line[data-disconnected="true"]');
    expect(stubs).toHaveLength(1);
    expect(stubs[0].getAttribute('stroke-dasharray')).toBe('2 2');
  });
});
