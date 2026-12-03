import { expect } from '@playwright/test';
import type { Locator, Page } from '@playwright/test';

function keyRow(page: Page, keyID: number): Locator {
  return page
    .getByTestId('admin-quota-key-row')
    .filter({ has: page.getByText(`#${keyID}`, { exact: true }) });
}

async function waitForQuotaWrite(page: Page, path: string, click: () => Promise<void>) {
  const [response] = await Promise.all([
    page.waitForResponse(async (candidate) => {
      if (candidate.request().method() !== 'PUT' || new URL(candidate.url()).pathname !== path) {
        return false;
      }
      if (candidate.status() !== 403) return true;
      const body = await candidate.json().catch(() => null);
      return body?.type !== '/problems/csrf-rejected';
    }),
    click(),
  ]);
  expect(response.status()).toBe(204);
}

export async function setUsableHourlyQuota(page: Page, value: number): Promise<void> {
  await page.getByRole('spinbutton', { name: 'Usable calls per hour' }).fill(String(value));
  await waitForQuotaWrite(page, '/admin/quota/settings', () =>
    page.getByRole('button', { name: 'Save' }).first().click(),
  );
}

export async function setKeyQuota(
  page: Page,
  keyID: number,
  hourly: number,
  rate: number,
  burst: number,
): Promise<void> {
  const row = keyRow(page, keyID);
  await row.getByText(/Key limits ·/).click();
  await row.getByRole('spinbutton', { name: 'Configured hourly limit' }).fill(String(hourly));
  await row.getByRole('spinbutton', { name: 'Calls per second' }).fill(String(rate));
  await row.getByRole('spinbutton', { name: 'Burst capacity' }).fill(String(burst));
  await waitForQuotaWrite(page, `/admin/quota/keys/${keyID}`, () =>
    row.getByRole('button', { name: 'Save' }).click(),
  );
}

export async function expectEffectiveQuota(
  page: Page,
  keyID: number,
  limit: number,
): Promise<void> {
  const row = keyRow(page, keyID);
  await expect(row.getByRole('progressbar', { name: 'Used this hour' })).toHaveAttribute(
    'aria-valuemax',
    String(limit),
  );
}
