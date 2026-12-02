import { beforeEach, describe, expect, it, vi } from 'vitest';
import { getMeSharing, putMeSharing } from '../../shared/api/gen/sharing/sharing';
import { loadSharing, saveSharing } from './api';

vi.mock('../../shared/api/gen/sharing/sharing', () => ({
  getMeSharing: vi.fn(),
  putMeSharing: vi.fn(),
}));

beforeEach(() => {
  vi.mocked(getMeSharing).mockReset();
  vi.mocked(putMeSharing).mockReset();
});

describe('sharing API contract', () => {
  it('rejects a successful summary response without data', async () => {
    vi.mocked(getMeSharing).mockResolvedValue({ status: 200, data: {} } as Awaited<
      ReturnType<typeof getMeSharing>
    >);
    await expect(loadSharing()).rejects.toThrow('Sharing response is missing data');
  });

  it('rejects a successful update response without data', async () => {
    vi.mocked(putMeSharing).mockResolvedValue({ status: 200, data: {} } as Awaited<
      ReturnType<typeof putMeSharing>
    >);
    await expect(saveSharing(false)).rejects.toThrow('Sharing update is missing data');
  });
});
