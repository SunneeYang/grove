import * as path from 'node:path';
import * as vscode from 'vscode';
import type {
  ActiveRepoContext,
  FleetFilter,
  HostSnapshot,
  RepoOperationKind,
  RepoSummary,
  WorktreeInfo,
} from '../shared/protocol.js';

export const LOCAL_HOST_ID = 'local';

export function normalizeHostId(hostId?: string): string {
  const trimmed = hostId?.trim();
  return trimmed ? trimmed : LOCAL_HOST_ID;
}

export function isRemoteHostId(hostId?: string): boolean {
  return normalizeHostId(hostId) !== LOCAL_HOST_ID;
}

/**
 * Cross-OS path basename helper that splits on both `/` and `\` so Windows
 * paths like `D:\work\app` display `app` cleanly on macOS and Linux.
 */
export function remoteBasename(p: string): string {
  const trimmed = p.replace(/[\\/]+$/, '');
  if (!trimmed) {
    return p;
  }
  const parts = trimmed.split(/[\\/]/);
  return parts[parts.length - 1] || trimmed;
}

export function repoCompositeKey(hostId: string | undefined, repoPath: string): string {
  const hid = normalizeHostId(hostId);
  if (hid === LOCAL_HOST_ID) {
    return `${LOCAL_HOST_ID}\0${normalizePathForCompare(repoPath)}`;
  }
  return `${hid}\0${repoPath.trim()}`;
}

export interface FleetGroupSection {
  name: string;
  repos: RepoSummary[];
}

export interface HostRepoEntry {
  repo: RepoSummary;
  host?: HostSnapshot;
  hostId: string;
}

export type FleetTreeNode =
  | { kind: 'onboarding'; action: 'addRoot' | 'openConfig' }
  | { kind: 'host'; host: HostSnapshot }
  | { kind: 'hostStatus'; host: HostSnapshot }
  | { kind: 'group'; name: string; repos: RepoSummary[]; hostId?: string; host?: HostSnapshot }
  | { kind: 'repo'; repo: RepoSummary; groupName: string; hostId?: string; host?: HostSnapshot }
  | {
      kind: 'worktree';
      repo: RepoSummary;
      worktree: WorktreeInfo;
      hostId?: string;
      host?: HostSnapshot;
    };

export function repoIsDirty(repo: RepoSummary): boolean {
  const localDirty = repo.StagedCount + repo.UnstagedCount + repo.UntrackedCount > 0;
  if (localDirty) {
    return true;
  }
  return Boolean(repo.Worktrees?.some((wt) => wt.IsDirty));
}

export function repoHasHealthWarning(repo: RepoSummary): boolean {
  return repo.HealthStatus === 'warn' || repo.HealthStatus === 'error';
}

export function linkedWorktrees(repo: RepoSummary): WorktreeInfo[] {
  return (repo.Worktrees ?? []).filter((wt) => !wt.IsMain);
}

export function matchesFleetFilter(repo: RepoSummary, filter: FleetFilter): boolean {
  switch (filter) {
    case 'dirty':
      return repoIsDirty(repo);
    case 'worktree':
      return repo.WorktreeCount >= 2 || (repo.Worktrees?.length ?? 0) >= 2;
    case 'health':
      return repoHasHealthWarning(repo);
    case 'all':
    default:
      return true;
  }
}

export function buildFleetGroups(
  repos: RepoSummary[],
  filter: FleetFilter,
  groupOrder?: string[],
): FleetGroupSection[] {
  const byGroup = new Map<string, RepoSummary[]>();
  for (const repo of repos) {
    if (!matchesFleetFilter(repo, filter)) {
      continue;
    }
    const groupName = repo.Group?.trim() || 'other';
    const list = byGroup.get(groupName);
    if (list) {
      list.push(repo);
    } else {
      byGroup.set(groupName, [repo]);
    }
  }

  const orderedNames: string[] = [];
  if (groupOrder && groupOrder.length > 0) {
    for (const name of groupOrder) {
      if (byGroup.has(name) && !orderedNames.includes(name)) {
        orderedNames.push(name);
      }
    }
  }
  for (const name of byGroup.keys()) {
    if (!orderedNames.includes(name)) {
      orderedNames.push(name);
    }
  }

  return orderedNames.map((name) => ({
    name,
    repos: byGroup.get(name) ?? [],
  }));
}

