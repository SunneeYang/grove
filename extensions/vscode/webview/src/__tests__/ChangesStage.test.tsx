import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { ChangesStage } from '../components/ChangesStage';
import { ConflictBanner } from '../components/ConflictBanner';
import { patchWorkbenchState } from '../store/useWorkbenchStore';
import type { FileChange, FileDiff, HostToWebviewMessage, RepoSnapshot, WebviewToHostMessage } from '../types';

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

    // 3. Switching repoPath while backfill is in flight -> remount resets composer & drops stale response.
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

    const repoBAmend = screen.getByLabelText('Amend') as HTMLInputElement;
    const repoBSummary = screen.getByLabelText('Commit summary') as HTMLInputElement;
    expect(repoBAmend.checked).toBe(false);
    expect(repoBSummary.value).toBe('');

    respondRpc(req3, { Subject: 'stale subject 3', Body: 'stale body 3' });
    await Promise.resolve();
    expect(repoBSummary.value).toBe('');

    // 4. Switching hostId while backfill is in flight -> remount resets composer & drops stale response.
    fireEvent.change(repoBSummary, { target: { value: 'unsent draft' } });
    fireEvent.change(repoBSummary, { target: { value: '' } });
    fireEvent.click(repoBAmend); // check -> starts req4
    expect(pendingBackfillIds).toHaveLength(4);
    const req4 = pendingBackfillIds[3];

    act(() => {
      patchWorkbenchState({ hostId: 'peer-2' });
    });

    const peer2Summary = screen.getByLabelText('Commit summary') as HTMLInputElement;
    expect((screen.getByLabelText('Amend') as HTMLInputElement).checked).toBe(false);
    respondRpc(req4, { Subject: 'stale subject 4', Body: 'stale body 4' });
    await Promise.resolve();
    expect(peer2Summary.value).toBe('');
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

