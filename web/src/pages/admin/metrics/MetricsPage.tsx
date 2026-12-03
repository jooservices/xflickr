import { useEffect, useState } from 'react';
import { useNavigate } from 'react-router';
import type { GetAdminCallStatsWindow } from '../../../shared/api/gen/models';
import { useAdminCallStats } from '../../../features/admin/metrics';
import { EmptyState, ErrorState, ForbiddenState, LoadingState, useI18n } from '../../../shared';
import styles from './MetricsPage.module.css';

function MetricsError({
  query,
  hasRows,
}: {
  query: ReturnType<typeof useAdminCallStats>;
  hasRows: boolean;
}) {
  const { t } = useI18n();
  if (!query.isError) return null;
  if (hasRows) return <p role="status">{t('admin.metrics.stale')}</p>;
  return (
    <ErrorState
      testId="admin-metrics"
      title={t('admin.metrics.error-title')}
      text={t('admin.metrics.error-body')}
      onRetry={() => void query.refetch()}
    />
  );
}

function MetricsResults({
  query,
  locale,
}: {
  query: ReturnType<typeof useAdminCallStats>;
  locale: string;
}) {
  const { t } = useI18n();
  const rows = query.data?.facet_hours ?? [];
  const formatNumber = (value: number) => new Intl.NumberFormat(locale).format(value);
  const formatHour = (value: string) =>
    new Intl.DateTimeFormat(locale, {
      dateStyle: 'short',
      timeStyle: 'short',
      timeZone: 'UTC',
    }).format(new Date(value));
  return (
    <>
      {query.isPending ? (
        <LoadingState testId="admin-metrics" label={t('admin.metrics.loading')} tiles={4} />
      ) : null}
      <MetricsError query={query} hasRows={rows.length > 0} />
      {!query.isPending && !query.isError && rows.length === 0 ? (
        <EmptyState
          testId="admin-metrics"
          icon="chart"
          title={t('admin.metrics.empty-title')}
          text={t('admin.metrics.empty-body')}
        />
      ) : null}
      {rows.length > 0 ? (
        <div className={styles.tableWrap} data-testid="admin-metrics-table">
          <table>
            <caption>{t('admin.metrics.table-caption')}</caption>
            <thead>
              <tr>
                <th scope="col">{t('admin.metrics.hour')}</th>
                <th scope="col">{t('admin.metrics.facet')}</th>
                <th scope="col">{t('admin.metrics.calls')}</th>
                <th scope="col">{t('admin.metrics.failures')}</th>
                <th scope="col">{t('admin.metrics.not-found')}</th>
                <th scope="col">{t('admin.metrics.share')}</th>
              </tr>
            </thead>
            <tbody>
              {rows.map((row) => (
                <tr key={`${row.hour}:${row.facet}`}>
                  <td>
                    <time dateTime={row.hour}>{formatHour(row.hour)} UTC</time>
                  </td>
                  <td>{row.facet}</td>
                  <td>{formatNumber(row.calls)}</td>
                  <td>{formatNumber(row.failures)}</td>
                  <td>{formatNumber(row.not_found_calls)}</td>
                  <td>
                    {new Intl.NumberFormat(locale, {
                      style: 'percent',
                      maximumFractionDigits: 1,
                    }).format(row.not_found_share)}
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      ) : null}
    </>
  );
}

export function MetricsPage() {
  const { t, locale } = useI18n();
  const navigate = useNavigate();
  const [window, setWindow] = useState<GetAdminCallStatsWindow>('24h');
  const query = useAdminCallStats(window);
  const forbidden = (query.error as { status?: number } | null)?.status === 403;

  useEffect(() => {
    document.title = t('shell.document-title', { view: t('admin.metrics.title') });
  }, [t]);

  if (forbidden)
    return (
      <ForbiddenState
        testId="admin-metrics"
        ctaTestId="admin-metrics-home"
        onHome={() => void navigate('/')}
      />
    );

  return (
    <section className={styles.page} data-testid="admin-metrics-page">
      <header className={styles.heading}>
        <div>
          <h1>{t('admin.metrics.title')}</h1>
          <p>{t('admin.metrics.summary')}</p>
        </div>
        <div className={styles.controls}>
          <label htmlFor="metrics-window">{t('admin.metrics.window')}</label>
          <select
            id="metrics-window"
            value={window}
            onChange={(event) => setWindow(event.target.value as GetAdminCallStatsWindow)}
          >
            <option value="1h">{t('admin.metrics.one-hour')}</option>
            <option value="24h">{t('admin.metrics.day')}</option>
          </select>
          <button type="button" onClick={() => void query.refetch()} disabled={query.isFetching}>
            {t('admin.metrics.refresh')}
          </button>
        </div>
      </header>
      <MetricsResults query={query} locale={locale} />
      <p className={styles.note}>{t('admin.metrics.definition')}</p>
    </section>
  );
}
