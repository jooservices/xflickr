import type { UseQueryResult } from '@tanstack/react-query';
import { useNavigate } from 'react-router';
import { ErrorState, ForbiddenState, LoadingState, useI18n } from '../../shared';
import type { SharingSummary } from '../../shared/api/gen/models/sharingSummary';
import { SharingRequestError } from './api';
import { SharingContent } from './SharingContent';
import { SharingDialog } from './SharingDialog';

type Props = {
  sharing: UseQueryResult<SharingSummary, Error>;
  skeleton: boolean;
  timedOut: boolean;
  updatedSeconds: number;
  onRetry: () => void;
  stale: boolean;
  busy: boolean;
  countPending: boolean;
  actionError: boolean;
  confirmOff: boolean;
  onConfirmOff: () => void;
  onCancelOff: () => void;
  onChange: (enabled: boolean) => Promise<boolean>;
};

export function SharingBody(props: Props) {
  const { t } = useI18n();
  const navigate = useNavigate();
  const { sharing } = props;
  if (sharing.error instanceof SharingRequestError && sharing.error.status === 403) {
    return (
      <ForbiddenState
        testId="sharing-forbidden"
        ctaTestId="sharing-forbidden-home"
        onHome={() => void navigate('/')}
      />
    );
  }
  if (sharing.isPending && !props.timedOut) {
    return (
      <div data-testid="sharing-loading-state">
        <LoadingState
          testId="sharing"
          label={t('user.sharing.loading')}
          skeleton={props.skeleton}
          tiles={4}
        />
      </div>
    );
  }
  if (!sharing.data) {
    return (
      <div data-testid="sharing-error-state">
        <ErrorState
          testId="sharing"
          title={t('user.sharing.error.title')}
          text={t('user.sharing.error.text')}
          onRetry={props.onRetry}
        />
      </div>
    );
  }
  return (
    <>
      <SharingContent
        data={sharing.data}
        stale={props.stale}
        updatedSeconds={props.updatedSeconds}
        fetching={sharing.isFetching}
        refreshError={sharing.isError}
        busy={props.busy}
        countPending={props.countPending}
        actionError={props.actionError && !props.confirmOff}
        onConfirmOff={props.onConfirmOff}
        onChange={props.onChange}
        onRetry={() => void sharing.refetch()}
      />
      {props.confirmOff && (
        <SharingDialog
          busy={props.busy}
          actionError={props.actionError}
          onCancel={props.onCancelOff}
          onConfirm={() => void props.onChange(false)}
        />
      )}
    </>
  );
}
