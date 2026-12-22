import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState, type CSSProperties } from 'react';
import { useVirtualizer } from '@tanstack/react-virtual';
import {
  ArrowDownIcon,
  ArrowUpIcon,
  CloseIcon,
  ExternalIcon,
  SearchIcon,
} from '../icons/GroveIcons';
import {
  normalizeDiffStatus,
  type DiffHunk,
  type DiffLine,
  type DiffTarget,
  type DiffViewOptions,
  type FileDiff,
  type HighlightToken,
  type MovedBlock,
} from '../types';
import { confirmAction, notify, openNativeDiff, rpc } from '../vscodeApi';

export interface SemanticAstLensProps {
  repoPath: string;
  target: DiffTarget;
  diff: FileDiff;
  enhancing?: boolean;
  standalone?: boolean;
  options: DiffViewOptions;
  onUpdateOptions: (partial: Partial<DiffViewOptions>) => void;
  onRefresh?: () => void;
}

type OverviewMark = 'add' | 'del' | 'mod' | null;

const MAX_MINIMAP_BUCKETS = 500;
const SPLIT_CELL_CHROME_PX = 96; // 44px gutter + 16px sign + 16px right pad + 20px slack
const UNIFIED_LINE_CHROME_PX = 140; // 44px*2 gutters + 16px sign + 36px slack

const CSS_TAB_SIZE = 8; // Matches CSS default tab-size in tokens.css; showInvisibles replaces \t with 4 chars ('→   ').
const INVISIBLE_TAB_COLS = 4;
const EMOJI_PRESENTATION_RE = /^\p{Emoji_Presentation}/u;
const COMBINING_MARK_RE = /^\p{Mark}/u;
const graphemeSegmenter =
  typeof Intl !== 'undefined' && 'Segmenter' in Intl
    ? new Intl.Segmenter(undefined, { granularity: 'grapheme' })
    : null;

function isEastAsianWide(cp: number): boolean {
  return (
    (cp >= 0x1100 && cp <= 0x115f) ||
    cp === 0x2329 ||
    cp === 0x232a ||
    (cp >= 0x2e80 && cp <= 0x303e) ||
    (cp >= 0x3040 && cp <= 0xa4cf) ||
    (cp >= 0xac00 && cp <= 0xd7a3) ||
    (cp >= 0xf900 && cp <= 0xfaff) ||
    (cp >= 0xfe10 && cp <= 0xfe19) ||
    (cp >= 0xfe30 && cp <= 0xfe6f) ||
    (cp >= 0xff00 && cp <= 0xff60) ||
    (cp >= 0xffe0 && cp <= 0xffe6) ||
    (cp >= 0x1b000 && cp <= 0x1b0ff) ||
    (cp >= 0x1f200 && cp <= 0x1f251) ||
    (cp >= 0x20000 && cp <= 0x3fffd)
  );
}

function graphemeWidth(seg: string): number {
  if (seg.length === 1 && seg.charCodeAt(0) < 0x80) return 1;
  if (seg.includes('\u200d') || seg.includes('\ufe0f')) return 2;
  if (COMBINING_MARK_RE.test(seg)) return 0;
  const cp = seg.codePointAt(0) ?? 0;
  if ((cp >= 0x1f1e6 && cp <= 0x1f1ff) || EMOJI_PRESENTATION_RE.test(seg) || isEastAsianWide(cp)) {
    return 2;
  }
  return 1;
}

function measureDisplayCols(text: string, showInvisibles: boolean): number {
  let cols = 0;
  let asciiOnly = true;
  for (let i = 0; i < text.length; i++) {
    const code = text.charCodeAt(i);
    if (code >= 0x80) {
      asciiOnly = false;
      break;
    }
    if (code === 9) {
      cols += showInvisibles ? INVISIBLE_TAB_COLS : CSS_TAB_SIZE - (cols % CSS_TAB_SIZE);
    } else if (code !== 13) {
      cols += 1;
    }
  }
  if (asciiOnly) return cols;

  cols = 0;
  const segments = graphemeSegmenter
    ? Array.from(graphemeSegmenter.segment(text), (s) => s.segment)
    : Array.from(text);
  for (const seg of segments) {
    if (seg === '\t') {
      cols += showInvisibles ? INVISIBLE_TAB_COLS : CSS_TAB_SIZE - (cols % CSS_TAB_SIZE);
    } else if (seg === '\r' || seg === '\r\n') {
      continue;
    } else {
      cols += graphemeWidth(seg);
    }
  }
  return cols;
}

interface MeasuredTrack {
  px: number;
  maxCols: number;
}

interface MeasuredCanvas {
  left: MeasuredTrack;
  right: MeasuredTrack;
  unified: MeasuredTrack;
}

