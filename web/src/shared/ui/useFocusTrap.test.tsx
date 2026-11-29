import { act, fireEvent, render, screen, within } from '@testing-library/react';
import { useRef } from 'react';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { useFocusTrap } from './useFocusTrap';
import type { FocusTrapOptions } from './useFocusTrap';

type HarnessProps = Partial<FocusTrapOptions> & {
  onClose?: () => void;
  empty?: boolean;
  modalInside?: boolean;
};

function Trap({ empty = false, modalInside = false, onClose = vi.fn(), ...rest }: HarnessProps) {
  const container = useRef<HTMLDivElement>(null);
  useFocusTrap(container, { onClose, ...rest });
  return (
    <div ref={container} tabIndex={-1} data-testid="container">
      {!empty && (
        <>
          <button type="button">one</button>
          <select aria-label="pick">
            <option>a</option>
          </select>
          <button type="button">three</button>
        </>
      )}
      {modalInside && (
        <div role="dialog" aria-modal="true">
          <button type="button" data-testid="nested">
            nested
          </button>
        </div>
      )}
    </div>
  );
}

function withOpener(props: HarnessProps = {}) {
  const opener = document.createElement('button');
  document.body.append(opener);
  opener.focus();
  const view = render(<Trap {...props} />);
  return { opener, ...view };
}

afterEach(() => {
  vi.restoreAllMocks();
  document.body.innerHTML = '';
});

const buttons = () => within(screen.getByTestId('container')).getAllByRole('button');

