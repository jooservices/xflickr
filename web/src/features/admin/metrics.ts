import { useQuery } from '@tanstack/react-query';
import { getAdminCallStats } from '../../shared/api/gen/admin/admin';
import type { CallStats, GetAdminCallStatsWindow } from '../../shared/api/gen/models';

export function useAdminCallStats(window: GetAdminCallStatsWindow) {
  return useQuery<CallStats>({
    queryKey: ['admin', 'call-stats', window],
    queryFn: async ({ signal }) => {
      const response = await getAdminCallStats(
        { window },
        { signal: AbortSignal.any([signal, AbortSignal.timeout(10_000)]) },
      );
      if (response.status !== 200) {
        throw Object.assign(new Error('Could not load call statistics'), {
          status: response.status,
        });
      }
      return response.data;
    },
    retry: false,
    refetchOnWindowFocus: false,
  });
}
