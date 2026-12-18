import { useEffect, useMemo, useRef, useState, type ReactNode } from 'react';
import {
  ArrowDownIcon,
  ArrowUpIcon,
  CheckIcon,
  ExternalIcon,
  WarnTriangleIcon,
} from '../icons/GroveIcons';
import type {
  ConflictAlignedRow,
  ConflictCell,
  ConflictDiff,
  ConflictResolution,
  ConflictSide,
  FileChange,
  FileDiff,
  HighlightToken,
  RepoOperationState,
  WordSpan,
} from '../types';
import { openMergeEditor } from '../vscodeApi';

export interface ResolveConflictExpected {
  expectedCode?: string;
  expectedOursOID?: string;
  expectedTheirsOID?: string;
  requireCleanMarkers?: boolean;
}

export interface ConflictCompareViewProps {
  repoPath: string;
  filePath: string;
  fileChange: FileChange | null;
  diff: FileDiff | null;
  operation: RepoOperationState | null | undefined;
  loading: boolean;
  error: string | null;
  onResolve: (
    path: string,
    resolution: ConflictResolution,
    expected?: ResolveConflictExpected,
  ) => Promise<void> | void;
  onRefresh: () => void;
}

export interface ConflictAbsence {
  oursAbsent: boolean;
  theirsAbsent: boolean;
  known: boolean;
}

function normalizeXYCode(raw?: string | null): string {
  const code = (raw ?? '').trim().toUpperCase();
  switch (code) {
    case 'UU':
    case 'AA':
    case 'DU':
    case 'UD':
    case 'DD':
    case 'AU':
    case 'UA':
      return code;
    default:
      return '';
  }
}

export function canonicalConflictCode(
  ch: FileChange | null | undefined,
  conflict?: ConflictDiff | null,
): string {
  // Always prioritize live snapshot Changes XY code over potentially stale diff.Conflict.Code.
  const fromChange = normalizeXYCode(ch?.ConflictCode) || normalizeXYCode(ch?.Status);
  if (fromChange) return fromChange;
  const fromConflict = normalizeXYCode(conflict?.Code);
  if (fromConflict) return fromConflict;
  const fallback = (ch?.Status || conflict?.Code || '').trim().toUpperCase();
  return fallback === 'U' ? 'U' : '';
}

export function conflictAbsenceFromCode(
  code: string,
  conflict?: ConflictDiff | null,
): ConflictAbsence {
  switch (code.trim().toUpperCase()) {
    case 'UU':
    case 'AA':
      return { oursAbsent: false, theirsAbsent: false, known: true };
    case 'DU':
    case 'UA':
      return { oursAbsent: true, theirsAbsent: false, known: true };
    case 'UD':
    case 'AU':
      return { oursAbsent: false, theirsAbsent: true, known: true };
    case 'DD':
      return { oursAbsent: true, theirsAbsent: true, known: true };
  }
  if (conflict) {
    return {
      oursAbsent: Boolean(conflict.Ours?.Absent),
      theirsAbsent: Boolean(conflict.Theirs?.Absent),
      known: true,
    };
  }
  return { oursAbsent: false, theirsAbsent: false, known: false };
}

export function conflictCodeTone(code: string, isBinary?: boolean): string {
  if (isBinary) return 'var(--g-fg-2)';
  switch (code) {
    case 'DU':
    case 'UD':
    case 'DD':
      return 'var(--g-danger)';
    default:
      return 'var(--g-mod)';
  }
}

export function conflictHumanDescription(code: string, isBinary?: boolean): string {
  const base = (() => {
    switch (code) {
      case 'UU':
        return 'Both modified';
      case 'AA':
        return 'Both added';
      case 'DU':
        return 'Deleted by us / Modified by them';
      case 'UD':
        return 'Modified by us / Deleted by them';
      case 'DD':
        return 'Both deleted';
      case 'AU':
        return 'Added by us / Deleted by them';
      case 'UA':
        return 'Deleted by us / Added by them';
      default:
        return 'Unresolved conflict';
    }
  })();
  return isBinary ? `Binary · ${base}` : base;
}

