import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { MergeRebaseDialog } from '../components/MergeRebaseDialog';
import { getWorkbenchState, patchWorkbenchState } from '../store/useWorkbenchStore';
import type { WebviewToHostMessage } from '../types';

function installMockHost(handler: (method: string, params?: Record<string, unknown>) => unknown) {
  const calls: Array<{ method: string; params?: Record<string, unknown> }> = [];
  window.acquireVsCodeApi = () => ({
    postMessage: (raw: unknown) => {
      const msg = raw as WebviewToHostMessage;
      if (msg.type === 'rpc') {
        calls.push({ method: msg.method, params: msg.params });
        const result = handler(msg.method, msg.params);
        queueMicrotask(() => {
          window.dispatchEvent(
            new MessageEvent('message', {
              data: { type: 'rpcResult', id: msg.id, result },
            }),
          );
        });
      }
    },
    getState: () => undefined,
    setState: () => {},
  });
  return calls;
}

describe('MergeRebaseDialog', () => {
  beforeEach(() => {
    patchWorkbenchState({
      repoPath: '/repos/grove',
      worktreePath: '/repos/grove',
      repoName: 'grove',
      hostId: 'local',
      snapshot: {
        Branches: [
          { Name: 'main', FullRef: 'refs/heads/main', IsCurrent: true, IsRemote: false, Ahead: 0, Behind: 0, HeadSHA: '111' },
          { Name: 'develop', FullRef: 'refs/heads/develop', IsCurrent: false, IsRemote: false, Ahead: 0, Behind: 0, HeadSHA: '222' },
        ],
        Stashes: [],
        Changes: [],
        Operation: { Kind: '', InProgress: false, HasConflicts: false },
        Flow: { Initialized: false, ProductionBranch: '', DevelopBranch: '', FeaturePrefix: '', ReleasePrefix: '', HotfixPrefix: '', TagPrefix: '' },
        LFS: { Installed: false, Enabled: false, TotalFiles: 0, PointerCount: 0 },
      },
      mergeRebaseDialog: null,
    });
  });

  afterEach(() => {
    cleanup();
    patchWorkbenchState({ mergeRebaseDialog: null });
  });

  it('shows merge conflict preview, reacts to Fast-Forward Only on diverged branches, and submits --no-ff', async () => {
    const calls = installMockHost((method) => {
      if (method === 'branch.checkConflicts') {
        return { status: 'clean', can_fast_forward: false };
      }
      return { output: 'merged' };
    });

    patchWorkbenchState({
      mergeRebaseDialog: { mode: 'merge', source: 'develop', target: 'main' },
    });
    const onRefresh = vi.fn();
    render(<MergeRebaseDialog onRefresh={onRefresh} />);

    await waitFor(() => {
      expect(screen.getByText('Merge can be done without conflicts')).toBeTruthy();
    });

    fireEvent.click(screen.getByLabelText(/Fast-Forward Only/i));
    expect(screen.getByText('Cannot fast-forward — branches have diverged')).toBeTruthy();

    fireEvent.click(screen.getByLabelText(/No Fast-Forward/i));
    expect(screen.getByText('Merge can be done without conflicts')).toBeTruthy();

    fireEvent.click(screen.getByRole('button', { name: 'Merge (--no-ff)' }));
    await waitFor(() => {
      expect(calls).toContainEqual({
        method: 'branch.merge',
        params: { repoPath: '/repos/grove', source: 'develop', noFF: true },
      });
      expect(onRefresh).toHaveBeenCalled();
      expect(getWorkbenchState().mergeRebaseDialog).toBeNull();
    });
  });

  it('shows rebase conflict preview with commit hash and conflicted files', async () => {
    const calls = installMockHost((method) => {
      if (method === 'branch.checkConflicts') {
        return {
          status: 'conflict',
          commit_count: 2,
          conflict_commit: 'abc1234',
          conflict_files: ['app.go', 'main.go'],
        };
      }
      return { output: 'rebased' };
    });

    patchWorkbenchState({
      mergeRebaseDialog: {
        mode: 'rebase',
        source: 'develop',
        target: 'main',
        useExplicitTarget: true,
      },
    });
    const onRefresh = vi.fn();
    render(<MergeRebaseDialog onRefresh={onRefresh} />);

    await waitFor(() => {
      expect(screen.getByText('Rebase will result in conflicts at abc1234 (2 files)')).toBeTruthy();
      expect(screen.getByText('app.go, main.go')).toBeTruthy();
    });

    fireEvent.click(screen.getByRole('button', { name: 'Rebase' }));
    await waitFor(() => {
      expect(calls).toContainEqual({
        method: 'branch.rebase',
        params: { repoPath: '/repos/grove', branch: 'develop', onto: 'main' },
      });
      expect(onRefresh).toHaveBeenCalled();
    });
  });
});
