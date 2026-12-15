import { afterEach, describe, expect, it, vi } from 'vitest';
import type * as vscode from 'vscode';
import type { HostSnapshot } from '../shared/protocol.js';
import { buildGroveGitUri, openNativeDiff } from '../src/contentProvider.js';
import { resolveActiveDiffOrFileTarget } from '../src/customEditors.js';
import { FleetTreeProvider } from '../src/fleetTree.js';
import { commands, TabInputTextDiff, window as vscodeWindow, type Uri } from './vscodeMock.js';

function makeFleet(): FleetTreeProvider {
  const fleet = new FleetTreeProvider();
  const hosts: HostSnapshot[] = [
    {
      meta: {
        id: 'local',
        name: 'Local',
        kind: 'local',
        os: 'darwin',
        arch: 'arm64',
        pathSep: '/',
        version: '0.8.1',
        protocolVersion: 1,
      },
      status: 'online',
      versionBehind: false,
      repos: [],
      isLocal: true,
    },
    {
      meta: {
        id: 'linux-01',
        name: 'Build Box',
        kind: 'ssh',
        os: 'linux',
        arch: 'amd64',
        pathSep: '/',
        version: '0.8.1',
        protocolVersion: 1,
      },
      status: 'online',
      versionBehind: false,
      repos: [],
      isLocal: false,
    },
  ];
  fleet.setHosts(hosts);
  return fleet;
}

function setActiveDiff(leftRef: string, rightRef: string, hostId?: string): void {
  const opts = { repoPath: '/srv/app', filePath: 'src/main.ts', ...(hostId ? { hostId } : {}) };
  const left = buildGroveGitUri({ ...opts, ref: leftRef }) as unknown as Uri;
  const right = buildGroveGitUri({ ...opts, ref: rightRef }) as unknown as Uri;
  vscodeWindow.tabGroups.activeTabGroup.activeTab = {
    input: new TabInputTextDiff(left, right),
  };
}

