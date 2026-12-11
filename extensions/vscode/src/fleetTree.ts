import * as path from 'node:path';
import * as vscode from 'vscode';
import type {
  ActiveRepoContext,
  FleetFilter,
  RepoOperationKind,
  RepoSummary,
  WorktreeInfo,
} from '../shared/protocol.js';

export interface FleetGroupSection {
  name: string;
  repos: RepoSummary[];
}

export type FleetTreeNode =
  | { kind: 'onboarding'; action: 'addRoot' | 'openConfig' }
  | { kind: 'group'; name: string; repos: RepoSummary[] }
  | { kind: 'repo'; repo: RepoSummary; groupName: string }
  | { kind: 'worktree'; repo: RepoSummary; worktree: WorktreeInfo };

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

  private repos: RepoSummary[] = [];
  private operations: Record<string, RepoOperationKind> = {};
  private filter: FleetFilter = 'all';
  private groupOrder: string[] = [];
  private hasConfiguredRoots = true;
  private activeWorktreePath = '';

  get currentFilter(): FleetFilter {
    return this.filter;
  }

  get allRepos(): readonly RepoSummary[] {
    return this.repos;
  }

  getRepoByPath(repoPath: string): RepoSummary | undefined {
    const target = normalizePathForCompare(repoPath);
    return this.repos.find((r) => normalizePathForCompare(r.Path) === target);
  }

  setRepos(repos: RepoSummary[], hasConfiguredRoots = true, groupOrder?: string[]): void {
    this.repos = repos;
    this.hasConfiguredRoots = hasConfiguredRoots;
    if (groupOrder) {
      this.groupOrder = groupOrder;
    }
    this._onDidChangeTreeData.fire(undefined);
  }

  updateRepo(updated: RepoSummary): void {
    const target = normalizePathForCompare(updated.Path);
    const idx = this.repos.findIndex((r) => normalizePathForCompare(r.Path) === target);
    if (idx >= 0) {
      this.repos = [...this.repos.slice(0, idx), updated, ...this.repos.slice(idx + 1)];
    } else {
      this.repos = [...this.repos, updated];
    }
    this._onDidChangeTreeData.fire(undefined);
  }

  setOperations(operations: Record<string, RepoOperationKind>): void {
    this.operations = operations;
    this._onDidChangeTreeData.fire(undefined);
  }

  setFilter(filter: FleetFilter): void {
    if (this.filter === filter) {
      return;
    }
    this.filter = filter;
    this._onDidChangeTreeData.fire(undefined);
  }

  setActiveWorktree(worktreePath: string): void {
    if (this.activeWorktreePath === worktreePath) {
      return;
    }
    this.activeWorktreePath = worktreePath;
    this._onDidChangeTreeData.fire(undefined);
  }

  findNodeForWorktree(worktreePath: string): FleetTreeNode | undefined {
    const target = normalizePathForCompare(worktreePath);
    for (const group of buildFleetGroups(this.repos, this.filter, this.groupOrder)) {
      for (const repo of group.repos) {
        if (normalizePathForCompare(repo.Path) === target) {
          return { kind: 'repo', repo, groupName: group.name };
        }
        for (const wt of linkedWorktrees(repo)) {
          if (normalizePathForCompare(wt.Path) === target) {
            return { kind: 'worktree', repo, worktree: wt };
          }
        }
      }
    }
    return undefined;
  }

  getParent(element: FleetTreeNode): FleetTreeNode | undefined {
    if (element.kind === 'worktree') {
      return {
        kind: 'repo',
        repo: element.repo,
        groupName: element.repo.Group?.trim() || 'other',
      };
    }
    if (element.kind === 'repo') {
      const groups = buildFleetGroups(this.repos, this.filter, this.groupOrder);
      if (groups.length <= 1) {
        return undefined;
      }
      const match = groups.find((g) => g.name === element.groupName);
      return match ? { kind: 'group', name: match.name, repos: match.repos } : undefined;
    }
    return undefined;
  }

  getChildren(element?: FleetTreeNode): FleetTreeNode[] {
    if (!element) {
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

    if (element.kind === 'group') {
      return element.repos.map((repo) => ({
        kind: 'repo',
        repo,
        groupName: element.name,
      }));
    }

    if (element.kind === 'repo') {
      return linkedWorktrees(element.repo).map((worktree) => ({
        kind: 'worktree',
        repo: element.repo,
        worktree,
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

    if (element.kind === 'group') {
      const item = new vscode.TreeItem(
        element.name,
        vscode.TreeItemCollapsibleState.Expanded,
      );
      item.id = `group:${element.name}`;
      item.contextValue = 'groveGroup';
      item.description = `${element.repos.length}`;
      item.iconPath = new vscode.ThemeIcon('folder');
      return item;
    }

    if (element.kind === 'repo') {
      const { repo } = element;
      const wts = linkedWorktrees(repo);
      const collapsible =
        wts.length > 0
          ? vscode.TreeItemCollapsibleState.Collapsed
          : vscode.TreeItemCollapsibleState.None;
      const item = new vscode.TreeItem(repo.Name, collapsible);
      item.id = `repo:${repo.Path}`;
      item.contextValue = 'groveRepo';
      const op = this.operations[repo.Path];
      item.description = formatRepoDescription(repo, op);
      item.tooltip = buildRepoTooltip(repo, op);
      item.iconPath = resolveRepoIcon(repo, op, this.isActivePath(repo.Path));
      item.command = {
        command: 'grove.openWorkbench',
        title: 'Open in Grove Workbench',
        arguments: [
          {
            repoPath: repo.Path,
            worktreePath: repo.Path,
            repoName: repo.Name,
          } satisfies ActiveRepoContext,
        ],
      };
      return item;
    }

    const { repo, worktree } = element;
    const label =
      worktree.Branch ||
      (worktree.HeadSHA ? `@${worktree.HeadSHA.slice(0, 7)}` : path.basename(worktree.Path));
    const item = new vscode.TreeItem(label, vscode.TreeItemCollapsibleState.None);
    item.id = `wt:${worktree.Path}`;
    item.contextValue = worktree.IsMain ? 'groveWorktreeMain' : 'groveWorktree';
    item.description = formatWorktreeBadges(worktree).join(' · ');
    item.tooltip = `${repo.Name} · ${label}\n${worktree.Path}`;
    item.iconPath = resolveWorktreeIcon(worktree, this.isActivePath(worktree.Path));
    item.command = {
      command: 'grove.openWorkbench',
      title: 'Open Worktree in Grove Workbench',
      arguments: [
        {
          repoPath: repo.Path,
          worktreePath: worktree.Path,
          repoName: repo.Name,
        } satisfies ActiveRepoContext,
      ],
    };
    return item;
  }

  dispose(): void {
    this._onDidChangeTreeData.dispose();
  }

  private isActivePath(p: string): boolean {
    if (!this.activeWorktreePath) {
      return false;
    }
    return normalizePathForCompare(this.activeWorktreePath) === normalizePathForCompare(p);
  }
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

function buildRepoTooltip(repo: RepoSummary, op?: RepoOperationKind): string {
  const lines = [
    `${repo.Name} (${repo.Detached ? `detached @ ${repo.HeadSHA.slice(0, 7)}` : repo.Branch || 'HEAD'})`,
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
