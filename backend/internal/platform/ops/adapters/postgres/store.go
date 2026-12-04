// Package postgres reads the crawl health snapshot from PostgreSQL.
package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/jooservices/xflickr/internal/platform/ops"
)

// DefaultStatementTimeout bounds each snapshot statement when unset.
const DefaultStatementTimeout = 5 * time.Second

// Querier is the subset of pgxpool.Pool / pgx.Tx the store uses.
type Querier interface {
	Exec(context.Context, string, ...any) (pgconn.CommandTag, error)
	Query(context.Context, string, ...any) (pgx.Rows, error)
	QueryRow(context.Context, string, ...any) pgx.Row
}

// TxBeginner starts a transaction for SET LOCAL statement_timeout.
type TxBeginner interface {
	Begin(context.Context) (pgx.Tx, error)
}

// Store implements ops.Store.
type Store struct {
	Pool             Querier
	DB               TxBeginner
	StatementTimeout time.Duration
}

var _ ops.Store = Store{}

// Snapshot reads every number of the health report.
func (s Store) Snapshot(ctx context.Context) (ops.Snapshot, error) {
	if err := s.requireCounters(ctx); err != nil {
		return ops.Snapshot{}, err
	}
	timeout := s.timeout()
	if s.DB != nil {
		tx, err := s.DB.Begin(ctx)
		if err != nil {
			return ops.Snapshot{}, fmt.Errorf("ops: begin health snapshot: %w", err)
		}
		defer func() { _ = tx.Rollback(context.Background()) }()
		if _, err := tx.Exec(ctx, fmt.Sprintf("SET LOCAL statement_timeout = %d", timeout.Milliseconds())); err != nil {
			return ops.Snapshot{}, fmt.Errorf("ops: set health statement timeout: %w", err)
		}
		// SAVEPOINT per statement so a statement_timeout does not abort the
		// rest of the snapshot transaction (PostgreSQL cancels the tx on 57014).
		snap, err := s.snapshotWith(ctx, &recoveringQuerier{tx: tx})
		if err != nil {
			return ops.Snapshot{}, err
		}
		if err := tx.Commit(ctx); err != nil {
			return ops.Snapshot{}, fmt.Errorf("ops: commit health snapshot: %w", err)
		}
		return snap, nil
	}
	return s.snapshotWith(ctx, s.Pool)
}

func (s Store) requireCounters(ctx context.Context) error {
	if ctx == nil || s.Pool == nil {
		return errors.New("ops: postgres pool is required")
	}
	// Readiness is a single-row guard, independent of the per-metric timeout.
	// Tests deliberately set that timeout to 1ms to exercise SAVEPOINT recovery.
	readCtx, cancel := context.WithTimeout(ctx, max(s.timeout(), DefaultStatementTimeout))
	defer cancel()
	var initialized bool
	if err := s.Pool.QueryRow(readCtx, `SELECT initialized FROM queue_counter_state WHERE id=TRUE`).Scan(&initialized); err != nil {
		return fmt.Errorf("ops: read queue counter state: %w", err)
	}
	if !initialized {
		return errors.New("ops: queue counters are not initialized")
	}
	return nil
}

func (s Store) timeout() time.Duration {
	if s.StatementTimeout > 0 {
		return s.StatementTimeout
	}
	return DefaultStatementTimeout
}

// recoveringQuerier isolates each statement behind a SAVEPOINT so a cancelled
// query can degrade one metric without aborting the health transaction.
type recoveringQuerier struct {
	tx pgx.Tx
	n  int
}

func (q *recoveringQuerier) Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	return q.tx.Exec(ctx, sql, args...)
}

func (q *recoveringQuerier) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	sp, err := q.savepoint(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := q.tx.Query(ctx, sql, args...)
	if err != nil {
		q.rollbackSP(ctx, sp)
		return nil, err
	}
	return &recoveringRows{Rows: rows, tx: q.tx, ctx: ctx, sp: sp}, nil
}

func (q *recoveringQuerier) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	sp, err := q.savepoint(ctx)
	if err != nil {
		return errRow{err: err}
	}
	return &recoveringRow{tx: q.tx, ctx: ctx, sp: sp, row: q.tx.QueryRow(ctx, sql, args...)}
}

func (q *recoveringQuerier) savepoint(ctx context.Context) (string, error) {
	q.n++
	name := fmt.Sprintf("ops_health_%d", q.n)
	if _, err := q.tx.Exec(ctx, "SAVEPOINT "+name); err != nil {
		return "", fmt.Errorf("ops: savepoint %s: %w", name, err)
	}
	return name, nil
}

