import { fireEvent, screen, within } from '@testing-library/react';
import { http, HttpResponse } from 'msw/http';
import { describe, expect, it } from 'vitest';
import { adminSession, renderApp } from '../../../test/render';
import { server } from '../../../test/server';

const stats = (facetHours: unknown[]) => ({
  window: '24h',
  calls_per_hour: [],
  top_error_codes: [],
  latency_by_method: [],
  retries_by_facet: [],
  completed_per_hour: [],
  facet_hours: facetHours,
});

describe('admin call metrics', () => {
  it('shows facet calls, failures and not-found share and switches the window', async () => {
    let requested = '';
    server.use(
      http.get('*/admin/calls/stats', ({ request }) => {
        requested = new URL(request.url).searchParams.get('window') ?? '';
        return HttpResponse.json(
          stats([
            {
              hour: '2026-12-02T10:00:00Z',
              facet: 'photo_info',
              calls: 8,
              failures: 3,
              not_found_calls: 2,
              not_found_share: 0.25,
            },
          ]),
        );
      }),
    );
    renderApp({ session: adminSession, path: '/admin/metrics' });
    const table = await screen.findByTestId('admin-metrics-table');
    expect(table).toHaveTextContent('photo_info');
    expect(within(table).getByText('25%')).toBeInTheDocument();
    expect(requested).toBe('24h');
    fireEvent.change(screen.getByLabelText('Period'), { target: { value: '1h' } });
    await screen.findByTestId('admin-metrics-table');
    expect(requested).toBe('1h');
  });

  it('shows empty, error and forbidden states', async () => {
    server.use(http.get('*/admin/calls/stats', () => HttpResponse.json(stats([]))));
    const first = renderApp({ session: adminSession, path: '/admin/metrics' });
    expect(await screen.findByTestId('admin-metrics-empty')).toHaveTextContent('No calls');
    first.unmount();
    server.use(
      http.get('*/admin/calls/stats', () =>
        HttpResponse.json({ code: 'error', message: 'failed' }, { status: 500 }),
      ),
    );
    const second = renderApp({ session: adminSession, path: '/admin/metrics' });
    expect(await screen.findByTestId('admin-metrics-error')).toHaveTextContent(
      'could not be loaded',
    );
    second.unmount();
    server.use(
      http.get('*/admin/calls/stats', () =>
        HttpResponse.json({ code: 'forbidden', message: 'denied' }, { status: 403 }),
      ),
    );
    renderApp({ session: adminSession, path: '/admin/metrics' });
    expect(await screen.findByTestId('admin-metrics')).toBeInTheDocument();
  });
});
