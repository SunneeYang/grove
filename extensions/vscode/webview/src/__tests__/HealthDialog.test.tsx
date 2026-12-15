import { act, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { describe, expect, it } from 'vitest';
import { HealthDialog } from '../components/HealthDialog';
import { patchWorkbenchState } from '../store/useWorkbenchStore';
import type { HostToWebviewMessage, WebviewToHostMessage } from '../types';

function sendRpcResult(id: string, result?: unknown, error?: { code: number; message: string }) {
  act(() => {
    window.dispatchEvent(
      new MessageEvent('message', {
        data: { type: 'rpcResult', id, result, error } satisfies HostToWebviewMessage,
      }),
    );
  });
}

describe('HealthDialog F-27 error, partial maintenance, and stale response guards', () => {
  it('shows error state with Retry and disables Optimize on inspect failure, warns on failed maintenance step, and ignores stale follow-up inspect', async () => {
    const sent: WebviewToHostMessage[] = [];
    const inspectReqs: Array<{ id: string; repoPath: string }> = [];
    const applyReqs: Array<{ id: string; repoPath: string }> = [];

    window.acquireVsCodeApi = () => ({
      postMessage(msg: WebviewToHostMessage) {
        sent.push(msg);
        if (msg.type === 'rpc') {
          if (msg.method === 'health.inspect') {
            inspectReqs.push({ id: msg.id, repoPath: String(msg.params?.repoPath ?? '') });
          } else if (msg.method === 'health.apply') {
            applyReqs.push({ id: msg.id, repoPath: String(msg.params?.repoPath ?? '') });
          }
        }
      },
      getState: () => undefined,
      setState: () => {},
    });

    patchWorkbenchState({ hostId: 'local', repoPath: '/repos/a', worktreePath: '/repos/a', healthOpen: true });
    render(<HealthDialog />);

    await waitFor(() => expect(inspectReqs).toHaveLength(1));
    const optimizeBtn = () => screen.getByRole('button', { name: /Optimize Repository|Applying/i }) as HTMLButtonElement;
    expect(optimizeBtn().disabled).toBe(true);

    // Inspect fails -> alert + Retry button, Optimize remains disabled
    sendRpcResult(inspectReqs[0].id, undefined, { code: -1, message: 'not a git repo' });
    await waitFor(() => {
      expect(screen.getByRole('alert').textContent).toContain('not a git repo');
    });
    expect(screen.queryByText('Inspecting repository health...')).toBeNull();
    expect(optimizeBtn().disabled).toBe(true);

    // Retry succeeds -> renders report and enables Optimize
    fireEvent.click(screen.getByRole('button', { name: 'Retry' }));
    await waitFor(() => expect(inspectReqs).toHaveLength(2));
    sendRpcResult(inspectReqs[1].id, {
      report: {
        RepoPath: '/repos/a',
        RepoName: 'a',
        GitObjectsBytes: 1024,
        LFSBytes: 0,
        PrunableWorktrees: 0,
        FileCount: 10,
        Status: 'warn',
        Issues: ['loose objects'],
      },
    });
    await waitFor(() => expect(screen.getByText('loose objects')).toBeTruthy());
    expect(optimizeBtn().disabled).toBe(false);

    // Optimize returns partial step error -> warn notification instead of info
    fireEvent.click(optimizeBtn());
    await waitFor(() => expect(applyReqs).toHaveLength(1));
    sendRpcResult(applyReqs[0].id, {
      result: {
        Steps: [
          { Action: 'git pack-refs', Output: '', Error: '' },
          { Action: 'git worktree prune', Output: '', Error: 'locked' },
        ],
      },
    });
    await waitFor(() => {
      expect(sent).toContainEqual({
        type: 'notify',
        level: 'warn',
        message: 'Repository maintenance finished with errors',
        detail: 'git worktree prune: locked',
      });
    });
    expect(sent.some((m) => m.type === 'notify' && m.level === 'info')).toBe(false);

    // Follow-up inspect for /repos/a is in flight; switch to /repos/b -> aborts /repos/a follow-up
    await waitFor(() => expect(inspectReqs).toHaveLength(3));
    const followUpId = inspectReqs[2].id;
    act(() => {
      patchWorkbenchState({ repoPath: '/repos/b', worktreePath: '/repos/b' });
    });
    await waitFor(() => {
      expect(sent).toContainEqual({ type: 'cancelRpc', id: followUpId });
      expect(inspectReqs).toHaveLength(4);
    });

    // Resolve /repos/b first, then deliver stale /repos/a follow-up -> /repos/b stays shown
    sendRpcResult(inspectReqs[3].id, {
      report: {
        RepoPath: '/repos/b',
        RepoName: 'b',
        GitObjectsBytes: 2048,
        LFSBytes: 0,
        PrunableWorktrees: 0,
        FileCount: 5,
        Status: 'ok',
        Issues: ['repo-b-only'],
      },
    });
    await waitFor(() => expect(screen.getByText('repo-b-only')).toBeTruthy());

    sendRpcResult(followUpId, {
      report: {
        RepoPath: '/repos/a',
        RepoName: 'a',
        GitObjectsBytes: 512,
        LFSBytes: 0,
        PrunableWorktrees: 0,
        FileCount: 5,
        Status: 'ok',
        Issues: ['stale-repo-a'],
      },
    });
    expect(screen.queryByText('stale-repo-a')).toBeNull();
    expect(screen.getByText('repo-b-only')).toBeTruthy();
  });

  it('does not report Maintenance failed when follow-up inspect fails after successful maintenance, and ignores late failure after close (R-12)', async () => {
    const sent: WebviewToHostMessage[] = [];
    const inspectReqs: string[] = [];
    const applyReqs: string[] = [];

    window.acquireVsCodeApi = () => ({
      postMessage(msg: WebviewToHostMessage) {
        sent.push(msg);
        if (msg.type === 'rpc') {
          if (msg.method === 'health.inspect') inspectReqs.push(msg.id);
          if (msg.method === 'health.apply') applyReqs.push(msg.id);
        }
      },
      getState: () => undefined,
      setState: () => {},
    });

    const sampleReport = {
      report: {
        RepoPath: '/repos/a',
        RepoName: 'a',
        GitObjectsBytes: 1024,
        LFSBytes: 0,
        PrunableWorktrees: 0,
        FileCount: 10,
        Status: 'warn',
        Issues: ['loose objects'],
      },
    };

    patchWorkbenchState({ hostId: 'local', repoPath: '/repos/a', worktreePath: '/repos/a', healthOpen: true });
    render(<HealthDialog />);
    await waitFor(() => expect(inspectReqs).toHaveLength(1));
    sendRpcResult(inspectReqs[0], sampleReport);
    await waitFor(() => expect(screen.getByText('loose objects')).toBeTruthy());

    fireEvent.click(screen.getByRole('button', { name: 'Optimize Repository' }));
    await waitFor(() => expect(applyReqs).toHaveLength(1));
    sendRpcResult(applyReqs[0], { result: { Steps: [{ Action: 'git pack-refs', Output: '', Error: '' }] } });
    await waitFor(() => expect(inspectReqs).toHaveLength(2));

    // Follow-up inspect fails after maintenance already succeeded
    sendRpcResult(inspectReqs[1], undefined, { code: -1, message: 'index busy' });
    await waitFor(() => expect(screen.getByRole('alert').textContent).toContain('index busy'));
    expect(screen.queryByText('loose objects')).toBeNull();
    expect((screen.getByRole('button', { name: 'Optimize Repository' }) as HTMLButtonElement).disabled).toBe(true);

    const notifies = sent.filter((m): m is Extract<WebviewToHostMessage, { type: 'notify' }> => m.type === 'notify');
    expect(notifies).toContainEqual(expect.objectContaining({ level: 'info', message: 'Repository maintenance completed' }));
    expect(notifies).toContainEqual(expect.objectContaining({ level: 'warn', detail: 'index busy' }));
    expect(notifies.some((n) => n.message === 'Maintenance failed')).toBe(false);

    // Retry recovers, then closing while follow-up inspect is in flight ignores its late failure
    sent.length = 0;
    fireEvent.click(screen.getByRole('button', { name: 'Retry' }));
    await waitFor(() => expect(inspectReqs).toHaveLength(3));
    sendRpcResult(inspectReqs[2], sampleReport);
    await waitFor(() => expect(screen.getByText('loose objects')).toBeTruthy());

    fireEvent.click(screen.getByRole('button', { name: 'Optimize Repository' }));
    await waitFor(() => expect(applyReqs).toHaveLength(2));
    sendRpcResult(applyReqs[1], { result: { Steps: [] } });
    await waitFor(() => expect(inspectReqs).toHaveLength(4));

    act(() => {
      patchWorkbenchState({ healthOpen: false });
    });
    sendRpcResult(inspectReqs[3], undefined, { code: -1, message: 'late error' });
    await Promise.resolve();
    expect(sent.some((m) => m.type === 'notify' && m.detail === 'late error')).toBe(false);
  });
});
