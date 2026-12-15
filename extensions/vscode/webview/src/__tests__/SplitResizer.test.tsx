import { fireEvent, render, screen } from '@testing-library/react';
import { describe, expect, it, vi } from 'vitest';
import { SplitResizer } from '../components/SplitResizer';

function dispatchPointer(
  el: Element,
  type: string,
  init: { pointerId?: number; button?: number; clientX?: number; clientY?: number },
) {
  const ev = new MouseEvent(type, {
    bubbles: true,
    cancelable: true,
    button: init.button ?? 0,
    clientX: init.clientX ?? 0,
    clientY: init.clientY ?? 0,
  });
  Object.defineProperty(ev, 'pointerId', { value: init.pointerId ?? 1 });
  fireEvent(el, ev);
}

function makeContainer(width: number, height: number): HTMLDivElement {
  const el = document.createElement('div');
  el.getBoundingClientRect = () =>
    ({
      width,
      height,
      top: 0,
      left: 0,
      right: width,
      bottom: height,
      x: 0,
      y: 0,
      toJSON: () => ({}),
    }) as DOMRect;
  return el;
}

describe('SplitResizer', () => {
  it('captures pointer, previews without committing until pointerup, and clamps to bounds', () => {
    const container = makeContainer(600, 400);
    const onPreview = vi.fn();
    const onCommit = vi.fn();
    const capture = vi.fn();
    const release = vi.fn();

    render(
      <SplitResizer
        orientation="vertical"
        label="Resize sidebar"
        value={240}
        min={180}
        max={480}
        minOther={200}
        containerRef={{ current: container }}
        onPreview={onPreview}
        onCommit={onCommit}
      />,
    );

    const sep = screen.getByRole('separator', { name: 'Resize sidebar' });
    sep.setPointerCapture = capture;
    sep.releasePointerCapture = release;
    sep.hasPointerCapture = () => true;

    dispatchPointer(sep, 'pointerdown', { pointerId: 1, button: 0, clientX: 240 });
    expect(capture).toHaveBeenCalledWith(1);
    expect(sep.className).toContain('is-dragging');

    // Drag past container - minOther (600 - 200 = 400) -> clamped to 400
    dispatchPointer(sep, 'pointermove', { pointerId: 1, clientX: 550 });
    expect(onPreview).toHaveBeenLastCalledWith(400);
    expect(onCommit).not.toHaveBeenCalled();

    // Drag to 300 and release
    dispatchPointer(sep, 'pointermove', { pointerId: 1, clientX: 300 });
    dispatchPointer(sep, 'pointerup', { pointerId: 1, clientX: 300 });
    expect(sep.className).not.toContain('is-dragging');
    expect(release).toHaveBeenCalledWith(1);
    expect(onCommit).toHaveBeenCalledTimes(1);
    expect(onCommit).toHaveBeenCalledWith(300);

    // Drag and lose pointer capture -> cleans up and commits once
    dispatchPointer(sep, 'pointerdown', { pointerId: 3, button: 0, clientX: 240 });
    dispatchPointer(sep, 'pointermove', { pointerId: 3, clientX: 260 });
    dispatchPointer(sep, 'lostpointercapture', { pointerId: 3 });
    expect(sep.className).not.toContain('is-dragging');
    expect(onCommit).toHaveBeenCalledTimes(2);
    expect(onCommit).toHaveBeenLastCalledWith(260);
  });

  it('reverts on pointercancel without committing and supports keyboard navigation', () => {
    const container = makeContainer(500, 400);
    const onPreview = vi.fn();
    const onCommit = vi.fn();

    render(
      <SplitResizer
        orientation="horizontal"
        mode="ratio"
        label="Resize vertical split"
        value={0.5}
        min={100}
        minOther={100}
        step={20}
        containerRef={{ current: container }}
        onPreview={onPreview}
        onCommit={onCommit}
      />,
    );

    const sep = screen.getByRole('separator', { name: 'Resize vertical split' });
    expect(sep.getAttribute('aria-orientation')).toBe('horizontal');

    dispatchPointer(sep, 'pointerdown', { pointerId: 2, button: 0, clientY: 200 });
    dispatchPointer(sep, 'pointermove', { pointerId: 2, clientY: 280 });
    dispatchPointer(sep, 'pointercancel', { pointerId: 2 });
    expect(sep.className).not.toContain('is-dragging');
    expect(onCommit).not.toHaveBeenCalled();
    expect(onPreview).toHaveBeenLastCalledWith(0.5);

    // ArrowDown moves by 20px / 400px = +0.05 -> 0.55
    fireEvent.keyDown(sep, { key: 'ArrowDown' });
    expect(onCommit).toHaveBeenLastCalledWith(0.55);

    // ArrowUp moves by -20px / 400px = -0.05 from value prop 0.5 -> 0.45
    fireEvent.keyDown(sep, { key: 'ArrowUp' });
    expect(onCommit).toHaveBeenLastCalledWith(0.45);
  });

  it('relaxes effectiveMin dynamically on narrow containers so keyboard resizing stays active (F-13)', () => {
    const container = makeContainer(326, 400);
    const onPreview = vi.fn();
    const onCommit = vi.fn();

    render(
      <SplitResizer
        orientation="vertical"
        label="Resize files pane"
        value={248}
        min={160}
        max={520}
        minOther={160}
        step={16}
        containerRef={{ current: container }}
        onPreview={onPreview}
        onCommit={onCommit}
      />,
    );

    const sep = screen.getByRole('separator', { name: 'Resize files pane' });
    // effectiveMax = 326 - 160 = 166, effectiveMin = min(160, 166, round(326 * 0.35)=114) = 114
    fireEvent.keyDown(sep, { key: 'ArrowLeft' });
    expect(onCommit).toHaveBeenLastCalledWith(150);
    expect(sep.getAttribute('aria-valuemin')).toBe('114');
    expect(sep.getAttribute('aria-valuemax')).toBe('166');
    expect(sep.getAttribute('aria-valuenow')).toBe('150');
  });

  it('keeps inner files pane resizable at 320px and aligns narrow container bounds with CSS min-width (R-05)', () => {
    const stage320 = makeContainer(320, 400);
    const onCommit = vi.fn();
    const { rerender } = render(
      <SplitResizer
        orientation="vertical"
        label="Resize files pane"
        value={140}
        min={160}
        max={520}
        minOther={160}
        step={16}
        containerRef={{ current: stage320 }}
        onPreview={vi.fn()}
        onCommit={onCommit}
      />,
    );
    const sep = screen.getByRole('separator', { name: 'Resize files pane' });
    fireEvent.keyDown(sep, { key: 'ArrowRight' });
    expect(sep.getAttribute('aria-valuemin')).toBe('112');
    expect(sep.getAttribute('aria-valuemax')).toBe('160');
    expect(onCommit).toHaveBeenLastCalledWith(156);

    // Even when containerSize <= minOther, bounds never collapse to 0..0 or invert min > max
    const narrow160 = makeContainer(160, 400);
    rerender(
      <SplitResizer
        orientation="vertical"
        label="Resize files pane"
        value={140}
        min={160}
        max={520}
        minOther={160}
        step={16}
        containerRef={{ current: narrow160 }}
        onPreview={vi.fn()}
        onCommit={onCommit}
      />,
    );
    fireEvent.keyDown(sep, { key: 'ArrowLeft' });
    expect(sep.getAttribute('aria-valuemin')).toBe('56');
    expect(sep.getAttribute('aria-valuemax')).toBe('56');
  });
});
