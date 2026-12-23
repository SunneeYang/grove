import * as path from 'node:path';
import { LOCAL_HOST_ID, normalizeHostId } from './fleetTree.js';

export interface RepoRefreshSchedulerOptions {
  runRefresh: (repoPath: string, hostId: string | undefined, background: boolean) => Promise<void>;
  isRepoVisibleOrActive?: (repoPath: string, hostId?: string) => boolean;
  maxBackgroundConcurrent?: number;
  minCooldownMs?: number;
  maxCooldownMs?: number;
  cooldownMultiplier?: number;
  now?: () => number;
  initialFocused?: boolean;
  initialFleetVisible?: boolean;
}

interface QueuedTarget {
  repoPath: string;
  hostId?: string;
}

interface RepoRefreshState {
  inFlight: boolean;
  inFlightPromise: Promise<void> | null;
  rerunBackground: boolean;
  rerunTarget?: QueuedTarget;
  lastFinishedAt: number;
  lastDurationMs: number;
  cooldownTimer: ReturnType<typeof setTimeout> | undefined;
}

const DEFAULT_MAX_BG_CONCURRENT = 1;
const DEFAULT_MIN_COOLDOWN_MS = 500;
const DEFAULT_MAX_COOLDOWN_MS = 15_000;
const DEFAULT_COOLDOWN_MULTIPLIER = 2;

function refreshKey(repoPath: string, hostId?: string): string {
  const hid = normalizeHostId(hostId);
  if (hid === LOCAL_HOST_ID) {
    const resolved = path.resolve(repoPath);
    return `${LOCAL_HOST_ID}\0${process.platform === 'win32' ? resolved.toLowerCase() : resolved}`;
  }
  return `${hid}\0${repoPath.trim()}`;
}

/**
 * Coalesces, throttles, and gates watcher-driven `workspace.refreshRepo` calls:
 * - At most one in-flight refresh per repository (trailing watcher events coalesce into one rerun)
 * - Adaptive per-repo cooldown proportional to the repo's last scan duration
 * - Bounded background concurrency across repositories (default 1)
 * - Defers background refreshes while the IDE window is unfocused or the repo isn't visible
 * - Explicit user-action refreshes bypass cooldown/gating while still avoiding overlap on the same repo
 */
export class RepoRefreshScheduler {
  private readonly runRefresh: RepoRefreshSchedulerOptions['runRefresh'];
  private readonly isRepoVisibleOrActive: (repoPath: string, hostId?: string) => boolean;
  private readonly maxBackgroundConcurrent: number;
  private readonly minCooldownMs: number;
  private readonly maxCooldownMs: number;
  private readonly cooldownMultiplier: number;
  private readonly now: () => number;

  private windowFocused: boolean;
  private fleetVisible: boolean;
  private disposed = false;

  private readonly states = new Map<string, RepoRefreshState>();
  private readonly bgQueue = new Map<string, QueuedTarget>();
  private readonly deferredUnfocused = new Map<string, QueuedTarget>();
  private readonly deferredHidden = new Map<string, QueuedTarget>();
  private bgActive = 0;

  constructor(opts: RepoRefreshSchedulerOptions) {
    this.runRefresh = opts.runRefresh;
    this.isRepoVisibleOrActive = opts.isRepoVisibleOrActive ?? (() => true);
    this.maxBackgroundConcurrent = Math.max(1, opts.maxBackgroundConcurrent ?? DEFAULT_MAX_BG_CONCURRENT);
    this.minCooldownMs = Math.max(0, opts.minCooldownMs ?? DEFAULT_MIN_COOLDOWN_MS);
    this.maxCooldownMs = Math.max(this.minCooldownMs, opts.maxCooldownMs ?? DEFAULT_MAX_COOLDOWN_MS);
    this.cooldownMultiplier = Math.max(0, opts.cooldownMultiplier ?? DEFAULT_COOLDOWN_MULTIPLIER);
    this.now = opts.now ?? (() => Date.now());
    this.windowFocused = opts.initialFocused ?? true;
    this.fleetVisible = opts.initialFleetVisible ?? true;
  }

  computeCooldownMs(lastDurationMs: number): number {
    if (this.maxCooldownMs === 0) {
      return 0;
    }
    const scaled = Math.round(Math.max(0, lastDurationMs) * this.cooldownMultiplier);
    return Math.min(this.maxCooldownMs, Math.max(this.minCooldownMs, scaled));
  }

  setWindowFocused(focused: boolean): void {
    if (this.disposed || this.windowFocused === focused) {
      return;
    }
    this.windowFocused = focused;
    if (focused) {
      const pending = [...this.deferredUnfocused.values()];
      this.deferredUnfocused.clear();
      for (const item of pending) {
        this.scheduleWatcher(item.repoPath, item.hostId);
      }
      this.drainBackgroundQueue();
    }
  }

  setFleetVisible(visible: boolean): void {
    if (this.disposed || this.fleetVisible === visible) {
      return;
    }
    this.fleetVisible = visible;
    if (visible && this.windowFocused) {
      const pending = [...this.deferredHidden.values()];
      this.deferredHidden.clear();
      for (const item of pending) {
        this.scheduleWatcher(item.repoPath, item.hostId);
      }
      this.drainBackgroundQueue();
    }
  }

  flushRepoIfDeferred(repoPath: string, hostId?: string): void {
    if (this.disposed || !repoPath || !this.windowFocused) {
      return;
    }
    const key = refreshKey(repoPath, hostId);
    const hidden = this.deferredHidden.get(key);
    if (hidden) {
      this.deferredHidden.delete(key);
      this.scheduleWatcher(hidden.repoPath, hidden.hostId);
    }
  }