function emptyMeasuredCanvas(): MeasuredCanvas {
  return {
    left: { px: 0, maxCols: 0 },
    right: { px: 0, maxCols: 0 },
    unified: { px: 0, maxCols: 0 },
  };
}

function formatSplitTrack(cols: number, extraPx: number, m: MeasuredTrack) {
  if (cols > 0 && m.px > 0 && m.maxCols >= cols) {
    const px = m.px + SPLIT_CELL_CHROME_PX + extraPx;
    return { value: `${px}px`, ch: 0, px, isMax: false };
  }
  const px = SPLIT_CELL_CHROME_PX + extraPx;
  const calc = `calc(${cols}ch + ${px}px)`;
  if (cols > 0 && m.px > 0) {
    return { value: `max(${m.px + SPLIT_CELL_CHROME_PX}px, ${calc})`, ch: cols, px, isMax: true };
  }
  return { value: calc, ch: cols, px, isMax: false };
}

function computeSplitWidths(
  cols: { left: number; right: number },
  extra: { left: number; right: number },
  measured: MeasuredCanvas,
) {
  const left = formatSplitTrack(cols.left, extra.left, measured.left);
  const right = formatSplitTrack(cols.right, extra.right, measured.right);
  let width: string;
  if (left.isMax || right.isMax) {
    width = `max(100%, calc(${left.value} + ${right.value}))`;
  } else if (left.ch === 0 && right.ch === 0) {
    width = `max(100%, ${left.px + right.px}px)`;
  } else {
    width = `max(100%, calc(${left.ch + right.ch}ch + ${left.px + right.px}px))`;
  }
  return { leftMin: left.value, rightMin: right.value, width };
}

function computeUnifiedWidth(cols: number, m: MeasuredTrack): string {
  if (cols > 0 && m.px > 0 && m.maxCols >= cols) {
    return `max(100%, ${m.px + UNIFIED_LINE_CHROME_PX}px)`;
  }
  const calc = `calc(${cols}ch + ${UNIFIED_LINE_CHROME_PX}px)`;
  if (cols > 0 && m.px > 0) {
    return `max(100%, ${m.px + UNIFIED_LINE_CHROME_PX}px, ${calc})`;
  }
  return `max(100%, ${calc})`;
}

function measureCodeTextWidth(codeEl: HTMLElement | null, range: Range | null): number {
  if (!codeEl || !range || !codeEl.firstChild) return 0;
  range.selectNodeContents(codeEl);
  const w = range.getBoundingClientRect().width;
  return w > 0.5 ? Math.ceil(w) : 0;
}

