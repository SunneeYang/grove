import { useEffect, useMemo, useRef, useState } from 'react';
import {
  AllCommitsIcon,
  BranchIcon,
  CheckIcon,
  ChevronDownIcon,
  ChevronRightIcon,
  ExternalIcon,
  FlatViewIcon,
  FolderIcon,
  GroveLogo,
  MinusIcon,
  PlusIcon,
  ResetIcon,
  SearchIcon,
  TreeViewIcon,
  WarnTriangleIcon,
} from '../icons/GroveIcons';
import { DiffLensRouter } from '../lenses/DiffLensRouter';
import {
  getCurrentBranch,
  isWorkingTreeTarget,
  patchWorkbenchState,
  updateDiffOptions,
  updateFileTreeMode,
  updatePaneSizes,
  useEffectiveRepoPath,
  useWorkbenchSlice,
} from '../store/useWorkbenchStore';
import {
  isMacPlatform,
  type CommitItem,
  type ConflictResolution,
  type FileChange,
  type RepoOperationKind,
  type TableReloadOptions,
} from '../types';
import { confirmAction, notify, openMergeEditor, rpc } from '../vscodeApi';
import {
  canonicalConflictCode,
  ConflictCompareView,
  conflictCodeTone,
  type ResolveConflictExpected,
} from './ConflictCompareView';
import { openRecoveryForError } from './RecoveryDialog';
import { ratioToPercent, SplitResizer } from './SplitResizer';

export interface ChangesStageProps {
  onRefresh: () => void;
  tableOptions?: TableReloadOptions;
  rawLoading?: boolean;
  onReloadDiffOptions: (opts: TableReloadOptions) => void;
}

type FileTreeNode = {
  key: string;
  name: string;
  path: string;
  folder: boolean;
  change?: FileChange;
  children: FileTreeNode[];
  paths: string[];
};

function buildFileTree(changes: FileChange[]): FileTreeNode[] {
  const root: FileTreeNode[] = [];
  const folders = new Map<string, FileTreeNode>();

  for (const ch of changes) {
    const parts = ch.Path.split('/');
    let list = root;
    let acc = '';
    for (let i = 0; i < parts.length - 1; i++) {
      acc = acc ? `${acc}/${parts[i]}` : parts[i];
      let folder = folders.get(acc);
      if (!folder) {
        folder = { key: `d:${acc}`, name: parts[i], path: acc, folder: true, children: [], paths: [] };
        folders.set(acc, folder);
        list.push(folder);
      }
      folder.paths.push(ch.Path);
      list = folder.children;
    }
    list.push({
      key: `f:${ch.Staged ? 's' : 'u'}:${ch.Path}`,
      name: parts[parts.length - 1],
      path: ch.Path,
      folder: false,
      change: ch,
      children: [],
      paths: [ch.Path],
    });
  }
  return root;
}

function statusBadgeColor(status: string): string {
  switch (status) {
    case 'A':
      return 'var(--g-add)';
    case 'D':
      return 'var(--g-del)';
    case 'U':
      return 'var(--g-danger)';
    case 'R':
      return 'var(--g-move)';
    case '?':
      return 'var(--g-untracked)';
    default:
      return 'var(--g-mod)';
  }
}

function isConflictedChange(ch: FileChange, conflictSet: ReadonlySet<string>): boolean {
  return (
    conflictSet.has(ch.Path) ||
    Boolean(ch.ConflictCode) ||
    ch.Status.includes('U') ||
    ch.Status === 'AA' ||
    ch.Status === 'DD'
  );
}

function opDockLabel(kind?: RepoOperationKind): string {
  switch (kind) {
    case 'rebase':
      return 'Rebase';
    case 'merge':
      return 'Merge';
    case 'cherry-pick':
      return 'Cherry-pick';
    case 'revert':
      return 'Revert';
    default:
      return 'Operation';
  }
}

function getCommitShortcutHint(): string {
  return isMacPlatform() ? '⌘↩' : 'Ctrl+Enter';
}

