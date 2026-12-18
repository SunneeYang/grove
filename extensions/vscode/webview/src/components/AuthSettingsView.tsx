import { useEffect, useState } from 'react';
import {
  CheckIcon,
  ChevronDownIcon,
  ChevronRightIcon,
  CloseIcon,
  KeyIcon,
  TrashIcon,
  WarnTriangleIcon,
} from '../icons/GroveIcons';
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
  embedded?: boolean;
  onAutoSaved?: (label?: string) => void;
}

type GitSource = 'auto' | 'bundled' | 'system' | 'custom';

function normalizeCredentialHelper(raw: unknown): CredentialHelperInfo | null {
  if (!raw || typeof raw !== 'object') return null;
  const obj = raw as Record<string, unknown>;
  const nested =
    obj.helper && typeof obj.helper === 'object' ? (obj.helper as Record<string, unknown>) : null;
  const src = nested ?? obj;
  const helper =
    typeof src.Helper === 'string'
      ? src.Helper
      : typeof obj.helper === 'string'
        ? obj.helper
        : '';
  const defaultHelper = typeof src.DefaultHelper === 'string' ? src.DefaultHelper : helper;
  const osStoreDetected =
    typeof src.OSStoreDetected === 'boolean' ? src.OSStoreDetected : Boolean(helper);
  return { Helper: helper, DefaultHelper: defaultHelper, OSStoreDetected: osStoreDetected };
}

