import { useEffect, useMemo, useRef, useState } from 'react';
import {
  AllCommitsIcon,
  CheckIcon,
  ChevronDownIcon,
  ChevronRightIcon,
  FlatViewIcon,
  FolderIcon,
  GroveLogo,
  MinusIcon,
  PlusIcon,
  ResetIcon,
  TreeViewIcon,
} from '../icons/GroveIcons';
import { DiffLensRouter } from '../lenses/DiffLensRouter';
import {
  isWorkingTreeTarget,
  patchWorkbenchState,
  updateDiffOptions,
  useEffectiveRepoPath,
  useWorkbenchSlice,
} from '../store/useWorkbenchStore';
import type { CommitItem, FileChange } from '../types';
import { confirmAction, notify, rpc } from '../vscodeApi';

export interface ChangesStageProps {
  onRefresh: () => void;
  onReloadDiffOptions: (opts: { tableFormat?: string; tableKeyColumn?: string }) => void;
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
    case 'R':
      return 'var(--g-move)';
    case '?':
      return 'var(--g-untracked)';
    default:
      return 'var(--g-mod)';
  }
}

function getCommitShortcutHint(): string {
  const platform =
    typeof navigator !== 'undefined'
      ? `${navigator.platform ?? ''} ${navigator.userAgent ?? ''}`
      : '';
  return /mac/i.test(platform) ? '⌘↩' : 'Ctrl+Enter';
}