func (q *recoveringQuerier) rollbackSP(ctx context.Context, name string) {
	_, _ = q.tx.Exec(ctx, "ROLLBACK TO SAVEPOINT "+name)
}

type recoveringRow struct {
	tx  pgx.Tx
	ctx context.Context
	sp  string
	row pgx.Row
}

func (r *recoveringRow) Scan(dest ...any) error {
	err := r.row.Scan(dest...)
	if err != nil {
		_, _ = r.tx.Exec(r.ctx, "ROLLBACK TO SAVEPOINT "+r.sp)
		return err
	}
	_, _ = r.tx.Exec(r.ctx, "RELEASE SAVEPOINT "+r.sp)
	return nil
}

type errRow struct{ err error }

func (r errRow) Scan(...any) error { return r.err }

type recoveringRows struct {
	pgx.Rows
	tx   pgx.Tx
	ctx  context.Context
	sp   string
	done bool
}

func (r *recoveringRows) Next() bool {
	ok := r.Rows.Next()
	if !ok {
		r.finish(r.Err())
	}
	return ok
}

func (r *recoveringRows) Scan(dest ...any) error {
	err := r.Rows.Scan(dest...)
	if err != nil {
		r.finish(err)
	}
	return err
}

func (r *recoveringRows) Close() {
	r.Rows.Close()
	r.finish(r.Err())
}

func (r *recoveringRows) finish(err error) {
	if r.done {
		return
	}
	r.done = true
	if err != nil {
		_, _ = r.tx.Exec(r.ctx, "ROLLBACK TO SAVEPOINT "+r.sp)
		return
	}
	_, _ = r.tx.Exec(r.ctx, "RELEASE SAVEPOINT "+r.sp)
}

const (
	workItemStateCountsSQL = `SELECT state, sum(total)::bigint FROM work_item_counters GROUP BY state`
	riverJobStateCountsSQL = `SELECT state::text, sum(total)::bigint FROM river_job_counters GROUP BY state`
	failureCountSQL        = `SELECT COALESCE(sum(credential_failures),0)::bigint FROM work_item_counters`
	pendingWorkSQL         = `SELECT
  (SELECT COALESCE(sum(total),0)::bigint FROM work_item_counters WHERE state='pending'),
  (SELECT COALESCE(sum(keyless_pending),0)::bigint FROM work_item_counters WHERE state='pending'),
  COALESCE((SELECT true FROM work_items WHERE state='pending' AND key_id IS NOT NULL AND (not_before AT TIME ZONE 'UTC') <= (now() AT TIME ZONE 'UTC') ORDER BY (not_before AT TIME ZONE 'UTC') LIMIT 1), false),
  (SELECT min(created_at) FROM work_items WHERE state='pending')`
	photoSizesJobsSQL = `SELECT
  COALESCE(sum(photo_sizes) FILTER (WHERE state IN ('pending','scheduled','retryable')),0)::bigint,
  COALESCE(sum(photo_sizes) FILTER (WHERE state='available'),0)::bigint,
  COALESCE(sum(photo_sizes) FILTER (WHERE state='running'),0)::bigint
FROM river_job_counters`
)

func (s Store) snapshotWith(ctx context.Context, q Querier) (ops.Snapshot, error) {
	var snap ops.Snapshot
	var err error
	if snap.Counts, snap.CountsEstimated, err = s.counts(ctx, q, &snap); err != nil {
		return ops.Snapshot{}, err
	}
	if snap.WorkItems, err = s.grouped(ctx, q, &snap, "work_items", workItemStates, workItemStateCountsSQL); err != nil {
		return ops.Snapshot{}, err
	}
	if snap.RiverJobs, err = s.grouped(ctx, q, &snap, "river_jobs", riverStates, riverJobStateCountsSQL); err != nil {
		return ops.Snapshot{}, err
	}
	if snap.PhotoSizesJobs, err = s.photoSizesJobs(ctx, q, &snap); err != nil {
		return ops.Snapshot{}, err
	}
	if snap.Tokens, err = s.grouped(ctx, q, &snap, "tokens", nil, `SELECT status, count(*) FROM flickr_accounts GROUP BY status`); err != nil {
		return ops.Snapshot{}, err
	}
	if snap.Keys, err = s.keys(ctx, q, &snap); err != nil {
		return ops.Snapshot{}, err
	}
	snap.FailedWorkItems = snap.WorkItems["failed"]
	snap.DeadJobs = snap.RiverJobs["discarded"]
	if err := s.queryRow(ctx, q, &snap, "credential_decryption_failures", failureCountSQL).Scan(&snap.CredentialDecryptionFailures); err != nil {
		return ops.Snapshot{}, err
	}
	if err := s.queryRow(ctx, q, &snap, "recent_calls", `SELECT
  count(*) FILTER (WHERE outcome IS NULL AND called_at > now() - interval '10 minutes'),
  count(*) FILTER (WHERE outcome = 'quota_wait'),
  count(*) FILTER (WHERE outcome = 'quota_wait' AND called_at > now() - interval '10 minutes')
FROM api_call_log WHERE called_at > now() - interval '1 hour'`).Scan(&snap.CallsLast10Min, &snap.QuotaWaitsLastHour, &snap.QuotaWaitsLast10Min); err != nil {
		return ops.Snapshot{}, err
	}
	var oldest *time.Time
	if err := s.queryRow(ctx, q, &snap, "pending_work", pendingWorkSQL).Scan(&snap.Pending.Total, &snap.Pending.WithoutKey, &snap.Pending.HasDueKey, &oldest); err != nil {
		return ops.Snapshot{}, err
	}
	if oldest != nil {
		snap.Pending.Oldest = *oldest
	}
	return snap, nil
}

