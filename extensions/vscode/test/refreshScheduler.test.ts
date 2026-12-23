import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { RepoRefreshScheduler } from '../src/refreshScheduler.js';

interface Deferred {
  promise: Promise<void>;
  resolve: () => void;
}

function deferred(): Deferred {
  let resolve!: () => void;
  const promise = new Promise<void>((res) => {
    resolve = res;
  });
  return { promise, resolve };
}

describe('RepoRefreshScheduler', () => {
  beforeEach(() => {
    vi.useFakeTimers();
  });

  afterEach(() => {
    vi.useRealTimers();
  });

  it('coalesces overlapping watcher refreshes per repo and applies adaptive cooldown', async () => {
    let now = 1_000;
    const calls: Array<{ repoPath: string; background: boolean }> = [];
    const inflight: Deferred[] = [];

    const scheduler = new RepoRefreshScheduler({
      runRefresh: async (repoPath, _hostId, background) => {
        calls.push({ repoPath, background });
        const d = deferred();
        inflight.push(d);
        await d.promise;
      },
      minCooldownMs: 500,
      maxCooldownMs: 15_000,
      cooldownMultiplier: 2,
      now: () => now,
    });

    // First watcher event starts immediately in background mode.
    scheduler.scheduleWatcher('/work/client');
    expect(calls).toEqual([{ repoPath: '/work/client', background: true }]);

    // Multiple events arriving while in-flight coalesce without launching overlaps.
    scheduler.scheduleWatcher('/work/client');
    scheduler.scheduleWatcher('/work/client');
    scheduler.scheduleWatcher('/work/client');
    expect(calls).toHaveLength(1);

    // Finish after 3,000ms -> adaptive cooldown = 6,000ms.
    now += 3_000;
    inflight[0].resolve();
    await vi.advanceTimersByTimeAsync(0);
    expect(calls).toHaveLength(1);

    // Before 6,000ms cooldown elapses, no rerun fires.
    now += 5_999;
    await vi.advanceTimersByTimeAsync(5_999);
    expect(calls).toHaveLength(1);

    // At 6,000ms, exactly one coalesced rerun fires.
    now += 1;
    await vi.advanceTimersByTimeAsync(1);
    expect(calls).toHaveLength(2);
    expect(calls[1]).toEqual({ repoPath: '/work/client', background: true });

    inflight[1].resolve();
    await Promise.resolve();
    scheduler.dispose();
  });

  it('caps concurrent background refreshes across repos to maxBackgroundConcurrent', async () => {
    let active = 0;
    let peak = 0;
    const gates: Deferred[] = [];

    const scheduler = new RepoRefreshScheduler({
      maxBackgroundConcurrent: 1,
      runRefresh: async () => {
        active += 1;
        peak = Math.max(peak, active);
        const d = deferred();
        gates.push(d);
        try {
          await d.promise;
        } finally {
          active -= 1;
        }
      },
    });

    scheduler.scheduleWatcher('/work/client');
    scheduler.scheduleWatcher('/work/design');
    scheduler.scheduleWatcher('/work/design'); // deduplicated in queue
    scheduler.scheduleWatcher('/work/server');

    expect(gates).toHaveLength(1);
    expect(peak).toBe(1);

    gates[0].resolve();
    await vi.waitFor(() => expect(gates).toHaveLength(2));
    expect(peak).toBe(1);

    gates[1].resolve();
    await vi.waitFor(() => expect(gates).toHaveLength(3));
    expect(peak).toBe(1);

    gates[2].resolve();
    await Promise.resolve();
    scheduler.dispose();
  });

  it('defers watcher refreshes while unfocused or when fleet is hidden for inactive repos', async () => {
    const calls: string[] = [];
    const activeRepo = '/work/grove';

    const scheduler = new RepoRefreshScheduler({
      runRefresh: async (repoPath) => {
        calls.push(repoPath);
      },
      isRepoVisibleOrActive: (repoPath) => repoPath === activeRepo,
      initialFocused: false,
      initialFleetVisible: false,
      minCooldownMs: 0,
      maxCooldownMs: 0,
    });

    // Unfocused: nothing runs.
    scheduler.scheduleWatcher('/work/client');
    scheduler.scheduleWatcher('/work/client');
    scheduler.scheduleWatcher('/work/grove');
    expect(calls).toEqual([]);

    // Window gains focus with fleet still hidden: only active repo flushes.
    scheduler.setWindowFocused(true);
    await vi.waitFor(() => expect(calls).toEqual(['/work/grove']));

    // Unrelated repo stays deferred while fleet is hidden.
    scheduler.scheduleWatcher('/work/design');
    expect(calls).toEqual(['/work/grove']);

    // Opening fleet flushes deferred hidden repos once each.
    scheduler.setFleetVisible(true);
    await vi.waitFor(() => expect(calls).toEqual(['/work/grove', '/work/client', '/work/design']));

    scheduler.dispose();
  });

  it('flushes a deferred hidden repo immediately when it becomes active', async () => {
    const calls: string[] = [];
    let activeRepo = '/work/grove';

    const scheduler = new RepoRefreshScheduler({
      runRefresh: async (repoPath) => {
        calls.push(repoPath);
      },
      isRepoVisibleOrActive: (repoPath) => repoPath === activeRepo,
      initialFocused: true,
      initialFleetVisible: false,
      minCooldownMs: 0,
      maxCooldownMs: 0,
    });

    scheduler.scheduleWatcher('/work/client');
    expect(calls).toEqual([]);

    activeRepo = '/work/client';
    scheduler.flushRepoIfDeferred('/work/client');
    await vi.waitFor(() => expect(calls).toEqual(['/work/client']));

    scheduler.dispose();
  });

  it('runs explicit refreshes immediately without cooldown while waiting for in-flight watcher', async () => {
    let now = 1_000;
    const calls: Array<{ repoPath: string; background: boolean }> = [];
    const gates: Deferred[] = [];

    const scheduler = new RepoRefreshScheduler({
      runRefresh: async (repoPath, _hostId, background) => {
        calls.push({ repoPath, background });
        const d = deferred();
        gates.push(d);
        await d.promise;
      },
      minCooldownMs: 5_000,
      maxCooldownMs: 15_000,
      now: () => now,
      initialFocused: false,
      initialFleetVisible: false,
    });

    // Explicit refresh runs even while unfocused.
    const explicit1 = scheduler.refreshExplicit('/work/client');
    expect(calls).toEqual([{ repoPath: '/work/client', background: false }]);
    now += 2_000;
    gates[0].resolve();
    await explicit1;

    // Immediate second explicit refresh bypasses cooldown.
    const explicit2 = scheduler.refreshExplicit('/work/client');
    expect(calls).toEqual([
      { repoPath: '/work/client', background: false },
      { repoPath: '/work/client', background: false },
    ]);
    gates[1].resolve();
    await explicit2;

    // Explicit refresh waits for in-flight background refresh instead of overlapping.
    scheduler.setWindowFocused(true);
    scheduler.setFleetVisible(true);
    now += 20_000;
    scheduler.scheduleWatcher('/work/design');
    expect(calls).toHaveLength(3);
    expect(calls[2]).toEqual({ repoPath: '/work/design', background: true });

    const explicitAfterBg = scheduler.refreshExplicit('/work/design');
    expect(calls).toHaveLength(3); // waiting for bg refresh

    gates[2].resolve();
    await vi.waitFor(() => expect(calls).toHaveLength(4));
    expect(calls[3]).toEqual({ repoPath: '/work/design', background: false });

    gates[3].resolve();
    await explicitAfterBg;
    scheduler.dispose();
  });
});
