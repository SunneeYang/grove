import { useRef, useState } from 'react';
import {
  ChevronDownIcon,
  ContextFullIcon,
  ContextLessIcon,
  ContextMoreIcon,
  FetchIcon,
  GroveLogo,
  HostLinuxIcon,
  HostMacIcon,
  HostWindowsIcon,
  IgnoreWhitespaceIcon,
  InvisiblesIcon,
  MoreIcon,
  PullIcon,
  PushIcon,
  RailToggleIcon,
  RemoteGlobeIcon,
  SettingsGearIcon,
  SideBySideIcon,
  StashIcon,
  WordWrapIcon,
} from '../icons/GroveIcons';
import {
  getActiveGitFlow,
  getCurrentBranch,
  patchWorkbenchState,
  updateDiffOptions,
  useEffectiveRepoPath,
  useWorkbenchSlice,
} from '../store/useWorkbenchStore';
import { isMacPlatform } from '../types';
import { getBranchOpConflict, notify, openQuickPick, openVSCodeAction, rpc } from '../vscodeApi';
import { openRecoveryForError } from './RecoveryDialog';
import { setPendingReturnFocus, useDismiss } from './useDismiss';

export interface TopToolbarProps {
  onRefresh: () => void;
}

function nextContext(cur: number): number {
  if (cur < 1) return 1;
  if (cur < 3) return 3;
  if (cur < 6) return 6;
  if (cur < 12) return 12;
  if (cur < 25) return 25;
  return cur * 2;
}

function prevContext(cur: number): number {
  if (cur <= 1) return 0;
  if (cur <= 3) return 1;
  if (cur <= 6) return 3;
  if (cur <= 12) return 6;
  if (cur <= 25) return 12;
  return Math.floor(cur / 2);
}

function RemoteHostIcon({ kind, os, size = 10 }: { kind?: string; os?: string; size?: number }) {
  const low = (os || '').toLowerCase();
  if (kind === 'ssh' || low === 'linux') return <HostLinuxIcon size={size} />;
  if (low === 'windows') return <HostWindowsIcon size={size} />;
  if (low === 'darwin' || low === 'macos') return <HostMacIcon size={size} />;
  return <RemoteGlobeIcon size={size} />;
}

