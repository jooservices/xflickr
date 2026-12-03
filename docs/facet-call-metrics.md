# Facet call metrics

JOOXF-313 adds a read-only table at `/admin/metrics` for administrators. The
table uses `GET /admin/calls/stats?window=1h|24h` and shows one row for each
facet and UTC hour. The backend reads only the selected rolling interval from
the partitioned `api_call_log` table. Refresh fetches the same interval again.

The denominator counts records with a facet, a method and an actual Flickr
outcome (`success`, `failure` or `throttled`). `quota_wait` is excluded because
no Flickr request occurred. Failures include `failure` and `throttled`.
Not-found calls are failed requests with Flickr error code 1 or 2, except code
2 from `flickr.photos.getSizes`: that case means permission denied. The share
is not-found calls divided by actual calls; an empty period has no rows.
Flickr code 1 can also occur for a restricted photo, so this is an operational
diagnostic ratio rather than proof that every item is absent.

This slice does not implement the seven time-series charts, queue history,
captions or search metrics requested by JOOXF-180.
