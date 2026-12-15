import { useEffect, useLayoutEffect, useRef, type RefObject } from 'react';

const escapeStack: Array<() => void> = [];
let escapeListenerAttached = false;

function handleGlobalEscape(e: KeyboardEvent): void {
  if (e.key !== 'Escape' || e.defaultPrevented || escapeStack.length === 0) return;
  const top = escapeStack[escapeStack.length - 1];
  e.preventDefault();
  top();
}

export function useDismiss(
  open: boolean,
  onClose: () => void,
  containerRef?: RefObject<HTMLElement | null>,
): void {
  const onCloseRef = useRef(onClose);
  onCloseRef.current = onClose;

  useEffect(() => {
    if (!open) return;
    const handler = () => onCloseRef.current();
    escapeStack.push(handler);
    if (!escapeListenerAttached) {
      window.addEventListener('keydown', handleGlobalEscape);
      escapeListenerAttached = true;
    }

    const onPointerDown = containerRef
      ? (e: PointerEvent) => {
          const el = containerRef.current;
          if (el && e.target instanceof Node && !el.contains(e.target)) {
            onCloseRef.current();
          }
        }
      : null;
    if (onPointerDown) {
      document.addEventListener('pointerdown', onPointerDown, true);
    }

    return () => {
      const idx = escapeStack.lastIndexOf(handler);
      if (idx >= 0) escapeStack.splice(idx, 1);
      if (escapeStack.length === 0 && escapeListenerAttached) {
        window.removeEventListener('keydown', handleGlobalEscape);
        escapeListenerAttached = false;
      }
      if (onPointerDown) {
        document.removeEventListener('pointerdown', onPointerDown, true);
      }
    };
  }, [open, containerRef]);
}

const FOCUSABLE_SELECTOR =
  'a[href], button:not(:disabled), input:not(:disabled):not([type="hidden"]), select:not(:disabled), textarea:not(:disabled), [tabindex]:not([tabindex="-1"])';

const focusTrapStack: HTMLElement[] = [];
let pendingReturnFocus: HTMLElement | null = null;
let pendingReturnFocusTimer: ReturnType<typeof setTimeout> | null = null;

/** Records a persistent trigger (e.g. popover toggle button) before closing a menu to open a modal. */
export function setPendingReturnFocus(el: HTMLElement | null): void {
  pendingReturnFocus = el;
  if (pendingReturnFocusTimer !== null) {
    clearTimeout(pendingReturnFocusTimer);
    pendingReturnFocusTimer = null;
  }
  if (el) {
    pendingReturnFocusTimer = setTimeout(() => {
      if (pendingReturnFocus === el) pendingReturnFocus = null;
      pendingReturnFocusTimer = null;
    }, 0);
  }
}

function consumePendingReturnFocus(): HTMLElement | null {
  const el = pendingReturnFocus;
  setPendingReturnFocus(null);
  return el;
}

function getFocusableElements(container: HTMLElement): HTMLElement[] {
  return Array.from(container.querySelectorAll<HTMLElement>(FOCUSABLE_SELECTOR)).filter(
    (el) =>
      !el.hidden &&
      !el.hasAttribute('disabled') &&
      el.getAttribute('aria-hidden') !== 'true' &&
      !el.closest('[hidden], [inert]'),
  );
}

export function useFocusTrap(
  open: boolean,
  containerRef: RefObject<HTMLElement | null>,
  returnFocusTo?: HTMLElement | null,
): void {
  const returnFocusToRef = useRef<HTMLElement | null>(returnFocusTo ?? null);
  returnFocusToRef.current = returnFocusTo ?? null;

  useLayoutEffect(() => {
    if (!open) return;
    const container = containerRef.current;
    if (!container) return;

    const pending = consumePendingReturnFocus();
    const explicit = returnFocusToRef.current;
    const active = document.activeElement instanceof HTMLElement ? document.activeElement : null;
    const previous =
      (explicit && explicit.isConnected ? explicit : null) ??
      (pending && pending.isConnected ? pending : null) ??
      (active && !container.contains(active) && active !== document.body ? active : null);
    focusTrapStack.push(container);

    if (!container.contains(document.activeElement)) {
      const focusables = getFocusableElements(container);
      if (focusables.length > 0) {
        focusables[0].focus();
      } else {
        if (!container.hasAttribute('tabindex')) container.setAttribute('tabindex', '-1');
        container.focus();
      }
    }

    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key !== 'Tab') return;
      const el = containerRef.current;
      if (!el || focusTrapStack[focusTrapStack.length - 1] !== el) return;
      const focusables = getFocusableElements(el);
      if (focusables.length === 0) {
        e.preventDefault();
        el.focus();
        return;
      }
      const first = focusables[0];
      const last = focusables[focusables.length - 1];
      const active = document.activeElement instanceof HTMLElement ? document.activeElement : null;
      if (e.shiftKey) {
        if (!active || !el.contains(active) || active === first) {
          e.preventDefault();
          last.focus();
        }
      } else if (!active || !el.contains(active) || active === last) {
        e.preventDefault();
        first.focus();
      }
    };

    document.addEventListener('keydown', onKeyDown, true);
    return () => {
      document.removeEventListener('keydown', onKeyDown, true);
      const idx = focusTrapStack.lastIndexOf(container);
      if (idx >= 0) focusTrapStack.splice(idx, 1);
      if (previous && previous.isConnected && typeof previous.focus === 'function') {
        previous.focus();
      }
    };
  }, [open, containerRef]);
}
