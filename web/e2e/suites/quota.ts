import { expect } from '@playwright/test';
import type { Page } from '@playwright/test';
import { firstKey } from '../support/factories';
import { apiRead, apiWrite } from '../steps/api';
import { expectEffectiveQuota, setKeyQuota, setUsableHourlyQuota } from '../steps/quota';
import { openPage } from '../steps/session';

type KeyQuota = {
  key_id: number;
  configured_hourly_limit: number;
  per_second_limit: number;
  burst: number;
  limit: number;
};
type Quota = { usable_hourly_quota: number; keys: KeyQuota[] };

export async function adminChangesQuotaWithoutRestart(page: Page): Promise<void> {
  const keyID = firstKey().id;
  await openPage(page, '/admin/quota');
  const original = (await apiRead(page, '/admin/quota')).body as Quota;
  const key = original.keys.find((candidate) => candidate.key_id === keyID);
  if (!key) throw new Error(`Key ${keyID} missing from quota response`);
  try {
    await expectEffectiveQuota(page, keyID, key.limit);
    await setUsableHourlyQuota(page, 3200);
    await expectEffectiveQuota(page, keyID, Math.min(key.configured_hourly_limit, 3200));
    await setKeyQuota(page, keyID, 3000, 3, 4);
    await expectEffectiveQuota(page, keyID, 3000);
    const updated = (await apiRead(page, '/admin/quota')).body as Quota;
    expect(updated.usable_hourly_quota).toBe(3200);
    expect(updated.keys.find((candidate) => candidate.key_id === keyID)).toMatchObject({
      configured_hourly_limit: 3000,
      per_second_limit: 3,
      burst: 4,
      limit: 3000,
    });
  } finally {
    try {
      const restoreKey = await apiWrite(page, 'PUT', `/admin/quota/keys/${keyID}`, {
        per_hour_limit: key.configured_hourly_limit,
        per_second_limit: key.per_second_limit,
        burst: key.burst,
      });
      expect(restoreKey.status).toBe(204);
    } finally {
      const restoreGlobal = await apiWrite(page, 'PUT', '/admin/quota/settings', {
        usable_hourly_quota: original.usable_hourly_quota,
      });
      expect(restoreGlobal.status).toBe(204);
    }
  }
}