function formatByteSize(bytes: number | undefined): string {
  if (!bytes || bytes <= 0) return '0 B';
  if (bytes < 1024) return `${bytes} B`;
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KiB`;
  return `${(bytes / (1024 * 1024)).toFixed(2)} MiB`;
}

function syntaxColorForType(type: string): string | undefined {
  const t = type.toLowerCase();
  if (t.startsWith('comment')) return 'var(--g-syn-comment)';
  if (t.startsWith('string') || t.includes('char')) return 'var(--g-syn-string)';
  if (t.startsWith('keyword') || t.includes('storage')) return 'var(--g-syn-keyword)';
  if (t.startsWith('number') || t.includes('constant')) return 'var(--g-syn-number)';
  if (t.startsWith('function') || t.includes('method')) return 'var(--g-syn-function)';
  if (t.startsWith('type') || t.includes('class') || t.includes('struct')) return 'var(--g-syn-type)';
  if (t.includes('operator')) return 'var(--g-syn-operator)';
  if (t.includes('punctuation')) return 'var(--g-syn-punctuation)';
  if (t.includes('attribute') || t.includes('property')) return 'var(--g-syn-attribute)';
  return undefined;
}

/** Map UTF-8 byte offsets to JS UTF-16 string indices so WordSpans never split multi-byte chars. */
function utf8ByteOffsetsToCharIndices(text: string): number[] {
  const map: number[] = [0];
  let bytePos = 0;
  for (let i = 0; i < text.length; ) {
    const cp = text.codePointAt(i) ?? 0;
    const charLen = cp > 0xffff ? 2 : 1;
    const byteLen = cp < 0x80 ? 1 : cp < 0x800 ? 2 : cp < 0x10000 ? 3 : 4;
    for (let b = 0; b < byteLen; b++) {
      bytePos += 1;
      map[bytePos] = i + charLen;
    }
    i += charLen;
  }
  return map;
}

function renderCellCode(
  cell: ConflictCell,
  side: 'ours' | 'theirs',
) {
  const text = cell.Text ?? '';
  const tokens: HighlightToken[] = cell.Tokens ?? [];
  const spans: WordSpan[] = cell.WordSpans ?? [];
  const wordClass = side === 'ours' ? 'g-conflict-word--ours' : 'g-conflict-word--theirs';

  if (spans.length === 0) {
    if (tokens.length === 0) return text;
    return tokens.map((tok, i) => {
      const color = tok.ColorHex || syntaxColorForType(tok.Type);
      const italic = tok.Type.toLowerCase().startsWith('comment');
      return (
        <span key={i} style={{ color, fontStyle: italic ? 'italic' : undefined }}>
          {tok.Text}
        </span>
      );
    });
  }

  // Convert UTF-8 byte spans into normalized UTF-16 char ranges.
  const byteMap = utf8ByteOffsetsToCharIndices(text);
  const maxByte = byteMap.length - 1;
  const charSpans = spans
    .map((s) => ({
      start: byteMap[Math.max(0, Math.min(maxByte, s.Start))] ?? 0,
      end: byteMap[Math.max(0, Math.min(maxByte, s.End))] ?? text.length,
    }))
    .filter((s) => s.end > s.start)
    .sort((a, b) => a.start - b.start);

  if (charSpans.length === 0) {
    return text;
  }

  if (tokens.length === 0) {
    const parts: ReactNode[] = [];
    let cursor = 0;
    charSpans.forEach((sp, idx) => {
      const st = Math.max(cursor, sp.start);
      if (st > cursor) {
        parts.push(<span key={`p-${idx}`}>{text.slice(cursor, st)}</span>);
      }
      if (sp.end > st) {
        parts.push(
          <span key={`w-${idx}`} className={wordClass}>
            {text.slice(st, sp.end)}
          </span>,
        );
        cursor = sp.end;
      }
    });
    if (cursor < text.length) {
      parts.push(<span key="tail">{text.slice(cursor)}</span>);
    }
    return parts;
  }

  // Intersect syntax tokens with char-level WordSpans.
  const out: ReactNode[] = [];
  let charPos = 0;
  let keyIdx = 0;
  for (const tok of tokens) {
    const tokText = tok.Text ?? '';
    const tokStart = charPos;
    const tokEnd = charPos + tokText.length;
    charPos = tokEnd;
    if (!tokText) continue;

    const color = tok.ColorHex || syntaxColorForType(tok.Type);
    const italic = tok.Type.toLowerCase().startsWith('comment');
    const style = { color, fontStyle: italic ? ('italic' as const) : undefined };

    let cur = tokStart;
    for (const sp of charSpans) {
      if (sp.end <= cur) continue;
      if (sp.start >= tokEnd) break;
      if (sp.start > cur) {
        out.push(
          <span key={keyIdx++} style={style}>
            {tokText.slice(cur - tokStart, sp.start - tokStart)}
          </span>,
        );
      }
      const hiStart = Math.max(cur, sp.start);
      const hiEnd = Math.min(tokEnd, sp.end);
      if (hiEnd > hiStart) {
        out.push(
          <span key={keyIdx++} className={wordClass} style={style}>
            {tokText.slice(hiStart - tokStart, hiEnd - tokStart)}
          </span>,
        );
        cur = hiEnd;
      }
    }
    if (cur < tokEnd) {
      out.push(
        <span key={keyIdx++} style={style}>
          {tokText.slice(cur - tokStart)}
        </span>,
      );
    }
  }
  return out;
}

interface SideActionMeta {
  buttonLabel: string;
  confirmTitle: string;
  confirmVerb: string;
  consequence: string;
  danger: boolean;
  isDelete: boolean;
}

function getSideActionMeta(
  side: 'ours' | 'theirs',
  filePath: string,
  sideLabel: string,
  sideAbsent: boolean,
  otherAbsent: boolean,
  known: boolean,
  regionCount: number,
): SideActionMeta {
  const sideName = side === 'ours' ? 'Ours' : 'Theirs';
  if (!known) {
    return {
      buttonLabel: side === 'ours' ? 'Use Ours…' : 'Use Theirs…',
      confirmTitle: `Resolve using ${sideName}?`,
      confirmVerb: `Use ${sideName}`,
      consequence: `Stage metadata is unavailable from this sidecar. Resolving ${filePath} with ${sideName} will overwrite the working copy, or delete the file if absent on that side, and stage the result.`,
      danger: true,
      isDelete: false,
    };
  }
  if (sideAbsent) {
    return {
      buttonLabel: 'Delete file…',
      confirmTitle: `Delete ${filePath}?`,
      confirmVerb: 'Delete File',
      consequence: `Delete ${filePath} from the working tree (${sideLabel} deleted this file) and stage the removal.`,
      danger: true,
      isDelete: true,
    };
  }
  if (otherAbsent) {
    return {
      buttonLabel: 'Keep modified…',
      confirmTitle: `Keep ${sideName} version?`,
      confirmVerb: `Keep ${sideName}`,
      consequence: `Keep the ${sideLabel} version of ${filePath} in the working tree and stage it as resolved.`,
      danger: false,
      isDelete: false,
    };
  }
  const regionNote =
    regionCount > 0 ? ` (all ${regionCount} conflict ${regionCount === 1 ? 'region' : 'regions'})` : '';
  return {
    buttonLabel: side === 'ours' ? 'Use Ours…' : 'Use Theirs…',
    confirmTitle: `Use ${sideName} for entire file?`,
    confirmVerb: `Use ${sideName}`,
    consequence: `Replace entire ${filePath}${regionNote} with ${sideLabel} and stage it as resolved.`,
    danger: false,
    isDelete: false,
  };
}

interface BoundConfirm {
  resolution: ConflictResolution;
  title: string;
  confirmVerb: string;
  consequence: string;
  sideLabel: string;
  sideSHA: string;
  danger: boolean;
  // Snapshot identity guard
  repoPath: string;
  filePath: string;
  conflictCode: string;
  oursBlobOID: string;
  theirsBlobOID: string;
  opKind: string;
  currentSHA: string;
}

type DisplaySegment =
  | { kind: 'row'; rowIdx: number; row: ConflictAlignedRow }
  | { kind: 'gap'; gapId: string; startRow: number; endRow: number; count: number };

const CONTEXT_KEEP = 3;
const GAP_MIN_COLLAPSE = 8;

function buildDisplaySegments(
  rows: ConflictAlignedRow[],
  expandedGaps: Record<string, boolean>,
): DisplaySegment[] {
  const out: DisplaySegment[] = [];
  let i = 0;
  while (i < rows.length) {
    if (rows[i].Kind !== 'context') {
      out.push({ kind: 'row', rowIdx: i, row: rows[i] });
      i += 1;
      continue;
    }
    const runStart = i;
    while (i < rows.length && rows[i].Kind === 'context') {
      i += 1;
    }
    const runEnd = i; // exclusive
    const runLen = runEnd - runStart;
    const isLeading = runStart === 0;
    const isTrailing = runEnd === rows.length;

    const headKeep = isLeading ? 0 : CONTEXT_KEEP;
    const tailKeep = isTrailing ? 0 : CONTEXT_KEEP;
    const hiddenCount = runLen - headKeep - tailKeep;
    const gapId = `${runStart}:${runEnd}`;

    if (runLen <= GAP_MIN_COLLAPSE || hiddenCount <= 0) {
      for (let r = runStart; r < runEnd; r++) {
        out.push({ kind: 'row', rowIdx: r, row: rows[r] });
      }
      continue;
    }

    if (expandedGaps[gapId]) {
      for (let r = runStart; r < runEnd; r++) {
        out.push({ kind: 'row', rowIdx: r, row: rows[r] });
      }
      out.push({
        kind: 'gap',
        gapId,
        startRow: runStart + headKeep,
        endRow: runEnd - tailKeep,
        count: hiddenCount,
      });
      continue;
    }

    for (let r = runStart; r < runStart + headKeep; r++) {
      out.push({ kind: 'row', rowIdx: r, row: rows[r] });
    }
    out.push({
      kind: 'gap',
      gapId,
      startRow: runStart + headKeep,
      endRow: runEnd - tailKeep,
      count: hiddenCount,
    });
    for (let r = runEnd - tailKeep; r < runEnd; r++) {
      out.push({ kind: 'row', rowIdx: r, row: rows[r] });
    }
  }
  return out;
}

export function ConflictCompareView({
  repoPath,
  filePath,
  fileChange,
  diff,
  operation,
  loading,
  error,
  onResolve,
  onRefresh,
}: ConflictCompareViewProps) {
  const rawConflict = diff && diff.Path === filePath ? diff.Conflict ?? null : null;
  const liveChangeCode = normalizeXYCode(fileChange?.ConflictCode) || normalizeXYCode(fileChange?.Status);
  const diffConflictCode = normalizeXYCode(rawConflict?.Code);
  const diffCodeMismatch = Boolean(
    rawConflict && liveChangeCode !== '' && diffConflictCode !== '' && diffConflictCode !== liveChangeCode,
  );
  const diffStale = Boolean(loading || error || diffCodeMismatch);
  const conflict = diffStale ? null : rawConflict;
  const code = canonicalConflictCode(fileChange, conflict);
  const absence = conflictAbsenceFromCode(code, conflict);
  const isBinary = Boolean(
    fileChange?.IsBinary ||
      (!diffStale && diff?.IsBinary) ||
      conflict?.Ours?.IsBinary ||
      conflict?.Theirs?.IsBinary,
  );
  const rows = conflict?.Rows ?? [];
  const regions = conflict?.Regions ?? [];
  const canRenderTwoWay = Boolean(
    conflict &&
      !conflict.SummaryOnly &&
      !conflict.TooLarge &&
      !isBinary &&
      !(absence.oursAbsent && absence.theirsAbsent) &&
      rows.length > 0,
  );

  const [viewMode, setViewMode] = useState<'two-way' | 'summary'>(
    canRenderTwoWay ? 'two-way' : 'summary',
  );
  const [userChoseMode, setUserChoseMode] = useState(false);
  const [hoverSide, setHoverSide] = useState<'ours' | 'theirs' | null>(null);
  const [activeRegion, setActiveRegion] = useState(1);
  const [expandedGaps, setExpandedGaps] = useState<Record<string, boolean>>({});
  const [pendingConfirm, setPendingConfirm] = useState<BoundConfirm | null>(null);
  const [submitting, setSubmitting] = useState(false);

  const regionRefs = useRef<Record<number, HTMLDivElement | null>>({});

  // Reset per-file view state when selected file changes.
  useEffect(() => {
    setUserChoseMode(false);
    setViewMode(canRenderTwoWay ? 'two-way' : 'summary');
    setHoverSide(null);
    setActiveRegion(1);
    setExpandedGaps({});
    setPendingConfirm(null);
  }, [repoPath, filePath]);

  // Upgrade automatically from summary to 2-way once diff finishes loading, unless user explicitly toggled.
  useEffect(() => {
    if (!userChoseMode) {
      setViewMode(canRenderTwoWay ? 'two-way' : 'summary');
    } else if (viewMode === 'two-way' && !canRenderTwoWay) {
      setViewMode('summary');
    }
  }, [canRenderTwoWay, userChoseMode, viewMode]);

  const currentIdentity = {
    repoPath,
    filePath,
    conflictCode: code,
    oursBlobOID: conflict?.Ours?.BlobOID ?? '',
    theirsBlobOID: conflict?.Theirs?.BlobOID ?? '',
    opKind: operation?.Kind ?? '',
    currentSHA: operation?.CurrentSHA ?? '',
  };

  function identityMatches(bound: BoundConfirm): boolean {
    if (diffStale || !fileChange) {
      return false;
    }
    if (
      bound.repoPath !== currentIdentity.repoPath ||
      bound.filePath !== currentIdentity.filePath ||
      bound.conflictCode !== currentIdentity.conflictCode ||
      bound.opKind !== currentIdentity.opKind ||
      bound.currentSHA !== currentIdentity.currentSHA
    ) {
      return false;
    }
    if (
      currentIdentity.oursBlobOID !== bound.oursBlobOID ||
      currentIdentity.theirsBlobOID !== bound.theirsBlobOID
    ) {
      return false;
    }
    return true;
  }

  // Auto-close confirmation modal whenever the bound snapshot identity drifts or diff becomes stale/loading/errored.
  useEffect(() => {
    if (pendingConfirm && !identityMatches(pendingConfirm)) {
      setPendingConfirm(null);
    }
  }, [
    pendingConfirm,
    diffStale,
    fileChange,
    currentIdentity.repoPath,
    currentIdentity.filePath,
    currentIdentity.conflictCode,
    currentIdentity.oursBlobOID,
    currentIdentity.theirsBlobOID,
    currentIdentity.opKind,
    currentIdentity.currentSHA,
  ]);

  // Close confirmation on Escape.
  useEffect(() => {
    if (!pendingConfirm) return;
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === 'Escape') {
        e.preventDefault();
        setPendingConfirm(null);
      }
    };
    window.addEventListener('keydown', onKeyDown);
    return () => window.removeEventListener('keydown', onKeyDown);
  }, [pendingConfirm]);

  const segments = useMemo(
    () => buildDisplaySegments(rows, expandedGaps),
    [rows, expandedGaps],
  );

  const oursSide: ConflictSide = conflict?.Ours ?? {
    Label: operation?.OursLabel || 'Ours',
    ShortSHA: '',
    BlobOID: '',
    ByteSize: 0,
    Absent: absence.oursAbsent,
    IsBinary: isBinary,
  };
  const theirsSide: ConflictSide = conflict?.Theirs ?? {
    Label: operation?.TheirsLabel || 'Theirs',
    ShortSHA: '',
    BlobOID: '',
    ByteSize: 0,
    Absent: absence.theirsAbsent,
    IsBinary: isBinary,
  };
  const oursLabel = oursSide.Label || operation?.OursLabel || 'Ours';
  const theirsLabel = theirsSide.Label || operation?.TheirsLabel || 'Theirs';

  const oursAction = getSideActionMeta(
    'ours',
    filePath,
    oursLabel,
    absence.oursAbsent,
    absence.theirsAbsent,
    absence.known,
    regions.length,
  );
  const theirsAction = getSideActionMeta(
    'theirs',
    filePath,
    theirsLabel,
    absence.theirsAbsent,
    absence.oursAbsent,
    absence.known,
    regions.length,
  );

  // Marker Guard: only treat 0 as verified clean when diff is fresh (not loading/errored/mismatched).
  const workingMarkers = !diffStale && conflict ? (conflict.WorkingMarkers ?? -1) : -1;
  const markersClean = !diffStale && conflict !== null && workingMarkers === 0;
  const markersRemaining = workingMarkers > 0;
  const isTextBothPresent = (code === 'UU' || code === 'AA') && !isBinary;

  function openSideConfirm(side: 'ours' | 'theirs') {
    const meta = side === 'ours' ? oursAction : theirsAction;
    const sideInfo = side === 'ours' ? oursSide : theirsSide;
    setPendingConfirm({
      resolution: side,
      title: meta.confirmTitle,
      confirmVerb: meta.confirmVerb,
      consequence: meta.consequence,
      sideLabel: side === 'ours' ? oursLabel : theirsLabel,
      sideSHA: sideInfo.ShortSHA || '',
      danger: meta.danger,
      ...currentIdentity,
    });
  }

  function openStageWithMarkersConfirm() {
    const markerDetail =
      workingMarkers > 0
        ? `${workingMarkers} conflict marker ${workingMarkers === 1 ? 'block remains' : 'blocks remain'} in the working copy.`
        : 'Working copy conflict markers could not be verified clean (missing, binary, or incomplete markers).';
    setPendingConfirm({
      resolution: 'resolved',
      title: 'Stage file with conflict markers?',
      confirmVerb: 'Stage Anyway',
      consequence: `${markerDetail} Staging ${filePath} now will mark it resolved as-is.`,
      sideLabel: 'Working copy',
      sideSHA: '',
      danger: true,
      ...currentIdentity,
    });
  }

  async function confirmResolution() {
    if (!pendingConfirm || submitting) return;
    if (!identityMatches(pendingConfirm)) {
      setPendingConfirm(null);
      return;
    }
    const target = pendingConfirm;
    setSubmitting(true);
    try {
      const expected: ResolveConflictExpected = {};
      if (normalizeXYCode(target.conflictCode)) {
        expected.expectedCode = normalizeXYCode(target.conflictCode);
      }
      if (target.oursBlobOID) {
        expected.expectedOursOID = target.oursBlobOID;
      }
      if (target.theirsBlobOID) {
        expected.expectedTheirsOID = target.theirsBlobOID;
      }
      await onResolve(
        target.filePath,
        target.resolution,
        Object.keys(expected).length > 0 ? expected : undefined,
      );
      setPendingConfirm(null);
    } finally {
      setSubmitting(false);
    }
  }

  function jumpToRegion(nextIdx: number) {
    if (regions.length === 0) return;
    const clamped = ((nextIdx - 1 + regions.length) % regions.length) + 1;
    setActiveRegion(clamped);
    const el = regionRefs.current[clamped];
    if (el && typeof el.scrollIntoView === 'function') {
      el.scrollIntoView({ block: 'center', behavior: 'smooth' });
    }
  }

  const badgeText = isBinary ? 'BIN' : code || 'U';
  const effectiveMode: 'two-way' | 'summary' = canRenderTwoWay ? viewMode : 'summary';

  return (
    <div className="g-conflict-view" data-testid="conflict-compare-view">
      {/* Row 1 · 32px File Header + 2-Way | Summary Segmented Toggle (NO 3-Way!) */}
      <div className="g-subheader" style={{ background: 'var(--g-bg-panel)', gap: 8 }}>
        <span
          className="g-mono"
          style={{
            fontWeight: 700,
            color: conflictCodeTone(code, isBinary),
            flexShrink: 0,
          }}
        >
          {badgeText}
        </span>
        <span className="g-mono g-truncate" style={{ fontSize: 12, color: 'var(--g-fg-1)' }} title={filePath}>
          {filePath}
        </span>

        <div style={{ marginLeft: 'auto', display: 'flex', alignItems: 'center', gap: 6, flexShrink: 0 }}>
          <div className="g-conflict-seg" role="tablist" aria-label="Conflict view mode">
            <button
              type="button"
              role="tab"
              aria-selected={effectiveMode === 'two-way'}
              className={effectiveMode === 'two-way' ? 'is-active' : ''}
              disabled={!canRenderTwoWay}
              title={canRenderTwoWay ? '2-Way comparison (Ours vs Theirs)' : '2-Way unavailable for this conflict'}
              onClick={() => {
                setUserChoseMode(true);
                setViewMode('two-way');
              }}
            >
              2-Way
            </button>
            <button
              type="button"
              role="tab"
              aria-selected={effectiveMode === 'summary'}
              className={effectiveMode === 'summary' ? 'is-active' : ''}
              title="Structured conflict summary"
              onClick={() => {
                setUserChoseMode(true);
                setViewMode('summary');
              }}
            >
              Summary
            </button>
          </div>
        </div>
      </div>

      {/* Row 2 · 34px Neutral File Resolution Strip (ZERO red wash) */}
      <div className="g-conflict-strip" role="region" aria-label="Conflict resolution">
        <span style={{ fontSize: 11, fontWeight: 600, color: 'var(--g-fg-1)', flexShrink: 0 }}>
          {conflictHumanDescription(code, isBinary)}
        </span>

        {effectiveMode === 'two-way' && regions.length > 0 ? (
          <div className="g-toolbar-group" style={{ gap: 2 }}>
            <span className="g-mono" style={{ fontSize: 10.5, color: 'var(--g-fg-2)', padding: '0 4px' }}>
              Region {Math.min(activeRegion, regions.length)}/{regions.length}
            </span>
            <button
              type="button"
              className="g-icon-btn"
              aria-label="Previous conflict region"
              title="Previous conflict region"
              onClick={() => jumpToRegion(activeRegion - 1)}
            >
              <ArrowUpIcon size={10} />
            </button>
            <button
              type="button"
              className="g-icon-btn"
              aria-label="Next conflict region"
              title="Next conflict region"
              onClick={() => jumpToRegion(activeRegion + 1)}
            >
              <ArrowDownIcon size={10} />
            </button>
          </div>
        ) : null}

        {markersClean ? (
          <span className="g-badge g-badge--add" style={{ display: 'inline-flex', alignItems: 'center', gap: 3 }}>
            <CheckIcon size={9} />
            <span>No markers detected</span>
          </span>
        ) : markersRemaining ? (
          <span className="g-badge g-badge--mod" style={{ display: 'inline-flex', alignItems: 'center', gap: 3 }}>
            <WarnTriangleIcon size={10} />
            <span>
              {workingMarkers} {workingMarkers === 1 ? 'marker block' : 'marker blocks'}
            </span>
          </span>
        ) : conflict ? (
          <span className="g-badge g-badge--mod">Markers unverified</span>
        ) : null}

        <div style={{ marginLeft: 'auto', display: 'flex', alignItems: 'center', gap: 6, flexShrink: 0 }}>
          <button
            type="button"
            className={isTextBothPresent && !markersClean ? 'g-btn-primary' : 'g-btn-secondary'}
            onClick={() => openMergeEditor(repoPath, filePath)}
          >
            <ExternalIcon size={10} />
            <span>Open Merge Editor</span>
          </button>

          {markersClean ? (
            <button
              type="button"
              className="g-btn-primary"
              disabled={submitting || diffStale}
              onClick={() => {
                const expected: ResolveConflictExpected = { requireCleanMarkers: true };
                if (normalizeXYCode(code)) expected.expectedCode = normalizeXYCode(code);
                if (currentIdentity.oursBlobOID) expected.expectedOursOID = currentIdentity.oursBlobOID;
                if (currentIdentity.theirsBlobOID) expected.expectedTheirsOID = currentIdentity.theirsBlobOID;
                onResolve(filePath, 'resolved', expected);
              }}
            >
              <CheckIcon size={10} />
              <span>Mark Resolved</span>
            </button>
          ) : (
            <>
              <button
                type="button"
                className="g-btn-secondary"
                disabled
                title={
                  markersRemaining
                    ? 'Remove conflict markers in the working copy before marking resolved'
                    : 'Conflict markers could not be verified clean'
                }
              >
                Mark Resolved
              </button>
              <button
                type="button"
                className="g-btn-ghost-danger"
                disabled={submitting}
                onClick={openStageWithMarkersConfirm}
              >
                Stage with markers…
              </button>
            </>
          )}
        </div>
      </div>

      {/* Main Conflict Surface */}
      {loading && !conflict ? (
        <div className="g-empty">
          <span>Loading conflict comparison for {filePath}...</span>
        </div>
      ) : error && !conflict ? (
        <div className="g-empty" role="alert">
          <strong>Could not load conflict details</strong>
          <span style={{ color: 'var(--g-fg-3)' }}>{error}</span>
          <button type="button" className="g-btn-secondary" onClick={onRefresh}>
            Retry
          </button>
        </div>
      ) : effectiveMode === 'two-way' ? (
        <div style={{ flex: 1, minHeight: 0, display: 'flex', flexDirection: 'column' }}>
          {/* 57px Spatial 2-Way Column Headers */}
          <div className="g-conflict-headers">
            <div
              className={`g-conflict-col-hdr g-conflict-col-hdr--ours ${hoverSide === 'ours' ? 'is-hover-win' : ''}`}
            >
              <div className="g-conflict-col-hdr-top">
                <div style={{ display: 'flex', alignItems: 'center', gap: 5, minWidth: 0 }}>
                  <span style={{ width: 7, height: 7, borderRadius: '50%', background: 'var(--g-syn-type)', flexShrink: 0 }} />
                  <strong className="g-truncate" style={{ fontSize: 11.5 }} title={oursLabel}>
                    {oursLabel}
                  </strong>
                  {oursSide.ShortSHA ? (
                    <span className="g-mono" style={{ fontSize: 10.5, color: 'var(--g-fg-3)', flexShrink: 0 }}>
                      {oursSide.ShortSHA}
                    </span>
                  ) : null}
                </div>
                <button
                  type="button"
                  className={oursAction.danger ? 'g-btn-ghost-danger' : 'g-btn-secondary'}
                  disabled={submitting}
                  onMouseEnter={() => setHoverSide('ours')}
                  onMouseLeave={() => setHoverSide(null)}
                  onFocus={() => setHoverSide('ours')}
                  onBlur={() => setHoverSide(null)}
                  onClick={() => openSideConfirm('ours')}
                >
                  {oursAction.buttonLabel}
                </button>
              </div>
              <div className="g-conflict-col-hdr-sub">
                <span>{absence.oursAbsent ? 'Deleted on this side' : formatByteSize(oursSide.ByteSize)}</span>
                {oursSide.NoTrailingNewline ? <span className="g-mono">∅ no newline</span> : null}
              </div>
            </div>

            <div className="g-conflict-bridge-hdr" aria-hidden="true">
              #
            </div>

            <div
              className={`g-conflict-col-hdr g-conflict-col-hdr--theirs ${hoverSide === 'theirs' ? 'is-hover-win' : ''}`}
            >
              <div className="g-conflict-col-hdr-top">
                <div style={{ display: 'flex', alignItems: 'center', gap: 5, minWidth: 0 }}>
                  <span style={{ width: 7, height: 7, borderRadius: '50%', background: 'var(--g-syn-function)', flexShrink: 0 }} />
                  <strong className="g-truncate" style={{ fontSize: 11.5 }} title={theirsLabel}>
                    {theirsLabel}
                  </strong>
                  {theirsSide.ShortSHA ? (
                    <span className="g-mono" style={{ fontSize: 10.5, color: 'var(--g-fg-3)', flexShrink: 0 }}>
                      {theirsSide.ShortSHA}
                    </span>
                  ) : null}
                </div>
                <button
                  type="button"
                  className={theirsAction.danger ? 'g-btn-ghost-danger' : 'g-btn-secondary'}
                  disabled={submitting}
                  onMouseEnter={() => setHoverSide('theirs')}
                  onMouseLeave={() => setHoverSide(null)}
                  onFocus={() => setHoverSide('theirs')}
                  onBlur={() => setHoverSide(null)}
                  onClick={() => openSideConfirm('theirs')}
                >
                  {theirsAction.buttonLabel}
                </button>
              </div>
              <div className="g-conflict-col-hdr-sub">
                <span>{absence.theirsAbsent ? 'Deleted on this side' : formatByteSize(theirsSide.ByteSize)}</span>
                {theirsSide.NoTrailingNewline ? <span className="g-mono">∅ no newline</span> : null}
              </div>
            </div>
          </div>

          {/* 2-Way Aligned Rows Canvas */}
          <div className="g-conflict-body">
            {absence.oursAbsent || absence.theirsAbsent ? (
              <div className="g-conflict-row is-conflict">
                {absence.oursAbsent ? (
                  <div className={`g-conflict-tombstone ${hoverSide === 'ours' ? 'is-hover-win' : ''}`}>
                    <strong>Deleted on {oursLabel}</strong>
                    <span>Choosing {oursAction.buttonLabel} deletes {filePath} from the working tree.</span>
                  </div>
                ) : (
                  <div style={{ minWidth: 0 }}>
                    {rows.map((row, idx) => (
                      <div
                        key={`lo-${idx}`}
                        className={`g-conflict-cell is-ours-conflict ${hoverSide === 'ours' ? 'is-hover-win' : ''}`}
                      >
                        <span className="g-conflict-ln">{row.Ours?.LineNum || ''}</span>
                        <span className="g-conflict-code">
                          {row.Ours ? renderCellCode(row.Ours, 'ours') : ''}
                        </span>
                      </div>
                    ))}
                  </div>
                )}
                <div className="g-conflict-bridge is-conflict">1</div>
                {absence.theirsAbsent ? (
                  <div className={`g-conflict-tombstone ${hoverSide === 'theirs' ? 'is-hover-win' : ''}`}>
                    <strong>Deleted on {theirsLabel}</strong>
                    <span>Choosing {theirsAction.buttonLabel} deletes {filePath} from the working tree.</span>
                  </div>
                ) : (
                  <div style={{ minWidth: 0 }}>
                    {rows.map((row, idx) => (
                      <div
                        key={`rt-${idx}`}
                        className={`g-conflict-cell is-theirs-conflict ${hoverSide === 'theirs' ? 'is-hover-win' : ''}`}
                      >
                        <span className="g-conflict-ln">{row.Theirs?.LineNum || ''}</span>
                        <span className="g-conflict-code">
                          {row.Theirs ? renderCellCode(row.Theirs, 'theirs') : ''}
                        </span>
                      </div>
                    ))}
                  </div>
                )}
              </div>
            ) : (
              segments.map((seg) => {
                if (seg.kind === 'gap') {
                  const isExpanded = Boolean(expandedGaps[seg.gapId]);
                  return (
                    <button
                      key={`gap-${seg.gapId}`}
                      type="button"
                      className="g-conflict-gap-btn"
                      onClick={() =>
                        setExpandedGaps((prev) => ({ ...prev, [seg.gapId]: !prev[seg.gapId] }))
                      }
                    >
                      {isExpanded
                        ? `Collapse ${seg.count} unchanged lines`
                        : `Expand ${seg.count} unchanged lines`}
                    </button>
                  );
                }

                const { row, rowIdx } = seg;
                const isConflict = row.Kind === 'conflict';
                const regionIndex = row.RegionIndex ?? 0;
                const prevRow = rowIdx > 0 ? rows[rowIdx - 1] : null;
                const isRegionStart =
                  isConflict &&
                  regionIndex > 0 &&
                  (!prevRow || (prevRow.RegionIndex ?? 0) !== regionIndex);

                const oursCell = row.Ours;
                const theirsCell = row.Theirs;

                return (
                  <div
                    key={`row-${rowIdx}`}
                    ref={
                      isRegionStart
                        ? (el) => {
                            regionRefs.current[regionIndex] = el;
                          }
                        : undefined
                    }
                    className={`g-conflict-row ${isConflict ? 'is-conflict' : ''}`}
                  >
                    <div
                      className={[
                        'g-conflict-cell',
                        isConflict ? 'is-ours-conflict' : '',
                        oursCell?.Spacer ? 'is-spacer' : '',
                        hoverSide === 'ours' ? 'is-hover-win' : '',
                      ]
                        .filter(Boolean)
                        .join(' ')}
                    >
                      <span className="g-conflict-ln">
                        {oursCell && !oursCell.Spacer && oursCell.LineNum > 0 ? oursCell.LineNum : ''}
                      </span>
                      <span className="g-conflict-code">
                        {oursCell && !oursCell.Spacer ? renderCellCode(oursCell, 'ours') : ''}
                      </span>
                    </div>

                    <div className={`g-conflict-bridge ${isConflict ? 'is-conflict' : ''}`}>
                      {isRegionStart ? row.RegionIndex : ''}
                    </div>

                    <div
                      className={[
                        'g-conflict-cell',
                        isConflict ? 'is-theirs-conflict' : '',
                        theirsCell?.Spacer ? 'is-spacer' : '',
                        hoverSide === 'theirs' ? 'is-hover-win' : '',
                      ]
                        .filter(Boolean)
                        .join(' ')}
                    >
                      <span className="g-conflict-ln">
                        {theirsCell && !theirsCell.Spacer && theirsCell.LineNum > 0
                          ? theirsCell.LineNum
                          : ''}
                      </span>
                      <span className="g-conflict-code">
                        {theirsCell && !theirsCell.Spacer ? renderCellCode(theirsCell, 'theirs') : ''}
                      </span>
                    </div>
                  </div>
                );
              })
            )}
          </div>
        </div>
      ) : (
        /* Summary Mode (toggled or fallback for DD / Binary / TooLarge / SummaryOnly / legacy sidecar) */
        <div className="g-conflict-body">
          <div className="g-conflict-summary-grid" data-testid="conflict-summary-view">
            {/* Ours Column */}
            <div className="g-conflict-summary-col">
              <div
                className={`g-conflict-col-hdr g-conflict-col-hdr--ours ${hoverSide === 'ours' ? 'is-hover-win' : ''}`}
              >
                <div className="g-conflict-col-hdr-top">
                  <div style={{ display: 'flex', alignItems: 'center', gap: 5, minWidth: 0 }}>
                    <span style={{ width: 7, height: 7, borderRadius: '50%', background: 'var(--g-syn-type)', flexShrink: 0 }} />
                    <strong className="g-truncate" style={{ fontSize: 11.5 }} title={oursLabel}>
                      {oursLabel}
                    </strong>
                  </div>
                  <button
                    type="button"
                    className={oursAction.danger ? 'g-btn-ghost-danger' : 'g-btn-secondary'}
                    disabled={submitting}
                    onMouseEnter={() => setHoverSide('ours')}
                    onMouseLeave={() => setHoverSide(null)}
                    onClick={() => openSideConfirm('ours')}
                  >
                    {oursAction.buttonLabel}
                  </button>
                </div>
                <div className="g-conflict-col-hdr-sub">
                  <span>{absence.oursAbsent ? 'Deleted' : isBinary ? 'Binary' : 'Present'}</span>
                  {oursSide.ShortSHA ? <span className="g-mono">{oursSide.ShortSHA}</span> : null}
                </div>
              </div>
              <div className="g-conflict-summary-rows">
                <div className="g-conflict-kv">
                  <span className="g-conflict-kv-label">Source</span>
                  <span>{oursLabel}</span>
                </div>
                <div className="g-conflict-kv">
                  <span className="g-conflict-kv-label">Revision</span>
                  <span className="g-mono">{oursSide.ShortSHA || (absence.oursAbsent ? 'Absent' : '—')}</span>
                </div>
                <div className="g-conflict-kv">
                  <span className="g-conflict-kv-label">Size</span>
                  <span className="g-mono">
                    {absence.oursAbsent ? 'Deleted' : formatByteSize(oursSide.ByteSize)}
                  </span>
                </div>
                <div className="g-conflict-kv">
                  <span className="g-conflict-kv-label">Outcome</span>
                  <span>{oursAction.isDelete ? 'Deletes file & stages' : 'Keeps Ours & stages'}</span>
                </div>
              </div>
            </div>

            {/* Theirs Column */}
            <div className="g-conflict-summary-col">
              <div
                className={`g-conflict-col-hdr g-conflict-col-hdr--theirs ${hoverSide === 'theirs' ? 'is-hover-win' : ''}`}
              >
                <div className="g-conflict-col-hdr-top">
                  <div style={{ display: 'flex', alignItems: 'center', gap: 5, minWidth: 0 }}>
                    <span style={{ width: 7, height: 7, borderRadius: '50%', background: 'var(--g-syn-function)', flexShrink: 0 }} />
                    <strong className="g-truncate" style={{ fontSize: 11.5 }} title={theirsLabel}>
                      {theirsLabel}
                    </strong>
                  </div>
                  <button
                    type="button"
                    className={theirsAction.danger ? 'g-btn-ghost-danger' : 'g-btn-secondary'}
                    disabled={submitting}
                    onMouseEnter={() => setHoverSide('theirs')}
                    onMouseLeave={() => setHoverSide(null)}
                    onClick={() => openSideConfirm('theirs')}
                  >
                    {theirsAction.buttonLabel}
                  </button>
                </div>
                <div className="g-conflict-col-hdr-sub">
                  <span>{absence.theirsAbsent ? 'Deleted' : isBinary ? 'Binary' : 'Present'}</span>
                  {theirsSide.ShortSHA ? <span className="g-mono">{theirsSide.ShortSHA}</span> : null}
                </div>
              </div>
              <div className="g-conflict-summary-rows">
                <div className="g-conflict-kv">
                  <span className="g-conflict-kv-label">Source</span>
                  <span>{theirsLabel}</span>
                </div>
                <div className="g-conflict-kv">
                  <span className="g-conflict-kv-label">Revision</span>
                  <span className="g-mono">{theirsSide.ShortSHA || (absence.theirsAbsent ? 'Absent' : '—')}</span>
                </div>
                <div className="g-conflict-kv">
                  <span className="g-conflict-kv-label">Size</span>
                  <span className="g-mono">
                    {absence.theirsAbsent ? 'Deleted' : formatByteSize(theirsSide.ByteSize)}
                  </span>
                </div>
                <div className="g-conflict-kv">
                  <span className="g-conflict-kv-label">Outcome</span>
                  <span>{theirsAction.isDelete ? 'Deletes file & stages' : 'Keeps Theirs & stages'}</span>
                </div>
              </div>
            </div>
          </div>

          <div style={{ padding: '0 14px 14px', fontSize: 11, color: 'var(--g-fg-2)', display: 'flex', gap: 16, flexWrap: 'wrap' }}>
            <span>
              <strong>Conflicts:</strong> {regions.length > 0 ? `${regions.length} regions` : conflictHumanDescription(code, isBinary)}
            </span>
            <span>
              <strong>Working copy:</strong>{' '}
              {markersClean
                ? 'No conflict markers detected'
                : markersRemaining
                  ? `${workingMarkers} conflict marker ${workingMarkers === 1 ? 'block' : 'blocks'} detected`
                  : 'Markers unverified'}
            </span>
            {conflict?.TooLarge ? (
              <span style={{ color: 'var(--g-mod)' }}>
                File exceeds inline comparison size limit; summary shown.
              </span>
            ) : null}
          </div>
        </div>
      )}

      {/* Bound Confirmation Modal (Default focus on Cancel, auto-closes on snapshot drift) */}
      {pendingConfirm ? (
        <div
          className="g-conflict-modal-backdrop"
          role="dialog"
          aria-modal="true"
          aria-label={pendingConfirm.title}
        >
          <div className="g-conflict-modal">
            <h3 className="g-conflict-modal-title">{pendingConfirm.title}</h3>
            <p className="g-conflict-modal-body">{pendingConfirm.consequence}</p>
            <div className="g-conflict-modal-meta">
              <div className="g-mono">{pendingConfirm.filePath}</div>
              <div>
                Target: <strong>{pendingConfirm.sideLabel}</strong>
                {pendingConfirm.sideSHA ? (
                  <span className="g-mono" style={{ marginLeft: 6 }}>
                    ({pendingConfirm.sideSHA})
                  </span>
                ) : null}
              </div>
            </div>
            <div className="g-conflict-modal-actions">
              <button
                type="button"
                className="g-btn-secondary"
                autoFocus
                disabled={submitting}
                onClick={() => setPendingConfirm(null)}
              >
                Cancel
              </button>
              <button
                type="button"
                className={pendingConfirm.danger ? 'g-btn-danger' : 'g-btn-primary'}
                disabled={submitting}
                onClick={confirmResolution}
              >
                {submitting ? 'Applying...' : pendingConfirm.confirmVerb}
              </button>
            </div>
          </div>
        </div>
      ) : null}
    </div>
  );
}
