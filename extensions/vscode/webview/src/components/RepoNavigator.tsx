import { useEffect, useLayoutEffect, useMemo, useRef, useState, type CSSProperties } from 'react';
import {
  AllCommitsIcon,
  BranchIcon,
  ChevronDownIcon,
  ChevronRightIcon,
  CompareIcon,
  FolderIcon,
  HostLinuxIcon,
  HostMacIcon,
  HostWindowsIcon,
  LocalChangesIcon,
  MergeIcon,
  PushIcon,
  RebaseIcon,
  RemoteGlobeIcon,
  StashIcon,
  TagIcon,
  TrashIcon,
} from '../icons/GroveIcons';
import {
  getActiveGitFlow,
  getCurrentBranch,
  getWorkbenchState,
  hasFlowBranchActive,
  makeContextKey,
  patchWorkbenchState,
  updatePaneSizes,
  useEffectiveRepoPath,
  useWorkbenchSlice,
} from '../store/useWorkbenchStore';
import {
  matchGitFlowBranch,
  type BranchInfo,
  type CheckoutOutcome,
  type GitFlowKind,
  type StashItem,
  type TagInfo,
} from '../types';
import { confirmAction, getBranchOpConflict, notify, rpc } from '../vscodeApi';
import { SplitResizer } from './SplitResizer';
import { setPendingReturnFocus, useDismiss, useFocusTrap } from './useDismiss';

export interface RepoNavigatorProps {
  onRefresh: () => void;
}

type BranchTreeNode = {
  key: string;
  label: string;
  folder: boolean;
  branch?: BranchInfo;
  children: BranchTreeNode[];
};

function buildBranchTree(branches: BranchInfo[]): BranchTreeNode[] {
  const root: BranchTreeNode[] = [];
  const folderMap = new Map<string, BranchTreeNode>();

  for (const b of branches) {
    const parts = b.Name.split('/');
    let list = root;
    let prefix = '';
    for (let i = 0; i < parts.length - 1; i++) {
      prefix = prefix ? `${prefix}/${parts[i]}` : parts[i];
      let folder = folderMap.get(prefix);
      if (!folder) {
        folder = { key: `dir:${prefix}`, label: parts[i], folder: true, children: [] };
        folderMap.set(prefix, folder);
        list.push(folder);
      }
      list = folder.children;
    }
    list.push({
      key: `br:${b.FullRef || b.Name}`,
      label: parts[parts.length - 1],
      folder: false,
      branch: b,
      children: [],
    });
  }
  return root;
}

function capitalize(s: string): string {
  return s ? s[0].toUpperCase() + s.slice(1) : s;
}

function RailHostIcon({ kind, os }: { kind?: string; os?: string }) {
  const low = (os || '').toLowerCase();
  if (kind === 'ssh' || low === 'linux') return <HostLinuxIcon size={10} />;
  if (low === 'windows') return <HostWindowsIcon size={10} />;
  if (low === 'darwin' || low === 'macos') return <HostMacIcon size={10} />;
  return <RemoteGlobeIcon size={10} />;
}

