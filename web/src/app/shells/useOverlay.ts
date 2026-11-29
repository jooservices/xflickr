import { useEffect, useLayoutEffect, useRef } from 'react';
import type { RefObject } from 'react';
import { useFocusTrap } from '../../shared';

const FOCUSABLE =
  'a[href], button:not([disabled]), input:not([disabled]), [tabindex]:not([tabindex="-1"])';

type OverlayOptions = {
  open: boolean;
  onClose: () => void;
  /** Trap Tab inside the overlay (drawers, sheets and dialogs). */
  trap?: boolean;
  /** Close when a pointer goes down outside the overlay and its opener (popovers). */
  closeOnOutside?: boolean;
  /** The control that opened the overlay; focus returns to it. Falls back to the focused element. */
  openerRef?: RefObject<HTMLElement | null>;
};

/**
 * Focus management shared by menus, popovers, drawers and dialogs: focus moves
 * in on open, Esc closes, and focus returns to the opener on close. The
 * keyboard part is `useFocusTrap`; closing on a pointer outside lives here.
 */
export function useOverlay<T extends HTMLElement>({
  open,
  onClose,
  trap = false,
  closeOnOutside = false,
  openerRef,
}: OverlayOptions): RefObject<T | null> {
  const ref = useRef<T | null>(null);
  const onCloseRef = useRef(onClose);

  useEffect(() => {
    onCloseRef.current = onClose;
  }, [onClose]);

  // Declared before the trap so it reads the opener before focus moves in.
  useLayoutEffect(() => {
    if (!open || !closeOnOutside) return undefined;
    const container = ref.current;
    const opener =
      openerRef?.current ??
      (document.activeElement instanceof HTMLElement ? document.activeElement : null);
    const onPointerDown = (event: PointerEvent) => {
      const target = event.target;
      if (!(target instanceof Node)) return;
      if (container?.contains(target) === true || opener?.contains(target) === true) return;
      onCloseRef.current();
    };
    document.addEventListener('pointerdown', onPointerDown);
    return () => document.removeEventListener('pointerdown', onPointerDown);
  }, [open, closeOnOutside, openerRef]);

  useFocusTrap(ref, {
    active: open,
    onClose,
    selector: FOCUSABLE,
    trapTab: trap,
    getOpener: () => openerRef?.current ?? undefined,
  });

  return ref;
}