describe('customEditors F-22 resolveActiveDiffOrFileTarget', () => {
  afterEach(() => {
    vscodeWindow.tabGroups.activeTabGroup.activeTab = undefined;
    vscodeWindow.activeTextEditor = undefined;
    vi.restoreAllMocks();
  });

  it('maps remote and local working/staged grove-git diff pairs without turning them into range diffs', () => {
    const fleet = makeFleet();

    const cases: Array<[string, string, boolean]> = [
      ['INDEX', 'WORKTREE', false],
      ['EMPTY', 'WORKTREE', false],
      ['INDEX', 'EMPTY', false],
      ['HEAD', 'INDEX', true],
      ['EMPTY', 'INDEX', true],
      ['HEAD', 'EMPTY', true],
    ];

    for (const [leftRef, rightRef, staged] of cases) {
      setActiveDiff(leftRef, rightRef, 'linux-01');
      const target = resolveActiveDiffOrFileTarget('semantic', undefined as unknown as vscode.Uri | undefined, fleet);
      expect(target, `${leftRef} -> ${rightRef}`).toEqual({
        kind: 'semantic',
        hostId: 'linux-01',
        hostName: 'Build Box',
        repoPath: '/srv/app',
        worktreePath: '/srv/app',
        repoName: 'app',
        filePath: 'src/main.ts',
        staged,
      });
      expect(target?.refA).toBeUndefined();
      expect(target?.refB).toBeUndefined();
    }
  });

  it('preserves commit and arbitrary range diffs', () => {
    const fleet = makeFleet();

    setActiveDiff('abc1234^', 'abc1234');
    expect(resolveActiveDiffOrFileTarget('table', undefined, fleet)).toMatchObject({
      kind: 'table',
      commitHash: 'abc1234',
      filePath: 'src/main.ts',
    });

    setActiveDiff('main', 'feature/x', 'linux-01');
    expect(resolveActiveDiffOrFileTarget('image', undefined, fleet)).toMatchObject({
      kind: 'image',
      hostId: 'linux-01',
      refA: 'main',
      refB: 'feature/x',
    });
  });

  it('never emits EMPTY as a ref and preserves metadata for explicit right/left URIs (R-09)', async () => {
    const fleet = makeFleet();

    // Explicit right-side URI matching active staged-delete diff tab (even without query metadata)
    const stagedLeft = buildGroveGitUri({ repoPath: '/srv/app', filePath: 'src/del.ts', ref: 'HEAD' });
    const stagedRight = buildGroveGitUri({ repoPath: '/srv/app', filePath: 'src/del.ts', ref: 'EMPTY' });
    vscodeWindow.tabGroups.activeTabGroup.activeTab = {
      input: new TabInputTextDiff(stagedLeft as unknown as Uri, stagedRight as unknown as Uri),
    };
    const stagedTarget = resolveActiveDiffOrFileTarget('semantic', stagedRight, fleet);
    expect(stagedTarget).toMatchObject({ staged: true, filePath: 'src/del.ts' });
    expect(stagedTarget?.commitHash).toBeUndefined();
    expect(stagedTarget?.refA).toBeUndefined();
    expect(stagedTarget?.refB).toBeUndefined();

    // Legacy historical add/delete pairs without query metadata
    setActiveDiff('EMPTY', 'abc1234');
    const addedCommit = resolveActiveDiffOrFileTarget('semantic', undefined, fleet);
    expect(addedCommit).toMatchObject({ commitHash: 'abc1234' });
    expect(addedCommit?.refA).toBeUndefined();
    expect(addedCommit?.refB).toBeUndefined();

    setActiveDiff('abc1234^', 'EMPTY');
    const deletedCommit = resolveActiveDiffOrFileTarget('semantic', undefined, fleet);
    expect(deletedCommit).toMatchObject({ commitHash: 'abc1234' });
    expect(deletedCommit?.refA).toBeUndefined();
    expect(deletedCommit?.refB).toBeUndefined();

    // Standalone URIs emitted by openNativeDiff (no active tab) preserve staged/commit/range metadata
    vscodeWindow.tabGroups.activeTabGroup.activeTab = undefined;
    const execSpy = vi.spyOn(commands, 'executeCommand').mockResolvedValue(undefined);

    await openNativeDiff({ repoPath: '/srv/app', filePath: 'gone.ts', staged: true, status: 'D' });
    let [, left, right] = execSpy.mock.calls.at(-1) as [string, vscode.Uri, vscode.Uri];
    expect(resolveActiveDiffOrFileTarget('semantic', right, fleet)).toMatchObject({ staged: true });

    await openNativeDiff({ repoPath: '/srv/app', filePath: 'new.ts', commitHash: 'deadbeef', status: 'A' });
    [, left, right] = execSpy.mock.calls.at(-1) as [string, vscode.Uri, vscode.Uri];
    expect(resolveActiveDiffOrFileTarget('semantic', left, fleet)).toMatchObject({ commitHash: 'deadbeef' });

    await openNativeDiff({ repoPath: '/srv/app', filePath: 'old.ts', commitHash: 'deadbeef', status: 'D' });
    [, left, right] = execSpy.mock.calls.at(-1) as [string, vscode.Uri, vscode.Uri];
    expect(resolveActiveDiffOrFileTarget('semantic', right, fleet)).toMatchObject({ commitHash: 'deadbeef' });

    await openNativeDiff({ repoPath: '/srv/app', filePath: 'new.ts', refA: 'v1', refB: 'v2', status: 'A' });
    [, left, right] = execSpy.mock.calls.at(-1) as [string, vscode.Uri, vscode.Uri];
    expect(resolveActiveDiffOrFileTarget('semantic', left, fleet)).toMatchObject({ refA: 'v1', refB: 'v2' });

    await openNativeDiff({ repoPath: '/srv/app', filePath: 'old.ts', refA: 'v1', refB: 'v2', status: 'D' });
    [, left, right] = execSpy.mock.calls.at(-1) as [string, vscode.Uri, vscode.Uri];
    expect(resolveActiveDiffOrFileTarget('semantic', right, fleet)).toMatchObject({ refA: 'v1', refB: 'v2' });
  });
});
