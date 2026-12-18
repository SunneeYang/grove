import { act, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { describe, expect, it } from 'vitest';
import { App } from '../App';
import {
  RemoteSettingsView,
  collectRemoteRoots,
  parseGrovePairUri,
  parseRemoteRoots,
  validateRemoteRoots,
} from '../components/RemoteSettingsView';
import type {
  HostSnapshot,
  HostToWebviewMessage,
  PeerHostStatus,
  WebviewToHostMessage,
} from '../types';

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
  return sent;
}

function sendHostMessage(msg: HostToWebviewMessage) {
  act(() => {
    window.dispatchEvent(new MessageEvent('message', { data: msg }));
  });
}

const sampleServerStatus: PeerHostStatus = {
  running: true,
  serverFp: 'sha256:9a3f1234567890abcdef1234567890abcdef1234567890abcdef12345678c81e',
  bindStatuses: [{ address: '100.64.0.12:29418', active: true }],
  activeClients: [
    {
      fingerprint: 'sha256:aaaa1111222233334444555566667777',
      name: 'MacBook Air',
      remoteIp: '100.64.0.99',
      connectedAt: '2026-12-11T10:00:00Z',
      connCount: 1,
    },
  ],
  trustedClients: [
    {
      clientId: 'client-1',
      name: 'MacBook Air',
      fingerprint: 'sha256:aaaa1111222233334444555566667777',
      pairedAt: '2026-12-10T10:00:00Z',
      lastSeenAt: '2026-12-11T10:00:00Z',
      lastRemoteIp: '100.64.0.99',
    },
  ],
  pairing: { active: false },
};

const sampleHosts: HostSnapshot[] = [
  {
    meta: {
      id: 'local',
      name: 'This Mac',
      kind: 'local',
      os: 'darwin',
      arch: 'arm64',
      pathSep: '/',
      version: '0.5.0',
      protocolVersion: 1,
    },
    status: 'online',
    versionBehind: false,
    repos: [],
    isLocal: true,
  },
  {
    meta: {
      id: 'linux-01',
      name: 'Linux Build Server',
      kind: 'ssh',
      os: 'linux',
      arch: 'amd64',
      pathSep: '/',
      version: '0.4.0',
      protocolVersion: 1,
      address: 'dev@build-01',
    },
    config: {
      id: 'linux-01',
      name: 'Linux Build Server',
      kind: 'ssh',
      enabled: true,
      sshTarget: 'dev@build-01',
    },
    status: 'online',
    versionBehind: true,
    repos: [{ Path: '/home/dev/work/grove', Name: 'grove' }],
    isLocal: false,
  },
];

