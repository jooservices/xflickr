# Changelog

All notable changes to XFlickr are listed here. The format follows Keep a Changelog and the
project uses semantic versioning. Version 0.x releases are not feature complete.

## [0.1.2] - 2026-12-11

### Changed

- The number of crawl workers is a setting, `CRAWL_WORKERS` (default 6, accepted 1 to 64), instead of a
  constant of 4. On production 4 workers made 2,413 successful Flickr calls in the last full hour against
  a usable quota of 3,400, with no wait for quota, so 6 workers use the quota that was left. The quota
  governor stays the hard limit (JOOXF-534).

## [0.1.1] - 2026-12-09

Production fix for database load found while the crawl ran for the first time (JOOXF-532).

### Fixed

- Crawl page commits no longer run as SERIALIZABLE transactions. Concurrent workers writing the
  shared photo, observation and favorite indexes were cancelled with "could not serialize access"
  about 0.5 times per second on production (10,898 times in 6.4 hours), and each cancelled commit
  repeated up to 500 upserts. The commit already locks its work item, crawl interest and scan rows
  and writes photos in id order, so it now runs at READ COMMITTED. The unit of work still begins
  SERIALIZABLE by default, so accounts, settings, sync and identity writes are unchanged.
- An idle outbox poll commits its empty transaction instead of rolling it back. Two consumers polled
  every 100 ms, which counted as 20 aborted transactions per second and raised the PostgreSQL
  high-rollback-rate alert.

## [0.1.0] - 2026-12-09

First tagged release. It runs in production as one container image whose roles are chosen with
`XFLICKR_ROLES` (`api`, `crawl`, `scheduler`, `media`).

### Added

- Accounts and access: sign-in with an opaque `xf_session` cookie and a double-submit CSRF token,
  an administrator role, admin user management, and the user's own Flickr API keys, which are
  checked with `flickr.test.echo` and stored encrypted under a master key ring.
- Flickr client for Go with OAuth 1.0a, typed methods with contract fixtures, a fake Flickr
  server for tests, and a quota governor with hourly, per-second and burst limits per key.
- Crawl pipeline: persistent work queue and scheduler, discovery of contacts, photos, favorites,
  albums, galleries and groups, optional photo facets that skip completed versions and keep page
  progress, and on-demand confirmation of photo sizes with the connected account.
- Catalog and privacy: observations per user and account with per-page batched writes, an explicit
  sharing choice, and visibility rules on every read. Every readable photo returns an image link,
  built from its record when no sizes are stored.
- Downloads: album, contact and tray downloads fetch the originals, pack them into ZIP parts with a
  manifest and serve expiring links.
- Web application: library grid and photo viewer, contacts, albums, keys and quota, crawl status,
  downloads, sharing, profile and the first admin screens.
- Operations: call log, quota and queue counters, incidents, OpenObserve metrics and alerts, and
  Sentry error reporting that keeps the message of every logged error.

### Known limits

- Cloud sync providers, search with the AI index, Ollama enrichment, the public REST API with MCP
  server and the multi-node control plane are not complete and are not part of this release's use.
- Many web screens are partial: contact names are shown by identifier in some filters, and several
  admin and cluster pages show only their first slice.
- Photos stored before this release have no stored dimensions, so the grid uses a default ratio for
  them until they are crawled again.

[0.1.2]: https://github.com/jooservices/xflickr/releases/tag/v0.1.2
[0.1.1]: https://github.com/jooservices/xflickr/releases/tag/v0.1.1
[0.1.0]: https://github.com/jooservices/xflickr/releases/tag/v0.1.0
