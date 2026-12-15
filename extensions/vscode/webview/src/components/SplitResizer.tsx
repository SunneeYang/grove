import { useRef, type KeyboardEvent, type PointerEvent, type RefObject } from 'react';

export interface SplitResizerProps {
  /** Matches aria-orientation: 'vertical' drags horizontally, 'horizontal' drags vertically. */
  orientation: 'vertical' | 'horizontal';
  label: string;
  /** Pixels when mode='px', ratio (0..1) when mode='ratio'. */
  value: number;
  mode?: 'px' | 'ratio';
  /** Minimum primary pane size in pixels. */
  min: number;
  /** Maximum primary pane size in pixels (used when mode='px'). */
  max?: number;
  /** Minimum sibling pane size in pixels. */
  minOther?: number;
  /** Keyboard step size in pixels. */
  step?: number;
  containerRef?: RefObject<HTMLElement | null>;
  getContainer?: () => HTMLElement | null;
  className?: string;
  onPreview: (next: number) => void;
  onCommit: (next: number) => void;
}

export function ratioToPercent(ratio: number): string {
  return `${(ratio * 100).toFixed(3)}%`;
}

function getPxBounds(
  containerSize: number,
  min: number,
  max: number | undefined,
  minOther: number,
): [number, number] {
  if (containerSize <= 0) return [min, max ?? Infinity];
  // Matches CSS min(<min>px, 35%) so narrow viewports keep bounds aligned with CSS min-width.
  const effectiveMin = Math.max(0, Math.min(min, max ?? containerSize, Math.round(containerSize * 0.35)));
  const effectiveMax = Math.max(effectiveMin, Math.min(max ?? containerSize, containerSize - minOther));
  return [effectiveMin, effectiveMax];
}

function clampValue(
  raw: number,
  containerSize: number,
  mode: 'px' | 'ratio',
  min: number,
  max: number | undefined,
  minOther: number,
): number {
  if (mode === 'ratio') {
    if (containerSize <= 0) return Math.max(0.1, Math.min(0.9, raw));
    const lo = Math.min(0.5, min / containerSize);
    const hi = Math.max(lo, Math.min(1, 1 - minOther / containerSize));
    return Math.max(lo, Math.min(hi, raw));
  }
  const [lo, hi] = getPxBounds(containerSize, min, max, minOther);
  return Math.max(lo, Math.min(hi, raw));
}

function toAriaValue(value: number, mode: 'px' | 'ratio'): number {
  return Math.round(mode === 'ratio' ? value * 100 : value);
}

