import { act, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { describe, expect, it, vi } from 'vitest';
import { ErrorBoundary } from '../components/ErrorBoundary';
import { GitFlowDialog } from '../components/GitFlowDialog';
import { HealthDialog } from '../components/HealthDialog';
import { RepoNavigator } from '../components/RepoNavigator';
import { TopToolbar } from '../components/TopToolbar';
import { LfsPointerCard } from '../lenses/LfsPointerCard';
import { getWorkbenchState, patchWorkbenchState } from '../store/useWorkbenchStore';
import type { HostToWebviewMessage, WebviewToHostMessage } from '../types';

function Boom({ shouldThrow }: { shouldThrow: boolean }) {
  if (shouldThrow) {
    throw new Error('unexpected object child');
  }
  return <div>Recovered view</div>;
}

describe('ErrorBoundary', () => {
  it('renders fallback with message, recovers on Retry, and calls onClose when provided', () => {
    const errSpy = vi.spyOn(console, 'error').mockImplementation(() => {});
    const onClose = vi.fn();

    let shouldThrow = true;
    const { rerender } = render(
      <ErrorBoundary title="Settings failed to render" onClose={onClose}>
        <Boom shouldThrow={shouldThrow} />
      </ErrorBoundary>,
    );

    expect(screen.getByRole('alert')).toBeTruthy();
    expect(screen.getByText('Settings failed to render')).toBeTruthy();
    expect(screen.getByText('unexpected object child')).toBeTruthy();

    fireEvent.click(screen.getByRole('button', { name: 'Close' }));
    expect(onClose).toHaveBeenCalledTimes(1);

    shouldThrow = false;
    rerender(
      <ErrorBoundary title="Settings failed to render" onClose={onClose}>
        <Boom shouldThrow={shouldThrow} />
      </ErrorBoundary>,
    );
    fireEvent.click(screen.getByRole('button', { name: 'Retry' }));
    expect(screen.getByText('Recovered view')).toBeTruthy();
    expect(errSpy).toHaveBeenCalled();
  });

  it('calls onReset before clearing error state so corrupted store state recovers on Retry', () => {
    vi.spyOn(console, 'error').mockImplementation(() => {});
    patchWorkbenchState({ repoName: 'corrupted' });
    function StoreReader() {
      if (getWorkbenchState().repoName === 'corrupted') {
        throw new Error('corrupted snapshot');
      }
      return <div>Clean store</div>;
    }

    render(
      <ErrorBoundary onReset={() => patchWorkbenchState({ repoName: 'clean' })}>
        <StoreReader />
      </ErrorBoundary>,
    );
    expect(screen.getByRole('alert')).toBeTruthy();

    fireEvent.click(screen.getByRole('button', { name: 'Retry' }));
    expect(screen.getByText('Clean store')).toBeTruthy();
  });

  it('dismisses stacked overlays strictly LIFO on Escape and traps/restores focus inside modals (F-14)', async () => {
    window.acquireVsCodeApi = () => ({
      postMessage(msg: WebviewToHostMessage) {
        if (msg.type === 'rpc' && msg.method === 'health.inspect') {
          queueMicrotask(() => {
            window.dispatchEvent(
              new MessageEvent('message', {
                data: {
                  type: 'rpcResult',
                  id: msg.id,
                  result: { RepoPath: '/repos/a', GitObjectsBytes: 0, LFSBytes: 0, Status: 'ok' },
                } satisfies HostToWebviewMessage,
              }),
            );
          });
        }
      },
      getState: () => undefined,
      setState: () => {},
    });

    patchWorkbenchState({ repoPath: '/repos/a', worktreePath: '/repos/a', repoName: 'a' });
    render(
      <>
        <button type="button">Outside Trigger</button>
        <TopToolbar onRefresh={vi.fn()} />
        <HealthDialog />
      </>,
    );

    const trigger = screen.getByRole('button', { name: 'Outside Trigger' });
    trigger.focus();
    expect(document.activeElement).toBe(trigger);

    // Open modal first -> focus moves inside modal
    act(() => {
      patchWorkbenchState({ healthOpen: true });
    });
    const dialog = screen.getByRole('dialog');
    await waitFor(() => expect(dialog.contains(document.activeElement)).toBe(true));

    // Shift+Tab on first focusable wraps to last focusable inside modal (cannot escape to Outside Trigger)
    const buttons = Array.from(dialog.querySelectorAll<HTMLButtonElement>('button:not(:disabled)'));
    buttons[0].focus();
    fireEvent.keyDown(buttons[0], { key: 'Tab', shiftKey: true });
    expect(document.activeElement).toBe(buttons[buttons.length - 1]);
    fireEvent.keyDown(buttons[buttons.length - 1], { key: 'Tab' });
    expect(document.activeElement).toBe(buttons[0]);

    // Open toolbar menu while modal is open -> first Escape closes ONLY the menu, second closes the modal
    fireEvent.click(screen.getByRole('button', { name: 'More repository actions' }));
    expect(screen.getByRole('menu')).toBeTruthy();
    fireEvent.keyDown(window, { key: 'Escape' });
    expect(screen.queryByRole('menu')).toBeNull();
    expect(getWorkbenchState().healthOpen).toBe(true);

    fireEvent.keyDown(window, { key: 'Escape' });
    expect(getWorkbenchState().healthOpen).toBe(false);
    expect(document.activeElement).toBe(trigger);
  });

  it('restores focus to More and Flow popover triggers when closing modals opened from menus on Escape (R-06)', async () => {
    window.acquireVsCodeApi = () => ({
      postMessage(msg: WebviewToHostMessage) {
        if (msg.type === 'rpc' && msg.method === 'health.inspect') {
          queueMicrotask(() => {
            window.dispatchEvent(
              new MessageEvent('message', {
                data: {
                  type: 'rpcResult',
                  id: msg.id,
                  result: { RepoPath: '/repos/a', GitObjectsBytes: 0, LFSBytes: 0, Status: 'ok' },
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
        Branches: [{ Name: 'main', FullRef: 'refs/heads/main', IsCurrent: true, IsRemote: false, Ahead: 0, Behind: 0, HeadSHA: '1' }],
        Stashes: [],
        Changes: [],
        Operation: { Kind: '', InProgress: false, HasConflicts: false },
        Flow: { Initialized: true, ProductionBranch: 'main', DevelopBranch: 'develop', FeaturePrefix: 'feature/', ReleasePrefix: 'release/', HotfixPrefix: 'hotfix/', TagPrefix: 'v' },
        LFS: { Installed: false, Enabled: false, TotalFiles: 0, PointerCount: 0 },
      },
    });

    render(
      <>
        <TopToolbar onRefresh={vi.fn()} />
        <RepoNavigator onRefresh={vi.fn()} />
        <HealthDialog />
        <GitFlowDialog onRefresh={vi.fn()} />
      </>,
    );

    // 1. More menu -> Repository Health Check... -> Escape returns focus to More button
    const moreBtn = screen.getByRole('button', { name: 'More repository actions' });
    fireEvent.click(moreBtn);
    const healthItem = screen.getByRole('menuitem', { name: /Repository Health Check/i });
    healthItem.focus();
    fireEvent.click(healthItem);
    await waitFor(() => expect(getWorkbenchState().healthOpen).toBe(true));
    fireEvent.keyDown(window, { key: 'Escape' });
    expect(getWorkbenchState().healthOpen).toBe(false);
    expect(document.activeElement).toBe(moreBtn);

    // 2. Flow menu -> Start Feature... (has autoFocus input) -> Escape returns focus to Flow button
    const flowBtn = screen.getByRole('button', { name: 'Flow' });
    fireEvent.click(flowBtn);
    const startItem = screen.getByRole('menuitem', { name: 'Start Feature...' });
    startItem.focus();
    fireEvent.click(startItem);
    expect(getWorkbenchState().gitFlowDialog).toEqual({ mode: 'start', kind: 'feature' });
    expect(document.activeElement).toBe(screen.getByLabelText('Feature name'));
    fireEvent.keyDown(window, { key: 'Escape' });
    expect(getWorkbenchState().gitFlowDialog).toBeNull();
    expect(document.activeElement).toBe(flowBtn);
  });
});

describe('HealthDialog, LfsPointerCard, and TopToolbar guards', () => {
  it('guards missing HealthReport status, clears stale report on repo switch, and closes on Escape', async () => {
    const pending: Array<{ id: string; repoPath: string }> = [];
    window.acquireVsCodeApi = () => ({
      postMessage(msg: WebviewToHostMessage) {
        if (msg.type === 'rpc' && msg.method === 'health.inspect') {
          pending.push({ id: msg.id, repoPath: String(msg.params?.repoPath ?? '') });
        }
      },
      getState: () => undefined,
      setState: () => {},
    });

    patchWorkbenchState({ repoPath: '/repos/a', worktreePath: '/repos/a', healthOpen: true });
    render(<HealthDialog />);
    await waitFor(() => expect(pending).toHaveLength(1));

    act(() => {
      window.dispatchEvent(
        new MessageEvent('message', {
          data: {
            type: 'rpcResult',
            id: pending[0].id,
            result: { RepoPath: '/repos/a', GitObjectsBytes: 1024, LFSBytes: 0, Issues: ['repo-a-issue'] },
          } satisfies HostToWebviewMessage,
        }),
      );
    });
    await waitFor(() => {
      expect(screen.getByText('UNKNOWN')).toBeTruthy();
      expect(screen.getByText('repo-a-issue')).toBeTruthy();
    });

    act(() => {
      patchWorkbenchState({ repoPath: '/repos/b', worktreePath: '/repos/b' });
    });
    expect(screen.queryByText('repo-a-issue')).toBeNull();

    fireEvent.keyDown(window, { key: 'Escape' });
    expect(getWorkbenchState().healthOpen).toBe(false);
  });

  it('syncs LfsPointerCard lock state when pointer or filePath changes', () => {
    const { rerender } = render(
      <LfsPointerCard
        repoPath="/repos/a"
        filePath="a.bin"
        pointer={{ OID: '1', SizeBytes: 10, Locked: true, LockOwner: 'alice' }}
      />,
    );
    expect(screen.getByText('Locked by alice')).toBeTruthy();

    rerender(
      <LfsPointerCard
        repoPath="/repos/a"
        filePath="b.bin"
        pointer={{ OID: '2', SizeBytes: 20, Locked: false }}
      />,
    );
    expect(screen.getByText('Unlocked')).toBeTruthy();
  });

  it('shows platform shortcut badge and dismisses TopToolbar popovers on outside pointerdown / Escape', () => {
    const origPlatform = Object.getOwnPropertyDescriptor(window.navigator, 'platform');
    const origUA = Object.getOwnPropertyDescriptor(window.navigator, 'userAgent');
    try {
      Object.defineProperty(window.navigator, 'platform', { configurable: true, value: 'MacIntel' });
      Object.defineProperty(window.navigator, 'userAgent', { configurable: true, value: 'Macintosh' });
      patchWorkbenchState({ repoPath: '/repos/a', worktreePath: '/repos/a', repoName: 'a' });

      const first = render(<TopToolbar onRefresh={vi.fn()} />);
      expect(screen.getByText('⌘K G')).toBeTruthy();

      fireEvent.click(screen.getByRole('button', { name: 'Pull' }));
      expect(screen.getByRole('menu')).toBeTruthy();
      fireEvent.pointerDown(document.body);
      expect(screen.queryByRole('menu')).toBeNull();

      fireEvent.click(screen.getByRole('button', { name: 'More repository actions' }));
      expect(screen.getByRole('menu')).toBeTruthy();
      fireEvent.keyDown(window, { key: 'Escape' });
      expect(screen.queryByRole('menu')).toBeNull();
      first.unmount();

      Object.defineProperty(window.navigator, 'platform', { configurable: true, value: 'Linux x86_64' });
      Object.defineProperty(window.navigator, 'userAgent', { configurable: true, value: 'Linux' });
      render(<TopToolbar onRefresh={vi.fn()} />);
      expect(screen.getByText('Ctrl+K G')).toBeTruthy();
    } finally {
      if (origPlatform) Object.defineProperty(window.navigator, 'platform', origPlatform);
      if (origUA) Object.defineProperty(window.navigator, 'userAgent', origUA);
    }
  });
});
