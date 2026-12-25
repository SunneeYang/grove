import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { useVirtualizer } from '@tanstack/react-virtual';
import { AllCommitsIcon, BranchIcon, CloseIcon, ExternalIcon, SearchIcon } from '../icons/GroveIcons';
import { DiffLensRouter } from '../lenses/DiffLensRouter';
import {
  getWorkbenchState,
  makeContextKey,
  patchWorkbenchState,
  updateDiffOptions,
  updatePaneSizes,
  useEffectiveRepoPath,
  useWorkbenchSlice,
} from '../store/useWorkbenchStore';
import {
  checkoutLocalName,
  extractCheckoutOutcome,
  planCommitCheckout,
  type BranchInfo,
  type CommitGraphRow,
  type CommitItem,
  type ConflictCheckResult,
  type FileChange,
  type TableReloadOptions,
} from '../types';
import { getBranchOpConflict, isAbortError, notify, openWorkingFile, rpc } from '../vscodeApi';
import { ConflictPreviewBanner } from './ConflictPreviewBanner';
import { ratioToPercent, SplitResizer } from './SplitResizer';
import { useDismiss, useFocusTrap } from './useDismiss';

export interface CommitGraphStageProps {
  onRefresh: () => void;
  tableOptions?: TableReloadOptions;
  rawLoading?: boolean;
  onReloadDiffOptions: (opts: TableReloadOptions) => void;
}

const LANE_PITCH = 13;
const ROW_HEIGHT = 24;
const COMMIT_ROW_MIN_TEXT_PX = 440;
const SEARCH_DEBOUNCE_MS = 200;

function commitGraphWidth(lanes: number): number {
  return Math.max(40, lanes * LANE_PITCH + 14);
}

function laneColorVar(colorIdx: number): string {
  return `var(--g-lane-${((colorIdx % 8) + 8) % 8})`;
}

function CommitGraphCell({
  graph,
  maxLanes,
}: {
  graph?: CommitGraphRow | null;
  maxLanes: number;
}) {
  const lanes = Math.max(1, maxLanes, graph ? Math.max(graph.ActiveLanes || 0, graph.Lane + 1) : 1);
  const width = commitGraphWidth(lanes);
  if (!graph) return <div style={{ width, flexShrink: 0 }} />;
  const cy = ROW_HEIGHT / 2;
  const cx = (lane: number) => 10 + lane * LANE_PITCH;

  return (
    <svg
      width={width}
      height={ROW_HEIGHT}
      viewBox={`0 0 ${width} ${ROW_HEIGHT}`}
      style={{ flexShrink: 0, display: 'block' }}
      aria-hidden="true"
    >
      {(graph.Passing ?? []).map((e, i) => (
        <path
          key={`p-${i}`}
          d={`M ${cx(e.FromLane)} 0 C ${cx(e.FromLane)} ${cy}, ${cx(e.ToLane)} ${cy}, ${cx(e.ToLane)} ${ROW_HEIGHT}`}
          fill="none"
          stroke={laneColorVar(e.Color)}
          strokeWidth={1.5}
        />
      ))}
      {(graph.Incoming ?? []).map((e, i) => (
        <path
          key={`in-${i}`}
          d={`M ${cx(e.FromLane)} 0 C ${cx(e.FromLane)} ${cy * 0.6}, ${cx(e.ToLane)} ${cy * 0.6}, ${cx(e.ToLane)} ${cy}`}
          fill="none"
          stroke={laneColorVar(e.Color)}
          strokeWidth={1.5}
        />
      ))}
      {(graph.Outgoing ?? []).map((e, i) => (
        <path
          key={`out-${i}`}
          d={`M ${cx(e.FromLane)} ${cy} C ${cx(e.FromLane)} ${cy * 1.4}, ${cx(e.ToLane)} ${cy * 1.4}, ${cx(e.ToLane)} ${ROW_HEIGHT}`}
          fill="none"
          stroke={laneColorVar(e.Color)}
          strokeWidth={1.5}
        />
      ))}
      {graph.Disconnected ? (
        <line
          x1={cx(graph.Lane)}
          y1={cy + 4}
          x2={cx(graph.Lane)}
          y2={ROW_HEIGHT}
          stroke={laneColorVar(graph.Color)}
          strokeWidth={1.5}
          strokeDasharray="2 2"
          strokeOpacity={0.6}
          data-disconnected="true"
        />
      ) : null}
      <circle
        cx={cx(graph.Lane)}
        cy={cy}
        r={graph.IsHead ? 4.2 : 3.2}
        fill={graph.IsMerge ? 'var(--g-bg-canvas)' : laneColorVar(graph.Color)}
        stroke={laneColorVar(graph.Color)}
        strokeWidth={graph.IsMerge ? 1.8 : 1.2}
      />
    </svg>
  );
}