export function RepoNavigator({ onRefresh }: RepoNavigatorProps) {
  const repoPath = useEffectiveRepoPath();
  const repoName = useWorkbenchSlice('repoName');
  const hostId = useWorkbenchSlice('hostId');
  const hostName = useWorkbenchSlice('hostName');
  const hostKind = useWorkbenchSlice('hostKind');
  const init = useWorkbenchSlice('init');
  const mode = useWorkbenchSlice('mode');
  const snapshot = useWorkbenchSlice('snapshot');
  const snapshotRevision = useWorkbenchSlice('snapshotRevision');
  const tags = useWorkbenchSlice('tags');
  const compareA = useWorkbenchSlice('compareA');
  const compareB = useWorkbenchSlice('compareB');
  const paneSizes = useWorkbenchSlice('paneSizes');
  const isRemoteHost = Boolean(hostId && hostId !== 'local');
  const hostOs = init && (init.hostId || 'local') === (hostId || 'local') ? init.hostOs : undefined;

  const [filter, setFilter] = useState('');
  const [flowMenuOpen, setFlowMenuOpen] = useState(false);
  const [collapsedDirs, setCollapsedDirs] = useState<Record<string, boolean>>({});
  const [sectionsOpen, setSectionsOpen] = useState({
    branches: true,
    remotes: false,
    tags: false,
    stashes: true,
  });
  const [contextMenu, setContextMenu] = useState<{
    branch: BranchInfo;
    x: number;
    y: number;
  } | null>(null);
  const [dropPrompt, setDropPrompt] = useState<{
    source: string;
    target: string;
    contextKey: string;
  } | null>(null);
  const [stashSwitchPrompt, setStashSwitchPrompt] = useState<{
    branch: BranchInfo;
    hostId: string;
    repoPath: string;
    contextKey: string;
  } | null>(null);
  const [reapplyAfterSwitch, setReapplyAfterSwitch] = useState(true);
  const [dragTarget, setDragTarget] = useState<string | null>(null);

  const railRef = useRef<HTMLElement>(null);
  const flowMenuRef = useRef<HTMLDivElement>(null);
  const flowBtnRef = useRef<HTMLButtonElement>(null);
  const contextMenuRef = useRef<HTMLDivElement>(null);
  const dropPromptRef = useRef<HTMLDivElement>(null);
  const stashSwitchPromptRef = useRef<HTMLDivElement>(null);
  const tagsLoadedKeyRef = useRef<string>('');

  useDismiss(flowMenuOpen, () => setFlowMenuOpen(false), flowMenuRef);
  useDismiss(Boolean(contextMenu), () => setContextMenu(null), contextMenuRef);
  useDismiss(Boolean(dropPrompt), () => setDropPrompt(null));
  useFocusTrap(Boolean(dropPrompt), dropPromptRef);
  useDismiss(Boolean(stashSwitchPrompt), () => setStashSwitchPrompt(null));
  useFocusTrap(Boolean(stashSwitchPrompt), stashSwitchPromptRef);

  useEffect(() => {
    setStashSwitchPrompt(null);
  }, [hostId, repoPath]);

  useLayoutEffect(() => {
    const el = contextMenuRef.current;
    if (!contextMenu || !el) return;
    const rect = el.getBoundingClientRect();
    const pad = 8;
    const maxX = Math.max(pad, window.innerWidth - rect.width - pad);
    const maxY = Math.max(pad, window.innerHeight - rect.height - pad);
    el.style.left = `${Math.max(pad, Math.min(contextMenu.x, maxX))}px`;
    el.style.top = `${Math.max(pad, Math.min(contextMenu.y, maxY))}px`;
  }, [contextMenu]);

  // Lazy-load tags only when the Tags section is expanded and snapshot did not populate them.
  useEffect(() => {
    if (!sectionsOpen.tags || !repoPath) return;
    if (snapshot?.Tags && snapshot.Tags.length > 0) return;
    const loadKey = `${hostId || 'local'}\0${repoPath}:${snapshotRevision}`;
    if (tagsLoadedKeyRef.current === loadKey) return;
    const ctrl = new AbortController();
    rpc<TagInfo[] | { tags?: TagInfo[] }>('repo.loadTags', { repoPath }, ctrl.signal)
      .then((res) => {
        if (ctrl.signal.aborted) return;
        tagsLoadedKeyRef.current = loadKey;
        const loadedTags = Array.isArray(res) ? res : (res?.tags ?? []);
        patchWorkbenchState({ tags: loadedTags });
      })
      .catch(() => {
        // Tags load on background lane; failures are non-fatal.
      });
    return () => ctrl.abort();
  }, [sectionsOpen.tags, hostId, repoPath, snapshot?.Tags, snapshotRevision]);

  const flowCfg = snapshot?.Flow;
  const activeFlow = getActiveGitFlow(snapshot);
  const isFlowActive = hasFlowBranchActive(snapshot);
  const currentBranch = getCurrentBranch(snapshot);

  const q = filter.trim().toLowerCase();

  const { localTree, remoteBranches, filteredTags, filteredStashes } = useMemo(() => {
    const allBranches = snapshot?.Branches ?? [];
    const locals = allBranches.filter(
      (b) => !b.IsRemote && (!q || b.Name.toLowerCase().includes(q)),
    );
    const remotes = allBranches.filter(
      (b) => b.IsRemote && (!q || b.Name.toLowerCase().includes(q)),
    );
    const fTags = (tags ?? []).filter((t) => !q || t.Name.toLowerCase().includes(q));
    const fStashes = (snapshot?.Stashes ?? []).filter(
      (s) => !q || s.Message.toLowerCase().includes(q) || s.Ref.toLowerCase().includes(q),
    );
    return {
      localTree: buildBranchTree(locals),
      remoteBranches: remotes,
      filteredTags: fTags,
      filteredStashes: fStashes,
    };
  }, [snapshot?.Branches, snapshot?.Stashes, tags, q]);

  function extractCheckoutOutcome(raw: unknown): CheckoutOutcome | undefined {
    if (!raw || typeof raw !== 'object') return undefined;
    const rec = raw as { outcome?: CheckoutOutcome; Kind?: CheckoutOutcome['Kind'] };
    return rec.outcome ?? (rec.Kind ? (rec as CheckoutOutcome) : undefined);
  }

  async function confirmStashSwitch() {
    const prompt = stashSwitchPrompt;
    if (!prompt) return;
    setStashSwitchPrompt(null);
    const isSameContext = () => {
      const cur = getWorkbenchState();
      return makeContextKey(cur.hostId, cur.repoPath, cur.worktreePath) === prompt.contextKey;
    };
    if (!isSameContext()) return;
    const reapply = reapplyAfterSwitch;
    patchWorkbenchState({ stashSwitchReapply: reapply });
    try {
      const retryRaw = await rpc('branch.stashAndSwitch', {
        hostId: prompt.hostId,
        repoPath: prompt.repoPath,
        target: prompt.branch.Name,
        reapplyStash: reapply,
      });
      if (!isSameContext()) return;
      const retryOutcome = extractCheckoutOutcome(retryRaw);
      if (retryOutcome?.Kind === 'held_by_worktree') {
        notify(
          'warn',
          `Branch '${prompt.branch.Name}' is already checked out`,
          retryOutcome.WorktreePath ? `Held by worktree: ${retryOutcome.WorktreePath}` : undefined,
        );
        return;
      }
      if (retryOutcome?.Kind === 'needs_stash') {
        notify('warn', `Cannot switch to ${prompt.branch.Name}`, 'Working tree still has uncommitted changes.');
        return;
      }
      if (retryOutcome?.HasConflicts) {
        notify(
          'warn',
          `Switched to ${prompt.branch.Name} with stash conflicts`,
          retryOutcome.ReapplyError || 'Resolve conflicts in Local Changes. Your stash is preserved.',
        );
        patchWorkbenchState({
          mode: 'changes',
          ...(retryOutcome.ConflictFiles?.[0]
            ? { selectedTarget: { filePath: retryOutcome.ConflictFiles[0], staged: false } }
            : {}),
        });
        onRefresh();
        return;
      }
      if (retryOutcome?.ReapplyError) {
        notify('warn', `Switched to ${prompt.branch.Name} (stash preserved)`, retryOutcome.ReapplyError);
        onRefresh();
        return;
      }
      notify(
        'info',
        retryOutcome?.Reapplied
          ? `Switched to ${prompt.branch.Name} and reapplied changes`
          : `Stashed changes and switched to ${prompt.branch.Name}`,
      );
      onRefresh();
    } catch (retryErr) {
      if (!isSameContext()) return;
      notify(
        'error',
        'Stash & switch failed',
        retryErr instanceof Error ? retryErr.message : String(retryErr),
      );
    }
  }

  async function checkoutBranch(branch: BranchInfo) {
    if (branch.IsCurrent) return;
    const originHostId = hostId || 'local';
    const originRepoPath = repoPath;
    const originContextKey = makeContextKey(originHostId, originRepoPath);
    const isSameContext = () => {
      const cur = getWorkbenchState();
      return makeContextKey(cur.hostId, cur.repoPath, cur.worktreePath) === originContextKey;
    };
    const reportHeld = (outcome: CheckoutOutcome) => {
      if (!isSameContext()) return;
      notify(
        'warn',
        `Branch '${branch.Name}' is already checked out`,
        outcome.WorktreePath ? `Held by worktree: ${outcome.WorktreePath}` : undefined,
      );
    };
    const openStashSwitchPrompt = () => {
      if (!isSameContext()) return;
      setReapplyAfterSwitch(getWorkbenchState().stashSwitchReapply);
      setStashSwitchPrompt({
        branch,
        hostId: originHostId,
        repoPath: originRepoPath,
        contextKey: originContextKey,
      });
    };
    try {
      const raw = await rpc('branch.checkout', {
        hostId: originHostId,
        repoPath: originRepoPath,
        target: branch.Name,
      });
      if (!isSameContext()) return;
      const outcome = extractCheckoutOutcome(raw);
      if (outcome?.Kind === 'needs_stash') {
        openStashSwitchPrompt();
        return;
      }
      if (outcome?.Kind === 'held_by_worktree') {
        reportHeld(outcome);
        return;
      }
      notify('info', `Checked out ${branch.Name}`);
      onRefresh();
    } catch (err) {
      if (!isSameContext()) return;
      const msg = err instanceof Error ? err.message : String(err);
      if (msg.toLowerCase().includes('dirty') || msg.toLowerCase().includes('uncommitted')) {
        openStashSwitchPrompt();
        return;
      }
      notify('error', `Checkout failed`, msg);
    }
  }

  async function deleteBranch(branch: BranchInfo, includeRemote: boolean) {
    const ok = await confirmAction(
      `Delete branch '${branch.Name}'?`,
      includeRemote ? 'Delete Local & Remote' : 'Delete Branch',
      includeRemote && branch.Upstream
        ? `Also deletes matching remote branch '${branch.Upstream}'.`
        : undefined,
    );
    if (!ok) return;
    try {
      const res = await rpc<{
        deletedLocal?: boolean;
        deletedRemote?: boolean;
        remoteRef?: string;
        remoteError?: string;
      }>('branch.delete', {
        repoPath,
        name: branch.Name,
        deleteRemote: includeRemote,
        upstream: branch.Upstream,
      });
      if (res?.remoteError) {
        notify(
          'warn',
          `Deleted local branch ${branch.Name}, but failed to delete remote`,
          res.remoteError,
        );
      } else {
        notify('info', `Deleted branch ${branch.Name}`);
      }
      onRefresh();
    } catch (err) {
      notify('error', 'Delete branch failed', err instanceof Error ? err.message : String(err));
    }
  }

  async function runBranchOp(
    opLabel: string,
    method: 'branch.merge' | 'branch.rebase' | 'branch.fastForward',
    params: Record<string, unknown>,
    summary: string,
  ) {
    try {
      const res = await rpc(method, params);
      const conflict = getBranchOpConflict(res);
      if (conflict) {
        notify('warn', `${opLabel} ${summary} paused with merge conflicts`, conflict.detail);
        patchWorkbenchState({
          mode: 'changes',
          ...(conflict.files?.[0]
            ? { selectedTarget: { filePath: conflict.files[0], staged: false } }
            : {}),
        });
      } else {
        notify('info', `${opLabel} ${summary} completed`);
      }
      onRefresh();
    } catch (err) {
      notify('error', `${opLabel} failed`, err instanceof Error ? err.message : String(err));
      onRefresh();
    }
  }

  async function runStashOp(method: 'stash.apply' | 'stash.pop' | 'stash.drop', stash: StashItem) {
    if (method === 'stash.drop') {
      const ok = await confirmAction(`Drop ${stash.Ref}?`, 'Drop Stash', stash.Message);
      if (!ok) return;
    }
    try {
      const res = await rpc(method, { repoPath, ref: stash.Ref });
      const conflict = getBranchOpConflict(res);
      if (conflict) {
        notify('warn', 'Stash applied with merge conflicts (stash preserved)', conflict.detail);
        patchWorkbenchState({
          mode: 'changes',
          ...(conflict.files?.[0]
            ? { selectedTarget: { filePath: conflict.files[0], staged: false } }
            : {}),
        });
      } else {
        const msg =
          method === 'stash.pop'
            ? `Applied and deleted ${stash.Ref}`
            : method === 'stash.apply'
              ? `Applied ${stash.Ref}`
              : `Dropped ${stash.Ref}`;
        notify('info', msg);
      }
      onRefresh();
    } catch (err) {
      notify('error', 'Stash action failed', err instanceof Error ? err.message : String(err));
      onRefresh();
    }
  }

  async function deleteTag(tag: TagInfo) {
    const ok = await confirmAction(`Delete tag '${tag.Name}'?`, 'Delete Tag');
    if (!ok) return;
    try {
      await rpc('branch.tagDelete', { repoPath, name: tag.Name });
      patchWorkbenchState({ tags: tags.filter((item) => item.Name !== tag.Name) });
      notify('info', `Deleted tag ${tag.Name}`);
      onRefresh();
    } catch (err) {
      notify('error', 'Delete tag failed', err instanceof Error ? err.message : String(err));
    }
  }

  function renderTree(nodes: BranchTreeNode[], depth: number) {
    return nodes.map((node) => {
      if (node.folder) {
        const closed = Boolean(collapsedDirs[node.key]);
        return (
          <div key={node.key}>
            <div
              className="g-tree-row"
              style={{ paddingLeft: 8 + depth * 12 }}
              onClick={() =>
                setCollapsedDirs((prev) => ({ ...prev, [node.key]: !prev[node.key] }))
              }
            >
              {closed ? <ChevronRightIcon size={9} /> : <ChevronDownIcon size={9} />}
              <FolderIcon size={12} />
              <span className="g-truncate" style={{ color: 'var(--g-fg-2)' }}>
                {node.label}/
              </span>
            </div>
            {!closed ? renderTree(node.children, depth + 1) : null}
          </div>
        );
      }

      const b = node.branch!;
      const matchedFlow = matchGitFlowBranch(flowCfg, b.Name);
      return (
        <div
          key={node.key}
          className={`g-tree-row ${b.IsCurrent ? 'is-selected' : ''} ${dragTarget === b.Name ? 'is-drop-target' : ''}`}
          style={{ paddingLeft: 10 + depth * 12 }}
          draggable
          onDragStart={(e) => e.dataTransfer.setData('text/plain', b.Name)}
          onDragOver={(e) => {
            e.preventDefault();
            setDragTarget(b.Name);
          }}
          onDragLeave={() => setDragTarget((cur) => (cur === b.Name ? null : cur))}
          onDrop={(e) => {
            e.preventDefault();
            setDragTarget(null);
            const source = e.dataTransfer.getData('text/plain');
            if (source && source !== b.Name) {
              setDropPrompt({ source, target: b.Name, contextKey: makeContextKey(hostId, repoPath) });
            }
          }}
          onDoubleClick={() => checkoutBranch(b)}
          onContextMenu={(e) => {
            e.preventDefault();
            setContextMenu({ branch: b, x: e.clientX, y: e.clientY });
          }}
        >
          <BranchIcon size={11} />
          <span
            className="g-truncate"
            style={{
              flex: 1,
              fontWeight: b.IsCurrent ? 600 : 400,
              color: matchedFlow && b.IsCurrent ? 'var(--g-pine)' : undefined,
            }}
            title={b.Name}
          >
            {node.label}
          </span>
          {b.IsCurrent ? <span className="g-badge g-badge--pine">HEAD</span> : null}
          {!b.IsCurrent && (b.Ahead > 0 || b.Behind > 0) ? (
            <span className="g-mono" style={{ fontSize: 10, color: 'var(--g-fg-3)' }}>
              {b.Behind > 0 ? `↓${b.Behind}` : ''}
              {b.Ahead > 0 ? `↑${b.Ahead}` : ''}
            </span>
          ) : null}
        </div>
      );
    });
  }

  const changesCount = snapshot?.Changes?.length ?? 0;
  const hasCompare = Boolean(compareA && compareB);

  const railStyle = {
    width: paneSizes.railWidth,
    '--g-rail-w': `${paneSizes.railWidth}px`,
  } as CSSProperties;

  return (
    <aside ref={railRef} className="g-rail" aria-label="Repo Navigator" style={railStyle}>
      {/* 32px Sub-header: [remote host badge] + [repo name] + [LFS (N)] + [Flow ▾] */}
      <div className="g-subheader">
        <div style={{ display: 'flex', alignItems: 'center', gap: 6, minWidth: 0 }}>
          {isRemoteHost ? (
            <span
              className="g-badge g-badge--remote g-truncate"
              style={{ maxWidth: 108 }}
              title={`Remote host: ${hostName || hostId}`}
              data-testid="rail-remote-host-badge"
            >
              <RailHostIcon kind={hostKind} os={hostOs} />
              <span className="g-truncate">{hostName || hostId}</span>
            </span>
          ) : null}
          <span className="g-truncate" style={{ fontWeight: 600 }} title={repoName}>
            {repoName || 'Repository'}
          </span>
          {snapshot?.LFS?.Enabled ? (
            <span className="g-badge g-nums" title="Git LFS enabled">
              LFS ({snapshot.LFS.TotalFiles})
            </span>
          ) : null}
        </div>

        <div ref={flowMenuRef} style={{ position: 'relative' }}>
          <button
            ref={flowBtnRef}
            type="button"
            className={`g-flow-btn ${isFlowActive ? 'is-flow-active' : ''}`}
            data-flow-active={isFlowActive ? 'true' : 'false'}
            aria-haspopup="menu"
            aria-expanded={flowMenuOpen}
            onClick={() => setFlowMenuOpen((v) => !v)}
          >
            <span>Flow</span>
            <ChevronDownIcon size={9} />
          </button>

          {flowMenuOpen ? (
            <div
              className="g-popover"
              role="menu"
              aria-label="Git Flow menu"
              style={{ top: 'calc(100% + 4px)', right: 0 }}
            >
              {!flowCfg?.Initialized && !isFlowActive ? (
                <button
                  type="button"
                  role="menuitem"
                  className="g-menu-item g-menu-item--pine"
                  onClick={() => {
                    setPendingReturnFocus(flowBtnRef.current);
                    setFlowMenuOpen(false);
                    patchWorkbenchState({ gitFlowDialog: { mode: 'init' } });
                  }}
                >
                  Initialize Git Flow...
                </button>
              ) : (
                <>
                  {activeFlow ? (
                    <>
                      <button
                        type="button"
                        role="menuitem"
                        className="g-menu-item g-menu-item--pine"
                        onClick={() => {
                          setPendingReturnFocus(flowBtnRef.current);
                          setFlowMenuOpen(false);
                          patchWorkbenchState({
                            gitFlowDialog: {
                              mode: 'finish',
                              kind: activeFlow.kind,
                              name: activeFlow.name,
                              branch: activeFlow.branch,
                            },
                          });
                        }}
                      >
                        Finish {capitalize(activeFlow.kind)} &apos;{activeFlow.name}&apos;...
                      </button>
                      <div className="g-menu-sep" />
                    </>
                  ) : null}
                  {(['feature', 'release', 'hotfix'] as GitFlowKind[]).map((kind) => (
                    <button
                      key={kind}
                      type="button"
                      role="menuitem"
                      className="g-menu-item"
                      onClick={() => {
                        setPendingReturnFocus(flowBtnRef.current);
                        setFlowMenuOpen(false);
                        patchWorkbenchState({ gitFlowDialog: { mode: 'start', kind } });
                      }}
                    >
                      Start {capitalize(kind)}...
                    </button>
                  ))}
                  <div className="g-menu-sep" />
                  <button
                    type="button"
                    role="menuitem"
                    className="g-menu-item"
                    onClick={() => {
                      setPendingReturnFocus(flowBtnRef.current);
                      setFlowMenuOpen(false);
                      patchWorkbenchState({ gitFlowDialog: { mode: 'init' } });
                    }}
                  >
                    Configure Git Flow...
                  </button>
                </>
              )}
            </div>
          ) : null}
        </div>
      </div>

      {/* Mode navigation */}
      <nav className="g-nav-list" aria-label="Workbench views">
        <button
          type="button"
          className={`g-nav-item ${mode === 'changes' ? 'is-active' : ''}`}
          onClick={() => patchWorkbenchState({ mode: 'changes' })}
        >
          <LocalChangesIcon size={12} />
          <span style={{ flex: 1, textAlign: 'left' }}>Local Changes</span>
          <span className="g-badge g-nums">{changesCount}</span>
        </button>
        <button
          type="button"
          className={`g-nav-item ${mode === 'graph' ? 'is-active' : ''}`}
          onClick={() => patchWorkbenchState({ mode: 'graph' })}
        >
          <AllCommitsIcon size={12} />
          <span style={{ flex: 1, textAlign: 'left' }}>All Commits</span>
        </button>
        {hasCompare ? (
          <button
            type="button"
            className={`g-nav-item ${mode === 'compare' ? 'is-active' : ''}`}
            onClick={() => patchWorkbenchState({ mode: 'compare' })}
          >
            <CompareIcon size={12} />
            <span style={{ flex: 1, textAlign: 'left' }}>Compare A↔B</span>
          </button>
        ) : null}
      </nav>

      {/* Filter refs */}
      <div className="g-rail-search">
        <input
          aria-label="Filter refs"
          className="g-input"
          placeholder="Filter refs..."
          value={filter}
          onChange={(e) => setFilter(e.target.value)}
        />
      </div>

      {/* Refs Scroll Tree */}
      <div className="g-rail-scroll">
        {/* Local Branches */}
        <button
          type="button"
          className="g-section-header"
          onClick={() => setSectionsOpen((s) => ({ ...s, branches: !s.branches }))}
        >
          {sectionsOpen.branches ? <ChevronDownIcon size={9} /> : <ChevronRightIcon size={9} />}
          <span>Branches</span>
        </button>
        {sectionsOpen.branches ? renderTree(localTree, 0) : null}

        {/* Remotes */}
        <button
          type="button"
          className="g-section-header"
          style={{ marginTop: 6 }}
          onClick={() => setSectionsOpen((s) => ({ ...s, remotes: !s.remotes }))}
        >
          {sectionsOpen.remotes ? <ChevronDownIcon size={9} /> : <ChevronRightIcon size={9} />}
          <span>Remotes ({remoteBranches.length})</span>
        </button>
        {sectionsOpen.remotes
          ? remoteBranches.map((b) => (
              <div
                key={b.FullRef || b.Name}
                className="g-tree-row"
                style={{ paddingLeft: 14 }}
                onDoubleClick={() => checkoutBranch(b)}
              >
                <BranchIcon size={11} />
                <span className="g-truncate" title={b.Name}>
                  {b.Name}
                </span>
              </div>
            ))
          : null}

        {/* Tags */}
        <button
          type="button"
          className="g-section-header"
          style={{ marginTop: 6 }}
          onClick={() => setSectionsOpen((s) => ({ ...s, tags: !s.tags }))}
        >
          {sectionsOpen.tags ? <ChevronDownIcon size={9} /> : <ChevronRightIcon size={9} />}
          <span>Tags ({filteredTags.length})</span>
        </button>
        {sectionsOpen.tags
          ? filteredTags.map((t) => (
              <div key={t.Name} className="g-tree-row" style={{ paddingLeft: 14 }}>
                <TagIcon size={11} />
                <span className="g-truncate" style={{ flex: 1 }}>
                  {t.Name}
                </span>
                <button
                  type="button"
                  className="g-icon-btn"
                  aria-label={`Delete tag ${t.Name}`}
                  onClick={() => deleteTag(t)}
                >
                  <TrashIcon size={11} />
                </button>
              </div>
            ))
          : null}

        {/* Stashes */}
        <button
          type="button"
          className="g-section-header"
          style={{ marginTop: 6 }}
          onClick={() => setSectionsOpen((s) => ({ ...s, stashes: !s.stashes }))}
        >
          {sectionsOpen.stashes ? <ChevronDownIcon size={9} /> : <ChevronRightIcon size={9} />}
          <span>Stashes ({filteredStashes.length})</span>
        </button>
        {sectionsOpen.stashes
          ? filteredStashes.map((st) => (
              <div
                key={st.Ref}
                className="g-tree-row"
                style={{ paddingLeft: 14 }}
                title={st.Message}
              >
                <StashIcon size={11} />
                <span className="g-truncate" style={{ flex: 1 }}>
                  {st.Message || st.Ref}
                </span>
                <button
                  type="button"
                  style={{ height: 18, minHeight: 18, fontSize: 10 }}
                  title="Apply stash and keep it in Stashes"
                  onClick={() => runStashOp('stash.apply', st)}
                >
                  Apply
                </button>
                <button
                  type="button"
                  style={{ height: 18, minHeight: 18, fontSize: 10 }}
                  title="Apply stash and delete it if clean (git stash pop)"
                  aria-label={`Apply & Delete ${st.Ref}`}
                  onClick={() => runStashOp('stash.pop', st)}
                >
                  Apply &amp; Del
                </button>
                <button
                  type="button"
                  style={{ height: 18, minHeight: 18, fontSize: 10, color: 'var(--g-danger)' }}
                  title="Permanently delete this stash"
                  onClick={() => runStashOp('stash.drop', st)}
                >
                  Drop
                </button>
              </div>
            ))
          : null}
      </div>

      {/* Context Menu for Local Branch */}
      {contextMenu ? (
        <div
          ref={contextMenuRef}
          className="g-popover"
          role="menu"
          style={{
            position: 'fixed',
            top: Math.max(8, Math.min(contextMenu.y, window.innerHeight - 240)),
            left: Math.max(8, Math.min(contextMenu.x, window.innerWidth - 200)),
          }}
        >
          {(() => {
            const b = contextMenu.branch;
            const flow = matchGitFlowBranch(flowCfg, b.Name);
            return (
              <>
                {!b.IsCurrent ? (
                  <button
                    type="button"
                    role="menuitem"
                    className="g-menu-item"
                    onClick={() => {
                      setContextMenu(null);
                      checkoutBranch(b);
                    }}
                  >
                    Checkout &apos;{b.Name}&apos;
                  </button>
                ) : null}
                <button
                  type="button"
                  role="menuitem"
                  className="g-menu-item"
                  onClick={() => {
                    setContextMenu(null);
                    patchWorkbenchState({ pushDialog: { preferredBranch: b.Name } });
                  }}
                >
                  <PushIcon size={12} />
                  <span>Push &apos;{b.Name}&apos;…</span>
                </button>
                {!b.IsCurrent ? (
                  <>
                    <button
                      type="button"
                      role="menuitem"
                      className="g-menu-item"
                      onClick={() => {
                        setContextMenu(null);
                        patchWorkbenchState({
                          mergeRebaseDialog: {
                            mode: 'merge',
                            source: b.Name,
                            target: currentBranch?.Name || 'HEAD',
                            sourceIsRemote: b.IsRemote,
                          },
                        });
                      }}
                    >
                      <MergeIcon size={12} />
                      <span>Merge into {currentBranch?.Name || 'HEAD'}…</span>
                    </button>
                    <button
                      type="button"
                      role="menuitem"
                      className="g-menu-item"
                      onClick={() => {
                        setContextMenu(null);
                        patchWorkbenchState({
                          mergeRebaseDialog: {
                            mode: 'rebase',
                            source: currentBranch?.Name || 'HEAD',
                            target: b.Name,
                            targetIsRemote: b.IsRemote,
                          },
                        });
                      }}
                    >
                      <RebaseIcon size={12} />
                      <span>Rebase onto {b.Name}…</span>
                    </button>
                    <button
                      type="button"
                      role="menuitem"
                      className="g-menu-item"
                      onClick={() => {
                        setContextMenu(null);
                        runBranchOp(
                          'Fast-Forward',
                          'branch.fastForward',
                          { repoPath, target: b.Name },
                          `'${b.Name}'`,
                        );
                      }}
                    >
                      Fast-Forward to {b.Name}
                    </button>
                  </>
                ) : null}
                {flow ? (
                  <>
                    <div className="g-menu-sep" />
                    <button
                      type="button"
                      role="menuitem"
                      className="g-menu-item g-menu-item--pine"
                      onClick={() => {
                        setContextMenu(null);
                        patchWorkbenchState({
                          gitFlowDialog: {
                            mode: 'finish',
                            kind: flow.kind,
                            name: flow.name,
                            branch: flow.branch,
                          },
                        });
                      }}
                    >
                      Finish {capitalize(flow.kind)} &apos;{flow.name}&apos;...
                    </button>
                  </>
                ) : null}
                {!b.IsCurrent ? (
                  <>
                    <div className="g-menu-sep" />
                    <button
                      type="button"
                      role="menuitem"
                      className="g-menu-item g-menu-item--danger"
                      onClick={() => {
                        setContextMenu(null);
                        deleteBranch(b, false);
                      }}
                    >
                      <TrashIcon size={11} />
                      <span>Delete &apos;{b.Name}&apos;...</span>
                    </button>
                    {b.Upstream ? (
                      <button
                        type="button"
                        role="menuitem"
                        className="g-menu-item g-menu-item--danger"
                        onClick={() => {
                          setContextMenu(null);
                          deleteBranch(b, true);
                        }}
                      >
                        <TrashIcon size={11} />
                        <span>Delete Local &amp; Remote...</span>
                      </button>
                    ) : null}
                  </>
                ) : null}
              </>
            );
          })()}
        </div>
      ) : null}

      {/* Stash & Switch Confirmation Modal */}
      {stashSwitchPrompt ? (
        <div
          className="g-backdrop"
          role="dialog"
          aria-modal="true"
          aria-label="Uncommitted Changes"
          onClick={() => setStashSwitchPrompt(null)}
        >
          <div
            ref={stashSwitchPromptRef}
            className="g-modal"
            style={{ maxWidth: 420 }}
            onClick={(e) => e.stopPropagation()}
          >
            <div className="g-modal-header">
              <strong>Uncommitted Changes</strong>
            </div>
            <div className="g-modal-body" style={{ display: 'flex', flexDirection: 'column', gap: 10 }}>
              <div className="g-mono" style={{ fontSize: 11.5 }}>
                {currentBranch?.Name || 'HEAD'} → {stashSwitchPrompt.branch.Name}
              </div>
              <label style={{ display: 'flex', alignItems: 'center', gap: 6, fontSize: 12, cursor: 'pointer' }}>
                <input
                  type="checkbox"
                  checked={reapplyAfterSwitch}
                  onChange={(e) => setReapplyAfterSwitch(e.target.checked)}
                />
                <span>Reapply changes after switching</span>
              </label>
              <div style={{ fontSize: 11.5, color: 'var(--g-fg-2)' }}>
                {reapplyAfterSwitch
                  ? 'Local edits (including untracked files) will be stashed, switched, and reapplied. If conflicts occur, the stash is preserved.'
                  : 'Local edits (including untracked files) will be stashed before switching.'}
              </div>
              <div style={{ display: 'flex', justifyContent: 'flex-end', gap: 8 }}>
                <button
                  type="button"
                  className="g-btn-secondary"
                  onClick={() => setStashSwitchPrompt(null)}
                >
                  Cancel
                </button>
                <button type="button" className="g-btn-primary" onClick={confirmStashSwitch}>
                  {reapplyAfterSwitch ? 'Stash & Reapply' : 'Stash & Switch'}
                </button>
              </div>
            </div>
          </div>
        </div>
      ) : null}

      {/* Drag-and-drop Merge / Rebase Popover */}
      {dropPrompt ? (
        <div
          className="g-backdrop"
          role="dialog"
          aria-modal="true"
          aria-label="Branch Action"
          onClick={() => setDropPrompt(null)}
        >
          <div
            ref={dropPromptRef}
            className="g-modal"
            style={{ maxWidth: 420 }}
            onClick={(e) => e.stopPropagation()}
          >
            <div className="g-modal-header">
              <strong>Branch Action</strong>
            </div>
            <div className="g-modal-body">
              <div className="g-mono" style={{ fontSize: 11.5 }}>
                {dropPrompt.source} → {dropPrompt.target}
              </div>
              <div style={{ display: 'flex', flexWrap: 'wrap', gap: 8 }}>
                <button
                  type="button"
                  className="g-btn-primary"
                  onClick={() => {
                    const { source, target, contextKey } = dropPrompt;
                    setDropPrompt(null);
                    const cur = getWorkbenchState();
                    if (makeContextKey(cur.hostId, cur.repoPath, cur.worktreePath) !== contextKey) {
                      notify('warn', 'Repository changed — cancelled merge');
                      return;
                    }
                    patchWorkbenchState({
                      mergeRebaseDialog: {
                        mode: 'merge',
                        source,
                        target,
                        useExplicitTarget: true,
                      },
                    });
                  }}
                >
                  <MergeIcon size={12} />
                  <span>
                    Merge {dropPrompt.source} into {dropPrompt.target}
                  </span>
                </button>
                <button
                  type="button"
                  className="g-btn-secondary"
                  onClick={() => {
                    const { source, target, contextKey } = dropPrompt;
                    setDropPrompt(null);
                    const cur = getWorkbenchState();
                    if (makeContextKey(cur.hostId, cur.repoPath, cur.worktreePath) !== contextKey) {
                      notify('warn', 'Repository changed — cancelled rebase');
                      return;
                    }
                    patchWorkbenchState({
                      mergeRebaseDialog: {
                        mode: 'rebase',
                        source,
                        target,
                        useExplicitTarget: true,
                      },
                    });
                  }}
                >
                  <RebaseIcon size={12} />
                  <span>
                    Rebase {dropPrompt.source} onto {dropPrompt.target}
                  </span>
                </button>
                <button
                  type="button"
                  className="g-btn-secondary"
                  onClick={() => setDropPrompt(null)}
                >
                  Cancel
                </button>
              </div>
            </div>
          </div>
        </div>
      ) : null}

      {/* Col 2 Drag Resizer */}
      <SplitResizer
        orientation="vertical"
        label="Resize Repo Navigator"
        className="g-rail-resizer"
        value={paneSizes.railWidth}
        min={180}
        max={480}
        minOther={320}
        getContainer={() => railRef.current?.parentElement ?? null}
        onPreview={(px) => {
          if (railRef.current) {
            railRef.current.style.setProperty('--g-rail-w', `${px}px`);
            railRef.current.style.width = `${px}px`;
          }
        }}
        onCommit={(px) => updatePaneSizes({ railWidth: Math.round(px) })}
      />
    </aside>
  );
}