export function SplitResizer({
  orientation,
  label,
  value,
  mode = 'px',
  min,
  max,
  minOther = 120,
  step = 16,
  containerRef,
  getContainer,
  className,
  onPreview,
  onCommit,
}: SplitResizerProps) {
  const isVertical = orientation === 'vertical';
  const elRef = useRef<HTMLDivElement>(null);
  const dragRef = useRef<{
    pointerId: number;
    startPos: number;
    startPx: number;
    containerSize: number;
    initial: number;
    current: number;
    moved: boolean;
  } | null>(null);

  function readContainerSize(): number {
    const container =
      getContainer?.() ?? containerRef?.current ?? elRef.current?.parentElement ?? null;
    if (!container) return 0;
    const rect = container.getBoundingClientRect();
    return isVertical ? rect.width : rect.height;
  }

  function finishDrag(el: HTMLDivElement, pointerId: number, commit: boolean) {
    const drag = dragRef.current;
    if (!drag || drag.pointerId !== pointerId) return;
    dragRef.current = null;
    el.classList.remove('is-dragging');
    if (
      typeof el.releasePointerCapture === 'function' &&
      (typeof el.hasPointerCapture !== 'function' || el.hasPointerCapture(pointerId))
    ) {
      try {
        el.releasePointerCapture(pointerId);
      } catch {
        // Ignore if capture was already released.
      }
    }
    if (!drag.moved) return;
    if (commit) {
      onCommit(drag.current);
    } else {
      el.setAttribute('aria-valuenow', String(toAriaValue(drag.initial, mode)));
      onPreview(drag.initial);
    }
  }

  function syncAriaBounds(el: HTMLDivElement, containerSize: number) {
    if (mode !== 'px' || containerSize <= 0) return;
    const [lo, hi] = getPxBounds(containerSize, min, max, minOther);
    el.setAttribute('aria-valuemin', String(Math.round(lo)));
    if (Number.isFinite(hi)) {
      el.setAttribute('aria-valuemax', String(Math.round(hi)));
    }
  }

  function handlePointerDown(e: PointerEvent<HTMLDivElement>) {
    if (typeof e.button === 'number' && e.button !== 0) return;
    e.preventDefault();
    const el = e.currentTarget;
    const pointerId = e.pointerId ?? 0;
    const containerSize = readContainerSize();
    syncAriaBounds(el, containerSize);
    const initial = clampValue(value, containerSize, mode, min, max, minOther);
    const startPx = mode === 'ratio' ? initial * containerSize : initial;
    dragRef.current = {
      pointerId,
      startPos: isVertical ? e.clientX : e.clientY,
      startPx,
      containerSize,
      initial,
      current: initial,
      moved: false,
    };
    el.classList.add('is-dragging');
    if (typeof el.setPointerCapture === 'function') {
      try {
        el.setPointerCapture(pointerId);
      } catch {
        // Synthetic pointer events in tests may not have an active pointer.
      }
    }
  }

  function handlePointerMove(e: PointerEvent<HTMLDivElement>) {
    const drag = dragRef.current;
    const pointerId = e.pointerId ?? 0;
    if (!drag || drag.pointerId !== pointerId) return;
    const delta = (isVertical ? e.clientX : e.clientY) - drag.startPos;
    const next =
      mode === 'ratio'
        ? drag.containerSize > 0
          ? clampValue(
              (drag.startPx + delta) / drag.containerSize,
              drag.containerSize,
              mode,
              min,
              max,
              minOther,
            )
          : drag.initial
        : clampValue(drag.startPx + delta, drag.containerSize, mode, min, max, minOther);
    drag.current = next;
    drag.moved = true;
    e.currentTarget.setAttribute('aria-valuenow', String(toAriaValue(next, mode)));
    onPreview(next);
  }

  function handleKeyDown(e: KeyboardEvent<HTMLDivElement>) {
    let dir = 0;
    if (isVertical) {
      if (e.key === 'ArrowLeft') dir = -1;
      else if (e.key === 'ArrowRight') dir = 1;
    } else {
      if (e.key === 'ArrowUp') dir = -1;
      else if (e.key === 'ArrowDown') dir = 1;
    }
    if (dir === 0) return;
    e.preventDefault();
    const containerSize = readContainerSize();
    syncAriaBounds(e.currentTarget, containerSize);
    const cur = clampValue(value, containerSize, mode, min, max, minOther);
    const delta = dir * (e.shiftKey ? step * 3 : step);
    const next =
      mode === 'ratio'
        ? containerSize > 0
          ? clampValue(
              (cur * containerSize + delta) / containerSize,
              containerSize,
              mode,
              min,
              max,
              minOther,
            )
          : clampValue(cur + dir * 0.05, containerSize, mode, min, max, minOther)
        : clampValue(cur + delta, containerSize, mode, min, max, minOther);
    if (next !== cur) {
      e.currentTarget.setAttribute('aria-valuenow', String(toAriaValue(next, mode)));
      onPreview(next);
      onCommit(next);
    }
  }

  const classes = [
    'g-split-resizer',
    isVertical ? 'g-split-resizer--v' : 'g-split-resizer--h',
    className,
  ]
    .filter(Boolean)
    .join(' ');

  return (
    <div
      ref={elRef}
      className={classes}
      role="separator"
      tabIndex={0}
      aria-orientation={orientation}
      aria-label={label}
      aria-valuemin={mode === 'ratio' ? 0 : Math.round(min)}
      aria-valuemax={mode === 'ratio' ? 100 : max !== undefined ? Math.round(max) : undefined}
      aria-valuenow={toAriaValue(value, mode)}
      onPointerDown={handlePointerDown}
      onPointerMove={handlePointerMove}
      onPointerUp={(e) => finishDrag(e.currentTarget, e.pointerId ?? 0, true)}
      onPointerCancel={(e) => finishDrag(e.currentTarget, e.pointerId ?? 0, false)}
      onLostPointerCapture={(e) => finishDrag(e.currentTarget, e.pointerId ?? 0, true)}
      onKeyDown={handleKeyDown}
    />
  );
}
