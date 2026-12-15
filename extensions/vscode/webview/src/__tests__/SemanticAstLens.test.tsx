import { useState } from 'react';
import { fireEvent, render, screen } from '@testing-library/react';
import { describe, expect, it, vi } from 'vitest';
import { SemanticAstLens } from '../lenses/SemanticAstLens';
import type { DiffViewOptions, FileDiff } from '../types';

const sampleDiff: FileDiff = {
  Kind: 'text',
  Path: 'src/engine.ts',
  Hunks: [
    {
      Header: '@@ -1,2 +1,2 @@',
      Scope: 'formatOnly',
      OldStart: 1,
      OldCount: 2,
      NewStart: 1,
      NewCount: 2,
      Lines: [
        { Kind: 'deletion', Text: 'const a=1;', OldLine: 1, NewLine: 0 },
        { Kind: 'addition', Text: 'const a = 1;', OldLine: 0, NewLine: 1 },
      ],
    },
    {
      Header: '@@ -10,1 +10,1 @@',
      Scope: 'commentOnly',
      OldStart: 10,
      OldCount: 1,
      NewStart: 10,
      NewCount: 1,
      Lines: [
        { Kind: 'addition', Text: '// updated comment', OldLine: 0, NewLine: 10 },
      ],
    },
    {
      Header: '@@ -20,1 +20,1 @@',
      Scope: 'logicChange',
      OldStart: 20,
      OldCount: 1,
      NewStart: 20,
      NewCount: 1,
      Lines: [
        { Kind: 'addition', Text: 'return computeScore() * 2;', OldLine: 0, NewLine: 20 },
      ],
    },
  ],
  Structure: {
    Language: 'typescript',
    FormattingHunks: [0],
    CommentHunks: [1],
    Moves: [
      {
        Kind: 'function',
        Name: 'computeScore',
        OldStart: 30,
        OldEnd: 42,
        NewStart: 80,
        NewEnd: 92,
        Modified: true,
        HunkLines: [
          { Kind: 'deletion', Text: 'return base;', OldLine: 35, NewLine: 0 },
          { Kind: 'addition', Text: 'return base + bonus;', OldLine: 0, NewLine: 85 },
        ],
      },
    ],
  },
};

function Harness({
  diff,
  initial,
  standalone,
}: {
  diff: FileDiff;
  initial?: Partial<DiffViewOptions>;
  standalone?: boolean;
}) {
  const [opts, setOpts] = useState<DiffViewOptions>({
    ignoreWhitespace: false,
    showInvisibles: false,
    wordWrap: false,
    contextLines: 3,
    fullFile: false,
    sideBySide: false,
    hideFormatting: false,
    hideComments: false,
    ...initial,
  });
  return (
    <SemanticAstLens
      repoPath="/repos/grove"
      target={{ filePath: diff.Path, staged: false }}
      diff={diff}
      standalone={standalone}
      options={opts}
      onUpdateOptions={(p) => setOpts((prev) => ({ ...prev, ...p }))}
    />
  );
}

