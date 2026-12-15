import { describe, expect, it } from 'vitest';
import type { HostSnapshot, RepoSummary, WorktreeInfo } from '../shared/protocol.js';
import {
  buildFleetGroups,
  findOwningRepoForPath,
  FleetTreeProvider,
  formatRepoDescription,
  formatWorktreeBadges,
  matchesFleetFilter,
  remoteBasename,
  repoActivityRank,
} from '../src/fleetTree.js';

function makeRepo(overrides: Partial<RepoSummary> = {}): RepoSummary {
  return {
    ID: 'repo-1',
    Name: 'grove',
    Group: 'pineapple',
    Path: '/work/grove',
    Branch: 'main',
    Detached: false,
    HeadSHA: 'abcdef1234567890',
    StagedCount: 0,
    UnstagedCount: 0,
    UntrackedCount: 0,
    Ahead: 0,
    Behind: 0,
    WorktreeCount: 1,
    HealthStatus: 'ok',
    LastError: '',
    ScannedAt: '2026-12-11T00:00:00Z',
    Worktrees: [],
    ...overrides,
  };
}

function makeWorktree(overrides: Partial<WorktreeInfo> = {}): WorktreeInfo {
  return {
    Path: '/work/grove-wt',
    Branch: 'feature/mooneye',
    HeadSHA: '1234567890abcdef',
    IsMain: false,
    IsDetached: false,
    IsDirty: false,
    IsMerged: false,
    IsPrunable: false,
    Locked: false,
    ...overrides,
  };
}