describe('ChangesStage Desktop-aligned layout', () => {
  it('mounts CommitComposer in the right diff pane with branch label, staged status, and always-visible body', () => {
    window.acquireVsCodeApi = () => ({
      postMessage() {},
      getState: () => undefined,
      setState: () => {},
    });

    const snap = makeSnapshot([
      { Path: 'src/staged.ts', Status: 'M', Staged: true },
      { Path: 'src/unstaged.ts', Status: 'M', Staged: false },
    ]);
    snap.Branches[0] = { ...snap.Branches[0], Name: 'feature/ui', FullRef: 'refs/heads/feature/ui' };

    patchWorkbenchState({
      hostId: 'local',
      repoPath: '/repos/grove',
      worktreePath: '/repos/grove',
      repoName: 'grove',
      snapshot: snap,
    });

    const { container } = render(<ChangesStage onRefresh={vi.fn()} onReloadDiffOptions={vi.fn()} />);
    const filesPane = container.querySelector('.g-files-pane') as HTMLElement;
    const diffPane = container.querySelector('.g-diff-pane') as HTMLElement;
    const commitDock = screen.getByTestId('commit-dock');

    expect(diffPane.contains(commitDock)).toBe(true);
    expect(filesPane.contains(commitDock)).toBe(false);
    expect(within(commitDock).getByText('feature/ui')).toBeTruthy();
    expect(within(commitDock).getByText('1 staged')).toBeTruthy();
    expect(within(commitDock).getByLabelText('Commit body')).toBeTruthy();

    act(() => {
      patchWorkbenchState({
        snapshot: { ...makeSnapshot([]), Branches: [] },
      });
    });

    expect(within(commitDock).getByText('Detached HEAD')).toBeTruthy();
    expect(within(commitDock).getByText('No staged files')).toBeTruthy();

    fireEvent.click(within(commitDock).getByLabelText('Amend'));
    expect(within(commitDock).getByText('Amending HEAD')).toBeTruthy();
  });

  it('keeps split panes and CommitComposer mounted on a clean working tree so Amend can submit', async () => {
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
                  result: { Subject: 'chore: last', Body: '' },
                } satisfies HostToWebviewMessage,
              }),
            );
          });
        } else if (msg.method === 'diff.commit') {
          queueMicrotask(() => {
            window.dispatchEvent(
              new MessageEvent('message', {
                data: { type: 'rpcResult', id: msg.id, result: {} } satisfies HostToWebviewMessage,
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
      snapshot: makeSnapshot([]),
    });

    const onRefresh = vi.fn();
    const { container } = render(<ChangesStage onRefresh={onRefresh} onReloadDiffOptions={vi.fn()} />);
    const filesPane = container.querySelector('.g-files-pane') as HTMLElement;
    const diffPane = container.querySelector('.g-diff-pane') as HTMLElement;

    expect(within(filesPane).getByText('No unstaged changes')).toBeTruthy();
    expect(within(filesPane).getByText('No staged changes')).toBeTruthy();
    expect(within(diffPane).getByText('Working tree is clean')).toBeTruthy();
    expect(diffPane.contains(screen.getByTestId('commit-dock'))).toBe(true);

    fireEvent.click(screen.getByLabelText('Amend'));
    await waitFor(() => {
      expect((screen.getByLabelText('Commit summary') as HTMLInputElement).value).toBe('chore: last');
    });
    fireEvent.click(screen.getByRole('button', { name: 'Amend' }));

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

  it('filters files across sections, shows No matching files, and resets on repo or host switch', () => {
    const snap = makeSnapshot([
      { Path: 'src/conflict.ts', Status: 'UU', Staged: false },
      { Path: 'src/alpha.ts', Status: 'M', Staged: false },
      { Path: 'docs/readme.md', Status: 'M', Staged: false },
      { Path: 'src/beta.ts', Status: 'A', Staged: true },
    ]);

    patchWorkbenchState({
      hostId: 'local',
      repoPath: '/repos/a',
      worktreePath: '/repos/a',
      repoName: 'a',
      snapshot: snap,
    });

    render(<ChangesStage onRefresh={vi.fn()} onReloadDiffOptions={vi.fn()} />);
    const filterInput = screen.getByLabelText('Filter files') as HTMLInputElement;

    fireEvent.change(filterInput, { target: { value: 'alpha' } });
    expect(screen.getByText('alpha.ts').getAttribute('title')).toBe('src/alpha.ts');
    expect(screen.getByText('src')).toBeTruthy();
    expect(screen.queryByTitle('docs/readme.md')).toBeNull();
    expect(screen.queryByText('docs')).toBeNull();
    expect(screen.queryByTitle('src/conflict.ts')).toBeNull();
    expect(screen.queryByTitle('src/beta.ts')).toBeNull();
    expect(screen.getAllByText('No matching files')).toHaveLength(1);

    fireEvent.change(filterInput, { target: { value: 'zzz' } });
    expect(screen.getAllByText('No matching files')).toHaveLength(2);

    act(() => {
      patchWorkbenchState({ repoPath: '/repos/b', worktreePath: '/repos/b', repoName: 'b' });
    });
    expect(filterInput.value).toBe('');
    expect(screen.getByText('readme.md').getAttribute('title')).toBe('docs/readme.md');

    fireEvent.change(filterInput, { target: { value: 'beta' } });
    expect(screen.queryByTitle('docs/readme.md')).toBeNull();

    act(() => {
      patchWorkbenchState({ hostId: 'peer-1' });
    });
    expect(filterInput.value).toBe('');
    expect(screen.getByText('readme.md').getAttribute('title')).toBe('docs/readme.md');
  });

  it('groups conflicted files, deduplicates by path, hides row actions, and excludes them from bulk actions', async () => {
    const sent: WebviewToHostMessage[] = [];
    window.acquireVsCodeApi = () => ({
      postMessage(msg: WebviewToHostMessage) {
        sent.push(msg);
        if (
          msg.type === 'rpc' &&
          (msg.method === 'diff.stage' ||
            msg.method === 'diff.discardFiles' ||
            msg.method === 'branch.resolveConflict')
        ) {
          queueMicrotask(() => {
            window.dispatchEvent(
              new MessageEvent('message', {
                data: { type: 'rpcResult', id: msg.id, result: {} } satisfies HostToWebviewMessage,
              }),
            );
          });
        } else if (msg.type === 'confirmAction') {
          queueMicrotask(() => {
            window.dispatchEvent(
              new MessageEvent('message', {
                data: { type: 'confirmResult', id: msg.id, confirmed: true } satisfies HostToWebviewMessage,
              }),
            );
          });
        }
      },
      getState: () => undefined,
      setState: () => {},
    });

    const snap = makeSnapshot([
      { Path: 'src/dup.ts', Status: 'U', ConflictCode: 'UU', Staged: false },
      { Path: 'src/dup.ts', Status: 'U', ConflictCode: 'UU', Staged: true },
      { Path: 'src/op.ts', Status: 'U', ConflictCode: 'AU', Staged: false },
      { Path: 'src/normal.ts', Status: 'M', Staged: false },
    ]);
    snap.Operation = {
      Kind: 'merge',
      InProgress: true,
      HasConflicts: true,
      ConflictFiles: ['src/dup.ts', 'src/op.ts'],
      OursLabel: 'HEAD (main)',
      TheirsLabel: 'MERGE_HEAD (feat)',
      CurrentSHA: 'deadbee',
      CurrentSubject: 'feat: login retry',
    };

    const dupDiff: FileDiff = {
      Path: 'src/dup.ts',
      Status: 'U',
      Kind: 'text',
      Conflict: {
        Code: 'UU',
        Ours: { Label: 'HEAD (main)', ShortSHA: '1111111', BlobOID: 'oid-ours-1', ByteSize: 42, Absent: false, IsBinary: false },
        Theirs: { Label: 'MERGE_HEAD (feat)', ShortSHA: '2222222', BlobOID: 'oid-theirs-1', ByteSize: 45, Absent: false, IsBinary: false },
        Regions: [{ Index: 1, StartRow: 0, EndRow: 1, OursLines: 1, TheirsLines: 1 }],
        Rows: [
          {
            Kind: 'conflict',
            RegionIndex: 1,
            Ours: { LineNum: 1, Text: 'const timeout = 1000;', WordSpans: [{ Start: 16, End: 20 }] },
            Theirs: { LineNum: 1, Text: 'const timeout = 5000;', WordSpans: [{ Start: 16, End: 20 }] },
          },
        ],
        WorkingMarkers: 1,
      },
    };

    patchWorkbenchState({
      hostId: 'local',
      repoPath: '/repos/grove',
      worktreePath: '/repos/grove',
      repoName: 'grove',
      snapshot: snap,
      diff: dupDiff,
    });

    render(<ChangesStage onRefresh={vi.fn()} onReloadDiffOptions={vi.fn()} />);

    const conflictsGroup = screen.getByTestId('conflicts-group');
    expect(within(conflictsGroup).getByText('Conflicts (2)')).toBeTruthy();
    expect(within(conflictsGroup).getByText('src')).toBeTruthy();
    expect(screen.getAllByTitle('src/dup.ts')).toHaveLength(1);
    expect(within(conflictsGroup).getByText('dup.ts').getAttribute('title')).toBe('src/dup.ts');
    expect(within(conflictsGroup).getByText('op.ts').getAttribute('title')).toBe('src/op.ts');
    // 2-letter conflict codes shown; clickable inline Mark Resolved button removed!
    expect(within(conflictsGroup).getByText('UU')).toBeTruthy();
    expect(within(conflictsGroup).getByText('AU')).toBeTruthy();
    expect(within(conflictsGroup).queryByRole('button', { name: 'Mark src/dup.ts as resolved' })).toBeNull();
    expect(within(conflictsGroup).queryByRole('button', { name: 'Mark src/op.ts as resolved' })).toBeNull();
    expect(within(conflictsGroup).getByRole('button', { name: 'Open Merge Editor for src/dup.ts' })).toBeTruthy();
    expect(within(conflictsGroup).queryByRole('button', { name: /Discard/i })).toBeNull();
    expect(screen.getByText('No staged changes')).toBeTruthy();

    // Commit dock collapses into a 44px lock strip during an in-progress merge.
    expect(screen.getByTestId('commit-lock-strip')).toBeTruthy();
    expect(screen.queryByTestId('commit-dock')).toBeNull();

    // Selecting a conflicted file renders 2-Way | Summary ConflictCompareView (STRICTLY NO 3-Way!).
    fireEvent.click(within(conflictsGroup).getByText('dup.ts'));
    const compareView = screen.getByTestId('conflict-compare-view');
    expect(within(compareView).getByRole('tab', { name: '2-Way' }).getAttribute('aria-selected')).toBe('true');
    expect(within(compareView).getByRole('tab', { name: 'Summary' })).toBeTruthy();
    expect(within(compareView).queryByRole('tab', { name: /3-Way|Base/i })).toBeNull();

    // Marker Guard: WorkingMarkers == 1 disables Mark Resolved and offers Stage with markers… confirmation.
    const markBtn = within(compareView).getByRole('button', { name: 'Mark Resolved' }) as HTMLButtonElement;
    expect(markBtn.disabled).toBe(true);
    fireEvent.click(within(compareView).getByRole('button', { name: 'Stage with markers…' }));
    const stageMarkersDialog = screen.getByRole('dialog', { name: 'Stage file with conflict markers?' });
    fireEvent.click(within(stageMarkersDialog).getByRole('button', { name: 'Stage Anyway' }));
    await waitFor(() => {
      const stageAnywayCall = sent.find(
        (m): m is Extract<WebviewToHostMessage, { type: 'rpc' }> =>
          m.type === 'rpc' &&
          m.method === 'branch.resolveConflict' &&
          (m.params as Record<string, unknown>)?.resolution === 'resolved',
      );
      expect(stageAnywayCall?.params).toEqual({
        repoPath: '/repos/grove',
        path: 'src/dup.ts',
        resolution: 'resolved',
        expectedCode: 'UU',
        expectedOursOID: 'oid-ours-1',
        expectedTheirsOID: 'oid-theirs-1',
      });
      // Explicit Stage Anyway MUST NOT set requireCleanMarkers!
      expect((stageAnywayCall?.params as Record<string, unknown>)?.requireCleanMarkers).toBeUndefined();
    });

    // Spatial Use Ours… opens bound confirmation dialog defaulting focus to Cancel.
    fireEvent.click(within(compareView).getByRole('button', { name: 'Use Ours…' }));
    const confirmDialog = screen.getByRole('dialog', { name: 'Use Ours for entire file?' });
    expect(document.activeElement).toBe(within(confirmDialog).getByRole('button', { name: 'Cancel' }));
    fireEvent.click(within(confirmDialog).getByRole('button', { name: 'Use Ours' }));
    await waitFor(() => {
      expect(sent).toContainEqual(
        expect.objectContaining({
          type: 'rpc',
          method: 'branch.resolveConflict',
          params: {
            repoPath: '/repos/grove',
            path: 'src/dup.ts',
            resolution: 'ours',
            expectedCode: 'UU',
            expectedOursOID: 'oid-ours-1',
            expectedTheirsOID: 'oid-theirs-1',
          },
        }),
      );
    });

    // Selecting AU file maps Theirs (absent!) to "Delete file…" and Ours (present) to "Keep modified…".
    fireEvent.click(within(conflictsGroup).getByText('op.ts'));
    expect(within(compareView).getByRole('button', { name: 'Keep modified…' })).toBeTruthy();
    fireEvent.click(within(compareView).getByRole('button', { name: 'Delete file…' }));
    const delDialog = screen.getByRole('dialog', { name: 'Delete src/op.ts?' });
    expect(within(delDialog).getByText(/Delete src\/op\.ts from the working tree/i)).toBeTruthy();
    // Snapshot drift auto-closes open confirmation dialog without writing!
    act(() => {
      const nextSnap = makeSnapshot([
        { Path: 'src/op.ts', Status: 'U', ConflictCode: 'UU', Staged: false },
      ]);
      nextSnap.Operation = { ...snap.Operation, CurrentSHA: '9999999' };
      patchWorkbenchState({ snapshot: nextSnap });
    });
    expect(screen.queryByRole('dialog')).toBeNull();

    // Restore original snapshot to verify Stage All & Discard All still skip conflicted files.
    act(() => {
      patchWorkbenchState({ snapshot: snap });
    });
    fireEvent.click(screen.getByRole('button', { name: 'Stage All' }));
    await waitFor(() => {
      const stageCall = sent.find(
        (m): m is Extract<WebviewToHostMessage, { type: 'rpc' }> =>
          m.type === 'rpc' && m.method === 'diff.stage',
      );
      expect(stageCall?.params).toEqual({ repoPath: '/repos/grove', paths: ['src/normal.ts'] });
    });

    fireEvent.click(screen.getByRole('button', { name: 'Discard All' }));
    await waitFor(() => {
      const discardCall = sent.find(
        (m): m is Extract<WebviewToHostMessage, { type: 'rpc' }> =>
          m.type === 'rpc' && m.method === 'diff.discardFiles',
      );
      expect(discardCall?.params).toEqual({ repoPath: '/repos/grove', paths: ['src/normal.ts'] });
    });
  });

  it('promotes Mark Resolved when WorkingMarkers === 0 and renders adaptive Commit Dock for no-op conflicts', async () => {
    const sent: WebviewToHostMessage[] = [];
    window.acquireVsCodeApi = () => ({
      postMessage(msg: WebviewToHostMessage) {
        sent.push(msg);
        if (msg.type === 'rpc' && msg.method === 'branch.resolveConflict') {
          queueMicrotask(() => {
            window.dispatchEvent(
              new MessageEvent('message', {
                data: { type: 'rpcResult', id: msg.id, result: {} } satisfies HostToWebviewMessage,
              }),
            );
          });
        }
      },
      getState: () => undefined,
      setState: () => {},
    });

    // No-op (autostash) conflict: InProgress=false, HasConflicts=true.
    const snap = makeSnapshot([
      { Path: 'src/stash.ts', Status: 'U', ConflictCode: 'UU', Staged: false },
    ]);
    snap.Operation = { Kind: '', InProgress: false, HasConflicts: true, ConflictFiles: ['src/stash.ts'] };
    const cleanDiff: FileDiff = {
      Path: 'src/stash.ts',
      Status: 'U',
      Kind: 'text',
      Conflict: {
        Code: 'UU',
        Ours: { Label: 'Working Tree', ShortSHA: '1111111', BlobOID: 'oid-a', ByteSize: 20, Absent: false, IsBinary: false },
        Theirs: { Label: 'Stash', ShortSHA: '2222222', BlobOID: 'oid-b', ByteSize: 22, Absent: false, IsBinary: false },
        Regions: [{ Index: 1, StartRow: 0, EndRow: 1, OursLines: 1, TheirsLines: 1 }],
        Rows: [
          {
            Kind: 'conflict',
            RegionIndex: 1,
            Ours: { LineNum: 1, Text: 'a = 1' },
            Theirs: { LineNum: 1, Text: 'a = 2' },
          },
        ],
        WorkingMarkers: 0,
      },
    };

    patchWorkbenchState({
      hostId: 'local',
      repoPath: '/repos/grove',
      worktreePath: '/repos/grove',
      repoName: 'grove',
      snapshot: snap,
      selectedTarget: { filePath: 'src/stash.ts', staged: false },
      diff: cleanDiff,
    });

    render(
      <>
        <ConflictBanner onRefresh={vi.fn()} />
        <ChangesStage onRefresh={vi.fn()} onReloadDiffOptions={vi.fn()} />
      </>,
    );

    // No-Op banner shows zero Continue/Skip/Abort buttons.
    const banner = screen.getByRole('status');
    expect(within(banner).queryByRole('button', { name: /Continue|Skip|Abort/i })).toBeNull();

    // Commit Dock stays editable with guardrail strip, while BOTH Amend & Commit are disabled.
    expect(screen.getByTestId('commit-dock')).toBeTruthy();
    expect(screen.getByTestId('commit-guardrail')).toBeTruthy();
    expect((screen.getByLabelText('Amend') as HTMLInputElement).disabled).toBe(true);
    expect((screen.getByRole('button', { name: 'Commit' }) as HTMLButtonElement).disabled).toBe(true);

    // WorkingMarkers === 0 promotes Mark Resolved and shows read-only clean indicator on row.
    const markBtn = screen.getByRole('button', { name: 'Mark Resolved' }) as HTMLButtonElement;
    expect(markBtn.disabled).toBe(false);
    expect(screen.getByLabelText('No conflict markers detected in src/stash.ts')).toBeTruthy();
    fireEvent.click(markBtn);
    await waitFor(() => {
      expect(sent).toContainEqual(
        expect.objectContaining({
          type: 'rpc',
          method: 'branch.resolveConflict',
          params: {
            repoPath: '/repos/grove',
            path: 'src/stash.ts',
            resolution: 'resolved',
            expectedCode: 'UU',
            expectedOursOID: 'oid-a',
            expectedTheirsOID: 'oid-b',
            requireCleanMarkers: true,
          },
        }),
      );
    });
  });

  it('auto-closes Use Theirs confirmation when snapshot drifts UU -> AU with same SHA and stale diff, and blocks direct Mark Resolved during loading', () => {
    const sent: WebviewToHostMessage[] = [];
    window.acquireVsCodeApi = () => ({
      postMessage(msg: WebviewToHostMessage) {
        sent.push(msg);
      },
      getState: () => undefined,
      setState: () => {},
    });

    const snapUU = makeSnapshot([
      { Path: 'src/file.ts', Status: 'U', ConflictCode: 'UU', Staged: false },
    ]);
    snapUU.Operation = {
      Kind: 'merge',
      InProgress: true,
      HasConflicts: true,
      ConflictFiles: ['src/file.ts'],
      CurrentSHA: 'same123',
      OursLabel: 'HEAD',
      TheirsLabel: 'MERGE_HEAD',
    };
    const staleDiff: FileDiff = {
      Path: 'src/file.ts',
      Status: 'U',
      Kind: 'text',
      Conflict: {
        Code: 'UU',
        Ours: { Label: 'HEAD', ShortSHA: '111', BlobOID: 'oid-1', ByteSize: 10, Absent: false, IsBinary: false },
        Theirs: { Label: 'MERGE_HEAD', ShortSHA: '222', BlobOID: 'oid-2', ByteSize: 12, Absent: false, IsBinary: false },
        Regions: [{ Index: 1, StartRow: 0, EndRow: 1, OursLines: 1, TheirsLines: 1 }],
        Rows: [
          {
            Kind: 'conflict',
            RegionIndex: 1,
            Ours: { LineNum: 1, Text: 'a = 1' },
            Theirs: { LineNum: 1, Text: 'a = 2' },
          },
        ],
        WorkingMarkers: 0,
      },
    };

    patchWorkbenchState({
      hostId: 'local',
      repoPath: '/repos/grove',
      worktreePath: '/repos/grove',
      repoName: 'grove',
      snapshot: snapUU,
      selectedTarget: { filePath: 'src/file.ts', staged: false },
      diff: staleDiff,
      diffLoading: false,
      diffError: null,
    });

    render(<ChangesStage onRefresh={vi.fn()} onReloadDiffOptions={vi.fn()} />);

    // Open Use Theirs… confirmation while file is UU.
    fireEvent.click(screen.getByRole('button', { name: 'Use Theirs…' }));
    expect(screen.getByRole('dialog', { name: 'Use Theirs for entire file?' })).toBeTruthy();

    // Mutate ONLY snapshot.Changes UU -> AU, keeping SAME path, SAME CurrentSHA, and STALE UU diff!
    act(() => {
      const snapAU = makeSnapshot([
        { Path: 'src/file.ts', Status: 'U', ConflictCode: 'AU', Staged: false },
      ]);
      snapAU.Operation = { ...snapUU.Operation };
      patchWorkbenchState({ snapshot: snapAU });
    });

    // Confirmation modal MUST auto-close, zero resolveConflict RPC sent, live button reflects AU deletion,
    // and stale WorkingMarkers === 0 MUST NOT allow direct Mark Resolved!
    expect(screen.queryByRole('dialog')).toBeNull();
    expect(sent.filter((m) => m.type === 'rpc' && m.method === 'branch.resolveConflict')).toHaveLength(0);
    expect(screen.getByRole('button', { name: 'Delete file…' })).toBeTruthy();
    expect((screen.getByRole('button', { name: 'Mark Resolved' }) as HTMLButtonElement).disabled).toBe(true);

    // Also verify diffLoading disables direct Mark Resolved even when snapshot matches stale diff.
    act(() => {
      patchWorkbenchState({ snapshot: snapUU, diffLoading: true });
    });
    expect((screen.getByRole('button', { name: 'Mark Resolved' }) as HTMLButtonElement).disabled).toBe(true);
  });

  it('defaults to tree mode, posts setFileTreeMode on toggle, persists across remount and repo switch, and reflects host sync', () => {
    const sent: WebviewToHostMessage[] = [];
    window.acquireVsCodeApi = () => ({
      postMessage(msg: WebviewToHostMessage) {
        sent.push(msg);
      },
      getState: () => undefined,
      setState: () => {},
    });

    patchWorkbenchState({
      hostId: 'local',
      repoPath: '/repos/a',
      worktreePath: '/repos/a',
      repoName: 'a',
      snapshot: makeDirtySnapshot(false),
    });

    const { unmount } = render(<ChangesStage onRefresh={vi.fn()} onReloadDiffOptions={vi.fn()} />);
    expect(screen.getByRole('button', { name: 'Switch to flat list' })).toBeTruthy();
    expect(screen.getByText('src')).toBeTruthy();
    expect(screen.getByText('app.ts').getAttribute('title')).toBe('src/app.ts');

    fireEvent.click(screen.getByRole('button', { name: 'Switch to flat list' }));
    expect(sent).toEqual([{ type: 'setFileTreeMode', enabled: false }]);
    expect(screen.getByRole('button', { name: 'Switch to tree view' })).toBeTruthy();
    expect(screen.getByText('src/app.ts')).toBeTruthy();
    expect(screen.queryByText('src')).toBeNull();

    act(() => {
      patchWorkbenchState({ repoPath: '/repos/b', worktreePath: '/repos/b', repoName: 'b' });
    });
    expect(screen.getByText('src/app.ts')).toBeTruthy();

    unmount();
    render(<ChangesStage onRefresh={vi.fn()} onReloadDiffOptions={vi.fn()} />);
    expect(screen.getByRole('button', { name: 'Switch to tree view' })).toBeTruthy();
    expect(screen.getByText('src/app.ts')).toBeTruthy();

    act(() => {
      patchWorkbenchState({ fileTreeMode: true });
    });
    expect(screen.getByRole('button', { name: 'Switch to flat list' })).toBeTruthy();
    expect(screen.getByText('src')).toBeTruthy();
    expect(screen.getByText('app.ts').getAttribute('title')).toBe('src/app.ts');
    expect(sent).toHaveLength(1);
  });
});
