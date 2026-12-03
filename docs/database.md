# Database

Schema migrations live in `backend/migrations` and run through
`xflickr migrate`. This page records operational database practice that is not
already covered by a feature document.

## Index inventory

Live scan counts below come from the production audit of `pg_stat_user_indexes`
on 2026-11-09, covering statistics accumulated since 2026-11-02 (about seven
days). Index statistics reset on `pg_stat_reset` and after crash recovery; treat
any count as relative to the window since the last reset. Partition child names
follow the column list (`photos_pNN_…`); normally create or drop indexes through
the partitioned parent so every child follows. The fixed observations hash
partitions are an exception: PostgreSQL does not support concurrent index
creation on a partitioned parent, so lookup indexes are built on the leaf
partitions individually. The existing p00 index is from the first rollout
slice; this ticket adds the remaining p01 through p15 indexes.

Sizes are approximate per partition × 16 partitions unless noted.
The observations lookup index is pending deployment and has no production size
or scan data yet; measure it after rollout.

Favorites write at most `catalog.write_batch_size` rows per person and chunk
(default 500, maximum 500). Each chunk sends two set-based statements in one
pgx batch: insert missing rows and update only changed rows. This keeps a
no-change favorite from waiting on a row lock. `seen_at` is refreshed on every
sighting so full-scan reconciliation does not remove a present favorite.
The observation insert uses the same configured chunk limit, and committed IDs
may be skipped by the bounded process cache described in
[crawl-observations.md](crawl-observations.md).

| Index | Table | Size (approx.) | Scans (2026-11-02..09) | Queries that use it | Decision |
| --- | --- | --- | --- | --- | --- |
| `photos_pkey` | photos | PK | n/a | lookups by `id` (`photos.go`, downloads) | keep (primary key) |
| `photos_last_update_idx` | photos | ~54 MB × 16 | 0 | none match a global `last_update` predicate; `reads.go` lists by `owner_nsid` then orders by `last_update` | **drop** (JOOXF-371) |
| `photos_owner_nsid_idx` | photos | ~27 MB × 16 | 3 | redundant leading prefix of `photos_owner_last_seen_idx` and `photos_sizes_pending_idx` | **drop** (JOOXF-371) |
| `photos_owner_last_seen_idx` | photos | ~82 MB × 16 | 0 | `engine.go` tombstone by `owner_nsid` + `last_seen_at`; JOOXF-345 `RepairZeroCheckpoints` `MAX(last_seen_at) WHERE owner_nsid` | keep (needed by JOOXF-345) |
| `photos_sizes_pending_idx` | photos | ~127 MB × 16 (as `owner_nsid, uploaded_at, id`) | heavy | `photolane.sql` pending-size selection | keep |
| `photos_sizes_status_idx` | photos | small | used | `ops/store.go` counts by `sizes_status` | keep |
| `favorites_pkey` | favorites | PK | n/a | upsert / delete by `(person_nsid, photo_id)` | keep (primary key) |
| `favorites_page_idx` | favorites | ~150–240 MB × 16 | 0 | `favorites.go` page by `person_nsid, fave_date, photo_id`; JOOXF-345 `MAX(fave_date) WHERE person_nsid` | keep (needed by JOOXF-345 + catalog reads) |
| `favorites_active_person_seen_idx` | favorites | partial | used by reconcile | periodic reconcile active rows by `person_nsid, seen_at` | keep |
| `observations_pkey` | observations | ~2.1 GB of ~4.3 GB total | n/a | observation upserts (one set-based `unnest` statement per kind and 500-id chunk, JOOXF-524) / visibility joins by PK | keep (primary key) |
| `observations_p00_kind_record_idx` | `observations_p00` only | not measured | not measured | sharing visibility lookup by `(record_kind, record_id)`, returning `user_id, flickr_account_id` | keep (JOOXF-398 first slice) |
| `observations_pNN_record_lookup_idx` × 15 | `observations_p01` through `observations_p15` | not measured | pending deployment | `sharing/app/filter.go` direct and public photo visibility lookups | keep (JOOXF-171) |
| `album_photos_pkey` | album_photos | PK | n/a | membership by `(album_id, photo_id)` | keep (primary key) |
| `album_photos_order_idx` | album_photos | | used | `albums.go` / `reads.go` order by `position, photo_id` | keep |
| `people_pkey` | people | PK | n/a | nsid lookups | keep (primary key) |
| `groups_pkey` | groups | PK | n/a | nsid lookups | keep (primary key) |
| `albums_pkey` / `albums_owner_updated_idx` | albums | | used | `albums.go` list by `owner_nsid, updated_at, id` | keep |
| `galleries_pkey` / `galleries_owner_updated_idx` | galleries | | used | gallery list by owner | keep |
| `person_groups_pkey` | person_groups | PK | n/a | membership pairs | keep (primary key) |
| `crawl_interests_pkey` | crawl_interests | PK | n/a | per-user person rows | keep (primary key) |
| `crawl_interests_person_nsid_idx` | crawl_interests | | used | `interests.go` by `person_nsid` | keep |
| `crawl_interests_paused_idx` | crawl_interests | partial | used | pause checks / enqueue filters | keep |
| `crawl_interests_selected_idx` / `_starred_idx` / `_depth_idx` | crawl_interests | | used | `photolane.sql` ranking streams | keep |
| `work_items_active_created_at_idx` | work_items | partial | pending deployment | existing AdminQueue active backlog minimum created_at | keep (JOOXF-496 slice 1) |
| `work_items_pending_due_idx` | work_items | partial UTC expression btree | pending deployment | bounded existence check for a keyed pending item whose due time has passed; UTC expression keeps scheduler plans on their selective index | keep (JOOXF-496) |
| `work_items_pending_created_at_idx` | work_items | partial | pending deployment | oldest pending work item | keep (JOOXF-496) |
| `river_job_available_queue_created_idx` | river_job | partial | pending deployment | oldest available job per River queue | keep (JOOXF-496) |
| `river_job_recent_completed_idx` | river_job | partial | pending deployment | reconcile completion buckets for the last two minutes | keep (JOOXF-496) |
| `work_items_failed_lease_expired_idx` | work_items | partial | not in audit window | Reclaim self-heal for lease-expired failures ordered by `updated_at, id` | keep (JOOXF-386) |
| `river_job_active_work_item_idx` | river_job | partial expression | not in audit window | Reclaim's live-job lookup by work item ID | keep (JOOXF-386) |
| `work_items_active_key_count_idx` | work_items | partial | not in audit window | bounded active count by key | keep (JOOXF-386) |
| `work_items_active_worker_count_idx` | work_items | partial | not in audit window | bounded active count by worker queue | keep (JOOXF-386) |
| `work_items_pending_keyless_due_idx` | work_items | partial | not in audit window | keyless pending warning by due time | keep (JOOXF-386) |

