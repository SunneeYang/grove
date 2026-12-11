import { useLayoutEffect, useMemo, useRef, useState } from 'react';
import { useVirtualizer } from '@tanstack/react-virtual';
import {
  ArrowDownIcon,
  ArrowUpIcon,
  CloseIcon,
  ExternalIcon,
  SearchIcon,
} from '../icons/GroveIcons';
import type {
  DiffHunk,
  DiffLine,
  DiffTarget,
  DiffViewOptions,
  FileDiff,
  HighlightToken,
  MovedBlock,
} from '../types';
import { confirmAction, notify, openNativeDiff, rpc } from '../vscodeApi';

export interface SemanticAstLensProps {
  repoPath: string;
  target: DiffTarget;
  diff: FileDiff;
  enhancing?: boolean;
  options: DiffViewOptions;
  onUpdateOptions: (partial: Partial<DiffViewOptions>) => void;
  onRefresh?: () => void;
}

type RenderRow =
  | { kind: 'hunk'; hunkIdx: number; hunk: DiffHunk }
  | { kind: 'line'; hunkIdx: number; lineIdx: number; line: DiffLine }
  | { kind: 'gap'; gapId: string; oldStart: number; newStart: number; count: number }
  | { kind: 'expanded'; oldLine: number; newLine: number; text: string; tokens?: HighlightToken[] };

function syntaxColorForType(tokenType: string): string | undefined {
  const t = tokenType.toLowerCase();
  if (!t) return undefined;
  if (t.startsWith('keyword')) return 'var(--g-syn-keyword)';
  if (t.includes('string')) return 'var(--g-syn-string)';
  if (t.startsWith('comment')) return 'var(--g-syn-comment)';
  if (t.includes('type') || t.includes('class') || t.includes('namespace')) return 'var(--g-syn-type)';
  if (t.includes('function')) return 'var(--g-syn-function)';
  if (t.includes('number') || t.includes('constant')) return 'var(--g-syn-number)';
  if (t.includes('operator')) return 'var(--g-syn-operator)';
  if (t.includes('punctuation')) return 'var(--g-syn-punctuation)';
  if (t.includes('attribute') || t.includes('property')) return 'var(--g-syn-attribute)';
  return undefined;
}

function renderTokens(
  text: string,
  tokens: HighlightToken[] | undefined,
  lineKind: DiffLine['Kind'],
  showInvisibles: boolean,
) {
  const formatText = (s: string) =>
    showInvisibles ? s.replace(/ /g, '·').replace(/\t/g, '→   ') : s;

  if (!tokens || tokens.length === 0) {
    return formatText(text);
  }
  return tokens.map((tok, i) => {
    const wordClass = tok.Changed
      ? lineKind === 'addition'
        ? 'g-word-add'
        : lineKind === 'deletion'
          ? 'g-word-del'
          : undefined
      : undefined;
    const color = tok.ColorHex || syntaxColorForType(tok.Type);
    const italic = tok.Type.toLowerCase().startsWith('comment');
    return (
      <span
        key={i}
        className={wordClass}
        style={{ color, fontStyle: italic ? 'italic' : undefined }}
      >
        {formatText(tok.Text)}
      </span>
    );
  });
}