export function formatRepoDescription(repo: RepoSummary, operation?: RepoOperationKind): string {
  const parts: string[] = [];
  const branchLabel = repo.Detached
    ? `@${(repo.HeadSHA || 'HEAD').slice(0, 7)}`
    : repo.Branch || 'HEAD';
  parts.push(branchLabel);

  const dirtyTotal = repo.StagedCount + repo.UnstagedCount + repo.UntrackedCount;
  if (dirtyTotal > 0) {
    parts.push(`*${dirtyTotal}`);
  }
  if (repo.Behind > 0 || repo.Ahead > 0) {
    const sync: string[] = [];
    if (repo.Behind > 0) {
      sync.push(`-${repo.Behind}`);
    }
    if (repo.Ahead > 0) {
      sync.push(`+${repo.Ahead}`);
    }
    parts.push(sync.join('/'));
  }
  if (operation) {
    parts.push(operation.toUpperCase());
  }
  if (repo.HealthStatus === 'error') {
    parts.push('health:err');
  } else if (repo.HealthStatus === 'warn') {
    parts.push('health:warn');
  }
  return parts.join(' · ');
}

export function formatWorktreeBadges(wt: WorktreeInfo): string[] {
  const badges: string[] = [wt.IsMain ? 'main' : 'WT'];
  if (wt.IsDirty) {
    badges.push('dirty');
  }
  if (wt.IsMerged) {
    badges.push('merged');
  }
  if (wt.IsPrunable) {
    badges.push('prunable');
  }
  if (wt.Locked) {
    badges.push('locked');
  }
  return badges;
}

function normalizePathForCompare(p: string): string {
  const resolved = path.resolve(p);
  return process.platform === 'win32' ? resolved.toLowerCase() : resolved;
}

function isPathInside(candidatePath: string, containerPath: string): boolean {
  const candidate = normalizePathForCompare(candidatePath);
  const container = normalizePathForCompare(containerPath);
  if (candidate === container) {
    return true;
  }
  const suffix = container.endsWith(path.sep) ? container : container + path.sep;
  return candidate.startsWith(suffix);
}

/**
 * Finds the repo & worktree owning `filePath`, picking the longest matching root
 * so nested worktrees beat parent directories.
 */
export function findOwningRepoForPath(
  repos: RepoSummary[],
  filePath: string,
): ActiveRepoContext | undefined {
  if (!filePath) {
    return undefined;
  }
  let best: { matchLen: number; ctx: ActiveRepoContext } | undefined;

  for (const repo of repos) {
    if (repo.Path && isPathInside(filePath, repo.Path)) {
      const len = normalizePathForCompare(repo.Path).length;
      if (!best || len > best.matchLen) {
        best = {
          matchLen: len,
          ctx: { repoPath: repo.Path, worktreePath: repo.Path, repoName: repo.Name },
        };
      }
    }
    for (const wt of repo.Worktrees ?? []) {
      if (wt.Path && isPathInside(filePath, wt.Path)) {
        const len = normalizePathForCompare(wt.Path).length;
        if (!best || len > best.matchLen) {
          best = {
            matchLen: len,
            ctx: { repoPath: repo.Path, worktreePath: wt.Path, repoName: repo.Name },
          };
        }
      }
    }
  }

  return best?.ctx;
}

/**
 * Plan C Col 1 TreeDataProvider: exclusively owns `Workspaces & Worktrees`.
 * Never duplicates Col 2 repo navigation items (branches, tags, stashes).
 */
export class FleetTreeProvider implements vscode.TreeDataProvider<FleetTreeNode> {
  private readonly _onDidChangeTreeData = new vscode.EventEmitter<FleetTreeNode | undefined>();
  readonly onDidChangeTreeData = this._onDidChangeTreeData.event;

