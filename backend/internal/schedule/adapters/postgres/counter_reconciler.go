package postgres

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// ErrCounterReconcileBusy means another scheduler is already reconciling counters.
var ErrCounterReconcileBusy = errors.New("schedule: counter reconciliation already running")

type counterDB interface {
	Begin(context.Context) (pgx.Tx, error)
}

// CounterDrift reports how many counter groups needed correction.
type CounterDrift struct {
	WorkItemGroups          int64
	RiverJobGroups          int64
	PrunedCompletionBuckets int64
}

// CounterReconciler repairs counter drift using additive corrections from a
// consistent statement snapshot. Concurrent state changes remain additive.
type CounterReconciler struct {
	db     counterDB
	logger *slog.Logger
}

// NewCounterReconciler creates the database counter reconciliation adapter.
func NewCounterReconciler(pool *pgxpool.Pool, logger *slog.Logger) CounterReconciler {
	if pool == nil {
		return CounterReconciler{logger: logger}
	}
	return CounterReconciler{db: pool, logger: logger}
}

// Reconcile compares the base tables and the counters, then applies only drift.
func (r CounterReconciler) Reconcile(ctx context.Context) (CounterDrift, error) {
	if ctx == nil || r.db == nil {
		return CounterDrift{}, errors.New("schedule: counter reconciliation requires context and database")
	}
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return CounterDrift{}, fmt.Errorf("schedule: begin counter reconciliation: %w", err)
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	var acquired bool
	if err := tx.QueryRow(ctx, `SELECT pg_try_advisory_xact_lock(hashtextextended('xflickr-counter-reconcile',0))`).Scan(&acquired); err != nil {
		return CounterDrift{}, fmt.Errorf("schedule: lock counter reconciliation: %w", err)
	}
	if !acquired {
		return CounterDrift{}, ErrCounterReconcileBusy
	}
	report, err := reconcileCounterRows(ctx, tx)
	if err != nil {
		return CounterDrift{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return CounterDrift{}, fmt.Errorf("schedule: commit counter reconciliation: %w", err)
	}
	r.logDrift(ctx, report)
	return report, nil
}

func (r CounterReconciler) logDrift(ctx context.Context, report CounterDrift) {
	if report.WorkItemGroups == 0 && report.RiverJobGroups == 0 {
		return
	}
	logger := r.logger
	if logger == nil {
		logger = slog.Default()
	}
	logger.WarnContext(ctx, "queue counters drift repaired", "work_item_groups", report.WorkItemGroups, "river_job_groups", report.RiverJobGroups)
}

func reconcileCounterRows(ctx context.Context, tx pgx.Tx) (CounterDrift, error) {
	var report CounterDrift
	if err := tx.QueryRow(ctx, reconcileWorkItemCountersSQL).Scan(&report.WorkItemGroups); err != nil {
		return CounterDrift{}, fmt.Errorf("schedule: reconcile work item counters: %w", err)
	}
	if err := tx.QueryRow(ctx, reconcileRiverJobCountersSQL).Scan(&report.RiverJobGroups); err != nil {
		return CounterDrift{}, fmt.Errorf("schedule: reconcile river job counters: %w", err)
	}
	if err := tx.QueryRow(ctx, `WITH removed AS (
    DELETE FROM river_job_completion_buckets
    WHERE second_at < now()-interval '2 minutes' RETURNING 1
) SELECT count(*) FROM removed`).Scan(&report.PrunedCompletionBuckets); err != nil {
		return CounterDrift{}, fmt.Errorf("schedule: prune completion buckets: %w", err)
	}
	var initialized bool
	if err := tx.QueryRow(ctx, `UPDATE queue_counter_state SET initialized=TRUE,reconciled_at=now() WHERE id=TRUE RETURNING initialized`).Scan(&initialized); err != nil {
		return CounterDrift{}, fmt.Errorf("schedule: mark counters initialized: %w", err)
	}
	if !initialized {
		return CounterDrift{}, errors.New("schedule: counter state is missing")
	}
	return report, nil
}

const reconcileWorkItemCountersSQL = `WITH actual AS (
    SELECT user_id,state,CASE WHEN kind ILIKE '%size%' THEN 'sizes' ELSE 'person' END AS lane,
           (id % 64)::smallint AS shard,count(*) AS total,
           count(*) FILTER (WHERE (state='pending' AND last_error='credential_decryption_unavailable')
             OR (state='failed' AND last_error LIKE '%crypto: authentication failed%')) AS credential_failures
    FROM work_items GROUP BY 1,2,3,4
), delta AS (
    SELECT COALESCE(a.user_id,c.user_id) AS user_id, COALESCE(a.state,c.state) AS state,
           COALESCE(a.lane,c.lane) AS lane, COALESCE(a.shard,c.shard) AS shard,
           COALESCE(a.total,0)-COALESCE(c.total,0) AS total,
           COALESCE(a.credential_failures,0)-COALESCE(c.credential_failures,0) AS credential_failures
    FROM actual a FULL JOIN work_item_counters c USING (user_id,state,lane,shard)
), applied AS (
    INSERT INTO work_item_counters (user_id,state,lane,shard,total,credential_failures)
    SELECT user_id,state,lane,shard,total,credential_failures FROM delta
    WHERE total<>0 OR credential_failures<>0 ORDER BY user_id,state,lane,shard
    ON CONFLICT (user_id,state,lane,shard) DO UPDATE
    SET total=work_item_counters.total+EXCLUDED.total,
        credential_failures=work_item_counters.credential_failures+EXCLUDED.credential_failures
    RETURNING 1
)
SELECT count(*) FROM applied`

const reconcileRiverJobCountersSQL = `WITH actual AS (
    SELECT queue,state,(id % 64)::smallint AS shard,count(*) AS total,
           count(*) FILTER (WHERE args->>'kind'='photo.sizes') AS photo_sizes
    FROM river_job GROUP BY 1,2,3
), delta AS (
    SELECT COALESCE(a.queue,c.queue) AS queue,COALESCE(a.state,c.state) AS state,
           COALESCE(a.shard,c.shard) AS shard,
           COALESCE(a.total,0)-COALESCE(c.total,0) AS total,
           COALESCE(a.photo_sizes,0)-COALESCE(c.photo_sizes,0) AS photo_sizes
    FROM actual a FULL JOIN river_job_counters c USING (queue,state,shard)
), applied AS (
    INSERT INTO river_job_counters (queue,state,shard,total,photo_sizes)
    SELECT queue,state,shard,total,photo_sizes FROM delta
    WHERE total<>0 OR photo_sizes<>0 ORDER BY queue,state,shard
    ON CONFLICT (queue,state,shard) DO UPDATE
    SET total=river_job_counters.total+EXCLUDED.total,
        photo_sizes=river_job_counters.photo_sizes+EXCLUDED.photo_sizes
    RETURNING 1
)
SELECT count(*) FROM applied`