export function CommitGraphStage({
  onRefresh,
  tableOptions,
  rawLoading,
  onReloadDiffOptions,
}: CommitGraphStageProps) {
  const repoPath = useEffectiveRepoPath();
  const hostId = useWorkbenchSlice('hostId');
  const snapshot = useWorkbenchSlice('snapshot');
  const snapshotRevision = useWorkbenchSlice('snapshotRevision');
  const selectedCommit = useWorkbenchSlice('selectedCommit');
  const selectedTarget = useWorkbenchSlice('selectedTarget');
  const compareA = useWorkbenchSlice('compareA');
  const compareB = useWorkbenchSlice('compareB');
  const diff = useWorkbenchSlice('diff');
  const diffLoading = useWorkbenchSlice('diffLoading');
  const diffEnhancing = useWorkbenchSlice('diffEnhancing');
  const diffError = useWorkbenchSlice('diffError');
  const diffOptions = useWorkbenchSlice('diffOptions');
  const paneSizes = useWorkbenchSlice('paneSizes');

  const [sortOrder, setSortOrder] = useState<'date' | 'topo'>('date');
  const [query, setQuery] = useState('');
  const [debouncedQuery, setDebouncedQuery] = useState('');
  const [commits, setCommits] = useState<CommitItem[]>(() => snapshot?.Commits ?? []);
  const [hasMore, setHasMore] = useState(() => Boolean(snapshot?.HasMore));
  const [loading, setLoading] = useState(false);
  const [loadingMore, setLoadingMore] = useState(false);
  const [listError, setListError] = useState<string | null>(null);
  const [listRetryTick, setListRetryTick] = useState(0);
  const [loadMoreError, setLoadMoreError] = useState<string | null>(null);
  const [commitFiles, setCommitFiles] = useState<FileChange[]>([]);
  const [filesLoading, setFilesLoading] = useState(false);
  const [filesError, setFilesError] = useState<string | null>(null);
  const [filesRetryTick, setFilesRetryTick] = useState(0);
  const [checkoutPrompt, setCheckoutPrompt] = useState<{
    commit: CommitItem;
    candidates: BranchInfo[];
    hostId: string;
    repoPath: string;
    contextKey: string;
  } | null>(null);
  const [checkoutChoice, setCheckoutChoice] = useState('');
  const [stashSwitchPrompt, setStashSwitchPrompt] = useState<{
    branch: BranchInfo;
    hostId: string;
    repoPath: string;
    contextKey: string;
  } | null>(null);
  const [reapplyAfterSwitch, setReapplyAfterSwitch] = useState(
    () => getWorkbenchState().stashSwitchReapply,
  );
  const [cherryPickPrompt, setCherryPickPrompt] = useState<{
    commit: CommitItem;
    repoPath: string;
    contextKey: string;
  } | null>(null);
  const [cherryPickCheckLoading, setCherryPickCheckLoading] = useState(false);
  const [cherryPickCheckResult, setCherryPickCheckResult] = useState<ConflictCheckResult | null>(null);
  const [cherryPickBusy, setCherryPickBusy] = useState(false);

  const listRef = useRef<HTMLDivElement>(null);
  const checkoutPromptRef = useRef<HTMLDivElement>(null);
  const stashSwitchPromptRef = useRef<HTMLDivElement>(null);
  const cherryPickPromptRef = useRef<HTMLDivElement>(null);
  const splitVRef = useRef<HTMLDivElement>(null);

  useDismiss(Boolean(checkoutPrompt), () => setCheckoutPrompt(null));
  useFocusTrap(Boolean(checkoutPrompt), checkoutPromptRef);
  useDismiss(Boolean(stashSwitchPrompt), () => setStashSwitchPrompt(null));
  useFocusTrap(Boolean(stashSwitchPrompt), stashSwitchPromptRef);
  useDismiss(Boolean(cherryPickPrompt), () => setCherryPickPrompt(null));
  useFocusTrap(Boolean(cherryPickPrompt), cherryPickPromptRef);

  useEffect(() => {
    setCheckoutPrompt(null);
    setStashSwitchPrompt(null);
    setCherryPickPrompt(null);
  }, [hostId, repoPath]);

  useEffect(() => {
    if (!cherryPickPrompt) return;
    let cancelled = false;
    setCherryPickBusy(false);
    setCherryPickCheckLoading(true);
    setCherryPickCheckResult(null);
    rpc<ConflictCheckResult>('branch.checkConflicts', {
      repoPath: cherryPickPrompt.repoPath,
      kind: 'cherry-pick',
      commitHash: cherryPickPrompt.commit.Hash,
    })
      .then((res) => {
        if (!cancelled) {
          setCherryPickCheckLoading(false);
          setCherryPickCheckResult(res ?? null);
        }
      })
      .catch(() => {
        if (!cancelled) {
          setCherryPickCheckLoading(false);
          setCherryPickCheckResult(null);
        }
      });
    return () => {
      cancelled = true;
    };
  }, [cherryPickPrompt]);
  const topPaneRef = useRef<HTMLDivElement>(null);
  const detailSplitRef = useRef<HTMLDivElement>(null);
  const filesPaneRef = useRef<HTMLDivElement>(null);
  const commitsRef = useRef<CommitItem[]>(commits);
  const prevRepoRef = useRef<string>(repoPath);
  const prevHostRef = useRef<string>(hostId);
  const prevDefaultViewRef = useRef<boolean>(true);
  const loadMoreAbortRef = useRef<AbortController | null>(null);
  const loadMoreGenRef = useRef(0);

  const maxLanes = useMemo(() => {
    let max = 1;
    for (const c of commits) {
      const g = c.Graph;
      if (!g) continue;
      const rowLanes = Math.max(g.ActiveLanes || 0, g.Lane + 1);
      if (rowLanes > max) max = rowLanes;
    }
    return max;
  }, [commits]);

  useEffect(() => {
    if (!query.trim()) {
      setDebouncedQuery('');
      return;
    }
    const timer = setTimeout(() => setDebouncedQuery(query), SEARCH_DEBOUNCE_MS);
    return () => clearTimeout(timer);
  }, [query]);

  const invalidateLoadMore = useCallback(() => {
    loadMoreGenRef.current += 1;
    loadMoreAbortRef.current?.abort();
    loadMoreAbortRef.current = null;
    setLoadingMore(false);
  }, []);

  useEffect(() => {
    // Invalidate any in-flight pagination when query, debouncedQuery, sort, repo, host, or mount lifecycle changes.
    invalidateLoadMore();
    return invalidateLoadMore;
  }, [repoPath, hostId, sortOrder, query, debouncedQuery, invalidateLoadMore]);

  useEffect(() => {
    if (!repoPath) return;
    const trimmed = debouncedQuery.trim();

    // Default view consumes snapshot.Commits directly — zero redundant history.listCommits waterfall
    // and live ref updates after Push / Commit / Pull / Git Flow / watcher.
    if (!trimmed && sortOrder === 'date') {
      setListError(null);
      setLoadMoreError(null);
      if (!snapshot) return;
      const snapCommits = snapshot.Commits ?? [];
      const snapHasMore = Boolean(snapshot.HasMore);
      const prev = commitsRef.current;
      const repoChanged = prevRepoRef.current !== repoPath || prevHostRef.current !== hostId;
      const wasDefaultView = prevDefaultViewRef.current;
      prevRepoRef.current = repoPath;
      prevHostRef.current = hostId;
      prevDefaultViewRef.current = true;

      const preserveTail =
        !repoChanged &&
        wasDefaultView &&
        prev.length > snapCommits.length &&
        snapCommits.length > 0 &&
        prev[snapCommits.length - 1]?.Hash === snapCommits[snapCommits.length - 1]?.Hash;

      const next = preserveTail
        ? [...snapCommits, ...prev.slice(snapCommits.length)]
        : snapCommits;
      if (!preserveTail) {
        invalidateLoadMore();
        setHasMore(snapHasMore);
      }
      commitsRef.current = next;
      setCommits(next);
      setLoading(false);

      const curSelected = getWorkbenchState().selectedCommit;
      if (curSelected) {
        const matched = next.find((c) => c.Hash === curSelected.Hash);
        if (matched && matched !== curSelected) {
          patchWorkbenchState({ selectedCommit: matched });
        }
      } else if (next.length > 0) {
        patchWorkbenchState({ selectedCommit: next[0] });
      }
      return;
    }

    prevRepoRef.current = repoPath;
    prevHostRef.current = hostId;
    prevDefaultViewRef.current = false;
    invalidateLoadMore();
    const ctrl = new AbortController();
    setLoading(true);
    setListError(null);
    setLoadMoreError(null);
    const method = trimmed ? 'history.searchCommits' : 'history.listCommits';
    rpc<{ commits?: CommitItem[]; items?: CommitItem[]; hasMore?: boolean } | CommitItem[]>(
      method,
      { repoPath, sort: sortOrder, query: trimmed || undefined, limit: 200, skip: 0 },
      ctrl.signal,
    )
      .then((res) => {
        if (ctrl.signal.aborted) return;
        invalidateLoadMore();
        const items = Array.isArray(res) ? res : (res?.commits ?? res?.items ?? []);
        commitsRef.current = items;
        setCommits(items);
        setHasMore(Array.isArray(res) ? items.length >= 200 : Boolean(res?.hasMore));
        setListError(null);
        setLoading(false);
        const curSelected = getWorkbenchState().selectedCommit;
        if (curSelected) {
          const matched = items.find((c) => c.Hash === curSelected.Hash);
          if (matched && matched !== curSelected) {
            patchWorkbenchState({ selectedCommit: matched });
          }
        } else if (items.length > 0) {
          patchWorkbenchState({ selectedCommit: items[0] });
        }
      })
      .catch((err) => {
        if (!ctrl.signal.aborted && !isAbortError(err)) {
          const msg = err instanceof Error ? err.message : String(err);
          setListError(msg);
          setLoading(false);
          notify('error', 'Load commits failed', msg);
        }
      })
      .finally(() => {
        if (!ctrl.signal.aborted) {
          setLoading(false);
        }
      });

    return () => ctrl.abort();
  }, [repoPath, hostId, sortOrder, debouncedQuery, snapshot, snapshotRevision, listRetryTick, invalidateLoadMore]);

  useEffect(() => {
    if (!repoPath || !selectedCommit) {
      setCommitFiles([]);
      setFilesError(null);
      return;
    }
    const prevTarget = getWorkbenchState().selectedTarget;
    if (prevTarget && prevTarget.commitHash !== selectedCommit.Hash) {
      patchWorkbenchState({ selectedTarget: null });
    }
    const ctrl = new AbortController();
    setFilesLoading(true);
    setFilesError(null);
    setCommitFiles([]);
    rpc<{ files?: FileChange[] } | FileChange[]>(
      'diff.getCommitFiles',
      { repoPath, commitHash: selectedCommit.Hash },
      ctrl.signal,
    )
      .then((res) => {
        if (ctrl.signal.aborted || getWorkbenchState().mode !== 'graph') return;
        const list = Array.isArray(res) ? res : (res?.files ?? []);
        setCommitFiles(list);
        setFilesError(null);
        const curTarget = getWorkbenchState().selectedTarget;
        if (
          curTarget?.commitHash === selectedCommit.Hash &&
          list.some((f) => f.Path === curTarget.filePath)
        ) {
          return;
        }
        if (list.length > 0) {
          patchWorkbenchState({
            selectedTarget: { filePath: list[0].Path, commitHash: selectedCommit.Hash },
          });
        } else {
          patchWorkbenchState({ selectedTarget: null });
        }
      })
      .catch((err) => {
        if (!ctrl.signal.aborted && !isAbortError(err)) {
          const msg = err instanceof Error ? err.message : String(err);
          setFilesError(msg);
          notify('error', 'Load commit files failed', msg);
        }
      })
      .finally(() => {
        if (!ctrl.signal.aborted) {
          setFilesLoading(false);
        }
      });
    return () => ctrl.abort();
  }, [repoPath, selectedCommit?.Hash, filesRetryTick]);

  const searchPending = query.trim() !== debouncedQuery.trim();

  async function loadMore() {
    if (!repoPath || loading || loadingMore || query.trim() !== debouncedQuery.trim()) return;
    loadMoreAbortRef.current?.abort();
    const ctrl = new AbortController();
    loadMoreAbortRef.current = ctrl;
    const gen = ++loadMoreGenRef.current;

    const trimmed = debouncedQuery.trim();
    const method = trimmed ? 'history.searchCommits' : 'history.listCommits';
    const params: Record<string, unknown> = {
      repoPath,
      sort: sortOrder,
      limit: 200,
      skip: commitsRef.current.length,
    };
    if (trimmed) {
      params.query = trimmed;
    }

    setLoadingMore(true);
    setLoadMoreError(null);
    try {
      const res = await rpc<{ commits?: CommitItem[]; items?: CommitItem[]; hasMore?: boolean } | CommitItem[]>(
        method,
        params,
        ctrl.signal,
      );
      if (gen !== loadMoreGenRef.current || ctrl.signal.aborted) return;
      const next = Array.isArray(res) ? res : (res?.commits ?? res?.items ?? []);
      const combined = [...commitsRef.current, ...next];
      commitsRef.current = combined;
      setCommits(combined);
      setHasMore(Array.isArray(res) ? next.length >= 200 : Boolean(res?.hasMore));
    } catch (err) {
      if (gen !== loadMoreGenRef.current || ctrl.signal.aborted || isAbortError(err)) return;
      const msg = err instanceof Error ? err.message : String(err);
      setLoadMoreError(msg);
      notify('error', 'Load more failed', msg);
    } finally {
      if (gen === loadMoreGenRef.current) {
        if (loadMoreAbortRef.current === ctrl) {
          loadMoreAbortRef.current = null;
        }
        setLoadingMore(false);
      }
    }
  }

  function handleCommitClick(commit: CommitItem, e: React.MouseEvent) {
    if (e.shiftKey || e.metaKey || e.ctrlKey) {
      if (selectedCommit && selectedCommit.Hash !== commit.Hash) {
        patchWorkbenchState({
          compareA: selectedCommit,
          compareB: commit,
          mode: 'compare',
        });
        return;
      }
    }
    const curTarget = getWorkbenchState().selectedTarget;
    patchWorkbenchState({
      selectedCommit: commit,
      ...(selectedCommit?.Hash !== commit.Hash && curTarget && curTarget.commitHash !== commit.Hash
        ? { selectedTarget: null }
        : {}),
    });
  }

  function openCommitCheckout(commit: CommitItem) {
    if (!commit.Hash) return;
    if (snapshot?.Operation?.InProgress || snapshot?.Operation?.HasConflicts) {
      notify('warn', 'Finish or abort the active Git operation first.');
      return;
    }
    const branches = snapshot?.Branches ?? [];
    const current = branches.find((b) => !b.IsRemote && b.IsCurrent)?.Name ?? '';
    const plan = planCommitCheckout(branches, current, commit);
    if (plan.candidates.length === 0 && plan.currentBranch) {
      notify('info', `Already on '${plan.currentBranch}'`);
      return;
    }
    const originHostId = hostId || 'local';
    setCheckoutChoice(
      plan.candidates.length > 0 ? plan.candidates[0].FullRef || plan.candidates[0].Name : '',
    );
    setCheckoutPrompt({
      commit,
      candidates: plan.candidates,
      hostId: originHostId,
      repoPath,
      contextKey: makeContextKey(originHostId, repoPath),
    });
  }

  async function confirmCommitCheckout() {
    const prompt = checkoutPrompt;
    if (!prompt) return;
    setCheckoutPrompt(null);
    const isSameContext = () => {
      const cur = getWorkbenchState();
      return makeContextKey(cur.hostId, cur.repoPath, cur.worktreePath) === prompt.contextKey;
    };
    if (!isSameContext()) return;

    const chosenBranch = checkoutChoice
      ? prompt.candidates.find((b) => (b.FullRef || b.Name) === checkoutChoice)
      : undefined;

    if (chosenBranch) {
      const openStashPrompt = () => {
        if (!isSameContext()) return;
        setReapplyAfterSwitch(getWorkbenchState().stashSwitchReapply);
        setStashSwitchPrompt({
          branch: chosenBranch,
          hostId: prompt.hostId,
          repoPath: prompt.repoPath,
          contextKey: prompt.contextKey,
        });
      };
      try {
        const raw = await rpc('branch.checkout', {
          hostId: prompt.hostId,
          repoPath: prompt.repoPath,
          target: chosenBranch.FullRef || chosenBranch.Name,
        });
        if (!isSameContext()) return;
        const outcome = extractCheckoutOutcome(raw);
        if (outcome?.Kind === 'needs_stash') {
          openStashPrompt();
          return;
        }
        if (outcome?.Kind === 'held_by_worktree') {
          notify(
            'warn',
            `Branch '${chosenBranch.Name}' is already checked out`,
            outcome.WorktreePath ? `Held by worktree: ${outcome.WorktreePath}` : undefined,
          );
          return;
        }
        notify('info', `Switched to '${chosenBranch.Name}'`);
        onRefresh();
      } catch (err) {
        if (!isSameContext()) return;
        const msg = err instanceof Error ? err.message : String(err);
        if (msg.toLowerCase().includes('dirty') || msg.toLowerCase().includes('uncommitted')) {
          openStashPrompt();
          return;
        }
        notify('error', 'Checkout failed', msg);
      }
      return;
    }

    const short = prompt.commit.ShortHash || prompt.commit.Hash.slice(0, 7);
    try {
      const raw = await rpc('branch.checkout', {
        hostId: prompt.hostId,
        repoPath: prompt.repoPath,
        target: prompt.commit.Hash,
        isCommit: true,
      });
      if (!isSameContext()) return;
      const outcome = extractCheckoutOutcome(raw);
      if (outcome?.Kind === 'needs_stash') {
        notify('warn', `Cannot check out ${short}`, 'Commit or stash your uncommitted changes first.');
        return;
      }
      notify('info', `Checked out '${short}' (detached HEAD)`);
      onRefresh();
    } catch (err) {
      if (!isSameContext()) return;
      notify('error', 'Checkout failed', err instanceof Error ? err.message : String(err));
    }
  }

  async function confirmStashSwitch() {
    const prompt = stashSwitchPrompt;
    if (!prompt) return;
    setStashSwitchPrompt(null);
    const isSameContext = () => {
      const cur = getWorkbenchState();
      return makeContextKey(cur.hostId, cur.repoPath, cur.worktreePath) === prompt.contextKey;
    };
    if (!isSameContext()) return;
    const reapply = reapplyAfterSwitch;
    patchWorkbenchState({ stashSwitchReapply: reapply });
    try {
      const retryRaw = await rpc('branch.stashAndSwitch', {
        hostId: prompt.hostId,
        repoPath: prompt.repoPath,
        target: prompt.branch.FullRef || prompt.branch.Name,
        reapplyStash: reapply,
      });
      if (!isSameContext()) return;
      const retryOutcome = extractCheckoutOutcome(retryRaw);
      if (retryOutcome?.Kind === 'held_by_worktree') {
        notify(
          'warn',
          `Branch '${prompt.branch.Name}' is already checked out`,
          retryOutcome.WorktreePath ? `Held by worktree: ${retryOutcome.WorktreePath}` : undefined,
        );
        return;
      }
      if (retryOutcome?.Kind === 'needs_stash') {
        notify('warn', `Cannot switch to ${prompt.branch.Name}`, 'Working tree still has uncommitted changes.');
        return;
      }
      if (retryOutcome?.HasConflicts) {
        notify(
          'warn',
          `Switched to ${prompt.branch.Name} with stash conflicts`,
          retryOutcome.ReapplyError || 'Resolve conflicts in Local Changes. Your stash is preserved.',
        );
        patchWorkbenchState({
          mode: 'changes',
          ...(retryOutcome.ConflictFiles?.[0]
            ? { selectedTarget: { filePath: retryOutcome.ConflictFiles[0], staged: false } }
            : {}),
        });
        onRefresh();
        return;
      }
      if (retryOutcome?.ReapplyError) {
        notify('warn', `Switched to ${prompt.branch.Name} (stash preserved)`, retryOutcome.ReapplyError);
        onRefresh();
        return;
      }
      notify(
        'info',
        retryOutcome?.Reapplied
          ? `Switched to ${prompt.branch.Name} and reapplied changes`
          : `Stashed changes and switched to ${prompt.branch.Name}`,
      );
      onRefresh();
    } catch (retryErr) {
      if (!isSameContext()) return;
      notify(
        'error',
        'Stash & switch failed',
        retryErr instanceof Error ? retryErr.message : String(retryErr),
      );
    }
  }

  function openCherryPick(commit: CommitItem) {
    if (!repoPath) return;
    setCherryPickPrompt({
      commit,
      repoPath,
      contextKey: makeContextKey(hostId, repoPath),
    });
  }

  async function confirmCherryPick() {
    if (!cherryPickPrompt || cherryPickBusy) return;
    const { commit, repoPath: targetRepo, contextKey } = cherryPickPrompt;
    const cur = getWorkbenchState();
    if (makeContextKey(cur.hostId, cur.repoPath, cur.worktreePath) !== contextKey) {
      notify('warn', 'Repository changed — cancelled cherry-pick');
      setCherryPickPrompt(null);
      return;
    }
    setCherryPickBusy(true);
    try {
      const res = await rpc('branch.cherryPick', { repoPath: targetRepo, commitHash: commit.Hash });
      setCherryPickPrompt(null);
      const conflict = getBranchOpConflict(res);
      if (conflict) {
        notify('warn', `Cherry-pick ${commit.ShortHash} paused with merge conflicts`, conflict.detail);
        patchWorkbenchState({
          mode: 'changes',
          ...(conflict.files?.[0]
            ? { selectedTarget: { filePath: conflict.files[0], staged: false } }
            : {}),
        });
      } else {
        notify('info', `Cherry-picked ${commit.ShortHash}`);
      }
      onRefresh();
    } catch (err) {
      setCherryPickPrompt(null);
      notify('error', 'Cherry-pick failed', err instanceof Error ? err.message : String(err));
      onRefresh();
    } finally {
      setCherryPickBusy(false);
    }
  }

  async function handleCreateWorktree(commit: CommitItem) {
    try {
      const short = commit.ShortHash || commit.Hash.slice(0, 7);
      await rpc('worktree.create', {
        repoPath,
        branch: `wt-${short}`,
        newBranch: true,
        startPoint: commit.Hash,
      });
      notify('info', `Created worktree at ${short}`);
      onRefresh();
    } catch (err) {
      notify('error', 'Create worktree failed', err instanceof Error ? err.message : String(err));
    }
  }

  const rowVirtualizer = useVirtualizer({
    count: commits.length + (hasMore ? 1 : 0),
    getScrollElement: () => listRef.current,
    estimateSize: () => ROW_HEIGHT,
    overscan: 16,
  });

  return (
    <div ref={splitVRef} className="g-split-v">
      {/* Top 52%: 8-lane Virtualized Commit Graph */}
      <div
        ref={topPaneRef}
        style={{
          flex: `0 0 ${ratioToPercent(paneSizes.graphTopRatio)}`,
          minHeight: 'min(140px, 50%)',
          maxHeight: 'calc(100% - min(140px, 50%))',
          display: 'flex',
          flexDirection: 'column',
          borderBottom: '1px solid var(--g-border-strong)',
        }}
      >
        <div className="g-lens-bar">
          <div className="g-toolbar-group" style={{ gap: 8 }}>
            <div className="g-segmented" role="group" aria-label="Commit sort order">
              <button
                type="button"
                className={sortOrder === 'date' ? 'is-active' : ''}
                onClick={() => setSortOrder('date')}
              >
                Date
              </button>
              <button
                type="button"
                className={sortOrder === 'topo' ? 'is-active' : ''}
                onClick={() => setSortOrder('topo')}
              >
                Topo
              </button>
            </div>
            <div style={{ position: 'relative', display: 'flex', alignItems: 'center' }}>
              <SearchIcon size={11} className="g-search-ic" />
              <input
                aria-label="Search commits by SHA or message"
                className="g-input"
                style={{ width: 220, marginLeft: 4 }}
                placeholder="Search SHA or message..."
                value={query}
                onChange={(e) => setQuery(e.target.value)}
              />
            </div>
          </div>
          <span style={{ fontSize: 11, color: 'var(--g-fg-3)' }}>
            ⇧/⌘+Click two commits to Compare A↔B
          </span>
        </div>

        <div ref={listRef} style={{ flex: 1, minHeight: 0, overflow: 'auto' }}>
          {listError ? (
            <div className="g-empty" role="alert">
              <strong style={{ fontSize: 12.5 }}>Failed to load commits</strong>
              <span style={{ color: 'var(--g-fg-3)' }}>{listError}</span>
              <button
                type="button"
                className="g-btn-primary"
                onClick={() => setListRetryTick((n) => n + 1)}
              >
                Retry
              </button>
            </div>
          ) : commits.length === 0 && loading ? (
            <div className="g-empty" role="status">Loading commits...</div>
          ) : commits.length === 0 ? (
            <div className="g-empty">No commits found.</div>
          ) : (
            <div
              style={{
                height: rowVirtualizer.getTotalSize(),
                position: 'relative',
                width: '100%',
                minWidth: commitGraphWidth(maxLanes) + COMMIT_ROW_MIN_TEXT_PX,
              }}
            >
              {rowVirtualizer.getVirtualItems().map((vItem) => {
                if (vItem.index >= commits.length) {
                  return (
                    <div
                      key="load-more"
                      style={{
                        position: 'absolute',
                        top: 0,
                        left: 0,
                        width: '100%',
                        height: vItem.size,
                        transform: `translateY(${vItem.start}px)`,
                        display: 'flex',
                        alignItems: 'center',
                        justifyContent: 'center',
                        gap: 8,
                      }}
                    >
                      {loadMoreError ? (
                        <span role="alert" style={{ fontSize: 11, color: 'var(--g-danger)' }}>
                          Load more failed: {loadMoreError}
                        </span>
                      ) : null}
                      <button
                        type="button"
                        className="g-toolbar-btn"
                        onClick={loadMore}
                        disabled={loading || loadingMore || searchPending}
                      >
                        {loadingMore ? 'Loading...' : loadMoreError ? 'Retry' : 'Load More Commits'}
                      </button>
                    </div>
                  );
                }

                const c = commits[vItem.index];
                const isSelected = selectedCommit?.Hash === c.Hash;
                const isCompare = compareA?.Hash === c.Hash || compareB?.Hash === c.Hash;
                const visibleRefs = (c.Refs ?? []).filter((r) => !r.startsWith('refs/orca/'));

                return (
                  <div
                    key={c.Hash}
                    className={`g-tree-row ${isSelected || isCompare ? 'is-selected' : ''}`}
                    style={{
                      position: 'absolute',
                      top: 0,
                      left: 0,
                      width: '100%',
                      height: vItem.size,
                      transform: `translateY(${vItem.start}px)`,
                      paddingRight: 10,
                    }}
                    onClick={(e) => handleCommitClick(c, e)}
                    onDoubleClick={() => openCommitCheckout(c)}
                  >
                    <CommitGraphCell graph={c.Graph} maxLanes={maxLanes} />
                    <div style={{ display: 'flex', alignItems: 'center', gap: 5, flex: 1, minWidth: 0 }}>
                      {visibleRefs.slice(0, 3).map((ref) => (
                        <span key={ref} className="g-badge g-badge--pine">
                          {ref}
                        </span>
                      ))}
                      <span className="g-truncate">{c.Subject}</span>
                    </div>
                    <span className="g-truncate" style={{ width: 110, fontSize: 11, color: 'var(--g-fg-2)', flexShrink: 0 }}>
                      {c.Author}
                    </span>
                    <span className="g-mono" style={{ width: 64, fontSize: 11, color: 'var(--g-fg-3)', flexShrink: 0 }}>
                      {c.ShortHash || c.Hash.slice(0, 7)}
                    </span>
                    <span className="g-mono" style={{ width: 92, fontSize: 11, color: 'var(--g-fg-3)', textAlign: 'right', flexShrink: 0 }}>
                      {c.Date ? c.Date.slice(0, 10) : ''}
                    </span>
                  </div>
                );
              })}
            </div>
          )}
        </div>
      </div>

      <SplitResizer
        orientation="horizontal"
        mode="ratio"
        label="Resize commit graph and details"
        value={paneSizes.graphTopRatio}
        min={140}
        minOther={140}
        containerRef={splitVRef}
        onPreview={(ratio) => {
          if (topPaneRef.current) {
            topPaneRef.current.style.flexBasis = ratioToPercent(ratio);
          }
        }}
        onCommit={(ratio) => updatePaneSizes({ graphTopRatio: ratio })}
      />

      {/* Bottom 48%: Commit Detail Drawer + Inline Diff Lens */}
      <div
        style={{
          flex: '1 1 0',
          minHeight: 'min(140px, 50%)',
          display: 'flex',
          flexDirection: 'column',
        }}
      >
        {selectedCommit ? (
          <>
            <div className="g-subheader" style={{ background: 'var(--g-bg-panel)' }}>
              <div style={{ display: 'flex', alignItems: 'center', gap: 8, minWidth: 0 }}>
                <span className="g-badge g-mono">{selectedCommit.ShortHash || selectedCommit.Hash.slice(0, 7)}</span>
                <strong className="g-truncate">{selectedCommit.Subject}</strong>
                <span style={{ fontSize: 11, color: 'var(--g-fg-3)', flexShrink: 0 }}>
                  {selectedCommit.Author}
                </span>
              </div>
              <div className="g-toolbar-group" style={{ gap: 6 }}>
                <button
                  type="button"
                  className="g-toolbar-btn"
                  onClick={() => openCommitCheckout(selectedCommit)}
                >
                  Checkout
                </button>
                <button
                  type="button"
                  className="g-toolbar-btn"
                  onClick={() => openCherryPick(selectedCommit)}
                >
                  Cherry-Pick
                </button>
                <button
                  type="button"
                  className="g-toolbar-btn"
                  onClick={() => handleCreateWorktree(selectedCommit)}
                >
                  <BranchIcon size={11} />
                  <span>Create Worktree Here</span>
                </button>
              </div>
            </div>

            <div ref={detailSplitRef} className="g-split-h">
              <div
                ref={filesPaneRef}
                className="g-files-pane"
                style={{
                  width: paneSizes.graphFilesWidth,
                  maxWidth: 'min(480px, calc(100% - 160px))',
                }}
              >
                <div style={{ padding: '4px 8px', fontSize: 10.5, fontWeight: 600, color: 'var(--g-fg-3)' }}>
                  FILES ({commitFiles.length})
                </div>
                <div style={{ flex: 1, overflowY: 'auto', padding: '0 4px 4px' }}>
                  {filesLoading ? (
                    <div style={{ padding: 8, color: 'var(--g-fg-3)' }}>Loading files...</div>
                  ) : filesError ? (
                    <div className="g-empty" role="alert" style={{ padding: 12 }}>
                      <span style={{ fontSize: 11.5, color: 'var(--g-danger)' }}>
                        Failed to load files: {filesError}
                      </span>
                      <button
                        type="button"
                        className="g-btn-secondary"
                        onClick={() => setFilesRetryTick((n) => n + 1)}
                      >
                        Retry
                      </button>
                    </div>
                  ) : (
                    commitFiles.map((f) => {
                      const active = selectedTarget?.filePath === f.Path && selectedTarget?.commitHash === selectedCommit.Hash;
                      return (
                        <div
                          key={f.Path}
                          className={`g-tree-row ${active ? 'is-selected' : ''}`}
                          style={{ paddingLeft: 8 }}
                          onClick={() =>
                            patchWorkbenchState({
                              selectedTarget: { filePath: f.Path, commitHash: selectedCommit.Hash },
                            })
                          }
                        >
                          <span className="g-mono" style={{ width: 14, fontWeight: 700 }}>
                            {f.Status}
                          </span>
                          <span className="g-truncate" style={{ flex: 1 }} title={f.Path}>
                            {f.Path}
                          </span>
                          <button
                            type="button"
                            className="g-icon-btn"
                            title="Open Working Copy"
                            aria-label={`Open Working Copy for ${f.Path}`}
                            onClick={(e) => {
                              e.stopPropagation();
                              openWorkingFile(repoPath, f.Path);
                            }}
                          >
                            <ExternalIcon size={11} />
                          </button>
                        </div>
                      );
                    })
                  )}
                </div>
              </div>

              <SplitResizer
                orientation="vertical"
                label="Resize commit files pane"
                value={paneSizes.graphFilesWidth}
                min={160}
                max={480}
                minOther={160}
                containerRef={detailSplitRef}
                onPreview={(px) => {
                  if (filesPaneRef.current) {
                    filesPaneRef.current.style.width = `${px}px`;
                  }
                }}
                onCommit={(px) => updatePaneSizes({ graphFilesWidth: Math.round(px) })}
              />

              <div className="g-diff-pane">
                <DiffLensRouter
                  repoPath={repoPath}
                  target={selectedTarget?.commitHash === selectedCommit.Hash ? selectedTarget : null}
                  diff={diff}
                  loading={diffLoading}
                  enhancing={diffEnhancing}
                  error={diffError}
                  options={diffOptions}
                  tableOptions={tableOptions}
                  rawLoading={rawLoading}
                  onUpdateOptions={updateDiffOptions}
                  onReloadOptions={onReloadDiffOptions}
                  onRefresh={onRefresh}
                />
              </div>
            </div>
          </>
        ) : (
          <div className="g-empty">Select a commit to inspect its files and diff.</div>
        )}
      </div>

      {/* Commit / Branch Checkout Confirmation Modal */}
      {checkoutPrompt ? (() => {
        const { commit, candidates } = checkoutPrompt;
        const short = commit.ShortHash || commit.Hash.slice(0, 7);
        const hasBranches = candidates.length > 0;
        const pickedBranch = checkoutChoice
          ? candidates.find((b) => (b.FullRef || b.Name) === checkoutChoice)
          : undefined;
        const dirtyCount = snapshot?.Changes?.length ?? 0;
        const detachedBlocked = !pickedBranch && dirtyCount > 0;
        const title = hasBranches ? 'Checkout Branch' : 'Checkout Commit';
        const confirmLabel = pickedBranch
          ? pickedBranch.IsRemote
            ? 'Checkout & Track'
            : 'Checkout Branch'
          : 'Checkout (Detached HEAD)';
        return (
          <div
            className="g-backdrop"
            role="dialog"
            aria-modal="true"
            aria-label={title}
            onClick={() => setCheckoutPrompt(null)}
          >
            <div
              ref={checkoutPromptRef}
              className="g-modal"
              style={{ maxWidth: 440 }}
              onClick={(e) => e.stopPropagation()}
            >
              <div className="g-modal-header">
                <strong>{title}</strong>
                <span className="g-mono" style={{ fontSize: 11, color: 'var(--g-fg-3)' }}>
                  {hasBranches && candidates.length === 1 ? candidates[0].Name : short}
                </span>
              </div>
              <div className="g-modal-body" style={{ display: 'flex', flexDirection: 'column', gap: 10 }}>
                <div
                  style={{
                    padding: '8px 10px',
                    borderRadius: 6,
                    border: '1px solid var(--g-border)',
                    background: 'var(--g-bg-panel)',
                    display: 'flex',
                    flexDirection: 'column',
                    gap: 4,
                  }}
                >
                  <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', gap: 8 }}>
                    <span className="g-mono" style={{ fontSize: 11.5, color: 'var(--g-accent)' }}>{short}</span>
                    {commit.Author ? (
                      <span style={{ fontSize: 11, color: 'var(--g-fg-3)' }}>
                        {commit.Author}{commit.Date ? ` · ${commit.Date.slice(0, 10)}` : ''}
                      </span>
                    ) : null}
                  </div>
                  <div className="g-truncate" style={{ fontSize: 12, fontWeight: 500 }}>
                    {commit.Subject}
                  </div>
                </div>

                {hasBranches ? (
                  <div role="radiogroup" aria-label="Checkout target" style={{ display: 'flex', flexDirection: 'column', gap: 6 }}>
                    {candidates.map((b) => {
                      const val = b.FullRef || b.Name;
                      const selected = checkoutChoice === val;
                      const localName = checkoutLocalName(b);
                      return (
                        <label
                          key={val}
                          style={{
                            display: 'flex',
                            alignItems: 'flex-start',
                            gap: 8,
                            padding: '8px 10px',
                            borderRadius: 6,
                            border: `1px solid ${selected ? 'var(--g-accent)' : 'var(--g-border)'}`,
                            background: selected ? 'var(--g-accent-subtle, var(--g-bg-hover))' : 'transparent',
                            cursor: 'pointer',
                          }}
                        >
                          <input
                            type="radio"
                            name="commit-checkout-target"
                            value={val}
                            checked={selected}
                            onChange={() => setCheckoutChoice(val)}
                            style={{ marginTop: 2 }}
                          />
                          <div style={{ flex: 1, minWidth: 0 }}>
                            <div style={{ display: 'flex', alignItems: 'center', gap: 6 }}>
                              <span className="g-mono g-truncate" style={{ fontSize: 12, fontWeight: 600 }}>
                                {b.Name}
                              </span>
                              <span className="g-badge">{b.IsRemote ? 'Remote' : 'Local'}</span>
                            </div>
                            <div style={{ fontSize: 11, color: 'var(--g-fg-2)', marginTop: 2 }}>
                              {b.IsRemote
                                ? `Creates and tracks local branch '${localName}'.`
                                : `Switches HEAD to branch '${b.Name}'.`}
                            </div>
                          </div>
                        </label>
                      );
                    })}
                    <label
                      style={{
                        display: 'flex',
                        alignItems: 'flex-start',
                        gap: 8,
                        padding: '8px 10px',
                        borderRadius: 6,
                        border: `1px solid ${checkoutChoice === '' ? 'var(--g-accent)' : 'var(--g-border)'}`,
                        background: checkoutChoice === '' ? 'var(--g-accent-subtle, var(--g-bg-hover))' : 'transparent',
                        cursor: 'pointer',
                      }}
                    >
                      <input
                        type="radio"
                        name="commit-checkout-target"
                        value=""
                        checked={checkoutChoice === ''}
                        onChange={() => setCheckoutChoice('')}
                        style={{ marginTop: 2 }}
                      />
                      <div style={{ flex: 1, minWidth: 0 }}>
                        <div style={{ display: 'flex', alignItems: 'center', gap: 6 }}>
                          <span style={{ fontSize: 12, fontWeight: 600 }}>Detached HEAD</span>
                          <span className="g-badge g-mono">{short}</span>
                        </div>
                        <div style={{ fontSize: 11, color: 'var(--g-fg-2)', marginTop: 2 }}>
                          Enters detached HEAD state at this commit.
                        </div>
                      </div>
                    </label>
                  </div>
                ) : (
                  <div style={{ fontSize: 11.5, color: 'var(--g-fg-2)' }}>
                    Enters detached HEAD state. Create a branch to keep new commits.
                  </div>
                )}

                {detachedBlocked ? (
                  <div
                    role="alert"
                    style={{
                      fontSize: 11.5,
                      padding: '8px 10px',
                      borderRadius: 6,
                      border: '1px solid var(--g-warn, var(--g-border))',
                      color: 'var(--g-warn, var(--g-fg-1))',
                    }}
                  >
                    Working tree has {dirtyCount} uncommitted changes — commit or stash first.
                  </div>
                ) : null}

                <div style={{ display: 'flex', justifyContent: 'flex-end', gap: 8 }}>
                  <button
                    type="button"
                    className="g-btn-secondary"
                    onClick={() => setCheckoutPrompt(null)}
                  >
                    Cancel
                  </button>
                  <button
                    type="button"
                    className="g-btn-primary"
                    disabled={detachedBlocked}
                    onClick={confirmCommitCheckout}
                  >
                    {confirmLabel}
                  </button>
                </div>
              </div>
            </div>
          </div>
        );
      })() : null}

      {/* Cherry-Pick Confirmation Modal */}
      {cherryPickPrompt ? (() => {
        const currentBranchName =
          (snapshot?.Branches ?? []).find((b) => !b.IsRemote && b.IsCurrent)?.Name || 'HEAD';
        const short = cherryPickPrompt.commit.ShortHash || cherryPickPrompt.commit.Hash.slice(0, 7);
        return (
          <div
            className="g-backdrop"
            role="dialog"
            aria-modal="true"
            aria-label="Cherry-Pick Commit"
            onClick={() => setCherryPickPrompt(null)}
          >
            <div
              ref={cherryPickPromptRef}
              className="g-modal g-push-modal"
              onClick={(e) => e.stopPropagation()}
            >
              <div className="g-push-header">
                <div className="g-push-icon">
                  <AllCommitsIcon size={13} />
                </div>
                <div className="g-push-title-group">
                  <div className="g-push-title">Cherry-Pick Commit</div>
                </div>
                <span className="g-badge g-badge--pine g-mono">on {currentBranchName}</span>
                <button
                  type="button"
                  className="g-icon-btn"
                  aria-label="Close"
                  onClick={() => setCherryPickPrompt(null)}
                >
                  <CloseIcon size={11} />
                </button>
              </div>
              <div className="g-push-body">
                <div className="g-push-route" style={{ padding: '10px 12px', display: 'flex', flexDirection: 'column', gap: 4 }}>
                  <div style={{ display: 'flex', alignItems: 'center', gap: 8 }}>
                    <span className="g-badge g-badge--pine g-mono">{short}</span>
                    {cherryPickPrompt.commit.Author ? (
                      <span style={{ marginLeft: 'auto', fontSize: 11, color: 'var(--g-fg-3)' }}>
                        {cherryPickPrompt.commit.Author}
                      </span>
                    ) : null}
                  </div>
                  {cherryPickPrompt.commit.Subject ? (
                    <span className="g-truncate" style={{ fontSize: 12, fontWeight: 500 }}>
                      {cherryPickPrompt.commit.Subject}
                    </span>
                  ) : null}
                </div>

                <ConflictPreviewBanner
                  kind="cherry-pick"
                  loading={cherryPickCheckLoading}
                  result={cherryPickCheckResult}
                />

                <div className="g-push-note">
                  Applies the changes from {short} onto &apos;{currentBranchName}&apos;.
                </div>
              </div>
              <div className="g-modal-footer g-push-footer">
                <button
                  type="button"
                  className="g-btn-secondary"
                  onClick={() => setCherryPickPrompt(null)}
                >
                  Cancel
                </button>
                <button
                  type="button"
                  className="g-btn-primary"
                  disabled={cherryPickBusy}
                  onClick={confirmCherryPick}
                >
                  {cherryPickBusy ? 'Cherry-picking…' : 'Cherry-Pick'}
                </button>
              </div>
            </div>
          </div>
        );
      })() : null}

      {/* Stash & Switch Confirmation Modal */}
      {stashSwitchPrompt ? (
        <div
          className="g-backdrop"
          role="dialog"
          aria-modal="true"
          aria-label="Uncommitted Changes"
          onClick={() => setStashSwitchPrompt(null)}
        >
          <div
            ref={stashSwitchPromptRef}
            className="g-modal"
            style={{ maxWidth: 420 }}
            onClick={(e) => e.stopPropagation()}
          >
            <div className="g-modal-header">
              <strong>Uncommitted Changes</strong>
            </div>
            <div className="g-modal-body" style={{ display: 'flex', flexDirection: 'column', gap: 10 }}>
              <div className="g-mono" style={{ fontSize: 11.5 }}>
                {(snapshot?.Branches ?? []).find((b) => !b.IsRemote && b.IsCurrent)?.Name || 'HEAD'} →{' '}
                {stashSwitchPrompt.branch.Name}
              </div>
              <label style={{ display: 'flex', alignItems: 'center', gap: 6, fontSize: 12, cursor: 'pointer' }}>
                <input
                  type="checkbox"
                  checked={reapplyAfterSwitch}
                  onChange={(e) => setReapplyAfterSwitch(e.target.checked)}
                />
                <span>Reapply changes after switching</span>
              </label>
              <div style={{ fontSize: 11.5, color: 'var(--g-fg-2)' }}>
                {reapplyAfterSwitch
                  ? 'Local edits (including untracked files) will be stashed, switched, and reapplied. If conflicts occur, the stash is preserved.'
                  : 'Local edits (including untracked files) will be stashed before switching.'}
              </div>
              <div style={{ display: 'flex', justifyContent: 'flex-end', gap: 8 }}>
                <button
                  type="button"
                  className="g-btn-secondary"
                  onClick={() => setStashSwitchPrompt(null)}
                >
                  Cancel
                </button>
                <button type="button" className="g-btn-primary" onClick={confirmStashSwitch}>
                  {reapplyAfterSwitch ? 'Stash & Reapply' : 'Stash & Switch'}
                </button>
              </div>
            </div>
          </div>
        </div>
      ) : null}
    </div>
  );
}
