import { act, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { openRecoveryForError, RecoveryDialog, RecoveryStrip } from '../components/RecoveryDialog';
import { patchWorkbenchState, resetWorkbenchStore } from '../store/useWorkbenchStore';
import type { GitErrorDiagnosis, HostToWebviewMessage, WebviewToHostMessage } from '../types';
import { RpcError } from '../vscodeApi';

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

const pushRejectedDiag: GitErrorDiagnosis = {
  kind: 'push_remote_ahead',
  summary: 'Push rejected: remote has newer commits',
  hint: 'Pull remote changes before pushing again.',
  detail: '! [rejected] main -> main (fetch first)',
  presentation: 'dialog',
  severity: 'warn',
  targetBranch: 'main',
  targetRemote: 'origin',
  targetRemoteRef: 'main',
  actions: [
    {
      kind: 'pull_rebase',
      label: 'Pull (Rebase)',
      description: 'Replay local commits on top of origin/main.',
      commandHint: 'git pull --rebase',
    },
    {
      kind: 'pull_merge',
      label: 'Pull (Merge)',
      description: 'Merge origin/main into local history.',
      commandHint: 'git pull --no-rebase',
    },
    {
      kind: 'fetch',
      label: 'Fetch only',
      secondary: true,
    },
  ],
};

describe('RecoveryDialog and RecoveryStrip', () => {
  beforeEach(() => {
    resetWorkbenchStore();
    patchWorkbenchState({
      repoPath: '/repos/grove',
      worktreePath: '/repos/grove',
      repoName: 'grove',
      snapshot: {
        Branches: [
          {
            Name: 'main',
            FullRef: 'refs/heads/main',
            IsCurrent: true,
            IsRemote: false,
            Upstream: 'origin/main',
            Ahead: 1,
            Behind: 0,
            HeadSHA: 'abc1234',
          },
        ],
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
      },
    });
  });

  it('opens modal for Tier 3 push rejection, collapses to reopen strip on cancel, and shows post-pull push CTA', async () => {
    const rpcCalls: Array<{ method: string; params?: Record<string, unknown> }> = [];
    installMockHost((method, params) => {
      rpcCalls.push({ method, params });
      return { HasConflicts: false };
    });
    const onRefresh = vi.fn();

    render(
      <>
        <RecoveryStrip onRefresh={onRefresh} />
        <RecoveryDialog onRefresh={onRefresh} />
      </>,
    );

    act(() => {
      const handled = openRecoveryForError(
        new RpcError('push rejected', -32000, pushRejectedDiag),
        '/repos/grove',
      );
      expect(handled).toBe(true);
    });

    expect(screen.getByRole('dialog')).toBeTruthy();
    expect(screen.getByText('main → origin/main')).toBeTruthy();

    // Cancel collapses to Reopen Strip instead of dropping the recovery options.
    fireEvent.click(screen.getByRole('button', { name: 'Cancel' }));
    expect(screen.queryByRole('dialog')).toBeNull();
    const reopen = screen.getByRole('button', { name: 'Review options…' });
    fireEvent.click(reopen);
    expect(screen.getByRole('dialog')).toBeTruthy();

    // Radio selects without executing immediately; primary confirm executes Pull (Merge).
    fireEvent.click(screen.getByRole('radio', { name: /Pull \(Merge\)/ }));
    expect(rpcCalls).toHaveLength(0);

    fireEvent.click(screen.getByRole('button', { name: 'Pull (Merge)' }));
    await waitFor(() => {
      expect(rpcCalls).toEqual([
        { method: 'branch.pull', params: { repoPath: '/repos/grove', strategy: 'merge' } },
      ]);
    });

    // Clean pull surfaces targeted post-pull manual Push strip.
    await waitFor(() => {
      expect(screen.getByRole('button', { name: 'Push to origin/main' })).toBeTruthy();
    });
  });

  it('renders Tier 2 hook failure inline with diagnostics expanded automatically', () => {
    installMockHost();
    const onRefresh = vi.fn();

    render(
      <>
        <RecoveryStrip onRefresh={onRefresh} />
        <RecoveryDialog onRefresh={onRefresh} />
      </>,
    );

    act(() => {
      const handled = openRecoveryForError(
        new RpcError('hook failed', -32000, {
          kind: 'hook_failed',
          summary: 'Git hook rejected the operation',
          hint: 'Fix the check reported by the hook and try again.',
          detail: 'pre-commit: eslint failed on src/index.ts:42',
          presentation: 'banner',
          severity: 'danger',
          expandDetail: true,
        }),
        '/repos/grove',
      );
      expect(handled).toBe(true);
    });

    expect(screen.queryByRole('dialog')).toBeNull();
    expect(screen.getByText(/pre-commit: eslint failed/)).toBeTruthy();
  });
});
