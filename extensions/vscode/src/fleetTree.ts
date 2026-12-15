import * as path from 'node:path';
import * as vscode from 'vscode';
import type {
  ActiveRepoContext,
  FleetFilter,
  HiddenEntry,
  HostSnapshot,
  RepoOperationKind,
  RepoSortMode,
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

export interface PinnedRepoEntry {
  repo: RepoSummary;
  groupName: string;
  hostId: string;
  host?: HostSnapshot;
}

export type FleetTreeNode =
  | { kind: 'onboarding'; action: 'addRoot' | 'openConfig' }
  | { kind: 'pinnedSection'; items: PinnedRepoEntry[] }
  | { kind: 'hiddenSection'; entries: HiddenEntry[] }
  | { kind: 'hiddenEntry'; entry: HiddenEntry }
  | { kind: 'host'; host: HostSnapshot }
  | { kind: 'hostStatus'; host: HostSnapshot }
  | { kind: 'group'; name: string; repos: RepoSummary[]; hostId?: string; host?: HostSnapshot }
  | {
      kind: 'repo';
      repo: RepoSummary;
      groupName: string;
      hostId?: string;
      host?: HostSnapshot;
      inPinnedSection?: boolean;
    }
  | {
      kind: 'worktree';
      repo: RepoSummary;
      worktree: WorktreeInfo;
      hostId?: string;
      host?: HostSnapshot;
      inPinnedSection?: boolean;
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

/**
 * Scores repository activity for "active" sorting, matching internal/app/workspace_filter.go:
 * in-progress op > dirty > behind > ahead > health warn/error > clean.
 */
export function repoActivityRank(repo: RepoSummary, op?: RepoOperationKind): number {
  let score = 0;
  if (op) {
    score += 16;
  }
  if (repoIsDirty(repo)) {
    score += 8;
  }
  if (repo.Behind > 0) {
    score += 4;
  }
  if (repo.Ahead > 0) {
    score += 2;
  }
  if (repoHasHealthWarning(repo)) {
    score += 1;
  }
  return score;
}

export function buildFleetGroups(
  repos: RepoSummary[],
  filter: FleetFilter,
  groupOrder?: string[],
  sortMode: RepoSortMode = 'group',
  operations?: Record<string, RepoOperationKind>,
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

  const groups = orderedNames.map((name) => ({
    name,
    repos: [...(byGroup.get(name) ?? [])],
  }));

  if (sortMode === 'active' && groups.length > 0) {
    const rankOf = (repo: RepoSummary): number => repoActivityRank(repo, operations?.[repo.Path]);
    for (const g of groups) {
      g.repos.sort((a, b) => rankOf(b) - rankOf(a));
    }
    groups.sort((a, b) => {
      const ra = a.repos.length > 0 ? rankOf(a.repos[0]) : 0;
      const rb = b.repos.length > 0 ? rankOf(b.repos[0]) : 0;
      return rb - ra;
    });
  }

  return groups;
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

function isWindowsStylePath(p: string): boolean {
  const trimmed = p.trim();
  return /^[a-zA-Z]:[\\/]/.test(trimmed) || trimmed.startsWith('\\\\');
}

function normalizeAnyPathForCompare(p: string, caseFold: boolean): string {
  const trimmed = p.trim();
  if (!trimmed) {
    return '';
  }
  const isUnc = trimmed.startsWith('\\\\');
  let slash = trimmed.replace(/\\/g, '/');
  if (/^[a-zA-Z]:/.test(slash)) {
    const rest = slash.slice(2);
    slash = slash.slice(0, 2) + (rest ? path.posix.normalize(rest) : '');
  } else if (isUnc) {
    slash = '//' + path.posix.normalize('/' + slash.slice(2)).replace(/^\/+/, '');
  } else {
    slash = path.posix.normalize(slash);
  }
  if (slash.length > 1 && slash.endsWith('/') && !/^[a-zA-Z]:\/$/.test(slash)) {
    slash = slash.slice(0, -1);
  }
  return caseFold ? slash.toLowerCase() : slash;
}

export function sameNormalizedRepoPath(a: string, b: string): boolean {
  const win = isWindowsStylePath(a) || isWindowsStylePath(b);
  const na = normalizeAnyPathForCompare(a, win);
  const nb = normalizeAnyPathForCompare(b, win);
  return na !== '' && na === nb;
}

function shouldCollapseSingleGroup(groups: readonly FleetGroupSection[]): boolean {
  return groups.length === 1 && groups[0].name === 'other';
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

function isAnyPathInside(candidatePath: string, containerPath: string): boolean {
  const win = isWindowsStylePath(candidatePath) || isWindowsStylePath(containerPath);
  const candidate = normalizeAnyPathForCompare(candidatePath, win);
  const container = normalizeAnyPathForCompare(containerPath, win);
  if (!candidate || !container) {
    return false;
  }
  if (candidate === container) {
    return true;
  }
  const suffix = container.endsWith('/') ? container : container + '/';
  return candidate.startsWith(suffix);
}

/**
 * Finds the repo & worktree owning `filePath`, picking the longest matching root
 * so nested worktrees beat parent directories.
 */
export function findOwningRepoForPath(
  repos: RepoSummary[],
  filePath: string,
  crossPlatform = false,
): ActiveRepoContext | undefined {
  if (!filePath) {
    return undefined;
  }
  const contains = crossPlatform ? isAnyPathInside : isPathInside;
  const matchLength = crossPlatform
    ? (p: string) => normalizeAnyPathForCompare(p, isWindowsStylePath(p)).length
    : (p: string) => normalizePathForCompare(p).length;
  let best: { matchLen: number; ctx: ActiveRepoContext } | undefined;

  for (const repo of repos) {
    if (repo.Path && contains(filePath, repo.Path)) {
      const len = matchLength(repo.Path);
      if (!best || len > best.matchLen) {
        best = {
          matchLen: len,
          ctx: { repoPath: repo.Path, worktreePath: repo.Path, repoName: repo.Name },
        };
      }
    }
    for (const wt of repo.Worktrees ?? []) {
      if (wt.Path && contains(filePath, wt.Path)) {
        const len = matchLength(wt.Path);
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
  private repoSort: RepoSortMode = 'group';
  private hostScope = '';
  private pinnedByHost = new Map<string, string[]>();
  private hiddenEntries: HiddenEntry[] = [];
  private groupOrder: string[] = [];
  private hasConfiguredRoots = true;
  private activeHostId = LOCAL_HOST_ID;
  private activeWorktreePath = '';

  get currentFilter(): FleetFilter {
    return this.filter;
  }

  get currentRepoSort(): RepoSortMode {
    return this.repoSort;
  }

  get currentHostScope(): string {
    return this.hostScope;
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

  isRepoPinned(repoPath: string, hostId?: string): boolean {
    const hid = normalizeHostId(hostId);
    const list = this.pinnedByHost.get(hid);
    if (!list || list.length === 0) {
      return false;
    }
    return list.some((p) => sameNormalizedRepoPath(p, repoPath));
  }

  scopedHiddenEntries(): HiddenEntry[] {
    if (!this.hostScope) {
      return [...this.hiddenEntries];
    }
    return this.hiddenEntries.filter((e) => normalizeHostId(e.hostId) === this.hostScope);
  }

  scopedPinnedEntries(): PinnedRepoEntry[] {
    const pinned: PinnedRepoEntry[] = [];
    const scope = this.isMultiHost ? this.hostScope : '';

    const collectForHost = (hostId: string, hostRepos: RepoSummary[], host?: HostSnapshot): void => {
      if (scope && hostId !== scope) {
        return;
      }
      for (const repo of hostRepos) {
        if (!matchesFleetFilter(repo, this.filter)) {
          continue;
        }
        if (this.isRepoPinned(repo.Path, hostId)) {
          pinned.push({
            repo,
            groupName: repo.Group?.trim() || 'other',
            hostId,
            host,
          });
        }
      }
    };

    if (this.hosts.length === 0) {
      collectForHost(LOCAL_HOST_ID, this.repos);
    } else {
      let sawLocal = false;
      for (const host of this.hosts) {
        if (host.isLocal || host.meta.id === LOCAL_HOST_ID) {
          sawLocal = true;
          const localRepos = host.repos.length > 0 ? host.repos : this.repos;
          collectForHost(LOCAL_HOST_ID, localRepos, host);
        } else {
          collectForHost(host.meta.id, host.repos, host);
        }
      }
      if (!sawLocal) {
        collectForHost(LOCAL_HOST_ID, this.repos);
      }
    }

    if (this.repoSort === 'active' && pinned.length > 1) {
      const rankOf = (entry: PinnedRepoEntry): number => {
        const ops = entry.hostId === LOCAL_HOST_ID ? this.operations : entry.host?.repoOperations;
        return repoActivityRank(entry.repo, ops?.[entry.repo.Path]);
      };
      pinned.sort((a, b) => rankOf(b) - rankOf(a));
    }

    return pinned;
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

  resolveOwningRepoPath(repoPath: string, hostId?: string): string {
    if (!repoPath) {
      return repoPath;
    }
    const remote = isRemoteHostId(hostId);
    const sourceRepos = remote ? (this.getHost(hostId)?.repos ?? []) : this.repos;
    return findOwningRepoForPath(sourceRepos, repoPath, remote)?.repoPath ?? repoPath;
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
    if (localHost && (localHost.repos.length > 0 || (localHost.hiddenEntries?.length ?? 0) > 0)) {
      this.repos = localHost.repos;
    }
    if (this.hostScope && (!this.isMultiHost || !hosts.some((h) => h.meta.id === this.hostScope))) {
      this.hostScope = '';
    }
    let hasHiddenField = false;
    const aggregatedHidden: HiddenEntry[] = [];
    for (const h of hosts) {
      const hid = normalizeHostId(h.meta.id);
      if (Array.isArray(h.pinnedRepos)) {
        this.pinnedByHost.set(hid, [...h.pinnedRepos]);
      } else if (Array.isArray(h.config?.pinnedRepos)) {
        this.pinnedByHost.set(hid, [...h.config.pinnedRepos]);
      }
      if (Array.isArray(h.hiddenEntries)) {
        hasHiddenField = true;
        aggregatedHidden.push(...h.hiddenEntries);
      }
    }
    if (hasHiddenField) {
      this.hiddenEntries = aggregatedHidden;
    }
    this._onDidChangeTreeData.fire(undefined);
  }

  setRepos(
    repos: RepoSummary[],
    hasConfiguredRoots = true,
    groupOrder?: string[],
    meta?: {
      repoSort?: RepoSortMode;
      pinnedRepos?: string[];
      hiddenEntries?: HiddenEntry[];
    },
  ): void {
    this.repos = repos;
    this.hasConfiguredRoots = hasConfiguredRoots;
    if (groupOrder) {
      this.groupOrder = groupOrder;
    }
    if (meta?.repoSort === 'group' || meta?.repoSort === 'active') {
      this.repoSort = meta.repoSort;
    }
    if (Array.isArray(meta?.pinnedRepos)) {
      this.pinnedByHost.set(LOCAL_HOST_ID, [...meta.pinnedRepos]);
    }
    if (Array.isArray(meta?.hiddenEntries)) {
      this.hiddenEntries = [...meta.hiddenEntries];
    }
    if (this.hosts.length > 0) {
      this.hosts = this.hosts.map((h) =>
        h.isLocal || h.meta.id === LOCAL_HOST_ID ? { ...h, repos } : h,
      );
    }
    this._onDidChangeTreeData.fire(undefined);
  }

  setHostScope(hostId: string): void {
    const trimmed = hostId.trim();
    const next = trimmed === 'all' ? '' : trimmed;
    if (next && !this.hosts.some((h) => h.meta.id === next)) {
      return;
    }
    if (this.hostScope === next) {
      return;
    }
    this.hostScope = next;
    this._onDidChangeTreeData.fire(undefined);
  }

  setRepoSort(mode: RepoSortMode): void {
    if (mode !== 'group' && mode !== 'active') {
      return;
    }
    if (this.repoSort === mode) {
      return;
    }
    this.repoSort = mode;
    this._onDidChangeTreeData.fire(undefined);
  }

  setPinnedRepos(pinnedRepos: string[], hostId?: string): void {
    this.pinnedByHost.set(normalizeHostId(hostId), [...pinnedRepos]);
    this._onDidChangeTreeData.fire(undefined);
  }

  setHiddenEntries(entries: HiddenEntry[]): void {
    this.hiddenEntries = [...entries];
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
    const sourceRepos = hid === LOCAL_HOST_ID ? this.repos : (host?.repos ?? []);
    const ops = hid === LOCAL_HOST_ID ? this.operations : host?.repoOperations;

    for (const group of buildFleetGroups(sourceRepos, this.filter, this.groupOrder, this.repoSort, ops)) {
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
    if (
      element.kind === 'host' ||
      element.kind === 'onboarding' ||
      element.kind === 'pinnedSection' ||
      element.kind === 'hiddenSection'
    ) {
      return undefined;
    }
    if (element.kind === 'hiddenEntry') {
      const entries = this.scopedHiddenEntries();
      return entries.length > 0 ? { kind: 'hiddenSection', entries } : undefined;
    }
    if (element.kind === 'hostStatus') {
      if (this.isMultiHost && this.hostScope === element.host.meta.id) {
        return undefined;
      }
      return { kind: 'host', host: element.host };
    }
    if (element.kind === 'worktree') {
      return {
        kind: 'repo',
        repo: element.repo,
        groupName: element.repo.Group?.trim() || 'other',
        ...(element.hostId ? { hostId: element.hostId } : {}),
        ...(element.host ? { host: element.host } : {}),
        ...(element.inPinnedSection ? { inPinnedSection: true } : {}),
      };
    }
    if (element.kind === 'repo') {
      if (element.inPinnedSection) {
        const items = this.scopedPinnedEntries();
        return items.length > 0 ? { kind: 'pinnedSection', items } : undefined;
      }
      const hid = normalizeHostId(element.hostId);
      const host = element.host ?? this.getHost(hid);
      const sourceRepos = hid === LOCAL_HOST_ID ? this.repos : (host?.repos ?? []);
      const ops = hid === LOCAL_HOST_ID ? this.operations : host?.repoOperations;
      const groups = buildFleetGroups(sourceRepos, this.filter, this.groupOrder, this.repoSort, ops);
      const hostWrapped = this.isMultiHost && !this.hostScope;
      if (shouldCollapseSingleGroup(groups)) {
        return hostWrapped && host ? { kind: 'host', host } : undefined;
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
      return hostWrapped && host ? { kind: 'host', host } : undefined;
    }
    if (element.kind === 'group') {
      if (this.isMultiHost && !this.hostScope) {
        const host = element.host ?? this.getHost(element.hostId);
        return host ? { kind: 'host', host } : undefined;
      }
      return undefined;
    }
    return undefined;
  }

  private buildHostBodyChildren(host: HostSnapshot): FleetTreeNode[] {
    const children: FleetTreeNode[] = [];
    if (host.status !== 'online') {
      children.push({ kind: 'hostStatus', host });
    }
    const hostRepos = host.isLocal && host.repos.length === 0 ? this.repos : host.repos;
    const ops = host.isLocal ? this.operations : host.repoOperations;
    const groups = buildFleetGroups(hostRepos, this.filter, this.groupOrder, this.repoSort, ops);
    if (shouldCollapseSingleGroup(groups)) {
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

  getChildren(element?: FleetTreeNode): FleetTreeNode[] {
    if (!element) {
      const nodes: FleetTreeNode[] = [];
      const pinned = this.scopedPinnedEntries();
      const hidden = this.scopedHiddenEntries();

      if (pinned.length > 0) {
        nodes.push({ kind: 'pinnedSection', items: pinned });
      }

      // Multi-host mode: either scoped to one host or All Hosts top-level nodes.
      if (this.isMultiHost) {
        if (this.hostScope) {
          const scopedHost = this.getHost(this.hostScope);
          if (scopedHost) {
            nodes.push(...this.buildHostBodyChildren(scopedHost));
          }
        } else {
          for (const host of this.hosts) {
            nodes.push({ kind: 'host', host });
          }
        }
        if (hidden.length > 0) {
          nodes.push({ kind: 'hiddenSection', entries: hidden });
        }
        return nodes;
      }

      // Single-host zero-degradation: exact existing group -> repo -> worktree layout.
      if (this.repos.length === 0 && !this.hasConfiguredRoots && hidden.length === 0) {
        return [
          { kind: 'onboarding', action: 'addRoot' },
          { kind: 'onboarding', action: 'openConfig' },
        ];
      }
      const groups = buildFleetGroups(
        this.repos,
        this.filter,
        this.groupOrder,
        this.repoSort,
        this.operations,
      );
      if (groups.length === 0 && this.repos.length === 0 && hidden.length === 0) {
        return [
          { kind: 'onboarding', action: 'addRoot' },
          { kind: 'onboarding', action: 'openConfig' },
        ];
      }
      // Collapse group wrapper when there is only one unnamed/default group and no multi-group setup.
      if (shouldCollapseSingleGroup(groups)) {
        for (const repo of groups[0].repos) {
          nodes.push({ kind: 'repo', repo, groupName: groups[0].name });
        }
      } else {
        for (const g of groups) {
          nodes.push({ kind: 'group', name: g.name, repos: g.repos });
        }
      }
      if (hidden.length > 0) {
        nodes.push({ kind: 'hiddenSection', entries: hidden });
      }
      return nodes;
    }

    if (element.kind === 'pinnedSection') {
      return element.items.map((item) => ({
        kind: 'repo',
        repo: item.repo,
        groupName: item.groupName,
        ...(this.isMultiHost ? { hostId: item.hostId, host: item.host } : {}),
        inPinnedSection: true,
      }));
    }

    if (element.kind === 'hiddenSection') {
      return element.entries.map((entry) => ({ kind: 'hiddenEntry', entry }));
    }

    if (element.kind === 'host') {
      return this.buildHostBodyChildren(element.host);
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
        ...(element.inPinnedSection ? { inPinnedSection: true } : {}),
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

    if (element.kind === 'pinnedSection') {
      const item = new vscode.TreeItem('Pinned', vscode.TreeItemCollapsibleState.Expanded);
      item.id = 'section:pinned';
      item.contextValue = 'grovePinnedSection';
      item.description = `${element.items.length}`;
      item.iconPath = new vscode.ThemeIcon('pinned');
      return item;
    }

    if (element.kind === 'hiddenSection') {
      const item = new vscode.TreeItem(
        `Hidden (${element.entries.length})`,
        vscode.TreeItemCollapsibleState.Collapsed,
      );
      item.id = 'section:hidden';
      item.contextValue = 'groveHiddenSection';
      item.iconPath = new vscode.ThemeIcon('eye-closed');
      return item;
    }

    if (element.kind === 'hiddenEntry') {
      const { entry } = element;
      const item = new vscode.TreeItem(
        entry.label || entry.value,
        vscode.TreeItemCollapsibleState.None,
      );
      item.id = `hidden:${entry.hostId}:${entry.isDir ? 'dir' : 'repo'}:${entry.value}`;
      item.contextValue = 'groveHiddenEntry';
      const descParts: string[] = [];
      if (this.isMultiHost && !this.hostScope) {
        const host = this.getHost(entry.hostId);
        descParts.push(host?.meta.name || entry.hostId);
      }
      descParts.push(entry.isDir ? 'group/dir' : 'repo');
      item.description = descParts.join(' · ');
      item.tooltip = `${entry.value}\nClick to unhide`;
      item.iconPath = new vscode.ThemeIcon(entry.isDir ? 'folder' : 'repo');
      item.command = {
        command: 'grove.unhideEntry',
        title: 'Unhide',
        arguments: [element],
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
      const idPrefix = element.inPinnedSection ? 'pinned:' : '';
      item.id = isRemote ? `${idPrefix}repo:${hid}:${repo.Path}` : `${idPrefix}repo:${repo.Path}`;
      const pinned = this.isRepoPinned(repo.Path, hid);
      item.contextValue = isRemote
        ? pinned
          ? 'grove.repo.remote.pinned'
          : 'grove.repo.remote'
        : pinned
          ? 'groveRepo.pinned'
          : 'groveRepo';
      const op = isRemote ? host?.repoOperations?.[repo.Path] : this.operations[repo.Path];
      const baseDesc = formatRepoDescription(repo, op);
      item.description =
        element.inPinnedSection && this.isMultiHost && !this.hostScope && host
          ? `[${host.meta.name || host.meta.id}] · ${baseDesc}`
          : baseDesc;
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
    const wtPrefix = element.inPinnedSection ? 'pinned:' : '';
    item.id = isRemote ? `${wtPrefix}wt:${hid}:${worktree.Path}` : `${wtPrefix}wt:${worktree.Path}`;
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
