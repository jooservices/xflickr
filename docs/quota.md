# Quota governor

The quota governor acquires a Redis-backed permit before a Flickr call. Each
API key has an atomic token bucket for its per-second rate and an hourly
rolling 60-minute ledger. Three sorted sets per key store interactive, person
and photo grants, scored by Redis grant time in milliseconds. Each member uses
the time plus a per-key sequence for uniqueness. At acquisition, grants at or
before `now - 3,600,000 ms` are removed; usage is the sum of the three set sizes.
Each granted lane set and the sequence expire after two hours.
The acquisition Lua script checks both limits and changes their state in one
Redis call. The Go adapter uses go-redis script SHA caching and fails closed
when Redis or the key budget provider is unavailable.

The PostgreSQL budget provider reads the current settings on every acquisition.
Its effective hourly grant ceiling is the smallest of the key's
`per_hour_limit`,
`usable_hourly_quota` (default 3,400), and a positive `daily_call_limit`.
`usable_hourly_quota` is global configuration applied independently to each key;
it does not pool capacity across keys and users cannot override it. A committed
setting change applies to the next acquisition without restarting a role. A
read error or invalid ceiling fails closed. Lowering the ceiling leaves existing
grants in the ledger; they continue counting until they expire from the rolling
60-minute window.

Administrators use the API quota page or `PUT /admin/quota/settings` with
`{"usable_hourly_quota":3200}` to change the global threshold (1–3,600).
`PUT /admin/quota/keys/{id}` accepts `per_hour_limit`, `per_second_limit`, and
`burst` (each 1–3,600) for a valid key. Both endpoints return 204 on success,
400 for invalid values, and the key endpoint returns 404 for a missing or
revoked key. `GET /admin/quota` returns the global threshold, each key's
configured limits, and `limit`, the effective hourly ceiling. Config changes
and their `audit_events` records commit atomically. The budget provider reads
PostgreSQL on each grant, so new calls use the new values without a restart.
Already granted calls remain counted in the rolling window.

The bucket refills at the key's per-second rate and never holds more tokens
than the key's burst. The defaults are a rate of 4 requests per second and a
stored-token burst of 5. A second guard permits at most the configured rate in
each Redis clock second, so burst 5 never grants a fifth request in a 4/s
second. Refills remain fractional; tokens left after the guard can be spent
in later seconds. The script reads Redis `TIME`, so every process shares one
clock.

Every role acquires against the same key, `{prefix}quota:key:{id}:bucket`.
The crawl, scheduler, API, and media roles do not keep separate buckets for
one API key. A different API key has its own bucket.

Interactive calls may use the full effective hourly grant ceiling. Person and
photo calls leave the configured reserve available for interactive calls. When
the reserve is at least the ceiling, background calls are blocked while
interactive calls can still use the ceiling. Photo calls also stop
at `hourly_limit * (1 - person_lane_share)`, preserving the person lane's share
of the hourly capacity. The default `person_lane_share` is 0.30 (30 percent).

The person lane leaves the photo lane's full configured share available only
while a photo-class acquisition was attempted in the last 60 seconds. Every
photo attempt refreshes a per-key Redis demand marker atomically in the acquire
script, including attempts denied by rate, quota, cooldown or rebuild readiness.
When that marker expires, the person lane leaves only `photo_lane_floor_share`
(default 0.10, range 0–0.5) available. Administrators edit the floor in Admin
Defaults; users cannot override it. Both shares are fractions of the hourly
limit, with background calls always leaving the interactive reserve intact.

For a photo allocation `P`, granted photo calls `U`, effective hourly grant
ceiling `H` and reserve `R`, the person ceiling is
`max(0, H - R) - max(0, P - U)`.
With recent photo demand, `P = min(floor(H * (1 - person_lane_share)),
max(0, H - R))`; otherwise `P` is the smaller of that allocation and
`floor(H * photo_lane_floor_share)`. The idle protection never exceeds the
photo allocation: at person share 0.75, floor share 0.5, hourly limit 3,600
and reserve 100, it protects 900 calls and the idle person ceiling is 2,600.
At defaults (3,600 hourly, 100 reserve, 10 percent floor), an idle photo lane
lets person work use 3,140 calls per hour. The simulated-hour acceptance target
is at least 95 percent of this computed ceiling. Person callers blocked by
recent photo demand retry no later than the marker's expiry.

Returning photo work can use the unspent floor immediately, subject to the
shared rate and hard clock-second cap. Already granted calls are
never revoked; renewed demand protects the full remaining photo share from
further person calls, but cannot recover capacity already spent. Interactive
calls continue to use the full hourly budget.

Deployment: run migrations and restart roles. The lead restores
`person_lane_share` to 0.30 after deployment; the migration does not change it.

Callers finish a permit with its result metadata. A Flickr quota-exceeded
result fills the rolling ledger to the effective hourly grant ceiling with
synthetic interactive grants scored at Redis now, without lowering existing
counts. The key cools down until the oldest counted grant expires; remaining
synthetic grants continue consuming budget until their own expiry. The counter
and cooldown are scoped by API key.

## Usage persistence and rebuild

