import { http, HttpResponse } from 'msw/http';
import { crawlHandlers } from './crawl';
import { authenticationOptions, sessionCollectionEnvelope } from './rest';

export const handlers = [
  ...crawlHandlers,
  http.get('http://localhost/api/health', () =>
    HttpResponse.json({ status: 'ok', version: 'test' }),
  ),
  http.get('*/healthz', () => HttpResponse.json({ status: 'ok', version: 'test' })),
  http.get('*/api/v1/authentication-options', () => HttpResponse.json(authenticationOptions())),
  http.get('*/api/v1/me/sessions', () => HttpResponse.json(sessionCollectionEnvelope([]))),
  http.get('*/keys', () => HttpResponse.json([])),
  http.get('*/flickr-accounts', () => HttpResponse.json([])),
  http.get('*/admin/quota', () =>
    HttpResponse.json({
      usable_hourly_quota: 3400,
      keys: [
        {
          key_id: 1,
          label: 'K',
          node: 'n1',
          used: 10,
          limit: 100,
          configured_hourly_limit: 100,
          per_second_limit: 4,
          burst: 5,
          state: 'ok',
          trend: 'steady',
        },
      ],
    }),
  ),
  http.get('*/admin/incidents', () =>
    HttpResponse.json({ items: [], next_cursor: '', server_time: '2026-11-12T00:00:00Z' }),
  ),
  http.get('*/admin/calls/stats', () =>
    HttpResponse.json({
      window: '24h',
      calls_per_hour: [],
      top_error_codes: [],
      latency_by_method: [],
      retries_by_facet: [],
      facet_hours: [],
      completed_per_hour: [],
    }),
  ),
];