export function SemanticAstLens({
  repoPath,
  target,
  diff,
  enhancing = false,
  options,
  onUpdateOptions,
  onRefresh,
}: SemanticAstLensProps) {
  const hasSemanticData = Boolean(diff.SemanticData && (diff.SemanticData.Entries?.length ?? 0) > 0);
  const [dataMode, setDataMode] = useState<'text' | 'semantic'>(hasSemanticData ? 'semantic' : 'text');
  const [expandedGaps, setExpandedGaps] = useState<Record<string, number>>({});
  const [expandedMoves, setExpandedMoves] = useState<Record<number, boolean>>({});
  const [findOpen, setFindOpen] = useState(false);
  const [findQuery, setFindQuery] = useState('');
  const [matchCursor, setMatchCursor] = useState(0);

  const scrollRef = useRef<HTMLDivElement>(null);
  const minimapRef = useRef<HTMLDivElement>(null);
  const thumbRef = useRef<HTMLDivElement>(null);

  const fileKey = [
    target.filePath,
    target.staged ? '1' : '0',
    target.commitHash ?? '',
    target.refA ?? '',
    target.refB ?? '',
    target.stashRef ?? '',
  ].join('\0');
  const prevFileKeyRef = useRef(fileKey);
  const savedScrollTopRef = useRef(0);
  const userChoseModeRef = useRef(false);

  // Preserve scrollTop when diff upgrades Phase 1 -> Phase 2 or SWR-refreshes on the same file.
  useLayoutEffect(() => {
    const el = scrollRef.current;
    if (prevFileKeyRef.current !== fileKey) {
      prevFileKeyRef.current = fileKey;
      savedScrollTopRef.current = 0;
      userChoseModeRef.current = false;
      setExpandedGaps({});
      setExpandedMoves({});
      setDataMode(hasSemanticData ? 'semantic' : 'text');
      if (el) el.scrollTop = 0;
      return;
    }
    if (hasSemanticData && !userChoseModeRef.current) {
      setDataMode('semantic');
    }
    if (el && savedScrollTopRef.current > 0 && el.scrollTop !== savedScrollTopRef.current) {
      el.scrollTop = savedScrollTopRef.current;
    }
  }, [diff, fileKey, hasSemanticData]);

  const fmtHunks = useMemo(
    () => new Set(diff.Structure?.FormattingHunks ?? []),
    [diff.Structure?.FormattingHunks],
  );
  const cmtHunks = useMemo(
    () => new Set(diff.Structure?.CommentHunks ?? []),
    [diff.Structure?.CommentHunks],
  );

  const { rows, hiddenCount, overviewMarks } = useMemo(() => {
    const hunks = diff.Hunks ?? [];
    const built: RenderRow[] = [];
    const marks: Array<'add' | 'del' | null> = [];
    let hidden = 0;
    let prevOldEnd = 1;
    let prevNewEnd = 1;

    hunks.forEach((hunk, hunkIdx) => {
      if (options.hideFormatting && fmtHunks.has(hunkIdx)) {
        hidden++;
        return;
      }
      if (options.hideComments && cmtHunks.has(hunkIdx)) {
        hidden++;
        return;
      }

      const gapCount = hunk.NewStart - prevNewEnd;
      if (gapCount > 0 && diff.NewLines && diff.NewLines.length > 0) {
        const gapId = `gap-${hunkIdx}`;
        const expanded = expandedGaps[gapId] ?? 0;
        const showLines = Math.min(expanded, gapCount);
        for (let i = 0; i < showLines; i++) {
          const nl = prevNewEnd + i;
          const ol = prevOldEnd + i;
          built.push({
            kind: 'expanded',
            oldLine: ol,
            newLine: nl,
            text: diff.NewLines[nl - 1] ?? '',
            tokens: diff.NewTokens?.[nl - 1],
          });
          marks.push(null);
        }
        const remaining = gapCount - showLines;
        if (remaining > 0) {
          built.push({
            kind: 'gap',
            gapId,
            oldStart: prevOldEnd + showLines,
            newStart: prevNewEnd + showLines,
            count: remaining,
          });
          marks.push(null);
        }
      }

      built.push({ kind: 'hunk', hunkIdx, hunk });
      marks.push(null);
      hunk.Lines.forEach((line, lineIdx) => {
        built.push({ kind: 'line', hunkIdx, lineIdx, line });
        marks.push(
          line.Kind === 'addition' ? 'add' : line.Kind === 'deletion' ? 'del' : null,
        );
      });

      prevOldEnd = hunk.OldStart + Math.max(hunk.OldCount, 0);
      prevNewEnd = hunk.NewStart + Math.max(hunk.NewCount, 0);
    });

    return { rows: built, hiddenCount: hidden, overviewMarks: marks };
  }, [diff.Hunks, diff.NewLines, diff.NewTokens, options.hideFormatting, options.hideComments, fmtHunks, cmtHunks, expandedGaps]);

  const matches = useMemo(() => {
    const q = findQuery.trim().toLowerCase();
    if (!q) return [];
    const indices: number[] = [];
    rows.forEach((r, idx) => {
      if (r.kind === 'line' && r.line.Text.toLowerCase().includes(q)) indices.push(idx);
      else if (r.kind === 'expanded' && r.text.toLowerCase().includes(q)) indices.push(idx);
    });
    return indices;
  }, [rows, findQuery]);

  const semanticEntries = diff.SemanticData?.Entries ?? [];
  const moves: MovedBlock[] = diff.Structure?.Moves ?? [];

  const virtualizer = useVirtualizer({
    count: dataMode === 'semantic' && hasSemanticData ? semanticEntries.length : rows.length,
    getScrollElement: () => scrollRef.current,
    estimateSize: (i) => {
      if (dataMode === 'semantic' && hasSemanticData) return 28;
      const r = rows[i];
      if (r?.kind === 'hunk') return 26;
      if (r?.kind === 'gap') return 24;
      return 20;
    },
    overscan: 20,
  });

  function jumpToMatch(nextIdx: number) {
    if (matches.length === 0) return;
    const wrapped = ((nextIdx % matches.length) + matches.length) % matches.length;
    setMatchCursor(wrapped);
    virtualizer.scrollToIndex(matches[wrapped], { align: 'center' });
  }

  function scrubMinimap(clientY: number) {
    const mapEl = minimapRef.current;
    const scroller = scrollRef.current;
    if (!mapEl || !scroller) return;
    const rect = mapEl.getBoundingClientRect();
    const ratio = Math.max(0, Math.min(1, (clientY - rect.top) / Math.max(rect.height, 1)));
    const maxScroll = Math.max(0, scroller.scrollHeight - scroller.clientHeight);
    scroller.scrollTop = ratio * maxScroll;
    if (thumbRef.current) {
      thumbRef.current.style.top = `${ratio * 85}%`;
    }
  }

  function handleMinimapPointerDown(e: React.PointerEvent<HTMLDivElement>) {
    e.currentTarget.setPointerCapture(e.pointerId);
    scrubMinimap(e.clientY);
  }

  function handleMinimapPointerMove(e: React.PointerEvent<HTMLDivElement>) {
    if (e.buttons !== 1) return;
    scrubMinimap(e.clientY);
  }

  async function handleStageHunk(hunkIdx: number) {
    const hunk = diff.Hunks?.[hunkIdx];
    if (!hunk) return;
    try {
      await rpc('diff.stageHunk', {
        repoPath,
        path: target.filePath,
        hunk,
        staged: Boolean(target.staged),
      });
      onRefresh?.();
    } catch (err) {
      notify('error', 'Hunk action failed', err instanceof Error ? err.message : String(err));
    }
  }

  async function handleDiscardHunk(hunkIdx: number) {
    const hunk = diff.Hunks?.[hunkIdx];
    if (!hunk) return;
    const ok = await confirmAction(
      `Discard hunk #${hunkIdx + 1} in ${target.filePath}?`,
      'Discard Hunk',
      'This cannot be undone.',
    );
    if (!ok) return;
    try {
      await rpc('diff.discardHunk', {
        repoPath,
        path: target.filePath,
        hunk,
      });
      onRefresh?.();
    } catch (err) {
      notify('error', 'Discard hunk failed', err instanceof Error ? err.message : String(err));
    }
  }

  const canMutateHunks = !target.commitHash && !target.refA && !target.refB && !target.stashRef;

  return (
    <div style={{ flex: 1, minHeight: 0, display: 'flex', flexDirection: 'column' }}>
      {/* Semantic AST Lens Toolbar */}
      <div className="g-lens-bar" role="toolbar" aria-label="Semantic diff controls">
        <div className="g-toolbar-group" style={{ gap: 6 }}>
          <button
            type="button"
            className="g-toolbar-btn"
            onClick={() =>
              openNativeDiff({
                repoPath,
                filePath: target.filePath,
                staged: target.staged,
                commitHash: target.commitHash,
                refA: target.refA,
                refB: target.refB,
              })
            }
          >
            <ExternalIcon size={11} />
            <span>VS Code Native</span>
          </button>

          {hasSemanticData ? (
            <div className="g-segmented" role="group" aria-label="Structured diff mode">
              <button
                type="button"
                className={dataMode === 'text' ? 'is-active' : ''}
                onClick={() => {
                  userChoseModeRef.current = true;
                  setDataMode('text');
                }}
              >
                Text
              </button>
              <button
                type="button"
                className={dataMode === 'semantic' ? 'is-active' : ''}
                onClick={() => {
                  userChoseModeRef.current = true;
                  setDataMode('semantic');
                }}
              >
                Semantic
              </button>
            </div>
          ) : null}

          <button
            type="button"
            className={`g-toolbar-btn ${options.hideFormatting ? 'g-badge--pine' : ''}`}
            aria-pressed={options.hideFormatting}
            onClick={() => onUpdateOptions({ hideFormatting: !options.hideFormatting })}
          >
            Hide Fmt
          </button>
          <button
            type="button"
            className={`g-toolbar-btn ${options.hideComments ? 'g-badge--pine' : ''}`}
            aria-pressed={options.hideComments}
            onClick={() => onUpdateOptions({ hideComments: !options.hideComments })}
          >
            Hide Cmt
          </button>

          {hiddenCount > 0 ? (
            <span className="g-badge g-nums">{hiddenCount} hunk(s) hidden</span>
          ) : null}
        </div>

        <div className="g-toolbar-group" style={{ gap: 6 }}>
          {enhancing ? (
            <span className="g-badge g-badge--pine" role="status" aria-live="polite">
              Enhancing…
            </span>
          ) : null}
          {diff.Structure?.Language ? (
            <span className="g-badge">{diff.Structure.Language}</span>
          ) : null}
          <button
            type="button"
            className={`g-icon-btn ${findOpen ? 'is-active' : ''}`}
            aria-label="Find in diff"
            onClick={() => setFindOpen((v) => !v)}
          >
            <SearchIcon size={12} />
          </button>
        </div>
      </div>

      {/* In-diff FindBar */}
      {findOpen ? (
        <div
          style={{
            display: 'flex',
            alignItems: 'center',
            gap: 6,
            padding: '4px 10px',
            borderBottom: '1px solid var(--g-border)',
            background: 'var(--g-bg-panel)',
          }}
        >
          <input
            aria-label="Find in diff query"
            className="g-input"
            style={{ maxWidth: 240 }}
            placeholder="Find in diff..."
            value={findQuery}
            onChange={(e) => {
              setFindQuery(e.target.value);
              setMatchCursor(0);
            }}
            onKeyDown={(e) => {
              if (e.key === 'Enter') jumpToMatch(e.shiftKey ? matchCursor - 1 : matchCursor + 1);
              if (e.key === 'Escape') setFindOpen(false);
            }}
          />
          <span className="g-nums" style={{ fontSize: 11, color: 'var(--g-fg-2)' }}>
            {matches.length > 0 ? `${matchCursor + 1}/${matches.length}` : '0 matches'}
          </span>
          <button
            type="button"
            className="g-icon-btn"
            aria-label="Previous match"
            disabled={matches.length === 0}
            onClick={() => jumpToMatch(matchCursor - 1)}
          >
            <ArrowUpIcon size={10} />
          </button>
          <button
            type="button"
            className="g-icon-btn"
            aria-label="Next match"
            disabled={matches.length === 0}
            onClick={() => jumpToMatch(matchCursor + 1)}
          >
            <ArrowDownIcon size={10} />
          </button>
          <button
            type="button"
            className="g-icon-btn"
            aria-label="Close find bar"
            onClick={() => setFindOpen(false)}
          >
            <CloseIcon size={10} />
          </button>
        </div>
      ) : null}

      {/* Moved Blocks inline cards */}
      {moves.length > 0 && dataMode === 'text' ? (
        <div
          style={{
            padding: '6px 10px',
            borderBottom: '1px solid var(--g-border)',
            background: 'var(--g-move-bg)',
            display: 'flex',
            flexDirection: 'column',
            gap: 6,
          }}
        >
          {moves.map((mv, idx) => {
            const open = Boolean(expandedMoves[idx]);
            return (
              <div
                key={`${mv.Name}-${idx}`}
                style={{
                  border: '1px solid var(--g-border-strong)',
                  borderRadius: 'var(--g-radius-sm)',
                  background: 'var(--g-bg-elevated)',
                  padding: '5px 8px',
                }}
              >
                <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', gap: 8 }}>
                  <div style={{ display: 'flex', alignItems: 'center', gap: 6, minWidth: 0 }}>
                    <span className="g-badge g-badge--move">Moved {mv.Kind}</span>
                    <span className="g-mono g-truncate" style={{ fontWeight: 600 }}>
                      {mv.Name}
                    </span>
                    <span className="g-mono" style={{ fontSize: 11, color: 'var(--g-fg-3)' }}>
                      L{mv.OldStart}–{mv.OldEnd} → L{mv.NewStart}–{mv.NewEnd}
                    </span>
                    {mv.Modified ? <span className="g-badge g-badge--mod">Modified</span> : null}
                  </div>
                  <button
                    type="button"
                    className="g-toolbar-btn"
                    onClick={() =>
                      setExpandedMoves((prev) => ({ ...prev, [idx]: !prev[idx] }))
                    }
                  >
                    {open ? 'Hide original' : 'Compare with original'}
                  </button>
                </div>
                {open ? (
                  <div
                    data-testid={`moved-block-card-${idx}`}
                    style={{
                      marginTop: 6,
                      borderTop: '1px solid var(--g-border)',
                      paddingTop: 6,
                      maxHeight: 200,
                      overflow: 'auto',
                    }}
                  >
                    {mv.HunkLines && mv.HunkLines.length > 0 ? (
                      mv.HunkLines.map((line, li) => (
                        <div
                          key={li}
                          className={`g-diff-line ${
                            line.Kind === 'addition'
                              ? 'g-diff-line--add'
                              : line.Kind === 'deletion'
                                ? 'g-diff-line--del'
                                : ''
                          }`}
                        >
                          <span className="g-diff-gutter">{line.OldLine || ''}</span>
                          <span className="g-diff-gutter">{line.NewLine || ''}</span>
                          <span className="g-diff-sign">
                            {line.Kind === 'addition' ? '+' : line.Kind === 'deletion' ? '-' : ' '}
                          </span>
                          <span>{line.Text}</span>
                        </div>
                      ))
                    ) : (
                      <div className="g-mono" style={{ fontSize: 11, color: 'var(--g-fg-2)' }}>
                        Moved verbatim from lines {mv.OldStart}–{mv.OldEnd}.
                      </div>
                    )}
                  </div>
                ) : null}
              </div>
            );
          })}
        </div>
      ) : null}

      {/* Main virtualized scroll body + 10px overview minimap */}
      <div style={{ flex: 1, minHeight: 0, display: 'flex', position: 'relative' }}>
        <div
          ref={scrollRef}
          style={{ flex: 1, minWidth: 0, overflow: 'auto' }}
          onScroll={(e) => {
            savedScrollTopRef.current = e.currentTarget.scrollTop;
          }}
        >
          {dataMode === 'semantic' && hasSemanticData ? (
            <div style={{ height: virtualizer.getTotalSize(), position: 'relative' }}>
              {virtualizer.getVirtualItems().map((item) => {
                const entry = semanticEntries[item.index];
                const badgeClass =
                  entry.Status === 'added'
                    ? 'g-badge--add'
                    : entry.Status === 'removed'
                      ? 'g-badge--del'
                      : 'g-badge--mod';
                return (
                  <div
                    key={`${entry.Path}-${item.index}`}
                    style={{
                      position: 'absolute',
                      top: 0,
                      left: 0,
                      width: '100%',
                      height: item.size,
                      transform: `translateY(${item.start}px)`,
                      display: 'flex',
                      alignItems: 'center',
                      gap: 8,
                      padding: '0 10px',
                      borderBottom: '1px solid var(--g-border)',
                    }}
                  >
                    <span className={`g-badge ${badgeClass}`}>{entry.Status}</span>
                    <span className="g-mono" style={{ fontWeight: 600 }}>
                      {entry.Path}
                    </span>
                    <span className="g-mono g-truncate" style={{ color: 'var(--g-fg-2)' }}>
                      {entry.Status === 'modified' ? (
                        <>
                          <span className="g-cell-old">{entry.OldValue}</span>
                          <span className="g-cell-new">{entry.NewValue}</span>
                        </>
                      ) : entry.Status === 'removed' ? (
                        <span className="g-cell-old">{entry.OldValue}</span>
                      ) : (
                        <span className="g-cell-new">{entry.NewValue}</span>
                      )}
                    </span>
                  </div>
                );
              })}
            </div>
          ) : rows.length === 0 ? (
            <div className="g-empty">
              <span>
                {hiddenCount > 0
                  ? 'All hunks are hidden by formatting/comment filters.'
                  : 'No text hunks to display.'}
              </span>
            </div>
          ) : (
            <div style={{ height: virtualizer.getTotalSize(), position: 'relative' }}>
              {virtualizer.getVirtualItems().map((item) => {
                const row = rows[item.index];
                if (row.kind === 'gap') {
                  return (
                    <div
                      key={row.gapId}
                      className="g-gap-bar"
                      style={{
                        position: 'absolute',
                        top: 0,
                        left: 0,
                        width: '100%',
                        height: item.size,
                        transform: `translateY(${item.start}px)`,
                      }}
                    >
                      <span className="g-nums">{row.count} unchanged lines</span>
                      <button
                        type="button"
                        style={{ height: 20, minHeight: 20, fontSize: 11 }}
                        onClick={() =>
                          setExpandedGaps((prev) => ({
                            ...prev,
                            [row.gapId]: (prev[row.gapId] ?? 0) + 20,
                          }))
                        }
                      >
                        +20
                      </button>
                      <button
                        type="button"
                        style={{ height: 20, minHeight: 20, fontSize: 11 }}
                        onClick={() =>
                          setExpandedGaps((prev) => ({
                            ...prev,
                            [row.gapId]: (prev[row.gapId] ?? 0) + row.count,
                          }))
                        }
                      >
                        Expand all
                      </button>
                    </div>
                  );
                }

                if (row.kind === 'hunk') {
                  return (
                    <div
                      key={`hunk-${row.hunkIdx}`}
                      className="g-hunk-header"
                      style={{
                        position: 'absolute',
                        top: 0,
                        left: 0,
                        width: '100%',
                        height: item.size,
                        transform: `translateY(${item.start}px)`,
                      }}
                    >
                      <span className="g-truncate">
                        {row.hunk.Header}
                        {row.hunk.Scope ? ` · ${row.hunk.Scope}` : ''}
                      </span>
                      {canMutateHunks ? (
                        <div className="g-toolbar-group" style={{ gap: 4 }}>
                          <button
                            type="button"
                            style={{ height: 20, minHeight: 20, fontSize: 11 }}
                            onClick={() => handleStageHunk(row.hunkIdx)}
                          >
                            {target.staged ? 'Unstage Hunk' : 'Stage Hunk'}
                          </button>
                          {!target.staged ? (
                            <button
                              type="button"
                              style={{ height: 20, minHeight: 20, fontSize: 11, color: 'var(--g-danger)' }}
                              onClick={() => handleDiscardHunk(row.hunkIdx)}
                            >
                              Discard Hunk
                            </button>
                          ) : null}
                        </div>
                      ) : null}
                    </div>
                  );
                }

                if (row.kind === 'expanded') {
                  return (
                    <div
                      key={`exp-${row.newLine}`}
                      className={`g-diff-line ${options.wordWrap ? 'is-wrap' : ''}`}
                      style={{
                        position: 'absolute',
                        top: 0,
                        left: 0,
                        width: '100%',
                        height: item.size,
                        transform: `translateY(${item.start}px)`,
                      }}
                    >
                      <span className="g-diff-gutter">{row.oldLine}</span>
                      <span className="g-diff-gutter">{row.newLine}</span>
                      <span className="g-diff-sign"> </span>
                      <span>
                        {renderTokens(row.text, row.tokens, 'context', options.showInvisibles)}
                      </span>
                    </div>
                  );
                }

                const { line } = row;
                const isAdd = line.Kind === 'addition';
                const isDel = line.Kind === 'deletion';
                return (
                  <div
                    key={`l-${row.hunkIdx}-${row.lineIdx}`}
                    className={`g-diff-line ${isAdd ? 'g-diff-line--add' : isDel ? 'g-diff-line--del' : ''} ${options.wordWrap ? 'is-wrap' : ''}`}
                    style={{
                      position: 'absolute',
                      top: 0,
                      left: 0,
                      width: '100%',
                      height: item.size,
                      transform: `translateY(${item.start}px)`,
                    }}
                  >
                    <span className="g-diff-gutter">{line.OldLine > 0 ? line.OldLine : ''}</span>
                    <span className="g-diff-gutter">{line.NewLine > 0 ? line.NewLine : ''}</span>
                    <span
                      className="g-diff-sign"
                      style={{ color: isAdd ? 'var(--g-add)' : isDel ? 'var(--g-del)' : 'var(--g-fg-4)' }}
                    >
                      {isAdd ? '+' : isDel ? '-' : ' '}
                    </span>
                    <span>
                      {renderTokens(line.Text, line.Tokens, line.Kind, options.showInvisibles)}
                    </span>
                  </div>
                );
              })}
            </div>
          )}
        </div>

        {/* 10px right-edge overview minimap (direct ref scrub) */}
        {dataMode === 'text' && overviewMarks.length > 0 ? (
          <div
            ref={minimapRef}
            className="g-minimap"
            role="scrollbar"
            aria-label="Diff overview minimap"
            aria-valuenow={0}
            onPointerDown={handleMinimapPointerDown}
            onPointerMove={handleMinimapPointerMove}
          >
            {overviewMarks.map((mark, idx) =>
              mark ? (
                <div
                  key={idx}
                  style={{
                    position: 'absolute',
                    left: 1,
                    right: 1,
                    top: `${(idx / overviewMarks.length) * 100}%`,
                    height: Math.max(2, 100 / overviewMarks.length),
                    background: mark === 'add' ? 'var(--g-add)' : 'var(--g-del)',
                    opacity: 0.7,
                  }}
                />
              ) : null,
            )}
            <div ref={thumbRef} className="g-minimap-thumb" style={{ top: '0%', height: '15%' }} />
          </div>
        ) : null}
      </div>
    </div>
  );
}