describe('useFocusTrap', () => {
  it('moves focus to the first control, wraps Tab and Shift+Tab, closes once on Escape', () => {
    const onClose = vi.fn();
    const { opener } = withOpener({ onClose });
    const [one, three] = buttons() as [HTMLElement, HTMLElement];
    expect(one).toHaveFocus();

    three.focus();
    expect(fireEvent.keyDown(document, { key: 'Tab' })).toBe(false);
    expect(one).toHaveFocus();
    expect(fireEvent.keyDown(document, { key: 'Tab', shiftKey: true })).toBe(false);
    expect(three).toHaveFocus();

    screen.getByRole('combobox').focus();
    expect(fireEvent.keyDown(document, { key: 'Tab' })).toBe(true);

    fireEvent.keyDown(document, { key: 'Escape' });
    expect(onClose).toHaveBeenCalledTimes(1);
    expect(opener).not.toHaveFocus();
  });

  it('stops Escape from propagating and prevents its default only when asked', () => {
    const outer = vi.fn();
    document.body.addEventListener('keydown', outer);
    withOpener();
    expect(fireEvent.keyDown(document.body, { key: 'Escape' })).toBe(true);
    expect(outer).toHaveBeenCalledTimes(1);
    document.body.removeEventListener('keydown', outer);
    const plain = render(<Trap preventEscapeDefault />);
    expect(fireEvent.keyDown(document, { key: 'Escape' })).toBe(false);
    plain.unmount();
  });

  it('returns focus to the opener on unmount when it is still in the document', () => {
    const { opener, unmount } = withOpener();
    unmount();
    expect(opener).toHaveFocus();
  });

  it('does not focus an opener that left the document and uses the fallback', () => {
    const fallback = document.createElement('h1');
    fallback.tabIndex = -1;
    document.body.append(fallback);
    const { opener, unmount } = withOpener({ fallbackFocus: () => fallback });
    opener.remove();
    unmount();
    expect(fallback).toHaveFocus();
  });

  it('does nothing on close when the opener is gone and there is no fallback', () => {
    const { opener, unmount } = withOpener();
    opener.remove();
    expect(() => unmount()).not.toThrow();
  });

  it('ignores a fallback that is not in the document', () => {
    const { opener, unmount } = withOpener({ fallbackFocus: () => null });
    opener.remove();
    unmount();
    expect(document.body).toHaveFocus();
  });

  it('removes the keydown listener on unmount', () => {
    const onClose = vi.fn();
    const { unmount } = withOpener({ onClose });
    unmount();
    fireEvent.keyDown(document, { key: 'Escape' });
    expect(onClose).not.toHaveBeenCalled();
  });

  it('uses the selector option', () => {
    withOpener({ selector: 'button' });
    const [, three] = buttons() as [HTMLElement, HTMLElement];
    screen.getByRole('combobox').focus();
    fireEvent.keyDown(document, { key: 'Tab' });
    expect(screen.getByRole('combobox')).toHaveFocus();
    three.focus();
    fireEvent.keyDown(document, { key: 'Tab' });
    expect(buttons()[0]).toHaveFocus();
  });

  it('wraps from outside only when containFocus is set', () => {
    const outside = document.createElement('button');
    document.body.append(outside);
    render(<Trap />);
    outside.focus();
    expect(fireEvent.keyDown(document, { key: 'Tab' })).toBe(true);

    document.body.innerHTML = '';
    document.body.append(outside);
    render(<Trap containFocus />);
    outside.focus();
    expect(fireEvent.keyDown(document, { key: 'Tab' })).toBe(false);
    expect(buttons().filter((b) => b.textContent === 'one')[0]).toHaveFocus();
    outside.focus();
    expect(fireEvent.keyDown(document, { key: 'Tab', shiftKey: true })).toBe(false);
    expect(buttons().at(-1)).toHaveFocus();
  });

  it('parks focus on the container when it has nothing focusable', () => {
    render(<Trap empty containFocus />);
    expect(screen.getByTestId('container')).toHaveFocus();
    expect(fireEvent.keyDown(document, { key: 'Tab' })).toBe(false);
    expect(screen.getByTestId('container')).toHaveFocus();
  });

  it('lets Tab through an empty container without containFocus', () => {
    render(<Trap empty />);
    expect(fireEvent.keyDown(document, { key: 'Tab' })).toBe(true);
  });

  it('does not wrap Tab when trapTab is false but still closes on Escape', () => {
    const onClose = vi.fn();
    withOpener({ trapTab: false, onClose });
    buttons().at(-1)?.focus();
    expect(fireEvent.keyDown(document, { key: 'Tab' })).toBe(true);
    fireEvent.keyDown(document, { key: 'Escape' });
    expect(onClose).toHaveBeenCalledTimes(1);
  });

  it('ignores keys while another aria-modal dialog holds focus', () => {
    const onClose = vi.fn();
    const onKeyDown = vi.fn();
    withOpener({ ignoreOtherModals: true, modalInside: true, onClose, onKeyDown });
    screen.getByTestId('nested').focus();
    fireEvent.keyDown(document, { key: 'Escape' });
    fireEvent.keyDown(document, { key: 'x' });
    expect(onClose).not.toHaveBeenCalled();
    expect(onKeyDown).not.toHaveBeenCalled();
    buttons()[0]?.focus();
    fireEvent.keyDown(document, { key: 'Escape' });
    expect(onClose).toHaveBeenCalledTimes(1);
  });

  it('handles keys normally when focus is on the body or its own modal', () => {
    const onClose = vi.fn();
    render(<Trap ignoreOtherModals onClose={onClose} />);
    (document.activeElement as HTMLElement).blur();
    fireEvent.keyDown(document, { key: 'Escape' });
    expect(onClose).toHaveBeenCalledTimes(1);
  });

  it('copes with a document that reports no active element', () => {
    const onClose = vi.fn();
    vi.spyOn(document, 'activeElement', 'get').mockReturnValue(null);
    const view = render(<Trap ignoreOtherModals onClose={onClose} />);
    fireEvent.keyDown(document, { key: 'Escape' });
    expect(onClose).toHaveBeenCalledTimes(1);
    expect(() => view.unmount()).not.toThrow();
  });

  it('forwards other keys to onKeyDown', () => {
    const onKeyDown = vi.fn();
    withOpener({ onKeyDown });
    fireEvent.keyDown(document, { key: 'ArrowLeft' });
    expect(onKeyDown).toHaveBeenCalledTimes(1);
    fireEvent.keyDown(document, { key: 'ArrowLeft' });
    withOpener();
    fireEvent.keyDown(document, { key: 'ArrowLeft' });
  });

  it('passes preventScroll to wrap and restore focus calls', () => {
    const spy = vi.spyOn(HTMLElement.prototype, 'focus');
    const { opener, unmount } = withOpener({ preventScroll: true });
    expect(spy).toHaveBeenCalledWith({ preventScroll: true });
    spy.mockClear();
    buttons().at(-1)?.focus();
    fireEvent.keyDown(document, { key: 'Tab' });
    expect(spy).toHaveBeenCalledWith({ preventScroll: true });
    spy.mockClear();
    unmount();
    expect(spy).toHaveBeenCalledWith({ preventScroll: true });
    expect(opener).toHaveFocus();
  });

  it('uses focusFirst and getOpener when given', () => {
    const target = document.createElement('button');
    document.body.append(target);
    const first = vi.fn();
    const { unmount } = render(<Trap focusFirst={first} getOpener={() => target} />);
    expect(first).toHaveBeenCalledTimes(1);
    unmount();
    expect(target).toHaveFocus();
  });

  it('uses a null opener as no opener', () => {
    const { unmount } = render(<Trap getOpener={() => null} />);
    expect(() => unmount()).not.toThrow();
  });

  it('runs only while active and traps again when it becomes active', () => {
    const onClose = vi.fn();
    const view = render(<Trap active={false} onClose={onClose} />);
    fireEvent.keyDown(document, { key: 'Escape' });
    expect(onClose).not.toHaveBeenCalled();
    view.rerender(<Trap active onClose={onClose} />);
    fireEvent.keyDown(document, { key: 'Escape' });
    expect(onClose).toHaveBeenCalledTimes(1);
  });

  it('calls the latest onClose without resubscribing', () => {
    const first = vi.fn();
    const second = vi.fn();
    const view = render(<Trap onClose={first} />);
    view.rerender(<Trap onClose={second} />);
    fireEvent.keyDown(document, { key: 'Escape' });
    expect(first).not.toHaveBeenCalled();
    expect(second).toHaveBeenCalledTimes(1);
  });

  describe('restoreOnFrame', () => {
    it('restores focus on the next animation frame', () => {
      vi.useFakeTimers();
      const { opener, rerender } = withOpener({ restoreOnFrame: true });
      rerender(<Trap restoreOnFrame active={false} />);
      expect(opener).not.toHaveFocus();
      act(() => {
        vi.advanceTimersByTime(50);
      });
      expect(opener).toHaveFocus();
      vi.useRealTimers();
    });

    it('cancels a pending frame when the component unmounts', () => {
      vi.useFakeTimers();
      const { opener, rerender, unmount } = withOpener({ restoreOnFrame: true });
      rerender(<Trap restoreOnFrame active={false} />);
      unmount();
      act(() => {
        vi.advanceTimersByTime(50);
      });
      expect(opener).not.toHaveFocus();
      vi.useRealTimers();
    });

    it('does not cancel anything when no frame is pending', () => {
      const cancel = vi.spyOn(window, 'cancelAnimationFrame');
      const { unmount } = withOpener();
      unmount();
      expect(cancel).not.toHaveBeenCalled();
    });

    it('cancels nothing when the closing frame already ran, and skips a disconnected opener', () => {
      vi.useFakeTimers();
      const cancel = vi.spyOn(window, 'cancelAnimationFrame');
      const { opener, rerender, unmount } = withOpener({ restoreOnFrame: true });
      rerender(<Trap restoreOnFrame active={false} />);
      opener.remove();
      act(() => {
        vi.advanceTimersByTime(50);
      });
      unmount();
      expect(cancel).not.toHaveBeenCalled();
      vi.useRealTimers();
    });
  });
});
