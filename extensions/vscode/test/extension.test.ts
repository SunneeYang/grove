import { afterEach, describe, expect, it, vi } from 'vitest';
import type { BatchItemResult, HostSnapshot } from '../shared/protocol.js';
import {
  checkoutBranchWithPrompt,
  resolveBatchFailureContext,
  shouldAutoOpenSetup,
  shouldSyncActiveContextFromEditor,
} from '../src/extension.js';
import { window as vscodeWindow } from './vscodeMock.js';

const remoteHost: HostSnapshot = {
  meta: {
    id: 'peer-1',
    name: 'Build Box',
    kind: 'peer',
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
};

const failedItem = (overrides: Partial<BatchItemResult> = {}): BatchItemResult => ({
  RepoPath: '/srv/app',
  RepoName: 'app',
  Output: '',
  Error: 'auth failed',
  Skipped: false,
  ...overrides,
});

describe('extension F-02 checkout outcome handling', () => {
  afterEach(() => {
    vi.restoreAllMocks();
  });

  it('prompts Stash & Switch on needs_stash outcome and checks retry outcome/errors without double prompting', async () => {
    const warn = vi.spyOn(vscodeWindow, 'showWarningMessage');
    const err = vi.spyOn(vscodeWindow, 'showErrorMessage').mockResolvedValue(undefined);

    // Confirm Stash & Reapply -> sends reapplyStash: true
    warn.mockResolvedValueOnce('Stash & Reapply');
    const reqReapply = vi.fn(async (method: string, _params?: Record<string, unknown>) =>
      method === 'branch.checkout'
        ? { outcome: { Kind: 'needs_stash' } }
        : { outcome: { Kind: 'succeeded', Reapplied: true } },
    );
    expect(await checkoutBranchWithPrompt(reqReapply, 'dev', { repoPath: '/r', target: 'dev' })).toBe(true);
    expect(reqReapply.mock.calls.map((c) => c[0])).toEqual(['branch.checkout', 'branch.stashAndSwitch']);
    expect(reqReapply.mock.calls[1]?.[1]).toMatchObject({ repoPath: '/r', target: 'dev', reapplyStash: true });

    // Confirm Stash & Switch -> sends reapplyStash: false
    warn.mockResolvedValueOnce('Stash & Switch');
    const reqOk = vi.fn(async (method: string, _params?: Record<string, unknown>) =>
      method === 'branch.checkout'
        ? { outcome: { Kind: 'needs_stash' } }
        : { outcome: { Kind: 'succeeded' } },
    );
    expect(await checkoutBranchWithPrompt(reqOk, 'dev', { repoPath: '/r', target: 'dev' })).toBe(true);
    expect(reqOk.mock.calls.map((c) => c[0])).toEqual(['branch.checkout', 'branch.stashAndSwitch']);
    expect(reqOk.mock.calls[1]?.[1]).toMatchObject({ repoPath: '/r', target: 'dev', reapplyStash: false });

    // Reapply conflicts -> warns and returns true so workbench refreshes conflicts
    warn.mockResolvedValueOnce('Stash & Reapply').mockResolvedValueOnce(undefined);
    const reqConflict = vi.fn(async (method: string) =>
      method === 'branch.checkout'
        ? { outcome: { Kind: 'needs_stash' } }
        : { outcome: { Kind: 'succeeded', HasConflicts: true, ConflictFiles: ['a.ts'], ReapplyError: 'conflict in a.ts' } },
    );
    expect(await checkoutBranchWithPrompt(reqConflict, 'dev', { repoPath: '/r', target: 'dev' })).toBe(true);
    expect(String(warn.mock.calls.at(-1)?.[0])).toContain('conflict in a.ts');

    // Cancel -> returns false without calling stashAndSwitch
    warn.mockResolvedValueOnce(undefined);
    const reqCancel = vi.fn(async () => ({ outcome: { Kind: 'needs_stash' } }));
    expect(await checkoutBranchWithPrompt(reqCancel, 'dev', { repoPath: '/r', target: 'dev' })).toBe(false);
    expect(reqCancel).toHaveBeenCalledTimes(1);

    // Retry held_by_worktree -> warns with path and returns false
    warn.mockResolvedValueOnce('Stash & Switch').mockResolvedValueOnce(undefined);
    const reqHeld = vi.fn(async (method: string) =>
      method === 'branch.checkout'
        ? { outcome: { Kind: 'needs_stash' } }
        : { outcome: { Kind: 'held_by_worktree', WorktreePath: '/wt/dev' } },
    );
    expect(await checkoutBranchWithPrompt(reqHeld, 'dev', { repoPath: '/r', target: 'dev' })).toBe(false);
    expect(String(warn.mock.calls.at(-1)?.[0])).toContain('/wt/dev');

    // Retry throws dirty-like message -> shows error, does not re-prompt
    warn.mockClear();
    warn.mockResolvedValueOnce('Stash & Switch');
    const reqThrow = vi.fn(async (method: string) => {
      if (method === 'branch.checkout') return { outcome: { Kind: 'needs_stash' } };
      throw new Error('local changes could not be stashed');
    });
    expect(await checkoutBranchWithPrompt(reqThrow, 'dev', { repoPath: '/r', target: 'dev' })).toBe(false);
    expect(warn).toHaveBeenCalledTimes(1);
    expect(err).toHaveBeenCalledTimes(1);
  });

  it('warns with holding worktree path on held_by_worktree outcome without reporting success', async () => {
    const warn = vi.spyOn(vscodeWindow, 'showWarningMessage').mockResolvedValue(undefined);
    const req = vi.fn(async () => ({
      outcome: { Kind: 'held_by_worktree', WorktreePath: '/worktrees/feat' },
    }));
    expect(await checkoutBranchWithPrompt(req, 'feat', { repoPath: '/r', target: 'feat' })).toBe(false);
    expect(req).toHaveBeenCalledTimes(1);
    expect(String(warn.mock.calls[0]?.[0])).toContain('/worktrees/feat');
  });
});

describe('extension F-06 batch failure host resolution', () => {
  const getHost = (id: string) => (id === 'peer-1' ? remoteHost : undefined);

  it('refuses to open as local when All Hosts item omits hostId', () => {
    const res = resolveBatchFailureContext(failedItem(), '', getHost);
    expect('message' in res).toBe(true);
  });

  it('opens local context when item hostId is local', () => {
    const res = resolveBatchFailureContext(failedItem({ hostId: 'local' }), '', getHost);
    expect(res).toEqual({
      context: { repoPath: '/srv/app', worktreePath: '/srv/app', repoName: 'app' },
    });
  });

  it('resolves remote host for hostId or HostID and falls back to scope when scoped', () => {
    const expected = {
      context: {
        repoPath: '/srv/app',
        worktreePath: '/srv/app',
        repoName: 'app',
        hostId: 'peer-1',
        hostName: 'Build Box',
        hostKind: 'peer',
        hostOs: 'linux',
        pathSep: '/',
      },
    };
    expect(resolveBatchFailureContext(failedItem({ hostId: 'peer-1' }), '', getHost)).toEqual(expected);
    expect(resolveBatchFailureContext(failedItem({ HostID: 'peer-1' }), '', getHost)).toEqual(expected);
    expect(resolveBatchFailureContext(failedItem(), 'peer-1', getHost)).toEqual(expected);
  });

  it('refuses to open as local when remote host is missing from fleet', () => {
    const res = resolveBatchFailureContext(failedItem({ hostId: 'gone-host' }), '', getHost);
    expect('message' in res).toBe(true);
  });
});

describe('extension F-29 syncFromEditor host switch guard', () => {
  const localOwner = { repoPath: '/work/grove', worktreePath: '/work/grove', repoName: 'grove' };

  it('switches back to local when active context is remote with identical paths', () => {
    expect(shouldSyncActiveContextFromEditor(localOwner, { ...localOwner, hostId: 'peer-1' })).toBe(true);
    expect(shouldSyncActiveContextFromEditor(localOwner, { ...localOwner, hostId: 'local' })).toBe(false);
    expect(shouldSyncActiveContextFromEditor(localOwner, localOwner)).toBe(false);
    expect(
      shouldSyncActiveContextFromEditor(localOwner, { ...localOwner, worktreePath: '/work/grove-wt' }),
    ).toBe(true);
    expect(shouldSyncActiveContextFromEditor(undefined, { ...localOwner, hostId: 'peer-1' })).toBe(false);
  });
});

describe('extension first-launch setup gating', () => {
  it('opens setup only when onboarding is needed and not previously prompted', () => {
    expect(shouldAutoOpenSetup(true, false)).toBe(true);
    expect(shouldAutoOpenSetup(true, true)).toBe(false);
    expect(shouldAutoOpenSetup(false, false)).toBe(false);
    expect(shouldAutoOpenSetup(false, true)).toBe(false);
  });
});
