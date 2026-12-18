import { useEffect, useMemo, useRef, useState } from 'react';
import {
  CheckIcon,
  ChevronDownIcon,
  ChevronRightIcon,
  CloseIcon,
  CopyIcon,
  FolderIcon,
  HostLinuxIcon,
  HostMacIcon,
  HostWindowsIcon,
  LinkIcon,
  MoreIcon,
  RemoteGlobeIcon,
  ShieldCheckIcon,
  TrashIcon,
  WarnTriangleIcon,
} from '../icons/GroveIcons';
import type {
  HostConfig,
  HostSnapshot,
  LocalInterface,
  PeerHostStatus,
  RemoteServerConfig,
  SSHBootstrapPlan,
  SSHProbeResult,
} from '../types';
import {
  confirmAction,
  copyText,
  isAbortError,
  notify,
  onHostMessage,
  pickWorkspaceFolders,
  rpc,
} from '../vscodeApi';

export interface RemoteReadinessSummary {
  localCount: number;
  remoteCount: number;
  onlineRemoteCount: number;
}

export interface RemoteSettingsViewProps {
  onClose?: () => void;
  embedded?: boolean;
  setupMode?: boolean;
  initialRoots?: string[];
  workspaceFolders?: string[];
  addRemoteSignal?: number;
  onAddRemoteConsumed?: () => void;
  hidePeerSharing?: boolean;
  onReadinessChange?: (ready: boolean) => void;
  onReadinessSummaryChange?: (summary: RemoteReadinessSummary) => void;
  onAutoSaved?: (label?: string) => void;
}

type AddMode = 'peer' | 'ssh';

const PEER_ROOTS_CAPTION =
  "Optional. Limit to one or more directories inside this computer's shared roots. Leave empty to include all shared roots.";
const SSH_ROOTS_CAPTION =
  "Optional. Add one or more remote directories to scan. Leave empty to reuse the server's config.toml or running daemon roots.";

function hasControlChar(value: string): boolean {
  for (let i = 0; i < value.length; i++) {
    const code = value.charCodeAt(i);
    if (code < 0x20 || code === 0x7f) {
      return true;
    }
  }
  return false;
}

/**
 * Splits comma/newline-separated remote directories without normalizing POSIX,
 * tilde (`~/`), or Windows drive/UNC paths.
 */
export function parseRemoteRoots(raw: string): string[] {
  const normalized = raw.replace(/\r\n/g, '\n').replace(/\n/g, ',');
  const out: string[] = [];
  for (const part of normalized.split(',')) {
    const trimmed = part.replace(/^ +| +$/g, '');
    if (!trimmed || out.includes(trimmed)) {
      continue;
    }
    out.push(trimmed);
  }
  return out;
}

export function collectRemoteRoots(roots: string[], draft: string): string[] {
  const out = [...roots];
  for (const dir of parseRemoteRoots(draft)) {
    if (!out.includes(dir)) {
      out.push(dir);
    }
  }
  return out;
}

export function validateRemoteRoots(roots: string[]): string | null {
  for (const dir of roots) {
    if (hasControlChar(dir)) {
      return 'Remote directories must not contain control characters';
    }
  }
  return null;
}

interface RemoteRootsEditorProps {
  roots: string[];
  draft: string;
  caption: string;
  disabled?: boolean;
  error?: string | null;
  onRootsChange: (next: string[]) => void;
  onDraftChange: (next: string) => void;
}

function RemoteRootsEditor({
  roots,
  draft,
  caption,
  disabled,
  error,
  onRootsChange,
  onDraftChange,
}: RemoteRootsEditorProps) {
  const commitDraft = () => {
    if (disabled) return;
    const parsed = parseRemoteRoots(draft);
    if (parsed.length === 0) return;
    if (validateRemoteRoots(parsed)) return;
    const next = [...roots];
    for (const dir of parsed) {
      if (!next.includes(dir)) {
        next.push(dir);
      }
    }
    onRootsChange(next);
    onDraftChange('');
  };

  return (
    <div style={{ display: 'flex', flexDirection: 'column', gap: 6 }}>
      <span style={{ fontSize: 11.5, fontWeight: 500, color: 'var(--g-fg-2)' }}>
        Remote Directories (optional)
      </span>
      {roots.length > 0 ? (
        <div style={{ display: 'flex', flexDirection: 'column' }}>
          {roots.map((dir) => (
            <div key={dir} className="g-settings-list-row">
              <span className="g-mono g-truncate" style={{ fontSize: 11.5 }}>
                {dir}
              </span>
              <button
                type="button"
                className="g-btn-secondary"
                aria-label={`Remove remote directory ${dir}`}
                disabled={disabled}
                onClick={() => onRootsChange(roots.filter((r) => r !== dir))}
              >
                Remove
              </button>
            </div>
          ))}
        </div>
      ) : null}
      <div style={{ display: 'flex', gap: 8 }}>
        <input
          aria-label="Remote Directory"
          className="g-input g-mono"
          placeholder="e.g. ~/work, /srv/repos, or D:\work"
          value={draft}
          disabled={disabled}
          onChange={(e) => onDraftChange(e.target.value)}
          onKeyDown={(e) => {
            if (e.key === 'Enter') {
              e.preventDefault();
              commitDraft();
            }
          }}
        />
        <button
          type="button"
          className="g-btn-secondary"
          aria-label="Add remote directory"
          disabled={disabled || !draft.trim()}
          onClick={commitDraft}
        >
          + Add
        </button>
      </div>
      {error ? (
        <div className="g-callout-warn" role="alert">
          <WarnTriangleIcon size={12} />
          <span>{error}</span>
        </div>
      ) : null}
      <span style={{ fontSize: 11, color: 'var(--g-fg-3)' }}>{caption}</span>
    </div>
  );
}

export interface ParsedInvitePreview {
  address: string;
  fingerprint: string;
  valid: boolean;
  error?: string;
}

export function parseGrovePairUri(raw: string): ParsedInvitePreview | null {
  const trimmed = raw.trim();
  if (!trimmed) return null;
  if (!trimmed.startsWith('grove-pair://')) {
    return { address: '', fingerprint: '', valid: false, error: 'Invite must start with grove-pair://' };
  }
  try {
    const normalized = `http://${trimmed.slice('grove-pair://'.length)}`;
    const parsed = new URL(normalized);
    const fp = parsed.searchParams.get('fp') ?? '';
    const secret = parsed.searchParams.get('s') ?? '';
    if (!parsed.host || !fp || !secret) {
      return {
        address: parsed.host,
        fingerprint: fp,
        valid: false,
        error: 'Invite is missing host, fingerprint (fp), or secret (s)',
      };
    }
    return {
      address: parsed.host,
      fingerprint: fp,
      valid: true,
    };
  } catch {
    return { address: '', fingerprint: '', valid: false, error: 'Malformed grove-pair:// URI' };
  }
}

function isWildcardBind(addr: string): boolean {
  const t = addr.trim();
  return (
    t === '0.0.0.0' ||
    t.startsWith('0.0.0.0:') ||
    t === '::' ||
    t === '[::]' ||
    t.startsWith('[::]:')
  );
}

function addrMatchesIp(entry: string, ip: string): boolean {
  const trimmed = entry.trim();
  if (trimmed === ip || trimmed === `[${ip}]`) return true;
  if (trimmed.startsWith(`${ip}:`)) return true;
  if (trimmed.startsWith(`[${ip}]:`)) return true;
  return false;
}

function shortFingerprint(fp?: string): string {
  if (!fp) return '—';
  const clean = fp.startsWith('sha256:') ? fp.slice('sha256:'.length) : fp;
  if (clean.length <= 14) return fp;
  return `sha256:${clean.slice(0, 6)}…${clean.slice(-6)}`;
}

function formatCountdown(expiresAt?: string, nowMs = Date.now()): string | null {
  if (!expiresAt) return null;
  const target = Date.parse(expiresAt);
  if (!Number.isFinite(target)) return null;
  const remSec = Math.max(0, Math.ceil((target - nowMs) / 1000));
  const mins = Math.floor(remSec / 60);
  const secs = remSec % 60;
  return `${String(mins).padStart(2, '0')}:${String(secs).padStart(2, '0')}`;
}

function formatIfaceKind(kind: LocalInterface['kind']): string {
  switch (kind) {
    case 'tailscale':
      return 'Tailscale';
    case 'lan':
      return 'LAN';
    case 'loopback':
      return 'Loopback';
    default:
      return 'Other';
  }
}

function HostOsIcon({ os, kind }: { os?: string; kind?: string }) {
  const low = (os || '').toLowerCase();
  if (kind === 'ssh' || low === 'linux') return <HostLinuxIcon size={13} />;
  if (low === 'windows') return <HostWindowsIcon size={13} />;
  return <HostMacIcon size={13} />;
}

function statusBadgeClass(status: HostSnapshot['status']): string {
  switch (status) {
    case 'online':
      return 'g-badge g-badge--add';
    case 'connecting':
    case 'bootstrapping':
    case 'reconnecting':
      return 'g-badge g-badge--mod';
    case 'error':
      return 'g-badge g-badge--del';
    default:
      return 'g-badge';
  }
}

function normalizeServerConfig(cfg: RemoteServerConfig): RemoteServerConfig {
  return {
    ...cfg,
    listenAddrs: Array.isArray(cfg.listenAddrs) ? cfg.listenAddrs : [],
  };
}

