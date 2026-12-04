package postgres

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
)

type cleanupBeginner interface {
	Begin(context.Context) (pgx.Tx, error)
}

// SizesUnavailablePublisher records a terminal sizes outcome in the same
// transaction as job cancellation, so waiting downloads can be settled.
type SizesUnavailablePublisher func(context.Context, pgx.Tx, int64) error

// EntityCleanupReport counts rows actually cancelled by this run. A second run
// reports zero because cancelled rows are no longer eligible.
type EntityCleanupReport struct {
	WorkItems int64 `json:"work_items_cancelled"`
	RiverJobs int64 `json:"river_jobs_cancelled"`
	PhotoJobs int64 `json:"photo_jobs_cancelled"`
	Batches   int64 `json:"batches"`
}

// CleanupEntityWorkPool drops only queued work for globally gone people and
// queued photo jobs for tombstones or photos owned by gone people. Caller-only
// restrictions can expire or differ by key, so they are not global evidence.
// Running jobs are left for their worker's existing suppression check.
func CleanupEntityWorkPool(ctx context.Context, pool cleanupBeginner, batchSize int, publish SizesUnavailablePublisher) (EntityCleanupReport, error) {
	var report EntityCleanupReport
	if ctx == nil || pool == nil || publish == nil || batchSize < 1 || batchSize > 500 {
		return report, errors.New("crawl: cleanup needs a database, context, sizes publisher and batch size 1..500")
	}
	if err := cleanupPersonWork(ctx, pool, batchSize, &report); err != nil {
		return report, err
	}
	if err := cleanupPhotoWork(ctx, pool, batchSize, publish, &report); err != nil {
		return report, err
	}
	return report, nil
}

func cleanupPersonWork(ctx context.Context, pool cleanupBeginner, batchSize int, report *EntityCleanupReport) error {
	for cursor := int64(0); ; {
		last, count, jobs, err := cleanupPersonBatch(ctx, pool, cursor, batchSize)
		if err != nil {
			return fmt.Errorf("crawl: cancel gone-person work after id %d: %w", cursor, err)
		}
		if last == 0 {
			break
		}
		cursor = last
		report.WorkItems += count
		report.RiverJobs += jobs
		report.Batches++
	}
	return nil
}

func cleanupPhotoWork(ctx context.Context, pool cleanupBeginner, batchSize int, publish SizesUnavailablePublisher, report *EntityCleanupReport) error {
	for cursor := int64(0); ; {
		last, count, err := cleanupPhotoBatch(ctx, pool, cursor, batchSize, publish)
		if err != nil {
			return fmt.Errorf("crawl: cancel photo jobs after id %d: %w", cursor, err)
		}
		if last == 0 {
			break
		}
		cursor = last
		report.PhotoJobs += count
		report.RiverJobs += count
		report.Batches++
	}
	return nil
}

func cleanupPersonBatch(ctx context.Context, pool cleanupBeginner, cursor int64, limit int) (int64, int64, int64, error) {
	tx, err := pool.Begin(ctx)
	if err != nil {
		return 0, 0, 0, err
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	if _, err := tx.Exec(ctx, `SET LOCAL lock_timeout = '500ms'`); err != nil {
		return 0, 0, 0, err
	}
	rows, err := tx.Query(ctx, `SELECT w.id FROM work_items AS w
		WHERE w.id>$1 AND w.state IN ('pending','ready','waiting')
		AND EXISTS (SELECT 1 FROM entity_states AS e WHERE e.entity_type='person' AND e.entity_id=w.subject_key)
		ORDER BY w.id LIMIT $2 FOR UPDATE OF w`, cursor, limit)
	if err != nil {
		return 0, 0, 0, err
	}
	ids, textIDs, err := collectCleanupWorkIDs(rows)
	if err != nil {
		return 0, 0, 0, err
	}
	if len(ids) == 0 {
		return 0, 0, 0, tx.Commit(ctx)
	}
	// The River update waits for any concurrent claim. A job that became
	// running is left alone, and the matching work item stays active below.
	jobs, err := tx.Exec(ctx, `UPDATE river_job AS j SET state='cancelled',finalized_at=now()
		WHERE j.args->'args'->>'work_item_id'=ANY($1::text[])
		AND j.state IN ('available','pending','scheduled','retryable')`, textIDs)
	if err != nil {
		return 0, 0, 0, err
	}
	items, err := tx.Exec(ctx, `UPDATE work_items AS w
		SET state='cancelled',last_error='entity gone',lease_expires_at=NULL,updated_at=now()
		WHERE w.id=ANY($1::bigint[]) AND w.state IN ('pending','ready','waiting')
		AND NOT EXISTS (SELECT 1 FROM river_job AS j
			WHERE j.args->'args'->>'work_item_id'=w.id::text
			AND j.state IN ('available','pending','scheduled','retryable','running'))`, ids)
	if err != nil {
		return 0, 0, 0, err
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, 0, 0, err
	}
	return ids[len(ids)-1], items.RowsAffected(), jobs.RowsAffected(), nil
}

func collectCleanupWorkIDs(rows pgx.Rows) ([]int64, []string, error) {
	defer rows.Close()
	var ids []int64
	var textIDs []string
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, nil, err
		}
		ids = append(ids, id)
		textIDs = append(textIDs, fmt.Sprint(id))
	}
	return ids, textIDs, rows.Err()
}

