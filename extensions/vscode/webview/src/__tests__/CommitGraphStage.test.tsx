import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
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

  it('debounces history.searchCommits by ~200ms and resets immediately when cleared', async () => {
    vi.useFakeTimers();
    try {
      const sent = installMockHost((method, params) => {
        if (method === 'history.searchCommits') {
          return {
            commits: [
              {
                Hash: '9999aaaa',
                ShortHash: '9999aaa',
                Author: 'Alice',
                Date: '2026-12-11',
                Subject: `match ${String(params?.query ?? '')}`,
              },
            ],
            hasMore: false,
          };
        }
        if (method === 'diff.getCommitFiles') return { files: [] };
        return {};
      });

      const initialCommit: CommitItem = {
        Hash: '0000aaaa',
        ShortHash: '0000aaa',
        Author: 'Alice',
        Date: '2026-12-11',
        Subject: 'Snapshot commit',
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
      const input = screen.getByLabelText('Search commits by SHA or message');

      fireEvent.change(input, { target: { value: 'f' } });
      fireEvent.change(input, { target: { value: 'fi' } });
      fireEvent.change(input, { target: { value: 'fix' } });
      expect(sent.filter((m) => m.type === 'rpc' && m.method === 'history.searchCommits')).toHaveLength(0);

      await act(async () => {
        vi.advanceTimersByTime(210);
        await Promise.resolve();
      });

      const searchCalls = sent.filter(
        (m): m is Extract<WebviewToHostMessage, { type: 'rpc' }> =>
          m.type === 'rpc' && m.method === 'history.searchCommits',
      );
      expect(searchCalls).toHaveLength(1);
      expect(searchCalls[0].params?.query).toBe('fix');

      // Clearing resets immediately without waiting for debounce timer
      fireEvent.change(input, { target: { value: '' } });
      expect(screen.getAllByText('Snapshot commit').length).toBeGreaterThan(0);
    } finally {
      vi.useRealTimers();
    }
  });

  it('disables Load More during search debounce window and clears stale commit diff on switch/error (F-10/F-12/F-03)', async () => {
    const sent: WebviewToHostMessage[] = [];
    const onRefresh = vi.fn();
    let pendingLoadMoreId = '';
    let failFiles = false;
    window.acquireVsCodeApi = () => ({
      postMessage(msg: WebviewToHostMessage) {
        sent.push(msg);
        if (msg.type !== 'rpc') return;
        if (msg.method === 'history.listCommits' && msg.params?.skip === 1) {
          pendingLoadMoreId = msg.id;
          return;
        }
        queueMicrotask(() => {
          if (msg.method === 'diff.getCommitFiles') {
            window.dispatchEvent(
              new MessageEvent('message', {
                data: failFiles
                  ? ({ type: 'rpcResult', id: msg.id, error: { code: -1, message: 'boom' } } satisfies HostToWebviewMessage)
                  : ({
                      type: 'rpcResult',
                      id: msg.id,
                      result: { files: [{ Path: 'src/first.ts', Status: 'M', Staged: false }] },
                    } satisfies HostToWebviewMessage),
              }),
            );
          } else if (msg.method === 'branch.cherryPick') {
            window.dispatchEvent(
              new MessageEvent('message', {
                data: {
                  type: 'rpcResult',
                  id: msg.id,
                  result: { result: { HasConflicts: true, ConflictFiles: ['a.ts'] }, error: 'conflict' },
                } satisfies HostToWebviewMessage,
              }),
            );
          }
        });
      },
      getState: () => undefined,
      setState: () => {},
    });

    const c1: CommitItem = { Hash: '1111aaaa', ShortHash: '1111aaa', Author: 'A', Date: '2026-12-11', Subject: 'Commit one' };
    const c2: CommitItem = { Hash: '2222bbbb', ShortHash: '2222bbb', Author: 'B', Date: '2026-12-10', Subject: 'Commit two' };
    patchWorkbenchState({
      repoPath: '/repos/grove',
      worktreePath: '/repos/grove',
      repoName: 'grove',
      mode: 'graph',
      snapshot: makeSnapshot([c1], true),
      snapshotRevision: 1,
      selectedCommit: c1,
      selectedTarget: { filePath: 'src/first.ts', commitHash: c1.Hash },
      diff: { Kind: 'text', Path: 'src/first.ts', Hunks: [] },
    });

    render(<CommitGraphStage onRefresh={onRefresh} onReloadDiffOptions={vi.fn()} />);
    await waitFor(() => expect(screen.getAllByText('src/first.ts').length).toBeGreaterThan(0));

    // F-12: start loadMore, then replace snapshot commits -> aborts and resets loadingMore
    fireEvent.click(screen.getByRole('button', { name: 'Load More Commits' }));
    await waitFor(() => expect(pendingLoadMoreId).not.toBe(''));
    expect((screen.getByRole('button', { name: 'Loading...' }) as HTMLButtonElement).disabled).toBe(true);

    failFiles = false;
    act(() => {
      patchWorkbenchState({ snapshot: makeSnapshot([c1, c2], true), snapshotRevision: 2 });
    });
    await waitFor(() => {
      expect(sent.some((m) => m.type === 'cancelRpc' && m.id === pendingLoadMoreId)).toBe(true);
      expect((screen.getByRole('button', { name: 'Load More Commits' }) as HTMLButtonElement).disabled).toBe(false);
    });

    // F-12: typing a query immediately disables Load More during debounce window
    vi.useFakeTimers();
    try {
      const input = screen.getByLabelText('Search commits by SHA or message');
      fireEvent.change(input, { target: { value: 'xyz' } });
      const loadBtn = screen.getByRole('button', { name: 'Load More Commits' }) as HTMLButtonElement;
      expect(loadBtn.disabled).toBe(true);
      fireEvent.change(input, { target: { value: '' } });
    } finally {
      vi.useRealTimers();
    }

    // F-10: switching to c2 clears stale selectedTarget from c1 even when diff.getCommitFiles fails
    failFiles = true;
    fireEvent.click(screen.getByText('Commit two'));
    expect(getWorkbenchState().selectedTarget).toBeNull();
    expect(screen.getByText('Select a file to inspect its diff.')).toBeTruthy();

    // F-03: cherry-pick opens confirmation modal with conflict preview, notifies warn on conflict, and calls onRefresh
    fireEvent.click(screen.getByRole('button', { name: 'Cherry-Pick' }));
    const cpDialog = screen.getByRole('dialog', { name: 'Cherry-Pick Commit' });
    fireEvent.click(within(cpDialog).getByRole('button', { name: 'Cherry-Pick' }));
    await waitFor(() => {
      expect(sent).toContainEqual(
        expect.objectContaining({ type: 'notify', level: 'warn', detail: 'conflict' }),
      );
      expect(onRefresh).toHaveBeenCalled();
    });
    expect(sent.some((m) => m.type === 'notify' && m.level === 'info')).toBe(false);
  });

  it('does not cap commit graph SVG width at 196px and expands list minWidth for wide lane graphs (F-33)', async () => {
    installMockHost((method) => (method === 'diff.getCommitFiles' ? { files: [] } : {}));
    const wideCommit: CommitItem = {
      Hash: '9999ffff',
      ShortHash: '9999fff',
      Author: 'Dev',
      Date: '2026-12-15',
      Subject: 'Wide merge',
      Graph: { Lane: 19, Color: 2, ActiveLanes: 20 },
    };
    patchWorkbenchState({
      repoPath: '/repos/grove',
      worktreePath: '/repos/grove',
      repoName: 'grove',
      mode: 'graph',
      snapshot: makeSnapshot([wideCommit], false),
      snapshotRevision: 1,
    });

    const { container } = render(<CommitGraphStage onRefresh={vi.fn()} onReloadDiffOptions={vi.fn()} />);
    await waitFor(() => expect(screen.queryByText('Loading files...')).toBeNull());
    const svg = container.querySelector('.g-tree-row svg') as SVGElement;
    expect(svg).toBeTruthy();
    const expectedWidth = 20 * 13 + 14; // 274 > 196
    expect(Number(svg.getAttribute('width'))).toBe(expectedWidth);
    expect(svg.getAttribute('viewBox')).toBe(`0 0 ${expectedWidth} 24`);

    const row = svg.closest('.g-tree-row') as HTMLElement;
    const innerList = row.parentElement as HTMLElement;
    expect(Number.parseInt(innerList.style.minWidth, 10)).toBeGreaterThanOrEqual(expectedWidth + 440);
  });

  it('offers branch checkout on branch-tip double-click, notifies on current-only tip, and falls back to detached HEAD for plain/diverged commits', async () => {
    const onRefresh = vi.fn();
    let nextCheckoutOutcome: { Kind: string; Reapplied?: boolean } = { Kind: 'succeeded' };
    const sent = installMockHost((method) => {
      if (method === 'diff.getCommitFiles') return { files: [] };
      if (method === 'branch.checkout') return { outcome: nextCheckoutOutcome };
      if (method === 'branch.stashAndSwitch') return { outcome: { Kind: 'succeeded', Reapplied: true } };
      return {};
    });

    const mainHead: CommitItem = {
      Hash: 'aaaa1111aaaa1111',
      ShortHash: 'aaaa111',
      Author: 'Alice',
      Date: '2026-12-15',
      Subject: 'Main head commit',
      Refs: ['HEAD -> main', 'origin/main'],
    };
    const topicTip: CommitItem = {
      Hash: 'bbbb2222bbbb2222',
      ShortHash: 'bbbb222',
      Author: 'Bob',
      Date: '2026-12-14',
      Subject: 'Topic tip commit',
      Refs: ['topic', 'origin/topic'],
    };
    const divergedRemote: CommitItem = {
      Hash: 'cccc3333cccc3333',
      ShortHash: 'cccc333',
      Author: 'Bob',
      Date: '2026-12-13',
      Subject: 'Older remote commit',
      Refs: ['origin/topic'],
    };

    const snap = makeSnapshot([mainHead, topicTip, divergedRemote], false);
    snap.Branches = [
      { Name: 'main', FullRef: 'refs/heads/main', IsCurrent: true, IsRemote: false, Ahead: 0, Behind: 0, HeadSHA: 'aaaa111' },
      { Name: 'topic', FullRef: 'refs/heads/topic', IsCurrent: false, IsRemote: false, Ahead: 0, Behind: 0, HeadSHA: 'bbbb222' },
      { Name: 'origin/main', FullRef: 'refs/remotes/origin/main', IsCurrent: false, IsRemote: true, Ahead: 0, Behind: 0, HeadSHA: 'aaaa111' },
      { Name: 'origin/topic', FullRef: 'refs/remotes/origin/topic', IsCurrent: false, IsRemote: true, Ahead: 0, Behind: 0, HeadSHA: 'cccc333' },
    ];

    patchWorkbenchState({
      repoPath: '/repos/grove',
      worktreePath: '/repos/grove',
      hostId: 'local',
      repoName: 'grove',
      mode: 'graph',
      snapshot: snap,
      snapshotRevision: 1,
      stashSwitchReapply: true,
    });

    render(<CommitGraphStage onRefresh={onRefresh} onReloadDiffOptions={vi.fn()} />);
    await waitFor(() => expect(screen.getByText('Topic tip commit')).toBeTruthy());

    // 1. Current-only HEAD commit notifies instead of opening detached checkout modal.
    fireEvent.doubleClick(screen.getAllByText('Main head commit')[0]);
    expect(screen.queryByRole('dialog')).toBeNull();
    expect(sent).toContainEqual(
      expect.objectContaining({ type: 'notify', level: 'info', message: "Already on 'main'" }),
    );

    // 2. Branch-tip commit opens Checkout Branch modal with branch pre-selected; dirty switch chains to Stash & Reapply.
    nextCheckoutOutcome = { Kind: 'needs_stash' };
    fireEvent.doubleClick(screen.getByText('Topic tip commit'));
    expect(screen.getByRole('dialog', { name: 'Checkout Branch' })).toBeTruthy();
    fireEvent.click(screen.getByRole('button', { name: 'Checkout Branch' }));
    await waitFor(() => {
      expect(sent).toContainEqual(
        expect.objectContaining({
          type: 'rpc',
          method: 'branch.checkout',
          params: expect.objectContaining({ target: 'refs/heads/topic' }),
        }),
      );
      expect(screen.getByRole('dialog', { name: 'Uncommitted Changes' })).toBeTruthy();
    });
    fireEvent.click(screen.getByRole('button', { name: 'Stash & Reapply' }));
    await waitFor(() => {
      expect(sent).toContainEqual(
        expect.objectContaining({
          type: 'rpc',
          method: 'branch.stashAndSwitch',
          params: expect.objectContaining({ target: 'refs/heads/topic', reapplyStash: true }),
        }),
      );
      expect(onRefresh).toHaveBeenCalled();
    });

    // 3. Remote-only commit whose local branch points elsewhere stays Checkout Commit (Detached HEAD).
    nextCheckoutOutcome = { Kind: 'succeeded' };
    fireEvent.doubleClick(screen.getByText('Older remote commit'));
    expect(screen.getByRole('dialog', { name: 'Checkout Commit' })).toBeTruthy();
    fireEvent.click(screen.getByRole('button', { name: 'Checkout (Detached HEAD)' }));
    await waitFor(() => {
      expect(sent).toContainEqual(
        expect.objectContaining({
          type: 'rpc',
          method: 'branch.checkout',
          params: expect.objectContaining({ target: 'cccc3333cccc3333', isCommit: true }),
        }),
      );
    });
  });
});
