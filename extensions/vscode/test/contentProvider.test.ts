import { describe, expect, it, vi } from 'vitest';
import {
  buildGroveGitUri,
  GROVE_GIT_SCHEME,
  GroveContentProvider,
  parseGroveGitUri,
} from '../src/contentProvider.js';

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
});