Existing `work_items` and River indexes are owned by JOOXF-370 and are out of
scope for the index-drop audit above.

## Observation record lookup indexes (JOOXF-398 and JOOXF-171)

The first slice adds the independent btree index
`observations_p00_kind_record_idx` on
`observations_p00 (record_kind, record_id) INCLUDE (user_id,
flickr_account_id)`. A lookup that supplies both `record_kind` and `record_id`
can prune to the matching hash partition and use a child index on each fixed
partition. `observations_p00_kind_record_idx` covers `p00`; this ticket adds
`observations_pNN_record_lookup_idx` to `p01` through `p15`. There is no parent
index. Parent attachment and plan evidence on a fixture with at least two
million observations remain outstanding follow-ups for JOOXF-398.

The migrations use `CREATE INDEX CONCURRENTLY` and do not rewrite the table.
Build duration, read/write I/O and final sizes have not been measured on
production; do not estimate them from a worktree fixture. Before rollout,
measure these on a representative copy and update the rollout forecast.
`lock_timeout = '2s'` on the p00 migration limits time waiting to acquire a
lock; it does not bound index-build duration or waits for older transactions.

Before retrying an interrupted build, inspect only the named index:

```sql
SELECT c.oid::regclass, i.indisvalid, i.indisready, pg_get_indexdef(c.oid)
FROM pg_class c JOIN pg_index i ON i.indexrelid = c.oid
WHERE c.oid = to_regclass('public.observations_p00_kind_record_idx')
   OR c.relname ~ '^observations_p(0[1-9]|1[0-5])_record_lookup_idx$';
```

If the query returns `indisvalid = false`, remove that invalid child index
concurrently and rerun the migration. For example:

```sql
DROP INDEX CONCURRENTLY IF EXISTS public.observations_p01_record_lookup_idx;
```

Do not drop a valid index. If the catalog definition differs from the intended
index, stop and handle it as schema drift. `IF NOT EXISTS` does not repair an
invalid concurrent-build remnant.

The plan check for the visibility lookup is:

```sql
EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON)
SELECT user_id, flickr_account_id
FROM observations
WHERE record_kind = 'photo' AND record_id = $1;
```

The number of observers for one record has no schema-level cap. This is a
selective key lookup, not a hard bound on returned rows. Do not add an
unbounded `COUNT(*)` or scan to a request path, and do not report new row
counts. Counts in the ticket context (29M observations/photos, 33M favorites,
and 370k work items) are estimates, not verified measurements; no `river_job`
count is available.

## Scheduler plan backlog count

JOOXF-385 adds the partial index
`work_items_pending_plan_backlog_idx` on `(key_id, worker_type, user_id,
not_before)` for pending rows. The scheduler probes each plan's users and
counts at most the queue limit, so an empty plan does not walk another plan's
backlog. The index does not rewrite the table.

On the Dev Workspaces VM worktree database, the integration test generated
400,000 pending sync rows for the pro plan and left the free plan empty while
measuring `EXPLAIN (ANALYZE, BUFFERS)`:

| Query | Execution | Shared buffers | `work_items` Seq Scan |
| --- | ---: | ---: | --- |
| Previous unbounded group count | 221.90 ms | 13,374 | Yes |
| Bounded per-plan count | 0.23 ms | 16 | No |

