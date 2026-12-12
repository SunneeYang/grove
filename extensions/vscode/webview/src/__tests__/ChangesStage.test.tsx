import { act, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { describe, expect, it, vi } from 'vitest';
import { ChangesStage } from '../components/ChangesStage';
import { patchWorkbenchState } from '../store/useWorkbenchStore';
import type { HostToWebviewMessage, RepoSnapshot, WebviewToHostMessage } from '../types';

function makeDirtySnapshot(staged = true): RepoSnapshot {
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
    Changes: [{ Path: 'src/app.ts', Status: 'M', Staged: staged }],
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

function respondRpc(id: string, result: unknown) {
  act(() => {
    window.dispatchEvent(
      new MessageEvent('message', {
        data: { type: 'rpcResult', id, result } satisfies HostToWebviewMessage,
      }),
    );
  });
}

describe('ChangesStage Amend backfill and submission (P1-01)', () => {
  it('backfills HEAD via history.getCommitDetail and sends empty message on unedited Amend', async () => {
    const sent: WebviewToHostMessage[] = [];
    window.acquireVsCodeApi = () => ({
      postMessage(msg: WebviewToHostMessage) {
        sent.push(msg);
        if (msg.type !== 'rpc') return;
        if (msg.method === 'history.getCommitDetail') {
          queueMicrotask(() => {
            window.dispatchEvent(
              new MessageEvent('message', {
                data: {
                  type: 'rpcResult',
                  id: msg.id,
                  result: {
                    Hash: 'abc1234567',
                    ShortHash: 'abc1234',
                    Author: 'Alice',
                    Date: '2026-12-11',
                    Subject: 'feat: original subject',
                    Body: 'Para 1.\n\nPara 2.\n\nReviewed-by: Bob <bob@example.com>',
                    HasBody: true,
                  },
                } satisfies HostToWebviewMessage,
              }),
            );
          });
        } else if (msg.method === 'diff.commit') {
          queueMicrotask(() => {
            window.dispatchEvent(
              new MessageEvent('message', {
                data: {
                  type: 'rpcResult',
                  id: msg.id,
                  result: { hash: 'def5678' },
                } satisfies HostToWebviewMessage,
              }),
            );
          });
        }
      },
      getState: () => undefined,
      setState: () => {},
    });

    patchWorkbenchState({
      hostId: 'remote-1',
      repoPath: '/repos/grove',
      worktreePath: '/repos/grove',
      repoName: 'grove',
      snapshot: makeDirtySnapshot(true),
    });

    const onRefresh = vi.fn();
    render(<ChangesStage onRefresh={onRefresh} onReloadDiffOptions={vi.fn()} />);

    fireEvent.click(screen.getByLabelText('Amend'));

    await waitFor(() => {
      expect((screen.getByLabelText('Commit summary') as HTMLInputElement).value).toBe(
        'feat: original subject',
      );
      expect((screen.getByLabelText('Commit body') as HTMLTextAreaElement).value).toBe(
        'Para 1.\n\nPara 2.\n\nReviewed-by: Bob <bob@example.com>',
      );
    });

    const rpcCalls = sent.filter(
      (m): m is Extract<WebviewToHostMessage, { type: 'rpc' }> => m.type === 'rpc',
    );
    expect(rpcCalls.some((m) => m.method === 'history.listCommits')).toBe(false);
    expect(rpcCalls.find((m) => m.method === 'history.getCommitDetail')?.params).toEqual({
      hostId: 'remote-1',
      repoPath: '/repos/grove',
      hash: 'HEAD',
    });

    const commitBtn = screen.getByRole('button', { name: /Commit/i }) as HTMLButtonElement;
    expect(commitBtn.disabled).toBe(false);
    fireEvent.click(commitBtn);

    await waitFor(() => {
      const commitCall = sent.find(
        (m): m is Extract<WebviewToHostMessage, { type: 'rpc' }> =>
          m.type === 'rpc' && m.method === 'diff.commit',
      );
      expect(commitCall?.params).toEqual({
        repoPath: '/repos/grove',
        message: '',
        amend: true,
      });
    });
    expect(onRefresh).toHaveBeenCalledTimes(1);
  });

  it('sends edited message when user modifies backfilled Amend message and disables commit if cleared', async () => {
    const sent: WebviewToHostMessage[] = [];
    window.acquireVsCodeApi = () => ({
      postMessage(msg: WebviewToHostMessage) {
        sent.push(msg);
        if (msg.type !== 'rpc') return;
        if (msg.method === 'history.getCommitDetail') {
          queueMicrotask(() => {
            window.dispatchEvent(
              new MessageEvent('message', {
                data: {
                  type: 'rpcResult',
                  id: msg.id,
                  result: {
                    Hash: 'abc1234',
                    ShortHash: 'abc1234',
                    Author: 'Alice',
                    Date: '2026-12-11',
                    Subject: 'old subject',
                    Body: 'old body',
                  },
                } satisfies HostToWebviewMessage,
              }),
            );
          });
        } else if (msg.method === 'diff.commit') {
          queueMicrotask(() => {
            window.dispatchEvent(
              new MessageEvent('message', {
                data: {
                  type: 'rpcResult',
                  id: msg.id,
                  result: { hash: 'new999' },
                } satisfies HostToWebviewMessage,
              }),
            );
          });
        }
      },
      getState: () => undefined,
      setState: () => {},
    });

    patchWorkbenchState({
      hostId: 'local',
      repoPath: '/repos/grove',
      worktreePath: '/repos/grove',
      repoName: 'grove',
      snapshot: makeDirtySnapshot(true),
    });

    render(<ChangesStage onRefresh={vi.fn()} onReloadDiffOptions={vi.fn()} />);

    fireEvent.click(screen.getByLabelText('Amend'));
    await waitFor(() => {
      expect((screen.getByLabelText('Commit summary') as HTMLInputElement).value).toBe('old subject');
    });

    const summaryInput = screen.getByLabelText('Commit summary') as HTMLInputElement;
    const commitBtn = screen.getByRole('button', { name: /Commit/i }) as HTMLButtonElement;

    // Manually clearing summary disables Commit.
    fireEvent.change(summaryInput, { target: { value: '' } });
    expect(commitBtn.disabled).toBe(true);

    // Editing to a new subject sends the edited subject + body.
    fireEvent.change(summaryInput, { target: { value: 'new subject' } });
    expect(commitBtn.disabled).toBe(false);
    fireEvent.click(commitBtn);

    await waitFor(() => {
      const commitCall = sent.find(
        (m): m is Extract<WebviewToHostMessage, { type: 'rpc' }> =>
          m.type === 'rpc' && m.method === 'diff.commit',
      );
      expect(commitCall?.params).toEqual({
        repoPath: '/repos/grove',
        message: 'new subject\n\nold body',
        amend: true,
      });
    });
  });

  it('drops stale backfill responses when user types+clears, unchecks Amend, or switches repo/host during load', async () => {
    const pendingBackfillIds: string[] = [];
    window.acquireVsCodeApi = () => ({
      postMessage(msg: WebviewToHostMessage) {
        if (msg.type === 'rpc' && msg.method === 'history.getCommitDetail') {
          pendingBackfillIds.push(msg.id);
        }
      },
      getState: () => undefined,
      setState: () => {},
    });

    patchWorkbenchState({
      hostId: 'local',
      repoPath: '/repos/repo-a',
      worktreePath: '/repos/repo-a',
      repoName: 'repo-a',
      snapshot: makeDirtySnapshot(false),
    });

    render(<ChangesStage onRefresh={vi.fn()} onReloadDiffOptions={vi.fn()} />);

    const amendCheckbox = screen.getByLabelText('Amend') as HTMLInputElement;
    const summaryInput = screen.getByLabelText('Commit summary') as HTMLInputElement;

    // 1. User types then clears summary while backfill is in flight -> stale response must be ignored.
    fireEvent.click(amendCheckbox);
    expect(pendingBackfillIds).toHaveLength(1);
    const req1 = pendingBackfillIds[0];

    fireEvent.change(summaryInput, { target: { value: 'draft' } });
    fireEvent.change(summaryInput, { target: { value: '' } });

    respondRpc(req1, { Subject: 'stale subject 1', Body: 'stale body 1' });
    await Promise.resolve();
    expect(summaryInput.value).toBe('');

    // 2. User unchecks Amend while backfill is in flight -> stale response must be ignored.
    fireEvent.click(amendCheckbox); // uncheck
    fireEvent.click(amendCheckbox); // re-check -> starts req2
    expect(pendingBackfillIds).toHaveLength(2);
    const req2 = pendingBackfillIds[1];

    fireEvent.click(amendCheckbox); // uncheck before req2 resolves
    respondRpc(req2, { Subject: 'stale subject 2', Body: 'stale body 2' });
    await Promise.resolve();
    expect(summaryInput.value).toBe('');

    // 3. Switching repoPath while backfill is in flight -> stale response must be ignored.
    fireEvent.click(amendCheckbox); // check -> starts req3
    expect(pendingBackfillIds).toHaveLength(3);
    const req3 = pendingBackfillIds[2];

    act(() => {
      patchWorkbenchState({
        repoPath: '/repos/repo-b',
        worktreePath: '/repos/repo-b',
        repoName: 'repo-b',
      });
    });

    respondRpc(req3, { Subject: 'stale subject 3', Body: 'stale body 3' });
    await Promise.resolve();
    expect(summaryInput.value).toBe('');

    // 4. Switching hostId while backfill is in flight -> stale response must be ignored.
    fireEvent.click(amendCheckbox); // uncheck
    fireEvent.click(amendCheckbox); // check -> starts req4
    expect(pendingBackfillIds).toHaveLength(4);
    const req4 = pendingBackfillIds[3];

    act(() => {
      patchWorkbenchState({ hostId: 'peer-2' });
    });

    respondRpc(req4, { Subject: 'stale subject 4', Body: 'stale body 4' });
    await Promise.resolve();
    expect(summaryInput.value).toBe('');
  });
});
