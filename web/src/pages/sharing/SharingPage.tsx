import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { useEffect, useRef, useState } from 'react';
import { useI18n, useLoadingTiming } from '../../shared';
import type { SharingSummary } from '../../shared/api/gen/models/sharingSummary';
import { loadSharing, saveSharing } from './api';
import { SharingBody } from './SharingBody';
import styles from './SharingPage.module.css';

const KEY = ['/api/v1/me/sharing'] as const;
const REFRESH_MS = 30_000;

export function SharingPage() {
  const { t } = useI18n();
  const client = useQueryClient();
  const heading = useRef<HTMLHeadingElement>(null);
  const refreshFailures = useRef(0);
  const [confirmOff, setConfirmOff] = useState(false);
  const [actionError, setActionError] = useState(false);
  const [notice, setNotice] = useState('');
  const [countPending, setCountPending] = useState(false);
  const [now, setNow] = useState(() => Date.now());
  const [loadStartedAt, setLoadStartedAt] = useState(() => Date.now());
  const sharing = useQuery({
    queryKey: KEY,
    queryFn: async ({ signal }) => {
      try {
        const summary = await loadSharing(signal);
        refreshFailures.current = 0;
        setCountPending(false);
        return summary;
      } catch (error) {
        refreshFailures.current += 1;
        throw error;
      }
    },
    retry: false,
    refetchInterval: () => Math.min(REFRESH_MS * 2 ** refreshFailures.current, 120_000),
  });
  const update = useMutation({ mutationFn: saveSharing });
  const skeleton = useLoadingTiming(sharing.isPending, 200);
  const { refetch } = sharing;

  useEffect(() => {
    document.title = t('shell.document-title', { view: t('user.sharing.title') });
    heading.current?.focus();
  }, [t]);

  useEffect(() => {
    const tick = window.setInterval(() => setNow(Date.now()), 1_000);
    const visible = () => {
      if (document.visibilityState === 'visible') void refetch();
    };
    document.addEventListener('visibilitychange', visible);
    return () => {
      window.clearInterval(tick);
      document.removeEventListener('visibilitychange', visible);
    };
  }, [refetch]);

  const change = async (enabled: boolean): Promise<boolean> => {
    setActionError(false);
    setNotice('');
    try {
      const saved = await update.mutateAsync(enabled);
      const previous = sharing.data as SharingSummary;
      setCountPending(saved.enabled && !previous.enabled);
      client.setQueryData<SharingSummary>(KEY, {
        ...previous,
        enabled: saved.enabled,
        changed_at: saved.changed_at,
        shared_record_count: saved.enabled ? previous.shared_record_count : 0,
      });
      setConfirmOff(false);
      setNotice(t(saved.enabled ? 'user.sharing.toast.enabled' : 'user.sharing.toast.disabled'));
      void client.invalidateQueries({ queryKey: KEY });
      return true;
    } catch {
      setActionError(true);
      return false;
    }
  };

  return (
    <main className={styles.page} data-testid="sharing-page">
      <header>
        <h1 ref={heading} tabIndex={-1} data-testid="sharing-title">
          {t('user.sharing.title')}
        </h1>
        <p>{t('user.sharing.lead')}</p>
      </header>
      {notice && <p role="status">{notice}</p>}
      <SharingBody
        sharing={sharing}
        skeleton={skeleton}
        timedOut={sharing.isPending && now - loadStartedAt >= 10_000}
        updatedSeconds={Math.max(0, Math.floor((now - sharing.dataUpdatedAt) / 1000))}
        onRetry={() => {
          setLoadStartedAt(Date.now());
          void client.cancelQueries({ queryKey: KEY }).then(() => refetch());
        }}
        stale={
          sharing.data !== undefined &&
          (sharing.isError || now - sharing.dataUpdatedAt > REFRESH_MS)
        }
        busy={update.isPending}
        countPending={countPending}
        actionError={actionError}
        confirmOff={confirmOff}
        onConfirmOff={() => setConfirmOff(true)}
        onCancelOff={() => setConfirmOff(false)}
        onChange={change}
      />
    </main>
  );
}