The new partial index occupied 15,843,328 bytes with that 400,000-row fixture.
The test then added a low-score free-plan row after the pro backlog and
verified that `SplitShare` allocated it, with the remaining 99 slots assigned
to pro. The fixture runs inside a transaction and is rolled back.

After deployment, remeasure on production with `db-report` and a 40-second
`pg_stat_activity` sample; these worktree figures do not establish production
runtime behavior.

Foreign-key note: after dropping `photos_owner_nsid_idx`, deletes of `people`
still have a supporting index because `photos_owner_last_seen_idx` leads with
`owner_nsid`. Never drop a unique constraint, primary key, or the only index
whose leading column matches an FK without checking `pg_constraint`.

## Periodic index review

Run at least seven days after any statistics reset (or after a major release
that changes query shapes):

```sql
WITH idx AS (
    SELECT s.indexrelid,
           coalesce(p.inhparent, s.indexrelid) AS root,
           s.idx_scan,
           pg_relation_size(s.indexrelid) AS bytes
    FROM pg_stat_user_indexes s
    LEFT JOIN pg_inherits p ON p.inhrelid = s.indexrelid
    WHERE s.schemaname = 'public'
)
SELECT root::regclass AS index_name,
       count(*) AS partitions,
       sum(idx_scan) AS scans,
       pg_size_pretty(sum(bytes)) AS size
FROM idx
GROUP BY root
ORDER BY sum(bytes) DESC, sum(idx_scan) ASC;
```

Scan counts are summed over the partitions of each parent index: a partition
with zero scans does not make the parent unused while other partitions use it.
Only a parent whose total is zero is a drop candidate. Before dropping, run the
migration when no long transaction is open: `DROP INDEX` on a partitioned index
needs an exclusive lock and the migration sets `lock_timeout` so it fails fast
and can be repeated.

For each large index with zero or near-zero `idx_scan`, grep
`backend/internal` (including sqlc `*.sql`) for predicates that match the
index columns, check in-flight PRs that may need it, and only then open a
ticket to drop it with a reversible migration.

## Database layout and partitioning

Live size snapshot (owner audit, 2026-11-09, database `xflickr`):

| Table | Approx size | Rows | Partitioning today |
|---|---:|---:|---|
| photos | 62 GB (56 GB heap + 5.9 GB indexes) | 27.7M | `HASH (id)` × 16 |
| favorites | 7.7 GB (5.6 GB indexes) | 30M | `HASH (person_nsid)` × 16 |
| observations | 4.3 GB | — | `HASH (record_id)` × 16 |
| album_photos | — | — | `HASH (photo_id)` × 16 |
| api_call_log | ~500 MB | — | `RANGE (called_at)` daily |

Synthetic measurement dataset (worktree only):
`docker/scripts/synthetic-catalog.sh` builds 100,000 owners, 3,000,000 photos
and 3,000,000 favorites, plus comparison tables `photos_by_owner`
(`HASH (owner_nsid)` × 16) and `favorites_by_person`. Keep it out of CI.
Recreate the worktree database afterwards with
`python3 docker/scripts/worktree_env.py jooxf372`.

## Partitioning

### Hottest queries (from code)

| Query | File | Filter | Partitions touched today |
|---|---|---|---:|
| Photo lane candidate join | `catalog/adapters/postgres/photolane.sql` | `photos.owner_nsid = ranked.person_nsid` | 16 (`HASH (id)`) |
| List person photos | `catalog/adapters/postgres/reads.go` (~148) | `photos.owner_nsid = $2` | 16 |
| Person photo counts | `reads.go` (~77, ~124) | `photos.owner_nsid = people.nsid` | 16 |
| Get photo by id | `reads.go` (~347), `photos.go` (~28), `photo_facets.go` | `photos.id = $1` | 1 |
| List favorites | `favorites.go` (~57–62) | `favorites.person_nsid = $1` | 1 (already `HASH (person_nsid)`) |
| Album primary / album photos | `reads.go` (~246, ~316, ~325) | `photos.id = …` | 1 per id lookup |

Favorites are already partitioned by the hot filter column. The open question
is therefore almost entirely about `photos` (and secondarily `observations` /
`album_photos`, which are not owner-filtered the same way).

### Measured comparison (synthetic 3M)

Script: `docker/scripts/synthetic-catalog.sh` then
`docker/scripts/measure-partitions.sql`. `ANALYZE` ran before EXPLAIN
(ANALYZE, BUFFERS). Three timed runs on worktree `xflickr_wtjooxf372`
(2026-11-09). p50 is the median execution time; p95 is the max of the three
samples (cold run 1 still dominated by shared reads).