  private hosts: HostSnapshot[] = [];
  private repos: RepoSummary[] = [];
  private operations: Record<string, RepoOperationKind> = {};
  private filter: FleetFilter = 'all';
  private groupOrder: string[] = [];
  private hasConfiguredRoots = true;
  private activeHostId = LOCAL_HOST_ID;
  private activeWorktreePath = '';

  get currentFilter(): FleetFilter {
    return this.filter;
  }

  get allHosts(): readonly HostSnapshot[] {
    return this.hosts;
  }

  get isMultiHost(): boolean {
    return this.hosts.length > 1;
  }

  get allRepos(): readonly RepoSummary[] {
    return this.repos;
  }

  allRepoEntries(): HostRepoEntry[] {
    if (this.hosts.length === 0) {
      return this.repos.map((repo) => ({ repo, hostId: LOCAL_HOST_ID }));
    }
    const entries: HostRepoEntry[] = [];
    for (const host of this.hosts) {
      const hostRepos = host.isLocal && host.repos.length === 0 ? this.repos : host.repos;
      for (const repo of hostRepos) {
        entries.push({ repo, host, hostId: host.meta.id });
      }
    }
    return entries;
  }

  getHost(hostId?: string): HostSnapshot | undefined {
    const hid = normalizeHostId(hostId);
    return this.hosts.find((h) => h.meta.id === hid);
  }

  getRepoByPath(repoPath: string, hostId?: string): RepoSummary | undefined {
    const hid = normalizeHostId(hostId);
    const targetKey = repoCompositeKey(hid, repoPath);
    if (hid === LOCAL_HOST_ID) {
      const localMatch = this.repos.find(
        (r) => repoCompositeKey(LOCAL_HOST_ID, r.Path) === targetKey,
      );
      if (localMatch) {
        return localMatch;
      }
    }
    const host = this.getHost(hid);
    if (host) {
      return host.repos.find((r) => repoCompositeKey(hid, r.Path) === targetKey);
    }
    return undefined;
  }

  setHosts(hosts: HostSnapshot[]): void {
    this.hosts = hosts;
    const localHost = hosts.find((h) => h.isLocal || h.meta.id === LOCAL_HOST_ID);
    if (localHost && localHost.repos.length > 0) {
      this.repos = localHost.repos;
    }
    this._onDidChangeTreeData.fire(undefined);
  }

  setRepos(repos: RepoSummary[], hasConfiguredRoots = true, groupOrder?: string[]): void {
    this.repos = repos;
    this.hasConfiguredRoots = hasConfiguredRoots;
    if (groupOrder) {
      this.groupOrder = groupOrder;
    }
    if (this.hosts.length > 0) {
      this.hosts = this.hosts.map((h) =>
        h.isLocal || h.meta.id === LOCAL_HOST_ID ? { ...h, repos } : h,
      );
    }
    this._onDidChangeTreeData.fire(undefined);
  }

  updateRepo(updated: RepoSummary, hostId?: string): void {
    const hid = normalizeHostId(hostId);
    const targetKey = repoCompositeKey(hid, updated.Path);
    if (hid === LOCAL_HOST_ID) {
      const idx = this.repos.findIndex(
        (r) => repoCompositeKey(LOCAL_HOST_ID, r.Path) === targetKey,
      );
      if (idx >= 0) {
        this.repos = [...this.repos.slice(0, idx), updated, ...this.repos.slice(idx + 1)];
      } else {
        this.repos = [...this.repos, updated];
      }
    }
    if (this.hosts.length > 0) {
      this.hosts = this.hosts.map((h) => {
        if (h.meta.id !== hid) {
          return h;
        }
        const idx = h.repos.findIndex((r) => repoCompositeKey(hid, r.Path) === targetKey);
        const nextRepos =
          idx >= 0
            ? [...h.repos.slice(0, idx), updated, ...h.repos.slice(idx + 1)]
            : [...h.repos, updated];
        return { ...h, repos: nextRepos };
      });
    }
    this._onDidChangeTreeData.fire(undefined);
  }