  scheduleWatcher(repoPath: string, hostId?: string): void {
    if (this.disposed || !repoPath) {
      return;
    }
    const key = refreshKey(repoPath, hostId);
    if (!this.windowFocused) {
      this.deferredUnfocused.set(key, { repoPath, hostId });
      return;
    }
    if (!this.fleetVisible && !this.isRepoVisibleOrActive(repoPath, hostId)) {
      this.deferredHidden.set(key, { repoPath, hostId });
      return;
    }
    this.deferredUnfocused.delete(key);
    this.deferredHidden.delete(key);

    const st = this.getOrCreateState(key);
    if (st.inFlight) {
      st.rerunBackground = true;
      st.rerunTarget = { repoPath, hostId };
      return;
    }

    if (st.lastFinishedAt > 0) {
      const cooldown = this.computeCooldownMs(st.lastDurationMs);
      const remaining = st.lastFinishedAt + cooldown - this.now();
      if (remaining > 0) {
        if (!st.cooldownTimer) {
          st.cooldownTimer = setTimeout(() => {
            st.cooldownTimer = undefined;
            if (!this.disposed) {
              this.scheduleWatcher(repoPath, hostId);
            }
          }, remaining);
        }
        return;
      }
    }

    if (st.cooldownTimer) {
      clearTimeout(st.cooldownTimer);
      st.cooldownTimer = undefined;
    }

    this.bgQueue.set(key, { repoPath, hostId });
    this.drainBackgroundQueue();
  }

  async refreshExplicit(repoPath: string, hostId?: string): Promise<void> {
    if (this.disposed || !repoPath) {
      return;
    }
    const key = refreshKey(repoPath, hostId);
    this.deferredUnfocused.delete(key);
    this.deferredHidden.delete(key);
    this.bgQueue.delete(key);

    const st = this.getOrCreateState(key);
    if (st.cooldownTimer) {
      clearTimeout(st.cooldownTimer);
      st.cooldownTimer = undefined;
    }
    st.rerunBackground = false;
    st.rerunTarget = undefined;

    while (st.inFlight && st.inFlightPromise) {
      await st.inFlightPromise.catch(() => undefined);
      if (this.disposed) {
        return;
      }
    }

    if (st.cooldownTimer) {
      clearTimeout(st.cooldownTimer);
      st.cooldownTimer = undefined;
    }
    st.rerunBackground = false;
    st.rerunTarget = undefined;
    this.bgQueue.delete(key);

    await this.executeRefresh(key, st, repoPath, hostId, false);
  }

  dispose(): void {
    this.disposed = true;
    for (const st of this.states.values()) {
      if (st.cooldownTimer) {
        clearTimeout(st.cooldownTimer);
        st.cooldownTimer = undefined;
      }
      st.rerunBackground = false;
      st.rerunTarget = undefined;
    }
    this.bgQueue.clear();
    this.deferredUnfocused.clear();
    this.deferredHidden.clear();
  }

  private getOrCreateState(key: string): RepoRefreshState {
    let st = this.states.get(key);
    if (!st) {
      st = {
        inFlight: false,
        inFlightPromise: null,
        rerunBackground: false,
        lastFinishedAt: 0,
        lastDurationMs: 0,
        cooldownTimer: undefined,
      };
      this.states.set(key, st);
    }
    return st;
  }

  private drainBackgroundQueue(): void {
    if (this.disposed) {
      return;
    }
    while (this.bgActive < this.maxBackgroundConcurrent && this.bgQueue.size > 0) {
      const next = this.bgQueue.entries().next();
      if (next.done) {
        break;
      }
      const [key, target] = next.value;
      this.bgQueue.delete(key);

      if (!this.windowFocused) {
        this.deferredUnfocused.set(key, target);
        continue;
      }
      if (!this.fleetVisible && !this.isRepoVisibleOrActive(target.repoPath, target.hostId)) {
        this.deferredHidden.set(key, target);
        continue;
      }
      const st = this.getOrCreateState(key);
      if (st.inFlight) {
        st.rerunBackground = true;
        st.rerunTarget = target;
        continue;
      }
      void this.executeRefresh(key, st, target.repoPath, target.hostId, true);
    }
  }

  private executeRefresh(
    _key: string,
    st: RepoRefreshState,
    repoPath: string,
    hostId: string | undefined,
    background: boolean,
  ): Promise<void> {
    st.inFlight = true;
    if (background) {
      this.bgActive += 1;
    }
    const startedAt = this.now();
    const run = (async (): Promise<void> => {
      try {
        await this.runRefresh(repoPath, hostId, background);
      } finally {
        const finishedAt = this.now();
        st.inFlight = false;
        st.inFlightPromise = null;
        st.lastFinishedAt = finishedAt;
        st.lastDurationMs = Math.max(0, finishedAt - startedAt);
        if (background) {
          this.bgActive = Math.max(0, this.bgActive - 1);
        }
        if (!this.disposed && st.rerunBackground) {
          const rerunTarget = st.rerunTarget ?? { repoPath, hostId };
          st.rerunBackground = false;
          st.rerunTarget = undefined;
          this.scheduleWatcher(rerunTarget.repoPath, rerunTarget.hostId);
        }
        if (background && !this.disposed) {
          this.drainBackgroundQueue();
        }
      }
    })();
    st.inFlightPromise = run;
    return run;
  }
}