func cleanupPhotoBatch(ctx context.Context, pool cleanupBeginner, cursor int64, limit int, publish SizesUnavailablePublisher) (int64, int64, error) {
	tx, err := pool.Begin(ctx)
	if err != nil {
		return 0, 0, err
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	if _, err := tx.Exec(ctx, `SET LOCAL lock_timeout = '500ms'`); err != nil {
		return 0, 0, err
	}
	rows, err := tx.Query(ctx, `SELECT j.id,j.kind,p.id FROM river_job AS j
		JOIN photos AS p ON p.id=CASE WHEN (j.args->'args'->>'photo_id') ~ '^[0-9]{1,19}$'
			AND (length(j.args->'args'->>'photo_id')<19
				OR (j.args->'args'->>'photo_id')<='9223372036854775807')
			THEN (j.args->'args'->>'photo_id')::bigint ELSE NULL END
		WHERE j.id>$1 AND j.kind IN ('photo.sizes','photo.facet')
		AND j.state IN ('available','pending','scheduled','retryable')
		AND (p.tombstoned_at IS NOT NULL OR EXISTS
			(SELECT 1 FROM entity_states AS e WHERE e.entity_type='person' AND e.entity_id=p.owner_nsid))
		ORDER BY j.id LIMIT $2::int FOR UPDATE OF j`, cursor, limit)
	if err != nil {
		return 0, 0, err
	}
	ids, sizePhotoIDs, err := collectCleanupPhotoJobs(rows)
	if err != nil {
		return 0, 0, err
	}
	if len(ids) == 0 {
		return 0, 0, tx.Commit(ctx)
	}
	tag, err := tx.Exec(ctx, `UPDATE river_job SET state='cancelled',finalized_at=now()
		WHERE id=ANY($1::bigint[]) AND state IN ('available','pending','scheduled','retryable')`, ids)
	if err != nil {
		return 0, 0, err
	}
	// The same transaction that cancels a sizes job announces that its photo
	// cannot satisfy waiting downloads. The media continuation consumes this
	// event and settles waiting_sizes items for every requesting user.
	if err := publishCleanupSizes(ctx, tx, sizePhotoIDs, publish); err != nil {
		return 0, 0, err
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, 0, err
	}
	return ids[len(ids)-1], tag.RowsAffected(), nil
}

func collectCleanupPhotoJobs(rows pgx.Rows) ([]int64, []int64, error) {
	defer rows.Close()
	var ids, sizePhotoIDs []int64
	seenSizePhoto := map[int64]struct{}{}
	for rows.Next() {
		var id, photoID int64
		var kind string
		if err := rows.Scan(&id, &kind, &photoID); err != nil {
			return nil, nil, err
		}
		ids = append(ids, id)
		if kind == "photo.sizes" {
			if _, exists := seenSizePhoto[photoID]; !exists {
				seenSizePhoto[photoID] = struct{}{}
				sizePhotoIDs = append(sizePhotoIDs, photoID)
			}
		}
	}
	return ids, sizePhotoIDs, rows.Err()
}

func publishCleanupSizes(ctx context.Context, tx pgx.Tx, ids []int64, publish SizesUnavailablePublisher) error {
	for _, photoID := range ids {
		if err := publish(ctx, tx, photoID); err != nil {
			return err
		}
	}
	return nil
}