  setOperations(operations: Record<string, RepoOperationKind>, hostId?: string): void {
    const hid = normalizeHostId(hostId);
    if (hid === LOCAL_HOST_ID) {
      this.operations = operations;
    }
    if (this.hosts.length > 0) {
      this.hosts = this.hosts.map((h) =>
        h.meta.id === hid ? { ...h, repoOperations: operations } : h,
      );
    }
    this._onDidChangeTreeData.fire(undefined);
  }

  setFilter(filter: FleetFilter): void {
    if (this.filter === filter) {
      return;
    }
    this.filter = filter;
    this._onDidChangeTreeData.fire(undefined);
  }

  setActiveWorktree(worktreePath: string, hostId?: string): void {
    const hid = normalizeHostId(hostId);
    if (this.activeWorktreePath === worktreePath && this.activeHostId === hid) {
      return;
    }
    this.activeHostId = hid;
    this.activeWorktreePath = worktreePath;
    this._onDidChangeTreeData.fire(undefined);
  }

  findNodeForWorktree(worktreePath: string, hostId?: string): FleetTreeNode | undefined {
    const hid = normalizeHostId(hostId);
    const targetKey = repoCompositeKey(hid, worktreePath);
    const host = this.getHost(hid);
    const sourceRepos =
      hid === LOCAL_HOST_ID
        ? this.repos
        : (host?.repos ?? []);

    for (const group of buildFleetGroups(sourceRepos, this.filter, this.groupOrder)) {
      for (const repo of group.repos) {
        if (repoCompositeKey(hid, repo.Path) === targetKey) {
          return {
            kind: 'repo',
            repo,
            groupName: group.name,
            ...(this.isMultiHost ? { hostId: hid, host } : {}),
          };
        }
        for (const wt of linkedWorktrees(repo)) {
          if (repoCompositeKey(hid, wt.Path) === targetKey) {
            return {
              kind: 'worktree',
              repo,
              worktree: wt,
              ...(this.isMultiHost ? { hostId: hid, host } : {}),
            };
          }
        }
      }
    }
    return undefined;
  }

  getParent(element: FleetTreeNode): FleetTreeNode | undefined {
    if (element.kind === 'host' || element.kind === 'onboarding') {
      return undefined;
    }
    if (element.kind === 'hostStatus') {
      return { kind: 'host', host: element.host };
    }
    if (element.kind === 'worktree') {
      return {
        kind: 'repo',
        repo: element.repo,
        groupName: element.repo.Group?.trim() || 'other',
        ...(element.hostId ? { hostId: element.hostId } : {}),
        ...(element.host ? { host: element.host } : {}),
      };
    }
    if (element.kind === 'repo') {
      const hid = normalizeHostId(element.hostId);
      const host = element.host ?? this.getHost(hid);
      const sourceRepos = hid === LOCAL_HOST_ID ? this.repos : (host?.repos ?? []);
      const groups = buildFleetGroups(sourceRepos, this.filter, this.groupOrder);
      if (groups.length === 1 && groups[0].name === 'other') {
        return this.isMultiHost && host ? { kind: 'host', host } : undefined;
      }
      if (groups.length <= 1 && !this.isMultiHost) {
        return undefined;
      }
      const match = groups.find((g) => g.name === element.groupName);
      if (match) {
        return {
          kind: 'group',
          name: match.name,
          repos: match.repos,
          ...(element.hostId ? { hostId: element.hostId } : {}),
          ...(host ? { host } : {}),
        };
      }
      return this.isMultiHost && host ? { kind: 'host', host } : undefined;
    }
    if (element.kind === 'group') {
      if (this.isMultiHost) {
        const host = element.host ?? this.getHost(element.hostId);
        return host ? { kind: 'host', host } : undefined;
      }
      return undefined;
    }
    return undefined;
  }

