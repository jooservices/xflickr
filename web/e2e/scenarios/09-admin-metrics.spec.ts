import { test } from '@playwright/test';
import { ADMIN_STATE } from '../support/env';
import { reviewFacetCallMetrics } from '../suites/admin';

test.use({ storageState: ADMIN_STATE });

test('admin reviews Flickr call metrics by facet and hour', async ({ page }) => {
  await reviewFacetCallMetrics(page);
});
