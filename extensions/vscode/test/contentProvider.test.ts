import { afterEach, describe, expect, it, vi } from 'vitest';
import {
  buildGroveGitUri,
  GROVE_GIT_SCHEME,
  GroveContentProvider,
  openNativeDiff,
  parseGroveGitUri,
} from '../src/contentProvider.js';
import { commands, type Uri } from './vscodeMock.js';

describe('contentProvider grove-git:// URI encoding & RPC fetch', () => {
  it('round-trips repoPath, nested filePath with spaces/UTF-8, and ref', () => {
    const uri = buildGroveGitUri({
      repoPath: '/Users/dev/work/game config',
      filePath: 'tables/中文配置/hero stats.csv',
      ref: 'HEAD',
    });

    expect(uri.scheme).toBe(GROVE_GIT_SCHEME);
    expect(uri.path).toBe('/tables/中文配置/hero stats.csv');

    const parsed = parseGroveGitUri(uri);
    expect(parsed).toEqual({
      repoPath: '/Users/dev/work/game config',
      filePath: 'tables/中文配置/hero stats.csv',
      ref: 'HEAD',
    });
  });

  it('normalizes Windows backslashes and leading slashes in filePath', () => {
    const uri = buildGroveGitUri({
      repoPath: '/work/grove',
      filePath: '\\internal\\core\\diff\\service.go',
      ref: 'abc1234^',
    });

    expect(parseGroveGitUri(uri)).toEqual({
      repoPath: '/work/grove',
      filePath: 'internal/core/diff/service.go',
      ref: 'abc1234^',
    });
  });

  it('fetches blob content via diff.getContent and short-circuits EMPTY ref', async () => {
    const request = vi.fn().mockResolvedValue({ content: 'package main\n' });
    const provider = new GroveContentProvider({ request });

    const emptyUri = buildGroveGitUri({
      repoPath: '/work/grove',
      filePath: 'new.go',
      ref: 'EMPTY',
    });
    expect(await provider.provideTextDocumentContent(emptyUri)).toBe('');
    expect(request).not.toHaveBeenCalled();

    const headUri = buildGroveGitUri({
      repoPath: '/work/grove',
      filePath: 'cmd/grove/main.go',
      ref: 'HEAD',
    });
    const text = await provider.provideTextDocumentContent(headUri);
    expect(text).toBe('package main\n');
    expect(request).toHaveBeenCalledWith(
      'diff.getContent',
      { repoPath: '/work/grove', filePath: 'cmd/grove/main.go', ref: 'HEAD' },
      expect.objectContaining({ signal: expect.any(AbortSignal) }),
    );
  });

  afterEach(() => {
    vi.restoreAllMocks();
  });

  it('uses EMPTY ref for added/untracked/deleted files and oldPath for renames in openNativeDiff', async () => {
    const execSpy = vi.spyOn(commands, 'executeCommand').mockResolvedValue(undefined);

    // Added staged file -> EMPTY vs INDEX
    await openNativeDiff({ repoPath: '/repo', filePath: 'new.ts', staged: true, status: 'A' });
    let [, left, right] = execSpy.mock.calls.at(-1) as [string, Uri, Uri, string];
    expect(parseGroveGitUri(left as unknown as import('vscode').Uri).ref).toBe('EMPTY');
    expect(parseGroveGitUri(right as unknown as import('vscode').Uri).ref).toBe('INDEX');

    // Untracked working file -> EMPTY vs file://
    await openNativeDiff({ repoPath: '/repo', filePath: 'untracked.ts', status: '??' });
    [, left, right] = execSpy.mock.calls.at(-1) as [string, Uri, Uri, string];
    expect(parseGroveGitUri(left as unknown as import('vscode').Uri).ref).toBe('EMPTY');
    expect(right.scheme).toBe('file');

    // Deleted working file -> INDEX vs EMPTY (never missing file://)
    await openNativeDiff({ repoPath: '/repo', filePath: 'gone.ts', status: 'D' });
    [, left, right] = execSpy.mock.calls.at(-1) as [string, Uri, Uri, string];
    expect(parseGroveGitUri(left as unknown as import('vscode').Uri).ref).toBe('INDEX');
    expect(right.scheme).toBe(GROVE_GIT_SCHEME);
    expect(parseGroveGitUri(right as unknown as import('vscode').Uri).ref).toBe('EMPTY');

    // Deleted commit file -> hash^ vs EMPTY
    await openNativeDiff({ repoPath: '/repo', filePath: 'gone.ts', commitHash: 'abc1234', status: 'D' });
    [, left, right] = execSpy.mock.calls.at(-1) as [string, Uri, Uri, string];
    expect(parseGroveGitUri(left as unknown as import('vscode').Uri).ref).toBe('abc1234^');
    expect(parseGroveGitUri(right as unknown as import('vscode').Uri).ref).toBe('EMPTY');

    // Renamed range file -> oldPath on left, filePath on right
    await openNativeDiff({
      repoPath: '/repo',
      filePath: 'src/after.ts',
      oldPath: 'src/before.ts',
      status: 'R',
      refA: 'main',
      refB: 'feat',
    });
    [, left, right] = execSpy.mock.calls.at(-1) as [string, Uri, Uri, string];
    expect(parseGroveGitUri(left as unknown as import('vscode').Uri)).toMatchObject({
      filePath: 'src/before.ts',
      ref: 'main',
    });
    expect(parseGroveGitUri(right as unknown as import('vscode').Uri)).toMatchObject({
      filePath: 'src/after.ts',
      ref: 'feat',
      diffMode: 'range',
      refA: 'main',
      refB: 'feat',
    });

    // Staged delete, commit add, range delete retain metadata on EMPTY side without altering diff.getContent
    await openNativeDiff({ repoPath: '/repo', filePath: 'del.ts', staged: true, status: 'D' });
    [, left, right] = execSpy.mock.calls.at(-1) as [string, Uri, Uri, string];
    expect(parseGroveGitUri(right as unknown as import('vscode').Uri)).toMatchObject({
      ref: 'EMPTY',
      diffMode: 'staged',
    });

    await openNativeDiff({ repoPath: '/repo', filePath: 'add.ts', commitHash: 'abc1234', status: 'A' });
    [, left, right] = execSpy.mock.calls.at(-1) as [string, Uri, Uri, string];
    expect(parseGroveGitUri(left as unknown as import('vscode').Uri)).toMatchObject({
      ref: 'EMPTY',
      diffMode: 'commit',
      commitHash: 'abc1234',
    });

    await openNativeDiff({ repoPath: '/repo', filePath: 'gone.ts', refA: 'v1', refB: 'v2', status: 'D' });
    [, left, right] = execSpy.mock.calls.at(-1) as [string, Uri, Uri, string];
    expect(parseGroveGitUri(right as unknown as import('vscode').Uri)).toMatchObject({
      ref: 'EMPTY',
      diffMode: 'range',
      refA: 'v1',
      refB: 'v2',
    });
    const request = vi.fn().mockResolvedValue({ content: 'ok' });
    const provider = new GroveContentProvider({ request });
    expect(await provider.provideTextDocumentContent(right as unknown as import('vscode').Uri)).toBe('');
    expect(await provider.provideTextDocumentContent(left as unknown as import('vscode').Uri)).toBe('ok');
    expect(request).toHaveBeenCalledTimes(1);
    expect(request).toHaveBeenCalledWith(
      'diff.getContent',
      { repoPath: '/repo', filePath: 'gone.ts', ref: 'v1' },
      expect.any(Object),
    );
  });
});
