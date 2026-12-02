import { getMeSharing, putMeSharing } from '../../shared/api/gen/sharing/sharing';
import type { SharingSummary } from '../../shared/api/gen/models/sharingSummary';
import type { SharingSetting } from '../../shared/api/gen/models/sharingSetting';

export class SharingRequestError extends Error {
  constructor(readonly status: number) {
    super('Sharing request failed');
  }
}

export async function loadSharing(signal?: AbortSignal): Promise<SharingSummary> {
  const response = await getMeSharing({ signal });
  if (response.status !== 200) throw new SharingRequestError(response.status);
  const summary = response.data.data;
  if (!summary) throw new Error('Sharing response is missing data');
  return summary;
}

export async function saveSharing(enabled: boolean): Promise<SharingSetting> {
  const response = await putMeSharing({ enabled });
  if (response.status !== 200) throw new SharingRequestError(response.status);
  const setting = response.data.data;
  if (!setting) throw new Error('Sharing update is missing data');
  return setting;
}