export function AuthSettingsView({
  onClose,
  embedded = false,
  onAutoSaved,
}: AuthSettingsViewProps) {
  const [fullConfig, setFullConfig] = useState<Record<string, unknown> | null>(null);
  const [configLoaded, setConfigLoaded] = useState(false);
  const [configError, setConfigError] = useState<string | null>(null);
  const [gitSource, setGitSource] = useState<GitSource>('auto');
  const [savedGitSource, setSavedGitSource] = useState<GitSource>('auto');
  const [customGitPath, setCustomGitPath] = useState('');
  const [toolchain, setToolchain] = useState<ToolchainInfo | null>(null);

  const [identity, setIdentity] = useState<GitIdentity>({ Name: '', Email: '' });
  const [savedIdentity, setSavedIdentity] = useState<GitIdentity>({ Name: '', Email: '' });
  const [credHelper, setCredHelper] = useState<CredentialHelperInfo | null>(null);
  const [credDrawerOpen, setCredDrawerOpen] = useState(false);
  const [credHost, setCredHost] = useState('github.com');
  const [credUser, setCredUser] = useState('');
  const [credSecret, setCredSecret] = useState('');

  const [sshKeys, setSshKeys] = useState<SSHKeyInfo[]>([]);
  const [sshGenOpen, setSshGenOpen] = useState(false);
  const [sshTestOpen, setSshTestOpen] = useState(false);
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
          Git?: { Source?: GitSource; GitPath?: string; CustomPath?: string };
        };
        GitSource?: GitSource;
        GitPath?: string;
        CustomGitPath?: string;
      }>('config.get'),
      rpc<GitIdentity | { identity?: GitIdentity }>('auth.identityGet'),
      rpc<
        CredentialHelperInfo | { helper?: CredentialHelperInfo | string | null; entries?: unknown[] }
      >('auth.credentialsList', {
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
      const custom =
        cfg?.Git?.GitPath ?? cfgRes.value.GitPath ?? cfg?.Git?.CustomPath ?? cfgRes.value.CustomGitPath;
      if (src) {
        setGitSource(src);
        setSavedGitSource(src);
      }
      if (custom !== undefined) setCustomGitPath(custom);
      setConfigLoaded(true);
      setConfigError(null);
    } else if (cfgRes.status === 'rejected') {
      setConfigLoaded(false);
      setConfigError(cfgRes.reason instanceof Error ? cfgRes.reason.message : String(cfgRes.reason));
    }
    if (idRes.status === 'fulfilled' && idRes.value) {
      const id =
        'identity' in idRes.value && idRes.value.identity
          ? idRes.value.identity
          : (idRes.value as GitIdentity);
      const nextId = { Name: id.Name ?? '', Email: id.Email ?? '' };
      setIdentity(nextId);
      setSavedIdentity(nextId);
      if (id.Email && !newKeyComment) setNewKeyComment(id.Email);
    }
    if (credRes.status === 'fulfilled' && credRes.value) {
      const normalized = normalizeCredentialHelper(credRes.value);
      if (normalized) setCredHelper(normalized);
    }
    if (sshRes.status === 'fulfilled' && sshRes.value) {
      const keys = Array.isArray(sshRes.value) ? sshRes.value : (sshRes.value.keys ?? []);
      setSshKeys(keys);
    }
  }

  useEffect(() => {
    void loadAll();
  }, []);

  async function saveToolchain(nextSource: GitSource, nextCustomPath: string) {
    if (!configLoaded) return;
    const prevSource = savedGitSource;
    setBusy('toolchain');
    try {
      const fresh = await rpc<{ config?: Record<string, unknown> }>('config.get');
      const base = fresh?.config ?? fullConfig ?? {};
      const prevGit =
        typeof base.Git === 'object' && base.Git !== null
          ? (base.Git as Record<string, unknown>)
          : {};
      const nextGit: Record<string, unknown> = {
        ...prevGit,
        Source: nextSource,
        GitPath: nextSource === 'custom' ? nextCustomPath.trim() : '',
      };
      delete nextGit.CustomPath;
      const nextCfg = {
        ...base,
        Git: nextGit,
      };
      const saved = await rpc<{ config?: Record<string, unknown> }>('config.save', {
        config: nextCfg,
        gitOnly: true,
      });
      if (saved?.config) setFullConfig(saved.config);
      setSavedGitSource(nextSource);
      onAutoSaved?.('Auto-saved');
      notify('info', 'Git toolchain settings saved');
      try {
        const tcRaw = await rpc<ToolchainInfo | { toolchain?: ToolchainInfo }>('auth.toolchainStatus');
        const tc =
          tcRaw && 'toolchain' in tcRaw && tcRaw.toolchain
            ? tcRaw.toolchain
            : (tcRaw as ToolchainInfo);
        setToolchain(tc);
      } catch (statusErr) {
        notify(
          'warn',
          'Git saved, but toolchain refresh failed',
          statusErr instanceof Error ? statusErr.message : String(statusErr),
        );
      }
    } catch (err) {
      setGitSource(prevSource);
      notify('error', 'Save toolchain failed', err instanceof Error ? err.message : String(err));
    } finally {
      setBusy(null);
    }
  }

  function handleSelectGitSource(src: GitSource) {
    if (!configLoaded || busy !== null) return;
    setGitSource(src);
    if (src !== 'custom') {
      void saveToolchain(src, '');
    }
  }

  async function saveIdentity() {
    setBusy('identity');
    try {
      const trimmed = { Name: identity.Name.trim(), Email: identity.Email.trim() };
      await rpc('auth.identitySet', {
        name: trimmed.Name,
        email: trimmed.Email,
      });
      setSavedIdentity(trimmed);
      onAutoSaved?.('Identity saved');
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
      setSshGenOpen(false);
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

  const identityDirty =
    identity.Name.trim() !== savedIdentity.Name.trim() ||
    identity.Email.trim() !== savedIdentity.Email.trim();

  const sections = (
    <>
      <p className="g-settings-scope-note">Applies to Git commands on this computer.</p>

      {/* Section 1: Git toolchain */}
      <section className="g-settings-section" aria-label="Git toolchain">
        <div className="g-settings-section-bar">
          <h2 className="g-section-heading">Git toolchain</h2>
          {busy === 'toolchain' ? (
            <span className="g-badge">Saving…</span>
          ) : null}
        </div>

        <div className="g-settings-surface">
          <div className="g-settings-row g-settings-row--responsive">
            <div style={{ minWidth: 0 }}>
              <div className="g-row-title">Git binary source</div>
              <div className="g-row-desc">
                Auto, Bundled, and System apply immediately when selected.
              </div>
            </div>
            <div className="g-segmented" role="radiogroup" aria-label="Git source">
              {(['auto', 'bundled', 'system', 'custom'] as const).map((src) => (
                <button
                  key={src}
                  type="button"
                  role="radio"
                  aria-checked={gitSource === src}
                  className={gitSource === src ? 'is-active' : ''}
                  disabled={!configLoaded || busy !== null}
                  onClick={() => handleSelectGitSource(src)}
                >
                  {src[0].toUpperCase() + src.slice(1)}
                </button>
              ))}
            </div>
          </div>

          {configError ? (
            <div className="g-settings-row" role="alert">
              <span style={{ fontSize: 11.5, color: 'var(--g-danger)' }}>
                Failed to load config: {configError}
              </span>
            </div>
          ) : null}

          {gitSource === 'custom' ? (
            <div className="g-settings-drawer">
              <label
                htmlFor="grove-custom-git-path"
                style={{ fontSize: 11.5, fontWeight: 500, color: 'var(--g-fg-2)' }}
              >
                Custom Git path
              </label>
              <div style={{ display: 'flex', gap: 8 }}>
                <input
                  id="grove-custom-git-path"
                  aria-label="Custom Git executable path"
                  className="g-input g-mono"
                  placeholder="/usr/local/bin/git"
                  disabled={!configLoaded || busy !== null}
                  value={customGitPath}
                  onChange={(e) => setCustomGitPath(e.target.value)}
                  onKeyDown={(e) => {
                    if (e.key === 'Enter' && configLoaded && busy === null && customGitPath.trim()) {
                      void saveToolchain('custom', customGitPath);
                    }
                  }}
                />
                <button
                  type="button"
                  className="g-btn-primary"
                  disabled={!configLoaded || busy !== null || !customGitPath.trim()}
                  onClick={() => void saveToolchain('custom', customGitPath)}
                >
                  Apply
                </button>
              </div>
            </div>
          ) : null}

          {toolchain ? (
            <div className="g-settings-row" style={{ flexWrap: 'wrap', gap: 6 }}>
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
            </div>
          ) : null}
        </div>
      </section>

      {/* Section 2: Global Git identity */}
      <section className="g-settings-section" aria-label="Global Git identity">
        <div className="g-settings-section-bar">
          <h2 className="g-section-heading">Global Git identity</h2>
        </div>

        <div className="g-settings-surface">
          <div className="g-settings-row g-settings-row--stack">
            <div className="g-settings-grid-2">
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
            <div
              style={{
                display: 'flex',
                alignItems: 'center',
                justifyContent: 'space-between',
                gap: 8,
                flexWrap: 'wrap',
              }}
            >
              <span style={{ fontSize: 11, color: 'var(--g-fg-2)' }}>
                {identityDirty ? 'Unsaved global Git identity' : 'No unsaved identity changes'}
              </span>
              <button
                type="button"
                className={identityDirty ? 'g-btn-primary' : 'g-btn-secondary'}
                disabled={busy !== null || !identityDirty}
                onClick={saveIdentity}
              >
                Save identity
              </button>
            </div>
          </div>
        </div>
      </section>

      {/* Section 3: HTTPS credentials (OS keychain) */}
      <section className="g-settings-section" aria-label="HTTPS credentials">
        <div className="g-settings-section-bar">
          <h2 className="g-section-heading">HTTPS credentials</h2>
        </div>

        <div className="g-settings-surface">
          <div className="g-settings-row g-settings-row--responsive">
            <div style={{ minWidth: 0 }}>
              <div style={{ display: 'flex', alignItems: 'center', gap: 8, flexWrap: 'wrap' }}>
                <span className="g-row-title">OS keychain</span>
                {credHelper ? (
                  <span className={credHelper.OSStoreDetected ? 'g-badge g-badge--add' : 'g-badge'}>
                    {credHelper.OSStoreDetected
                      ? `Keychain: ${credHelper.Helper || credHelper.DefaultHelper || 'detected'}`
                      : 'No helper configured'}
                  </span>
                ) : null}
              </div>
              <div className="g-row-desc">
                Tokens are written directly to the OS credential store and never persisted in plaintext config.
              </div>
            </div>
            <button
              type="button"
              className="g-btn-secondary"
              aria-expanded={credDrawerOpen}
              onClick={() => setCredDrawerOpen((v) => !v)}
            >
              {credDrawerOpen ? <ChevronDownIcon size={9} /> : <ChevronRightIcon size={9} />}
              <span>Manage credentials</span>
            </button>
          </div>

          {credDrawerOpen ? (
            <div className="g-settings-drawer">
              <div className="g-settings-grid-3">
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
            </div>
          ) : null}
        </div>
      </section>

      {/* Section 4: SSH keys (~/.ssh) */}
      <section className="g-settings-section" aria-label="SSH keys">
        <div className="g-settings-section-bar">
          <h2 className="g-section-heading">
            <span>SSH keys (~/.ssh)</span>
            <span className="g-badge g-nums">{sshKeys.length}</span>
          </h2>
          <div style={{ display: 'flex', alignItems: 'center', gap: 6 }}>
            <button
              type="button"
              className="g-btn-secondary"
              aria-expanded={sshGenOpen}
              onClick={() => setSshGenOpen((v) => !v)}
            >
              {sshGenOpen ? <ChevronDownIcon size={9} /> : <ChevronRightIcon size={9} />}
              <span>Generate Ed25519 key</span>
            </button>
            <button
              type="button"
              className="g-btn-secondary"
              aria-expanded={sshTestOpen}
              onClick={() => setSshTestOpen((v) => !v)}
            >
              {sshTestOpen ? <ChevronDownIcon size={9} /> : <ChevronRightIcon size={9} />}
              <span>Test SSH connection</span>
            </button>
          </div>
        </div>

        <div className="g-settings-surface">
          {sshKeys.length === 0 ? (
            <div className="g-settings-row">
              <span style={{ fontSize: 11.5, color: 'var(--g-fg-3)' }}>
                No SSH public keys found.
              </span>
            </div>
          ) : (
            sshKeys.map((k) => (
              <div key={k.PublicKeyPath} className="g-settings-row g-settings-row--interactive">
                <div style={{ minWidth: 0 }}>
                  <div style={{ display: 'flex', alignItems: 'center', gap: 6 }}>
                    <span className="g-mono" style={{ fontWeight: 600 }}>
                      {k.Name}
                    </span>
                    <span className="g-badge">{k.KeyType}</span>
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
                  Copy public key
                </button>
              </div>
            ))
          )}

          {sshGenOpen ? (
            <div className="g-settings-drawer">
              <span style={{ fontSize: 11.5, fontWeight: 500, color: 'var(--g-fg-2)' }}>
                Generate Ed25519 key
              </span>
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
            </div>
          ) : null}

          {sshTestOpen ? (
            <div className="g-settings-drawer">
              <span style={{ fontSize: 11.5, fontWeight: 500, color: 'var(--g-fg-2)' }}>
                Test SSH connection
              </span>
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
                <div className={sshTestResult.Authenticated ? 'g-callout-ok' : 'g-callout-warn'}>
                  {sshTestResult.Authenticated ? (
                    <CheckIcon size={12} />
                  ) : (
                    <WarnTriangleIcon size={12} />
                  )}
                  <span className="g-mono">
                    {sshTestResult.Output ||
                      (sshTestResult.Authenticated ? 'Authenticated' : 'Authentication failed')}
                  </span>
                </div>
              ) : null}
            </div>
          ) : null}
        </div>
      </section>
    </>
  );

  if (embedded) {
    return <div style={{ display: 'flex', flexDirection: 'column', gap: 16 }}>{sections}</div>;
  }

  return (
    <div className="g-settings-page">
      <div className="g-settings-container">
        <div className="g-settings-header">
          <div className="g-settings-title">
            <KeyIcon size={15} />
            <h1>Grove: Git &amp; Auth</h1>
          </div>
          {onClose ? (
            <button
              type="button"
              className="g-icon-btn"
              aria-label="Close Git & Auth"
              onClick={onClose}
            >
              <CloseIcon size={11} />
            </button>
          ) : null}
        </div>
        {sections}
      </div>
    </div>
  );
}
