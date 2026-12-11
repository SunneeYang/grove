import { act, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { describe, expect, it } from 'vitest';
import { App } from '../App';
import { RemoteSettingsView, parseGrovePairUri } from '../components/RemoteSettingsView';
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
      expect(screen.getByText('Listening · 1 connected')).toBeTruthy();
      expect(screen.getByText('100.64.0.12')).toBeTruthy();
      expect(screen.getByText('MacBook Air')).toBeTruthy();
      expect(screen.getByText('Linux Build Server')).toBeTruthy();
      expect(screen.getByText('Upgrade')).toBeTruthy();
    });

    // Manual bind 0.0.0.0 shows wildcard warning banner
    fireEvent.change(screen.getByLabelText('Manual bind address'), {
      target: { value: '0.0.0.0' },
    });
    expect(screen.getByRole('alert').textContent).toContain('0.0.0.0');

    // Generate pairing invite shows invite URI + countdown
    fireEvent.click(screen.getByText('Generate Pairing Invite'));
    await waitFor(() => {
      expect(screen.getByLabelText('Pairing invite URI')).toBeTruthy();
      expect(screen.getByTestId('pairing-countdown')).toBeTruthy();
    });

    // Open Add Computer -> Linux Server (SSH) -> validate '-' target -> Probe Server
    fireEvent.click(screen.getByText('+ Add Computer'));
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
      expect(screen.getByText('Grove: Remote Computers & Access')).toBeTruthy();
    });

    // Switch to remote workbench view and verify host pill renders
    sendHostMessage({
      type: 'init',
      view: 'workbench',
      repoPath: 'D:\\work\\app',
      worktreePath: 'D:\\work\\app',
      repoName: 'app',
      hostId: 'win-dev',
      hostName: 'Windows Workstation',
      hostKind: 'peer',
      initialMode: 'graph',
    });

    await waitFor(() => {
      expect(screen.getByTestId('remote-host-pill').textContent).toBe('Windows Workstation');
    });
  });
});