/** Leaf component so typing in summary/body never re-renders the file list or diff lens. */
function CommitComposer({
  hostId,
  repoPath,
  stagedCount,
  onCommitted,
}: {
  hostId: string;
  repoPath: string;
  stagedCount: number;
  onCommitted: () => void;
}) {
  const [summary, setSummary] = useState('');
  const [body, setBody] = useState('');
  const [bodyOpen, setBodyOpen] = useState(false);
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
        setBodyOpen(true);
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
      notify('error', 'Commit failed', err instanceof Error ? err.message : String(err));
    } finally {
      setBusy(false);
    }
  }

  return (
    <div
      style={{
        padding: 8,
        borderTop: '1px solid var(--g-border-strong)',
        background: 'var(--g-bg-panel)',
        display: 'flex',
        flexDirection: 'column',
        gap: 6,
      }}
    >
      <div style={{ display: 'flex', alignItems: 'center', gap: 6 }}>
        <input
          aria-label="Commit summary"
          className="g-input"
          placeholder="Commit summary..."
          value={summary}
          onChange={(e) => handleSummaryChange(e.target.value)}
          onKeyDown={(e) => {
            if ((e.metaKey || e.ctrlKey) && e.key === 'Enter') {
              e.preventDefault();
              handleCommit();
            }
          }}
        />
        <span
          className="g-mono"
          title="Recommended 50 / max 72 characters"
          style={{ fontSize: 10.5, color: meterColor, flexShrink: 0 }}
        >
          {len}/72
        </span>
      </div>

      {bodyOpen ? (
        <textarea
          aria-label="Commit body"
          className="g-textarea"
          rows={3}
          placeholder="Optional description..."
          value={body}
          onChange={(e) => handleBodyChange(e.target.value)}
          onKeyDown={(e) => {
            if ((e.metaKey || e.ctrlKey) && e.key === 'Enter') {
              e.preventDefault();
              handleCommit();
            }
          }}
        />
      ) : null}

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
        <div
          style={{
            display: 'flex',
            flexWrap: 'wrap',
            alignItems: 'center',
            gap: 8,
            minWidth: 0,
          }}
        >
          <label style={{ display: 'inline-flex', alignItems: 'center', gap: 4, fontSize: 11, cursor: 'pointer' }}>
            <input
              type="checkbox"
              checked={amend}
              onChange={(e) => toggleAmend(e.target.checked)}
            />
            <span>Amend</span>
          </label>
          <button
            type="button"
            style={{ height: 20, minHeight: 20, fontSize: 10.5, color: 'var(--g-fg-2)' }}
            onClick={() => setBodyOpen((v) => !v)}
          >
            {bodyOpen ? 'Hide Body' : '+ Body'}
          </button>
        </div>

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

export function ChangesStage({ onRefresh, onReloadDiffOptions }: ChangesStageProps) {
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

  const [treeMode, setTreeMode] = useState(false);
  const [collapsedDirs, setCollapsedDirs] = useState<Record<string, boolean>>({});

  const changes = snapshot?.Changes ?? [];
  const { unstaged, staged } = useMemo(() => {
    const u: FileChange[] = [];
    const s: FileChange[] = [];
    for (const ch of changes) {
      if (ch.Staged) s.push(ch);
      else u.push(ch);
    }
    return { unstaged: u, staged: s };
  }, [changes]);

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

  if (changes.length === 0) {
    return (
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
    );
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

  function renderFileRow(ch: FileChange, depth: number) {
    const selected =
      isWorkingTreeTarget(selectedTarget) &&
      selectedTarget.filePath === ch.Path &&
      Boolean(selectedTarget.staged) === ch.Staged;
    const fileName = treeMode ? ch.Path.split('/').pop() ?? ch.Path : ch.Path;

    return (
      <div
        key={`${ch.Staged ? 's' : 'u'}:${ch.Path}`}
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
            width: 14,
            textAlign: 'center',
            fontWeight: 700,
            color: statusBadgeColor(ch.Status),
            flexShrink: 0,
          }}
        >
          {ch.Status}
        </span>
        <span className="g-truncate" style={{ flex: 1 }} title={ch.Path}>
          {fileName}
        </span>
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
      </div>
    );
  }

  function renderNodes(nodes: FileTreeNode[], isStaged: boolean, depth: number) {
    return nodes.map((node) => {
      if (!node.folder && node.change) {
        return renderFileRow(node.change, depth);
      }
      const key = `${isStaged ? 's' : 'u'}:${node.key}`;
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
          </div>
          {!closed ? renderNodes(node.children, isStaged, depth + 1) : null}
        </div>
      );
    });
  }

  return (
    <div className="g-split-h">
      {/* Left: Unstaged / Staged + Commit Composer */}
      <div className="g-files-pane">
        <div className="g-subheader">
          <span style={{ fontSize: 11, fontWeight: 600, color: 'var(--g-fg-2)' }}>
            CHANGES ({changes.length})
          </span>
          <button
            type="button"
            className="g-icon-btn"
            aria-label={treeMode ? 'Switch to flat list' : 'Switch to tree view'}
            title={treeMode ? 'Flat list' : 'Directory tree'}
            onClick={() => setTreeMode((v) => !v)}
          >
            {treeMode ? <FlatViewIcon size={12} /> : <TreeViewIcon size={12} />}
          </button>
        </div>

        {/* Unstaged list */}
        <div style={{ flex: 1, minHeight: 0, display: 'flex', flexDirection: 'column', borderBottom: '1px solid var(--g-border)' }}>
          <div
            style={{
              height: 24,
              display: 'flex',
              alignItems: 'center',
              justifyContent: 'space-between',
              padding: '0 8px',
              fontSize: 10.5,
              fontWeight: 600,
              color: 'var(--g-fg-3)',
            }}
          >
            <span>UNSTAGED ({unstaged.length})</span>
            {unstaged.length > 0 ? (
              <div className="g-toolbar-group" style={{ gap: 2 }}>
                <button
                  type="button"
                  style={{ height: 18, minHeight: 18, fontSize: 10 }}
                  onClick={() => discardPaths(unstaged.map((c) => c.Path))}
                >
                  Discard All
                </button>
                <button
                  type="button"
                  style={{ height: 18, minHeight: 18, fontSize: 10, color: 'var(--g-pine)' }}
                  onClick={() => stagePaths(unstaged.map((c) => c.Path))}
                >
                  Stage All
                </button>
              </div>
            ) : null}
          </div>
          <div style={{ flex: 1, overflowY: 'auto', padding: '0 4px 4px' }}>
            {treeMode
              ? renderNodes(buildFileTree(unstaged), false, 0)
              : unstaged.map((ch) => renderFileRow(ch, 0))}
          </div>
        </div>

        {/* Staged list */}
        <div style={{ flex: 1, minHeight: 0, display: 'flex', flexDirection: 'column' }}>
          <div
            style={{
              height: 24,
              display: 'flex',
              alignItems: 'center',
              justifyContent: 'space-between',
              padding: '0 8px',
              fontSize: 10.5,
              fontWeight: 600,
              color: 'var(--g-fg-3)',
            }}
          >
            <span>STAGED ({staged.length})</span>
            {staged.length > 0 ? (
              <button
                type="button"
                style={{ height: 18, minHeight: 18, fontSize: 10 }}
                onClick={() => unstagePaths(staged.map((c) => c.Path))}
              >
                Unstage All
              </button>
            ) : null}
          </div>
          <div style={{ flex: 1, overflowY: 'auto', padding: '0 4px 4px' }}>
            {treeMode
              ? renderNodes(buildFileTree(staged), true, 0)
              : staged.map((ch) => renderFileRow(ch, 0))}
          </div>
        </div>

        <CommitComposer
          hostId={hostId}
          repoPath={repoPath}
          stagedCount={staged.length}
          onCommitted={onRefresh}
        />
      </div>

      {/* Right: Live Diff Lens */}
      <div className="g-diff-pane">
        <DiffLensRouter
          repoPath={repoPath}
          target={isWorkingTreeTarget(selectedTarget) ? selectedTarget : null}
          diff={diff}
          loading={diffLoading}
          enhancing={diffEnhancing}
          error={diffError}
          options={diffOptions}
          onUpdateOptions={updateDiffOptions}
          onReloadOptions={onReloadDiffOptions}
          onRefresh={onRefresh}
        />
      </div>
    </div>
  );
}