// photoSizesJobs reports the photo.sizes backlog from River jobs only. It never
// counts photos: about half of the catalog can be waiting for sizes, so an exact
// count is a scan of the whole partitioned table (61 GB in production) even
// with the partial index. The field is a backlog signal, not a photo total.
func (s Store) photoSizesJobs(ctx context.Context, q Querier, snap *ops.Snapshot) (ops.LaneJobs, error) {
	var waiting, ready, running int64
	if err := s.queryRow(ctx, q, snap, "photo_sizes_river", photoSizesJobsSQL).Scan(&waiting, &ready, &running); err != nil {
		return ops.LaneJobs{}, err
	}
	return ops.LaneJobs{Pending: waiting, Ready: ready, Running: running}, nil
}

// estimateSQL reads a table size. Partitioned catalog tables hold millions of
// rows, so the planner estimate (summed over partitions) is used.
const estimateSQL = `SELECT coalesce(sum(greatest(c.reltuples, 0)), 0)::bigint
FROM pg_class c WHERE c.oid = $1::regclass
   OR c.oid IN (SELECT inhrelid FROM pg_inherits WHERE inhparent = $1::regclass)`

// photoSizesEstimateSQL estimates confirmed sizes from pg_stats frequencies on
// each photos partition (or the parent) times reltuples. Never scans photos.
const photoSizesEstimateSQL = `SELECT coalesce(round(sum(
  greatest(c.reltuples, 0) * coalesce((
    SELECT s.most_common_freqs[ord.idx]
    FROM pg_stats s
    CROSS JOIN LATERAL unnest(s.most_common_vals::text::text[]) WITH ORDINALITY AS ord(val, idx)
    WHERE s.schemaname = current_schema()
      AND s.tablename = c.relname
      AND s.attname = 'sizes_status'
      AND ord.val = 'confirmed'
    LIMIT 1
  ), 0)
)), 0)::bigint
FROM pg_class c
WHERE c.relkind IN ('r', 'p')
  AND (c.oid = 'photos'::regclass
       OR c.oid IN (SELECT inhrelid FROM pg_inherits WHERE inhparent = 'photos'::regclass))`

func (s Store) counts(ctx context.Context, q Querier, snap *ops.Snapshot) (ops.Counts, bool, error) {
	var counts ops.Counts
	estimated := false
	targets := []struct {
		table   string
		out     *int64
		exactOK bool
	}{
		{"people", &counts.People, true},
		{"photos", &counts.Photos, false},
		{"favorites", &counts.Favorites, false},
		{"albums", &counts.Albums, true},
		{"galleries", &counts.Galleries, true},
		{"groups", &counts.Groups, true},
	}
	for _, target := range targets {
		var estimate int64
		if err := s.queryRow(ctx, q, snap, "estimate_"+target.table, estimateSQL, target.table).Scan(&estimate); err != nil {
			return ops.Counts{}, false, err
		}
		*target.out = estimate
		if estimate > 0 {
			estimated = true
			continue
		}
		if !target.exactOK {
			// Large tables never take an unbounded count(*) in the monitor loop.
			continue
		}
		if err := s.queryRow(ctx, q, snap, "count_"+target.table, "SELECT count(*) FROM "+target.table).Scan(target.out); err != nil {
			return ops.Counts{}, false, err
		}
	}
	if err := s.queryRow(ctx, q, snap, "photo_sizes_estimate", photoSizesEstimateSQL).Scan(&counts.PhotoSizes); err != nil {
		return ops.Counts{}, false, err
	}
	estimated = true
	return counts, estimated, nil
}

