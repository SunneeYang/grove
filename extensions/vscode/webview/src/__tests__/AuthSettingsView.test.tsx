import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { describe, expect, it } from 'vitest';
import { AuthSettingsView } from '../components/AuthSettingsView';
import type { HostToWebviewMessage, WebviewToHostMessage } from '../types';

function installMockHost(
  rpcHandler: (method: string, params?: Record<string, unknown>) => unknown = () => ({}),
) {
  const rpcCalls: Array<{ method: string; params?: Record<string, unknown> }> = [];
  window.acquireVsCodeApi = () => ({
    postMessage(msg: WebviewToHostMessage) {
      if (msg.type === 'rpc') {
        rpcCalls.push({ method: msg.method, params: msg.params });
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
  return rpcCalls;
}

describe('AuthSettingsView progressive disclosure and instant toolchain save', () => {
  it('auto-saves auto/bundled/system, reveals Custom Git path only on custom, and collapses low-frequency drawers by default', async () => {
    const rpcCalls = installMockHost((method) => {
      if (method === 'auth.toolchainStatus') {
        return {
          Source: 'bundled',
          GitPath: '/opt/grove/git',
          GitVersion: '2.48.1',
          LFSVersion: '3.6.0',
          CredentialHelper: 'osxkeychain',
        };
      }
      if (method === 'config.get') {
        return {
          config: { Git: { Source: 'auto', CustomPath: '' } },
        };
      }
      if (method === 'auth.identityGet') {
        return { Name: 'Ada Lovelace', Email: 'ada@example.com' };
      }
      if (method === 'auth.credentialsList') {
        return { Helper: 'osxkeychain', DefaultHelper: 'osxkeychain', OSStoreDetected: true };
      }
      if (method === 'auth.sshKeysList') {
        return [
          {
            Name: 'id_ed25519',
            PublicKeyPath: '/Users/ada/.ssh/id_ed25519.pub',
            KeyType: 'ssh-ed25519',
            Comment: 'ada@example.com',
            PublicKey: 'ssh-ed25519 AAAAC3NzaC1lZDI1NTE5 ada@example.com',
          },
        ];
      }
      if (method === 'config.save') {
        return { config: { Git: { Source: 'bundled', CustomPath: '' } } };
      }
      if (method === 'auth.sshKeyTest') {
        return { Authenticated: true, Host: 'git@github.com', Output: 'Hi ada!' };
      }
      return { ok: true };
    });

    render(<AuthSettingsView />);

    await waitFor(() => {
      expect(screen.getByText('Applies to Git commands on this computer.')).toBeTruthy();
      expect(screen.getByText('Git 2.48.1 (bundled)')).toBeTruthy();
      expect(screen.getByText('Keychain: osxkeychain')).toBeTruthy();
      expect(screen.getByText('id_ed25519')).toBeTruthy();
    });

    // Progressive disclosure: Custom Git path & all three low-frequency drawers start hidden
    expect(screen.queryByLabelText('Custom Git executable path')).toBeNull();
    expect(screen.queryByLabelText('HTTPS token or password')).toBeNull();
    expect(screen.queryByLabelText('New SSH key name')).toBeNull();
    expect(screen.queryByLabelText('SSH test host')).toBeNull();

    // Selecting Bundled auto-saves immediately via config.save without needing Apply
    fireEvent.click(screen.getByRole('radio', { name: 'Bundled' }));
    await waitFor(() => {
      const saveCall = rpcCalls.find((c) => c.method === 'config.save');
      expect(saveCall?.params).toEqual({
        config: { Git: { Source: 'bundled', CustomPath: '' } },
      });
    });

    // Selecting Custom reveals Custom Git path + Apply and does NOT auto-save until Apply is clicked
    const saveCountBeforeCustom = rpcCalls.filter((c) => c.method === 'config.save').length;
    fireEvent.click(screen.getByRole('radio', { name: 'Custom' }));
    const customInput = screen.getByLabelText('Custom Git executable path');
    expect(customInput).toBeTruthy();
    expect(rpcCalls.filter((c) => c.method === 'config.save')).toHaveLength(saveCountBeforeCustom);

    fireEvent.change(customInput, { target: { value: '/usr/local/bin/git' } });
    fireEvent.click(screen.getByRole('button', { name: 'Apply' }));
    await waitFor(() => {
      const saveCalls = rpcCalls.filter((c) => c.method === 'config.save');
      expect(saveCalls).toHaveLength(saveCountBeforeCustom + 1);
      expect(saveCalls[saveCalls.length - 1].params).toEqual({
        config: { Git: { Source: 'custom', CustomPath: '/usr/local/bin/git' } },
      });
    });

    // Expanding each inline drawer reveals its controls cleanly
    fireEvent.click(screen.getByRole('button', { name: /Manage credentials/i }));
    expect(screen.getByLabelText('HTTPS token or password')).toBeTruthy();

    fireEvent.click(screen.getByRole('button', { name: /Generate Ed25519 key/i }));
    expect(screen.getByLabelText('New SSH key name')).toBeTruthy();

    fireEvent.click(screen.getByRole('button', { name: /Test SSH connection/i }));
    expect(screen.getByLabelText('SSH test host')).toBeTruthy();
    fireEvent.click(screen.getByRole('button', { name: 'Test SSH' }));
    await waitFor(() => {
      expect(screen.getByText('Hi ada!')).toBeTruthy();
    });
  });
});
