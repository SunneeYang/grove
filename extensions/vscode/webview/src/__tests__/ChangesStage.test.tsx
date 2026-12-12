import { act, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { ChangesStage } from '../components/ChangesStage';
import { patchWorkbenchState } from '../store/useWorkbenchStore';
import type { FileChange, HostToWebviewMessage, RepoSnapshot, WebviewToHostMessage } from '../types';

function makeSnapshot(changes: FileChange[]): RepoSnapshot {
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
    Changes: changes,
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

function makeDirtySnapshot(staged = true): RepoSnapshot {
  return makeSnapshot([{ Path: 'src/app.ts', Status: 'M', Staged: staged }]);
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

const originalPlatform = Object.getOwnPropertyDescriptor(window.navigator, 'platform');
const originalUserAgent = Object.getOwnPropertyDescriptor(window.navigator, 'userAgent');

function setNavigatorPlatform(platform: string, userAgent: string) {
  Object.defineProperty(window.navigator, 'platform', { configurable: true, value: platform });
  Object.defineProperty(window.navigator, 'userAgent', { configurable: true, value: userAgent });
}

afterEach(() => {
  if (originalPlatform) {
    Object.defineProperty(window.navigator, 'platform', originalPlatform);
  }
  if (originalUserAgent) {
    Object.defineProperty(window.navigator, 'userAgent', originalUserAgent);
  }
});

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

    const amendBtn = screen.getByRole('button', { name: 'Amend' }) as HTMLButtonElement;
    expect(amendBtn.disabled).toBe(false);
    fireEvent.click(amendBtn);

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
    const amendBtn = screen.getByRole('button', { name: 'Amend' }) as HTMLButtonElement;

    // Manually clearing summary disables Amend.
    fireEvent.change(summaryInput, { target: { value: '' } });
    expect(amendBtn.disabled).toBe(true);

    // Editing to a new subject sends the edited subject + body.
    fireEvent.change(summaryInput, { target: { value: 'new subject' } });
    expect(amendBtn.disabled).toBe(false);
    fireEvent.click(amendBtn);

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

describe('ChangesStage working-tree target guard and commit action bar', () => {
  it('never highlights or displays a non-working-tree target matching a working-tree filename', () => {
    patchWorkbenchState({
      repoPath: '/repos/grove',
      worktreePath: '/repos/grove',
      repoName: 'grove',
      mode: 'changes',
      snapshot: makeSnapshot([{ Path: 'README.md', Status: 'M', Staged: false }]),
      selectedTarget: { filePath: 'README.md', commitHash: 'deadbeef' },
      diff: { Kind: 'text', Path: 'README.md', Hunks: [] },
    });

    const { container } = render(<ChangesStage onRefresh={vi.fn()} onReloadDiffOptions={vi.fn()} />);

    expect(container.querySelectorAll('.g-files-pane .g-tree-row.is-selected')).toHaveLength(0);
    expect(screen.getByText('Select a file to inspect its diff.')).toBeTruthy();

    // Selecting the working-tree row activates it cleanly
    fireEvent.click(screen.getByText('README.md'));
    expect(container.querySelectorAll('.g-files-pane .g-tree-row.is-selected')).toHaveLength(1);
  });

  it('renders concise Commit/Amend/Committing labels, platform-aware shortcut in title, and wrap styling', async () => {
    setNavigatorPlatform('MacIntel', 'Mozilla/5.0 (Macintosh; Intel Mac OS X 14_0)');

    let resolveCommit: (() => void) | null = null;
    window.acquireVsCodeApi = () => ({
      postMessage(msg: WebviewToHostMessage) {
        if (msg.type === 'rpc' && msg.method === 'diff.commit') {
          resolveCommit = () => {
            window.dispatchEvent(
              new MessageEvent('message', {
                data: { type: 'rpcResult', id: msg.id, result: {} } satisfies HostToWebviewMessage,
              }),
            );
          };
        } else if (msg.type === 'rpc' && msg.method === 'history.getCommitDetail') {
          queueMicrotask(() => {
            window.dispatchEvent(
              new MessageEvent('message', {
                data: {
                  type: 'rpcResult',
                  id: msg.id,
                  result: { Subject: 'Previous subject', Body: '' },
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
      repoPath: '/repos/grove',
      worktreePath: '/repos/grove',
      repoName: 'grove',
      mode: 'changes',
      snapshot: makeSnapshot([{ Path: 'README.md', Status: 'M', Staged: true }]),
    });

    const { unmount } = render(<ChangesStage onRefresh={vi.fn()} onReloadDiffOptions={vi.fn()} />);

    const actionBar = screen.getByTestId('commit-action-bar');
    expect(actionBar.style.flexWrap).toBe('wrap');

    const commitBtn = screen.getByRole('button', { name: 'Commit' });
    expect(commitBtn.textContent).toBe('Commit');
    expect(commitBtn.textContent).not.toContain('⌘');
    expect(commitBtn.getAttribute('title')).toBe('Commit (⌘↩)');
    expect(commitBtn.style.marginLeft).toBe('auto');

    // Toggle Amend -> label switches to Amend and title updates
    fireEvent.click(screen.getByLabelText('Amend'));
    const amendBtn = await screen.findByRole('button', { name: 'Amend' });
    expect(amendBtn.getAttribute('title')).toBe('Amend (⌘↩)');

    // Submit -> shows Committing... while busy
    fireEvent.change(screen.getByLabelText('Commit summary'), { target: { value: 'Fix layout' } });
    fireEvent.click(amendBtn);
    await waitFor(() => {
      expect(screen.getByRole('button', { name: 'Committing...' })).toBeTruthy();
    });
    act(() => {
      resolveCommit?.();
    });
    await waitFor(() => {
      expect(screen.getByRole('button', { name: 'Commit' })).toBeTruthy();
    });

    unmount();

    // Non-macOS platform shows Ctrl+Enter in title
    setNavigatorPlatform('Win32', 'Mozilla/5.0 (Windows NT 10.0; Win64; x64)');
    render(<ChangesStage onRefresh={vi.fn()} onReloadDiffOptions={vi.fn()} />);
    const winCommitBtn = screen.getByRole('button', { name: 'Commit' });
    expect(winCommitBtn.getAttribute('title')).toBe('Commit (Ctrl+Enter)');
  });
});