  getChildren(element?: FleetTreeNode): FleetTreeNode[] {
    if (!element) {
      // Multi-host mode: render top-level Host nodes (Local first, then configured remotes).
      if (this.isMultiHost) {
        return this.hosts.map((host) => ({ kind: 'host', host }));
      }

      // Single-host zero-degradation: exact existing group -> repo -> worktree layout.
      if (this.repos.length === 0 && !this.hasConfiguredRoots) {
        return [
          { kind: 'onboarding', action: 'addRoot' },
          { kind: 'onboarding', action: 'openConfig' },
        ];
      }
      const groups = buildFleetGroups(this.repos, this.filter, this.groupOrder);
      if (groups.length === 0 && this.repos.length === 0) {
        return [
          { kind: 'onboarding', action: 'addRoot' },
          { kind: 'onboarding', action: 'openConfig' },
        ];
      }
      // Collapse group wrapper when there is only one unnamed/default group and no multi-group setup.
      if (groups.length === 1 && groups[0].name === 'other') {
        return groups[0].repos.map((repo) => ({ kind: 'repo', repo, groupName: groups[0].name }));
      }
      return groups.map((g) => ({ kind: 'group', name: g.name, repos: g.repos }));
    }

    if (element.kind === 'host') {
      const host = element.host;
      const children: FleetTreeNode[] = [];
      if (host.status !== 'online') {
        children.push({ kind: 'hostStatus', host });
      }
      const hostRepos = host.isLocal && host.repos.length === 0 ? this.repos : host.repos;
      const groups = buildFleetGroups(hostRepos, this.filter, this.groupOrder);
      if (groups.length === 1 && groups[0].name === 'other') {
        for (const repo of groups[0].repos) {
          children.push({
            kind: 'repo',
            repo,
            groupName: groups[0].name,
            hostId: host.meta.id,
            host,
          });
        }
        return children;
      }
      for (const g of groups) {
        children.push({
          kind: 'group',
          name: g.name,
          repos: g.repos,
          hostId: host.meta.id,
          host,
        });
      }
      return children;
    }

    if (element.kind === 'group') {
      return element.repos.map((repo) => ({
        kind: 'repo',
        repo,
        groupName: element.name,
        ...(element.hostId ? { hostId: element.hostId } : {}),
        ...(element.host ? { host: element.host } : {}),
      }));
    }

    if (element.kind === 'repo') {
      return linkedWorktrees(element.repo).map((worktree) => ({
        kind: 'worktree',
        repo: element.repo,
        worktree,
        ...(element.hostId ? { hostId: element.hostId } : {}),
        ...(element.host ? { host: element.host } : {}),
      }));
    }

    return [];
  }