| Query | Layout | Partitions | p50 / p95 exec (ms) | Warm buffers (hit/read) | Notes |
|---|---|---:|---:|---|---|
| owner list LIMIT 50 | `HASH (id)` | 16 | 1.98 / 208.2 | 84 / 0 | Append over 16 children |
| owner list LIMIT 50 | `HASH (owner_nsid)` | 1 | 0.62 / 11.0 | 33 / 0 | Prunes to one child |
| id lookup | `HASH (id)` | 1 | 0.10 / 16.3 | 7 / 0 | Current PK `(id)` |
| id lookup | `HASH (owner_nsid)` id alone | 16 | 294 / 82504 | 19081 / 0 | No prune; scans all children |
| id+owner lookup | `HASH (owner_nsid)` | 1 | 0.06 / 0.11 | 4 / 0 | Needs both columns |
| favorites by person | `HASH (person_nsid)` | 1 | 0.67 / 11.2 | 33 / 0 | Already optimal (current) |
| favorites by person | comparison copy | 1 | 0.32 / 6.8 | 33 / 0 | Same key as production |

Warm owner-list latency improves about 3× with `HASH (owner_nsid)` (1.98 ms →
0.62 ms) and cold I/O improves more (~208 ms → ~11 ms). The id-alone lookup
on the owner-hashed table is the regressor: warm ~294 ms and cold ~82 s versus
~0.1 ms on today's `HASH (id)`.

Comparison copy wall time (CREATE partitions + PK/indexes +
`INSERT SELECT` for 3M photos and 3M favorites): **145 seconds** on this
worktree host.

### Primary keys and foreign keys under `HASH (owner_nsid)`

PostgreSQL requires every unique index on a partitioned table to include the
partition key. Moving photos to `HASH (owner_nsid)` forces
`PRIMARY KEY (owner_nsid, id)`. There is then no table-level `UNIQUE (id)`, so
every foreign key that today references `photos (id)` stops compiling:

- `album_photos.photo_id`
- `albums.primary_photo_id`
- `assets.photo_id`
- `download_items.photo_id`
- `favorites.photo_id`
- `galleries.primary_photo_id`
- `gallery_photos.photo_id`
- `group_pool_photos.photo_id`
- `photo_comments.photo_id`
- `photo_contexts.photo_id`
- `photo_enrichments.photo_id`
- `photo_exif.photo_id`
- `photo_facet_status.photo_id`
- `photo_facet_progress.photo_id`
- `photo_favorites.photo_id`
- `photo_info.photo_id`

Serving those relationships after a repartition would need one of:

1. denormalise `owner_nsid` into every child table and change each FK to
   `(owner_nsid, photo_id)`, or
2. keep a global non-partitioned id map (`photo_id → owner_nsid`) and join it
   on every id lookup, or
3. abandon declarative FKs and enforce in application code.

Id-only readers today (`photos.go`, `photo_facets.go`, catalog
`GET /photos/{id}`, download writers, enrichment writers) would all need the
owner alongside the id, or an extra map lookup.

### Migration cost for the live ~79 GB database

Online strategy (if ever approved):

1. Create `photos_new` partitioned by `HASH (owner_nsid)` with
   `PRIMARY KEY (owner_nsid, id)` and the same secondary indexes.
2. Batched copy by owner ranges (or by hash remainder) with dual-write or a
   trigger / logical replication stream so new upserts land in both tables.
3. Cut over with a short lock: rename, recreate FKs (or switch to the chosen
   FK strategy), refresh sequences.
4. Rollback: keep the old table until the first full vacuum after cutover
   proves stable.

Disk: roughly another 62 GB for photos plus indexes during dual residency
(about 70+ GB headroom), then drop the old table. Duration from the synthetic
145 s comparison copy: row-count scale alone (27.7M / 3M ≈ 9.2×) suggests
about 10–20 minutes for a photos-sized heap+index copy if density matched the
synthetic rows; live photos are ~2 KB/row and 62 GB on disk, so a realistic
online backfill is **hours**, not minutes, once dual-write catch-up and FK
rebuild are included. Risks: FK redesign mistakes, dual-write drift,
long-running autovacuum debt after cutover, and every id-only code path
silently probing 16 partitions if owner is omitted.

### Recommendation

**LATER for photos/favorites repartition.** Favorites already use
`HASH (person_nsid)`. Photos owner queries would benefit from
`HASH (owner_nsid)`, but the FK and id-lookup redesign is a multi-ticket
migration with large dual-disk cost; do not start it in the same release as
cheaper wins (retention, unused indexes, work_items bloat).

**GO for api_call_log retention** (implemented in this ticket). Daily
`RANGE` partitions already exist; dropping expired children with
`DETACH PARTITION … CONCURRENTLY` then `DROP TABLE` frees space without
locking writers, and rollups keep hourly aggregates.

Ticket plan if photos repartition is reopened:

1. Design FK strategy (denormalise owner vs global map) and list every id-only
   reader.
2. Prototype dual-write on a worktree copy of production-shaped data.
3. Online backfill + cutover runbook with measured disk and duration.
4. Application changes for id+owner reads, then cutover.

## api_call_log retention

Settings (admin registry, not user-overridable):

| Key | Default | Bounds |
|---|---:|---|
| `maintenance.api_call_log_retention_days` | 30 | 7–365 |
| `maintenance.api_call_log_dry_run` | false | boolean |