type RenderRow =
  | { kind: 'hunk'; hunkIdx: number; hunk: DiffHunk }
  | { kind: 'line'; hunkIdx: number; lineIdx: number; line: DiffLine }
  | { kind: 'split'; hunkIdx: number; rowIdx: number; left: DiffLine | null; right: DiffLine | null }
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
  standalone = false,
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
  const contentRef = useRef<HTMLDivElement>(null);
  const minimapRef = useRef<HTMLDivElement>(null);
  const thumbRef = useRef<HTMLDivElement>(null);
  const extraSplitPxRef = useRef({ left: 0, right: 0 });
  const measuredPxRef = useRef<MeasuredCanvas>(emptyMeasuredCanvas());
  const colsRef = useRef({ left: 0, right: 0, unified: 0 });
  const rowsRef = useRef<RenderRow[]>([]);
  const sideBySideRef = useRef(options.sideBySide);
  const showInvisiblesRef = useRef(options.showInvisibles);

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
  const savedScrollLeftRef = useRef(0);
  const prevScrollModeRef = useRef({
    fileKey,
    wordWrap: options.wordWrap,
    sideBySide: options.sideBySide,
  });
  const userChoseModeRef = useRef(false);

  // Preserve scrollTop when diff upgrades Phase 1 -> Phase 2 or SWR-refreshes on the same file.
  useLayoutEffect(() => {
    const el = scrollRef.current;
    if (prevFileKeyRef.current !== fileKey) {
      prevFileKeyRef.current = fileKey;
      savedScrollTopRef.current = 0;
      savedScrollLeftRef.current = 0;
      userChoseModeRef.current = false;
      setExpandedGaps({});
      setExpandedMoves({});
      setDataMode(hasSemanticData ? 'semantic' : 'text');
      if (el) {
        el.scrollTop = 0;
        el.scrollLeft = 0;
      }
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
    const marks: OverviewMark[] = [];
    let hidden = 0;
    let skippedHidden = false;
    let prevOldEnd = 1;
    let prevNewEnd = 1;

    hunks.forEach((hunk, hunkIdx) => {
      if (options.hideFormatting && fmtHunks.has(hunkIdx)) {
        hidden++;
        skippedHidden = true;
        return;
      }
      if (options.hideComments && cmtHunks.has(hunkIdx)) {
        hidden++;
        skippedHidden = true;
        return;
      }

      const nextOld =
        hunk.OldCount === 0 && hunk.OldStart > 0 ? hunk.OldStart + 1 : Math.max(1, hunk.OldStart);
      const nextNew =
        hunk.NewCount === 0 && hunk.NewStart > 0 ? hunk.NewStart + 1 : Math.max(1, hunk.NewStart);
      const oldGap = nextOld - prevOldEnd;
      const newGap = nextNew - prevNewEnd;
      const gapCount = hunk.NewStart - prevNewEnd;
      let gapFilled = oldGap === 0 && newGap === 0;
      if (gapCount > 0 && diff.NewLines && diff.NewLines.length > 0) {
        const gapId = `gap-${hunkIdx}`;
        const expanded = expandedGaps[gapId] ?? 0;
        const expandAll =
          options.fullFile && oldGap === newGap && nextNew <= diff.NewLines.length + 1;
        const showLines = expandAll ? gapCount : Math.min(expanded, gapCount);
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
        } else if (expandAll) {
          gapFilled = true;
        }
      }

      if (skippedHidden) {
        gapFilled = false;
        skippedHidden = false;
      }

      // Omit hunk separators in Full File mode when preceding lines are continuous.
      if (!options.fullFile || !gapFilled) {
        built.push({ kind: 'hunk', hunkIdx, hunk });
        marks.push(null);
      }
      if (options.sideBySide) {
        const lines = hunk.Lines;
        let i = 0;
        let rowIdx = 0;
        while (i < lines.length) {
          const line = lines[i];
          if (line.Kind === 'deletion') {
            const dels: DiffLine[] = [];
            while (i < lines.length && lines[i].Kind === 'deletion') dels.push(lines[i++]);
            const adds: DiffLine[] = [];
            while (i < lines.length && lines[i].Kind === 'addition') adds.push(lines[i++]);
            const count = Math.max(dels.length, adds.length);
            for (let k = 0; k < count; k++) {
              const left = dels[k] ?? null;
              const right = adds[k] ?? null;
              built.push({ kind: 'split', hunkIdx, rowIdx: rowIdx++, left, right });
              marks.push(left && right ? 'mod' : right ? 'add' : 'del');
            }
            continue;
          }
          if (line.Kind === 'addition') {
            built.push({ kind: 'split', hunkIdx, rowIdx: rowIdx++, left: null, right: line });
            marks.push('add');
            i++;
            continue;
          }
          built.push({ kind: 'split', hunkIdx, rowIdx: rowIdx++, left: line, right: line });
          marks.push(null);
          i++;
        }
      } else {
        hunk.Lines.forEach((line, lineIdx) => {
          built.push({ kind: 'line', hunkIdx, lineIdx, line });
          marks.push(
            line.Kind === 'addition' ? 'add' : line.Kind === 'deletion' ? 'del' : null,
          );
        });
      }

      prevOldEnd = nextOld + Math.max(hunk.OldCount, 0);
      prevNewEnd = nextNew + Math.max(hunk.NewCount, 0);
    });

    return { rows: built, hiddenCount: hidden, overviewMarks: marks };
  }, [
    diff.Hunks,
    diff.NewLines,
    diff.NewTokens,
    options.hideFormatting,
    options.hideComments,
    options.sideBySide,
    options.fullFile,
    fmtHunks,
    cmtHunks,
    expandedGaps,
  ]);

  const minimapBars = useMemo(() => {
    const total = overviewMarks.length;
    const bars: Array<{ topPct: number; heightPct: number; kind: 'add' | 'del' | 'mod' }> = [];
    if (total === 0) return bars;
    if (total <= MAX_MINIMAP_BUCKETS) {
      const heightPct = 100 / total;
      for (let i = 0; i < total; i++) {
        const m = overviewMarks[i];
        if (m) bars.push({ topPct: (i / total) * 100, heightPct, kind: m });
      }
      return bars;
    }
    const bucketSize = total / MAX_MINIMAP_BUCKETS;
    const heightPct = 100 / MAX_MINIMAP_BUCKETS;
    for (let b = 0; b < MAX_MINIMAP_BUCKETS; b++) {
      const start = Math.floor(b * bucketSize);
      const end = Math.min(total, Math.ceil((b + 1) * bucketSize));
      let hasAdd = false;
      let hasDel = false;
      for (let i = start; i < end; i++) {
        const m = overviewMarks[i];
        if (m === 'mod') {
          hasAdd = true;
          hasDel = true;
          break;
        }
        if (m === 'add') hasAdd = true;
        else if (m === 'del') hasDel = true;
      }
      if (hasAdd && hasDel) {
        bars.push({ topPct: (b / MAX_MINIMAP_BUCKETS) * 100, heightPct, kind: 'mod' });
      } else if (hasAdd) {
        bars.push({ topPct: (b / MAX_MINIMAP_BUCKETS) * 100, heightPct, kind: 'add' });
      } else if (hasDel) {
        bars.push({ topPct: (b / MAX_MINIMAP_BUCKETS) * 100, heightPct, kind: 'del' });
      }
    }
    return bars;
  }, [overviewMarks]);

  const semanticEntries = useMemo(
    () => diff.SemanticData?.Entries ?? [],
    [diff.SemanticData?.Entries],
  );
  const isSemanticMode = dataMode === 'semantic' && hasSemanticData;
  const trimmedFindQuery = findQuery.trim();

  const matches = useMemo(() => {
    const q = trimmedFindQuery.toLowerCase();
    if (!q) return [];
    const indices: number[] = [];
    if (isSemanticMode) {
      semanticEntries.forEach((entry, idx) => {
        if (
          (entry.Path ?? '').toLowerCase().includes(q) ||
          (entry.OldValue ?? '').toLowerCase().includes(q) ||
          (entry.NewValue ?? '').toLowerCase().includes(q)
        ) {
          indices.push(idx);
        }
      });
      return indices;
    }
    rows.forEach((r, idx) => {
      if (r.kind === 'line' && r.line.Text.toLowerCase().includes(q)) indices.push(idx);
      else if (r.kind === 'expanded' && r.text.toLowerCase().includes(q)) indices.push(idx);
      else if (
        r.kind === 'split' &&
        (r.left?.Text.toLowerCase().includes(q) ||
          (r.right !== r.left && r.right?.Text.toLowerCase().includes(q)))
      ) {
        indices.push(idx);
      }
    });
    return indices;
  }, [isSemanticMode, semanticEntries, rows, trimmedFindQuery]);

  const safeMatchCursor = matches.length > 0 ? Math.min(matchCursor, matches.length - 1) : 0;
  const matchSet = useMemo(() => new Set(matches), [matches]);
  const activeMatchIndex = findOpen && matches.length > 0 ? matches[safeMatchCursor] : -1;
  const findRowClass = (idx: number) =>
    !findOpen || !matchSet.has(idx)
      ? ''
      : idx === activeMatchIndex
        ? ' is-find-match is-find-current'
        : ' is-find-match';

  const { maxLeftCols, maxRightCols, maxUnifiedCols } = useMemo(() => {
    if (options.wordWrap) return { maxLeftCols: 0, maxRightCols: 0, maxUnifiedCols: 0 };
    let left = 0;
    let right = 0;
    let unified = 0;
    for (const r of rows) {
      if (r.kind === 'split') {
        const lw = r.left ? measureDisplayCols(r.left.Text, options.showInvisibles) : 0;
        if (r.left) left = Math.max(left, lw);
        if (r.right) {
          right = Math.max(
            right,
            r.right === r.left ? lw : measureDisplayCols(r.right.Text, options.showInvisibles),
          );
        }
      } else if (r.kind === 'expanded') {
        const w = measureDisplayCols(r.text, options.showInvisibles);
        if (options.sideBySide) {
          left = Math.max(left, w);
          right = Math.max(right, w);
        } else {
          unified = Math.max(unified, w);
        }
      } else if (r.kind === 'line') {
        unified = Math.max(unified, measureDisplayCols(r.line.Text, options.showInvisibles));
      }
    }
    return { maxLeftCols: left, maxRightCols: right, maxUnifiedCols: unified };
  }, [rows, options.wordWrap, options.sideBySide, options.showInvisibles]);

  colsRef.current = { left: maxLeftCols, right: maxRightCols, unified: maxUnifiedCols };
  rowsRef.current = rows;
  sideBySideRef.current = options.sideBySide;
  showInvisiblesRef.current = options.showInvisibles;
  const isNoWrap = !options.wordWrap && !isSemanticMode;

  const applyCanvasWidths = useCallback((el: HTMLElement) => {
    if (sideBySideRef.current) {
      const split = computeSplitWidths(colsRef.current, extraSplitPxRef.current, measuredPxRef.current);
      el.style.setProperty('--g-split-left-min', split.leftMin);
      el.style.setProperty('--g-split-right-min', split.rightMin);
      el.style.width = split.width;
      return;
    }
    el.style.width = computeUnifiedWidth(colsRef.current.unified, measuredPxRef.current.unified);
  }, []);

  // Reconcile estimated ch widths against rendered inline Range bounds (expanding on overflow and shrinking on overestimate).
  const measureCanvasWidths = useCallback(() => {
    if (!isNoWrap) return;
    const el = contentRef.current;
    if (!el) return;
    const probe = document.createRange();
    const range = typeof probe.getBoundingClientRect === 'function' ? probe : null;
    const currentRows = rowsRef.current;
    const showInvisibles = showInvisiblesRef.current;
    const measured = measuredPxRef.current;
    let measuredChanged = false;
    const record = (side: keyof MeasuredCanvas, text: string | undefined, codeEl: HTMLElement | null) => {
      if (!text) return;
      const px = measureCodeTextWidth(codeEl, range);
      if (px <= 0) return;
      const cols = measureDisplayCols(text, showInvisibles);
      const cur = measured[side];
      if (px > cur.px || cols > cur.maxCols) {
        measured[side] = { px: Math.max(cur.px, px), maxCols: Math.max(cur.maxCols, cols) };
        measuredChanged = true;
        if (side !== 'unified' && px > cur.px) {
          extraSplitPxRef.current[side] = 0;
        }
      }
    };

    if (sideBySideRef.current) {
      if (range) {
        for (const rowEl of el.querySelectorAll<HTMLElement>('.g-diff-split-row[data-index]')) {
          const row = currentRows[Number(rowEl.dataset.index)];
          if (!row) continue;
          const leftText = row.kind === 'split' ? row.left?.Text : row.kind === 'expanded' ? row.text : undefined;
          const rightText = row.kind === 'split' ? row.right?.Text : row.kind === 'expanded' ? row.text : undefined;
          record('left', leftText, rowEl.querySelector<HTMLElement>('.g-diff-split-cell--left .g-diff-code'));
          record('right', rightText, rowEl.querySelector<HTMLElement>('.g-diff-split-cell--right .g-diff-code'));
        }
      }
      if (measuredChanged) {
        applyCanvasWidths(el);
        return;
      }
      let addLeft = 0;
      let addRight = 0;
      for (const cell of el.querySelectorAll<HTMLElement>('.g-diff-split-cell')) {
        const overflow = cell.scrollWidth - cell.clientWidth;
        if (overflow < 0.5) continue;
        const px = Math.ceil(overflow);
        if (cell.classList.contains('g-diff-split-cell--left')) {
          if (px > addLeft) addLeft = px;
        } else if (cell.classList.contains('g-diff-split-cell--right')) {
          if (px > addRight) addRight = px;
        }
      }
      if (addLeft >= 1 || addRight >= 1) {
        extraSplitPxRef.current = {
          left: extraSplitPxRef.current.left + addLeft,
          right: extraSplitPxRef.current.right + addRight,
        };
        applyCanvasWidths(el);
      }
      return;
    }

    if (range) {
      for (const rowEl of el.querySelectorAll<HTMLElement>('.g-diff-line[data-index]')) {
        const row = currentRows[Number(rowEl.dataset.index)];
        if (!row) continue;
        const text = row.kind === 'line' ? row.line.Text : row.kind === 'expanded' ? row.text : undefined;
        record('unified', text, rowEl.querySelector<HTMLElement>('.g-diff-code'));
      }
    }
    if (measuredChanged) {
      applyCanvasWidths(el);
    }
  }, [isNoWrap, applyCanvasWidths]);

  const moves: MovedBlock[] = diff.Structure?.Moves ?? [];

  const virtualizer = useVirtualizer({
    count: isSemanticMode ? semanticEntries.length : rows.length,
    getScrollElement: () => scrollRef.current,
    estimateSize: (i) => {
      if (isSemanticMode) return 28;
      const r = rows[i];
      if (r?.kind === 'hunk') return 26;
      if (r?.kind === 'gap') return 24;
      return 20;
    },
    overscan: 20,
  });

  const virtualItems = virtualizer.getVirtualItems();
  const visibleRangeKey =
    virtualItems.length > 0
      ? `${virtualItems[0].index}:${virtualItems[virtualItems.length - 1].index}`
      : '';

  const findMatchesRef = useRef(matches);
  findMatchesRef.current = matches;
  const virtualizerRef = useRef(virtualizer);
  virtualizerRef.current = virtualizer;

  useEffect(() => {
    if (!findOpen || !trimmedFindQuery) return;
    setMatchCursor(0);
    const first = findMatchesRef.current[0];
    if (first !== undefined) {
      virtualizerRef.current.scrollToIndex(first, { align: 'center' });
    }
  }, [findOpen, trimmedFindQuery, isSemanticMode, options.sideBySide]);

  const syncMinimapThumb = useCallback(() => {
    const scroller = scrollRef.current;
    const thumb = thumbRef.current;
    if (!scroller || !thumb) return;
    const { scrollHeight, clientHeight, scrollTop } = scroller;
    if (scrollHeight <= 0 || clientHeight <= 0) {
      thumb.style.top = '0%';
      thumb.style.height = '100%';
      minimapRef.current?.setAttribute('aria-valuenow', '0');
      return;
    }
    const heightPct = Math.max(4, Math.min(100, (clientHeight / scrollHeight) * 100));
    const maxScroll = Math.max(0, scrollHeight - clientHeight);
    const scrollRatio = maxScroll > 0 ? Math.max(0, Math.min(1, scrollTop / maxScroll)) : 0;
    thumb.style.height = `${heightPct}%`;
    thumb.style.top = `${scrollRatio * (100 - heightPct)}%`;
    minimapRef.current?.setAttribute('aria-valuenow', String(Math.round(scrollRatio * 100)));
  }, []);

  useLayoutEffect(() => {
    extraSplitPxRef.current = { left: 0, right: 0 };
    measuredPxRef.current = emptyMeasuredCanvas();
    if (isNoWrap && contentRef.current) {
      applyCanvasWidths(contentRef.current);
    }
  }, [
    fileKey,
    diff,
    rows,
    options.sideBySide,
    options.wordWrap,
    options.showInvisibles,
    maxLeftCols,
    maxRightCols,
    maxUnifiedCols,
    dataMode,
    isNoWrap,
    applyCanvasWidths,
  ]);

  useLayoutEffect(() => {
    measureCanvasWidths();
  }, [
    measureCanvasWidths,
    visibleRangeKey,
    rows,
    maxLeftCols,
    maxRightCols,
    maxUnifiedCols,
    fileKey,
    diff,
    options.showInvisibles,
    options.sideBySide,
    dataMode,
  ]);

  // Preserve scrollLeft on same-file refreshes after split overflow sizing; reset on file/wrap/split change.
  useLayoutEffect(() => {
    const el = scrollRef.current;
    const prev = prevScrollModeRef.current;
    const modeChanged =
      prev.fileKey !== fileKey ||
      prev.wordWrap !== options.wordWrap ||
      prev.sideBySide !== options.sideBySide;
    prevScrollModeRef.current = {
      fileKey,
      wordWrap: options.wordWrap,
      sideBySide: options.sideBySide,
    };
    if (modeChanged) {
      savedScrollLeftRef.current = 0;
      if (el && el.scrollLeft !== 0) el.scrollLeft = 0;
      return;
    }
    if (el && savedScrollLeftRef.current > 0) {
      const maxLeft = Math.max(0, el.scrollWidth - el.clientWidth);
      const nextLeft = Math.min(savedScrollLeftRef.current, maxLeft);
      if (el.scrollLeft !== nextLeft) el.scrollLeft = nextLeft;
    }
  }, [diff, fileKey, rows, options.wordWrap, options.sideBySide, maxLeftCols, maxRightCols, maxUnifiedCols]);

  useLayoutEffect(() => {
    virtualizer.measure();
    syncMinimapThumb();
  }, [options.wordWrap, options.sideBySide, options.fullFile, dataMode, virtualizer, syncMinimapThumb]);

  useLayoutEffect(() => {
    syncMinimapThumb();
  }, [rows.length, diff, syncMinimapThumb]);

  const hasVirtualContent = dataMode === 'semantic' ? hasSemanticData : rows.length > 0;

  useEffect(() => {
    const el = scrollRef.current;
    if (!el || typeof ResizeObserver === 'undefined') return;
    const contentEl = contentRef.current;
    let lastWidth = el.clientWidth;
    let rafId = 0;
    const scheduleSync = () => {
      syncMinimapThumb();
      if (typeof requestAnimationFrame === 'function') {
        if (rafId && typeof cancelAnimationFrame === 'function') cancelAnimationFrame(rafId);
        rafId = requestAnimationFrame(() => {
          rafId = 0;
          syncMinimapThumb();
        });
      }
    };
    const ro = new ResizeObserver((entries) => {
      if (options.wordWrap) {
        const scrollerEntry = entries.find((entry) => entry.target === el);
        const nextWidth = scrollerEntry?.contentRect.width ?? el.clientWidth;
        if (Math.abs(nextWidth - lastWidth) > 0.5) {
          lastWidth = nextWidth;
          virtualizer.measure();
        }
      }
      measureCanvasWidths();
      scheduleSync();
    });
    ro.observe(el);
    if (contentEl) ro.observe(contentEl);
    return () => {
      if (rafId && typeof cancelAnimationFrame === 'function') cancelAnimationFrame(rafId);
      ro.disconnect();
    };
  }, [options.wordWrap, dataMode, hasVirtualContent, virtualizer, syncMinimapThumb, measureCanvasWidths]);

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
    syncMinimapThumb();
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
          {standalone ? (
            <button
              type="button"
              className="g-toolbar-btn"
              onClick={() =>
                openNativeDiff({
                  repoPath,
                  filePath: target.filePath,
                  status: diff.Status,
                  oldPath: diff.OldPath,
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
          ) : null}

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
              if (e.key === 'Enter') jumpToMatch(e.shiftKey ? safeMatchCursor - 1 : safeMatchCursor + 1);
              if (e.key === 'Escape') setFindOpen(false);
            }}
          />
          <span className="g-nums" style={{ fontSize: 11, color: 'var(--g-fg-2)' }}>
            {matches.length > 0 ? `${safeMatchCursor + 1}/${matches.length}` : '0 matches'}
          </span>
          <button
            type="button"
            className="g-icon-btn"
            aria-label="Previous match"
            disabled={matches.length === 0}
            onClick={() => jumpToMatch(safeMatchCursor - 1)}
          >
            <ArrowUpIcon size={10} />
          </button>
          <button
            type="button"
            className="g-icon-btn"
            aria-label="Next match"
            disabled={matches.length === 0}
            onClick={() => jumpToMatch(safeMatchCursor + 1)}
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
            savedScrollLeftRef.current = e.currentTarget.scrollLeft;
            syncMinimapThumb();
          }}
        >
          {dataMode === 'semantic' && hasSemanticData ? (
            <div ref={contentRef} style={{ height: virtualizer.getTotalSize(), position: 'relative' }}>
              {virtualItems.map((item) => {
                const entry = semanticEntries[item.index];
                const status = normalizeDiffStatus(entry.Status);
                const badgeClass =
                  status === 'added'
                    ? 'g-badge--add'
                    : status === 'removed'
                      ? 'g-badge--del'
                      : 'g-badge--mod';
                return (
                  <div
                    key={`${entry.Path}-${item.index}`}
                    data-index={item.index}
                    className={findRowClass(item.index).trim() || undefined}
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
                    <span className={`g-badge ${badgeClass}`} style={{ flexShrink: 0 }}>
                      {status}
                    </span>
                    <span
                      className="g-mono g-truncate"
                      style={{ fontWeight: 600, flexShrink: 0, maxWidth: '45%' }}
                      title={entry.Path}
                    >
                      {entry.Path}
                    </span>
                    <span
                      className="g-mono"
                      style={{
                        color: 'var(--g-fg-2)',
                        flex: 1,
                        minWidth: 0,
                        overflowX: 'auto',
                        whiteSpace: 'pre',
                        scrollbarWidth: 'thin',
                      }}
                    >
                      {status === 'modified' ? (
                        <>
                          <span className="g-cell-old">{entry.OldValue}</span>
                          <span className="g-cell-new">{entry.NewValue}</span>
                        </>
                      ) : status === 'removed' ? (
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
            <div
              ref={contentRef}
              className="g-diff-canvas"
              style={
                (options.wordWrap
                  ? { height: virtualizer.getTotalSize(), position: 'relative' }
                  : options.sideBySide
                    ? (() => {
                        const split = computeSplitWidths(
                          colsRef.current,
                          extraSplitPxRef.current,
                          measuredPxRef.current,
                        );
                        return {
                          height: virtualizer.getTotalSize(),
                          position: 'relative',
                          minWidth: '100%',
                          width: split.width,
                          '--g-split-left-min': split.leftMin,
                          '--g-split-right-min': split.rightMin,
                        };
                      })()
                    : {
                        height: virtualizer.getTotalSize(),
                        position: 'relative',
                        minWidth: '100%',
                        width: computeUnifiedWidth(maxUnifiedCols, measuredPxRef.current.unified),
                      }) as CSSProperties
              }
            >
              {virtualItems.map((item) => {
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

                const measureRef = options.wordWrap ? virtualizer.measureElement : undefined;
                const rowSizeStyle = options.wordWrap ? { minHeight: 20 } : { height: item.size };

                if (row.kind === 'expanded') {
                  if (options.sideBySide) {
                    const content = renderTokens(
                      row.text,
                      row.tokens,
                      'context',
                      options.showInvisibles,
                    );
                    return (
                      <div
                        key={`exp-${row.newLine}`}
                        ref={measureRef}
                        data-index={item.index}
                        data-testid="diff-split-row"
                        className={`g-diff-split-row ${options.wordWrap ? 'is-wrap' : ''}${findRowClass(item.index)}`}
                        style={{
                          position: 'absolute',
                          top: 0,
                          left: 0,
                          width: '100%',
                          ...rowSizeStyle,
                          transform: `translateY(${item.start}px)`,
                        }}
                      >
                        <div className="g-diff-split-cell g-diff-split-cell--left">
                          <span className="g-diff-gutter">{row.oldLine}</span>
                          <span className="g-diff-sign"> </span>
                          <span className="g-diff-code">{content}</span>
                        </div>
                        <div className="g-diff-split-cell g-diff-split-cell--right">
                          <span className="g-diff-gutter">{row.newLine}</span>
                          <span className="g-diff-sign"> </span>
                          <span className="g-diff-code">{content}</span>
                        </div>
                      </div>
                    );
                  }
                  return (
                    <div
                      key={`exp-${row.newLine}`}
                      ref={measureRef}
                      data-index={item.index}
                      className={`g-diff-line ${options.wordWrap ? 'is-wrap' : ''}${findRowClass(item.index)}`}
                      style={{
                        position: 'absolute',
                        top: 0,
                        left: 0,
                        minWidth: '100%',
                        width: options.wordWrap ? '100%' : 'max-content',
                        ...rowSizeStyle,
                        transform: `translateY(${item.start}px)`,
                      }}
                    >
                      <span className="g-diff-gutter">{row.oldLine}</span>
                      <span className="g-diff-gutter">{row.newLine}</span>
                      <span className="g-diff-sign"> </span>
                      <span className="g-diff-code">
                        {renderTokens(row.text, row.tokens, 'context', options.showInvisibles)}
                      </span>
                    </div>
                  );
                }

                if (row.kind === 'split') {
                  const renderCell = (line: DiffLine | null, side: 'left' | 'right') => {
                    if (!line) {
                      return (
                        <div
                          className={`g-diff-split-cell g-diff-split-cell--${side} g-diff-split-cell--empty`}
                          aria-hidden="true"
                        >
                          <span className="g-diff-gutter" />
                          <span className="g-diff-sign" />
                          <span className="g-diff-code" />
                        </div>
                      );
                    }
                    const isAdd = line.Kind === 'addition';
                    const isDel = line.Kind === 'deletion';
                    const lineNo = side === 'left' ? line.OldLine : line.NewLine;
                    return (
                      <div
                        className={`g-diff-split-cell g-diff-split-cell--${side} ${
                          isAdd ? 'g-diff-line--add' : isDel ? 'g-diff-line--del' : ''
                        }`}
                      >
                        <span className="g-diff-gutter">{lineNo > 0 ? lineNo : ''}</span>
                        <span
                          className="g-diff-sign"
                          style={{
                            color: isAdd ? 'var(--g-add)' : isDel ? 'var(--g-del)' : 'var(--g-fg-4)',
                          }}
                        >
                          {isAdd ? '+' : isDel ? '-' : ' '}
                        </span>
                        <span className="g-diff-code">
                          {renderTokens(line.Text, line.Tokens, line.Kind, options.showInvisibles)}
                        </span>
                      </div>
                    );
                  };
                  return (
                    <div
                      key={`s-${row.hunkIdx}-${row.rowIdx}`}
                      ref={measureRef}
                      data-index={item.index}
                      data-testid="diff-split-row"
                      className={`g-diff-split-row ${options.wordWrap ? 'is-wrap' : ''}${findRowClass(item.index)}`}
                      style={{
                        position: 'absolute',
                        top: 0,
                        left: 0,
                        width: '100%',
                        ...rowSizeStyle,
                        transform: `translateY(${item.start}px)`,
                      }}
                    >
                      {renderCell(row.left, 'left')}
                      {renderCell(row.right, 'right')}
                    </div>
                  );
                }

                const { line } = row;
                const isAdd = line.Kind === 'addition';
                const isDel = line.Kind === 'deletion';
                return (
                  <div
                    key={`l-${row.hunkIdx}-${row.lineIdx}`}
                    ref={measureRef}
                    data-index={item.index}
                    className={`g-diff-line ${isAdd ? 'g-diff-line--add' : isDel ? 'g-diff-line--del' : ''} ${options.wordWrap ? 'is-wrap' : ''}${findRowClass(item.index)}`}
                    style={{
                      position: 'absolute',
                      top: 0,
                      left: 0,
                      minWidth: '100%',
                      width: options.wordWrap ? '100%' : 'max-content',
                      ...rowSizeStyle,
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
                    <span className="g-diff-code">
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
            aria-valuemin={0}
            aria-valuemax={100}
            aria-valuenow={0}
            onPointerDown={handleMinimapPointerDown}
            onPointerMove={handleMinimapPointerMove}
          >
            {minimapBars.map((bar, idx) => (
              <div
                key={idx}
                data-minimap-mark={bar.kind}
                style={{
                  position: 'absolute',
                  left: 1,
                  right: 1,
                  top: `${bar.topPct}%`,
                  height: `${Math.max(0.5, bar.heightPct)}%`,
                  minHeight: 2,
                  background:
                    bar.kind === 'add'
                      ? 'var(--g-add)'
                      : bar.kind === 'del'
                        ? 'var(--g-del)'
                        : 'var(--g-mod)',
                  opacity: 0.7,
                }}
              />
            ))}
            <div ref={thumbRef} className="g-minimap-thumb" style={{ top: '0%', height: '100%' }} />
          </div>
        ) : null}
      </div>
    </div>
  );
}