export function TopToolbar({ onRefresh }: TopToolbarProps) {
  const repoPath = useEffectiveRepoPath();
  const repoName = useWorkbenchSlice('repoName');
  const hostId = useWorkbenchSlice('hostId');
  const hostName = useWorkbenchSlice('hostName');
  const hostKind = useWorkbenchSlice('hostKind');
  const init = useWorkbenchSlice('init');
  const snapshot = useWorkbenchSlice('snapshot');
  const railOpen = useWorkbenchSlice('railOpen');
  const diffOptions = useWorkbenchSlice('diffOptions');
  const batchProgress = useWorkbenchSlice('batchProgress');
  const isRemoteHost = Boolean(hostId && hostId !== 'local');
  const hostOs = init && (init.hostId || 'local') === (hostId || 'local') ? init.hostOs : undefined;

  const [pullMenuOpen, setPullMenuOpen] = useState(false);
  const [moreMenuOpen, setMoreMenuOpen] = useState(false);
  const [busyAction, setBusyAction] = useState<string | null>(null);
  const pullMenuRef = useRef<HTMLDivElement>(null);
  const moreMenuRef = useRef<HTMLDivElement>(null);
  const moreBtnRef = useRef<HTMLButtonElement>(null);

  useDismiss(pullMenuOpen, () => setPullMenuOpen(false), pullMenuRef);
  useDismiss(moreMenuOpen, () => setMoreMenuOpen(false), moreMenuRef);

  const currentBranch = getCurrentBranch(snapshot);
  const activeFlow = getActiveGitFlow(snapshot);
  const branchLabel = currentBranch?.Name || 'HEAD';

  const flowColor =
    activeFlow?.kind === 'feature'
      ? 'var(--g-pine)'
      : activeFlow?.kind === 'release'
        ? 'var(--g-mod)'
        : activeFlow?.kind === 'hotfix'
          ? 'var(--g-danger)'
          : undefined;

  async function runAction(label: string, method: string, params: Record<string, unknown>) {
    setBusyAction(label);
    try {
      const res = await rpc(method, params);
      const conflict = getBranchOpConflict(res);
      if (conflict) {
        notify('warn', `${label} paused with merge conflicts`, conflict.detail);
        patchWorkbenchState({
          mode: 'changes',
          ...(conflict.files?.[0]
            ? { selectedTarget: { filePath: conflict.files[0], staged: false } }
            : {}),
        });
      } else {
        notify('info', `${label} succeeded`);
      }
      onRefresh();
    } catch (err) {
      if (!openRecoveryForError(err, repoPath)) {
        notify('error', `${label} failed`, err instanceof Error ? err.message : String(err), {
          repoPath,
          ...(currentBranch?.Name ? { currentBranch: currentBranch.Name } : {}),
        });
      }
      onRefresh();
    } finally {
      setBusyAction(null);
    }
  }

  if (!repoPath) {
    return (
      <header className="g-toolbar" role="banner">
        <div className="g-toolbar-group" style={{ gap: 7 }}>
          <GroveLogo size={15} />
          <span style={{ fontWeight: 600, fontSize: 12.5, color: 'var(--g-fg-1)' }}>Grove</span>
        </div>
        <div className="g-toolbar-group">
          <button
            type="button"
            className="g-btn-ghost"
            aria-label="Grove Settings"
            title="Grove Settings"
            onClick={() => openVSCodeAction('openSettings')}
          >
            <SettingsGearIcon size={13} />
            <span className="g-toolbar-label">Settings</span>
          </button>
        </div>
      </header>
    );
  }

  return (
    <header
      className={`g-toolbar${isRemoteHost ? ' is-remote-host' : ''}`}
      role="banner"
      data-remote-host={isRemoteHost ? 'true' : undefined}
    >
      {/* Left: Rail toggle + Git remote/stash actions */}
      <div className="g-toolbar-group">
        <button
          type="button"
          className={`g-icon-btn ${railOpen ? 'is-active' : ''}`}
          aria-label="Toggle Repo Navigator"
          title="Toggle Repo Navigator (Col 2)"
          onClick={() => patchWorkbenchState({ railOpen: !railOpen })}
        >
          <RailToggleIcon size={13} />
        </button>

        <span className="g-divider-v" />

        <button
          type="button"
          className="g-toolbar-btn"
          aria-label="Fetch"
          title="Fetch"
          disabled={!repoPath || busyAction !== null}
          onClick={() => runAction('Fetch', 'workspace.refreshRepo', { repoPath, fetch: true })}
        >
          <FetchIcon size={12} />
          <span className="g-toolbar-label">Fetch</span>
        </button>

        <div ref={pullMenuRef} style={{ position: 'relative' }}>
          <button
            type="button"
            className="g-toolbar-btn"
            aria-label="Pull"
            title="Pull"
            aria-haspopup="menu"
            aria-expanded={pullMenuOpen}
            disabled={!repoPath || busyAction !== null}
            onClick={() => {
              setPullMenuOpen((v) => !v);
              setMoreMenuOpen(false);
            }}
          >
            <PullIcon size={12} />
            <span className="g-toolbar-label">Pull</span>
            <ChevronDownIcon size={9} />
          </button>
          {pullMenuOpen ? (
            <div className="g-popover" role="menu" style={{ top: 'calc(100% + 4px)', left: 0 }}>
              {(
                [
                  ['ff-only', 'Pull (Fast-Forward Only)'],
                  ['rebase', 'Pull (Rebase)'],
                  ['merge', 'Pull (Merge)'],
                ] as const
              ).map(([strategy, label]) => (
                <button
                  key={strategy}
                  type="button"
                  role="menuitem"
                  className="g-menu-item"
                  onClick={() => {
                    setPullMenuOpen(false);
                    runAction(label, 'branch.pull', { repoPath, strategy });
                  }}
                >
                  {label}
                </button>
              ))}
            </div>
          ) : null}
        </div>

        <button
          type="button"
          className="g-toolbar-btn"
          aria-label={
            currentBranch && currentBranch.Ahead > 0 ? `Push (${currentBranch.Ahead} ahead)` : 'Push'
          }
          title="Push"
          disabled={!repoPath || busyAction !== null}
          onClick={() => runAction('Push', 'diff.push', { repoPath })}
        >
          <PushIcon size={12} />
          <span className="g-toolbar-label">Push</span>
          {currentBranch && currentBranch.Ahead > 0 ? (
            <span className="g-badge g-badge--pine g-nums">↑{currentBranch.Ahead}</span>
          ) : null}
        </button>

        <button
          type="button"
          className="g-toolbar-btn"
          aria-label="Stash"
          title="Stash"
          disabled={!repoPath || busyAction !== null}
          onClick={() => runAction('Stash', 'stash.create', { repoPath, message: '' })}
        >
          <StashIcon size={12} />
          <span className="g-toolbar-label">Stash</span>
        </button>
      </div>

      {/* Center: Inset Status Capsule */}
      <button
        type="button"
        className={`g-status-capsule${isRemoteHost ? ' is-remote-host' : ''}`}
        title="Switch repository, worktree, or branch"
        onClick={() => openQuickPick('repo')}
      >
        <GroveLogo size={14} />
        {isRemoteHost ? (
          <span
            className="g-badge g-badge--remote"
            title={`Remote host: ${hostName || hostId}`}
            data-testid="remote-host-pill"
          >
            <RemoteHostIcon kind={hostKind} os={hostOs} size={10} />
            {hostName || hostId}
          </span>
        ) : null}
        <span className="g-truncate" style={{ fontWeight: 600 }}>
          {repoName || 'No Repository'}
        </span>
        <span style={{ color: 'var(--g-fg-3)' }}>/</span>
        <span className="g-truncate g-mono" style={{ color: flowColor, fontSize: 11 }}>
          {branchLabel}
        </span>
        {currentBranch && (currentBranch.Behind > 0 || currentBranch.Ahead > 0) ? (
          <span className="g-mono" style={{ fontSize: 10.5, color: 'var(--g-fg-2)' }}>
            ↓{currentBranch.Behind} ↑{currentBranch.Ahead}
          </span>
        ) : null}
        {batchProgress && batchProgress.done < batchProgress.total ? (
          <span className="g-badge g-badge--pine g-nums">
            {batchProgress.done}/{batchProgress.total}
          </span>
        ) : null}
        <span className="g-kbd">{isMacPlatform() ? '⌘K G' : 'Ctrl+K G'}</span>
      </button>

      {/* Right: Fork-style 7-icon Diff Toolbar + Overflow Menu */}
      <div className="g-toolbar-group">
        <button
          type="button"
          className={`g-icon-btn ${diffOptions.ignoreWhitespace ? 'is-active' : ''}`}
          aria-label="Ignore Whitespace"
          aria-pressed={diffOptions.ignoreWhitespace}
          title="Ignore Whitespace"
          onClick={() => updateDiffOptions({ ignoreWhitespace: !diffOptions.ignoreWhitespace })}
        >
          <IgnoreWhitespaceIcon size={13} />
        </button>
        <button
          type="button"
          className={`g-icon-btn ${diffOptions.showInvisibles ? 'is-active' : ''}`}
          aria-label="Show Invisibles"
          aria-pressed={diffOptions.showInvisibles}
          title="Show Invisibles"
          onClick={() => updateDiffOptions({ showInvisibles: !diffOptions.showInvisibles })}
        >
          <InvisiblesIcon size={13} />
        </button>
        <button
          type="button"
          className={`g-icon-btn ${diffOptions.wordWrap ? 'is-active' : ''}`}
          aria-label="Word Wrap"
          aria-pressed={diffOptions.wordWrap}
          title="Word Wrap"
          onClick={() => updateDiffOptions({ wordWrap: !diffOptions.wordWrap })}
        >
          <WordWrapIcon size={13} />
        </button>
        <button
          type="button"
          className="g-icon-btn"
          aria-label="Less Context Lines"
          title={`Less Context (${diffOptions.contextLines})`}
          onClick={() =>
            updateDiffOptions({
              fullFile: false,
              contextLines: prevContext(diffOptions.contextLines),
            })
          }
        >
          <ContextLessIcon size={13} />
        </button>
        <button
          type="button"
          className="g-icon-btn"
          aria-label="More Context Lines"
          title={`More Context (${diffOptions.contextLines})`}
          onClick={() =>
            updateDiffOptions({
              fullFile: false,
              contextLines: nextContext(diffOptions.contextLines),
            })
          }
        >
          <ContextMoreIcon size={13} />
        </button>
        <button
          type="button"
          className={`g-icon-btn ${diffOptions.fullFile ? 'is-active' : ''}`}
          aria-label="Full File Context"
          aria-pressed={diffOptions.fullFile}
          title="Full File Context"
          onClick={() => updateDiffOptions({ fullFile: !diffOptions.fullFile })}
        >
          <ContextFullIcon size={13} />
        </button>
        <button
          type="button"
          className={`g-icon-btn ${diffOptions.sideBySide ? 'is-active' : ''}`}
          aria-label="Side by Side Diff"
          aria-pressed={diffOptions.sideBySide}
          title="Side-by-Side Diff"
          onClick={() => updateDiffOptions({ sideBySide: !diffOptions.sideBySide })}
        >
          <SideBySideIcon size={13} />
        </button>

        <span className="g-divider-v" />

        <button
          type="button"
          className="g-icon-btn"
          aria-label="Grove Settings"
          title="Grove Settings"
          onClick={() => {
            setMoreMenuOpen(false);
            setPullMenuOpen(false);
            openVSCodeAction('openSettings');
          }}
        >
          <SettingsGearIcon size={13} />
        </button>

        <div ref={moreMenuRef} style={{ position: 'relative' }}>
          <button
            ref={moreBtnRef}
            type="button"
            className="g-icon-btn"
            aria-label="More repository actions"
            aria-haspopup="menu"
            aria-expanded={moreMenuOpen}
            title="More repository actions"
            onClick={() => {
              setMoreMenuOpen((v) => !v);
              setPullMenuOpen(false);
            }}
          >
            <MoreIcon size={13} />
          </button>
          {moreMenuOpen ? (
            <div className="g-popover" role="menu" style={{ top: 'calc(100% + 4px)', right: 0 }}>
              <button
                type="button"
                role="menuitem"
                className="g-menu-item"
                onClick={() => {
                  setPendingReturnFocus(moreBtnRef.current);
                  setMoreMenuOpen(false);
                  patchWorkbenchState({ healthOpen: true });
                }}
              >
                Repository Health Check...
              </button>
              <div className="g-menu-sep" />
              <button
                type="button"
                role="menuitem"
                className="g-menu-item"
                onClick={() => {
                  setMoreMenuOpen(false);
                  openQuickPick('command');
                }}
              >
                Grove Command Palette...
              </button>
            </div>
          ) : null}
        </div>
      </div>
    </header>
  );
}
