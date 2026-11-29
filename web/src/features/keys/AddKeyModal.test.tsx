import { fireEvent, render, screen } from '@testing-library/react';
import { useState } from 'react';
import { describe, expect, it, vi } from 'vitest';
import { I18nProvider } from '../../shared/i18n/I18nProvider';
import { AddKeyModal } from './AddKeyModal';

function Harness({ onClose }: { onClose: () => void }) {
  const [open, setOpen] = useState(true);
  return (
    <I18nProvider>
      <button type="button" data-testid="opener">
        open
      </button>
      {open && (
        <AddKeyModal
          onAdded={vi.fn()}
          onClose={() => {
            onClose();
            setOpen(false);
          }}
        />
      )}
    </I18nProvider>
  );
}

function renderModal(onClose = vi.fn()) {
  const view = render(
    <>
      <button type="button" data-testid="outside">
        outside
      </button>
      <Harness onClose={onClose} />
    </>,
  );
  return { onClose, ...view };
}

describe('AddKeyModal keyboard behaviour', () => {
  it('focuses the label field when it opens', () => {
    renderModal();
    expect(screen.getByTestId('wizard-addkey-label')).toHaveFocus();
  });

  it('wraps Tab and Shift+Tab inside the dialog', () => {
    renderModal();
    const dialog = screen.getByTestId('wizard-addkey-modal');
    const controls = Array.from(
      dialog.querySelectorAll<HTMLElement>(
        'a[href], button:not([disabled]), input:not([disabled])',
      ),
    );
    const first = controls[0] as HTMLElement;
    const last = controls.at(-1) as HTMLElement;

    last.focus();
    expect(fireEvent.keyDown(document, { key: 'Tab' })).toBe(false);
    expect(first).toHaveFocus();

    expect(fireEvent.keyDown(document, { key: 'Tab', shiftKey: true })).toBe(false);
    expect(last).toHaveFocus();

    const middle = controls[1] as HTMLElement;
    middle.focus();
    expect(fireEvent.keyDown(document, { key: 'Tab' })).toBe(true);
    expect(middle).toHaveFocus();
  });

  it('closes on Escape and returns focus to the opener', () => {
    const { onClose } = renderModal();
    expect(screen.getByTestId('wizard-addkey-label')).toHaveFocus();
    fireEvent.keyDown(document, { key: 'Escape' });
    expect(onClose).toHaveBeenCalledTimes(1);
    expect(screen.queryByTestId('wizard-addkey-modal')).toBeNull();
    expect(document.body).toHaveFocus();
  });

  it('returns focus to the control focused before it opened', () => {
    const outside = document.createElement('button');
    document.body.append(outside);
    outside.focus();
    const view = render(<Harness onClose={vi.fn()} />);
    fireEvent.keyDown(document, { key: 'Escape' });
    expect(outside).toHaveFocus();
    view.unmount();
    outside.remove();
  });
});