Behaviour:

- Quota partition maintenance still creates the retention window and the
  7-day future horizon idempotently (`quota/adapters/postgres` create-only).
- A separate `platform/maintenance` job runs hourly (same interval as the
  existing maintainer), takes a cluster-wide `pg_try_advisory_lock`, selects
  at most one daily partition whose upper bound is at or before the cutoff
  (`today - retention_days`), rolls that day into `api_call_rollup`, then
  `ALTER TABLE api_call_log DETACH PARTITION … CONCURRENTLY` and
  `DROP TABLE`. Dry-run only logs.
- Failures are logged and never stop the next tick. Contending roles skip the
  tick when the lock is held.

See also [observability](observability.md) for call-log telemetry and
[ops monitoring](ops-monitoring.md) for health counters that read the log.

## work_items (JOOXF-370)

Pending dispatch order uses the `score` column as a **time-invariant sort
key**. Because the historical priority formula was linear in age, ordering by
`base - wAge * epoch(created_at) / 60` matches ordering by the minutes-aware
score at any shared "now". The absolute value is not a minutes-aware score.

Scores are written once at insert (and on reopen), and recomputed when an input
changes: star/select (`RescorePerson`), plan weight, depth/direct flags, or
admin score weights. A stored weights fingerprint (including a digest of plan
weights) triggers one set-based `UPDATE ... FROM (SELECT ... LIMIT n)` pass in
bounded batches, selecting only rows whose computed score differs. A bounded,
expiry-indexed pass removes direct-action bonuses after `selected_until` passes;
enqueue and rescore use the same expiry rule. There is no per-tick aging rewrite
and `score_updated_at` is unused.

`fillfactor=70` and tightened per-table autovacuum settings favour HOT updates
on state/lease transitions. The pending score index still includes `score` and
`not_before`, so state transitions that also touch indexed columns remain
non-HOT; measure with the synthetic steady-state test.

Existing heap and index bloat is cleared with the lead-only runbook
[rebuild-work-items.md](runbooks/rebuild-work-items.md). Never rewrite
`work_items` inside a migration.

JOOXF-386 uses `work_items_failed_lease_expired_idx` on `(updated_at, id)` for
rows with both `state='failed'` and `last_error='lease expired'`. Other failed
errors are absent from this index. Reclaim first selects at most
`queue.reclaim_batch_size` expired lease candidates through
the existing `work_items_ready_lease_idx`, then checks those candidates for a
live River job. A persistent `(lease_expires_at, id)` cursor advances past live
jobs, so they cannot hold up later candidates. The same admin setting bounds
self-heal failures per tick (default 100) and is reloaded on every pump tick.

Keyless owner assignment is also bounded by this setting. It walks
`work_items_pending_keyless_idx` in ID order and persists a cursor, including
when an owner has no active Flickr account, so those rows do not starve later
eligible work. The pump bounds inflight counts at configured ready caps, reads
global node/queue counts once per tick, and reads one count per active key. The
active worker partial index also serves the node count; the active key partial
index serves per-key counts.

`river_job_active_work_item_idx` supports the bounded candidate check that
leaves a work item alone while a live River job owns it. The integration
`EXPLAIN ANALYZE` fixture contains 400,000 work items, 100,000 failed rows with
ineligible errors, 10,000 expired leases with live River jobs, and about
110,000 active River jobs total. It asserts the self-heal, lease, node-count,
and keyless selectors use their partial indexes; candidate rows, River lookups,
and shared-buffer touches stay within the tested batch bounds. The recorded
pump and maintenance plans also fail on a `work_items` sequential scan. The
backlog integration test checks that a 250-row ready and failed backlog drains
in batches of 100.

The new indexes use `CREATE INDEX CONCURRENTLY` and `DROP INDEX CONCURRENTLY`
in migrations marked `NO TRANSACTION`, so index builds do not block table
writes. A failed concurrent build can leave an invalid index, which makes a
later `CREATE INDEX CONCURRENTLY IF NOT EXISTS` skip rebuilding it. Before
retrying a failed migration, inspect only the affected index:

```sql
SELECT indexrelid::regclass, indisvalid
FROM pg_index
WHERE indexrelid = to_regclass('public.<index_name>');
```

If `indisvalid` is false, remove the remnant with
`DROP INDEX CONCURRENTLY IF EXISTS public.<index_name>`, then rerun the
migration. Do not drop a valid index as part of this recovery.

During an authorized deployment, record the `work_items.seq_scan` delta in
`pg_stat_user_tables` over a two-minute window immediately before the migration,
then repeat the same measurement after the migration is deployed and the
scheduler is running. Compare the two deltas and record both values on
JOOXF-386. Worktree plans do not establish production behavior; no production
measurement or deployment was performed for this PR.

## river_job (JOOXF-370)

A partial expression index on `(args->>'kind')` for active states supports
health and metrics lookups. Completed and discarded retention default to 24h
and 168h (`queue.completed_retention`, `queue.discarded_retention`) and feed
River's cleaner. Autovacuum for `river_job` uses the same tight scale factor
as `work_items`.