/** Leaf component so typing in summary/body never re-renders the file list or diff lens. */
function CommitComposer({
  hostId,
  repoPath,
  branchName,
  detached,
  stagedCount,
  hasConflicts,
  conflictCount = 0,
  inProgress = false,
  opKind,
  onReviewStaged,
  onCommitted,
}: {
  hostId: string;
  repoPath: string;
  branchName: string;
  detached: boolean;
  stagedCount: number;
  hasConflicts?: boolean;
  conflictCount?: number;
  inProgress?: boolean;
  opKind?: RepoOperationKind;
  onReviewStaged?: () => void;
  onCommitted: () => void;
}) {
  const [summary, setSummary] = useState('');
  const [body, setBody] = useState('');
  const [amend, setAmend] = useState(false);
  const [messageEdited, setMessageEdited] = useState(false);
  const [busy, setBusy] = useState(false);

  const normalizedHostId = hostId || 'local';
  const contextKey = `${normalizedHostId}\0${repoPath}`;
  const summaryRef = useRef(summary);
  const bodyRef = useRef(body);
  const amendRef = useRef(amend);
  const contextKeyRef = useRef(contextKey);
  const editGenRef = useRef(0);
  const backfillAbortRef = useRef<AbortController | null>(null);

  if (contextKeyRef.current !== contextKey) {
    contextKeyRef.current = contextKey;
    editGenRef.current += 1;
  }

  useEffect(() => {
    return () => {
      backfillAbortRef.current?.abort();
      backfillAbortRef.current = null;
    };
  }, [contextKey]);

  const len = summary.length;
  const meterColor =
    len > 72 ? 'var(--g-danger)' : len > 50 ? 'var(--g-mod)' : 'var(--g-fg-3)';
  const canCommit =
    !busy &&
    !inProgress &&
    !hasConflicts &&
    (amend && !messageEdited ? true : summary.trim().length > 0 && (stagedCount > 0 || amend));
  const actionLabel = amend ? 'Amend' : 'Commit';
  const shortcutHint = getCommitShortcutHint();

  function handleSummaryChange(next: string) {
    backfillAbortRef.current?.abort();
    backfillAbortRef.current = null;
    editGenRef.current += 1;
    summaryRef.current = next;
    setSummary(next);
    setMessageEdited(true);
  }

  function handleBodyChange(next: string) {
    backfillAbortRef.current?.abort();
    backfillAbortRef.current = null;
    editGenRef.current += 1;
    bodyRef.current = next;
    setBody(next);
    setMessageEdited(true);
  }

  async function toggleAmend(checked: boolean) {
    backfillAbortRef.current?.abort();
    backfillAbortRef.current = null;
    const reqGen = ++editGenRef.current;
    amendRef.current = checked;
    setAmend(checked);

    if (!checked || summaryRef.current.trim() || bodyRef.current.trim()) {
      return;
    }

    setMessageEdited(false);
    const reqHostId = normalizedHostId;
    const reqRepoPath = repoPath;
    const reqContextKey = contextKeyRef.current;
    const ctrl = new AbortController();
    backfillAbortRef.current = ctrl;

    try {
      const detail = await rpc<CommitItem>(
        'history.getCommitDetail',
        { hostId: reqHostId, repoPath: reqRepoPath, hash: 'HEAD' },
        ctrl.signal,
      );
      if (
        ctrl.signal.aborted ||
        editGenRef.current !== reqGen ||
        !amendRef.current ||
        contextKeyRef.current !== reqContextKey ||
        summaryRef.current.trim() ||
        bodyRef.current.trim()
      ) {
        return;
      }
      if (detail?.Subject) {
        summaryRef.current = detail.Subject;
        setSummary(detail.Subject);
      }
      if (detail?.Body) {
        bodyRef.current = detail.Body;
        setBody(detail.Body);
      }
    } catch {
      // Non-fatal: unedited Amend still submits with --no-edit, or user can type manually.
    } finally {
      if (backfillAbortRef.current === ctrl) {
        backfillAbortRef.current = null;
      }
    }
  }

  async function handleCommit() {
    if (!canCommit) return;
    setBusy(true);
    try {
      // Unedited Amend sends empty message so backend runs `git commit --amend --no-edit`.
      const message =
        amend && !messageEdited
          ? ''
          : body.trim()
            ? `${summary.trim()}\n\n${body.trim()}`
            : summary.trim();
      await rpc('diff.commit', { repoPath, message, amend });
      backfillAbortRef.current?.abort();
      backfillAbortRef.current = null;
      editGenRef.current += 1;
      summaryRef.current = '';
      bodyRef.current = '';
      amendRef.current = false;
      setSummary('');
      setBody('');
      setAmend(false);
      setMessageEdited(false);
      notify('info', amend ? 'Amended last commit' : 'Commit created');
      onCommitted();
    } catch (err) {
      if (!openRecoveryForError(err, repoPath)) {
        notify('error', 'Commit failed', err instanceof Error ? err.message : String(err));
      }
    } finally {
      setBusy(false);
    }
  }

  if (inProgress) {
    const label = opDockLabel(opKind);
    const remaining = Math.max(conflictCount, hasConflicts ? 1 : 0);
    return (
      <div className="g-commit-lock-strip" data-testid="commit-lock-strip">
        {hasConflicts ? (
          <>
            <span style={{ display: 'inline-flex', alignItems: 'center', gap: 6, color: 'var(--g-fg-2)', minWidth: 0 }}>
              <WarnTriangleIcon size={12} />
              <span className="g-truncate">
                {label} in progress · resolve {remaining} {remaining === 1 ? 'conflict' : 'conflicts'} to continue
              </span>
            </span>
          </>
        ) : (
          <>
            <span style={{ display: 'inline-flex', alignItems: 'center', gap: 6, color: 'var(--g-add)', minWidth: 0 }}>
              <CheckIcon size={11} />
              <span className="g-truncate">
                All conflicts resolved · {stagedCount} staged {stagedCount === 1 ? 'file' : 'files'}
              </span>
            </span>
            {stagedCount > 0 && onReviewStaged ? (
              <button
                type="button"
                className="g-btn-secondary"
                style={{ flexShrink: 0 }}
                onClick={onReviewStaged}
              >
                Review staged
              </button>
            ) : null}
          </>
        )}
      </div>
    );
  }

  const remainingConflicts = Math.max(conflictCount, hasConflicts ? 1 : 0);

  return (
    <div className="g-commit-dock" data-testid="commit-dock">
      {hasConflicts ? (
        <div className="g-commit-guardrail" data-testid="commit-guardrail" role="status">
          <WarnTriangleIcon size={11} />
          <span>
            {remainingConflicts} {remainingConflicts === 1 ? 'conflict' : 'conflicts'} blocking Commit · resolve above to unlock
          </span>
        </div>
      ) : null}
      <div
        style={{
          display: 'flex',
          alignItems: 'center',
          gap: 6,
          minWidth: 0,
          flexWrap: 'wrap',
        }}
      >
        {detached ? (
          <span className="g-badge g-badge--mod">Detached HEAD</span>
        ) : branchName ? (
          <span
            style={{
              display: 'inline-flex',
              alignItems: 'center',
              gap: 4,
              minWidth: 0,
              fontSize: 11,
              fontWeight: 500,
              color: 'var(--g-fg-2)',
            }}
          >
            <span style={{ display: 'inline-flex', flexShrink: 0 }}>
              <BranchIcon size={11} />
            </span>
            <span className="g-truncate">{branchName}</span>
          </span>
        ) : null}

        <div style={{ marginLeft: 'auto', display: 'flex', alignItems: 'center', gap: 6 }}>
          {amend ? <span className="g-badge g-badge--mod">Amending HEAD</span> : null}
          {stagedCount > 0 ? (
            <span className="g-badge g-badge--add g-nums">{stagedCount} staged</span>
          ) : !amend ? (
            <span style={{ fontSize: 11, color: 'var(--g-fg-3)' }}>No staged files</span>
          ) : null}
        </div>
      </div>

      <div className="g-commit-box">
        <div className="g-commit-subject-row">
          <input
            aria-label="Commit summary"
            className="g-commit-subject-input"
            placeholder="Commit subject"
            value={summary}
            onChange={(e) => handleSummaryChange(e.target.value)}
            onKeyDown={(e) => {
              if ((e.metaKey || e.ctrlKey) && e.key === 'Enter') {
                e.preventDefault();
                handleCommit();
              }
            }}
          />
          {len > 0 ? (
            <span
              className="g-mono"
              title="Git recommends keeping commit subjects within 50–72 characters"
              style={{ fontSize: 10.5, color: meterColor, padding: '0 8px 0 4px', flexShrink: 0 }}
            >
              {len}
            </span>
          ) : null}
        </div>
        <textarea
          aria-label="Commit body"
          className="g-commit-body-input"
          rows={2}
          placeholder="Description"
          value={body}
          onChange={(e) => handleBodyChange(e.target.value)}
          onKeyDown={(e) => {
            if ((e.metaKey || e.ctrlKey) && e.key === 'Enter') {
              e.preventDefault();
              handleCommit();
            }
          }}
        />
      </div>

      <div
        data-testid="commit-action-bar"
        style={{
          display: 'flex',
          flexWrap: 'wrap',
          alignItems: 'center',
          justifyContent: 'space-between',
          gap: 6,
          minWidth: 0,
        }}
      >
        <label
          style={{
            display: 'inline-flex',
            alignItems: 'center',
            gap: 5,
            fontSize: 11,
            color: hasConflicts ? 'var(--g-fg-3)' : 'var(--g-fg-2)',
            cursor: hasConflicts ? 'not-allowed' : 'pointer',
          }}
        >
          <input
            type="checkbox"
            checked={amend}
            disabled={Boolean(hasConflicts)}
            onChange={(e) => toggleAmend(e.target.checked)}
          />
          <span>Amend</span>
        </label>

        <button
          type="button"
          className="g-btn-primary"
          style={{ marginLeft: 'auto' }}
          title={`${actionLabel} (${shortcutHint})`}
          disabled={!canCommit}
          onClick={handleCommit}
        >
          <CheckIcon size={10} />
          <span>{busy ? 'Committing...' : actionLabel}</span>
        </button>
      </div>
    </div>
  );
}