  getTreeItem(element: FleetTreeNode): vscode.TreeItem {
    if (element.kind === 'onboarding') {
      if (element.action === 'addRoot') {
        const item = new vscode.TreeItem(
          'Add Current Workspace Folder',
          vscode.TreeItemCollapsibleState.None,
        );
        item.contextValue = 'groveOnboarding';
        item.iconPath = new vscode.ThemeIcon('folder-opened');
        item.command = {
          command: 'grove.addCurrentWorkspaceRoot',
          title: 'Add Current Workspace Folder',
        };
        return item;
      }
      const item = new vscode.TreeItem(
        'Open ~/.config/grove/config.toml',
        vscode.TreeItemCollapsibleState.None,
      );
      item.contextValue = 'groveOnboarding';
      item.iconPath = new vscode.ThemeIcon('settings-gear');
      item.command = {
        command: 'grove.openConfig',
        title: 'Open Grove Config',
      };
      return item;
    }

    if (element.kind === 'host') {
      const { host } = element;
      const item = new vscode.TreeItem(
        host.meta.name || host.meta.id,
        vscode.TreeItemCollapsibleState.Expanded,
      );
      item.id = `host:${host.meta.id}`;
      item.contextValue = resolveHostContextValue(host);
      item.description = formatHostDescription(host, host.isLocal && host.repos.length === 0 ? this.repos : host.repos);
      item.tooltip = buildHostTooltip(host);
      item.iconPath = resolveHostIcon(host);
      return item;
    }

    if (element.kind === 'hostStatus') {
      const { host } = element;
      const label = formatHostStatusInlineLabel(host);
      const item = new vscode.TreeItem(label, vscode.TreeItemCollapsibleState.None);
      item.id = `hostStatus:${host.meta.id}`;
      item.contextValue = 'grove.host.status';
      item.tooltip = host.lastError || label;
      item.iconPath = resolveHostStatusInlineIcon(host);
      if (host.status === 'error' || host.status === 'offline' || host.status === 'reconnecting') {
        item.description = 'Click to reconnect';
        item.command = {
          command: 'grove.reconnectHost',
          title: 'Reconnect Host',
          arguments: [{ kind: 'host', host } satisfies FleetTreeNode],
        };
      }
      return item;
    }

    if (element.kind === 'group') {
      const item = new vscode.TreeItem(
        element.name,
        vscode.TreeItemCollapsibleState.Expanded,
      );
      item.id = element.hostId ? `group:${element.hostId}:${element.name}` : `group:${element.name}`;
      item.contextValue = 'groveGroup';
      item.description = `${element.repos.length}`;
      item.iconPath = new vscode.ThemeIcon('folder');
      return item;
    }

    if (element.kind === 'repo') {
      const { repo } = element;
      const hid = normalizeHostId(element.hostId);
      const isRemote = isRemoteHostId(hid);
      const host = element.host ?? this.getHost(hid);
      const wts = linkedWorktrees(repo);
      const collapsible =
        wts.length > 0
          ? vscode.TreeItemCollapsibleState.Collapsed
          : vscode.TreeItemCollapsibleState.None;
      const displayName = repo.Name || remoteBasename(repo.Path);
      const item = new vscode.TreeItem(displayName, collapsible);
      item.id = isRemote ? `repo:${hid}:${repo.Path}` : `repo:${repo.Path}`;
      item.contextValue = isRemote ? 'grove.repo.remote' : 'groveRepo';
      const op = isRemote ? host?.repoOperations?.[repo.Path] : this.operations[repo.Path];
      item.description = formatRepoDescription(repo, op);
      item.tooltip = buildRepoTooltip(repo, op, host);
      item.iconPath = resolveRepoIcon(repo, op, this.isActivePath(repo.Path, hid));
      item.command = {
        command: 'grove.openWorkbench',
        title: 'Open in Grove Workbench',
        arguments: [
          buildActiveRepoContext(repo, repo.Path, isRemote ? host : undefined),
        ],
      };
      return item;
    }

    const { repo, worktree } = element;
    const hid = normalizeHostId(element.hostId);
    const isRemote = isRemoteHostId(hid);
    const host = element.host ?? this.getHost(hid);
    const label =
      worktree.Branch ||
      (worktree.HeadSHA ? `@${worktree.HeadSHA.slice(0, 7)}` : remoteBasename(worktree.Path));
    const item = new vscode.TreeItem(label, vscode.TreeItemCollapsibleState.None);
    item.id = isRemote ? `wt:${hid}:${worktree.Path}` : `wt:${worktree.Path}`;
    item.contextValue = isRemote
      ? worktree.IsMain
        ? 'grove.worktree.main.remote'
        : 'grove.worktree.remote'
      : worktree.IsMain
        ? 'groveWorktreeMain'
        : 'groveWorktree';
    item.description = formatWorktreeBadges(worktree).join(' · ');
    item.tooltip = `${host && isRemote ? `[${host.meta.name}] ` : ''}${repo.Name || remoteBasename(repo.Path)} · ${label}\n${worktree.Path}`;
    item.iconPath = resolveWorktreeIcon(worktree, this.isActivePath(worktree.Path, hid));
    item.command = {
      command: 'grove.openWorkbench',
      title: 'Open Worktree in Grove Workbench',
      arguments: [
        buildActiveRepoContext(repo, worktree.Path, isRemote ? host : undefined),
      ],
    };
    return item;
  }