## people upserts (JOOXF-370)

People writes sort each batch by `nsid`. `EnsurePeople` inserts missing rows
with `ON CONFLICT DO NOTHING`; `RefreshChangedPeople` locks and updates only
changed rows with `FOR NO KEY UPDATE` in NSID order, compatible with foreign-key
key-share locks. It advances `last_seen_at` at most once per hour per person.

## Photo upsert write amplification (JOOXF-415)

`UpsertPhotos` used `INSERT ... ON CONFLICT DO UPDATE`. A conflicting row is locked and, because
`last_seen_at` always changed, rewritten on every crawl, and `last_seen_at` is indexed, so none of
those updates could be HOT. Production showed 52.5M photo UPDATEs against 64.9M INSERTs with zero HOT.

It now follows the same two-statement pattern as people and favorites:

1. `INSERT ... ON CONFLICT (id) DO NOTHING`, rows ordered by `id`.
2. An `UPDATE ... WHERE id = $1 AND (...)` that touches a row only when `last_update` or
   `content_hash` differ, `tombstoned_at` changed, or `last_seen_at` is more than one hour old.

Rows are sorted by id (the last payload of a duplicate id wins) so concurrent writers lock in the same
order. A re-crawl never rewrites the sizes columns; `SetSizes` owns them.

Measured on the worktree database (`photos_upsert_integration_test.go`): upserting the same 1,000
photos twice leaves every row's `xmin`/`ctid` unchanged (the old statement rewrote all 1,000); changed,
tombstoned and stale rows are updated; two writers with overlapping reversed batches do not deadlock;
the UPDATE plan is an Index Scan on the partition primary key without a Seq Scan. WAL and `n_tup_upd`
on production must be re-measured after deploy (not measured here).

A full owner reconciliation has a stricter presence rule than ordinary crawling:
`reconcileTx.Complete` treats `last_seen_at < scan_checkpoint` as missing. A
photo seen during that scan must therefore have `last_seen_at` advanced to the
checkpoint even if its content is unchanged and the previous timestamp is less
than one hour old. The crawl page confirms only its present owner photo IDs
late in the same transaction. Ordinary re-crawls retain the one-hour no-op
rule. Favorites still refresh `seen_at` on every sighting because the same
checkpoint rule determines removed relationships.

Reproducible worktree measurement (`XFLICKR_INTEGRATION_TEST=1
XFLICKR_MEASURE_TEST=1 go test -p 1 ./internal/catalog/adapters/postgres
-run '^TestMeasurePhotos100k$' -v -count=1 -timeout 20m`), using 100,000
already stored, unchanged photos:

| Phase | `n_tup_upd` delta | WAL bytes | Measured operation |
| --- | ---: | ---: | --- |
| Legacy-like unconditional refresh | 100,000 | 111,953,328 | One bulk `UPDATE` to model the old repeated row rewrite |
| Ordinary re-crawl with current writer | 0 | 418,272 | 200 batches of 500 photos; 200,000 SQL statements in 200 client calls |
| Full reconciliation confirmation | 100,000 | 106,686,800 | Confirm present photos against the scan checkpoint |

These are measurements on `wt_jooxf_527`, not a production benchmark. The
baseline models the old row rewrite but is not the old per-row upsert; wall
clock times are therefore not directly comparable. WAL is read from a
server-wide LSN and can include other local activity. A full reconciliation
still writes present rows when their timestamp predates the checkpoint; that
cost is necessary for correct missing-item detection with this schema.

## Maintained queue counters (JOOXF-496)

`work_item_counters` stores totals, keyless pending totals and credential-failure totals by user, state,
person/sizes lane and one of 64 ID shards. `river_job_counters` stores totals
and photo-size totals by queue, state and shard. Statement-level triggers apply
only the changed rows; they keep independent state transitions additive and
reduce contention between jobs. `river_job_completion_buckets` records completed
jobs by second and shard for the last-minute metric. That metric has up to one
second of boundary rounding. Reconciliation fills missing recent buckets and
prunes buckets older than two minutes.

The scheduler reconciles both counter tables at startup and hourly after a
successful pass, retrying after one minute if a pass fails. It compares
each counter key against a consistent snapshot of the base table and applies
only the difference, so concurrent trigger updates are preserved. Any corrected
group is logged. A successful reconcile has **zero count drift** at its snapshot;
between runs, a failed trigger update can cause drift until the next run. A
counter trigger failure raises a PostgreSQL warning and leaves the base state
change intact. Monitor reconciliation errors and drift warnings.

`queue_counter_state.initialized` guards health, queue and River metrics reads.
On an empty database it starts true. On a database with existing work items or
River jobs it starts false, and becomes true only after a successful initial
reconcile. Readers report an explicit error until then; they cannot silently
display a false zero. Production backfill and deployment on `.12` are excluded
from this ticket and require a separate rollout decision.