export function RemoteSettingsView({
  onClose,
  embedded = false,
  setupMode = false,
  initialRoots,
  workspaceFolders = [],
  addRemoteSignal = 0,
  onAddRemoteConsumed,
  hidePeerSharing = false,
  onReadinessChange,
  onReadinessSummaryChange,
  onAutoSaved,
}: RemoteSettingsViewProps) {
  const [localRoots, setLocalRoots] = useState<string[]>(() =>
    Array.isArray(initialRoots) ? initialRoots : [],
  );
  const [rootsLoaded, setRootsLoaded] = useState<boolean>(() => Array.isArray(initialRoots));
  const [rootsError, setRootsError] = useState<string | null>(null);
  const [manualLocalRoot, setManualLocalRoot] = useState('');
  const [manualPathOpen, setManualPathOpen] = useState(false);
  const [openHostMenuId, setOpenHostMenuId] = useState<string | null>(null);
  const [serverStatus, setServerStatus] = useState<PeerHostStatus | null>(null);
  const [serverConfig, setServerConfig] = useState<RemoteServerConfig>({
    enabled: false,
    port: 29418,
    listenAddrs: [],
  });
  const [portInput, setPortInput] = useState('29418');
  const [interfaces, setInterfaces] = useState<LocalInterface[]>([]);
  const [manualAddr, setManualAddr] = useState('');
  const [inviteAddr, setInviteAddr] = useState('');
  const [nowMs, setNowMs] = useState(() => Date.now());
  const [networkOpen, setNetworkOpen] = useState(false);
  const [pairedDevicesOpen, setPairedDevicesOpen] = useState(false);

  const [hosts, setHosts] = useState<HostSnapshot[]>([]);
  const [addOpen, setAddOpen] = useState(addRemoteSignal > 0);
  const [addMode, setAddMode] = useState<AddMode>('peer');
  const [editingHostId, setEditingHostId] = useState<string | null>(null);

  // Peer state (pairing + editing existing Peer)
  const [inviteInput, setInviteInput] = useState('');
  const [peerDisplayName, setPeerDisplayName] = useState('');
  const [peerRoots, setPeerRoots] = useState<string[]>([]);
  const [peerRootDraft, setPeerRootDraft] = useState('');

  // SSH state (add + edit)
  const [sshName, setSshName] = useState('');
  const [sshTarget, setSshTarget] = useState('');
  const [sshRoots, setSshRoots] = useState<string[]>([]);
  const [sshRootDraft, setSshRootDraft] = useState('');
  const [sshAdvancedOpen, setSshAdvancedOpen] = useState(false);
  const [sshRemoteBin, setSshRemoteBin] = useState('');
  const [sshUploadSource, setSshUploadSource] = useState('');
  const [probeResult, setProbeResult] = useState<{
    probe: SSHProbeResult;
    plan: SSHBootstrapPlan;
  } | null>(null);

  const [busy, setBusy] = useState<string | null>(null);
  const probeSeqRef = useRef(0);
  const probeAbortRef = useRef<AbortController | null>(null);
  const rootsSeqRef = useRef(0);
  const lastConsumedSignalRef = useRef(addRemoteSignal > 0 ? addRemoteSignal : 0);
  const inviteInputRef = useRef<HTMLInputElement | null>(null);
  const sshTargetInputRef = useRef<HTMLInputElement | null>(null);
  const manualPathInputRef = useRef<HTMLInputElement | null>(null);

  function invalidateProbe() {
    probeSeqRef.current += 1;
    probeAbortRef.current?.abort();
    probeAbortRef.current = null;
    setProbeResult(null);
    setBusy((cur) => (cur === 'probe-ssh' ? null : cur));
  }

  const loadLocalRoots = async () => {
    const seq = ++rootsSeqRef.current;
    try {
      const cfgRes = await rpc<{ config?: { Roots?: string[] }; roots?: string[] }>('config.get');
      if (seq !== rootsSeqRef.current) return;
      const incoming = Array.isArray(cfgRes?.roots)
        ? cfgRes.roots
        : Array.isArray(cfgRes?.config?.Roots)
          ? cfgRes.config.Roots
          : null;
      if (incoming) {
        setLocalRoots(incoming);
      }
      setRootsLoaded(true);
      setRootsError(null);
    } catch (err) {
      if (seq !== rootsSeqRef.current) return;
      setRootsError(err instanceof Error ? err.message : String(err));
    }
  };

  const loadAll = async () => {
    void loadLocalRoots();

    const [srvRes, hostsRes] = await Promise.allSettled([
      rpc<{
        status?: PeerHostStatus;
        interfaces?: LocalInterface[];
        config?: RemoteServerConfig;
      }>('remote.serverStatus'),
      rpc<{ hosts?: HostSnapshot[] }>('remote.listHosts'),
    ]);

    if (srvRes.status === 'fulfilled' && srvRes.value) {
      if (srvRes.value.status) setServerStatus(srvRes.value.status);
      if (Array.isArray(srvRes.value.interfaces)) setInterfaces(srvRes.value.interfaces);
      if (srvRes.value.config) {
        setServerConfig(normalizeServerConfig(srvRes.value.config));
        setPortInput(String(srvRes.value.config.port || 29418));
      }
    }
    if (hostsRes.status === 'fulfilled' && Array.isArray(hostsRes.value?.hosts)) {
      setHosts(hostsRes.value.hosts);
    }
  };

  useEffect(() => {
    if (Array.isArray(initialRoots)) {
      rootsSeqRef.current += 1;
      setLocalRoots(initialRoots);
      setRootsLoaded(true);
      setRootsError(null);
    }
  }, [initialRoots]);

  useEffect(() => {
    if (addRemoteSignal > 0 && addRemoteSignal !== lastConsumedSignalRef.current) {
      lastConsumedSignalRef.current = addRemoteSignal;
      resetHostForm();
      setAddMode('peer');
      setAddOpen(true);
      onAddRemoteConsumed?.();
    } else if (addRemoteSignal > 0 && lastConsumedSignalRef.current === addRemoteSignal) {
      onAddRemoteConsumed?.();
    }
  }, [addRemoteSignal, onAddRemoteConsumed]);

  useEffect(() => {
    if (!addOpen || editingHostId) return;
    const focusTimer = setTimeout(() => {
      if (addMode === 'peer') {
        inviteInputRef.current?.focus();
      } else {
        sshTargetInputRef.current?.focus();
      }
    }, 0);
    return () => clearTimeout(focusTimer);
  }, [addOpen, addMode, editingHostId]);

  useEffect(() => {
    if (!manualPathOpen) return;
    const focusTimer = setTimeout(() => manualPathInputRef.current?.focus(), 0);
    return () => clearTimeout(focusTimer);
  }, [manualPathOpen]);

  useEffect(() => {
    if (!openHostMenuId) return;
    const closeMenu = () => setOpenHostMenuId(null);
    window.addEventListener('click', closeMenu);
    return () => window.removeEventListener('click', closeMenu);
  }, [openHostMenuId]);

  useEffect(() => {
    void loadAll();
    const unsubscribe = onHostMessage((msg) => {
      if (msg.type === 'hostsChanged') {
        setHosts(Array.isArray(msg.hosts) ? msg.hosts : []);
      } else if (msg.type === 'peerServerChanged') {
        setServerStatus(msg.status);
      } else if (
        (msg.type === 'onboardingStateChanged' || msg.type === 'settingsNavigate') &&
        Array.isArray(msg.roots)
      ) {
        rootsSeqRef.current += 1;
        setLocalRoots(msg.roots);
        setRootsLoaded(true);
        setRootsError(null);
      }
    });
    return () => {
      probeSeqRef.current += 1;
      probeAbortRef.current?.abort();
      probeAbortRef.current = null;
      unsubscribe();
    };
  }, []);

  // Live 1s countdown ticker while pairing window is active
  const pairingActive = Boolean(serverStatus?.pairing?.active && serverStatus.pairing.expiresAt);
  useEffect(() => {
    if (!pairingActive) return;
    setNowMs(Date.now());
    const timer = setInterval(() => setNowMs(Date.now()), 1000);
    return () => clearInterval(timer);
  }, [pairingActive]);

  const parsedInvite = useMemo(() => parseGrovePairUri(inviteInput), [inviteInput]);
  const remoteHosts = useMemo(() => hosts.filter((h) => !h.isLocal), [hosts]);
  const onlineRemoteCount = useMemo(
    () => remoteHosts.filter((h) => h.status === 'online').length,
    [remoteHosts],
  );
  const unaddedVSCodeFolders = useMemo(
    () => workspaceFolders.filter((folder) => folder && !localRoots.includes(folder)),
    [workspaceFolders, localRoots],
  );

  useEffect(() => {
    onReadinessChange?.(localRoots.length > 0 || remoteHosts.length > 0);
    onReadinessSummaryChange?.({
      localCount: localRoots.length,
      remoteCount: remoteHosts.length,
      onlineRemoteCount,
    });
  }, [
    localRoots.length,
    remoteHosts.length,
    onlineRemoteCount,
    onReadinessChange,
    onReadinessSummaryChange,
  ]);

  async function mutateLocalRoots(
    delta: { add?: string[]; remove?: string[] },
    fallbackNext: string[],
    successMessage?: string,
  ): Promise<boolean> {
    if (rootsError && !rootsLoaded) {
      notify('error', 'Workspace folder list is out of sync', 'Retry loading before saving.');
      return false;
    }
    setBusy('save-roots');
    const seq = ++rootsSeqRef.current;
    try {
      const res = await rpc<{ config?: { Roots?: string[] }; roots?: string[] }>(
        'workspace.setRoots',
        delta,
      );
      if (seq === rootsSeqRef.current) {
        const authoritative = Array.isArray(res?.roots)
          ? res.roots
          : Array.isArray(res?.config?.Roots)
            ? res.config.Roots
            : fallbackNext;
        setLocalRoots(authoritative);
        setRootsLoaded(true);
        setRootsError(null);
      }
      onAutoSaved?.('Auto-saved');
      if (successMessage) {
        notify('info', successMessage);
      }
      return true;
    } catch (err) {
      notify(
        'error',
        'Failed to update workspace folders',
        err instanceof Error ? err.message : String(err),
      );
      return false;
    } finally {
      setBusy(null);
    }
  }

  async function handleChooseFolders() {
    setBusy('pick-roots');
    try {
      const picked = await pickWorkspaceFolders();
      const additions = picked.filter((p) => Boolean(p) && !localRoots.includes(p));
      if (additions.length === 0) return;
      await mutateLocalRoots(
        { add: additions },
        [...localRoots, ...additions],
        additions.length === 1 ? 'Added workspace folder' : `Added ${additions.length} workspace folders`,
      );
    } finally {
      setBusy((cur) => (cur === 'pick-roots' ? null : cur));
    }
  }

  async function handleAddManualRoot() {
    const trimmed = manualLocalRoot.trim();
    if (!trimmed) return;
    if (localRoots.includes(trimmed)) {
      setManualLocalRoot('');
      setManualPathOpen(false);
      return;
    }
    const ok = await mutateLocalRoots(
      { add: [trimmed] },
      [...localRoots, trimmed],
      'Added workspace folder',
    );
    if (ok) {
      setManualLocalRoot('');
      setManualPathOpen(false);
    }
  }

  async function handleAddCurrentVSCodeFolders() {
    if (unaddedVSCodeFolders.length === 0) return;
    const count = unaddedVSCodeFolders.length;
    await mutateLocalRoots(
      { add: unaddedVSCodeFolders },
      [...localRoots, ...unaddedVSCodeFolders],
      count === 1 ? 'Added current VS Code folder' : `Added ${count} VS Code folders`,
    );
  }

  async function handleRemoveLocalRoot(root: string) {
    await mutateLocalRoots(
      { remove: [root] },
      localRoots.filter((r) => r !== root),
      'Removed workspace folder',
    );
  }
  const editingHost = useMemo(
    () => (editingHostId ? remoteHosts.find((h) => h.meta.id === editingHostId) ?? null : null),
    [editingHostId, remoteHosts],
  );
  const peerRootsError = useMemo(
    () => validateRemoteRoots(collectRemoteRoots(peerRoots, peerRootDraft)),
    [peerRoots, peerRootDraft],
  );
  const sshRootsError = useMemo(
    () => validateRemoteRoots(collectRemoteRoots(sshRoots, sshRootDraft)),
    [sshRoots, sshRootDraft],
  );
  const hasWildcardWarning = useMemo(
    () =>
      isWildcardBind(manualAddr) ||
      serverConfig.listenAddrs.some((a) => isWildcardBind(a)),
    [manualAddr, serverConfig.listenAddrs],
  );
  const sshTargetError =
    sshTarget.trim().startsWith('-') ? 'SSH target must not start with "-"' : '';

  const activeClientMap = useMemo(() => {
    const map = new Map<string, { remoteIp: string; connCount: number }>();
    for (const c of serverStatus?.activeClients ?? []) {
      map.set(c.fingerprint, { remoteIp: c.remoteIp, connCount: c.connCount });
    }
    return map;
  }, [serverStatus?.activeClients]);

  const bindStatusByAddr = useMemo(() => {
    const map = new Map<string, { active: boolean; error?: string }>();
    for (const b of serverStatus?.bindStatuses ?? []) {
      map.set(b.address, { active: b.active, error: b.error });
    }
    return map;
  }, [serverStatus?.bindStatuses]);

  async function toggleServer() {
    setBusy('toggle-server');
    try {
      const nextEnabled = !serverConfig.enabled;
      const res = await rpc<{ status?: PeerHostStatus; config?: RemoteServerConfig }>(
        'remote.toggleServer',
        { enabled: nextEnabled },
      );
      if (res?.status) setServerStatus(res.status);
      if (res?.config) {
        setServerConfig(normalizeServerConfig(res.config));
        setPortInput(String(res.config.port || 29418));
      }
      onAutoSaved?.('Auto-saved');
      notify('info', nextEnabled ? 'Remote access enabled' : 'Remote access disabled');
    } catch (err) {
      notify('error', 'Failed to toggle remote access', err instanceof Error ? err.message : String(err));
    } finally {
      setBusy(null);
    }
  }

  async function saveServerConfig(nextPort: number, nextAddrs: string[]): Promise<boolean> {
    setBusy('save-server');
    try {
      const res = await rpc<{ status?: PeerHostStatus; config?: RemoteServerConfig }>(
        'remote.saveServer',
        { port: nextPort, listenAddrs: nextAddrs },
      );
      if (res?.status) setServerStatus(res.status);
      if (res?.config) {
        setServerConfig(normalizeServerConfig(res.config));
        setPortInput(String(res.config.port || 29418));
      }
      onAutoSaved?.('Auto-saved');
      return true;
    } catch (err) {
      notify('error', 'Failed to update remote server', err instanceof Error ? err.message : String(err));
      return false;
    } finally {
      setBusy(null);
    }
  }

  async function applyPort() {
    const parsed = Number.parseInt(portInput, 10);
    if (!Number.isFinite(parsed) || parsed < 1 || parsed > 65535) {
      notify('warn', 'Port must be between 1 and 65535');
      return;
    }
    const ok = await saveServerConfig(parsed, serverConfig.listenAddrs);
    if (ok) {
      notify('info', `Remote server port set to ${parsed}`);
    }
  }

  async function toggleInterfaceIp(ip: string) {
    const exists = serverConfig.listenAddrs.some((a) => addrMatchesIp(a, ip));
    const nextAddrs = exists
      ? serverConfig.listenAddrs.filter((a) => !addrMatchesIp(a, ip))
      : [...serverConfig.listenAddrs, ip];
    await saveServerConfig(serverConfig.port || 29418, nextAddrs);
  }

  async function addManualAddress() {
    const trimmed = manualAddr.trim();
    if (!trimmed) return;
    if (serverConfig.listenAddrs.includes(trimmed)) {
      setManualAddr('');
      return;
    }
    const nextAddrs = [...serverConfig.listenAddrs, trimmed];
    setManualAddr('');
    await saveServerConfig(serverConfig.port || 29418, nextAddrs);
  }

  async function removeListenAddress(addr: string) {
    const nextAddrs = serverConfig.listenAddrs.filter((a) => a !== addr);
    await saveServerConfig(serverConfig.port || 29418, nextAddrs);
  }

  async function rescanInterfaces() {
    setBusy('rescan');
    try {
      const res = await rpc<{ interfaces?: LocalInterface[] }>('remote.rescanInterfaces');
      if (Array.isArray(res?.interfaces)) {
        setInterfaces(res.interfaces);
      }
    } catch (err) {
      notify('error', 'Rescan interfaces failed', err instanceof Error ? err.message : String(err));
    } finally {
      setBusy(null);
    }
  }

  async function generateInvite() {
    setBusy('invite');
    try {
      const res = await rpc<{ status?: PeerHostStatus }>('remote.generatePairingInvite', {
        address: inviteAddr,
        ttlSec: 120,
      });
      if (res?.status) setServerStatus(res.status);
    } catch (err) {
      notify('error', 'Generate pairing invite failed', err instanceof Error ? err.message : String(err));
    } finally {
      setBusy(null);
    }
  }

  async function cancelInvite() {
    setBusy('cancel-invite');
    try {
      const res = await rpc<{ status?: PeerHostStatus }>('remote.cancelPairingInvite');
      if (res?.status) setServerStatus(res.status);
    } catch (err) {
      notify('error', 'Cancel invite failed', err instanceof Error ? err.message : String(err));
    } finally {
      setBusy(null);
    }
  }

  async function revokeClient(fingerprint: string, name: string) {
    const ok = await confirmAction(
      `Revoke paired device "${name || shortFingerprint(fingerprint)}"?`,
      'Revoke Device',
      'Active sessions from this device will be disconnected immediately.',
    );
    if (!ok) return;
    setBusy(`revoke:${fingerprint}`);
    try {
      const res = await rpc<{ status?: PeerHostStatus }>('remote.revokeClient', { fingerprint });
      if (res?.status) setServerStatus(res.status);
      notify('info', `Revoked ${name || shortFingerprint(fingerprint)}`);
    } catch (err) {
      notify('error', 'Revoke failed', err instanceof Error ? err.message : String(err));
    } finally {
      setBusy(null);
    }
  }

  function resetHostForm() {
    setEditingHostId(null);
    setInviteInput('');
    setPeerDisplayName('');
    setPeerRoots([]);
    setPeerRootDraft('');
    setSshName('');
    setSshTarget('');
    setSshRoots([]);
    setSshRootDraft('');
    setSshRemoteBin('');
    setSshUploadSource('');
    setSshAdvancedOpen(false);
    invalidateProbe();
  }

  function openAddForm() {
    resetHostForm();
    setAddMode('peer');
    setAddOpen(true);
  }

  function openEditHost(host: HostSnapshot) {
    resetHostForm();
    setEditingHostId(host.meta.id);
    if (host.meta.kind === 'peer') {
      setAddMode('peer');
      setPeerDisplayName(host.config?.name || host.meta.name || '');
      setPeerRoots([...(host.config?.roots ?? [])]);
    } else {
      setAddMode('ssh');
      setSshName(host.config?.name || host.meta.name || '');
      setSshTarget(host.config?.sshTarget || host.meta.address || '');
      setSshRoots([...(host.config?.roots ?? [])]);
      setSshRemoteBin(host.config?.remoteBin || '');
      setSshUploadSource(host.config?.uploadSource || '');
      setSshAdvancedOpen(Boolean(host.config?.remoteBin || host.config?.uploadSource));
    }
    setAddOpen(true);
  }

  async function pairPeer() {
    if (!parsedInvite?.valid || peerRootsError) return;
    const roots = collectRemoteRoots(peerRoots, peerRootDraft);
    setBusy('pair-peer');
    try {
      const res = await rpc<{ hosts?: HostSnapshot[] }>('remote.pairPeer', {
        inviteUri: inviteInput.trim(),
        displayName: peerDisplayName.trim(),
        roots,
      });
      if (Array.isArray(res?.hosts)) setHosts(res.hosts);
      resetHostForm();
      setAddOpen(false);
      onAutoSaved?.('Paired & saved');
      notify('info', 'Paired remote computer successfully');
    } catch (err) {
      notify('error', 'Pairing failed', err instanceof Error ? err.message : String(err));
    } finally {
      setBusy(null);
    }
  }

  async function saveEditedPeer() {
    if (!editingHost || peerRootsError) return;
    const roots = collectRemoteRoots(peerRoots, peerRootDraft);
    setBusy('save-peer');
    try {
      const hostPayload: HostConfig = {
        id: editingHost.meta.id,
        name: peerDisplayName.trim() || editingHost.meta.name || editingHost.meta.id,
        kind: 'peer',
        enabled: editingHost.config?.enabled ?? editingHost.status !== 'offline',
        address: editingHost.config?.address || editingHost.meta.address || '',
        certFingerprint: editingHost.config?.certFingerprint,
        roots,
      };
      const res = await rpc<{ hosts?: HostSnapshot[] }>('remote.saveHost', {
        host: hostPayload,
      });
      if (Array.isArray(res?.hosts)) setHosts(res.hosts);
      resetHostForm();
      setAddOpen(false);
      onAutoSaved?.('Auto-saved');
      notify('info', `Updated ${hostPayload.name}`);
    } catch (err) {
      notify('error', 'Update Peer host failed', err instanceof Error ? err.message : String(err));
    } finally {
      setBusy(null);
    }
  }

  function buildSshHostConfig(): HostConfig {
    const roots = collectRemoteRoots(sshRoots, sshRootDraft);
    return {
      id: editingHost?.meta.kind === 'ssh' ? editingHost.meta.id : '',
      name: sshName.trim() || sshTarget.trim(),
      kind: 'ssh',
      enabled: editingHost?.meta.kind === 'ssh' ? (editingHost.config?.enabled ?? true) : true,
      sshTarget: sshTarget.trim(),
      roots,
      allowAutoStart:
        editingHost?.meta.kind === 'ssh' ? editingHost.config?.allowAutoStart : undefined,
      remoteBin: sshRemoteBin.trim() || undefined,
      uploadSource: sshUploadSource.trim() || undefined,
    };
  }

  async function probeSsh() {
    if (!sshTarget.trim() || sshTargetError || sshRootsError) return;
    const seq = ++probeSeqRef.current;
    probeAbortRef.current?.abort();
    const ctrl = new AbortController();
    probeAbortRef.current = ctrl;
    setBusy('probe-ssh');
    setProbeResult(null);
    try {
      const res = await rpc<{ probe: SSHProbeResult; plan: SSHBootstrapPlan }>(
        'remote.probeSSH',
        { host: buildSshHostConfig() },
        ctrl.signal,
      );
      if (seq !== probeSeqRef.current || ctrl.signal.aborted) return;
      if (res?.probe && res?.plan) {
        setProbeResult(res);
      }
    } catch (err) {
      if (seq !== probeSeqRef.current || ctrl.signal.aborted || isAbortError(err)) return;
      notify('error', 'SSH probe failed', err instanceof Error ? err.message : String(err));
    } finally {
      if (probeAbortRef.current === ctrl) {
        probeAbortRef.current = null;
      }
      if (seq === probeSeqRef.current) {
        setBusy((cur) => (cur === 'probe-ssh' ? null : cur));
      }
    }
  }

  async function saveSshHost() {
    if (!sshTarget.trim() || sshTargetError || sshRootsError) return;
    setBusy('save-ssh');
    try {
      const wasEditing = editingHost?.meta.kind === 'ssh';
      const res = await rpc<{ hosts?: HostSnapshot[] }>('remote.saveHost', {
        host: buildSshHostConfig(),
      });
      if (Array.isArray(res?.hosts)) setHosts(res.hosts);
      resetHostForm();
      setAddOpen(false);
      onAutoSaved?.('Auto-saved');
      notify('info', wasEditing ? 'Updated Linux SSH host' : 'Saved Linux SSH host');
    } catch (err) {
      notify('error', 'Save SSH host failed', err instanceof Error ? err.message : String(err));
    } finally {
      setBusy(null);
    }
  }

  async function toggleHostEnabled(host: HostSnapshot) {
    const nextEnabled = !(host.config?.enabled ?? host.status !== 'offline');
    setBusy(`toggle:${host.meta.id}`);
    try {
      const res = await rpc<{ hosts?: HostSnapshot[] }>('remote.toggleHost', {
        hostId: host.meta.id,
        enabled: nextEnabled,
      });
      if (Array.isArray(res?.hosts)) setHosts(res.hosts);
      onAutoSaved?.('Auto-saved');
    } catch (err) {
      notify('error', 'Toggle host failed', err instanceof Error ? err.message : String(err));
    } finally {
      setBusy(null);
    }
  }

  async function runHostAction(
    hostId: string,
    method: 'remote.reconnectHost' | 'remote.disconnectHost' | 'remote.upgradeHost',
    label: string,
  ) {
    setBusy(`${method}:${hostId}`);
    try {
      await rpc(method, { hostId });
      notify('info', `${label} requested`);
    } catch (err) {
      notify('error', `${label} failed`, err instanceof Error ? err.message : String(err));
    } finally {
      setBusy(null);
    }
  }

  async function removeHost(host: HostSnapshot) {
    const ok = await confirmAction(
      `Remove remote computer "${host.meta.name}"?`,
      'Remove Computer',
      'The host will be disconnected and removed from config.toml.',
    );
    if (!ok) return;
    setBusy(`remove:${host.meta.id}`);
    try {
      const res = await rpc<{ hosts?: HostSnapshot[] }>('remote.removeHost', {
        hostId: host.meta.id,
      });
      if (Array.isArray(res?.hosts)) setHosts(res.hosts);
      onAutoSaved?.('Auto-saved');
      notify('info', `Removed ${host.meta.name}`);
    } catch (err) {
      notify('error', 'Remove host failed', err instanceof Error ? err.message : String(err));
    } finally {
      setBusy(null);
    }
  }

  const countdown = formatCountdown(serverStatus?.pairing?.expiresAt, nowMs);
  const activeCount = serverStatus?.activeClients?.length ?? 0;
  const trustedCount = serverStatus?.trustedClients?.length ?? 0;
  const manualOnlyAddrs = serverConfig.listenAddrs.filter(
    (a) => !interfaces.some((iface) => addrMatchesIp(a, iface.ip)),
  );
  const activeBinds = (serverStatus?.bindStatuses ?? [])
    .filter((b) => b.active)
    .map((b) => b.address);
  const listenSummary =
    activeBinds.length > 0
      ? activeBinds.join(', ')
      : serverConfig.listenAddrs.length > 0
        ? serverConfig.listenAddrs
            .map((a) => (a.includes(':') ? a : `${a}:${serverConfig.port || 29418}`))
            .join(', ')
        : `Port ${serverConfig.port || 29418}`;

  const vscodeFolderCount = unaddedVSCodeFolders.length;
  const useVSCodeLabel =
    vscodeFolderCount === 1
      ? 'Use VS Code folder'
      : `Use ${vscodeFolderCount} VS Code folders`;

  const hostFormDrawer = addOpen ? (
    <div
      className="g-settings-drawer"
      onKeyDown={(e) => {
        if (e.key === 'Escape') {
          e.stopPropagation();
          resetHostForm();
          setAddOpen(false);
        }
      }}
    >
      {editingHost ? (
        <div
          style={{
            display: 'flex',
            alignItems: 'center',
            justifyContent: 'space-between',
            gap: 8,
            flexWrap: 'wrap',
          }}
        >
          <strong style={{ fontSize: 12.5 }}>
            Edit {editingHost.meta.kind === 'peer' ? 'Grove Peer' : 'Linux Server (SSH)'}:{' '}
            {editingHost.meta.name}
          </strong>
          <span className="g-badge g-mono">
            {editingHost.meta.address || editingHost.config?.sshTarget || editingHost.meta.id}
          </span>
        </div>
      ) : (
        <div className="g-segmented" role="tablist" aria-label="Remote connection type">
          <button
            type="button"
            role="tab"
            aria-selected={addMode === 'peer'}
            className={addMode === 'peer' ? 'is-active' : ''}
            onClick={() => {
              if (addMode !== 'peer') invalidateProbe();
              setAddMode('peer');
            }}
          >
            Grove Peer (macOS / Windows)
          </button>
          <button
            type="button"
            role="tab"
            aria-selected={addMode === 'ssh'}
            className={addMode === 'ssh' ? 'is-active' : ''}
            onClick={() => setAddMode('ssh')}
          >
            Linux Server (SSH)
          </button>
        </div>
      )}

      {addMode === 'peer' ? (
        <div style={{ display: 'flex', flexDirection: 'column', gap: 8 }}>
          {!editingHost ? (
            <>
              <input
                ref={inviteInputRef}
                aria-label="Pairing Invite URI"
                className="g-input g-mono"
                placeholder="Paste grove-pair://… invite string from the other computer"
                value={inviteInput}
                onChange={(e) => setInviteInput(e.target.value)}
              />
              {parsedInvite ? (
                parsedInvite.valid ? (
                  <div
                    style={{
                      display: 'flex',
                      flexWrap: 'wrap',
                      alignItems: 'center',
                      gap: 8,
                      fontSize: 11.5,
                      color: 'var(--g-fg-2)',
                    }}
                  >
                    <CheckIcon size={12} />
                    <span>
                      Address: <code className="g-mono">{parsedInvite.address}</code>
                    </span>
                    <span>
                      Fingerprint:{' '}
                      <code className="g-mono">
                        {shortFingerprint(parsedInvite.fingerprint)}
                      </code>
                    </span>
                  </div>
                ) : (
                  <div className="g-callout-warn" role="alert">
                    <WarnTriangleIcon size={12} />
                    <span>{parsedInvite.error}</span>
                  </div>
                )
              ) : null}
            </>
          ) : null}
          <input
            aria-label="Peer Display Name"
            className="g-input"
            placeholder="Display Name (optional, defaults to remote hostname)"
            value={peerDisplayName}
            onChange={(e) => setPeerDisplayName(e.target.value)}
          />
          <RemoteRootsEditor
            roots={peerRoots}
            draft={peerRootDraft}
            caption={PEER_ROOTS_CAPTION}
            disabled={busy !== null}
            error={peerRootsError}
            onRootsChange={setPeerRoots}
            onDraftChange={setPeerRootDraft}
          />
          <div style={{ display: 'flex', gap: 8, flexWrap: 'wrap' }}>
            {editingHost ? (
              <button
                type="button"
                className="g-btn-primary"
                disabled={busy !== null || Boolean(peerRootsError)}
                onClick={saveEditedPeer}
              >
                Save Changes
              </button>
            ) : (
              <button
                type="button"
                className={setupMode ? 'g-btn-remote' : 'g-btn-primary'}
                disabled={busy !== null || !parsedInvite?.valid || Boolean(peerRootsError)}
                onClick={pairPeer}
              >
                Pair &amp; Connect
              </button>
            )}
            <button
              type="button"
              className="g-btn-ghost"
              onClick={() => {
                resetHostForm();
                setAddOpen(false);
              }}
            >
              Cancel
            </button>
          </div>
        </div>
      ) : (
        <div style={{ display: 'flex', flexDirection: 'column', gap: 8 }}>
          <div className="g-settings-grid-2">
            <input
              aria-label="SSH Display Name"
              className="g-input"
              placeholder="Display Name (e.g. Linux Build Server)"
              value={sshName}
              onChange={(e) => setSshName(e.target.value)}
            />
            <input
              ref={sshTargetInputRef}
              aria-label="SSH Target"
              className="g-input g-mono"
              placeholder="dev@build-01 or ~/.ssh/config alias"
              value={sshTarget}
              onChange={(e) => {
                setSshTarget(e.target.value);
                invalidateProbe();
              }}
            />
          </div>
          {sshTargetError ? (
            <div className="g-callout-warn" role="alert">
              <WarnTriangleIcon size={12} />
              <span>{sshTargetError}</span>
            </div>
          ) : null}
          <RemoteRootsEditor
            roots={sshRoots}
            draft={sshRootDraft}
            caption={SSH_ROOTS_CAPTION}
            disabled={busy !== null}
            error={sshRootsError}
            onRootsChange={(next) => {
              setSshRoots(next);
              invalidateProbe();
            }}
            onDraftChange={(next) => {
              setSshRootDraft(next);
              invalidateProbe();
            }}
          />
          <div>
            <button
              type="button"
              className="g-btn-ghost"
              onClick={() => setSshAdvancedOpen((v) => !v)}
            >
              {sshAdvancedOpen ? <ChevronDownIcon size={9} /> : <ChevronRightIcon size={9} />}
              <span>{sshAdvancedOpen ? 'Hide Advanced Options' : 'Advanced Options'}</span>
            </button>
          </div>
          {sshAdvancedOpen ? (
            <div className="g-settings-grid-2">
              <input
                aria-label="Remote Binary Path"
                className="g-input g-mono"
                placeholder="Remote Binary Path (optional)"
                value={sshRemoteBin}
                onChange={(e) => {
                  setSshRemoteBin(e.target.value);
                  invalidateProbe();
                }}
              />
              <input
                aria-label="Upload Source Mirror"
                className="g-input g-mono"
                placeholder="Upload Source URL or local archive (optional)"
                value={sshUploadSource}
                onChange={(e) => {
                  setSshUploadSource(e.target.value);
                  invalidateProbe();
                }}
              />
            </div>
          ) : null}

          {probeResult ? (
            <div
              style={{
                paddingTop: 8,
                borderTop: '1px solid var(--g-border)',
                fontSize: 11.5,
                display: 'flex',
                flexDirection: 'column',
                gap: 4,
              }}
            >
              <div style={{ display: 'flex', alignItems: 'center', gap: 6, flexWrap: 'wrap' }}>
                <span className="g-badge g-badge--remote g-mono">
                  {probeResult.probe.os}/{probeResult.probe.arch}
                </span>
                <span className="g-badge">{probeResult.plan.action}</span>
                {probeResult.plan.effectiveVersion ? (
                  <span className="g-mono">v{probeResult.plan.effectiveVersion}</span>
                ) : null}
              </div>
              <div style={{ color: 'var(--g-fg-2)' }}>{probeResult.plan.reason}</div>
            </div>
          ) : null}

          <div style={{ display: 'flex', gap: 8, flexWrap: 'wrap' }}>
            <button
              type="button"
              className="g-btn-secondary"
              disabled={
                busy !== null ||
                !sshTarget.trim() ||
                Boolean(sshTargetError) ||
                Boolean(sshRootsError)
              }
              onClick={probeSsh}
            >
              Probe Server
            </button>
            <button
              type="button"
              className={setupMode ? 'g-btn-remote' : 'g-btn-primary'}
              disabled={
                busy !== null ||
                !sshTarget.trim() ||
                Boolean(sshTargetError) ||
                Boolean(sshRootsError)
              }
              onClick={saveSshHost}
            >
              {editingHost ? 'Save Changes' : 'Save & Connect'}
            </button>
            <button
              type="button"
              className="g-btn-ghost"
              onClick={() => {
                resetHostForm();
                setAddOpen(false);
              }}
            >
              Cancel
            </button>
          </div>
        </div>
      )}
    </div>
  ) : null;

  const setupSections = (
    <div className="g-settings-surface">
      {rootsError && !rootsLoaded ? (
        <div className="g-settings-row" role="alert">
          <span style={{ display: 'inline-flex', alignItems: 'center', gap: 6, fontSize: 11.5, color: 'var(--g-danger)' }}>
            <WarnTriangleIcon size={12} />
            <span>Could not read existing folders: {rootsError}</span>
          </span>
          <button type="button" className="g-btn-secondary" onClick={() => void loadLocalRoots()}>
            Retry
          </button>
        </div>
      ) : null}

      {/* Setup Row 1: Local folders (Pine Teal) */}
      <div className="g-settings-row g-settings-row--stack">
        <div style={{ display: 'flex', gap: 10, alignItems: 'flex-start', minWidth: 0 }}>
          <div className="g-source-tile g-source-tile--local" aria-hidden="true">
            <FolderIcon size={14} />
          </div>
          <div style={{ flex: 1, minWidth: 0 }}>
            <div className="g-row-title" style={{ fontWeight: 600 }}>
              Local folders
            </div>
            <div className="g-row-desc">
              Grove discovers Git repositories and worktrees under each folder.
            </div>
            <div style={{ display: 'flex', alignItems: 'center', gap: 6, flexWrap: 'wrap', marginTop: 9 }}>
              {vscodeFolderCount > 0 ? (
                <button
                  type="button"
                  className="g-btn-pine-soft"
                  disabled={busy !== null || (Boolean(rootsError) && !rootsLoaded)}
                  onClick={() => void handleAddCurrentVSCodeFolders()}
                >
                  {useVSCodeLabel}
                </button>
              ) : null}
              <button
                type="button"
                className={vscodeFolderCount === 0 ? 'g-btn-pine-soft' : 'g-btn-secondary'}
                disabled={busy !== null || (Boolean(rootsError) && !rootsLoaded)}
                onClick={() => void handleChooseFolders()}
              >
                Choose folders…
              </button>
              <button
                type="button"
                className="g-btn-ghost"
                aria-expanded={manualPathOpen}
                onClick={() => setManualPathOpen((v) => !v)}
              >
                Enter path…
              </button>
            </div>
          </div>
        </div>

        {manualPathOpen ? (
          <div
            className="g-settings-drawer"
            style={{ borderRadius: 'var(--g-radius-md)', border: '1px solid var(--g-border)' }}
            onKeyDown={(e) => {
              if (e.key === 'Escape') {
                e.stopPropagation();
                setManualPathOpen(false);
              }
            }}
          >
            <div style={{ display: 'flex', gap: 6, flexWrap: 'wrap' }}>
              <input
                ref={manualPathInputRef}
                aria-label="Add workspace folder path"
                className="g-input g-mono"
                style={{ flex: 1, minWidth: 180 }}
                placeholder="~/Documents/work"
                value={manualLocalRoot}
                disabled={busy !== null || (Boolean(rootsError) && !rootsLoaded)}
                onChange={(e) => setManualLocalRoot(e.target.value)}
                onKeyDown={(e) => {
                  if (e.key === 'Enter') {
                    e.preventDefault();
                    void handleAddManualRoot();
                  }
                }}
              />
              <button
                type="button"
                className="g-btn-pine-soft"
                aria-label="Add workspace folder"
                disabled={busy !== null || !manualLocalRoot.trim() || (Boolean(rootsError) && !rootsLoaded)}
                onClick={() => void handleAddManualRoot()}
              >
                Add folder
              </button>
              <button
                type="button"
                className="g-btn-ghost"
                onClick={() => setManualPathOpen(false)}
              >
                Cancel
              </button>
            </div>
          </div>
        ) : null}

        {localRoots.length > 0 ? (
          <div style={{ display: 'flex', flexDirection: 'column', gap: 4, paddingLeft: 38 }}>
            {localRoots.map((root) => (
              <div
                key={root}
                style={{
                  display: 'flex',
                  alignItems: 'center',
                  justifyContent: 'space-between',
                  gap: 8,
                  padding: '5px 9px',
                  borderRadius: 'var(--g-radius-md)',
                  background: 'var(--g-bg-canvas)',
                  border: '1px solid var(--g-border)',
                  minWidth: 0,
                }}
              >
                <span className="g-mono g-truncate" title={root} style={{ fontSize: 11.5 }}>
                  {root}
                </span>
                <button
                  type="button"
                  className="g-btn-ghost"
                  aria-label={`Remove workspace folder ${root}`}
                  disabled={busy !== null}
                  onClick={() => void handleRemoveLocalRoot(root)}
                >
                  Remove
                </button>
              </div>
            ))}
          </div>
        ) : null}
      </div>

      {/* Setup Row 2: Remote computer (Uplink Blue) */}
      <div className="g-settings-row g-settings-row--stack">
        <div style={{ display: 'flex', gap: 10, alignItems: 'flex-start', minWidth: 0 }}>
          <div className="g-source-tile g-source-tile--remote" aria-hidden="true">
            <RemoteGlobeIcon size={14} />
          </div>
          <div style={{ flex: 1, minWidth: 0 }}>
            <div className="g-row-title" style={{ fontWeight: 600, color: 'var(--g-host-remote)' }}>
              Remote computer
            </div>
            <div className="g-row-desc">
              Pair with Grove on macOS/Windows, or connect to a Linux server over SSH.
            </div>
            <div style={{ display: 'flex', alignItems: 'center', gap: 6, flexWrap: 'wrap', marginTop: 9 }}>
              <button
                type="button"
                className="g-btn-remote"
                onClick={() => {
                  resetHostForm();
                  setAddMode('peer');
                  setAddOpen(true);
                }}
              >
                Pair with invite…
              </button>
              <button
                type="button"
                className="g-btn-secondary"
                onClick={() => {
                  resetHostForm();
                  setAddMode('ssh');
                  setAddOpen(true);
                }}
              >
                Connect via SSH…
              </button>
            </div>
          </div>
        </div>

        {remoteHosts.length > 0 ? (
          <div style={{ display: 'flex', flexDirection: 'column', gap: 4, paddingLeft: 38 }}>
            {remoteHosts.map((host) => (
              <div
                key={host.meta.id}
                style={{
                  display: 'flex',
                  alignItems: 'center',
                  justifyContent: 'space-between',
                  gap: 8,
                  padding: '5px 9px',
                  borderRadius: 'var(--g-radius-md)',
                  background: 'var(--g-bg-canvas)',
                  border: '1px solid var(--g-border)',
                  minWidth: 0,
                }}
              >
                <div style={{ display: 'flex', alignItems: 'center', gap: 6, minWidth: 0, flexWrap: 'wrap' }}>
                  <span className="g-badge g-badge--remote">
                    {host.meta.kind === 'peer' ? 'Peer' : 'SSH'}
                  </span>
                  <span className="g-truncate" style={{ fontWeight: 500, fontSize: 12 }}>
                    {host.meta.name}
                  </span>
                  <span className={host.status === 'online' ? 'g-badge g-badge--add' : 'g-badge'}>
                    {host.status === 'online' ? 'Online' : 'Configured'}
                  </span>
                </div>
                <button
                  type="button"
                  className="g-btn-ghost"
                  aria-label={`Remove ${host.meta.name}`}
                  disabled={busy !== null}
                  onClick={() => void removeHost(host)}
                >
                  Remove
                </button>
              </div>
            ))}
          </div>
        ) : null}
      </div>

      {hostFormDrawer}
    </div>
  );

  const sections = setupMode ? (
    setupSections
  ) : (
    <>
      {/* Section 0: Local workspace folders (This computer) */}
      <section className="g-settings-section" aria-label="Workspace folders">
        <div className="g-settings-section-bar">
          <h2 className="g-section-heading">
            <FolderIcon size={12} />
            <span>Workspace folders (This computer)</span>
            {localRoots.length > 0 ? (
              <span className="g-badge g-nums">{localRoots.length}</span>
            ) : null}
          </h2>
          <div style={{ display: 'flex', alignItems: 'center', gap: 6, flexWrap: 'wrap' }}>
            {vscodeFolderCount > 0 ? (
              <button
                type="button"
                className="g-btn-secondary"
                disabled={busy !== null || (Boolean(rootsError) && !rootsLoaded)}
                onClick={() => void handleAddCurrentVSCodeFolders()}
              >
                + {useVSCodeLabel}
              </button>
            ) : null}
            <button
              type="button"
              className="g-btn-pine-soft"
              disabled={busy !== null || (Boolean(rootsError) && !rootsLoaded)}
              onClick={() => void handleChooseFolders()}
            >
              Choose folders…
            </button>
          </div>
        </div>

        <div className="g-settings-surface">
          {rootsError && !rootsLoaded ? (
            <div className="g-settings-row" role="alert">
              <span style={{ display: 'inline-flex', alignItems: 'center', gap: 6, fontSize: 11.5, color: 'var(--g-danger)' }}>
                <WarnTriangleIcon size={12} />
                <span>Failed to load workspace folders: {rootsError}</span>
              </span>
              <button type="button" className="g-btn-secondary" onClick={() => void loadLocalRoots()}>
                Retry
              </button>
            </div>
          ) : localRoots.length === 0 ? (
            <div className="g-settings-row">
              <span className="g-row-desc" style={{ marginTop: 0 }}>
                No local workspace folders configured. Pick parent directories like <code>~/Documents/work</code> — Grove discovers nested repositories and worktrees automatically.
              </span>
            </div>
          ) : (
            localRoots.map((root) => (
              <div key={root} className="g-settings-row g-settings-row--interactive">
                <div style={{ display: 'flex', alignItems: 'center', gap: 8, minWidth: 0 }}>
                  <FolderIcon size={12} />
                  <span className="g-mono g-truncate" title={root} style={{ fontSize: 11.5 }}>
                    {root}
                  </span>
                </div>
                <button
                  type="button"
                  className="g-btn-ghost"
                  aria-label={`Remove workspace folder ${root}`}
                  disabled={busy !== null}
                  onClick={() => void handleRemoveLocalRoot(root)}
                >
                  Remove
                </button>
              </div>
            ))
          )}
          <div className="g-settings-row" style={{ gap: 6 }}>
            <input
              aria-label="Add workspace folder path"
              className="g-input g-mono"
              placeholder="Or type a local folder path (e.g. ~/Documents/work)…"
              value={manualLocalRoot}
              disabled={busy !== null || (Boolean(rootsError) && !rootsLoaded)}
              onChange={(e) => setManualLocalRoot(e.target.value)}
              onKeyDown={(e) => {
                if (e.key === 'Enter') {
                  e.preventDefault();
                  void handleAddManualRoot();
                }
              }}
            />
            <button
              type="button"
              className="g-btn-secondary"
              aria-label="Add workspace folder"
              disabled={busy !== null || !manualLocalRoot.trim() || (Boolean(rootsError) && !rootsLoaded)}
              onClick={() => void handleAddManualRoot()}
            >
              + Add
            </button>
          </div>
        </div>
      </section>

      {/* Section 1: Remote computers */}
      <section className="g-settings-section" aria-label="Remote computers">
        <div className="g-settings-section-bar">
          <h2 className="g-section-heading g-section-heading--remote">
            <RemoteGlobeIcon size={12} />
            <span>Remote computers</span>
            {remoteHosts.length > 0 ? (
              <span className="g-badge g-badge--remote g-nums">{remoteHosts.length}</span>
            ) : null}
          </h2>
          <button
            type="button"
            className={addOpen ? 'g-btn-secondary' : 'g-btn-remote'}
            onClick={() => {
              if (addOpen) {
                resetHostForm();
                setAddOpen(false);
              } else {
                openAddForm();
              }
            }}
          >
            {addOpen ? (editingHost ? 'Close edit form' : 'Close add form') : '+ Add computer'}
          </button>
        </div>

        <div className="g-settings-surface">
          {hostFormDrawer}

          {/* Configured Remote Hosts List (flush hairline rows with Uplink Blue accents) */}
          {remoteHosts.length === 0 ? (
            <div className="g-settings-row">
              <span className="g-row-desc" style={{ marginTop: 0 }}>
                No remote computers configured. Add a macOS/Windows Peer or a Linux SSH server to manage its repositories alongside local ones.
              </span>
            </div>
          ) : (
            remoteHosts.map((host) => {
              const enabled = host.config?.enabled ?? host.status !== 'offline';
              const kindLabel = host.meta.kind === 'peer' ? 'Peer' : 'SSH';
              const osLabel = host.meta.os
                ? `${host.meta.os}${host.meta.arch ? `/${host.meta.arch}` : ''}`
                : '';
              const menuOpen = openHostMenuId === host.meta.id;
              const statusDotColor =
                host.status === 'online'
                  ? 'var(--g-add)'
                  : host.status === 'error'
                    ? 'var(--g-danger)'
                    : host.status === 'connecting' ||
                        host.status === 'reconnecting' ||
                        host.status === 'bootstrapping'
                      ? 'var(--g-mod)'
                      : 'var(--g-fg-2)';
              return (
                <div
                  key={host.meta.id}
                  className="g-settings-row g-settings-row--interactive g-settings-row--responsive"
                >
                  <div style={{ display: 'flex', alignItems: 'center', gap: 10, minWidth: 0 }}>
                    <div className="g-source-tile g-source-tile--remote" aria-hidden="true">
                      <HostOsIcon os={host.meta.os} kind={host.meta.kind} />
                    </div>
                    <div style={{ minWidth: 0, display: 'flex', flexDirection: 'column', gap: 2 }}>
                      <div style={{ display: 'flex', alignItems: 'center', gap: 6, flexWrap: 'wrap' }}>
                        <span
                          aria-hidden="true"
                          style={{
                            width: 6,
                            height: 6,
                            borderRadius: '50%',
                            background: statusDotColor,
                            flexShrink: 0,
                          }}
                        />
                        <span className="g-row-title" style={{ fontWeight: 600 }}>
                          {host.meta.name}
                        </span>
                        <span className="g-badge g-badge--remote">{kindLabel}</span>
                        {osLabel ? <span className="g-badge g-mono">{osLabel}</span> : null}
                        <span className={statusBadgeClass(host.status)}>{host.status}</span>
                        {host.versionBehind && host.meta.version ? (
                          <span className="g-badge g-badge--mod g-mono">
                            v{host.meta.version.replace(/^v/, '')} ↑
                          </span>
                        ) : null}
                      </div>
                      <div className="g-mono g-truncate" style={{ fontSize: 11, color: 'var(--g-fg-2)' }}>
                        {host.meta.address || host.config?.sshTarget || host.config?.address || host.meta.id}
                        {host.status === 'online' ? ` · ${host.repos?.length ?? 0} repos` : ''}
                        {host.config?.roots?.length
                          ? ` · ${host.config.roots.length} ${host.config.roots.length === 1 ? 'dir' : 'dirs'}`
                          : ''}
                        {host.lastError ? ` · ${host.lastError}` : ''}
                      </div>
                    </div>
                  </div>

                  <div style={{ display: 'flex', alignItems: 'center', gap: 6, flexShrink: 0 }}>
                    <button
                      type="button"
                      role="switch"
                      aria-checked={enabled}
                      aria-label={`${enabled ? 'Disable' : 'Enable'} ${host.meta.name}`}
                      className="g-switch"
                      disabled={busy !== null}
                      onClick={() => void toggleHostEnabled(host)}
                    />
                    {host.meta.kind === 'ssh' && host.versionBehind ? (
                      <button
                        type="button"
                        className="g-btn-pine-soft"
                        disabled={busy !== null}
                        onClick={() => void runHostAction(host.meta.id, 'remote.upgradeHost', 'Upgrade')}
                      >
                        Upgrade
                      </button>
                    ) : null}
                    {enabled && host.status !== 'online' ? (
                      <button
                        type="button"
                        className="g-btn-secondary"
                        disabled={busy !== null}
                        onClick={() =>
                          void runHostAction(host.meta.id, 'remote.reconnectHost', 'Reconnect')
                        }
                      >
                        Reconnect
                      </button>
                    ) : null}
                    <button
                      type="button"
                      className="g-btn-secondary"
                      aria-label={`Edit ${host.meta.name}`}
                      disabled={busy !== null}
                      onClick={() => openEditHost(host)}
                    >
                      Edit
                    </button>
                    <div
                      className="g-overflow-menu"
                      onClick={(e) => e.stopPropagation()}
                    >
                      <button
                        type="button"
                        className="g-btn-ghost"
                        aria-label={`More actions for ${host.meta.name}`}
                        aria-haspopup="menu"
                        aria-expanded={menuOpen}
                        disabled={busy !== null}
                        onClick={() => setOpenHostMenuId(menuOpen ? null : host.meta.id)}
                      >
                        <MoreIcon size={12} />
                      </button>
                      {menuOpen ? (
                        <div className="g-overflow-popover" role="menu">
                          <button
                            type="button"
                            role="menuitem"
                            className="g-btn-ghost"
                            onClick={() => {
                              setOpenHostMenuId(null);
                              void runHostAction(
                                host.meta.id,
                                host.status === 'online'
                                  ? 'remote.disconnectHost'
                                  : 'remote.reconnectHost',
                                host.status === 'online' ? 'Disconnect' : 'Reconnect',
                              );
                            }}
                          >
                            {host.status === 'online' ? 'Disconnect' : 'Reconnect'}
                          </button>
                          <button
                            type="button"
                            role="menuitem"
                            className="g-btn-ghost"
                            style={{ color: 'var(--g-danger)' }}
                            aria-label={`Remove ${host.meta.name}`}
                            onClick={() => {
                              setOpenHostMenuId(null);
                              void removeHost(host);
                            }}
                          >
                            <TrashIcon size={11} />
                            <span>Remove computer</span>
                          </button>
                        </div>
                      ) : null}
                    </div>
                  </div>
                </div>
              );
            })
          )}
        </div>
      </section>

      {/* Section 2: Share this computer (Peer mTLS) */}
      {!hidePeerSharing ? (
      <section className="g-settings-section" aria-label="Share this computer">
        <div className="g-settings-section-bar">
          <h2 className="g-section-heading">Share this computer (Peer mTLS)</h2>
        </div>

        <div className="g-settings-surface">
          {/* Compact master toggle row (only visible row when sharing is Off) */}
          <div className="g-settings-row">
            <div style={{ minWidth: 0 }}>
              <div style={{ display: 'flex', alignItems: 'center', gap: 6, flexWrap: 'wrap' }}>
                <span className="g-row-title">Allow remote connections</span>
                {serverConfig.enabled ? (
                  serverStatus?.running ? (
                    <>
                      <span className="g-badge g-badge--add">Listening</span>
                      <span className="g-badge g-nums">{activeCount} active</span>
                    </>
                  ) : (
                    <span className="g-badge g-badge--mod">Starting</span>
                  )
                ) : null}
              </div>
              <div className="g-row-desc">
                Allow trusted Grove instances to manage repositories under your configured roots using this machine&apos;s Git credentials.
              </div>
            </div>
            <button
              type="button"
              role="switch"
              aria-checked={serverConfig.enabled}
              aria-label="Allow remote connections"
              className="g-switch"
              disabled={busy !== null}
              onClick={toggleServer}
            />
          </div>

          {serverConfig.enabled ? (
            <>
              {/* Compact listening summary + Generate pairing invite */}
              <div className="g-settings-row g-settings-row--stack">
                <div
                  style={{
                    display: 'flex',
                    alignItems: 'center',
                    justifyContent: 'space-between',
                    gap: 10,
                    flexWrap: 'wrap',
                  }}
                >
                  <div style={{ display: 'flex', alignItems: 'center', gap: 10, flexWrap: 'wrap', minWidth: 0 }}>
                    <span className="g-mono" style={{ fontSize: 11.5, color: 'var(--g-fg-1)' }}>
                      {listenSummary}
                    </span>
                    <span
                      style={{
                        display: 'inline-flex',
                        alignItems: 'center',
                        gap: 5,
                        fontSize: 11.5,
                        color: 'var(--g-fg-2)',
                      }}
                    >
                      <ShieldCheckIcon size={12} />
                      <code className="g-mono" title={serverStatus?.serverFp}>
                        {shortFingerprint(serverStatus?.serverFp)}
                      </code>
                    </span>
                  </div>

                  <div style={{ display: 'flex', alignItems: 'center', gap: 6 }}>
                    {serverConfig.listenAddrs.length > 1 ? (
                      <select
                        aria-label="Invite address"
                        className="g-select g-mono"
                        value={inviteAddr}
                        onChange={(e) => setInviteAddr(e.target.value)}
                      >
                        <option value="">Auto address</option>
                        {serverConfig.listenAddrs.map((a) => (
                          <option key={a} value={a}>
                            {a}
                          </option>
                        ))}
                      </select>
                    ) : null}
                    <button
                      type="button"
                      className="g-btn-primary"
                      disabled={busy !== null || !serverStatus?.running}
                      onClick={generateInvite}
                    >
                      <LinkIcon size={11} />
                      <span>Generate pairing invite</span>
                    </button>
                  </div>
                </div>

                {serverStatus?.pairing?.active && serverStatus.pairing.inviteUri ? (
                  <div style={{ display: 'flex', alignItems: 'center', gap: 8 }}>
                    <input
                      readOnly
                      aria-label="Pairing invite URI"
                      className="g-input g-mono"
                      value={serverStatus.pairing.inviteUri}
                      onFocus={(e) => e.currentTarget.select()}
                    />
                    {countdown ? (
                      <span className="g-badge g-badge--pine g-nums" data-testid="pairing-countdown">
                        {countdown}
                      </span>
                    ) : null}
                    <button
                      type="button"
                      className="g-btn-secondary"
                      onClick={() => copyText(serverStatus.pairing.inviteUri ?? '', 'pairing invite')}
                    >
                      <CopyIcon size={11} />
                      <span>Copy invite</span>
                    </button>
                    <button
                      type="button"
                      className="g-btn-secondary"
                      disabled={busy !== null}
                      onClick={cancelInvite}
                    >
                      Cancel
                    </button>
                  </div>
                ) : null}
              </div>

              {/* Collapsible Disclosure: Network & port */}
              <div className="g-settings-row" style={{ padding: 0 }}>
                <button
                  type="button"
                  className="g-disclosure-btn"
                  aria-expanded={networkOpen}
                  onClick={() => setNetworkOpen((v) => !v)}
                >
                  <span style={{ display: 'inline-flex', alignItems: 'center', gap: 6 }}>
                    {networkOpen ? <ChevronDownIcon size={10} /> : <ChevronRightIcon size={10} />}
                    <span>Network &amp; port</span>
                  </span>
                  <span style={{ display: 'inline-flex', alignItems: 'center', gap: 6 }}>
                    {hasWildcardWarning ? (
                      <span className="g-badge g-badge--mod">Wildcard bind</span>
                    ) : null}
                    <span className="g-mono" style={{ fontSize: 11, color: 'var(--g-fg-3)' }}>
                      Port {serverConfig.port || 29418}
                    </span>
                    <span className="g-badge g-nums">
                      {interfaces.length} {interfaces.length === 1 ? 'interface' : 'interfaces'}
                    </span>
                  </span>
                </button>
              </div>

              {networkOpen ? (
                <div className="g-settings-drawer">
                  {/* Port & Apply */}
                  <div style={{ display: 'flex', alignItems: 'center', gap: 8 }}>
                    <label
                      htmlFor="grove-remote-port"
                      style={{ fontSize: 11.5, color: 'var(--g-fg-2)', width: 52 }}
                    >
                      Port
                    </label>
                    <input
                      id="grove-remote-port"
                      aria-label="Remote access port"
                      type="number"
                      min={1}
                      max={65535}
                      className="g-input g-mono"
                      style={{ width: 96 }}
                      value={portInput}
                      onChange={(e) => setPortInput(e.target.value)}
                    />
                    <button
                      type="button"
                      className="g-btn-secondary"
                      disabled={busy !== null}
                      onClick={applyPort}
                    >
                      Apply
                    </button>
                  </div>

                  {/* Local Network Interfaces */}
                  <div style={{ display: 'flex', flexDirection: 'column', gap: 6 }}>
                    <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between' }}>
                      <span style={{ fontSize: 11.5, fontWeight: 500, color: 'var(--g-fg-2)' }}>
                        Local network interfaces
                      </span>
                      <button
                        type="button"
                        className="g-btn-secondary"
                        disabled={busy !== null}
                        onClick={rescanInterfaces}
                      >
                        Rescan
                      </button>
                    </div>

                    {interfaces.length === 0 ? (
                      <span style={{ fontSize: 11.5, color: 'var(--g-fg-3)' }}>
                        No bindable network interfaces detected.
                      </span>
                    ) : (
                      <div style={{ display: 'flex', flexDirection: 'column' }}>
                        {interfaces.map((iface) => {
                          const checked = serverConfig.listenAddrs.some((a) => addrMatchesIp(a, iface.ip));
                          const bindKey = `${iface.isIPv6 ? `[${iface.ip}]` : iface.ip}:${serverConfig.port || 29418}`;
                          const bind = bindStatusByAddr.get(bindKey) ?? bindStatusByAddr.get(iface.ip);
                          return (
                            <label
                              key={`${iface.interfaceName}-${iface.ip}`}
                              className="g-settings-list-row"
                              style={{ cursor: 'pointer' }}
                            >
                              <span style={{ display: 'flex', alignItems: 'center', gap: 8, minWidth: 0 }}>
                                <input
                                  type="checkbox"
                                  aria-label={`Bind ${iface.ip} (${iface.label})`}
                                  checked={checked}
                                  disabled={busy !== null}
                                  onChange={() => void toggleInterfaceIp(iface.ip)}
                                />
                                <span className="g-mono">{iface.ip}</span>
                                <span className="g-badge">{formatIfaceKind(iface.kind)}</span>
                                <span className="g-truncate" style={{ fontSize: 11, color: 'var(--g-fg-3)' }}>
                                  {iface.interfaceName}
                                </span>
                              </span>
                              {bind ? (
                                bind.active ? (
                                  <span className="g-badge g-badge--add">Active</span>
                                ) : (
                                  <span className="g-badge g-badge--del" title={bind.error}>
                                    {bind.error || 'Error'}
                                  </span>
                                )
                              ) : null}
                            </label>
                          );
                        })}
                      </div>
                    )}

                    {/* Manual bind addresses */}
                    {manualOnlyAddrs.length > 0 ? (
                      <div style={{ display: 'flex', flexWrap: 'wrap', gap: 6, marginTop: 2 }}>
                        {manualOnlyAddrs.map((addr) => {
                          const bind = bindStatusByAddr.get(addr);
                          return (
                            <span
                              key={addr}
                              className={bind && !bind.active ? 'g-badge g-badge--del g-mono' : 'g-badge g-mono'}
                              title={bind?.error}
                            >
                              {addr}
                              <button
                                type="button"
                                aria-label={`Remove bind address ${addr}`}
                                style={{ minHeight: 16, padding: '0 2px' }}
                                onClick={() => void removeListenAddress(addr)}
                              >
                                <CloseIcon size={9} />
                              </button>
                            </span>
                          );
                        })}
                      </div>
                    ) : null}

                    <div style={{ display: 'flex', gap: 8, marginTop: 2 }}>
                      <input
                        aria-label="Manual bind address"
                        className="g-input g-mono"
                        placeholder="192.168.1.5 or 192.168.1.5:29418"
                        value={manualAddr}
                        onChange={(e) => setManualAddr(e.target.value)}
                        onKeyDown={(e) => {
                          if (e.key === 'Enter') void addManualAddress();
                        }}
                      />
                      <button
                        type="button"
                        className="g-btn-secondary"
                        disabled={busy !== null || !manualAddr.trim()}
                        onClick={addManualAddress}
                      >
                        + Add
                      </button>
                    </div>

                    {hasWildcardWarning ? (
                      <div className="g-callout-warn" role="alert">
                        <WarnTriangleIcon size={12} />
                        <span>
                          Binding <code>0.0.0.0</code> or <code>::</code> exposes the TLS port on all network interfaces, including public Wi-Fi.
                        </span>
                      </div>
                    ) : null}
                  </div>
                </div>
              ) : null}

              {/* Collapsible Disclosure: Paired devices */}
              <div className="g-settings-row" style={{ padding: 0 }}>
                <button
                  type="button"
                  className="g-disclosure-btn"
                  aria-expanded={pairedDevicesOpen}
                  onClick={() => setPairedDevicesOpen((v) => !v)}
                >
                  <span style={{ display: 'inline-flex', alignItems: 'center', gap: 6 }}>
                    {pairedDevicesOpen ? <ChevronDownIcon size={10} /> : <ChevronRightIcon size={10} />}
                    <span>Paired devices</span>
                  </span>
                  <span style={{ display: 'inline-flex', alignItems: 'center', gap: 6 }}>
                    {activeCount > 0 ? (
                      <span className="g-badge g-badge--add g-nums">{activeCount} connected</span>
                    ) : null}
                    <span className="g-badge g-nums">{trustedCount}</span>
                  </span>
                </button>
              </div>

              {pairedDevicesOpen ? (
                <div className="g-settings-drawer">
                  {!serverStatus?.trustedClients?.length ? (
                    <span style={{ fontSize: 11.5, color: 'var(--g-fg-3)' }}>
                      No paired devices yet. Generate a pairing invite to trust another computer.
                    </span>
                  ) : (
                    <div style={{ display: 'flex', flexDirection: 'column' }}>
                      {serverStatus.trustedClients.map((client) => {
                        const live = activeClientMap.get(client.fingerprint);
                        return (
                          <div key={client.fingerprint} className="g-settings-list-row">
                            <div style={{ minWidth: 0 }}>
                              <div style={{ display: 'flex', alignItems: 'center', gap: 6 }}>
                                <span style={{ fontWeight: 600 }}>{client.name || client.clientId}</span>
                                {live ? <span className="g-badge g-badge--add">Connected</span> : null}
                              </div>
                              <div className="g-mono g-truncate" style={{ fontSize: 11, color: 'var(--g-fg-3)' }}>
                                {shortFingerprint(client.fingerprint)}
                                {live?.remoteIp || client.lastRemoteIp
                                  ? ` · ${live?.remoteIp || client.lastRemoteIp}`
                                  : ''}
                              </div>
                            </div>
                            <button
                              type="button"
                              className="g-btn-danger"
                              disabled={busy !== null}
                              onClick={() => void revokeClient(client.fingerprint, client.name)}
                            >
                              Revoke
                            </button>
                          </div>
                        );
                      })}
                    </div>
                  )}
                </div>
              ) : null}
            </>
          ) : null}
        </div>
      </section>
      ) : null}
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
            <RemoteGlobeIcon size={15} />
            <h1>Grove: Remote Computers &amp; Access</h1>
          </div>
          {onClose ? (
            <button
              type="button"
              className="g-icon-btn"
              aria-label="Close Remote Settings"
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