  dispose(): void {
    this._onDidChangeTreeData.dispose();
  }

  private isActivePath(p: string, hostId?: string): boolean {
    if (!this.activeWorktreePath) {
      return false;
    }
    return (
      repoCompositeKey(this.activeHostId, this.activeWorktreePath) ===
      repoCompositeKey(hostId, p)
    );
  }
}

export function buildActiveRepoContext(
  repo: RepoSummary,
  worktreePath: string,
  host?: HostSnapshot,
): ActiveRepoContext {
  const ctx: ActiveRepoContext = {
    repoPath: repo.Path,
    worktreePath,
    repoName: repo.Name || remoteBasename(repo.Path),
  };
  if (host && !host.isLocal && host.meta.id !== LOCAL_HOST_ID) {
    ctx.hostId = host.meta.id;
    ctx.hostName = host.meta.name || host.meta.id;
    ctx.hostKind = host.meta.kind;
    ctx.hostOs = host.meta.os;
    ctx.pathSep = host.meta.pathSep || '/';
  }
  return ctx;
}

function resolveHostContextValue(host: HostSnapshot): string {
  if (host.isLocal || host.meta.id === LOCAL_HOST_ID) {
    return 'grove.host.local';
  }
  if (host.meta.kind === 'ssh') {
    return host.versionBehind ? 'grove.host.ssh.behind' : 'grove.host.ssh';
  }
  return 'grove.host.peer';
}

function resolveHostIcon(host: HostSnapshot): vscode.ThemeIcon {
  if (
    host.status === 'connecting' ||
    host.status === 'bootstrapping' ||
    host.status === 'reconnecting'
  ) {
    return new vscode.ThemeIcon('sync~spin', new vscode.ThemeColor('list.warningForeground'));
  }
  const os = (host.meta.os || '').toLowerCase();
  const baseIcon =
    host.meta.kind === 'ssh' || os === 'linux'
      ? 'terminal-linux'
      : os === 'windows' || (!host.isLocal && host.meta.kind === 'peer')
        ? 'vm'
        : 'laptop';

  if (host.status === 'error') {
    return new vscode.ThemeIcon(baseIcon, new vscode.ThemeColor('list.errorForeground'));
  }
  if (host.status === 'offline') {
    return new vscode.ThemeIcon(baseIcon, new vscode.ThemeColor('disabledForeground'));
  }
  if (host.versionBehind) {
    return new vscode.ThemeIcon(baseIcon, new vscode.ThemeColor('list.warningForeground'));
  }
  return new vscode.ThemeIcon(baseIcon, new vscode.ThemeColor('testing.iconPassed'));
}

function formatHostDescription(host: HostSnapshot, repos: RepoSummary[]): string {
  const parts: string[] = [];
  if (host.status === 'online') {
    const dirtyCount = repos.filter((r) => repoIsDirty(r)).length;
    parts.push(dirtyCount > 0 ? `${repos.length} · *${dirtyCount}` : `${repos.length}`);
  } else if (host.status === 'reconnecting') {
    parts.push(host.retryInSec ? `Reconnecting (${host.retryInSec}s)…` : 'Reconnecting…');
  } else if (host.status === 'bootstrapping') {
    parts.push('Bootstrapping…');
  } else if (host.status === 'connecting') {
    parts.push('Connecting…');
  } else if (host.status === 'error') {
    parts.push('Error');
  } else {
    parts.push('Offline');
  }

  if (host.versionBehind && host.meta.version) {
    const shortVer = host.meta.version.replace(/^v/, '').split('.').slice(0, 2).join('.');
    parts.push(`v${shortVer} ↑`);
  }
  return parts.join(' · ');
}

function formatHostStatusInlineLabel(host: HostSnapshot): string {
  switch (host.status) {
    case 'bootstrapping':
      return 'Probing Linux server…';
    case 'connecting':
      return 'Connecting…';
    case 'reconnecting':
      return host.retryInSec
        ? `Connection lost · retrying in ${host.retryInSec}s…`
        : 'Connection lost · reconnecting…';
    case 'error':
      return host.lastError || 'Connection error';
    case 'offline':
    default:
      return host.lastError || 'Disconnected';
  }
}