A flusher copies each valid key's hourly usage from Redis into
`quota_usage(key_id, window_start, used, by_class)` every minute. A save never
lowers `used` for a window, and keys whose Redis counters are missing are
skipped so lost counters never overwrite stored usage. The per-class sorted set sizes supply `by_class`. Each snapshot
uses `window_start = Redis now - 60 minutes`; it describes that rolling
interval, not a new fixed window. Counts may decrease between snapshots as
grants expire; the existing upsert still never lowers one snapshot row.

Every Governor is built through one constructor that requires a Rebuilder.
Each key has a versioned `rolling:ready` marker in Redis. The marker lives as
long as the ledger is live: only the atomic restore script creates it,
successful grants extend its TTL, and Redis loss removes it. A grant never
creates the marker. If the marker is missing (at start or after Redis lost its
keys), `Acquire` refuses with a one-second retry (`ErrLedgerNotReady`), takes a
short-lived Redis rebuild lock, rebuilds from the call log, then retries once.
If the rebuild fails it returns the governor-offline error; if the key still is
not ready it keeps returning the one-second retry. Concurrent acquisitions and
roles share one rebuild through the Redis lock and the rebuilder's in-process
single-flight.

The rebuild reads individual `api_call_log` grant rows in the last 60 minutes
with `outcome IS NULL`, retaining their exact timestamps and classes. Diagnostic
outcome rows do not consume a second permit. When the ready marker is absent the
ledger is untrusted: acquire already refuses every grant until restore finishes,
so no grant can race a rebuild. Restore therefore deletes the key's rolling lane
sorted sets (interactive, person, photo), then replays the call-log rows with
`ZADD NX` and sets the ready marker in the same atomic Lua call. Re-running
restore while ready is set is a no-op, so a second restore keeps the same count.
A grant is written to the call log immediately after it is granted; a grant whose
log row was not yet written when the marker was lost is not restored (rare,
bounded by log write latency). Aggregate `quota_usage` snapshots remain available
to history readers; they are not replayed because they cannot identify when
individual calls expire.

The versioned marker is absent on first start after deployment or Redis loss,
so every role fails closed and rebuilds before granting. Restart all roles
together; mixing fixed-window and rolling-window governors is unsupported. No
schema migration or settings change is needed for this update.

`api_call_log(key_id, class, called_at)` is created by the
`api_call_log` migration. The governor writes one row for every granted call
(when a recorder is configured) before returning the permit; if the write
fails, `Acquire` returns the governor-offline error. The flusher deletes rows
older than two windows after each flush. A missing table is an error, so a
rebuild fails closed instead of treating the log as empty. Calls made after the
last flush and before a Redis loss are therefore recovered from the call log.

The initial `flickr.test.echo` used to validate a new public API key is logged
with `key_id IS NULL` because its key row does not exist yet. It has no quota
class and is excluded from per-key recovery and rollups.

Every role (scheduler, crawl, sync/photo, account verification) shares the same
governor constructor and rebuilder wiring. The scheduler role also rebuilds
every tracked key at start and runs the flusher in the background until
shutdown, when it flushes a last time. Failures of the start rebuild or of a
flush are logged; `Acquire` keeps failing closed for any key that is not ready.

## Quota state endpoints and events

`GET /keys/{id}/quota` returns the signed-in owner's key state: `used`,
`limit`, `reserve`, `reset_at` (expiry of the oldest counted grant, omitted when the
rolling ledger is empty), `state` and `lanes` (granted calls per interactive, person and
photo lane). A key that does not exist, is not valid, or belongs to someone else
is a 404.

`GET /admin/quota` lists every valid key with its owner, `node`, `state` and
`trend`. It sits under `/admin`, so the identity middleware applies
`RequireAdmin`. `node` is `NODE_ID` (the host name when unset).

`state` is `cooling` while the key's cooldown marker is set (Flickr rejected it
and it waits for the oldest counted grant to expire), `exhausted` when `used` reached `limit`,
and `ok` otherwise. Expired grants no longer count, including when the endpoint is read without
an intervening acquisition. `trend`
compares `used` with the previous stored rolling snapshot at the same
full-hour duration: `rising` or `falling` beyond a 10 percent tolerance, otherwise `steady`.
Without a previous window any usage is `rising`.

The scheduler role emits a `quota.state` event per valid key every minute to
OpenObserve (`/api/{org}/{stream}/_json`): `key_id`, `used`, `limit`, `reserve`,
`reset_at`, `state`, `trend`, `lane_interactive`, `lane_person`, `lane_photo` and
`node`. Emission is off until `OPENOBSERVE_USERNAME` is set. A failed emit is
logged and retried on the next tick.

## Rolling verification

Regression tests spend late in an hour and immediately after the old boundary,
assert the oldest expiry retry and endpoint reset, and simulate 24 hours of
waiting work with at least 95 percent utilization of the configured allowance.
Existing lane-demand, idle-floor and real-Redis clock-second tests remain gates.
After deployment, the lead should inspect a full day of grant log rows
(`outcome IS NULL`) per key with a rolling 60-minute count and verify none
exceeds the configured limit (3,600 at defaults). Pre-deployment simulations do
not establish that live observation.
