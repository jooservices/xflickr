import { useRef } from 'react';
import { useFocusTrap, useI18n } from '../../shared';
import styles from './SharingPage.module.css';

type Props = { busy: boolean; onCancel: () => void; onConfirm: () => void };

export function SharingDialog({ busy, onCancel, onConfirm }: Props) {
  const { t } = useI18n();
  const dialog = useRef<HTMLDivElement>(null);
  const cancel = useRef<HTMLButtonElement>(null);
  useFocusTrap(dialog, { onClose: onCancel, focusFirst: () => cancel.current?.focus() });

  return (
    <div className={styles.scrim}>
      <div
        ref={dialog}
        className={styles.dialog}
        role="alertdialog"
        aria-modal="true"
        aria-labelledby="sharing-confirm-title"
        aria-describedby="sharing-confirm-text"
        data-testid="sharing-off-confirmation"
      >
        <h2 id="sharing-confirm-title">{t('user.sharing.confirm.title')}</h2>
        <p id="sharing-confirm-text">{t('user.sharing.confirm.text')}</p>
        <div className={styles.actions}>
          <button ref={cancel} type="button" disabled={busy} onClick={onCancel}>
            {t('common.cancel')}
          </button>
          <button
            type="button"
            disabled={busy}
            onClick={onConfirm}
            data-testid="sharing-confirm-off"
          >
            {t('user.sharing.confirm.off')}
          </button>
        </div>
      </div>
    </div>
  );
}
