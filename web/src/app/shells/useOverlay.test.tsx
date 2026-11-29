import { fireEvent, render, screen } from '@testing-library/react';
import { describe, expect, it, vi } from 'vitest';
import { useOverlay } from './useOverlay';

type Props = { trap?: boolean; closeOnOutside?: boolean; onClose: () => void; open?: boolean };

function Overlay({ trap, closeOnOutside, onClose, open = true }: Props) {
  const ref = useOverlay<HTMLDivElement>({ open, onClose, trap, closeOnOutside });
  return (
    <>
      <button type="button" data-testid="opener">
        opener
      </button>
      <button type="button" data-testid="outside">
        outside
      </button>
      {open && (
        <div ref={ref} tabIndex={-1} data-testid="overlay">
          <button type="button" data-testid="first">
            first
          </button>
          <button type="button" data-testid="last">
            last
          </button>
        </div>
      )}
    </>
  );
}

describe('useOverlay', () => {
  it('does not wrap Tab without trap', () => {
    render(<Overlay onClose={vi.fn()} />);
    screen.getByTestId('last').focus();
    expect(fireEvent.keyDown(document, { key: 'Tab' })).toBe(true);
  });

  it('wraps Tab with trap and closes on Escape', () => {
    const onClose = vi.fn();
    render(<Overlay trap onClose={onClose} />);
    expect(screen.getByTestId('first')).toHaveFocus();
    screen.getByTestId('last').focus();
    expect(fireEvent.keyDown(document, { key: 'Tab' })).toBe(false);
    expect(screen.getByTestId('first')).toHaveFocus();
    fireEvent.keyDown(document, { key: 'Escape' });
    expect(onClose).toHaveBeenCalledTimes(1);
  });

  it('closes on a pointer outside only with closeOnOutside, and not on the overlay or opener', () => {
    const onClose = vi.fn();
    const opener = document.createElement('button');
    document.body.append(opener);
    opener.focus();
    const view = render(<Overlay closeOnOutside onClose={onClose} />);
    fireEvent.pointerDown(screen.getByTestId('first'));
    fireEvent.pointerDown(opener);
    expect(onClose).not.toHaveBeenCalled();
    fireEvent.pointerDown(screen.getByTestId('outside'));
    expect(onClose).toHaveBeenCalledTimes(1);
    fireEvent.pointerDown(window as unknown as Element);
    expect(onClose).toHaveBeenCalledTimes(1);
    view.unmount();
    opener.remove();

    const plain = vi.fn();
    render(<Overlay onClose={plain} />);
    fireEvent.pointerDown(screen.getByTestId('outside'));
    expect(plain).not.toHaveBeenCalled();
  });
});