describe('SemanticAstLens', () => {
  it('filters formatting and comment hunks via Hide Fmt / Hide Cmt and expands Moved Block cards', () => {
    render(<Harness diff={sampleDiff} />);

    // All three hunks initially visible
    expect(screen.getByText('const a = 1;')).toBeTruthy();
    expect(screen.getByText('// updated comment')).toBeTruthy();
    expect(screen.getByText('return computeScore() * 2;')).toBeTruthy();

    // Hide Fmt hides hunk 0
    fireEvent.click(screen.getByRole('button', { name: 'Hide Fmt' }));
    expect(screen.queryByText('const a = 1;')).toBeNull();
    expect(screen.getByText('// updated comment')).toBeTruthy();
    expect(screen.getByText('1 hunk(s) hidden')).toBeTruthy();

    // Hide Cmt hides hunk 1 too
    fireEvent.click(screen.getByRole('button', { name: 'Hide Cmt' }));
    expect(screen.queryByText('// updated comment')).toBeNull();
    expect(screen.getByText('2 hunk(s) hidden')).toBeTruthy();
    expect(screen.getByText('return computeScore() * 2;')).toBeTruthy();

    // Moved Block Compare with original expands inline card
    expect(screen.queryByTestId('moved-block-card-0')).toBeNull();
    fireEvent.click(screen.getByRole('button', { name: 'Compare with original' }));
    expect(screen.getByTestId('moved-block-card-0')).toBeTruthy();
    expect(screen.getByText('return base + bonus;')).toBeTruthy();
  });

  it('supports Semantic key-path delta mode for structured JSON/YAML/TOML diffs', () => {
    const jsonDiff: FileDiff = {
      Kind: 'text',
      Path: 'config.json',
      Hunks: [],
      SemanticData: {
        Format: 'json',
        Added: 0,
        Removed: 0,
        Modified: 1,
        Entries: [
          {
            Path: 'ui.font_size',
            Status: 'modified',
            OldValue: '12',
            NewValue: '15',
          },
        ],
      },
    };
    render(<Harness diff={jsonDiff} />);
    expect(screen.getByText('ui.font_size')).toBeTruthy();
    expect(screen.getByText('12')).toBeTruthy();
    expect(screen.getByText('15')).toBeTruthy();
  });

  it('renders aligned side-by-side rows with padding, mirrored context, wordWrap sizing, and find across sides', () => {
    const splitDiff: FileDiff = {
      Kind: 'text',
      Path: 'src/split.ts',
      Hunks: [
        {
          Header: '@@ -1,4 +1,3 @@',
          OldStart: 1,
          OldCount: 4,
          NewStart: 1,
          NewCount: 3,
          Lines: [
            { Kind: 'context', Text: 'const shared = 0;', OldLine: 1, NewLine: 1 },
            { Kind: 'deletion', Text: 'const oldOne = 1;', OldLine: 2, NewLine: 0 },
            { Kind: 'deletion', Text: 'const oldTwo = 2;', OldLine: 3, NewLine: 0 },
            { Kind: 'addition', Text: 'const newOne = 10;', OldLine: 0, NewLine: 2 },
          ],
        },
      ],
    };

    const { container } = render(
      <Harness diff={splitDiff} initial={{ sideBySide: true, wordWrap: true }} />,
    );

    // Embedded by default -> duplicate VS Code Native button is hidden
    expect(screen.queryByRole('button', { name: /VS Code Native/i })).toBeNull();

    const splitRows = screen.getAllByTestId('diff-split-row');
    expect(splitRows).toHaveLength(3);
    // Context mirrored on both sides
    expect(screen.getAllByText('const shared = 0;')).toHaveLength(2);
    // First deletion paired with addition; second deletion padded with empty cell
    expect(splitRows[1].textContent).toContain('const oldOne = 1;');
    expect(splitRows[1].textContent).toContain('const newOne = 10;');
    expect(splitRows[2].querySelectorAll('.g-diff-split-cell--empty')).toHaveLength(1);

    // wordWrap omits fixed height, keeps minHeight: 20px, sets data-index and is-wrap
    expect(splitRows[0].className).toContain('is-wrap');
    expect(splitRows[0].getAttribute('data-index')).toBe('1');
    expect(splitRows[0].style.height).toBe('');
    expect(splitRows[0].style.minHeight).toBe('20px');

    // Find searches both left and right sides in side-by-side mode
    fireEvent.click(screen.getByRole('button', { name: 'Find in diff' }));
    const findInput = screen.getByLabelText('Find in diff query');
    fireEvent.change(findInput, { target: { value: 'newOne' } });
    expect(screen.getByText('1/1')).toBeTruthy();
    fireEvent.change(findInput, { target: { value: 'oldTwo' } });
    expect(screen.getByText('1/1')).toBeTruthy();
    expect(container.querySelector('.g-hunk-header')?.textContent).toContain('@@ -1,4 +1,3 @@');
  });

  it('shows VS Code Native when standalone and buckets minimap marks above 500 rows', () => {
    const lines = Array.from({ length: 1200 }, (_, i) => ({
      Kind: (i % 2 === 0 ? 'addition' : 'deletion') as 'addition' | 'deletion',
      Text: `line ${i}`,
      OldLine: i % 2 === 0 ? 0 : i + 1,
      NewLine: i % 2 === 0 ? i + 1 : 0,
    }));
    const bigDiff: FileDiff = {
      Kind: 'text',
      Path: 'src/big.ts',
      Hunks: [{ Header: '@@ -1,600 +1,600 @@', OldStart: 1, OldCount: 600, NewStart: 1, NewCount: 600, Lines: lines }],
    };

    const { container } = render(<Harness diff={bigDiff} standalone />);
    expect(screen.getByRole('button', { name: /VS Code Native/i })).toBeTruthy();
    expect(container.querySelectorAll('[data-minimap-mark]').length).toBeLessThanOrEqual(500);
  });

  it('normalizes A/D/M semantic entry statuses and forwards status/oldPath from standalone native diff (F-08/F-11)', () => {
    const posted: import('../types').WebviewToHostMessage[] = [];
    window.acquireVsCodeApi = () => ({
      postMessage: (m) => posted.push(m),
      getState: () => undefined,
      setState: () => {},
    });
    const jsonDiff: FileDiff = {
      Kind: 'text',
      Path: 'new-cfg.json',
      OldPath: 'old-cfg.json',
      Status: 'R',
      Hunks: [],
      SemanticData: {
        Format: 'json',
        Added: 1,
        Removed: 1,
        Modified: 1,
        Entries: [
          { Path: 'a', Status: 'A', OldValue: '', NewValue: '1' },
          { Path: 'b', Status: 'D', OldValue: '2', NewValue: '' },
          { Path: 'c', Status: 'M', OldValue: '3', NewValue: '4' },
        ],
      },
    };
    const { container } = render(<Harness diff={jsonDiff} standalone />);
    expect(container.querySelector('.g-badge--add')?.textContent).toBe('added');
    expect(container.querySelector('.g-badge--del')?.textContent).toBe('removed');
    expect(container.querySelector('.g-badge--mod')?.textContent).toBe('modified');
    expect(screen.getByText('2').className).toContain('g-cell-old');
    expect(screen.getByText('4').className).toContain('g-cell-new');

    fireEvent.click(screen.getByRole('button', { name: /VS Code Native/i }));
    expect(posted).toContainEqual(
      expect.objectContaining({
        type: 'openNativeDiff',
        filePath: 'new-cfg.json',
        oldPath: 'old-cfg.json',
        status: 'R',
      }),
    );
  });

  it('sizes side-by-side and unified canvases from line lengths when wordWrap is OFF and resets when ON (F-09)', () => {
    const longLeft = 'L'.repeat(240);
    const longRight = 'R'.repeat(180);
    const longDiff: FileDiff = {
      Kind: 'text',
      Path: 'src/long.ts',
      Hunks: [
        {
          Header: '@@ -1,1 +1,1 @@',
          OldStart: 1,
          OldCount: 1,
          NewStart: 1,
          NewCount: 1,
          Lines: [
            { Kind: 'deletion', Text: longLeft, OldLine: 1, NewLine: 0 },
            { Kind: 'addition', Text: longRight, OldLine: 0, NewLine: 1 },
          ],
        },
      ],
    };

    const splitNoWrap = render(
      <Harness diff={longDiff} initial={{ sideBySide: true, wordWrap: false }} />,
    );
    const canvas = splitNoWrap.container.querySelector('.g-diff-canvas') as HTMLElement;
    expect(canvas.style.getPropertyValue('--g-split-left-min')).toContain('240ch');
    expect(canvas.style.getPropertyValue('--g-split-right-min')).toContain('180ch');
    expect(canvas.style.width).toContain('420ch');
    splitNoWrap.unmount();

    const splitWrap = render(
      <Harness diff={longDiff} initial={{ sideBySide: true, wordWrap: true }} />,
    );
    const wrapCanvas = splitWrap.container.querySelector('.g-diff-canvas') as HTMLElement;
    expect(wrapCanvas.style.getPropertyValue('--g-split-left-min')).toBe('');
    expect(wrapCanvas.style.width).toBe('');
    splitWrap.unmount();

    const unifiedNoWrap = render(
      <Harness diff={longDiff} initial={{ sideBySide: false, wordWrap: false }} />,
    );
    const uCanvas = unifiedNoWrap.container.querySelector('.g-diff-canvas') as HTMLElement;
    expect(uCanvas.style.width).toContain('240ch');
    const uLine = unifiedNoWrap.container.querySelector('.g-diff-line') as HTMLElement;
    expect(uLine.style.minWidth).toBe('100%');
    expect(uLine.style.width).toBe('max-content');
  });

  it('updates minimap thumb via ResizeObserver on height resize even when wordWrap is OFF (F-15)', () => {
    const OrigRO = globalThis.ResizeObserver;
    const observers: Array<{ cb: ResizeObserverCallback; targets: Element[] }> = [];
    globalThis.ResizeObserver = class {
      private record: { cb: ResizeObserverCallback; targets: Element[] };
      constructor(cb: ResizeObserverCallback) {
        this.record = { cb, targets: [] };
        observers.push(this.record);
      }
      observe(target: Element) {
        this.record.targets.push(target);
        this.record.cb(
          [{ target, contentRect: { width: 800, height: 600 } } as ResizeObserverEntry],
          this as unknown as ResizeObserver,
        );
      }
      unobserve() {}
      disconnect() {}
    } as unknown as typeof ResizeObserver;

    try {
      const { container } = render(<Harness diff={sampleDiff} initial={{ wordWrap: false }} />);
      const canvas = container.querySelector('.g-diff-canvas') as HTMLElement;
      const scroller = canvas.parentElement as HTMLElement;
      const thumb = container.querySelector('.g-minimap-thumb') as HTMLElement;

      Object.defineProperty(scroller, 'scrollHeight', { configurable: true, value: 2000 });
      let clientH = 800;
      Object.defineProperty(scroller, 'clientHeight', { configurable: true, get: () => clientH });
      scroller.scrollTop = 200;

      const lensObs = observers.find((o) => o.targets.includes(scroller) && o.targets.includes(canvas));
      expect(lensObs).toBeTruthy();

      lensObs!.cb(
        [{ target: scroller, contentRect: { width: 800, height: 800 } } as unknown as ResizeObserverEntry],
        {} as ResizeObserver,
      );
      expect(thumb.style.height).toBe('40%');

      clientH = 400;
      lensObs!.cb(
        [{ target: scroller, contentRect: { width: 800, height: 400 } } as unknown as ResizeObserverEntry],
        {} as ResizeObserver,
      );
      expect(thumb.style.height).toBe('20%');
    } finally {
      globalThis.ResizeObserver = OrigRO;
    }
  });

  it('scrolls to first match, highlights matches across unified/split/semantic modes, and does not steal scroll on unrelated renders (F-16)', () => {
    const scrollToSpy = vi.fn();
    const origScrollTo = Element.prototype.scrollTo;
    Element.prototype.scrollTo = scrollToSpy;
    try {
      const lines = Array.from({ length: 120 }, (_, i) => ({
        Kind: 'context' as const,
        Text: i === 80 ? 'needle alpha' : i === 95 ? 'needle beta' : `filler line ${i}`,
        OldLine: i + 1,
        NewLine: i + 1,
      }));
      const diff: FileDiff = {
        Kind: 'text',
        Path: 'config.json',
        Hunks: [{ Header: '@@ -1,120 +1,120 @@', OldStart: 1, OldCount: 120, NewStart: 1, NewCount: 120, Lines: lines }],
        SemanticData: {
          Format: 'json',
          Added: 0,
          Removed: 0,
          Modified: 2,
          Entries: [
            { Path: 'app.title', Status: 'modified', OldValue: 'old', NewValue: 'new' },
            { Path: 'app.needleKey', Status: 'modified', OldValue: '1', NewValue: '2' },
            { Path: 'app.other', Status: 'modified', OldValue: 'has-needle', NewValue: '3' },
          ],
        },
      };

      const { container, rerender, unmount } = render(<Harness diff={diff} />);

      // Starts in semantic mode: find searches SemanticData entries (Path/OldValue/NewValue)
      fireEvent.click(screen.getByRole('button', { name: 'Find in diff' }));
      const input = screen.getByLabelText('Find in diff query');
      scrollToSpy.mockClear();

      fireEvent.change(input, { target: { value: 'needle' } });
      expect(screen.getByText('1/2')).toBeTruthy();
      expect(container.querySelectorAll('.is-find-match')).toHaveLength(2);
      const currentSem = container.querySelector('.is-find-current');
      expect(currentSem?.textContent).toContain('app.needleKey');

      // Enter advances to 2/2 and moves .is-find-current
      fireEvent.keyDown(input, { key: 'Enter' });
      expect(screen.getByText('2/2')).toBeTruthy();
      expect(container.querySelector('.is-find-current')?.textContent).toContain('app.other');

      // Unrelated re-render does not steal scroll or reset cursor
      const callsBeforeRerender = scrollToSpy.mock.calls.length;
      rerender(<Harness diff={{ ...diff }} />);
      expect(scrollToSpy.mock.calls.length).toBe(callsBeforeRerender);
      expect(screen.getByText('2/2')).toBeTruthy();

      // Switch to Text mode while findOpen -> resets cursor to 1/2 and scrolls to first match (row 81)
      scrollToSpy.mockClear();
      fireEvent.click(screen.getByRole('button', { name: 'Text' }));
      expect(screen.getByText('1/2')).toBeTruthy();
      expect(scrollToSpy).toHaveBeenCalled();

      // Typing a fresh query scrolls to match 0; 0 matches does not call scrollTo again
      scrollToSpy.mockClear();
      fireEvent.change(input, { target: { value: 'needle beta' } });
      expect(screen.getByText('1/1')).toBeTruthy();
      expect(scrollToSpy).toHaveBeenCalledTimes(1);

      scrollToSpy.mockClear();
      fireEvent.change(input, { target: { value: 'does-not-exist' } });
      expect(screen.getByText('0 matches')).toBeTruthy();
      expect(scrollToSpy).not.toHaveBeenCalled();
      unmount();
    } finally {
      Element.prototype.scrollTo = origScrollTo;
    }

    // Also verify highlight classes in unified and side-by-side modes on visible rows
    const unified = render(<Harness diff={sampleDiff} />);
    fireEvent.click(unified.getByRole('button', { name: 'Find in diff' }));
    fireEvent.change(unified.getByLabelText('Find in diff query'), { target: { value: 'const a' } });
    expect(unified.getByText('1/2')).toBeTruthy();
    expect(unified.container.querySelectorAll('.g-diff-line.is-find-match')).toHaveLength(2);
    expect(unified.container.querySelectorAll('.g-diff-line.is-find-current')).toHaveLength(1);
    unified.unmount();

    const split = render(<Harness diff={sampleDiff} initial={{ sideBySide: true }} />);
    fireEvent.click(split.getByRole('button', { name: 'Find in diff' }));
    fireEvent.change(split.getByLabelText('Find in diff query'), { target: { value: 'const a' } });
    expect(split.getByText('1/1')).toBeTruthy();
    expect(split.container.querySelectorAll('.g-diff-split-row.is-find-match.is-find-current')).toHaveLength(1);
  });

  it('expands side-by-side split widths monotonically on cell overflow and resets on diff/option changes (R-04)', () => {
    const OrigRO = globalThis.ResizeObserver;
    const observers: Array<{ cb: ResizeObserverCallback; targets: Element[] }> = [];
    globalThis.ResizeObserver = class {
      private record: { cb: ResizeObserverCallback; targets: Element[] };
      constructor(cb: ResizeObserverCallback) {
        this.record = { cb, targets: [] };
        observers.push(this.record);
      }
      observe(target: Element) {
        this.record.targets.push(target);
      }
      unobserve() {}
      disconnect() {}
    } as unknown as typeof ResizeObserver;

    try {
      const emojiDiff: FileDiff = {
        Kind: 'text',
        Path: 'emoji.txt',
        Hunks: [
          {
            Header: '@@ -1,1 +1,1 @@',
            OldStart: 1,
            OldCount: 1,
            NewStart: 1,
            NewCount: 1,
            Lines: [
              { Kind: 'deletion', Text: '🚀'.repeat(20), OldLine: 1, NewLine: 0 },
              { Kind: 'addition', Text: '🎉'.repeat(10), OldLine: 0, NewLine: 1 },
            ],
          },
        ],
      };
      const baseOpts: DiffViewOptions = {
        ignoreWhitespace: false,
        showInvisibles: false,
        wordWrap: false,
        contextLines: 3,
        fullFile: false,
        sideBySide: true,
        hideFormatting: false,
        hideComments: false,
      };

      const { container, rerender } = render(
        <SemanticAstLens
          repoPath="/repo"
          target={{ filePath: 'emoji.txt', staged: false }}
          diff={emojiDiff}
          options={baseOpts}
          onUpdateOptions={vi.fn()}
        />,
      );
      const canvas = container.querySelector('.g-diff-canvas') as HTMLElement;
      const leftCell = container.querySelector('.g-diff-split-cell--left') as HTMLElement;
      const rightCell = container.querySelector('.g-diff-split-cell--right') as HTMLElement;
      expect(canvas.style.getPropertyValue('--g-split-left-min')).toBe('calc(40ch + 96px)');
      expect(canvas.style.getPropertyValue('--g-split-right-min')).toBe('calc(20ch + 96px)');

      // Simulate 30.2px left overflow and 11.4px right overflow; once CSS var expands, clientWidth catches up
      const parseExtra = (prop: string) => {
        const m = canvas.style.getPropertyValue(prop).match(/\+\s*(\d+)px/);
        return m ? Number(m[1]) - 96 : 0;
      };
      let leftTarget = 430.2;
      let rightTarget = 311.4;
      Object.defineProperty(leftCell, 'scrollWidth', { configurable: true, get: () => leftTarget });
      Object.defineProperty(leftCell, 'clientWidth', { configurable: true, get: () => 400 + parseExtra('--g-split-left-min') });
      Object.defineProperty(rightCell, 'scrollWidth', { configurable: true, get: () => rightTarget });
      Object.defineProperty(rightCell, 'clientWidth', { configurable: true, get: () => 300 + parseExtra('--g-split-right-min') });

      const obs = observers.find((o) => o.targets.includes(canvas))!;
      obs.cb([{ target: canvas, contentRect: { width: 800, height: 200 } } as unknown as ResizeObserverEntry], {} as ResizeObserver);
      expect(canvas.style.getPropertyValue('--g-split-left-min')).toBe('calc(40ch + 127px)');
      expect(canvas.style.getPropertyValue('--g-split-right-min')).toBe('calc(20ch + 108px)');
      expect(canvas.style.width).toContain('calc(60ch + 235px)');

      // Sub-pixel / settled callback does not keep expanding or shrink
      leftTarget = 200;
      rightTarget = 312.3; // delta 0.3 < 0.5
      obs.cb([{ target: canvas, contentRect: { width: 843, height: 200 } } as unknown as ResizeObserverEntry], {} as ResizeObserver);
      expect(canvas.style.getPropertyValue('--g-split-left-min')).toBe('calc(40ch + 127px)');
      expect(canvas.style.getPropertyValue('--g-split-right-min')).toBe('calc(20ch + 108px)');

      // Changing diff/showInvisibles resets extra slack back to 0 (96px)
      leftTarget = 0;
      rightTarget = 0;
      rerender(
        <SemanticAstLens
          repoPath="/repo"
          target={{ filePath: 'emoji.txt', staged: false }}
          diff={{ ...emojiDiff }}
          options={{ ...baseOpts, showInvisibles: true }}
          onUpdateOptions={vi.fn()}
        />,
      );
      expect(canvas.style.getPropertyValue('--g-split-left-min')).toBe('calc(40ch + 96px)');
      expect(canvas.style.getPropertyValue('--g-split-right-min')).toBe('calc(20ch + 96px)');
      expect(canvas.style.width).toContain('calc(60ch + 192px)');
    } finally {
      globalThis.ResizeObserver = OrigRO;
    }
  });
});
