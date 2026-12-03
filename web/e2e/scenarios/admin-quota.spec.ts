import { test } from '@playwright/test';
import { ADMIN_STATE } from '../support/env';
import { adminChangesQuotaWithoutRestart } from '../suites/quota';

test.use({ storageState: ADMIN_STATE });

test('admin updates quota settings and sees effective limits on the real stack', async ({
  page,
}) => {
  await adminChangesQuotaWithoutRestart(page);
});
