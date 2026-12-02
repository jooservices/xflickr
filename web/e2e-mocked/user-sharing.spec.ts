import { expect } from '@playwright/test';
import { expectNoSeriousViolations, mockApi, test } from './support';

test('shows sharing summary and confirms turning sharing off', async ({ page }) => {
  let enabled = true;
  const writes: unknown[] = [];
  const envelope = (data: unknown) => ({
    success: true,
    code: 200,
    message: 'OK',
    data,
    meta: {},
    errors: null,
    trace_id: 'test-trace',
  });
  const links = { self: { href: '/api/v1/me/sharing', method: 'GET' } };
  await mockApi(page, 'user');
  await page.route(
    (url) => url.pathname === '/api/v1/me/sharing',
    async (route) => {
      const method = route.request().method();
      if (method === 'PUT') {
        const body = route.request().postDataJSON() as { enabled: boolean };
        writes.push(body);
        enabled = body.enabled;
      }
      const data =
        method === 'PUT'
          ? { enabled, changed_at: '2026-11-30T10:00:00Z', links }
          : { enabled, changed_at: null, shared_record_count: enabled ? 24 : 0, links };
      await route.fulfill({
        status: 200,
        contentType: 'application/json',
        body: JSON.stringify(envelope(data)),
      });
    },
  );
  await page.setViewportSize({ width: 390, height: 844 });
  await page.goto('/sharing');
  await expect(page.getByTestId('sharing-shared-count')).toHaveText('24');
  await expect(page.getByTestId('sharing-never-shared')).toBeVisible();
  await page.getByTestId('sharing-toggle').click();
  await expect(page.getByTestId('sharing-off-confirmation')).toBeVisible();
  await page.getByTestId('sharing-confirm-off').click();
  await expect(page.getByTestId('sharing-toggle')).not.toBeChecked();
  await expect(page.getByTestId('sharing-off-notice')).toBeVisible();
  expect(writes).toEqual([{ enabled: false }]);
  const overflow = await page.evaluate(
    () => document.documentElement.scrollWidth - document.documentElement.clientWidth,
  );
  expect(overflow).toBeLessThanOrEqual(0);
  await expectNoSeriousViolations(page);
});
