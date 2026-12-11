import { useEffect, useState } from 'react';
import { CheckIcon, CloseIcon, KeyIcon, TrashIcon, WarnTriangleIcon } from '../icons/GroveIcons';
import type {
  CredentialHelperInfo,
  GitIdentity,
  SSHKeyInfo,
  SSHTestResult,
  ToolchainInfo,
} from '../types';
import { confirmAction, copyText, notify, rpc } from '../vscodeApi';

export interface AuthSettingsViewProps {
  onClose?: () => void;
}

type GitSource = 'auto' | 'bundled' | 'system' | 'custom';

export function AuthSettingsView({ onClose }: AuthSettingsViewProps) {
  const [fullConfig, setFullConfig] = useState<Record<string, unknown> | null>(null);
  const [gitSource, setGitSource] = useState<GitSource>('auto');
  const [customGitPath, setCustomGitPath] = useState('');
  const [toolchain, setToolchain] = useState<ToolchainInfo | null>(null);

  const [identity, setIdentity] = useState<GitIdentity>({ Name: '', Email: '' });
  const [credHelper, setCredHelper] = useState<CredentialHelperInfo | null>(null);
  const [credHost, setCredHost] = useState('github.com');
  const [credUser, setCredUser] = useState('');
  const [credSecret, setCredSecret] = useState('');

  const [sshKeys, setSshKeys] = useState<SSHKeyInfo[]>([]);
  const [newKeyName, setNewKeyName] = useState('id_ed25519');
  const [newKeyComment, setNewKeyComment] = useState('');
  const [sshTestHost, setSshTestHost] = useState('git@github.com');
  const [sshTestResult, setSshTestResult] = useState<SSHTestResult | null>(null);
  const [busy, setBusy] = useState<string | null>(null);

  async function loadAll() {
    const [tcRes, cfgRes, idRes, credRes, sshRes] = await Promise.allSettled([
      rpc<ToolchainInfo | { toolchain?: ToolchainInfo }>('auth.toolchainStatus'),
      rpc<{
        config?: Record<string, unknown> & {
          Git?: { Source?: GitSource; CustomPath?: string };
        };
        GitSource?: GitSource;
        CustomGitPath?: string;
      }>('config.get'),
      rpc<GitIdentity | { identity?: GitIdentity }>('auth.identityGet'),
      rpc<CredentialHelperInfo | { helper?: string }>('auth.credentialsList', {
        host: credHost.trim() || 'github.com',
      }),
      rpc<SSHKeyInfo[] | { keys?: SSHKeyInfo[] }>('auth.sshKeysList'),
    ]);
    if (tcRes.status === 'fulfilled' && tcRes.value) {
      const tc =
        'toolchain' in tcRes.value && tcRes.value.toolchain
          ? tcRes.value.toolchain
          : (tcRes.value as ToolchainInfo);
      setToolchain(tc);
    }
    if (cfgRes.status === 'fulfilled' && cfgRes.value) {
      const cfg = cfgRes.value.config ?? null;
      if (cfg) setFullConfig(cfg);
      const src = cfg?.Git?.Source ?? cfgRes.value.GitSource;
      const custom = cfg?.Git?.CustomPath ?? cfgRes.value.CustomGitPath;
      if (src) setGitSource(src);
      if (custom !== undefined) setCustomGitPath(custom);
    }
    if (idRes.status === 'fulfilled' && idRes.value) {
      const id =
        'identity' in idRes.value && idRes.value.identity
          ? idRes.value.identity
          : (idRes.value as GitIdentity);
      setIdentity({ Name: id.Name ?? '', Email: id.Email ?? '' });
      if (id.Email && !newKeyComment) setNewKeyComment(id.Email);
    }
    if (credRes.status === 'fulfilled' && credRes.value) {
      const raw = credRes.value as CredentialHelperInfo & { helper?: string };
      const helper = raw.Helper ?? raw.helper ?? '';
      setCredHelper({
        Helper: helper,
        DefaultHelper: raw.DefaultHelper ?? helper,
        OSStoreDetected: raw.OSStoreDetected ?? Boolean(helper),
      });
    }
    if (sshRes.status === 'fulfilled' && sshRes.value) {
      const keys = Array.isArray(sshRes.value) ? sshRes.value : (sshRes.value.keys ?? []);
      setSshKeys(keys);
    }
  }

  useEffect(() => {
    loadAll();
  }, []);

  async function saveToolchain() {
    setBusy('toolchain');
    try {
      const base = fullConfig ?? {};
      const prevGit =
        typeof base.Git === 'object' && base.Git !== null
          ? (base.Git as Record<string, unknown>)
          : {};
      const nextCfg = {
        ...base,
        Git: {
          ...prevGit,
          Source: gitSource,
          CustomPath: gitSource === 'custom' ? customGitPath.trim() : '',
        },
      };
      const saved = await rpc<{ config?: Record<string, unknown> }>('config.save', {
        config: nextCfg,
      });
      if (saved?.config) setFullConfig(saved.config);
      const tcRaw = await rpc<ToolchainInfo | { toolchain?: ToolchainInfo }>('auth.toolchainStatus');
      const tc =
        tcRaw && 'toolchain' in tcRaw && tcRaw.toolchain
          ? tcRaw.toolchain
          : (tcRaw as ToolchainInfo);
      setToolchain(tc);
      notify('info', 'Git toolchain settings saved');
    } catch (err) {
      notify('error', 'Save toolchain failed', err instanceof Error ? err.message : String(err));
    } finally {
      setBusy(null);
    }
  }

  async function saveIdentity() {
    setBusy('identity');
    try {
      await rpc('auth.identitySet', {
        name: identity.Name.trim(),
        email: identity.Email.trim(),
      });
      notify('info', 'Global Git identity saved');
    } catch (err) {
      notify('error', 'Save identity failed', err instanceof Error ? err.message : String(err));
    } finally {
      setBusy(null);
    }
  }

  async function storeCredential() {
    if (!credHost.trim() || !credUser.trim() || !credSecret) return;
    setBusy('cred-store');
    try {
      await rpc('auth.credentialsStore', {
        host: credHost.trim(),
        username: credUser.trim(),
        password: credSecret,
      });
      // Immediately wipe secret from React state; never persisted to webview state or config
      setCredSecret('');
      notify('info', `Stored credential for ${credHost.trim()} in OS keychain`);
    } catch (err) {
      notify('error', 'Store credential failed', err instanceof Error ? err.message : String(err));
    } finally {
      setBusy(null);
    }
  }

  async function deleteCredential() {
    if (!credHost.trim()) return;
    const ok = await confirmAction(
      `Remove stored HTTPS credential for ${credHost.trim()}?`,
      'Delete Credential',
    );
    if (!ok) return;
    setBusy('cred-delete');
    try {
      await rpc('auth.credentialsDelete', {
        host: credHost.trim(),
        username: credUser.trim(),
      });
      notify('info', `Deleted credential for ${credHost.trim()}`);
    } catch (err) {
      notify('error', 'Delete credential failed', err instanceof Error ? err.message : String(err));
    } finally {
      setBusy(null);
    }
  }

  async function generateKey() {
    if (!newKeyName.trim()) return;
    setBusy('ssh-gen');
    try {
      await rpc('auth.sshKeyGenerate', {
        name: newKeyName.trim(),
        comment: newKeyComment.trim(),
        keyType: 'ed25519',
      });
      const res = await rpc<SSHKeyInfo[] | { keys?: SSHKeyInfo[] }>('auth.sshKeysList');
      const keys = Array.isArray(res) ? res : (res?.keys ?? []);
      setSshKeys(keys);
      notify('info', `Generated SSH key ${newKeyName.trim()}`);
    } catch (err) {
      notify('error', 'Generate SSH key failed', err instanceof Error ? err.message : String(err));
    } finally {
      setBusy(null);
    }
  }

  async function testSsh() {
    if (!sshTestHost.trim()) return;
    setBusy('ssh-test');
    try {
      const raw = await rpc<SSHTestResult | { result?: SSHTestResult }>('auth.sshKeyTest', {
        host: sshTestHost.trim(),
      });
      const res = raw && 'result' in raw && raw.result ? raw.result : (raw as SSHTestResult);
      setSshTestResult(res);
    } catch (err) {
      notify('error', 'SSH test failed', err instanceof Error ? err.message : String(err));
    } finally {
      setBusy(null);
    }
  }

  return (
    <div
      style={{
        width: '100%',
        height: '100%',
        overflowY: 'auto',
        padding: 18,
        background: 'var(--g-bg-canvas)',
      }}
    >
      <div style={{ maxWidth: 680, margin: '0 auto', display: 'flex', flexDirection: 'column', gap: 16 }}>
        <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between' }}>
          <div style={{ display: 'flex', alignItems: 'center', gap: 8 }}>
            <KeyIcon size={15} />
            <h1 style={{ margin: 0, fontSize: 15, fontWeight: 600 }}>Grove: Git &amp; Auth</h1>
          </div>
          {onClose ? (
            <button type="button" className="g-icon-btn" aria-label="Close Git & Auth" onClick={onClose}>
              <CloseIcon size={11} />
            </button>
          ) : null}
        </div>

        {/* Section 1: Git Toolchain */}
        <section
          style={{
            padding: 14,
            borderRadius: 'var(--g-radius-md)',
            border: '1px solid var(--g-border)',
            background: 'var(--g-bg-panel)',
            display: 'flex',
            flexDirection: 'column',
            gap: 10,
          }}
        >
          <strong>Git Toolchain</strong>
          <div className="g-segmented" role="radiogroup" aria-label="Git source">
            {(['auto', 'bundled', 'system', 'custom'] as const).map((src) => (
              <button
                key={src}
                type="button"
                role="radio"
                aria-checked={gitSource === src}
                className={gitSource === src ? 'is-active' : ''}
                onClick={() => setGitSource(src)}
              >
                {src[0].toUpperCase() + src.slice(1)}
              </button>
            ))}
          </div>

          {gitSource === 'custom' ? (
            <input
              aria-label="Custom Git executable path"
              className="g-input g-mono"
              placeholder="/usr/local/bin/git"
              value={customGitPath}
              onChange={(e) => setCustomGitPath(e.target.value)}
            />
          ) : null}

          {toolchain ? (
            <div style={{ display: 'flex', flexWrap: 'wrap', gap: 6, fontSize: 11.5 }}>
              <span className="g-badge g-badge--pine g-mono">
                Git {toolchain.GitVersion || 'unknown'} ({toolchain.Source})
              </span>
              <span className="g-badge g-mono">
                LFS: {toolchain.LFSVersion || 'not detected'}
              </span>
              <span className="g-badge g-mono">
                Helper: {credHelper?.Helper || toolchain.CredentialHelper || 'none'}
              </span>
            </div>
          ) : null}

          <div>
            <button
              type="button"
              className="g-btn-primary"
              disabled={busy !== null}
              onClick={saveToolchain}
            >
              Save Toolchain
            </button>
          </div>
        </section>

        {/* Section 2: Global Git Identity */}
        <section
          style={{
            padding: 14,
            borderRadius: 'var(--g-radius-md)',
            border: '1px solid var(--g-border)',
            background: 'var(--g-bg-panel)',
            display: 'flex',
            flexDirection: 'column',
            gap: 10,
          }}
        >
          <strong>Global Git Identity</strong>
          <div style={{ display: 'grid', gridTemplateColumns: '1fr 1fr', gap: 10 }}>
            <label style={{ display: 'flex', flexDirection: 'column', gap: 4 }}>
              <span style={{ fontSize: 11, color: 'var(--g-fg-2)' }}>user.name</span>
              <input
                aria-label="Global user.name"
                className="g-input"
                value={identity.Name}
                onChange={(e) => setIdentity((prev) => ({ ...prev, Name: e.target.value }))}
              />
            </label>
            <label style={{ display: 'flex', flexDirection: 'column', gap: 4 }}>
              <span style={{ fontSize: 11, color: 'var(--g-fg-2)' }}>user.email</span>
              <input
                aria-label="Global user.email"
                className="g-input"
                value={identity.Email}
                onChange={(e) => setIdentity((prev) => ({ ...prev, Email: e.target.value }))}
              />
            </label>
          </div>
          <div>
            <button
              type="button"
              className="g-btn-primary"
              disabled={busy !== null}
              onClick={saveIdentity}
            >
              Save Identity
            </button>
          </div>
        </section>

        {/* Section 3: OS-Keychain HTTPS Credentials */}
        <section
          style={{
            padding: 14,
            borderRadius: 'var(--g-radius-md)',
            border: '1px solid var(--g-border)',
            background: 'var(--g-bg-panel)',
            display: 'flex',
            flexDirection: 'column',
            gap: 10,
          }}
        >
          <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between' }}>
            <strong>HTTPS Credentials (OS Keychain)</strong>
            {credHelper ? (
              <span className="g-badge">
                {credHelper.OSStoreDetected ? `Keychain: ${credHelper.Helper}` : 'No helper configured'}
              </span>
            ) : null}
          </div>
          <div style={{ fontSize: 11, color: 'var(--g-fg-3)' }}>
            Tokens are written directly to the OS credential store and never persisted in plaintext config.
          </div>
          <div style={{ display: 'grid', gridTemplateColumns: '1fr 1fr 1fr', gap: 8 }}>
            <input
              aria-label="HTTPS host"
              className="g-input"
              placeholder="github.com"
              value={credHost}
              onChange={(e) => setCredHost(e.target.value)}
            />
            <input
              aria-label="HTTPS username"
              className="g-input"
              placeholder="Username"
              value={credUser}
              onChange={(e) => setCredUser(e.target.value)}
            />
            <input
              aria-label="HTTPS token or password"
              type="password"
              autoComplete="off"
              className="g-input"
              placeholder="PAT / Password"
              value={credSecret}
              onChange={(e) => setCredSecret(e.target.value)}
            />
          </div>
          <div style={{ display: 'flex', gap: 8 }}>
            <button
              type="button"
              className="g-btn-primary"
              disabled={busy !== null || !credHost.trim() || !credUser.trim() || !credSecret}
              onClick={storeCredential}
            >
              Store in Keychain
            </button>
            <button
              type="button"
              className="g-btn-danger"
              disabled={busy !== null || !credHost.trim()}
              onClick={deleteCredential}
            >
              <TrashIcon size={11} />
              <span>Delete</span>
            </button>
          </div>
        </section>

        {/* Section 4: SSH Keys */}
        <section
          style={{
            padding: 14,
            borderRadius: 'var(--g-radius-md)',
            border: '1px solid var(--g-border)',
            background: 'var(--g-bg-panel)',
            display: 'flex',
            flexDirection: 'column',
            gap: 10,
          }}
        >
          <strong>SSH Keys (~/.ssh)</strong>
          {sshKeys.length === 0 ? (
            <span style={{ fontSize: 11.5, color: 'var(--g-fg-3)' }}>No SSH public keys found.</span>
          ) : (
            <div style={{ display: 'flex', flexDirection: 'column', gap: 6 }}>
              {sshKeys.map((k) => (
                <div
                  key={k.PublicKeyPath}
                  style={{
                    display: 'flex',
                    alignItems: 'center',
                    justifyContent: 'space-between',
                    gap: 8,
                    padding: '6px 8px',
                    borderRadius: 'var(--g-radius-sm)',
                    border: '1px solid var(--g-border)',
                    background: 'var(--g-bg-canvas)',
                  }}
                >
                  <div style={{ minWidth: 0 }}>
                    <div className="g-mono" style={{ fontWeight: 600 }}>
                      {k.Name} <span className="g-badge">{k.KeyType}</span>
                    </div>
                    <div className="g-truncate" style={{ fontSize: 11, color: 'var(--g-fg-3)' }}>
                      {k.Comment || k.PublicKeyPath}
                    </div>
                  </div>
                  <button
                    type="button"
                    className="g-btn-secondary"
                    onClick={() => copyText(k.PublicKey, `${k.Name} public key`)}
                  >
                    Copy Public Key
                  </button>
                </div>
              ))}
            </div>
          )}

          <div style={{ display: 'flex', gap: 8 }}>
            <input
              aria-label="New SSH key name"
              className="g-input g-mono"
              placeholder="id_ed25519"
              value={newKeyName}
              onChange={(e) => setNewKeyName(e.target.value)}
            />
            <input
              aria-label="New SSH key comment"
              className="g-input"
              placeholder="email@example.com"
              value={newKeyComment}
              onChange={(e) => setNewKeyComment(e.target.value)}
            />
            <button
              type="button"
              className="g-btn-primary"
              style={{ flexShrink: 0 }}
              disabled={busy !== null || !newKeyName.trim()}
              onClick={generateKey}
            >
              Generate Ed25519
            </button>
          </div>

          <div style={{ display: 'flex', gap: 8, alignItems: 'center' }}>
            <input
              aria-label="SSH test host"
              className="g-input g-mono"
              placeholder="git@github.com"
              value={sshTestHost}
              onChange={(e) => setSshTestHost(e.target.value)}
            />
            <button
              type="button"
              className="g-btn-secondary"
              style={{ flexShrink: 0 }}
              disabled={busy !== null || !sshTestHost.trim()}
              onClick={testSsh}
            >
              Test SSH
            </button>
          </div>

          {sshTestResult ? (
            <div
              className={sshTestResult.Authenticated ? '' : 'g-callout-warn'}
              style={
                sshTestResult.Authenticated
                  ? {
                      display: 'flex',
                      alignItems: 'center',
                      gap: 6,
                      padding: '6px 10px',
                      borderRadius: 'var(--g-radius-sm)',
                      background: 'var(--g-add-bg)',
                      color: 'var(--g-add)',
                      fontSize: 11.5,
                    }
                  : undefined
              }
            >
              {sshTestResult.Authenticated ? <CheckIcon size={12} /> : <WarnTriangleIcon size={12} />}
              <span className="g-mono">{sshTestResult.Output || (sshTestResult.Authenticated ? 'Authenticated' : 'Authentication failed')}</span>
            </div>
          ) : null}
        </section>
      </div>
    </div>
  );
}
