import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { PushDialog } from '../components/PushDialog';
import { TopToolbar } from '../components/TopToolbar';
import { patchWorkbenchState, resetWorkbenchStore } from '../store/useWorkbenchStore';
import type { RepoSnapshot, WebviewToHostMessage } from '../types';

function makeSnapshot(detached = false): RepoSnapshot {
  return {
    Branches: [
      {
        Name: 'feature/wt',
        FullRef: 'refs/heads/feature/wt',
        IsCurrent: !detached,
        IsRemote: false,
        Upstream: 'origin/feature/wt',
        UpstreamRef: 'refs/remotes/origin/feature/wt',
        Ahead: 1,
        Behind: 0,
        HeadSHA: '111aaaa',
      },
      {
        Name: 'topic',
        FullRef: 'refs/heads/topic',
        IsCurrent: false,
        IsRemote: false,
        Ahead: 2,
        Behind: 0,
        HeadSHA: '222bbbb',
      },
      {
        Name: 'origin/feature/wt',
        FullRef: 'refs/remotes/origin/feature/wt',
        IsCurrent: false,
        IsRemote: true,
        Ahead: 0,
        Behind: 0,
        HeadSHA: '0000000',
      },
      {
        Name: 'origin/develop',
        FullRef: 'refs/remotes/origin/develop',
        IsCurrent: false,
        IsRemote: true,
        Ahead: 0,
        Behind: 0,
        HeadSHA: '0000001',
      },
    ],
    Stashes: [],
    Changes: [],
    Operation: { Kind: '', InProgress: false, HasConflicts: false },
    LFS: { Installed: false, Enabled: false, TotalFiles: 0, PointerCount: 0, TrackedPatterns: [] },
    Flow: {
      Initialized: false,
      ProductionBranch: 'main',
      DevelopBranch: 'develop',
      FeaturePrefix: 'feature/',
      ReleasePrefix: 'release/',
      HotfixPrefix: 'hotfix/',
      TagPrefix: 'v',
    },
    Commits: [],
  };
}

describe('PushDialog', () => {
  let sent: WebviewToHostMessage[];

  beforeEach(() => {
    sent = [];
    resetWorkbenchStore();
    window.acquireVsCodeApi = () => ({
      postMessage: (msg: WebviewToHostMessage) => {
        sent.push(msg);
        if (msg.type === 'rpc' && msg.method === 'diff.push') {
          setTimeout(() => {
            window.dispatchEvent(
              new MessageEvent('message', {
                data: { type: 'rpcResult', id: msg.id, result: { output: 'Done' } },
              }),
            );
          }, 0);
        }
      },
      getState: () => undefined,
      setState: () => {},
    });
    patchWorkbenchState({
      repoPath: '/work/repo',
      worktreePath: '/work/wt-feature',
      repoName: 'repo',
      hostId: 'local',
      snapshot: makeSnapshot(false),
    });
  });

  afterEach(() => {
    cleanup();
  });

  it('defaults to active worktree branch, resets destination on branch change, and submits custom target + tags + force', async () => {
    const onRefresh = vi.fn();
    render(
      <>
        <TopToolbar onRefresh={onRefresh} />
        <PushDialog onRefresh={onRefresh} />
      </>,
    );

    fireEvent.click(screen.getByRole('button', { name: /Push/i }));
    const dialog = await screen.findByRole('dialog', { name: 'Push' });
    const branchSelect = within(dialog).getByLabelText('Push branch') as HTMLSelectElement;
    const destSelect = within(dialog).getByLabelText('Push destination') as HTMLSelectElement;
    expect(branchSelect.value).toBe('feature/wt');
    expect(destSelect.selectedOptions[0]?.textContent).toContain('origin/feature/wt (default)');
    expect(within(dialog).queryByText(/Rewrites remote history/i)).toBeNull();

    // Switch branch -> destination resets to origin/topic (new, -u).
    fireEvent.change(branchSelect, { target: { value: 'topic' } });
    expect(destSelect.selectedOptions[0]?.textContent).toContain('origin/topic (new, -u)');
    expect(within(dialog).getByText('new (-u)')).toBeTruthy();

    // Pick custom remote branch + Push all tags + Force push.
    fireEvent.change(destSelect, { target: { value: 'origin\0develop' } });
    fireEvent.click(within(dialog).getByLabelText(/Push all tags/i));
    fireEvent.click(within(dialog).getByLabelText(/Force push/i));
    expect(within(dialog).getByText(/Rewrites remote history/i)).toBeTruthy();
    const submitBtn = within(dialog).getByRole('button', { name: 'Force Push' });
    fireEvent.click(submitBtn);

    await waitFor(() => {
      const pushRpc = sent.find(
        (m): m is Extract<WebviewToHostMessage, { type: 'rpc' }> =>
          m.type === 'rpc' && m.method === 'diff.push',
      );
      expect(pushRpc?.params).toEqual({
        repoPath: '/work/wt-feature',
        remote: 'origin',
        branch: 'topic',
        remoteBranch: 'develop',
        setUpstream: false,
        forceWithLease: true,
        pushAllTags: true,
      });
      expect(onRefresh).toHaveBeenCalledTimes(1);
    });

    // Reopening restores Push all tags (persisted) while resetting Force push (never remembered).
    fireEvent.click(screen.getByRole('button', { name: /Push/i }));
    const reopened = await screen.findByRole('dialog', { name: 'Push' });
    expect((within(reopened).getByLabelText(/Push all tags/i) as HTMLInputElement).checked).toBe(true);
    expect((within(reopened).getByLabelText(/Force push/i) as HTMLInputElement).checked).toBe(false);
    expect(within(reopened).getByRole('button', { name: 'Push' })).toBeTruthy();
  });

  it('disables Push on detached HEAD until a branch is explicitly chosen', async () => {
    patchWorkbenchState({
      snapshot: makeSnapshot(true),
      pushDialog: {},
    });
    render(<PushDialog onRefresh={vi.fn()} />);

    const dialog = await screen.findByRole('dialog', { name: 'Push' });
    expect(within(dialog).getByText(/HEAD is detached/i)).toBeTruthy();
    const pushBtn = within(dialog).getByRole('button', { name: 'Push' }) as HTMLButtonElement;
    expect(pushBtn.disabled).toBe(true);

    fireEvent.change(within(dialog).getByLabelText('Push branch'), {
      target: { value: 'topic' },
    });
    expect(pushBtn.disabled).toBe(false);
  });
});