function resolveHostStatusInlineIcon(host: HostSnapshot): vscode.ThemeIcon {
  if (host.status === 'error') {
    return new vscode.ThemeIcon('error', new vscode.ThemeColor('list.errorForeground'));
  }
  if (host.status === 'offline') {
    return new vscode.ThemeIcon('debug-disconnect', new vscode.ThemeColor('disabledForeground'));
  }
  return new vscode.ThemeIcon('warning', new vscode.ThemeColor('list.warningForeground'));
}

function buildHostTooltip(host: HostSnapshot): string {
  const lines = [
    `${host.meta.name || host.meta.id} (${host.isLocal ? 'Local' : host.meta.kind.toUpperCase()})`,
    `Status: ${host.status}`,
  ];
  if (host.meta.os || host.meta.arch) {
    lines.push(`Platform: ${[host.meta.os, host.meta.arch].filter(Boolean).join('/')}`);
  }
  if (host.meta.address) {
    lines.push(`Address: ${host.meta.address}`);
  }
  if (host.meta.version) {
    lines.push(`Grove: v${host.meta.version.replace(/^v/, '')}${host.versionBehind ? ' (upgrade available)' : ''}`);
  }
  if (host.lastError) {
    lines.push(`Error: ${host.lastError}`);
  }
  return lines.join('\n');
}

function resolveRepoIcon(
  repo: RepoSummary,
  op: RepoOperationKind | undefined,
  active: boolean,
): vscode.ThemeIcon {
  if (op || repo.HealthStatus === 'error') {
    return new vscode.ThemeIcon('error', new vscode.ThemeColor('list.errorForeground'));
  }
  if (repo.HealthStatus === 'warn') {
    return new vscode.ThemeIcon('warning', new vscode.ThemeColor('list.warningForeground'));
  }
  if (repoIsDirty(repo)) {
    return new vscode.ThemeIcon(
      'repo',
      new vscode.ThemeColor('gitDecoration.modifiedResourceForeground'),
    );
  }
  if (active) {
    return new vscode.ThemeIcon('repo', new vscode.ThemeColor('focusBorder'));
  }
  return new vscode.ThemeIcon('repo');
}

function resolveWorktreeIcon(wt: WorktreeInfo, active: boolean): vscode.ThemeIcon {
  if (wt.IsPrunable) {
    return new vscode.ThemeIcon('warning', new vscode.ThemeColor('list.warningForeground'));
  }
  if (wt.IsDirty) {
    return new vscode.ThemeIcon(
      'git-branch',
      new vscode.ThemeColor('gitDecoration.modifiedResourceForeground'),
    );
  }
  if (active) {
    return new vscode.ThemeIcon('git-branch', new vscode.ThemeColor('focusBorder'));
  }
  return new vscode.ThemeIcon('git-branch');
}

function buildRepoTooltip(repo: RepoSummary, op?: RepoOperationKind, host?: HostSnapshot): string {
  const name = repo.Name || remoteBasename(repo.Path);
  const hostPrefix = host && !host.isLocal ? `[${host.meta.name}] ` : '';
  const lines = [
    `${hostPrefix}${name} (${repo.Detached ? `detached @ ${repo.HeadSHA.slice(0, 7)}` : repo.Branch || 'HEAD'})`,
    repo.Path,
    `Staged: ${repo.StagedCount} · Unstaged: ${repo.UnstagedCount} · Untracked: ${repo.UntrackedCount}`,
  ];
  if (repo.Ahead > 0 || repo.Behind > 0) {
    lines.push(`Sync: behind ${repo.Behind}, ahead ${repo.Ahead}`);
  }
  if (op) {
    lines.push(`Operation in progress: ${op}`);
  }
  if (repo.LastError) {
    lines.push(`Error: ${repo.LastError}`);
  }
  return lines.join('\n');
}
