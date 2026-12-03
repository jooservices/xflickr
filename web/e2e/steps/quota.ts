import { expect } from '@playwright/test';
import type { Page } from '@playwright/test';

export async function setUsableHourlyQuota(page: Page, value: number): Promise<void> {
  await page.getByRole('spinbutton', { name: 'Usable calls per hour' }).fill(String(value));
  await page.getByRole('button', { name: 'Save' }).first().click();
}

export async function setKeyQuota(
  page: Page,
  keyID: number,
  hourly: number,
  rate: number,
  burst: number,
): Promise<void> {
  const row = page.getByTestId('admin-quota-key-row').filter({ hasText: `#${keyID}` });
  await row.getByText(/Key limits ·/).click();
  await row.getByRole('spinbutton', { name: 'Configured hourly limit' }).fill(String(hourly));
  await row.getByRole('spinbutton', { name: 'Calls per second' }).fill(String(rate));
  await row.getByRole('spinbutton', { name: 'Burst capacity' }).fill(String(burst));
  await row.getByRole('button', { name: 'Save' }).click();
}

export async function expectEffectiveQuota(
  page: Page,
  keyID: number,
  limit: number,
): Promise<void> {
  const row = page.getByTestId('admin-quota-key-row').filter({ hasText: `#${keyID}` });
  await expect(row.getByRole('progressbar', { name: 'Used this hour' })).toHaveAttribute(
    'aria-valuemax',
    String(limit),
  );
}
