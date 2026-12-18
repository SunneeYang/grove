import { act, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { describe, expect, it } from 'vitest';
import { App } from '../App';
import type { HostToWebviewMessage, WebviewToHostMessage } from '../types';

function installMockHost(
  rpcHandler: (method: string, params?: Record<string, unknown>) => unknown = () => ({}),
  pickedPaths: string[] = ['/Users/dev/work'],
  hostActionHandler?: (action: string) => { ok: boolean; error?: string },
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
      } else if (msg.type === 'pickWorkspaceFolders') {
        queueMicrotask(() => {
          window.dispatchEvent(
            new MessageEvent('message', {
              data: {
                type: 'pickedFolders',
                id: msg.id,
                paths: pickedPaths,
              } satisfies HostToWebviewMessage,
            }),
          );
        });
      } else if (msg.type === 'openVSCodeAction' && msg.id) {
        const res = hostActionHandler ? hostActionHandler(msg.action) : { ok: true };
        queueMicrotask(() => {
          window.dispatchEvent(
            new MessageEvent('message', {
              data: {
                type: 'hostActionResult',
                id: msg.id!,
                ok: res.ok,
                ...(res.error ? { error: res.error } : {}),
              } satisfies HostToWebviewMessage,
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

function sendHostMessage(msg: HostToWebviewMessage) {
  act(() => {
    window.dispatchEvent(new MessageEvent('message', { data: msg }));
  });
}

describe('Unified Settings & First-Time Setup Webview', () => {
  it('guides first-time setup with two-source surface, atomic root sync, and keeps Setup open on scan failure', async () => {
    let roots: string[] = [];
    let failFinish = true;
    const sent = installMockHost(
      (method, params) => {
        if (method === 'config.get') {
          return { config: { Roots: roots }, roots, needsOnboarding: roots.length === 0 };
        }
        if (method === 'workspace.setRoots') {
          const add = Array.isArray(params?.add) ? (params.add as string[]) : [];
          const remove = Array.isArray(params?.remove) ? (params.remove as string[]) : [];
          if (add.length > 0 || remove.length > 0) {
            roots = roots.filter((r) => !remove.includes(r));
            for (const p of add) {
              if (!roots.includes(p)) roots = [...roots, p];
            }
          } else {
            roots = Array.isArray(params?.roots) ? (params.roots as string[]) : [];
          }
          return { config: { Roots: roots }, roots, needsOnboarding: roots.length === 0 };
        }
        if (method === 'remote.listHosts') return { hosts: [] };
        if (method === 'remote.serverStatus') {
          return {
            status: {
              running: false,
              bindStatuses: [],
              activeClients: [],
              trustedClients: [],
              pairing: { active: false },
            },
            interfaces: [],
            config: { enabled: false, port: 29418, listenAddrs: [] },
          };
        }
        return {};
      },
      ['/Users/dev/work'],
      () => (failFinish ? { ok: false, error: 'sidecar scan timed out' } : { ok: true }),
    );

    const { container } = render(<App />);
    sendHostMessage({
      type: 'init',
      view: 'settings',
      repoPath: '',
      worktreePath: '',
      repoName: '',
      settingsTab: 'hosts',
      settingsMode: 'setup',
      needsOnboarding: true,
      workspaceFolders: ['/Users/dev/current-proj'],
    });

    await waitFor(() => {
      expect(container.querySelector('[data-settings-mode="setup"]')).toBeTruthy();
      expect(screen.getByText('Welcome to Grove')).toBeTruthy();
      expect(screen.getByText('Local folders')).toBeTruthy();
      expect(screen.getByText('Remote computer')).toBeTruthy();
    });

    // Peer sharing server section is hidden in setup mode
    expect(screen.queryByText('Share this computer (Peer mTLS)')).toBeNull();
    const openBtn = screen.getByRole('button', { name: 'Open Workspaces' }) as HTMLButtonElement;
    expect(openBtn.disabled).toBe(true);

    // Concurrent root added from sidebar broadcasts via onboardingStateChanged and stays intact when adding another folder
    roots = ['/Users/dev/side-added'];
    sendHostMessage({
      type: 'onboardingStateChanged',
      needsOnboarding: false,
      roots: ['/Users/dev/side-added'],
      workspaceFolders: ['/Users/dev/current-proj'],
    });
    await waitFor(() => {
      expect(screen.getByText('/Users/dev/side-added')).toBeTruthy();
      expect((screen.getByRole('button', { name: 'Open Workspaces' }) as HTMLButtonElement).disabled).toBe(false);
    });

    // Choose folders… sends atomic { add: [...] } instead of overwriting sidebar-added root
    fireEvent.click(screen.getByRole('button', { name: 'Choose folders…' }));
    await waitFor(() => {
      expect(screen.getByText('/Users/dev/work')).toBeTruthy();
      expect(screen.getByText('/Users/dev/side-added')).toBeTruthy();
    });
    const setRootCall = sent.find((m) => m.type === 'rpc' && m.method === 'workspace.setRoots');
    expect(setRootCall && setRootCall.type === 'rpc' ? setRootCall.params : null).toEqual({
      add: ['/Users/dev/work'],
    });

    // Scan failure shows inline error alert with Retry and keeps Setup open
    fireEvent.click(screen.getByRole('button', { name: 'Open Workspaces' }));
    await waitFor(() => {
      expect(screen.getByRole('alert').textContent).toContain('sidecar scan timed out');
    });

    failFinish = false;
    fireEvent.click(screen.getByRole('button', { name: 'Retry' }));
    await waitFor(() => {
      expect(screen.queryByRole('alert')).toBeNull();
    });
    expect(
      sent.some((m) => m.type === 'openVSCodeAction' && m.action === 'finishSetup'),
    ).toBe(true);
  });

  it('preserves Workflow & Health drafts across tab switches, shows Sticky Dirty Bar, and keeps Star on GitHub + VS Code shortcuts', async () => {
    let savedConfig: Record<string, unknown> = {
      Roots: ['/Users/dev/work'],
      MaxScanDepth: 4,
      ScanConcurrency: 12,
      FetchConcurrency: 8,
      SkipDirs: ['node_modules'],
      WorktreeTemplate: '',
      UI: { PullStrategy: 'rebase', HistorySort: 'date', DiffMode: '' },
      Diff: { MaxFileBytes: 524288, MaxFileLines: 5000 },
      Health: {
        WarnGitMB: 2048,
        WarnLFSmb: 1024,
        FSMonitorMinFiles: 10000,
        CleanableRefPrefixes: ['refs/t3/'],
        ProtectedRefPrefixes: ['main', 'master', 'HEAD'],
      },
      Groups: { Order: ['work', 'other'] },
    };

    const sent = installMockHost((method, params) => {
      if (method === 'config.get') return { config: savedConfig };
      if (method === 'config.save') {
        savedConfig = (params?.config as Record<string, unknown>) ?? savedConfig;
        return { config: savedConfig };
      }
      if (method === 'remote.listHosts') return { hosts: [] };
      if (method === 'remote.serverStatus') {
        return {
          status: {
            running: false,
            bindStatuses: [],
            activeClients: [],
            trustedClients: [],
            pairing: { active: false },
          },
          interfaces: [],
          config: { enabled: false, port: 29418, listenAddrs: [] },
        };
      }
      return {};
    });

    render(<App />);
    sendHostMessage({
      type: 'init',
      view: 'settings',
      repoPath: '',
      worktreePath: '',
      repoName: '',
      settingsTab: 'hosts',
      settingsMode: 'settings',
    });

    await waitFor(() => {
      expect(screen.getByRole('tab', { name: 'Hosts & Roots' })).toBeTruthy();
      expect(screen.getByRole('tab', { name: 'Git & Auth' })).toBeTruthy();
      expect(screen.getByRole('tab', { name: 'Workflow & Diff' })).toBeTruthy();
      expect(screen.getByRole('tab', { name: 'Health & Scan' })).toBeTruthy();
    });

    // Edit Workflow & Diff using segmented controls + collapsible diff limits
    fireEvent.click(screen.getByRole('tab', { name: 'Workflow & Diff' }));
    await waitFor(() => expect(screen.getByRole('radiogroup', { name: 'Default pull strategy' })).toBeTruthy());
    fireEvent.click(screen.getByRole('radio', { name: 'FF-only' }));
    fireEvent.click(screen.getByRole('button', { name: /Large file & diff limits/i }));
    fireEvent.change(screen.getByLabelText('Max diff file lines'), { target: { value: '8000' } });

    // Switch to Health & Scan and back -> draft MUST persist without resetting to 5000!
    fireEvent.click(screen.getByRole('tab', { name: 'Health & Scan' }));
    await waitFor(() => {
      expect(screen.getByLabelText('Max scan depth')).toBeTruthy();
      expect(screen.getByText('Protected refs')).toBeTruthy();
    });
    fireEvent.click(screen.getByRole('tab', { name: 'Workflow & Diff' }));
    fireEvent.click(screen.getByRole('button', { name: /Large file & diff limits/i }));
    expect((screen.getByLabelText('Max diff file lines') as HTMLInputElement).value).toBe('8000');

    // Save Workflow via floating Sticky Dirty Bar
    fireEvent.click(screen.getByRole('button', { name: 'Save Changes' }));
    await waitFor(() => {
      const saveCalls = sent.filter((m) => m.type === 'rpc' && m.method === 'config.save');
      expect(saveCalls.length).toBeGreaterThanOrEqual(1);
    });
    expect((savedConfig.UI as Record<string, unknown>).PullStrategy).toBe('ff_only');
    expect((savedConfig.Diff as Record<string, unknown>).MaxFileLines).toBe(8000);

    // Health & Scan rescan-triggering field shows Save & Rescan in Sticky Dirty Bar
    fireEvent.click(screen.getByRole('tab', { name: 'Health & Scan' }));
    await waitFor(() => expect(screen.getByLabelText('Max scan depth')).toBeTruthy());
    fireEvent.change(screen.getByLabelText('Max scan depth'), { target: { value: '6' } });
    fireEvent.click(screen.getByRole('button', { name: 'Save & Rescan' }));

    await waitFor(() => {
      expect(savedConfig.MaxScanDepth).toBe(6);
    });

    // Footer preserves Star on GitHub + Rate on Marketplace + native VS Code shortcuts
    expect(screen.getByRole('link', { name: /Star on GitHub/i })).toBeTruthy();
    expect(screen.getByRole('link', { name: /Rate on Marketplace/i })).toBeTruthy();
    fireEvent.click(screen.getByRole('button', { name: 'VS Code Settings' }));
    fireEvent.click(screen.getByRole('button', { name: 'Shortcuts' }));
    fireEvent.click(screen.getByRole('button', { name: 'config.toml' }));
    expect(sent).toContainEqual({ type: 'openVSCodeAction', action: 'extensionSettings' });
    expect(sent).toContainEqual({ type: 'openVSCodeAction', action: 'keybindings' });
    expect(sent).toContainEqual({ type: 'openVSCodeAction', action: 'openConfig' });
  });

  it('hides empty RepoNavigator and renders centered Welcome to Grove in empty Workbench when needsOnboarding is true', async () => {
    const sent = installMockHost();
    render(<App />);
    sendHostMessage({
      type: 'init',
      view: 'workbench',
      repoPath: '',
      worktreePath: '',
      repoName: '',
      needsOnboarding: true,
    });

    await waitFor(() => {
      expect(screen.getByText('Welcome to Grove')).toBeTruthy();
      expect(screen.getByRole('button', { name: 'Open Grove Setup' })).toBeTruthy();
      expect(screen.getByRole('button', { name: 'Pair Remote Computer' })).toBeTruthy();
    });
    expect(screen.queryByText('Local Changes')).toBeNull();

    fireEvent.click(screen.getByRole('button', { name: 'Open Grove Setup' }));
    expect(sent).toContainEqual({ type: 'openVSCodeAction', action: 'openSetup' });
  });
});
