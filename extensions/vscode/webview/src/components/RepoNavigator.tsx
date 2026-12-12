import { useEffect, useMemo, useRef, useState } from 'react';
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
  RebaseIcon,
  RemoteGlobeIcon,
  StashIcon,
  TagIcon,
  TrashIcon,
} from '../icons/GroveIcons';
import {
  getActiveGitFlow,
  getCurrentBranch,
  hasFlowBranchActive,
  patchWorkbenchState,
  useEffectiveRepoPath,
  useWorkbenchSlice,
} from '../store/useWorkbenchStore';
import {
  matchGitFlowBranch,
  type BranchInfo,
  type GitFlowKind,
  type StashItem,
  type TagInfo,
} from '../types';
import { confirmAction, notify, rpc } from '../vscodeApi';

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
  } | null>(null);
  const [dragTarget, setDragTarget] = useState<string | null>(null);

  const railRef = useRef<HTMLElement>(null);
  const resizerRef = useRef<HTMLDivElement>(null);
  const tagsLoadedKeyRef = useRef<string>('');

  // Lazy-load tags only when the Tags section is expanded and snapshot did not populate them.
  useEffect(() => {
    if (!sectionsOpen.tags || !repoPath) return;
    if (snapshot?.Tags && snapshot.Tags.length > 0) return;
    const loadKey = `${repoPath}:${snapshotRevision}`;
    if (tagsLoadedKeyRef.current === loadKey) return;
    tagsLoadedKeyRef.current = loadKey;
    const ctrl = new AbortController();
    rpc<TagInfo[] | { tags?: TagInfo[] }>('repo.loadTags', { repoPath }, ctrl.signal)
      .then((res) => {
        const loadedTags = Array.isArray(res) ? res : (res?.tags ?? []);
        patchWorkbenchState({ tags: loadedTags });
      })
      .catch(() => {
        // Tags load on background lane; failures are non-fatal.
      });
    return () => ctrl.abort();
  }, [sectionsOpen.tags, repoPath, snapshot?.Tags, snapshotRevision]);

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

  // Direct CSS variable drag resize — zero React re-renders during drag
  function handleResizeStart(e: React.PointerEvent<HTMLDivElement>) {
    e.preventDefault();
    const startX = e.clientX;
    const startW = railRef.current?.getBoundingClientRect().width ?? 232;
    resizerRef.current?.classList.add('is-dragging');

    const onMove = (ev: PointerEvent) => {
      const next = Math.max(180, Math.min(340, startW + (ev.clientX - startX)));
      if (railRef.current) {
        railRef.current.style.setProperty('--g-rail-w', `${next}px`);
        railRef.current.style.width = `${next}px`;
      }
    };
    const onUp = () => {
      resizerRef.current?.classList.remove('is-dragging');
      window.removeEventListener('pointermove', onMove);
      window.removeEventListener('pointerup', onUp);
    };
    window.addEventListener('pointermove', onMove);
    window.addEventListener('pointerup', onUp);
  }

  async function checkoutBranch(branch: BranchInfo) {
    if (branch.IsCurrent) return;
    try {
      await rpc('branch.checkout', { repoPath, target: branch.Name });
      notify('info', `Checked out ${branch.Name}`);
      onRefresh();
    } catch (err) {
      const msg = err instanceof Error ? err.message : String(err);
      if (msg.toLowerCase().includes('dirty') || msg.toLowerCase().includes('uncommitted')) {
        const ok = await confirmAction(
          `Working tree has uncommitted changes`,
          'Stash & Switch',
          `Stash your local changes and switch to '${branch.Name}'?`,
        );
        if (ok) {
          await rpc('branch.stashAndSwitch', { repoPath, target: branch.Name });
          notify('info', `Stashed changes and switched to ${branch.Name}`);
          onRefresh();
        }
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
      await rpc('branch.delete', {
        repoPath,
        name: branch.Name,
        deleteRemote: includeRemote,
        upstream: branch.Upstream,
      });
      notify('info', `Deleted branch ${branch.Name}`);
      onRefresh();
    } catch (err) {
      notify('error', 'Delete branch failed', err instanceof Error ? err.message : String(err));
    }
  }

  async function runBranchOp(
    opLabel: string,
    method: 'branch.merge' | 'branch.rebase' | 'branch.fastForward',
    target: string,
  ) {
    try {
      const params =
        method === 'branch.merge'
          ? { repoPath, source: target }
          : method === 'branch.rebase'
            ? { repoPath, onto: target }
            : { repoPath, branch: target, target };
      await rpc(method, params);
      notify('info', `${opLabel} '${target}' completed`);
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
      await rpc(method, { repoPath, ref: stash.Ref });
      notify('info', `${method.replace('stash.', 'Stash ')} succeeded`);
      onRefresh();
    } catch (err) {
      notify('error', 'Stash action failed', err instanceof Error ? err.message : String(err));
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
              setDropPrompt({ source, target: b.Name });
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

  return (
    <aside ref={railRef} className="g-rail" aria-label="Repo Navigator">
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

        <div style={{ position: 'relative' }}>
          <button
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
                  onClick={() => runStashOp('stash.apply', st)}
                >
                  Apply
                </button>
                <button
                  type="button"
                  style={{ height: 18, minHeight: 18, fontSize: 10, color: 'var(--g-danger)' }}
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
          className="g-popover"
          role="menu"
          style={{
            position: 'fixed',
            top: contextMenu.y,
            left: contextMenu.x,
          }}
          onMouseLeave={() => setContextMenu(null)}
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
                {!b.IsCurrent ? (
                  <>
                    <button
                      type="button"
                      role="menuitem"
                      className="g-menu-item"
                      onClick={() => {
                        setContextMenu(null);
                        runBranchOp('Merge', 'branch.merge', b.Name);
                      }}
                    >
                      <MergeIcon size={12} />
                      <span>Merge into {currentBranch?.Name || 'HEAD'}</span>
                    </button>
                    <button
                      type="button"
                      role="menuitem"
                      className="g-menu-item"
                      onClick={() => {
                        setContextMenu(null);
                        runBranchOp('Rebase', 'branch.rebase', b.Name);
                      }}
                    >
                      <RebaseIcon size={12} />
                      <span>Rebase onto {b.Name}</span>
                    </button>
                    <button
                      type="button"
                      role="menuitem"
                      className="g-menu-item"
                      onClick={() => {
                        setContextMenu(null);
                        runBranchOp('Fast-Forward', 'branch.fastForward', b.Name);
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

      {/* Drag-and-drop Merge / Rebase Popover */}
      {dropPrompt ? (
        <div className="g-backdrop" onClick={() => setDropPrompt(null)}>
          <div className="g-modal" style={{ maxWidth: 360 }} onClick={(e) => e.stopPropagation()}>
            <div className="g-modal-header">
              <strong>Branch Action</strong>
            </div>
            <div className="g-modal-body">
              <div className="g-mono" style={{ fontSize: 11.5 }}>
                {dropPrompt.source} → {dropPrompt.target}
              </div>
              <div style={{ display: 'flex', gap: 8 }}>
                <button
                  type="button"
                  className="g-btn-primary"
                  onClick={() => {
                    const src = dropPrompt.source;
                    setDropPrompt(null);
                    runBranchOp('Merge', 'branch.merge', src);
                  }}
                >
                  <MergeIcon size={12} />
                  <span>Merge</span>
                </button>
                <button
                  type="button"
                  className="g-btn-secondary"
                  onClick={() => {
                    const tgt = dropPrompt.target;
                    setDropPrompt(null);
                    runBranchOp('Rebase', 'branch.rebase', tgt);
                  }}
                >
                  <RebaseIcon size={12} />
                  <span>Rebase</span>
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
      <div
        ref={resizerRef}
        className="g-rail-resizer"
        role="separator"
        aria-orientation="vertical"
        aria-label="Resize Repo Navigator"
        onPointerDown={handleResizeStart}
      />
    </aside>
  );
}
