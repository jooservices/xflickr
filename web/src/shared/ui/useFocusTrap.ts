import { useEffect, useLayoutEffect, useRef } from 'react';
import type { RefObject } from 'react';

/** Focusable controls of a modal, including select. */
export const FOCUSABLE_SELECTOR =
  'a[href], button:not([disabled]), input:not([disabled]), select:not([disabled]), [tabindex]:not([tabindex="-1"])';

const MODAL_SELECTOR =
  '[role="dialog"][aria-modal="true"], [role="alertdialog"][aria-modal="true"]';

export type FocusTrapOptions = {
  /** Called on Escape. */
  onClose: () => void;
  /** The trap runs only while active (default true). */
  active?: boolean;
  /** Places focus on open. Default: the first focusable control, else the container. */
  focusFirst?: () => void;
  /** Selector of the controls Tab cycles through. Default: FOCUSABLE_SELECTOR. */
  selector?: string;
  /** Wrap Tab and Shift+Tab inside the container (default true). */
  trapTab?: boolean;
  /**
   * Keep focus inside the container even when it starts outside it, and park
   * it on the container when nothing inside is focusable.
   */
  containFocus?: boolean;
  /** Ignore every key while focus is inside another aria-modal dialog. */
  ignoreOtherModals?: boolean;
  /** Pass preventScroll to the focus calls that wrap Tab and restore focus. */
  preventScroll?: boolean;
  /** Also call preventDefault on Escape. */
  preventEscapeDefault?: boolean;
  /** Restore focus on the next animation frame instead of synchronously. */
  restoreOnFrame?: boolean;
  /** The control that opened the container. Default: the focused element at open. */
  getOpener?: () => HTMLElement | null | undefined;
  /** Receives focus on close when the opener is no longer in the document. */
  fallbackFocus?: () => HTMLElement | null;
  /** Receives every other key, after the modal guard. */
  onKeyDown?: (event: KeyboardEvent) => void;
};

function focusElement(element: HTMLElement, preventScroll: boolean | undefined): void {
  element.focus(preventScroll === true ? { preventScroll: true } : undefined);
}

function inOtherModal(container: HTMLElement | null): boolean {
  const active = document.activeElement;
  if (!(active instanceof HTMLElement)) return false;
  const modal = active.closest<HTMLElement>(MODAL_SELECTOR);
  return modal !== null && modal !== container;
}

function wrapTab(event: KeyboardEvent, container: HTMLElement, options: FocusTrapOptions): void {
  const items = Array.from(
    container.querySelectorAll<HTMLElement>(options.selector ?? FOCUSABLE_SELECTOR),
  );
  const head = items[0];
  const tail = items.at(-1);
  if (head === undefined || tail === undefined) {
    if (options.containFocus === true) {
      event.preventDefault();
      focusElement(container, options.preventScroll);
    }
    return;
  }
  const active = document.activeElement;
  const atEdge = active === (event.shiftKey ? head : tail);
  const outside = options.containFocus === true && !container.contains(active);
  if (atEdge || outside) {
    event.preventDefault();
    focusElement(event.shiftKey ? tail : head, options.preventScroll);
  }
}

function focusOnOpen(container: HTMLElement | null, options: FocusTrapOptions): void {
  if (options.focusFirst) {
    options.focusFirst();
    return;
  }
  const first = container?.querySelector<HTMLElement>(options.selector ?? FOCUSABLE_SELECTOR);
  const target = first ?? container;
  if (target) focusElement(target, options.preventScroll);
}

function restoreFocus(opener: HTMLElement | null, options: FocusTrapOptions): void {
  const target = opener?.isConnected === true ? opener : (options.fallbackFocus?.() ?? null);
  if (target?.isConnected === true) focusElement(target, options.preventScroll);
}

/**
 * Modal and overlay keyboard behaviour in one place: focus moves in on open,
 * Tab and Shift+Tab wrap inside `container`, Escape calls `onClose` and stops
 * propagating, and focus returns to the opener when it is still in the document.
 * The differences between callers are options; see FocusTrapOptions.
 */
export function useFocusTrap(
  container: RefObject<HTMLElement | null>,
  options: FocusTrapOptions,
): void {
  const latest = useRef(options);
  const frame = useRef<number | null>(null);
  const active = options.active ?? true;

  useLayoutEffect(() => {
    latest.current = options;
  });

  useLayoutEffect(() => {
    if (!active) return undefined;
    const given = latest.current.getOpener?.();
    const opener =
      given === undefined
        ? document.activeElement instanceof HTMLElement
          ? document.activeElement
          : null
        : given;
    focusOnOpen(container.current, latest.current);

    const onKeyDown = (event: KeyboardEvent) => {
      const current = latest.current;
      const root = container.current;
      if (current.ignoreOtherModals === true && inOtherModal(root)) return;
      if (event.key === 'Escape') {
        if (current.preventEscapeDefault === true) event.preventDefault();
        event.stopPropagation();
        current.onClose();
      } else if (event.key === 'Tab') {
        if (current.trapTab !== false && root !== null) wrapTab(event, root, current);
      } else {
        current.onKeyDown?.(event);
      }
    };
    document.addEventListener('keydown', onKeyDown);
    return () => {
      document.removeEventListener('keydown', onKeyDown);
      const current = latest.current;
      if (current.restoreOnFrame === true) {
        frame.current = requestAnimationFrame(() => {
          frame.current = null;
          restoreFocus(opener, latest.current);
        });
      } else {
        restoreFocus(opener, current);
      }
    };
  }, [active, container]);

  useEffect(
    () => () => {
      if (frame.current !== null) cancelAnimationFrame(frame.current);
    },
    [],
  );
}