describe('RemoteSettingsView and remote host UI', () => {
  it('parses valid and invalid grove-pair:// URIs accurately', () => {
    const valid = parseGrovePairUri(
      'grove-pair://100.64.0.12:29418?fp=sha256:abcdef1234567890&s=secret123',
    );
    expect(valid?.valid).toBe(true);
    expect(valid?.address).toBe('100.64.0.12:29418');
    expect(valid?.fingerprint).toBe('sha256:abcdef1234567890');

    const invalid = parseGrovePairUri('https://example.com');
    expect(invalid?.valid).toBe(false);
  });

  it('loads server status, warns on 0.0.0.0 bind, generates invite, probes SSH, and pairs peer', async () => {
    const rpcCalls: Array<{ method: string; params?: Record<string, unknown> }> = [];
    installMockHost((method, params) => {
      rpcCalls.push({ method, params });
      if (method === 'remote.serverStatus') {
        return {
          status: sampleServerStatus,
          interfaces: [
            {
              ip: '100.64.0.12',
              interfaceName: 'utun4',
              kind: 'tailscale',
              label: 'utun4 · Tailscale',
              isIPv6: false,
            },
          ],
          config: { enabled: true, port: 29418, listenAddrs: ['100.64.0.12'] },
        };
      }
      if (method === 'remote.listHosts') {
        return { hosts: sampleHosts };
      }
      if (method === 'remote.generatePairingInvite') {
        return {
          status: {
            ...sampleServerStatus,
            pairing: {
              active: true,
              inviteUri: 'grove-pair://100.64.0.12:29418?fp=abc&s=xyz',
              expiresAt: new Date(Date.now() + 120_000).toISOString(),
            },
          },
        };
      }
      if (method === 'remote.probeSSH') {
        return {
          probe: { os: 'linux', arch: 'amd64', daemonRunning: false },
          plan: {
            action: 'require_upload',
            reason: 'No grove binary found on remote host',
            clientVersion: '0.5.0',
            clientProtocol: 1,
            needsUploadConsent: true,
            needsStartConsent: true,
            needsUpgradeConsent: false,
            canRestartDaemon: false,
            bypassSystemdDaemon: false,
            useDaemonBridge: false,
          },
        };
      }
      if (method === 'remote.saveHost') {
        return { hosts: sampleHosts };
      }
      if (method === 'remote.revokeClient') {
        return { status: { ...sampleServerStatus, trustedClients: [], activeClients: [] } };
      }
      return { ok: true };
    });

    render(<RemoteSettingsView />);

    await waitFor(() => {
      expect(screen.getByText('Listening')).toBeTruthy();
      expect(screen.getByText('1 active')).toBeTruthy();
      expect(screen.getByText('100.64.0.12:29418')).toBeTruthy();
      expect(screen.getByText('Linux Build Server')).toBeTruthy();
      expect(screen.getByText('Upgrade')).toBeTruthy();
    });

    // Section order: Remote computers renders BEFORE Share this computer
    const remoteSection = screen.getByRole('region', { name: 'Remote computers' });
    const shareSection = screen.getByRole('region', { name: 'Share this computer' });
    expect(
      Boolean(remoteSection.compareDocumentPosition(shareSection) & Node.DOCUMENT_POSITION_FOLLOWING),
    ).toBe(true);

    // Progressive disclosure: Network & port and Paired devices start collapsed when On
    expect(screen.queryByLabelText('Manual bind address')).toBeNull();
    expect(screen.queryByText('MacBook Air')).toBeNull();

    // Expand Network & port disclosure -> verify interface and 0.0.0.0 wildcard warning
    fireEvent.click(screen.getByRole('button', { name: /Network & port/i }));
    expect(screen.getByText('100.64.0.12')).toBeTruthy();
    fireEvent.change(screen.getByLabelText('Manual bind address'), {
      target: { value: '0.0.0.0' },
    });
    expect(screen.getByRole('alert').textContent).toContain('0.0.0.0');

    // Expand Paired devices disclosure -> verify trusted client is listed
    fireEvent.click(screen.getByRole('button', { name: /Paired devices/i }));
    expect(screen.getByText('MacBook Air')).toBeTruthy();

    // Generate pairing invite shows invite URI + countdown
    fireEvent.click(screen.getByText('Generate pairing invite'));
    await waitFor(() => {
      expect(screen.getByLabelText('Pairing invite URI')).toBeTruthy();
      expect(screen.getByTestId('pairing-countdown')).toBeTruthy();
    });

    // Open Add computer -> Linux Server (SSH) -> validate '-' target -> Probe Server
    fireEvent.click(screen.getByText('+ Add computer'));
    fireEvent.click(screen.getByRole('tab', { name: /Linux Server \(SSH\)/i }));

    const sshInput = screen.getByLabelText('SSH Target');
    fireEvent.change(sshInput, { target: { value: '-oProxyCommand=bad' } });
    expect(screen.getByText('SSH target must not start with "-"')).toBeTruthy();

    fireEvent.change(sshInput, { target: { value: 'dev@build-02' } });
    fireEvent.click(screen.getByText('Probe Server'));
    await waitFor(() => {
      expect(screen.getByText('require_upload')).toBeTruthy();
      expect(screen.getByText('No grove binary found on remote host')).toBeTruthy();
    });

    // Save & Connect sends remote.saveHost
    fireEvent.click(screen.getByText('Save & Connect'));
    await waitFor(() => {
      expect(rpcCalls.some((c) => c.method === 'remote.saveHost')).toBe(true);
    });
  });

  it('routes App to remote view and shows remote host pill in TopToolbar for remote workbench', async () => {
    installMockHost((method) => {
      if (method === 'remote.serverStatus') {
        return {
          status: sampleServerStatus,
          interfaces: [],
          config: { enabled: false, port: 29418, listenAddrs: [] },
        };
      }
      if (method === 'remote.listHosts') {
        return { hosts: sampleHosts };
      }
      if (method === 'repo.loadSnapshot') {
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
        };
      }
      return {};
    });

    const { container } = render(<App />);
    sendHostMessage({
      type: 'init',
      view: 'remote',
      repoPath: '',
      worktreePath: '',
      repoName: '',
    });

    await waitFor(() => {
      expect(container.querySelector('[data-view="remote"]')).toBeTruthy();
      expect(screen.getByText('Grove Settings')).toBeTruthy();
      expect(screen.getByRole('tab', { name: /Hosts & Roots/i }).getAttribute('aria-selected')).toBe(
        'true',
      );
    });

    // Peer sharing is Off (enabled: false) -> collapsed to 1 tactile switch row (no redundant Off/Disabled text)
    expect(
      screen.getByRole('switch', { name: 'Allow remote connections' }).getAttribute('aria-checked'),
    ).toBe('false');
    expect(screen.queryByText('Generate pairing invite')).toBeNull();
    expect(screen.queryByRole('button', { name: /Network & port/i })).toBeNull();
    expect(screen.queryByRole('button', { name: /Paired devices/i })).toBeNull();
    expect(screen.queryByLabelText('Remote access port')).toBeNull();

    // Seamless tab switching between Hosts & Roots and Git & Auth
    fireEvent.click(screen.getByRole('tab', { name: /Git & Auth/i }));
    await waitFor(() => {
      expect(screen.getByRole('tab', { name: /Git & Auth/i }).getAttribute('aria-selected')).toBe(
        'true',
      );
      expect(screen.getByText('Applies to Git commands on this computer.')).toBeTruthy();
    });
    fireEvent.click(screen.getByRole('tab', { name: /Hosts & Roots/i }));
    await waitFor(() => {
      expect(screen.getByRole('tab', { name: /Hosts & Roots/i }).getAttribute('aria-selected')).toBe(
        'true',
      );
    });

    // Switch to remote workbench view and verify Uplink Blue guardrail on TopToolbar + RepoNavigator
    sendHostMessage({
      type: 'init',
      view: 'workbench',
      repoPath: 'D:\\work\\app',
      worktreePath: 'D:\\work\\app',
      repoName: 'app',
      hostId: 'win-dev',
      hostName: 'Windows Workstation',
      hostKind: 'peer',
      hostOs: 'windows',
      initialMode: 'graph',
    });

    await waitFor(() => {
      const pill = screen.getByTestId('remote-host-pill');
      expect(pill.textContent).toBe('Windows Workstation');
      expect(pill.className).toContain('g-badge--remote');
      expect(pill.className).not.toContain('g-badge--pine');
      expect(container.querySelector('header.g-toolbar.is-remote-host')).toBeTruthy();
      expect(container.querySelector('button.g-status-capsule.is-remote-host')).toBeTruthy();
      const railBadge = screen.getByTestId('rail-remote-host-badge');
      expect(railBadge.className).toContain('g-badge--remote');
      expect(railBadge.textContent).toBe('Windows Workstation');
    });
  });

  it('parses and collects unnormalized POSIX, tilde, and Windows remote roots verbatim', () => {
    expect(parseRemoteRoots('~/work, /srv/repos\nD:\\code\\game, ~/work')).toEqual([
      '~/work',
      '/srv/repos',
      'D:\\code\\game',
    ]);
    expect(collectRemoteRoots(['~/work'], '\\\\server\\share, /srv/repos')).toEqual([
      '~/work',
      '\\\\server\\share',
      '/srv/repos',
    ]);
    expect(validateRemoteRoots(['~/work', 'D:\\code\\game'])).toBeNull();
    expect(validateRemoteRoots(['/bad\x07path'])).toContain('control characters');
  });

  it('supports multi-directory roots for Peer pairing, Peer editing, and SSH editing with uncommitted drafts', async () => {
    const peerHost: HostSnapshot = {
      meta: {
        id: 'win-peer',
        name: 'Windows Peer',
        kind: 'peer',
        os: 'windows',
        arch: 'amd64',
        pathSep: '\\',
        version: '0.5.0',
        protocolVersion: 1,
        address: '100.64.0.22:29418',
      },
      config: {
        id: 'win-peer',
        name: 'Windows Peer',
        kind: 'peer',
        enabled: true,
        address: '100.64.0.22:29418',
        certFingerprint: 'sha256:11223344',
        roots: ['D:\\work\\game'],
      },
      status: 'online',
      versionBehind: false,
      repos: [{ Path: 'D:\\work\\game\\client', Name: 'client' }],
      isLocal: false,
    };
    const hostsWithPeer: HostSnapshot[] = [...sampleHosts, peerHost];

    const rpcCalls: Array<{ method: string; params?: Record<string, unknown> }> = [];
    installMockHost((method, params) => {
      rpcCalls.push({ method, params });
      if (method === 'remote.serverStatus') {
        return {
          status: sampleServerStatus,
          interfaces: [],
          config: { enabled: true, port: 29418, listenAddrs: [] },
        };
      }
      if (method === 'remote.listHosts') {
        return { hosts: hostsWithPeer };
      }
      if (method === 'remote.pairPeer' || method === 'remote.saveHost') {
        return { hosts: hostsWithPeer };
      }
      return { ok: true };
    });

    render(<RemoteSettingsView />);
    await waitFor(() => {
      expect(screen.getByText('Windows Peer')).toBeTruthy();
      expect(screen.getByText('Linux Build Server')).toBeTruthy();
    });

    // 1. Pair Peer with added root + uncommitted draft included verbatim on submit
    fireEvent.click(screen.getByText('+ Add computer'));
    fireEvent.change(screen.getByLabelText('Pairing Invite URI'), {
      target: { value: 'grove-pair://100.64.0.30:29418?fp=sha256:abcdef1234567890&s=secret123' },
    });
    fireEvent.change(screen.getByLabelText('Peer Display Name'), {
      target: { value: 'Mac Studio' },
    });
    fireEvent.change(screen.getByLabelText('Remote Directory'), {
      target: { value: '~/Documents/work' },
    });
    fireEvent.click(screen.getByLabelText('Add remote directory'));
    fireEvent.change(screen.getByLabelText('Remote Directory'), {
      target: { value: 'D:\\repos\\engine' },
    });
    fireEvent.click(screen.getByText('Pair & Connect'));

    await waitFor(() => {
      const pairCall = rpcCalls.find((c) => c.method === 'remote.pairPeer');
      expect(pairCall?.params).toEqual({
        inviteUri: 'grove-pair://100.64.0.30:29418?fp=sha256:abcdef1234567890&s=secret123',
        displayName: 'Mac Studio',
        roots: ['~/Documents/work', 'D:\\repos\\engine'],
      });
    });

    // 2. Edit existing Peer host: pre-populated roots, remove old, add new + draft -> remote.saveHost
    fireEvent.click(screen.getByLabelText('Edit Windows Peer'));
    expect(screen.getByText('D:\\work\\game')).toBeTruthy();
    fireEvent.click(screen.getByLabelText('Remove remote directory D:\\work\\game'));
    fireEvent.change(screen.getByLabelText('Peer Display Name'), {
      target: { value: 'Windows Peer Updated' },
    });
    fireEvent.change(screen.getByLabelText('Remote Directory'), {
      target: { value: 'E:\\projects, ~/shared' },
    });
    fireEvent.click(screen.getByText('Save Changes'));

    await waitFor(() => {
      const peerSave = rpcCalls.find(
        (c) =>
          c.method === 'remote.saveHost' &&
          (c.params?.host as { id?: string } | undefined)?.id === 'win-peer',
      );
      expect(peerSave?.params?.host).toMatchObject({
        id: 'win-peer',
        name: 'Windows Peer Updated',
        kind: 'peer',
        address: '100.64.0.22:29418',
        certFingerprint: 'sha256:11223344',
        roots: ['E:\\projects', '~/shared'],
      });
    });

    // 3. Edit existing SSH host: add multi-directory roots + uncommitted draft -> remote.saveHost
    fireEvent.click(screen.getByLabelText('Edit Linux Build Server'));
    fireEvent.change(screen.getByLabelText('Remote Directory'), {
      target: { value: '~/src' },
    });
    fireEvent.click(screen.getByLabelText('Add remote directory'));
    fireEvent.change(screen.getByLabelText('Remote Directory'), {
      target: { value: '/opt/builds' },
    });
    fireEvent.click(screen.getByText('Save Changes'));

    await waitFor(() => {
      const sshSave = rpcCalls.find(
        (c) =>
          c.method === 'remote.saveHost' &&
          (c.params?.host as { id?: string } | undefined)?.id === 'linux-01',
      );
      expect(sshSave?.params?.host).toMatchObject({
        id: 'linux-01',
        kind: 'ssh',
        sshTarget: 'dev@build-01',
        roots: ['~/src', '/opt/builds'],
      });
    });
  });

  it('guards null listenAddrs and null hostsChanged payloads without crashing', async () => {
    installMockHost((method) => {
      if (method === 'remote.serverStatus') {
        return {
          status: sampleServerStatus,
          interfaces: null,
          config: { enabled: true, port: 29418, listenAddrs: null },
        };
      }
      if (method === 'remote.listHosts') {
        return { hosts: null };
      }
      return {};
    });

    render(<RemoteSettingsView />);
    await waitFor(() => {
      expect(screen.getByText('Listening')).toBeTruthy();
    });

    sendHostMessage({ type: 'hostsChanged', hosts: null as unknown as HostSnapshot[] });
    expect(screen.getByText(/No remote computers configured/i)).toBeTruthy();
  });

  it('does not notify success when applyPort fails and ignores stale probeSsh responses after editing SSH fields (F-26)', async () => {
    const sent: WebviewToHostMessage[] = [];
    const pendingProbes: string[] = [];

    window.acquireVsCodeApi = () => ({
      postMessage(msg: WebviewToHostMessage) {
        sent.push(msg);
        if (msg.type !== 'rpc') return;
        if (msg.method === 'remote.probeSSH') {
          pendingProbes.push(msg.id);
          return;
        }
        queueMicrotask(() => {
          if (msg.method === 'remote.serverStatus') {
            window.dispatchEvent(
              new MessageEvent('message', {
                data: {
                  type: 'rpcResult',
                  id: msg.id,
                  result: {
                    status: sampleServerStatus,
                    interfaces: [],
                    config: { enabled: true, port: 29418, listenAddrs: [] },
                  },
                } satisfies HostToWebviewMessage,
              }),
            );
          } else if (msg.method === 'remote.listHosts') {
            window.dispatchEvent(
              new MessageEvent('message', {
                data: { type: 'rpcResult', id: msg.id, result: { hosts: [] } } satisfies HostToWebviewMessage,
              }),
            );
          } else if (msg.method === 'remote.saveServer') {
            window.dispatchEvent(
              new MessageEvent('message', {
                data: { type: 'rpcResult', id: msg.id, error: { code: -1, message: 'address in use' } } satisfies HostToWebviewMessage,
              }),
            );
          }
        });
      },
      getState: () => undefined,
      setState: () => {},
    });

    render(<RemoteSettingsView />);
    await waitFor(() => expect(screen.getByText('Listening')).toBeTruthy());

    // Expand Network & port and submit failing port change
    fireEvent.click(screen.getByRole('button', { name: /Network & port/i }));
    fireEvent.change(screen.getByLabelText('Remote access port'), { target: { value: '29999' } });
    fireEvent.click(screen.getByRole('button', { name: 'Apply' }));

    await waitFor(() => {
      expect(sent).toContainEqual(
        expect.objectContaining({ type: 'notify', level: 'error', detail: 'address in use' }),
      );
    });
    expect(sent.some((m) => m.type === 'notify' && m.level === 'info')).toBe(false);

    // Open Add SSH form, start probe, edit sshTarget while in flight -> aborts probe & ignores stale result
    fireEvent.click(screen.getByText('+ Add computer'));
    fireEvent.click(screen.getByRole('tab', { name: /Linux Server \(SSH\)/i }));
    fireEvent.change(screen.getByLabelText('SSH Target'), { target: { value: 'dev@host-a' } });
    fireEvent.click(screen.getByRole('button', { name: 'Probe Server' }));
    await waitFor(() => expect(pendingProbes).toHaveLength(1));

    const firstProbeId = pendingProbes[0];
    fireEvent.change(screen.getByLabelText('SSH Target'), { target: { value: 'dev@host-b' } });
    expect(sent).toContainEqual({ type: 'cancelRpc', id: firstProbeId });
    expect((screen.getByRole('button', { name: 'Probe Server' }) as HTMLButtonElement).disabled).toBe(false);

    // Stale probe response arriving late must not populate probeResult
    sendHostMessage({
      type: 'rpcResult',
      id: firstProbeId,
      result: {
        probe: { os: 'linux', arch: 'arm64', daemonRunning: false },
        plan: { action: 'start_stdio', reason: 'stale host-a' },
      },
    });
    expect(screen.queryByText('stale host-a')).toBeNull();
  });

  it('cancels in-flight probeSsh and enables Pair & Connect when switching from SSH tab to Peer tab (R-11)', async () => {
    const sent: WebviewToHostMessage[] = [];
    const pendingProbes: string[] = [];

    window.acquireVsCodeApi = () => ({
      postMessage(msg: WebviewToHostMessage) {
        sent.push(msg);
        if (msg.type !== 'rpc') return;
        if (msg.method === 'remote.probeSSH') {
          pendingProbes.push(msg.id);
          return;
        }
        queueMicrotask(() => {
          const result =
            msg.method === 'remote.serverStatus'
              ? { status: sampleServerStatus, interfaces: [], config: { enabled: true, port: 29418, listenAddrs: [] } }
              : { hosts: [] };
          window.dispatchEvent(
            new MessageEvent('message', {
              data: { type: 'rpcResult', id: msg.id, result } satisfies HostToWebviewMessage,
            }),
          );
        });
      },
      getState: () => undefined,
      setState: () => {},
    });

    render(<RemoteSettingsView />);
    await waitFor(() => expect(screen.getByText('Listening')).toBeTruthy());

    fireEvent.click(screen.getByText('+ Add computer'));
    fireEvent.change(screen.getByLabelText('Pairing Invite URI'), {
      target: { value: 'grove-pair://100.64.0.30:29418?fp=sha256:abcdef1234567890&s=secret123' },
    });
    fireEvent.click(screen.getByRole('tab', { name: /Linux Server \(SSH\)/i }));
    fireEvent.change(screen.getByLabelText('SSH Target'), { target: { value: 'dev@host-a' } });
    fireEvent.click(screen.getByRole('button', { name: 'Probe Server' }));
    await waitFor(() => expect(pendingProbes).toHaveLength(1));

    const probeId = pendingProbes[0];
    fireEvent.click(screen.getByRole('tab', { name: /Grove Peer/i }));
    expect(sent).toContainEqual({ type: 'cancelRpc', id: probeId });
    expect((screen.getByRole('button', { name: 'Pair & Connect' }) as HTMLButtonElement).disabled).toBe(false);

    // Late probe error must be ignored
    sendHostMessage({
      type: 'rpcResult',
      id: probeId,
      error: { code: -1, message: 'ssh timeout' },
    });
    await Promise.resolve();
    expect(sent.some((m) => m.type === 'notify' && m.level === 'error')).toBe(false);
  });
});