// Known states always appear in the report, with 0 when no row has them.
var (
	workItemStates = []string{"pending", "ready", "running", "waiting", "done", "failed", "cancelled"}
	riverStates    = []string{"available", "cancelled", "completed", "discarded", "pending", "retryable", "running", "scheduled"}
)

func (s Store) grouped(ctx context.Context, q Querier, snap *ops.Snapshot, name string, known []string, query string) (map[string]int64, error) {
	rows, err := q.Query(ctx, query)
	if err != nil {
		if markTimeout(snap, name, err) {
			out := map[string]int64{}
			for _, state := range known {
				out[state] = 0
			}
			return out, nil
		}
		return nil, fmt.Errorf("ops: query grouped counts: %w", err)
	}
	defer rows.Close()
	out := map[string]int64{}
	for _, state := range known {
		out[state] = 0
	}
	for rows.Next() {
		var state string
		var count int64
		if err := rows.Scan(&state, &count); err != nil {
			return nil, fmt.Errorf("ops: scan grouped counts: %w", err)
		}
		out[state] = count
	}
	if err := rows.Err(); err != nil {
		if markTimeout(snap, name, err) {
			return out, nil
		}
		return nil, fmt.Errorf("ops: iterate grouped counts: %w", err)
	}
	return out, nil
}

func (s Store) keys(ctx context.Context, q Querier, snap *ops.Snapshot) ([]ops.KeyStatus, error) {
	// Limit is the effective hourly grant ceiling the governor enforces: the key's own limit, capped by the daily call
	// limit and by the usable hourly quota when those settings are positive (the same rule as the quota budget).
	rows, err := q.Query(ctx, `SELECT k.id, k.label, k.status,
  LEAST(k.per_hour_limit,
    COALESCE((SELECT (s.value #>> '{}')::bigint FROM app_settings s WHERE s.key = 'daily_call_limit' AND (s.value #>> '{}')::bigint > 0), k.per_hour_limit),
    COALESCE((SELECT (s.value #>> '{}')::bigint FROM app_settings s WHERE s.key = 'usable_hourly_quota' AND (s.value #>> '{}')::bigint > 0), k.per_hour_limit)),
  (SELECT count(*) FROM api_call_log l WHERE l.key_id = k.id AND l.outcome IS NULL AND l.called_at > now() - interval '1 hour')
FROM api_keys k ORDER BY k.id`)
	if err != nil {
		if markTimeout(snap, "keys", err) {
			return nil, nil
		}
		return nil, fmt.Errorf("ops: query keys: %w", err)
	}
	defer rows.Close()
	var keys []ops.KeyStatus
	for rows.Next() {
		var key ops.KeyStatus
		if err := rows.Scan(&key.KeyID, &key.Label, &key.Status, &key.Limit, &key.CallsLastHour); err != nil {
			return nil, fmt.Errorf("ops: scan key: %w", err)
		}
		keys = append(keys, key)
	}
	if err := rows.Err(); err != nil {
		if markTimeout(snap, "keys", err) {
			return keys, nil
		}
		return nil, fmt.Errorf("ops: iterate keys: %w", err)
	}
	return keys, nil
}

type rowScanner interface {
	Scan(dest ...any) error
}

func (s Store) queryRow(ctx context.Context, q Querier, snap *ops.Snapshot, name, query string, args ...any) rowScanner {
	row := q.QueryRow(ctx, query, args...)
	return timeoutAwareRow{row: row, snap: snap, name: name}
}

type timeoutAwareRow struct {
	row  pgx.Row
	snap *ops.Snapshot
	name string
}

func (r timeoutAwareRow) Scan(dest ...any) error {
	err := r.row.Scan(dest...)
	if err == nil {
		return nil
	}
	if markTimeout(r.snap, r.name, err) {
		zeroScan(dest)
		return nil
	}
	return fmt.Errorf("ops: %s: %w", r.name, err)
}

func zeroScan(dest []any) {
	for _, d := range dest {
		switch ptr := d.(type) {
		case *int64:
			*ptr = 0
		case **time.Time:
			*ptr = nil
		}
	}
}

func markTimeout(snap *ops.Snapshot, name string, err error) bool {
	if !isStatementTimeout(err) {
		return false
	}
	if snap != nil {
		snap.Degraded = true
		snap.DegradedQueries = append(snap.DegradedQueries, name)
	}
	return true
}

func isStatementTimeout(err error) bool {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "57014" {
		return true
	}
	return false
}
