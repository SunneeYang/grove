import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { describe, expect, it, vi } from 'vitest';
import { ConflictBanner } from '../components/ConflictBanner';
import { GitFlowDialog } from '../components/GitFlowDialog';
import { MergeRebaseDialog } from '../components/MergeRebaseDialog';
import { RepoNavigator } from '../components/RepoNavigator';
import { TopToolbar } from '../components/TopToolbar';
import { getWorkbenchState, patchWorkbenchState } from '../store/useWorkbenchStore';
import type { HostToWebviewMessage, WebviewToHostMessage } from '../types';

describe('RepoNavigator Git Flow highlighting and menu actions', () => {
  it('highlights Flow button in Pine Teal when on an active Git Flow branch and opens Finish dialog', () => {
    patchWorkbenchState({
      repoPath: '/repos/grove',
      repoName: 'grove',
      snapshot: {
        Branches: [
          {
            Name: 'feature/mooneye',
            FullRef: 'refs/heads/feature/mooneye',
            IsCurrent: true,
            IsRemote: false,
            Ahead: 2,
            Behind: 0,
            HeadSHA: '5b25aae',
          },
          {
            Name: 'develop',
            FullRef: 'refs/heads/develop',
            IsCurrent: false,
            IsRemote: false,
            Ahead: 0,
            Behind: 0,
            HeadSHA: '64e80ff',
          },
        ],
        Stashes: [],
        Changes: [{ Path: 'a.ts', Status: 'M', Staged: false }],
        Operation: { Kind: '', InProgress: false, HasConflicts: false },
        Flow: {
          Initialized: true,
          ProductionBranch: 'main',
          DevelopBranch: 'develop',
          FeaturePrefix: 'feature/',
          ReleasePrefix: 'release/',
          HotfixPrefix: 'hotfix/',
          TagPrefix: 'v',
        },
        HasFlowBranch: true,
        LFS: { Installed: true, Enabled: true, TotalFiles: 4, PointerCount: 1 },
      },
    });

    render(<RepoNavigator onRefresh={vi.fn()} />);

    expect(screen.getByText('LFS (4)')).toBeTruthy();

    const flowBtn = screen.getByRole('button', { name: /Flow/i });
    expect(flowBtn.getAttribute('data-flow-active')).toBe('true');
    expect(flowBtn.className).toContain('is-flow-active');

    fireEvent.click(flowBtn);

    const finishItem = screen.getByRole('menuitem', { name: /Finish Feature 'mooneye'/i });
    expect(finishItem).toBeTruthy();
    expect(screen.getByRole('menuitem', { name: /Start Feature/i })).toBeTruthy();
    expect(screen.getByRole('menuitem', { name: /Start Release/i })).toBeTruthy();
    expect(screen.getByRole('menuitem', { name: /Start Hotfix/i })).toBeTruthy();
    expect(screen.getByRole('menuitem', { name: /Configure Git Flow/i })).toBeTruthy();

    fireEvent.click(finishItem);
    expect(getWorkbenchState().gitFlowDialog).toEqual({
      mode: 'finish',
      kind: 'feature',
      name: 'mooneye',
      branch: 'feature/mooneye',
    });
  });

  it('shows Initialize Git Flow when repo has not initialized Git Flow', () => {
    patchWorkbenchState({
      repoPath: '/repos/grove',
      repoName: 'grove',
      snapshot: {
        Branches: [
          {
            Name: 'main',
            FullRef: 'refs/heads/main',
            IsCurrent: true,
            IsRemote: false,
            Ahead: 0,
            Behind: 0,
            HeadSHA: '64e80ff',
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
        HasFlowBranch: false,
        LFS: { Installed: false, Enabled: false, TotalFiles: 0, PointerCount: 0 },
      },
    });

    render(<RepoNavigator onRefresh={vi.fn()} />);

    const flowBtn = screen.getByRole('button', { name: /Flow/i });
    expect(flowBtn.getAttribute('data-flow-active')).toBe('false');

    fireEvent.click(flowBtn);
    const initItem = screen.getByRole('menuitem', { name: /Initialize Git Flow/i });
    fireEvent.click(initItem);
    expect(getWorkbenchState().gitFlowDialog).toEqual({ mode: 'init' });
  });

  it('shows compact remote host badge in Col 2 header only for remote repositories', () => {
    patchWorkbenchState({
      repoPath: '/repos/grove',
      repoName: 'grove',
      hostId: 'local',
      hostName: '',
      hostKind: 'local',
    });

    const { rerender } = render(<RepoNavigator onRefresh={vi.fn()} />);
    expect(screen.queryByTestId('rail-remote-host-badge')).toBeNull();

    act(() => {
      patchWorkbenchState({
        repoPath: '/srv/grove',
        repoName: 'grove',
        hostId: 'linux-01',
        hostName: 'build-01',
        hostKind: 'ssh',
      });
    });
    rerender(<RepoNavigator onRefresh={vi.fn()} />);

    const badge = screen.getByTestId('rail-remote-host-badge');
    expect(badge.className).toContain('g-badge--remote');
    expect(badge.textContent).toBe('build-01');
  });

  it('sends fixed RPC params for fast-forward and drag-drop merge/rebase, and dismisses popovers on outside click / Escape', () => {
    const rpcCalls: Array<{ method: string; params?: Record<string, unknown> }> = [];
    window.acquireVsCodeApi = () => ({
      postMessage(msg) {
        if (msg.type === 'rpc') {
          rpcCalls.push({ method: msg.method, params: msg.params });
        }
      },
      getState: () => undefined,
      setState: () => {},
    });

    patchWorkbenchState({
      repoPath: '/repos/grove',
      worktreePath: '/repos/grove',
      repoName: 'grove',
      snapshot: {
        Branches: [
          {
            Name: 'feature/mooneye',
            FullRef: 'refs/heads/feature/mooneye',
            IsCurrent: true,
            IsRemote: false,
            Ahead: 0,
            Behind: 0,
            HeadSHA: '111',
          },
          {
            Name: 'develop',
            FullRef: 'refs/heads/develop',
            IsCurrent: false,
            IsRemote: false,
            Ahead: 0,
            Behind: 0,
            HeadSHA: '222',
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

    render(<RepoNavigator onRefresh={vi.fn()} />);

    const developRow = screen.getByText('develop');
    fireEvent.contextMenu(developRow, { clientX: 50, clientY: 80 });
    const menu = screen.getByRole('menu');
    // Moving mouse off context menu must not auto-dismiss it
    fireEvent.mouseLeave(menu);
    expect(screen.getByRole('menu')).toBeTruthy();

    // Fast-Forward sends { repoPath, target } without branch
    fireEvent.click(screen.getByRole('menuitem', { name: /Fast-Forward to develop/i }));
    expect(rpcCalls.at(-1)).toEqual({
      method: 'branch.fastForward',
      params: { repoPath: '/repos/grove', target: 'develop' },
    });

    // Outside pointerdown closes Flow menu; Escape closes context menu
    fireEvent.click(screen.getByRole('button', { name: /Flow/i }));
    expect(screen.getByRole('menu', { name: 'Git Flow menu' })).toBeTruthy();
    fireEvent.pointerDown(document.body);
    expect(screen.queryByRole('menu', { name: 'Git Flow menu' })).toBeNull();

    fireEvent.contextMenu(developRow, { clientX: 9999, clientY: 9999 });
    expect(screen.getByRole('menu')).toBeTruthy();
    fireEvent.keyDown(window, { key: 'Escape' });
    expect(screen.queryByRole('menu')).toBeNull();

    // Drag-and-drop Merge opens Merge dialog with explicit target
    fireEvent.drop(developRow, {
      dataTransfer: { getData: () => 'feature/mooneye' },
    });
    fireEvent.click(screen.getByRole('button', { name: /Merge feature\/mooneye into develop/i }));
    expect(getWorkbenchState().mergeRebaseDialog).toEqual({
      mode: 'merge',
      source: 'feature/mooneye',
      target: 'develop',
      useExplicitTarget: true,
    });
    act(() => patchWorkbenchState({ mergeRebaseDialog: null }));

    // Drag-and-drop Rebase opens Rebase dialog with explicit target
    fireEvent.drop(developRow, {
      dataTransfer: { getData: () => 'feature/mooneye' },
    });
    fireEvent.click(screen.getByRole('button', { name: /Rebase feature\/mooneye onto develop/i }));
    expect(getWorkbenchState().mergeRebaseDialog).toEqual({
      mode: 'rebase',
      source: 'feature/mooneye',
      target: 'develop',
      useExplicitTarget: true,
    });
    act(() => patchWorkbenchState({ mergeRebaseDialog: null }));

    // Escape dismisses drop prompt
    fireEvent.drop(developRow, {
      dataTransfer: { getData: () => 'feature/mooneye' },
    });
    expect(screen.getByRole('dialog', { name: 'Branch Action' })).toBeTruthy();
    fireEvent.keyDown(window, { key: 'Escape' });
    expect(screen.queryByRole('dialog', { name: 'Branch Action' })).toBeNull();
  });

  it('refuses stale dropPrompt and GitFlowDialog submits across repo switches and clears gitFlowDialog on switch (F-01)', () => {
    const sent: WebviewToHostMessage[] = [];
    window.acquireVsCodeApi = () => ({
      postMessage: (m) => sent.push(m),
      getState: () => undefined,
      setState: () => {},
    });

    patchWorkbenchState({
      repoPath: '/repos/a',
      worktreePath: '/repos/a',
      repoName: 'a',
      snapshot: {
        Branches: [
          { Name: 'main', FullRef: 'refs/heads/main', IsCurrent: true, IsRemote: false, Ahead: 0, Behind: 0, HeadSHA: '1' },
          { Name: 'dev', FullRef: 'refs/heads/dev', IsCurrent: false, IsRemote: false, Ahead: 0, Behind: 0, HeadSHA: '2' },
        ],
        Stashes: [],
        Changes: [],
        Operation: { Kind: '', InProgress: false, HasConflicts: false },
        Flow: { Initialized: true, ProductionBranch: 'main', DevelopBranch: 'develop', FeaturePrefix: 'feature/', ReleasePrefix: 'release/', HotfixPrefix: 'hotfix/', TagPrefix: 'v' },
        LFS: { Installed: false, Enabled: false, TotalFiles: 0, PointerCount: 0 },
      },
      gitFlowDialog: { mode: 'finish', kind: 'feature', name: 'x', branch: 'feature/x' },
    });

    render(
      <>
        <RepoNavigator onRefresh={vi.fn()} />
        <GitFlowDialog onRefresh={vi.fn()} />
      </>,
    );

    fireEvent.drop(screen.getByText('main'), { dataTransfer: { getData: () => 'dev' } });
    expect(screen.getByRole('dialog', { name: 'Branch Action' })).toBeTruthy();

    // Switching repo automatically clears gitFlowDialog in store
    act(() => {
      patchWorkbenchState({ repoPath: '/repos/b', worktreePath: '/repos/b', repoName: 'b' });
    });
    expect(getWorkbenchState().gitFlowDialog).toBeNull();

    // Stale dropPrompt button click refuses to emit branch.merge
    fireEvent.click(screen.getByRole('button', { name: /Merge dev into main/i }));
    expect(sent.some((m) => m.type === 'rpc' && m.method === 'branch.merge')).toBe(false);
    expect(sent).toContainEqual(expect.objectContaining({ type: 'notify', level: 'warn' }));
    expect(screen.queryByRole('dialog', { name: 'Branch Action' })).toBeNull();

    // GitFlowDialog kept open explicitly across a repo switch also refuses to submit
    sent.length = 0;
    const staleDialog = { mode: 'finish' as const, kind: 'feature' as const, name: 'x', branch: 'feature/x' };
    act(() => {
      patchWorkbenchState({ repoPath: '/repos/a', worktreePath: '/repos/a', gitFlowDialog: staleDialog });
    });
    act(() => {
      patchWorkbenchState({ repoPath: '/repos/b', worktreePath: '/repos/b', gitFlowDialog: staleDialog });
    });
    fireEvent.click(screen.getByRole('button', { name: 'Finish Feature' }));
    expect(sent.some((m) => m.type === 'rpc' && m.method === 'gitflow.finish')).toBe(false);
    expect(sent).toContainEqual(expect.objectContaining({ type: 'notify', level: 'warn' }));
    expect(getWorkbenchState().gitFlowDialog).toBeNull();
  });

  it('handles branch.checkout needs_stash and held_by_worktree success outcomes (F-02)', async () => {
    const sent: WebviewToHostMessage[] = [];
    const onRefresh = vi.fn();
    let mode: 'needs_stash' | 'held' = 'needs_stash';
    window.acquireVsCodeApi = () => ({
      postMessage(msg: WebviewToHostMessage) {
        sent.push(msg);
        if (msg.type === 'rpc') {
          queueMicrotask(() => {
            const result =
              msg.method === 'branch.checkout'
                ? mode === 'needs_stash'
                  ? { outcome: { Kind: 'needs_stash' } }
                  : { outcome: { Kind: 'held_by_worktree', WorktreePath: '/wt/dev' } }
                : { outcome: { Kind: 'succeeded' } };
            window.dispatchEvent(
              new MessageEvent('message', {
                data: { type: 'rpcResult', id: msg.id, result } satisfies HostToWebviewMessage,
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

    patchWorkbenchState({
      repoPath: '/repos/a',
      worktreePath: '/repos/a',
      snapshot: {
        Branches: [
          { Name: 'main', FullRef: 'refs/heads/main', IsCurrent: true, IsRemote: false, Ahead: 0, Behind: 0, HeadSHA: '1' },
          { Name: 'dev', FullRef: 'refs/heads/dev', IsCurrent: false, IsRemote: false, Ahead: 0, Behind: 0, HeadSHA: '2' },
        ],
        Stashes: [],
        Changes: [],
        Operation: { Kind: '', InProgress: false, HasConflicts: false },
        Flow: { Initialized: false, ProductionBranch: 'main', DevelopBranch: 'develop', FeaturePrefix: 'feature/', ReleasePrefix: 'release/', HotfixPrefix: 'hotfix/', TagPrefix: 'v' },
        LFS: { Installed: false, Enabled: false, TotalFiles: 0, PointerCount: 0 },
      },
    });

    render(<RepoNavigator onRefresh={onRefresh} />);
    fireEvent.doubleClick(screen.getByText('dev'));
    await waitFor(() => {
      expect(screen.getByRole('dialog', { name: 'Uncommitted Changes' })).toBeTruthy();
    });
    // Default reapply checkbox is checked -> button says "Stash & Reapply" and sends reapplyStash: true.
    fireEvent.click(screen.getByRole('button', { name: 'Stash & Reapply' }));
    await waitFor(() => {
      expect(sent).toContainEqual(
        expect.objectContaining({
          type: 'rpc',
          method: 'branch.stashAndSwitch',
          params: expect.objectContaining({ target: 'dev', reapplyStash: true }),
        }),
      );
      expect(onRefresh).toHaveBeenCalledTimes(1);
    });

    sent.length = 0;
    mode = 'held';
    fireEvent.doubleClick(screen.getByText('dev'));
    await waitFor(() => {
      expect(sent).toContainEqual(
        expect.objectContaining({ type: 'notify', level: 'warn', detail: expect.stringContaining('/wt/dev') }),
      );
    });
    expect(sent.some((m) => m.type === 'notify' && m.level === 'info')).toBe(false);
    expect(onRefresh).toHaveBeenCalledTimes(1);
  });

  it('reports HasConflicts RPC payloads as warnings instead of success across merge, pull, continue, and gitflow finish (F-03)', async () => {
    const sent: WebviewToHostMessage[] = [];
    const onRefresh = vi.fn();
    window.acquireVsCodeApi = () => ({
      postMessage(msg: WebviewToHostMessage) {
        sent.push(msg);
        if (msg.type === 'rpc') {
          queueMicrotask(() => {
            window.dispatchEvent(
              new MessageEvent('message', {
                data: {
                  type: 'rpcResult',
                  id: msg.id,
                  result: { result: { HasConflicts: true, ConflictFiles: ['a.ts'] }, error: 'CONFLICT in a.ts' },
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
      repoPath: '/repos/a',
      worktreePath: '/repos/a',
      repoName: 'a',
      snapshot: {
        Branches: [
          { Name: 'main', FullRef: 'refs/heads/main', IsCurrent: true, IsRemote: false, Ahead: 0, Behind: 0, HeadSHA: '1' },
          { Name: 'dev', FullRef: 'refs/heads/dev', IsCurrent: false, IsRemote: false, Ahead: 0, Behind: 0, HeadSHA: '2' },
        ],
        Stashes: [],
        Changes: [],
        Operation: { Kind: 'merge', InProgress: true, HasConflicts: true, ConflictFiles: ['a.ts'] },
        Flow: { Initialized: true, ProductionBranch: 'main', DevelopBranch: 'develop', FeaturePrefix: 'feature/', ReleasePrefix: 'release/', HotfixPrefix: 'hotfix/', TagPrefix: 'v' },
        LFS: { Installed: false, Enabled: false, TotalFiles: 0, PointerCount: 0 },
      },
      gitFlowDialog: { mode: 'finish', kind: 'feature', name: 'x', branch: 'feature/x' },
    });

    render(
      <>
        <TopToolbar onRefresh={onRefresh} />
        <ConflictBanner onRefresh={onRefresh} />
        <RepoNavigator onRefresh={onRefresh} />
        <GitFlowDialog onRefresh={onRefresh} />
        <MergeRebaseDialog onRefresh={onRefresh} />
      </>,
    );

    fireEvent.click(screen.getByRole('button', { name: 'Finish Feature' }));
    // Continue MUST be disabled while HasConflicts is true!
    const continueBtn = screen.getByRole('button', { name: 'Continue' }) as HTMLButtonElement;
    expect(continueBtn.disabled).toBe(true);
    fireEvent.click(continueBtn);
    fireEvent.click(screen.getByRole('button', { name: 'Pull' }));
    fireEvent.click(screen.getByRole('menuitem', { name: 'Pull (Merge)' }));
    fireEvent.contextMenu(screen.getByText('dev'));
    fireEvent.click(screen.getByRole('menuitem', { name: /Merge into main/i }));
    const mergeDialog = screen.getByRole('dialog', { name: 'Merge' });
    fireEvent.click(within(mergeDialog).getByRole('button', { name: 'Merge' }));

    await waitFor(() => {
      const warns = sent.filter((m) => m.type === 'notify' && m.level === 'warn');
      expect(warns).toHaveLength(3);
      expect(onRefresh).toHaveBeenCalledTimes(3);
    });
    expect(sent.some((m) => m.type === 'notify' && m.level === 'info')).toBe(false);
    // Merge banner omits Skip and routes Abort through a confirmation dialog.
    expect(screen.queryByRole('button', { name: /Skip/i })).toBeNull();
    fireEvent.click(screen.getByRole('button', { name: /Abort merge/i }));
    const abortDialog = screen.getByRole('dialog', { name: /Abort merge/i });
    expect(within(abortDialog).getByRole('button', { name: 'Cancel' })).toBeTruthy();
    fireEvent.click(within(abortDialog).getByRole('button', { name: 'Cancel' }));
    expect(screen.queryByRole('dialog')).toBeNull();
  });

  it('warns on branch.delete partial remoteError, retries aborted/failed loadTags with hostId key, and displays rebase Step progress (F-25/F-31/F-32)', async () => {
    const sent: WebviewToHostMessage[] = [];
    const onRefresh = vi.fn();
    let tagMode: 'hang' | 'fail' | 'ok' = 'hang';
    let tagCalls = 0;

    window.acquireVsCodeApi = () => ({
      postMessage(msg: WebviewToHostMessage) {
        sent.push(msg);
        if (msg.type === 'confirmAction') {
          queueMicrotask(() => {
            window.dispatchEvent(
              new MessageEvent('message', {
                data: { type: 'confirmResult', id: msg.id, confirmed: true } satisfies HostToWebviewMessage,
              }),
            );
          });
          return;
        }
        if (msg.type !== 'rpc') return;
        if (msg.method === 'branch.delete') {
          queueMicrotask(() => {
            window.dispatchEvent(
              new MessageEvent('message', {
                data: {
                  type: 'rpcResult',
                  id: msg.id,
                  result: { deletedLocal: true, remoteRef: 'origin/dev', remoteError: 'permission denied' },
                } satisfies HostToWebviewMessage,
              }),
            );
          });
        } else if (msg.method === 'repo.loadTags') {
          tagCalls += 1;
          if (tagMode === 'hang') return;
          queueMicrotask(() => {
            window.dispatchEvent(
              new MessageEvent('message', {
                data:
                  tagMode === 'fail'
                    ? ({ type: 'rpcResult', id: msg.id, error: { code: -1, message: 'network' } } satisfies HostToWebviewMessage)
                    : ({ type: 'rpcResult', id: msg.id, result: [{ Name: 'v1.0.0', HeadSHA: '1' }] } satisfies HostToWebviewMessage),
              }),
            );
          });
        }
      },
      getState: () => undefined,
      setState: () => {},
    });

    const baseSnap = {
      Branches: [
        { Name: 'main', FullRef: 'refs/heads/main', IsCurrent: true, IsRemote: false, Ahead: 0, Behind: 0, HeadSHA: '1' },
        { Name: 'dev', FullRef: 'refs/heads/dev', Upstream: 'origin/dev', IsCurrent: false, IsRemote: false, Ahead: 0, Behind: 0, HeadSHA: '2' },
      ],
      Stashes: [],
      Changes: [],
      Operation: { Kind: 'rebase' as const, InProgress: true, HasConflicts: true, ConflictFiles: ['a.ts'] },
      Progress: { Step: 2, Total: 5 },
      Flow: { Initialized: false, ProductionBranch: 'main', DevelopBranch: 'develop', FeaturePrefix: 'feature/', ReleasePrefix: 'release/', HotfixPrefix: 'hotfix/', TagPrefix: 'v' },
      LFS: { Installed: false, Enabled: false, TotalFiles: 0, PointerCount: 0 },
    };

    patchWorkbenchState({
      hostId: 'local',
      repoPath: '/repos/shared',
      worktreePath: '/repos/shared',
      snapshot: baseSnap,
      snapshotRevision: 1,
    });

    render(
      <>
        <ConflictBanner onRefresh={onRefresh} />
        <RepoNavigator onRefresh={onRefresh} />
      </>,
    );

    // F-32: ConflictBanner reads Progress.Step and exposes Skip… during rebase
    expect(screen.getByText('(2/5)')).toBeTruthy();
    expect(screen.getByRole('button', { name: 'Skip…' })).toBeTruthy();

    // F-25: Delete Local & Remote with remoteError warns instead of reporting full success
    fireEvent.contextMenu(screen.getByText('dev'));
    fireEvent.click(screen.getByRole('menuitem', { name: /Delete Local & Remote/i }));
    await waitFor(() => {
      expect(sent).toContainEqual({
        type: 'notify',
        level: 'warn',
        message: 'Deleted local branch dev, but failed to delete remote',
        detail: 'permission denied',
      });
    });
    expect(sent.some((m) => m.type === 'notify' && m.level === 'info')).toBe(false);

    // F-31: expand Tags while hanging -> collapse (abort) -> re-expand retries
    const tagsBtn = () => screen.getByRole('button', { name: /Tags \(/i });
    fireEvent.click(tagsBtn());
    expect(tagCalls).toBe(1);
    fireEvent.click(tagsBtn()); // collapse aborts in-flight call

    tagMode = 'fail';
    fireEvent.click(tagsBtn()); // re-expand retries
    expect(tagCalls).toBe(2);
    await waitFor(() => expect(sent.some((m) => m.type === 'cancelRpc')).toBe(true));
    fireEvent.click(tagsBtn()); // collapse

    tagMode = 'ok';
    fireEvent.click(tagsBtn()); // re-expand after failure retries
    await waitFor(() => expect(screen.getByText('v1.0.0')).toBeTruthy());
    expect(tagCalls).toBe(3);

    // Switching hostId with identical repoPath & snapshotRevision reloads tags
    act(() => {
      patchWorkbenchState({ hostId: 'remote-1', tags: [] });
    });
    await waitFor(() => expect(tagCalls).toBe(4));
  });

  it('pins checkout/stashAndSwitch hostId and aborts follow-up prompts, RPCs, and refreshes on same-path host switch (R-01)', async () => {
    const sent: WebviewToHostMessage[] = [];
    const onRefresh = vi.fn();
    const pendingRpcs: Array<{ id: string; method: string }> = [];
    const pendingConfirms: string[] = [];

    const respondRpc = (id: string, result: unknown) => {
      act(() => {
        window.dispatchEvent(
          new MessageEvent('message', {
            data: { type: 'rpcResult', id, result } satisfies HostToWebviewMessage,
          }),
        );
      });
    };

    window.acquireVsCodeApi = () => ({
      postMessage(msg: WebviewToHostMessage) {
        sent.push(msg);
        if (msg.type === 'rpc') pendingRpcs.push({ id: msg.id, method: msg.method });
        if (msg.type === 'confirmAction') pendingConfirms.push(msg.id);
      },
      getState: () => undefined,
      setState: () => {},
    });

    const snap = {
      Branches: [
        { Name: 'main', FullRef: 'refs/heads/main', IsCurrent: true, IsRemote: false, Ahead: 0, Behind: 0, HeadSHA: '1' },
        { Name: 'dev', FullRef: 'refs/heads/dev', IsCurrent: false, IsRemote: false, Ahead: 0, Behind: 0, HeadSHA: '2' },
      ],
      Stashes: [],
      Changes: [],
      Operation: { Kind: '' as const, InProgress: false, HasConflicts: false },
      Flow: { Initialized: false, ProductionBranch: 'main', DevelopBranch: 'develop', FeaturePrefix: 'feature/', ReleasePrefix: 'release/', HotfixPrefix: 'hotfix/', TagPrefix: 'v' },
      LFS: { Installed: false, Enabled: false, TotalFiles: 0, PointerCount: 0 },
    };

    patchWorkbenchState({ hostId: 'local', repoPath: '/repos/shared', worktreePath: '/repos/shared', snapshot: snap });
    render(<RepoNavigator onRefresh={onRefresh} />);

    // 1. Switch host while branch.checkout is in flight -> no confirmAction or stashAndSwitch
    fireEvent.doubleClick(screen.getByText('dev'));
    expect(pendingRpcs).toHaveLength(1);
    expect(sent[0]).toMatchObject({
      type: 'rpc',
      method: 'branch.checkout',
      params: { hostId: 'local', repoPath: '/repos/shared', target: 'dev' },
    });
    act(() => {
      patchWorkbenchState({ hostId: 'ssh-b', repoPath: '/repos/shared', worktreePath: '/repos/shared' });
    });
    respondRpc(pendingRpcs[0].id, { outcome: { Kind: 'needs_stash' } });
    await Promise.resolve();
    expect(pendingConfirms).toHaveLength(0);
    expect(sent.some((m) => m.type === 'rpc' && m.method === 'branch.stashAndSwitch')).toBe(false);
    expect(onRefresh).not.toHaveBeenCalled();

    // 2. Switch host while Stash & Switch modal is open -> closes modal and no stashAndSwitch emitted
    act(() => {
      patchWorkbenchState({ hostId: 'local', repoPath: '/repos/shared', worktreePath: '/repos/shared' });
    });
    fireEvent.doubleClick(screen.getByText('dev'));
    respondRpc(pendingRpcs[1].id, { outcome: { Kind: 'needs_stash' } });
    await waitFor(() =>
      expect(screen.getByRole('dialog', { name: 'Uncommitted Changes' })).toBeTruthy(),
    );
    act(() => {
      patchWorkbenchState({ hostId: 'ssh-b', repoPath: '/repos/shared', worktreePath: '/repos/shared' });
    });
    await waitFor(() =>
      expect(screen.queryByRole('dialog', { name: 'Uncommitted Changes' })).toBeNull(),
    );
    expect(sent.some((m) => m.type === 'rpc' && m.method === 'branch.stashAndSwitch')).toBe(false);
    expect(onRefresh).not.toHaveBeenCalled();

    // 3. Explicit hostId sent on stashAndSwitch; switching while it runs suppresses notify & onRefresh
    act(() => {
      patchWorkbenchState({ hostId: 'local', repoPath: '/repos/shared', worktreePath: '/repos/shared' });
    });
    fireEvent.doubleClick(screen.getByText('dev'));
    respondRpc(pendingRpcs[2].id, { outcome: { Kind: 'needs_stash' } });
    await waitFor(() =>
      expect(screen.getByRole('dialog', { name: 'Uncommitted Changes' })).toBeTruthy(),
    );
    fireEvent.click(screen.getByRole('button', { name: 'Stash & Reapply' }));
    await waitFor(() => expect(pendingRpcs).toHaveLength(4));
    expect(sent.find((m) => m.type === 'rpc' && m.method === 'branch.stashAndSwitch')).toMatchObject({
      params: { hostId: 'local', repoPath: '/repos/shared', target: 'dev', reapplyStash: true },
    });
    act(() => {
      patchWorkbenchState({ hostId: 'ssh-b', repoPath: '/repos/shared', worktreePath: '/repos/shared' });
    });
    respondRpc(pendingRpcs[3].id, { outcome: { Kind: 'succeeded', Reapplied: true } });
    await Promise.resolve();
    expect(sent.some((m) => m.type === 'notify')).toBe(false);
    expect(onRefresh).not.toHaveBeenCalled();
  });

  it('supports Apply & Delete (stash.pop) and conflict reveal plus unchecked Stash & Switch in RepoNavigator', async () => {
    const sent: WebviewToHostMessage[] = [];
    const onRefresh = vi.fn();
    let stashPopConflict = false;
    window.acquireVsCodeApi = () => ({
      postMessage(msg: WebviewToHostMessage) {
        sent.push(msg);
        if (msg.type === 'rpc') {
          queueMicrotask(() => {
            let result: unknown = { ok: true };
            if (msg.method === 'stash.pop' && stashPopConflict) {
              result = { ok: false, HasConflicts: true, ConflictFiles: ['a.ts'], error: 'conflict' };
            } else if (msg.method === 'branch.checkout') {
              result = { outcome: { Kind: 'needs_stash' } };
            } else if (msg.method === 'branch.stashAndSwitch') {
              result = { outcome: { Kind: 'succeeded', SaveStash: true, Reapplied: false } };
            }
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

    patchWorkbenchState({
      hostId: 'local',
      repoPath: '/repos/a',
      worktreePath: '/repos/a',
      mode: 'graph',
      stashSwitchReapply: true,
      snapshot: {
        Branches: [
          { Name: 'main', FullRef: 'refs/heads/main', IsCurrent: true, IsRemote: false, Ahead: 0, Behind: 0, HeadSHA: '1' },
          { Name: 'dev', FullRef: 'refs/heads/dev', IsCurrent: false, IsRemote: false, Ahead: 0, Behind: 0, HeadSHA: '2' },
        ],
        Stashes: [
          { Ref: 'stash@{0}', Index: 0, Branch: 'main', Message: 'wip feature', Hash: 'abc', Date: '2026-01-01T00:00:00Z' },
        ],
        Changes: [],
        Operation: { Kind: '', InProgress: false, HasConflicts: false },
        Flow: { Initialized: false, ProductionBranch: 'main', DevelopBranch: 'develop', FeaturePrefix: 'feature/', ReleasePrefix: 'release/', HotfixPrefix: 'hotfix/', TagPrefix: 'v' },
        LFS: { Installed: false, Enabled: false, TotalFiles: 0, PointerCount: 0 },
      },
    });

    render(<RepoNavigator onRefresh={onRefresh} />);

    // 1. Clean stash Apply & Delete dispatches stash.pop
    fireEvent.click(screen.getByRole('button', { name: 'Apply & Delete stash@{0}' }));
    await waitFor(() => {
      expect(sent).toContainEqual(
        expect.objectContaining({
          type: 'rpc',
          method: 'stash.pop',
          params: { repoPath: '/repos/a', ref: 'stash@{0}' },
        }),
      );
      expect(sent).toContainEqual(
        expect.objectContaining({ type: 'notify', level: 'info', message: 'Applied and deleted stash@{0}' }),
      );
    });

    // 2. Conflicting stash.pop switches to Changes mode and selects conflicted file
    stashPopConflict = true;
    fireEvent.click(screen.getByRole('button', { name: 'Apply & Delete stash@{0}' }));
    await waitFor(() => {
      expect(getWorkbenchState().mode).toBe('changes');
      expect(getWorkbenchState().selectedTarget).toEqual({ filePath: 'a.ts', staged: false });
    });

    // 3. Unchecking reapply in modal sends reapplyStash: false and remembers it in store
    fireEvent.doubleClick(screen.getByText('dev'));
    await waitFor(() =>
      expect(screen.getByRole('dialog', { name: 'Uncommitted Changes' })).toBeTruthy(),
    );
    fireEvent.click(screen.getByLabelText('Reapply changes after switching'));
    fireEvent.click(screen.getByRole('button', { name: 'Stash & Switch' }));
    await waitFor(() => {
      expect(sent).toContainEqual(
        expect.objectContaining({
          type: 'rpc',
          method: 'branch.stashAndSwitch',
          params: expect.objectContaining({ target: 'dev', reapplyStash: false }),
        }),
      );
      expect(getWorkbenchState().stashSwitchReapply).toBe(false);
    });
  });

  it('does not close a newly opened GitFlowDialog on repo B when repo A RPC settles late (R-03)', async () => {
    const pending: Array<{ id: string; method: string }> = [];
    const onRefresh = vi.fn();
    window.acquireVsCodeApi = () => ({
      postMessage(msg: WebviewToHostMessage) {
        if (msg.type === 'rpc') pending.push({ id: msg.id, method: msg.method });
      },
      getState: () => undefined,
      setState: () => {},
    });

    const flow = {
      Initialized: true,
      ProductionBranch: 'main',
      DevelopBranch: 'develop',
      FeaturePrefix: 'feature/',
      ReleasePrefix: 'release/',
      HotfixPrefix: 'hotfix/',
      TagPrefix: 'v',
    };
    const emptySnap = {
      Branches: [{ Name: 'main', FullRef: 'refs/heads/main', IsCurrent: true, IsRemote: false, Ahead: 0, Behind: 0, HeadSHA: '1' }],
      Stashes: [],
      Changes: [],
      Operation: { Kind: '' as const, InProgress: false, HasConflicts: false },
      Flow: flow,
      LFS: { Installed: false, Enabled: false, TotalFiles: 0, PointerCount: 0 },
    };

    patchWorkbenchState({
      repoPath: '/repos/a',
      worktreePath: '/repos/a',
      repoName: 'a',
      snapshot: emptySnap,
      gitFlowDialog: { mode: 'start', kind: 'feature' },
    });
    render(<GitFlowDialog onRefresh={onRefresh} />);

    fireEvent.change(screen.getByLabelText('Feature name'), { target: { value: 'alpha' } });
    fireEvent.click(screen.getByRole('button', { name: 'Start Feature' }));
    expect(pending).toHaveLength(1);

    // Switch to repo B (clears dialog A) and open a fresh GitFlowDialog with an unsaved draft
    const dialogB = { mode: 'start' as const, kind: 'feature' as const };
    act(() => {
      patchWorkbenchState({ repoPath: '/repos/b', worktreePath: '/repos/b', repoName: 'b' });
    });
    expect(getWorkbenchState().gitFlowDialog).toBeNull();
    act(() => {
      patchWorkbenchState({ gitFlowDialog: dialogB });
    });
    const inputB = screen.getByLabelText('Feature name') as HTMLInputElement;
    fireEvent.change(inputB, { target: { value: 'beta-draft' } });

    // Late resolution of repo A's RPC must leave repo B's dialog and draft intact and skip onRefresh
    await act(async () => {
      window.dispatchEvent(
        new MessageEvent('message', {
          data: { type: 'rpcResult', id: pending[0].id, result: { ok: true } } satisfies HostToWebviewMessage,
        }),
      );
      await Promise.resolve();
    });
    expect(getWorkbenchState().gitFlowDialog).toBe(dialogB);
    expect((screen.getByLabelText('Feature name') as HTMLInputElement).value).toBe('beta-draft');
    expect(onRefresh).not.toHaveBeenCalled();

    // Late rejection of finish from repo A also must not close repo B's dialog
    act(() => {
      patchWorkbenchState({ repoPath: '/repos/a', worktreePath: '/repos/a', repoName: 'a' });
    });
    act(() => {
      patchWorkbenchState({ gitFlowDialog: { mode: 'finish', kind: 'feature', name: 'old', branch: 'feature/old' } });
    });
    fireEvent.click(screen.getByRole('button', { name: 'Finish Feature' }));
    const finishRpc = pending.find((p) => p.method === 'gitflow.finish');
    expect(finishRpc).toBeTruthy();
    const dialogB2 = { mode: 'init' as const };
    act(() => {
      patchWorkbenchState({ repoPath: '/repos/b', worktreePath: '/repos/b', repoName: 'b' });
    });
    act(() => {
      patchWorkbenchState({ gitFlowDialog: dialogB2 });
    });
    await act(async () => {
      window.dispatchEvent(
        new MessageEvent('message', {
          data: { type: 'rpcResult', id: finishRpc!.id, error: { code: -1, message: 'boom' } } satisfies HostToWebviewMessage,
        }),
      );
      await Promise.resolve();
    });
    expect(getWorkbenchState().gitFlowDialog).toBe(dialogB2);
    expect(onRefresh).not.toHaveBeenCalled();
  });

  it('caps RepoNavigator rail drag at 230px in a 550px shell so Main Stage keeps 320px (R-05)', () => {
    patchWorkbenchState({ repoPath: '/repos/a', worktreePath: '/repos/a', repoName: 'a' });
    const { container } = render(
      <div className="g-body">
        <RepoNavigator onRefresh={vi.fn()} />
      </div>,
    );
    const body = container.querySelector('.g-body') as HTMLElement;
    body.getBoundingClientRect = () =>
      ({ width: 550, height: 600, top: 0, left: 0, right: 550, bottom: 600, x: 0, y: 0, toJSON: () => ({}) }) as DOMRect;
    const sep = screen.getByRole('separator', { name: 'Resize Repo Navigator' });
    const down = new MouseEvent('pointerdown', { bubbles: true, button: 0, clientX: 224 });
    Object.defineProperty(down, 'pointerId', { value: 1 });
    fireEvent(sep, down);
    const move = new MouseEvent('pointermove', { bubbles: true, button: 0, clientX: 480 });
    Object.defineProperty(move, 'pointerId', { value: 1 });
    fireEvent(sep, move);
    const up = new MouseEvent('pointerup', { bubbles: true, button: 0, clientX: 480 });
    Object.defineProperty(up, 'pointerId', { value: 1 });
    fireEvent(sep, up);
    expect(sep.getAttribute('aria-valuemin')).toBe('180');
    expect(sep.getAttribute('aria-valuemax')).toBe('230');
    expect(getWorkbenchState().paneSizes.railWidth).toBe(230);
  });

  it('shows ConflictBanner for non-InProgress conflicts (autostash/stash-pop) and dispatches branch.skipOp during rebase', async () => {
    const sent: WebviewToHostMessage[] = [];
    const onRefresh = vi.fn();
    window.acquireVsCodeApi = () => ({
      postMessage(msg: WebviewToHostMessage) {
        sent.push(msg);
        if (msg.type === 'rpc' && msg.method === 'branch.skipOp') {
          queueMicrotask(() => {
            window.dispatchEvent(
              new MessageEvent('message', {
                data: {
                  type: 'rpcResult',
                  id: msg.id,
                  result: { result: { HasConflicts: false } },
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
      repoPath: '/repos/a',
      worktreePath: '/repos/a',
      mode: 'graph',
      snapshot: {
        Branches: [],
        Stashes: [],
        Changes: [{ Path: 'a.ts', Status: 'U', Staged: false }],
        Operation: { Kind: '', InProgress: false, HasConflicts: true, ConflictFiles: ['a.ts'] },
        Flow: { Initialized: false, ProductionBranch: 'main', DevelopBranch: 'develop', FeaturePrefix: 'feature/', ReleasePrefix: 'release/', HotfixPrefix: 'hotfix/', TagPrefix: 'v' },
        LFS: { Installed: false, Enabled: false, TotalFiles: 0, PointerCount: 0 },
      },
    });

    const { rerender } = render(<ConflictBanner onRefresh={onRefresh} />);
    expect(screen.getByText('Unresolved conflicts')).toBeTruthy();
    expect(screen.getByRole('button', { name: 'View Conflicts' })).toBeTruthy();
    expect(screen.queryByRole('button', { name: /Continue/i })).toBeNull();
    expect(screen.queryByRole('button', { name: /Skip/i })).toBeNull();
    expect(screen.queryByRole('button', { name: /Abort/i })).toBeNull();

    fireEvent.click(screen.getByRole('button', { name: 'View Conflicts' }));
    expect(getWorkbenchState().mode).toBe('changes');

    act(() => {
      patchWorkbenchState({
        snapshot: {
          ...getWorkbenchState().snapshot!,
          Operation: {
            Kind: 'rebase',
            InProgress: true,
            HasConflicts: true,
            ConflictFiles: ['a.ts'],
            CurrentSHA: 'abc1234',
            CurrentSubject: 'feat: retry',
          },
        },
      });
    });
    rerender(<ConflictBanner onRefresh={onRefresh} />);
    fireEvent.click(screen.getByRole('button', { name: 'Skip…' }));
    const skipDialog = screen.getByRole('dialog', { name: /Skip Commit/i });
    expect(within(skipDialog).getByText(/abc1234/)).toBeTruthy();
    fireEvent.click(within(skipDialog).getByRole('button', { name: 'Skip Commit' }));
    await waitFor(() => {
      expect(sent).toContainEqual(
        expect.objectContaining({
          type: 'rpc',
          method: 'branch.skipOp',
          params: { repoPath: '/repos/a' },
        }),
      );
      expect(onRefresh).toHaveBeenCalledTimes(1);
    });
  });
});
