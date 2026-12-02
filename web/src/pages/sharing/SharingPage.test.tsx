import { fireEvent, screen, waitFor } from '@testing-library/react';
import { http, HttpResponse } from 'msw/http';
import { describe, expect, it, vi } from 'vitest';
import { renderApp, userSession } from '../../test/render';
import { restEnvelope } from '../../test/rest';
import { server } from '../../test/server';

const links = { self: { href: '/api/v1/me/sharing', method: 'GET' } };
const summary = (enabled: boolean, count: number) =>
  restEnvelope({ enabled, changed_at: null, shared_record_count: count, links });
const choice = (enabled: boolean) =>
  restEnvelope({ enabled, changed_at: '2026-11-30T10:00:00Z', links });

function load(enabled: boolean, count: number) {
  server.use(http.get('*/api/v1/me/sharing', () => HttpResponse.json(summary(enabled, count))));
}

describe('SharingPage', () => {
  it('shows the server count and explains which data can be shared', async () => {
    load(true, 24);
    renderApp({ session: userSession, path: '/sharing' });
    expect(await screen.findByTestId('sharing-shared-count')).toHaveTextContent('24');
    expect(screen.getByTestId('sharing-toggle')).toBeChecked();
    expect(screen.getByTestId('sharing-never-shared')).toBeInTheDocument();
    expect(screen.getByTestId('sharing-received-count')).toHaveTextContent('—');
    expect(screen.getByTestId('sharing-calls-saved-count')).toHaveTextContent('—');
    expect(screen.getByTestId('sharing-summary')).toHaveTextContent('records visible to others');
    expect(screen.getByTestId('sharing-summary')).toHaveTextContent('from other users');
    expect(screen.getByTestId('sharing-summary')).toHaveTextContent('this week');
  });

  it('enables sharing and displays the zero-record empty state', async () => {
    let saved: unknown;
    load(false, 0);
    server.use(
      http.put('*/api/v1/me/sharing', async ({ request }) => {
        saved = await request.json();
        return HttpResponse.json(choice(true));
      }),
    );
    renderApp({ session: userSession, path: '/sharing' });
    fireEvent.click(await screen.findByTestId('sharing-toggle'));
    await waitFor(() => expect(saved).toEqual({ enabled: true }));
    expect(await screen.findByTestId('sharing-empty-state')).toBeInTheDocument();
  });

  it('requires confirmation to turn off and keeps the choice after cancellation', async () => {
    load(true, 5);
    renderApp({ session: userSession, path: '/sharing' });
    fireEvent.click(await screen.findByTestId('sharing-toggle'));
    expect(screen.getByTestId('sharing-off-confirmation')).toBeInTheDocument();
    fireEvent.click(screen.getByText('Cancel'));
    expect(screen.queryByTestId('sharing-off-confirmation')).toBeNull();
    expect(screen.getByTestId('sharing-toggle')).toBeChecked();
  });

  it('turns off only after confirmation and sends the setting to the API', async () => {
    let saved: unknown;
    let enabled = true;
    server.use(
      http.get('*/api/v1/me/sharing', () => HttpResponse.json(summary(enabled, enabled ? 5 : 0))),
      http.put('*/api/v1/me/sharing', async ({ request }) => {
        saved = await request.json();
        enabled = false;
        return HttpResponse.json(choice(false));
      }),
    );
    renderApp({ session: userSession, path: '/sharing' });
    fireEvent.click(await screen.findByTestId('sharing-toggle'));
    fireEvent.click(screen.getByTestId('sharing-confirm-off'));
    await waitFor(() => expect(saved).toEqual({ enabled: false }));
    await waitFor(() => expect(screen.queryByTestId('sharing-off-confirmation')).toBeNull());
    await waitFor(() => expect(screen.getByTestId('sharing-toggle')).not.toBeChecked());
    expect(screen.getByTestId('sharing-off-notice')).toBeInTheDocument();
  });

  it('retains the confirmation dialog and choice when the update fails', async () => {
    load(true, 5);
    server.use(http.put('*/api/v1/me/sharing', () => new HttpResponse(null, { status: 500 })));
    renderApp({ session: userSession, path: '/sharing' });
    fireEvent.click(await screen.findByTestId('sharing-toggle'));
    fireEvent.click(screen.getByTestId('sharing-confirm-off'));
    const dialog = await screen.findByTestId('sharing-off-confirmation');
    await waitFor(() => expect(screen.getByTestId('sharing-dialog-error')).toBeInTheDocument());
    expect(dialog).toBeInTheDocument();
    expect(screen.getByTestId('sharing-confirm-off')).toBeEnabled();
    expect(screen.getByTestId('sharing-toggle')).toBeChecked();
  });

  it('offers retry after a load failure', async () => {
    let requests = 0;
    server.use(
      http.get('*/api/v1/me/sharing', () => {
        requests += 1;
        return requests === 1
          ? new HttpResponse(null, { status: 500 })
          : HttpResponse.json(summary(false, 0));
      }),
    );
    renderApp({ session: userSession, path: '/sharing' });
    expect(await screen.findByTestId('sharing-error-state')).toBeInTheDocument();
    fireEvent.click(screen.getByTestId('sharing-error-retry'));
    expect(await screen.findByTestId('sharing-setting-card')).toBeInTheDocument();
  });

  it('shows forbidden state on 403', async () => {
    server.use(http.get('*/api/v1/me/sharing', () => new HttpResponse(null, { status: 403 })));
    renderApp({ session: userSession, path: '/sharing' });
    expect(await screen.findByTestId('sharing-forbidden')).toBeInTheDocument();
    fireEvent.click(screen.getByTestId('sharing-forbidden-home'));
    await waitFor(() => expect(screen.queryByTestId('sharing-page')).toBeNull());
  });
  it('keeps the previous count and offers retry after a refresh failure', async () => {
    let requests = 0;
    let fail = false;
    server.use(
      http.get('*/api/v1/me/sharing', () => {
        requests += 1;
        return fail
          ? new HttpResponse(null, { status: 500 })
          : HttpResponse.json(summary(true, 12));
      }),
    );
    renderApp({ session: userSession, path: '/sharing' });
    expect(await screen.findByTestId('sharing-shared-count')).toHaveTextContent('12');
    fail = true;
    document.dispatchEvent(new Event('visibilitychange'));
    await waitFor(() => expect(requests).toBeGreaterThan(1));
    expect(await screen.findByTestId('sharing-summary-retry')).toBeInTheDocument();
    expect(screen.getByTestId('sharing-shared-count')).toHaveTextContent('12');
    expect(screen.getByTestId('sharing-updated-at')).toHaveTextContent('Updated');
    fail = false;
    fireEvent.click(screen.getByTestId('sharing-summary-retry'));
    await waitFor(() => expect(screen.queryByTestId('sharing-summary-retry')).toBeNull());
  });

  it('shows an error for a malformed success payload', async () => {
    server.use(http.get('*/api/v1/me/sharing', () => HttpResponse.json(restEnvelope(null))));
    renderApp({ session: userSession, path: '/sharing' });
    expect(await screen.findByTestId('sharing-error-state')).toBeInTheDocument();
  });
  it('handles a successful load response without data', async () => {
    server.use(http.get('*/api/v1/me/sharing', () => HttpResponse.json(restEnvelope(undefined))));
    renderApp({ session: userSession, path: '/sharing' });
    expect(await screen.findByTestId('sharing-error-state')).toBeInTheDocument();
  });

  it('retains the choice when an update response lacks data', async () => {
    load(true, 5);
    server.use(http.put('*/api/v1/me/sharing', () => HttpResponse.json(restEnvelope(undefined))));
    renderApp({ session: userSession, path: '/sharing' });
    fireEvent.click(await screen.findByTestId('sharing-toggle'));
    fireEvent.click(screen.getByTestId('sharing-confirm-off'));
    expect(await screen.findByTestId('sharing-dialog-error')).toBeInTheDocument();
    expect(screen.getByTestId('sharing-off-confirmation')).toBeInTheDocument();
    expect(screen.getByTestId('sharing-confirm-off')).toBeEnabled();
    expect(screen.getByTestId('sharing-toggle')).toBeChecked();
  });

  it('does not refetch when the tab becomes hidden', async () => {
    let requests = 0;
    server.use(
      http.get('*/api/v1/me/sharing', () => {
        requests += 1;
        return HttpResponse.json(summary(false, 0));
      }),
    );
    renderApp({ session: userSession, path: '/sharing' });
    await screen.findByTestId('sharing-setting-card');
    const before = requests;
    Object.defineProperty(document, 'visibilityState', { configurable: true, value: 'hidden' });
    try {
      document.dispatchEvent(new Event('visibilitychange'));
      expect(requests).toBe(before);
    } finally {
      Object.defineProperty(document, 'visibilityState', { configurable: true, value: 'visible' });
    }
  });
  it('does not reuse the off-state zero count until the enabled summary refreshes', async () => {
    let reads = 0;
    server.use(
      http.get('*/api/v1/me/sharing', () => {
        reads += 1;
        if (reads === 1) return HttpResponse.json(summary(false, 0));
        if (reads === 2) return new HttpResponse(null, { status: 500 });
        return HttpResponse.json(summary(true, 7));
      }),
      http.put('*/api/v1/me/sharing', () => HttpResponse.json(choice(true))),
    );
    renderApp({ session: userSession, path: '/sharing' });
    fireEvent.click(await screen.findByTestId('sharing-toggle'));
    expect(await screen.findByTestId('sharing-summary-retry')).toBeInTheDocument();
    expect(screen.getByTestId('sharing-shared-count')).toHaveTextContent('—');
    expect(screen.queryByTestId('sharing-empty-state')).toBeNull();
    fireEvent.click(screen.getByTestId('sharing-summary-retry'));
    await waitFor(() => expect(screen.getByTestId('sharing-shared-count')).toHaveTextContent('7'));
  });

  it('keeps focus in the confirmation dialog while the disable request is pending', async () => {
    let release = () => {};
    const pending = new Promise<void>((resolve) => {
      release = resolve;
    });
    load(true, 5);
    server.use(
      http.put('*/api/v1/me/sharing', async () => {
        await pending;
        return HttpResponse.json(choice(false));
      }),
    );
    renderApp({ session: userSession, path: '/sharing' });
    fireEvent.click(await screen.findByTestId('sharing-toggle'));
    fireEvent.click(screen.getByTestId('sharing-confirm-off'));
    const dialog = screen.getByTestId('sharing-off-confirmation');
    await waitFor(() => expect(screen.getByTestId('sharing-confirm-off')).toBeDisabled());
    fireEvent.keyDown(document, { key: 'Tab' });
    expect(dialog).toHaveFocus();
    fireEvent.keyDown(document, { key: 'Escape' });
    expect(dialog).toBeInTheDocument();
    release();
    await waitFor(() => expect(screen.queryByTestId('sharing-off-confirmation')).toBeNull());
  });
  it('shows an update error beside the switch when enabling fails', async () => {
    load(false, 0);
    server.use(http.put('*/api/v1/me/sharing', () => new HttpResponse(null, { status: 500 })));
    renderApp({ session: userSession, path: '/sharing' });
    fireEvent.click(await screen.findByTestId('sharing-toggle'));
    expect(await screen.findByRole('alert')).toHaveTextContent(
      'Could not update your sharing choice.',
    );
    expect(screen.getByTestId('sharing-toggle')).not.toBeChecked();
  });

  it('closes the confirmation dialog with Escape before a request starts', async () => {
    load(true, 5);
    renderApp({ session: userSession, path: '/sharing' });
    fireEvent.click(await screen.findByTestId('sharing-toggle'));
    expect(screen.getByTestId('sharing-off-confirmation')).toBeInTheDocument();
    fireEvent.keyDown(document, { key: 'Escape' });
    expect(screen.queryByTestId('sharing-off-confirmation')).toBeNull();
    expect(screen.getByTestId('sharing-toggle')).toBeChecked();
  });
  it('offers a retry after the initial sharing request takes over ten seconds', async () => {
    let release = () => {};
    const pending = new Promise<void>((resolve) => {
      release = resolve;
    });
    let requests = 0;
    server.use(
      http.get('*/api/v1/me/sharing', async () => {
        requests += 1;
        if (requests === 1) await pending;
        return HttpResponse.json(summary(false, 0));
      }),
    );
    const start = Date.now();
    renderApp({ session: userSession, path: '/sharing' });
    expect(screen.getByTestId('sharing-loading-state')).toBeInTheDocument();
    const clock = vi.spyOn(Date, 'now').mockReturnValue(start + 11_000);
    try {
      expect(
        await screen.findByTestId('sharing-error-state', {}, { timeout: 2_500 }),
      ).toBeInTheDocument();
    } finally {
      clock.mockRestore();
    }
    fireEvent.click(screen.getByTestId('sharing-error-retry'));
    expect(await screen.findByTestId('sharing-setting-card')).toBeInTheDocument();
    release();
  });
  it('shows elapsed minutes when a sharing summary becomes stale', async () => {
    load(true, 12);
    const start = Date.now();
    renderApp({ session: userSession, path: '/sharing' });
    expect(await screen.findByTestId('sharing-shared-count')).toHaveTextContent('12');
    const clock = vi.spyOn(Date, 'now').mockReturnValue(start + 61_000);
    try {
      expect(
        await screen.findByTestId('sharing-updated-at', {}, { timeout: 2_500 }),
      ).toHaveTextContent('1 minute ago');
    } finally {
      clock.mockRestore();
    }
  });
});