The isolated `wt_jooxf_496` PostgreSQL fixture inserted 400,000 work items in
mixed states and 100,000 River jobs. `EXPLAIN` of the actual health, user/admin
queue, publisher and River metrics SQL showed **no sequential scan** on
`work_items` or `river_job`. State/lane totals read only the small counters.
Oldest-age reads used partial indexes. Keyless-pending reads use a counter.
The idle-reason check asks whether any keyed pending item is due, using a
partial btree and an ordered `LIMIT 1` rather than counting every future item. This keeps
the warning's meaning while bounding its request-time read.
These are development fixture plans, not production latency measurements.

Run the large plan tests separately after migrating an isolated database:

```sh
cd backend
XFLICKR_INTEGRATION_TEST=1 go test -count=1 \
  ./internal/schedule/adapters/queuepostgres \
  ./internal/platform/ops/adapters/postgres \
  ./internal/platform/metrics/adapters/river \
  ./internal/schedule/adapters/postgres
```

## Work-item read and write churn (JOOXF-416)

The work-item counter key now includes `kind`. Crawl status facets sum those
counter rows instead of grouping the full `work_items` table. Lane status also
uses counters, then checks the paused interests through the partial active
`(user_id, subject_key)` index. The completed-per-hour quota read uses a
partial `(updated_at) INCLUDE (kind)` index on `state='done'`.

The kind-counter migration takes a write lock on `work_items` while it
backfills the counter rows and replaces the trigger. Schedule a production
rollout separately and measure its lock window on production-sized data.
No production migration was run for this ticket.

On the isolated `wt_jooxf_416` fixture with 400,000 work items, the previous
crawl facet query scanned 12,054 shared blocks in about 121 ms; the counter
query touched 11 blocks in about 1.5 ms. The previous lane query probed
360,000 work items and touched 731,106 blocks in about 818 ms; the new query
touched 91 blocks in about 1.2 ms. The previous completed-per-hour query
scanned 12,049 blocks in about 75 ms; the partial index query touched 126
blocks in about 14 ms with zero heap fetches. The relevant new plans had no
sequential scan on `work_items`. These are warm development-fixture readings,
not production latency guarantees.

The pump, reclaim and rescore plan regression executes their bounded SQL
statements on a 400,000-work-item and 100,000-River-job fixture. The
`pg_stat_xact_user_tables.seq_scan` delta for `work_items` across those
statements was **0 in each of three repeated ticks**, below the ticket's
combined budget of two per minute. This replays the constituent SQL statements
in a test transaction, not a live scheduler minute with concurrent traffic.
The same fixture then ran actual `Pump`, `Reclaim` and `RescorePendingBatch`
calls for three ticks using nested transactions: their combined work-item
`seq_scan` deltas were **0, 0, 0**, and `idx_scan` deltas were **521, 517,
517**. This covers the active scheduler path while keeping fixture changes
isolated; it still does not model concurrent production traffic.
The crawl cycle's actual `ScheduleNext` and `ScheduleContacts` calls, with a
connected account and 100 interests, recorded `seq_scan` deltas **0, 0, 0**
and `idx_scan` deltas **4, 3, 3** across three ticks on a 400,000-row
fixture. Thus the measured recurring scheduler and cycle statements together
produce zero work-item sequential scans per tick. The separate startup/hourly
reconciler adds one full scan when it runs, within the two-scans-per-minute
fixture budget even in a minute containing a reconcile pass.

The following inventory covers the work-item reads and writes in the request
and loop paths sampled on that fixture. Deltas use `pg_stat_xact_user_tables`
around the actual repository calls unless marked SQL replay. All listed
request calls had **zero** `work_items` sequential scans; frequency varies with
traffic, so their index-scan counts are per call, not per minute.

| Path | Calls measured | `work_items` seq / idx scans |
| --- | --- | --- |
| Scheduler loop | `Pump`, `Reclaim`, `RescorePendingBatch` over three ticks | 0 / 521, 0 / 517, 0 / 517 |
| Crawl cycle | `ScheduleNext`, `ScheduleContacts` over three ticks | 0 / 4, 0 / 3, 0 / 3 |
| Crawl status | facet and lane with no paused interests; lane with 100 paused interests | 0 / 0, 0 / 0, 0 / 100 |
| Crawl controls | star, select | 0 / 1 each |
| Crawl page | load, start, stamp, lock, duplicate/reopen enqueue, advance over three ticks | 0 / 9 each tick |
| Crawl stop | stop by user, stop by API key | 0 / 1 each |
| Crawl completion | defer, fail, finish, page finish | 0 / 1 each |
| Schedule request | duplicate enqueue, advance page | 0 / 1 each |
| Queue/status requests | user queue, admin queue, publish queue state | 0 / 0, 0 / 1, 0 / 0 |
| Health requests | five health query shapes, pending due/not due, full snapshot | 0 / 0–2 per query; 0 / 2 for snapshot |
| Quota and admin | completed/hour, requeue by ID, requeue all failed | 0 / 1 each |
| Startup/hourly maintenance | counter reconciliation, one pass | 1 / 0 |

