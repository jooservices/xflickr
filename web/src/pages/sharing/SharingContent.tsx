import { Link } from 'react-router';
import { useI18n } from '../../shared';
import type { SharingSummary } from '../../shared/api/gen/models/sharingSummary';
import styles from './SharingPage.module.css';

type Props = {
  data: SharingSummary;
  stale: boolean;
  updatedSeconds: number;
  fetching: boolean;
  refreshError: boolean;
  busy: boolean;
  countPending: boolean;
  actionError: boolean;
  onConfirmOff: () => void;
  onChange: (enabled: boolean) => Promise<boolean>;
  onRetry: () => void;
};

export function SharingContent(props: Props) {
  const { t } = useI18n();
  const { data } = props;
  return (
    <>
      <div className={styles.grid}>
        <section className={styles.card} data-testid="sharing-setting-card">
          <h2>{t('user.sharing.choice.title')}</h2>
          <label className={styles.switchRow} htmlFor="sharing-choice">
            <span>{t(data.enabled ? 'user.sharing.choice.on' : 'user.sharing.choice.off')}</span>
            <input
              id="sharing-choice"
              type="checkbox"
              role="switch"
              checked={data.enabled}
              aria-checked={data.enabled}
              disabled={props.busy}
              aria-label={t('user.sharing.choice.title')}
              aria-describedby="sharing-public sharing-never-text"
              onChange={(event) =>
                event.target.checked ? void props.onChange(true) : props.onConfirmOff()
              }
              data-testid="sharing-toggle"
            />
          </label>
          <p id="sharing-public">{t('user.sharing.choice.public')}</p>
          <div className={styles.never} data-testid="sharing-never-shared">
            <strong>{t('user.sharing.never.title')}</strong>
            <p id="sharing-never-text">{t('user.sharing.never.text')}</p>
          </div>
          {props.actionError && <p role="alert">{t('user.sharing.error.update')}</p>}
        </section>
        <SharingSummary {...props} />
      </div>
      {!data.enabled && (
        <p className={styles.notice} data-testid="sharing-off-notice">
          {t('user.sharing.off.notice')}
        </p>
      )}
    </>
  );
}

function SharingSummary(props: Props) {
  const { t, locale } = useI18n();
  const { data } = props;
  return (
    <section className={styles.card} data-testid="sharing-summary" aria-busy={props.fetching}>
      <h2>{t('user.sharing.summary.title')}</h2>
      <div className={styles.stats}>
        <div>
          <strong data-testid="sharing-shared-count">
            {props.countPending
              ? '—'
              : new Intl.NumberFormat(locale).format(data.shared_record_count)}
          </strong>
          <span>{t('user.sharing.summary.shared')}</span>
          <small>{t('user.sharing.summary.records')}</small>
        </div>
        <div>
          <strong data-testid="sharing-received-count">{data.enabled ? '—' : '0'}</strong>
          <span>{t('user.sharing.summary.received')}</span>
          <small>{t('user.sharing.summary.from-users')}</small>
        </div>
        <div>
          <strong data-testid="sharing-calls-saved-count">{data.enabled ? '—' : '0'}</strong>
          <span>{t('user.sharing.summary.saved')}</span>
          <small>{t('user.sharing.summary.week')}</small>
        </div>
      </div>
      {data.enabled && <p>{t('common.not-available.title')}</p>}
      {props.stale && (
        <p role="status" data-testid="sharing-updated-at">
          {t('user.sharing.updated', {
            time: lastUpdated(locale, props.updatedSeconds),
          })}
          {' · '}
          {t('user.sharing.stale')}
        </p>
      )}
      {props.refreshError && (
        <div role="alert">
          {t('user.sharing.error.summary')}
          <button type="button" onClick={props.onRetry} data-testid="sharing-summary-retry">
            {t('common.retry')}
          </button>
        </div>
      )}
      {!props.countPending && data.shared_record_count === 0 && (
        <div data-testid="sharing-empty-state">
          <strong>{t('user.sharing.empty.title')}</strong>
          <p>{t('user.sharing.empty.text')}</p>
          <Link to="/crawl">{t('user.sharing.empty.cta')}</Link>
        </div>
      )}
    </section>
  );
}

function lastUpdated(locale: string, seconds: number): string {
  const unit = seconds >= 60 ? 'minute' : 'second';
  const elapsed = unit === 'minute' ? Math.floor(seconds / 60) : Math.max(1, seconds);
  return new Intl.RelativeTimeFormat(locale, { numeric: 'always' }).format(-elapsed, unit);
}