describe('fleetTree filtering, grouping, and badges', () => {
  const cleanRepo = makeRepo({ Name: 'clean', Group: 'common', Path: '/work/clean' });
  const dirtyRepo = makeRepo({
    Name: 'dirty-repo',
    Group: 'pineapple',
    Path: '/work/dirty',
    UnstagedCount: 2,
    Ahead: 1,
    Behind: 3,
  });
  const wtRepo = makeRepo({
    Name: 'grove',
    Group: 'pineapple',
    Path: '/work/grove',
    WorktreeCount: 2,
    Worktrees: [
      makeWorktree({ Path: '/work/grove', Branch: 'main', IsMain: true }),
      makeWorktree({
        Path: '/work/orca/grove/mooneye',
        Branch: 'feature/mooneye',
        IsDirty: true,
        IsMerged: true,
      }),
    ],
  });
  const warnRepo = makeRepo({
    Name: 'bloated',
    Group: 'miwu',
    Path: '/work/bloated',
    HealthStatus: 'warn',
  });

  const all = [cleanRepo, dirtyRepo, wtRepo, warnRepo];

  it('filters correctly by all / dirty / worktree / health', () => {
    expect(all.filter((r) => matchesFleetFilter(r, 'all'))).toHaveLength(4);
    // dirty matches both dirtyRepo (UnstagedCount > 0) and wtRepo (dirty linked worktree)
    expect(all.filter((r) => matchesFleetFilter(r, 'dirty')).map((r) => r.Name)).toEqual([
      'dirty-repo',
      'grove',
    ]);
    expect(all.filter((r) => matchesFleetFilter(r, 'worktree')).map((r) => r.Name)).toEqual([
      'grove',
    ]);
    expect(all.filter((r) => matchesFleetFilter(r, 'health')).map((r) => r.Name)).toEqual([
      'bloated',
    ]);
  });

  it('builds groups respecting configured order', () => {
    const groups = buildFleetGroups(all, 'all', ['pineapple', 'miwu', 'common']);
    expect(groups.map((g) => g.name)).toEqual(['pineapple', 'miwu', 'common']);
    expect(groups[0].repos.map((r) => r.Name)).toEqual(['dirty-repo', 'grove']);
  });

  it('formats repo descriptions and worktree badges without emojis', () => {
    expect(formatRepoDescription(dirtyRepo, 'rebase')).toBe('main · *2 · -3/+1 · REBASE');
    expect(formatRepoDescription(warnRepo)).toBe('main · health:warn');

    const wt = makeWorktree({ IsDirty: true, IsMerged: true, IsPrunable: true, Locked: true });
    expect(formatWorktreeBadges(wt)).toEqual(['WT', 'dirty', 'merged', 'prunable', 'locked']);
  });

  it('matches owning repo/worktree by longest path prefix with boundary safety', () => {
    const sibling = makeRepo({ Name: 'grove-2', Path: '/work/grove-2' });
    const list = [wtRepo, sibling];

    expect(findOwningRepoForPath(list, '/work/orca/grove/mooneye/src/main.go')).toEqual({
      repoPath: '/work/grove',
      worktreePath: '/work/orca/grove/mooneye',
      repoName: 'grove',
    });

    // Must not falsely match /work/grove when path is inside /work/grove-2
    expect(findOwningRepoForPath(list, '/work/grove-2/README.md')).toEqual({
      repoPath: '/work/grove-2',
      worktreePath: '/work/grove-2',
      repoName: 'grove-2',
    });
  });

  it('shows onboarding items when fleet has no roots and only Workspaces & Worktrees when populated', () => {
    const provider = new FleetTreeProvider();
    provider.setRepos([], false);

    const onboarding = provider.getChildren();
    expect(onboarding.map((n) => n.kind)).toEqual(['onboarding', 'onboarding']);
    expect(provider.getTreeItem(onboarding[0]).label).toBe('Add Current Workspace Folder');
    expect(provider.getTreeItem(onboarding[1]).label).toBe('Open ~/.config/grove/config.toml');

    provider.setRepos([wtRepo, warnRepo], true, ['pineapple', 'miwu']);
    const topGroups = provider.getChildren();
    expect(topGroups.map((n) => (n.kind === 'group' ? n.name : ''))).toEqual(['pineapple', 'miwu']);

    const reposInPineapple = provider.getChildren(topGroups[0]);
    expect(reposInPineapple).toHaveLength(1);
    const repoItem = provider.getTreeItem(reposInPineapple[0]);
    expect(repoItem.contextValue).toBe('groveRepo');

    const linkedWts = provider.getChildren(reposInPineapple[0]);
    expect(linkedWts).toHaveLength(1);
    const wtItem = provider.getTreeItem(linkedWts[0]);
    expect(wtItem.contextValue).toBe('groveWorktree');
    expect(wtItem.description).toBe('WT · dirty · merged');
  });

  it('extracts cross-OS basenames cleanly for Windows and POSIX paths', () => {
    expect(remoteBasename('D:\\work\\game-client')).toBe('game-client');
    expect(remoteBasename('C:\\code\\app\\')).toBe('app');
    expect(remoteBasename('/home/dev/work/grove')).toBe('grove');
  });

  it('keeps single-host zero-degradation when only local host exists and renders 4-level tree with remote hosts', () => {
    const provider = new FleetTreeProvider();
    const localHost: HostSnapshot = {
      meta: {
        id: 'local',
        name: 'This Mac',
        kind: 'local',
        os: 'darwin',
        arch: 'arm64',
        pathSep: '/',
        version: '0.5.0',
        protocolVersion: 1,
      },
      status: 'online',
      versionBehind: false,
      repos: [makeRepo({ Name: 'grove', Group: 'pineapple', Path: '/work/grove' })],
      isLocal: true,
    };

    // Single host: must NOT wrap in host root node.
    provider.setHosts([localHost]);
    const singleRoot = provider.getChildren();
    expect(singleRoot[0].kind).toBe('group');

    // Add Windows Peer (single 'other' group -> auto-omitted) + Linux SSH (behind + reconnecting)
    const winHost: HostSnapshot = {
      meta: {
        id: 'win-dev',
        name: 'Windows Workstation',
        kind: 'peer',
        os: 'windows',
        arch: 'amd64',
        pathSep: '\\',
        version: '0.5.0',
        protocolVersion: 1,
        address: '100.64.0.12:29418',
      },
      status: 'online',
      versionBehind: false,
      repos: [
        makeRepo({
          Name: '',
          Group: 'other',
          Path: 'D:\\work\\app',
          Branch: 'dev',
          UnstagedCount: 1,
        }),
        makeRepo({
          Name: 'grove',
          Group: 'other',
          Path: '/work/grove', // identical path as local host to verify composite isolation!
          Branch: 'remote-branch',
        }),
      ],
      isLocal: false,
    };

    const linuxHost: HostSnapshot = {
      meta: {
        id: 'linux-01',
        name: 'Linux Build',
        kind: 'ssh',
        os: 'linux',
        arch: 'amd64',
        pathSep: '/',
        version: '0.4.2',
        protocolVersion: 1,
        address: 'dev@build-01',
      },
      status: 'reconnecting',
      retryInSec: 4,
      versionBehind: true,
      repos: [],
      isLocal: false,
    };

    provider.setHosts([localHost, winHost, linuxHost]);
    const hostNodes = provider.getChildren();
    expect(hostNodes.map((n) => (n.kind === 'host' ? n.host.meta.id : ''))).toEqual([
      'local',
      'win-dev',
      'linux-01',
    ]);

    // Check host tree item metadata, codicons, contextValues, and version-behind badge
    const winItem = provider.getTreeItem(hostNodes[1]);
    expect(winItem.contextValue).toBe('grove.host.peer');
    expect(winItem.description).toBe('2 · *1');

    const linuxItem = provider.getTreeItem(hostNodes[2]);
    expect(linuxItem.contextValue).toBe('grove.host.ssh.behind');
    expect(linuxItem.description).toContain('Reconnecting (4s)');
    expect(linuxItem.description).toContain('v0.4 ↑');

    // Reconnecting host renders inline hostStatus child
    const linuxChildren = provider.getChildren(hostNodes[2]);
    expect(linuxChildren[0].kind).toBe('hostStatus');
    const statusItem = provider.getTreeItem(linuxChildren[0]);
    expect(statusItem.label).toContain('retrying in 4s');
    expect(statusItem.command?.command).toBe('grove.reconnectHost');

    // Single 'other' group under Windows host is auto-omitted and Windows path displays 'app'
    const winChildren = provider.getChildren(hostNodes[1]);
    expect(winChildren.every((c) => c.kind === 'repo')).toBe(true);
    const winRepoItem = provider.getTreeItem(winChildren[0]);
    expect(winRepoItem.label).toBe('app');
    expect(winRepoItem.contextValue).toBe('grove.repo.remote');
    expect(winRepoItem.command?.arguments?.[0]).toMatchObject({
      hostId: 'win-dev',
      hostName: 'Windows Workstation',
      repoPath: 'D:\\work\\app',
    });

    // Composite (hostId, repoPath) lookup isolates identical paths across hosts
    expect(provider.getRepoByPath('/work/grove', 'local')?.Branch).toBe('main');
    expect(provider.getRepoByPath('/work/grove', 'win-dev')?.Branch).toBe('remote-branch');
  });

  it('ranks repos and groups accurately by activity mode (op > dirty > behind > ahead > health > clean)', () => {
    const clean = makeRepo({ Name: 'clean', Group: 'alpha', Path: '/work/clean' });
    const warn = makeRepo({ Name: 'warn', Group: 'alpha', Path: '/work/warn', HealthStatus: 'warn' });
    const ahead = makeRepo({ Name: 'ahead', Group: 'beta', Path: '/work/ahead', Ahead: 2 });
    const behind = makeRepo({ Name: 'behind', Group: 'beta', Path: '/work/behind', Behind: 1 });
    const dirty = makeRepo({ Name: 'dirty', Group: 'gamma', Path: '/work/dirty', UnstagedCount: 1 });
    const opRepo = makeRepo({ Name: 'rebasing', Group: 'alpha', Path: '/work/rebasing' });

    const ops = { '/work/rebasing': 'rebase' as const };
    expect(repoActivityRank(opRepo, 'rebase')).toBe(16);
    expect(repoActivityRank(dirty)).toBe(8);
    expect(repoActivityRank(behind)).toBe(4);
    expect(repoActivityRank(ahead)).toBe(2);
    expect(repoActivityRank(warn)).toBe(1);
    expect(repoActivityRank(clean)).toBe(0);

    const activeGroups = buildFleetGroups(
      [clean, warn, ahead, behind, dirty, opRepo],
      'all',
      ['beta', 'alpha', 'gamma'],
      'active',
      ops,
    );
    // alpha has opRepo (16), gamma has dirty (8), beta has behind (4)
    expect(activeGroups.map((g) => g.name)).toEqual(['alpha', 'gamma', 'beta']);
    expect(activeGroups[0].repos.map((r) => r.Name)).toEqual(['rebasing', 'warn', 'clean']);
    expect(activeGroups[2].repos.map((r) => r.Name)).toEqual(['behind', 'ahead']);
  });

  it('renders Pinned section, collapsible Hidden drawer, and scopes them cleanly by Host Scope', () => {
    const provider = new FleetTreeProvider();
    const localRepo = makeRepo({ Name: 'grove', Group: 'core', Path: '/work/grove', UnstagedCount: 1 });
    const winRepo = makeRepo({
      Name: 'game',
      Group: 'other',
      Path: 'D:\\work\\game',
      Behind: 2,
    });
    const localHost: HostSnapshot = {
      meta: {
        id: 'local',
        name: 'This Mac',
        kind: 'local',
        os: 'darwin',
        arch: 'arm64',
        pathSep: '/',
        version: '0.5.0',
        protocolVersion: 1,
      },
      status: 'online',
      versionBehind: false,
      repos: [localRepo],
      pinnedRepos: ['/work/grove'],
      hiddenEntries: [{ hostId: 'local', value: '/work/legacy', label: 'legacy', isDir: false }],
      isLocal: true,
    };
    const winHost: HostSnapshot = {
      meta: {
        id: 'win-dev',
        name: 'Windows Box',
        kind: 'peer',
        os: 'windows',
        arch: 'amd64',
        pathSep: '\\',
        version: '0.5.0',
        protocolVersion: 1,
      },
      status: 'online',
      versionBehind: false,
      repos: [winRepo],
      pinnedRepos: ['d:/work/game'], // case-insensitive Windows match
      hiddenEntries: [{ hostId: 'win-dev', value: 'archive', label: 'archive', isDir: true }],
      isLocal: false,
    };

    provider.setHosts([localHost, winHost]);

    // All Hosts: Pinned (2), 2 Host nodes, Hidden (2)
    const rootAll = provider.getChildren();
    expect(rootAll.map((n) => n.kind)).toEqual(['pinnedSection', 'host', 'host', 'hiddenSection']);

    const pinnedChildren = provider.getChildren(rootAll[0]);
    expect(pinnedChildren).toHaveLength(2);
    const pinnedLocalItem = provider.getTreeItem(pinnedChildren[0]);
    expect(pinnedLocalItem.id).toBe('pinned:repo:/work/grove');
    expect(pinnedLocalItem.contextValue).toBe('groveRepo.pinned');
    expect(pinnedLocalItem.description).toContain('[This Mac]');

    const pinnedWinItem = provider.getTreeItem(pinnedChildren[1]);
    expect(pinnedWinItem.id).toBe('pinned:repo:win-dev:D:\\work\\game');
    expect(pinnedWinItem.contextValue).toBe('grove.repo.remote.pinned');
    expect(provider.getParent(pinnedChildren[1])?.kind).toBe('pinnedSection');

    // Hidden section is collapsed by default and lists both entries
    const hiddenItem = provider.getTreeItem(rootAll[3]);
    expect(hiddenItem.label).toBe('Hidden (2)');
    expect(hiddenItem.collapsibleState).toBe(1); // Collapsed
    const hiddenChildren = provider.getChildren(rootAll[3]);
    expect(hiddenChildren).toHaveLength(2);
    const hiddenEntryItem = provider.getTreeItem(hiddenChildren[0]);
    expect(hiddenEntryItem.contextValue).toBe('groveHiddenEntry');
    expect(hiddenEntryItem.command?.command).toBe('grove.unhideEntry');

    // Scope to win-dev: keeps allHosts populated, scopes Pinned, tree body, and Hidden drawer
    provider.setHostScope('win-dev');
    expect(provider.allHosts).toHaveLength(2);
    const scopedRoot = provider.getChildren();
    expect(scopedRoot.map((n) => n.kind)).toEqual(['pinnedSection', 'repo', 'hiddenSection']);
    expect(provider.getChildren(scopedRoot[0])).toHaveLength(1);
    expect(provider.getTreeItem(scopedRoot[2]).label).toBe('Hidden (1)');
    expect(provider.scopedHiddenEntries().map((e) => e.value)).toEqual(['archive']);

    // Single-host all-hidden edge case: shows Hidden drawer instead of onboarding
    const singleProvider = new FleetTreeProvider();
    singleProvider.setRepos([], true, [], {
      hiddenEntries: [{ hostId: 'local', value: '/work/only', label: 'only', isDir: false }],
    });
    const singleNodes = singleProvider.getChildren();
    expect(singleNodes.map((n) => n.kind)).toEqual(['hiddenSection']);
  });

  it('resolves owning parent repo for remote POSIX and Windows linked worktrees without duplicating entries (F-28)', () => {
    const provider = new FleetTreeProvider();
    const localRepo = makeRepo({ Name: 'local-app', Path: '/srv/app' });
    const linuxRepo = makeRepo({
      Name: 'linux-app',
      Path: '/srv/app',
      Worktrees: [
        makeWorktree({ Path: '/srv/app', IsMain: true }),
        makeWorktree({ Path: '/srv/app-wt', IsMain: false }),
      ],
    });
    const winRepo = makeRepo({
      Name: 'win-app',
      Path: 'D:\\work\\app',
      Worktrees: [
        makeWorktree({ Path: 'D:\\work\\app', IsMain: true }),
        makeWorktree({ Path: 'D:\\work\\wt\\feat', IsMain: false }),
      ],
    });
    provider.setHosts([
      {
        meta: { id: 'local', name: 'Local', kind: 'local', os: 'darwin', arch: 'arm64', pathSep: '/', version: '0.8.1', protocolVersion: 1 },
        status: 'online',
        versionBehind: false,
        repos: [localRepo],
        isLocal: true,
      },
      {
        meta: { id: 'linux-01', name: 'Linux', kind: 'ssh', os: 'linux', arch: 'amd64', pathSep: '/', version: '0.8.1', protocolVersion: 1 },
        status: 'online',
        versionBehind: false,
        repos: [linuxRepo],
        isLocal: false,
      },
      {
        meta: { id: 'win-01', name: 'Win', kind: 'peer', os: 'windows', arch: 'amd64', pathSep: '\\', version: '0.8.1', protocolVersion: 1 },
        status: 'online',
        versionBehind: false,
        repos: [winRepo],
        isLocal: false,
      },
    ]);

    expect(provider.resolveOwningRepoPath('/srv/app-wt', 'linux-01')).toBe('/srv/app');
    expect(provider.resolveOwningRepoPath('/srv/app-wt/src/a.ts', 'linux-01')).toBe('/srv/app');
    expect(provider.resolveOwningRepoPath('/srv/app-wt2', 'linux-01')).toBe('/srv/app-wt2');
    // Local host does not own linux-01's linked worktree
    expect(provider.resolveOwningRepoPath('/srv/app-wt', 'local')).toBe('/srv/app-wt');
    // Windows host matches backslash, forward-slash, and case-insensitive paths
    expect(provider.resolveOwningRepoPath('D:\\work\\wt\\feat', 'win-01')).toBe('D:\\work\\app');
    expect(provider.resolveOwningRepoPath('d:/work/wt/feat/sub/file.go', 'win-01')).toBe('D:\\work\\app');

    // Updating resolved parent repo replaces in place instead of appending
    const owner = provider.resolveOwningRepoPath('/srv/app-wt', 'linux-01');
    provider.updateRepo({ ...linuxRepo, Path: owner, UnstagedCount: 3 }, 'linux-01');
    expect(provider.getHost('linux-01')?.repos).toHaveLength(1);
    expect(provider.getHost('linux-01')?.repos[0].UnstagedCount).toBe(3);
  });

  it('matches getParent with getChildren for a single named group in single-host and scoped multi-host modes (F-30)', () => {
    const provider = new FleetTreeProvider();
    const namedRepo = makeRepo({ Name: 'grove', Group: 'core', Path: '/work/grove' });
    provider.setRepos([namedRepo]);

    const root = provider.getChildren();
    expect(root).toHaveLength(1);
    expect(root[0].kind).toBe('group');
    const repoNode = provider.getChildren(root[0])[0];
    const parent = provider.getParent(repoNode);
    expect(parent).toMatchObject({ kind: 'group', name: 'core' });
    expect(provider.getParent(parent!)).toBeUndefined();

    // Single 'other' group is collapsed -> parent is undefined
    provider.setRepos([makeRepo({ Name: 'misc', Group: 'other', Path: '/work/misc' })]);
    const otherRoot = provider.getChildren();
    expect(otherRoot[0].kind).toBe('repo');
    expect(provider.getParent(otherRoot[0])).toBeUndefined();

    // Multi-host scoped to a single host with one named group keeps group node
    provider.setHosts([
      {
        meta: { id: 'local', name: 'Local', kind: 'local', os: 'darwin', arch: 'arm64', pathSep: '/', version: '0.8.1', protocolVersion: 1 },
        status: 'online',
        versionBehind: false,
        repos: [namedRepo],
        isLocal: true,
      },
      {
        meta: { id: 'linux-01', name: 'Linux', kind: 'ssh', os: 'linux', arch: 'amd64', pathSep: '/', version: '0.8.1', protocolVersion: 1 },
        status: 'online',
        versionBehind: false,
        repos: [makeRepo({ Name: 'srv', Group: 'backend', Path: '/srv/app' })],
        isLocal: false,
      },
    ]);
    provider.setHostScope('linux-01');
    const scopedRoot = provider.getChildren();
    expect(scopedRoot[0]).toMatchObject({ kind: 'group', name: 'backend', hostId: 'linux-01' });
    const scopedRepo = provider.getChildren(scopedRoot[0])[0];
    const scopedParent = provider.getParent(scopedRepo);
    expect(scopedParent).toMatchObject({ kind: 'group', name: 'backend', hostId: 'linux-01' });
    expect(provider.getParent(scopedParent!)).toBeUndefined();
  });
});