The on-demand checkpoint repair command is outside the scheduler/request
minute. It uses bounded keyset batches and work-item lookups by the existing
dedupe key; its plan is covered by the checkpoint-repair integration test.
The fixture verifies sampled branches, not every possible traffic mix. The
one-scan reconciler plus zero-scan sampled recurring loops yields **one**
work-item sequential scan in a minute containing one reconciliation pass,
against the ticket budget of at most two. This is a fixture result and does
not assert a production rate without production observation.

| Statement group | `seq_scan` delta | `idx_scan` delta |
| --- | ---: | ---: |
| Reclaim expired lease selection | 0 | 1 |
| Pump node, key, worker and key+worker inflight (each) | 0 | 1 |
| Pump keyless probe and owner assignment (each) | 0 | 1 |
| Pump plan backlog | 0 | 2 |
| Pump pending claim | 0 | 1 |
| Pending rescore (500-item batch) | 0 | 503 |
| Expired-selection rescore | 0 | 2 |
| Request person rescore | 0 | 6 |
| Reclaim self-heal | 0 | 5 |

The startup/hourly counter reconciler intentionally checks the base table:
its 400,000-row fixture pass recorded `seq_scan=1`, `idx_scan=0`. It does not
run on each scheduler tick. A crawl lane plan with 100 paused interests touched
507 shared blocks and still did not sequentially scan `work_items`; that lookup
cost grows with the number of paused interests.
The crawl facet and lane request reads recorded `seq_scan=0, idx_scan=0`
without paused interests; with 100 paused interests, lane recorded
`seq_scan=0, idx_scan=100`. The completed-per-hour quota read recorded
`seq_scan=0, idx_scan=1` on the same 400,000-row fixture.
Admin requeue uses separate SQL for all failed work and explicit IDs, so a
generic parameter plan cannot hide the selective predicate behind an `OR`.
`work_items_failed_requeue_idx` is a partial `id` index for failed rows. On a
400,000-row fixture with 15,000 failed rows, both paths recorded
`seq_scan=0, idx_scan=1`; the all-failed path previously planned a full table
scan. Requeueing all failed work still updates every matching row by design.

Duplicate enqueue writes are skipped when priority, direct-action, star and
score inputs are unchanged. Score rescheduling also skips rows whose computed
score is unchanged. In a rolled-back transaction simulating 1,000 page
transitions (running → pending → ready → running, then duplicate enqueue),
`pg_stat_xact_user_tables` recorded 4,000 work-item updates with the old
enqueue and 3,000 with the new enqueue. The old run recorded 978 HOT updates;
the new run recorded zero because the removed no-op writes were HOT eligible
while the retained state changes affect indexed columns. This benchmark
measures write avoidance; it does not claim a higher HOT ratio or model a
complete Flickr crawl. The 1,000 duplicate enqueue integration test separately
asserts zero updates, then one update when priority actually increases.

## Active backlog age index (JOOXF-496 slice 1)

The existing `Store.AdminQueue` query is unchanged:

```sql
SELECT COALESCE(GREATEST(0, floor(extract(epoch FROM now()-min(created_at)))), 0)::bigint
FROM work_items
WHERE state IN ('pending', 'ready', 'running', 'waiting');
```

`work_items_active_created_at_idx` is a partial btree on `created_at` with
exactly that state predicate. This measures active backlog, not only pending
work. Empty backlog and future timestamps still return zero. JSON, permissions,
UI and counts are unchanged. The endpoint's `backlog_by_plan` and
`ready_queue_sizes` still use existing counts; this slice does not make the
whole endpoint bounded or complete the counters ticket.

Measured on dev-workspaces on 2026-11-12 in a fresh isolated PostgreSQL database:
400,000 work items distributed across all six states, inserted in a transaction
and rolled back after `ANALYZE` and `EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON)`.
The unchanged SQL used `Result -> Limit -> Index Only Scan` on
`work_items_active_created_at_idx`, returning one index row in one loop, with
no sequential scan on `work_items`. Execution took **0.195 ms**, with **4 shared
buffer hits and 0 shared reads** (one heap fetch). Planning took 0.936 ms with
137 shared hits and one shared read. These are fixture measurements, not a
production latency forecast or a hard I/O bound: MVCC visibility, dead tuples,
cache state and statistics affect physical reads.

Run the large fixture separately from the default fast suite:

```sh
cd backend
XFLICKR_INTEGRATION_TEST=1 XFLICKR_INDEX_PLAN_TEST=1 \
  go test -p 1 ./internal/schedule/adapters/queuepostgres \
  -run '^TestOldestActiveAgeIndexPlanIntegration$' -v -count=1
```

The migration builds and drops the index concurrently without a table rewrite.
Before retrying an interrupted build, inspect `pg_index.indisvalid` for this
index. Remove only an invalid remnant with `DROP INDEX CONCURRENTLY
work_items_active_created_at_idx` before retrying; do not hide it with
`IF NOT EXISTS` or drop a valid index. The isolated migration test verifies
validity, key and predicate, down preserving unrelated data/indexes, and reapply.