export function ChangesStage({
  onRefresh,
  tableOptions,
  rawLoading,
  onReloadDiffOptions,
}: ChangesStageProps) {
  const hostId = useWorkbenchSlice('hostId');
  const repoPath = useEffectiveRepoPath();
  const snapshot = useWorkbenchSlice('snapshot');
  const snapshotLoading = useWorkbenchSlice('snapshotLoading');
  const snapshotError = useWorkbenchSlice('snapshotError');
  const selectedTarget = useWorkbenchSlice('selectedTarget');
  const diff = useWorkbenchSlice('diff');
  const diffLoading = useWorkbenchSlice('diffLoading');
  const diffEnhancing = useWorkbenchSlice('diffEnhancing');
  const diffError = useWorkbenchSlice('diffError');
  const diffOptions = useWorkbenchSlice('diffOptions');
  const paneSizes = useWorkbenchSlice('paneSizes');
  const treeMode = useWorkbenchSlice('fileTreeMode');

  const [fileFilter, setFileFilter] = useState('');
  const [collapsedDirs, setCollapsedDirs] = useState<Record<string, boolean>>({});
  const splitHRef = useRef<HTMLDivElement>(null);
  const filesPaneRef = useRef<HTMLDivElement>(null);
  const listsRef = useRef<HTMLDivElement>(null);
  const unstagedRef = useRef<HTMLDivElement>(null);

  const contextKey = `${hostId || 'local'}\0${repoPath}`;
  useEffect(() => {
    setFileFilter('');
    setCollapsedDirs({});
  }, [contextKey]);

  const changes = snapshot?.Changes ?? [];
  const conflictFiles = snapshot?.Operation?.ConflictFiles ?? [];
  const filterQuery = fileFilter.trim().toLowerCase();

  const { conflicts, unstaged, staged, shownConflicts, shownUnstaged, shownStaged } = useMemo(() => {
    const conflictSet = new Set(conflictFiles);
    const seenConflicts = new Set<string>();
    const allC: FileChange[] = [];
    const allU: FileChange[] = [];
    const allS: FileChange[] = [];
    for (const ch of changes) {
      if (isConflictedChange(ch, conflictSet)) {
        if (!seenConflicts.has(ch.Path)) {
          seenConflicts.add(ch.Path);
          const inferredCode = ch.ConflictCode || (ch.Status.length === 2 ? ch.Status : undefined);
          allC.push({ ...ch, Status: 'U', ConflictCode: inferredCode, Staged: false });
        }
      } else if (ch.Staged) {
        allS.push(ch);
      } else {
        allU.push(ch);
      }
    }
    const matches = (ch: FileChange) => !filterQuery || ch.Path.toLowerCase().includes(filterQuery);
    return {
      conflicts: allC,
      unstaged: allU,
      staged: allS,
      shownConflicts: filterQuery ? allC.filter(matches) : allC,
      shownUnstaged: filterQuery ? allU.filter(matches) : allU,
      shownStaged: filterQuery ? allS.filter(matches) : allS,
    };
  }, [changes, conflictFiles, filterQuery]);

  if (!snapshot) {
    if (snapshotError) {
      return (
        <div className="g-empty" role="alert">
          <strong style={{ fontSize: 13 }}>Failed to load repository</strong>
          <span style={{ color: 'var(--g-fg-3)' }}>{snapshotError}</span>
          <button type="button" className="g-btn-primary" onClick={onRefresh}>
            Retry
          </button>
        </div>
      );
    }
    return (
      <div className="g-empty" role="status">
        <span>{snapshotLoading ? 'Loading repository...' : 'No repository loaded.'}</span>
      </div>
    );
  }

  const currentBranch = getCurrentBranch(snapshot);
  const detachedHead = !currentBranch;
  const branchName = currentBranch?.Name ?? '';
  const hasConflicts = Boolean(snapshot.Operation?.HasConflicts || conflicts.length > 0);
  const selectedConflictChange =
    isWorkingTreeTarget(selectedTarget)
      ? conflicts.find((c) => c.Path === selectedTarget.filePath) ?? null
      : null;
  const selectedConflictFile = selectedConflictChange?.Path ?? null;

  async function resolveConflict(
    filePath: string,
    resolution: ConflictResolution,
    expected?: ResolveConflictExpected,
  ) {
    try {
      const params: Record<string, unknown> = { repoPath, path: filePath, resolution };
      if (expected?.expectedCode) params.expectedCode = expected.expectedCode;
      if (expected?.expectedOursOID) params.expectedOursOID = expected.expectedOursOID;
      if (expected?.expectedTheirsOID) params.expectedTheirsOID = expected.expectedTheirsOID;
      if (expected?.requireCleanMarkers) params.requireCleanMarkers = true;
      await rpc('branch.resolveConflict', params);
      const label =
        resolution === 'ours'
          ? 'Resolved with ours'
          : resolution === 'theirs'
            ? 'Resolved with theirs'
            : 'Marked as resolved';
      notify('info', `${label}: ${filePath}`);
      onRefresh();
    } catch (err) {
      notify('error', 'Resolve conflict failed', err instanceof Error ? err.message : String(err));
      onRefresh();
    }
  }

  async function stagePaths(paths: string[]) {
    if (paths.length === 0) return;
    try {
      await rpc('diff.stage', { repoPath, paths });
      onRefresh();
    } catch (err) {
      notify('error', 'Stage failed', err instanceof Error ? err.message : String(err));
    }
  }

  async function unstagePaths(paths: string[]) {
    if (paths.length === 0) return;
    try {
      await rpc('diff.unstage', { repoPath, paths });
      onRefresh();
    } catch (err) {
      notify('error', 'Unstage failed', err instanceof Error ? err.message : String(err));
    }
  }

  async function discardPaths(paths: string[]) {
    if (paths.length === 0) return;
    const label = paths.length === 1 ? paths[0] : `${paths.length} files`;
    const ok = await confirmAction(
      `Discard changes in ${label}?`,
      'Discard Changes',
      'Unstaged edits and untracked files in selection will be permanently lost.',
    );
    if (!ok) return;
    try {
      await rpc('diff.discardFiles', { repoPath, paths });
      onRefresh();
    } catch (err) {
      notify('error', 'Discard failed', err instanceof Error ? err.message : String(err));
    }
  }

  function renderFileRow(ch: FileChange, depth: number, editable = true) {
    const selected =
      isWorkingTreeTarget(selectedTarget) &&
      selectedTarget.filePath === ch.Path &&
      Boolean(selectedTarget.staged) === ch.Staged;
    const fileName = treeMode ? ch.Path.split('/').pop() ?? ch.Path : ch.Path;

    const isConflictRow = !editable;
    const conflictCode = isConflictRow ? canonicalConflictCode(ch) : '';
    const badgeLabel = isConflictRow
      ? ch.IsBinary
        ? 'BIN'
        : conflictCode || ch.Status
      : ch.Status;
    const badgeColor = isConflictRow
      ? conflictCodeTone(conflictCode, ch.IsBinary)
      : statusBadgeColor(ch.Status);
    const conflictMarkersClean =
      isConflictRow &&
      !diffLoading &&
      !diffError &&
      diff?.Path === ch.Path &&
      diff?.Conflict?.WorkingMarkers === 0 &&
      (!conflictCode || !diff.Conflict.Code || diff.Conflict.Code.toUpperCase() === conflictCode);

    return (
      <div
        key={`${editable ? (ch.Staged ? 's' : 'u') : 'c'}:${ch.Path}`}
        className={`g-tree-row ${selected ? 'is-selected' : ''}`}
        style={{ paddingLeft: 8 + depth * 12 }}
        onClick={() =>
          patchWorkbenchState({
            selectedTarget: { filePath: ch.Path, staged: ch.Staged },
          })
        }
      >
        <span
          className="g-mono"
          style={{
            minWidth: isConflictRow ? 22 : 14,
            textAlign: 'center',
            fontWeight: 700,
            fontSize: isConflictRow ? 10 : undefined,
            color: badgeColor,
            flexShrink: 0,
          }}
        >
          {badgeLabel}
        </span>
        <span className="g-truncate" style={{ flex: 1 }} title={ch.Path}>
          {fileName}
        </span>
        {editable ? (
          <div className="g-toolbar-group" style={{ gap: 1 }} onClick={(e) => e.stopPropagation()}>
            {ch.Staged ? (
              <button
                type="button"
                className="g-icon-btn"
                aria-label={`Unstage ${ch.Path}`}
                title="Unstage"
                onClick={() => unstagePaths([ch.Path])}
              >
                <MinusIcon size={10} />
              </button>
            ) : (
              <>
                <button
                  type="button"
                  className="g-icon-btn"
                  aria-label={`Discard ${ch.Path}`}
                  title="Discard changes"
                  onClick={() => discardPaths([ch.Path])}
                >
                  <ResetIcon size={11} />
                </button>
                <button
                  type="button"
                  className="g-icon-btn"
                  aria-label={`Stage ${ch.Path}`}
                  title="Stage"
                  onClick={() => stagePaths([ch.Path])}
                >
                  <PlusIcon size={10} />
                </button>
              </>
            )}
          </div>
        ) : (
          <div className="g-toolbar-group" style={{ gap: 3 }} onClick={(e) => e.stopPropagation()}>
            {conflictMarkersClean ? (
              <span
                aria-label={`No conflict markers detected in ${ch.Path}`}
                title="No conflict markers detected"
                style={{ display: 'inline-flex', alignItems: 'center', color: 'var(--g-add)', padding: '0 2px' }}
              >
                <CheckIcon size={10} />
              </span>
            ) : null}
            <button
              type="button"
              className="g-icon-btn"
              aria-label={`Open Merge Editor for ${ch.Path}`}
              title="Open Merge Editor"
              onClick={() => openMergeEditor(repoPath, ch.Path)}
            >
              <ExternalIcon size={10} />
            </button>
          </div>
        )}
      </div>
    );
  }

  function renderNodes(nodes: FileTreeNode[], isStaged: boolean, depth: number, editable = true) {
    return nodes.map((node) => {
      if (!node.folder && node.change) {
        return renderFileRow(node.change, depth, editable);
      }
      const key = `${editable ? (isStaged ? 's' : 'u') : 'c'}:${node.key}`;
      const closed = Boolean(collapsedDirs[key]);
      return (
        <div key={key}>
          <div
            className="g-tree-row"
            style={{ paddingLeft: 8 + depth * 12 }}
            onClick={() => setCollapsedDirs((prev) => ({ ...prev, [key]: !prev[key] }))}
          >
            {closed ? <ChevronRightIcon size={9} /> : <ChevronDownIcon size={9} />}
            <FolderIcon size={12} />
            <span className="g-truncate" style={{ flex: 1, color: 'var(--g-fg-2)' }}>
              {node.name}
            </span>
            {editable ? (
              <div className="g-toolbar-group" style={{ gap: 1 }} onClick={(e) => e.stopPropagation()}>
                {isStaged ? (
                  <button
                    type="button"
                    className="g-icon-btn"
                    title="Unstage folder"
                    onClick={() => unstagePaths(node.paths)}
                  >
                    <MinusIcon size={10} />
                  </button>
                ) : (
                  <>
                    <button
                      type="button"
                      className="g-icon-btn"
                      title="Discard folder"
                      onClick={() => discardPaths(node.paths)}
                    >
                      <ResetIcon size={11} />
                    </button>
                    <button
                      type="button"
                      className="g-icon-btn"
                      title="Stage folder"
                      onClick={() => stagePaths(node.paths)}
                    >
                      <PlusIcon size={10} />
                    </button>
                  </>
                )}
              </div>
            ) : null}
          </div>
          {!closed ? renderNodes(node.children, isStaged, depth + 1, editable) : null}
        </div>
      );
    });
  }

  const stageAllTitle = filterQuery
    ? 'Stage all unstaged changes (including filtered)'
    : 'Stage all unstaged changes';
  const unstageAllTitle = filterQuery
    ? 'Unstage all staged changes (including filtered)'
    : 'Unstage all staged changes';

  return (
    <div ref={splitHRef} className="g-split-h">
      {/* Left: Filter bar + full-height Unstaged (with Conflicts) / Staged split (matches Desktop) */}
      <div
        ref={filesPaneRef}
        className="g-files-pane"
        style={{ width: paneSizes.changesFilesWidth }}
      >
        <div className="g-subheader" style={{ gap: 4, padding: '0 6px' }}>
          <div style={{ flex: 1, minWidth: 0, display: 'flex', alignItems: 'center', gap: 4 }}>
            <span style={{ display: 'inline-flex', flexShrink: 0, color: 'var(--g-fg-3)' }}>
              <SearchIcon size={11} />
            </span>
            <input
              aria-label="Filter files"
              className="g-input"
              style={{ flex: 1, minWidth: 0, height: 22, fontSize: 11 }}
              placeholder="Filter files..."
              value={fileFilter}
              onChange={(e) => setFileFilter(e.target.value)}
            />
          </div>
          <button
            type="button"
            className="g-icon-btn"
            aria-label={treeMode ? 'Switch to flat list' : 'Switch to tree view'}
            title={treeMode ? 'Flat list' : 'Directory tree'}
            onClick={() => updateFileTreeMode(!treeMode)}
          >
            {treeMode ? <FlatViewIcon size={12} /> : <TreeViewIcon size={12} />}
          </button>
        </div>

        <div ref={listsRef} style={{ flex: 1, minHeight: 0, display: 'flex', flexDirection: 'column' }}>
          {/* Unstaged list (with inline Conflicts group at top when present) */}
          <div
            ref={unstagedRef}
            style={{
              flex: `0 0 ${ratioToPercent(paneSizes.changesUnstagedRatio)}`,
              minHeight: 'min(72px, 50%)',
              maxHeight: 'calc(100% - min(72px, 50%))',
              display: 'flex',
              flexDirection: 'column',
              borderBottom: '1px solid var(--g-border)',
            }}
          >
            <div
              style={{
                minHeight: 26,
                flexShrink: 0,
                display: 'flex',
                alignItems: 'center',
                justifyContent: 'space-between',
                flexWrap: 'wrap',
                gap: '2px 6px',
                padding: '2px 8px',
                fontSize: 11,
                fontWeight: 600,
                color: 'var(--g-fg-1)',
              }}
            >
              <span style={{ display: 'inline-flex', alignItems: 'center', gap: 5 }}>
                <span>Unstaged</span>
                {unstaged.length > 0 ? <span className="g-badge g-nums">{unstaged.length}</span> : null}
                {conflicts.length > 0 ? (
                  <span className="g-badge g-badge--del g-nums" title="Conflicted files">
                    {conflicts.length}
                  </span>
                ) : null}
              </span>
              {unstaged.length > 0 ? (
                <div className="g-toolbar-group" style={{ gap: 2, flexWrap: 'wrap', maxWidth: '100%' }}>
                  <button
                    type="button"
                    style={{ height: 18, minHeight: 18, padding: '0 4px', fontSize: 10 }}
                    onClick={() => discardPaths(unstaged.map((c) => c.Path))}
                  >
                    Discard All
                  </button>
                  <button
                    type="button"
                    title={stageAllTitle}
                    style={{ height: 18, minHeight: 18, padding: '0 4px', fontSize: 10, color: 'var(--g-pine)' }}
                    onClick={() => stagePaths(unstaged.map((c) => c.Path))}
                  >
                    Stage All
                  </button>
                </div>
              ) : null}
            </div>
            <div style={{ flex: 1, minHeight: 0, overflowY: 'auto', padding: '0 4px 4px', display: 'flex', flexDirection: 'column' }}>
              {shownConflicts.length > 0 ? (
                <div data-testid="conflicts-group" style={{ marginBottom: 4 }}>
                  <div
                    style={{
                      padding: '2px 6px',
                      fontSize: 10,
                      fontWeight: 600,
                      letterSpacing: '0.04em',
                      textTransform: 'uppercase',
                      color: 'var(--g-danger)',
                    }}
                  >
                    Conflicts ({shownConflicts.length})
                  </div>
                  {treeMode
                    ? renderNodes(buildFileTree(shownConflicts), false, 0, false)
                    : shownConflicts.map((ch) => renderFileRow(ch, 0, false))}
                </div>
              ) : null}
              {shownUnstaged.length > 0 ? (
                treeMode
                  ? renderNodes(buildFileTree(shownUnstaged), false, 0)
                  : shownUnstaged.map((ch) => renderFileRow(ch, 0))
              ) : shownConflicts.length === 0 ? (
                <div className="g-empty" style={{ padding: 8, fontSize: 11, color: 'var(--g-fg-3)' }}>
                  {unstaged.length + conflicts.length === 0 ? 'No unstaged changes' : 'No matching files'}
                </div>
              ) : null}
            </div>
          </div>

          <SplitResizer
            orientation="horizontal"
            mode="ratio"
            label="Resize unstaged and staged lists"
            value={paneSizes.changesUnstagedRatio}
            min={72}
            minOther={72}
            containerRef={listsRef}
            onPreview={(ratio) => {
              if (unstagedRef.current) {
                unstagedRef.current.style.flexBasis = ratioToPercent(ratio);
              }
            }}
            onCommit={(ratio) => updatePaneSizes({ changesUnstagedRatio: ratio })}
          />

          {/* Staged list */}
          <div
            style={{
              flex: '1 1 0',
              minHeight: 'min(72px, 50%)',
              display: 'flex',
              flexDirection: 'column',
            }}
          >
            <div
              style={{
                minHeight: 26,
                flexShrink: 0,
                display: 'flex',
                alignItems: 'center',
                justifyContent: 'space-between',
                flexWrap: 'wrap',
                gap: '2px 6px',
                padding: '2px 8px',
                fontSize: 11,
                fontWeight: 600,
                color: 'var(--g-fg-1)',
              }}
            >
              <span style={{ display: 'inline-flex', alignItems: 'center', gap: 5 }}>
                <span>Staged</span>
                {staged.length > 0 ? <span className="g-badge g-nums">{staged.length}</span> : null}
              </span>
              {staged.length > 0 ? (
                <button
                  type="button"
                  title={unstageAllTitle}
                  style={{ height: 18, minHeight: 18, padding: '0 4px', fontSize: 10 }}
                  onClick={() => unstagePaths(staged.map((c) => c.Path))}
                >
                  Unstage All
                </button>
              ) : null}
            </div>
            <div style={{ flex: 1, minHeight: 0, overflowY: 'auto', padding: '0 4px 4px', display: 'flex', flexDirection: 'column' }}>
              {shownStaged.length > 0 ? (
                treeMode
                  ? renderNodes(buildFileTree(shownStaged), true, 0)
                  : shownStaged.map((ch) => renderFileRow(ch, 0))
              ) : (
                <div className="g-empty" style={{ padding: 8, fontSize: 11, color: 'var(--g-fg-3)' }}>
                  {staged.length === 0 ? 'No staged changes' : 'No matching files'}
                </div>
              )}
            </div>
          </div>
        </div>
      </div>

      <SplitResizer
        orientation="vertical"
        label="Resize changed files pane"
        value={paneSizes.changesFilesWidth}
        min={160}
        max={520}
        minOther={160}
        containerRef={splitHRef}
        onPreview={(px) => {
          if (filesPaneRef.current) {
            filesPaneRef.current.style.width = `${px}px`;
          }
        }}
        onCommit={(px) => updatePaneSizes({ changesFilesWidth: Math.round(px) })}
      />

      {/* Right: Live Diff Lens (or Conflict Compare View / clean state) + bottom Commit Dock */}
      <div className="g-diff-pane">
        <div className="g-diff-stage-body">
          {changes.length === 0 ? (
            <div className="g-empty">
              <GroveLogo size={36} />
              <strong style={{ fontSize: 13 }}>Working tree is clean</strong>
              <span style={{ color: 'var(--g-fg-3)' }}>
                No unstaged or staged modifications in this repository.
              </span>
              <button
                type="button"
                className="g-btn-primary"
                onClick={() => patchWorkbenchState({ mode: 'graph' })}
              >
                <AllCommitsIcon size={12} />
                <span>Inspect Commit Graph</span>
              </button>
            </div>
          ) : selectedConflictFile ? (
            <ConflictCompareView
              repoPath={repoPath}
              filePath={selectedConflictFile}
              fileChange={selectedConflictChange}
              diff={diff}
              operation={snapshot.Operation}
              loading={diffLoading}
              error={diffError}
              onResolve={resolveConflict}
              onRefresh={onRefresh}
            />
          ) : (
            <DiffLensRouter
              repoPath={repoPath}
              target={isWorkingTreeTarget(selectedTarget) ? selectedTarget : null}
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
          )}
        </div>

        <CommitComposer
          key={contextKey}
          hostId={hostId}
          repoPath={repoPath}
          branchName={branchName}
          detached={detachedHead}
          stagedCount={staged.length}
          hasConflicts={hasConflicts}
          conflictCount={conflicts.length || (snapshot.Operation?.ConflictFiles?.length ?? 0)}
          inProgress={Boolean(snapshot.Operation?.InProgress)}
          opKind={snapshot.Operation?.Kind}
          onReviewStaged={
            staged.length > 0
              ? () =>
                  patchWorkbenchState({
                    selectedTarget: { filePath: staged[0].Path, staged: true },
                  })
              : undefined
          }
          onCommitted={onRefresh}
        />
      </div>
    </div>
  );
}
