-- +goose NO TRANSACTION
-- +goose Up
CREATE INDEX CONCURRENTLY work_items_pending_future_idx
    ON work_items USING brin (not_before)
    WHERE state='pending' AND key_id IS NOT NULL;

CREATE INDEX CONCURRENTLY work_items_pending_created_at_idx
    ON work_items (created_at)
    WHERE state='pending';

CREATE INDEX CONCURRENTLY river_job_available_queue_created_idx
    ON river_job (queue, created_at)
    WHERE state='available';

-- +goose Down
DROP INDEX CONCURRENTLY river_job_available_queue_created_idx;
DROP INDEX CONCURRENTLY work_items_pending_created_at_idx;
DROP INDEX CONCURRENTLY work_items_pending_future_idx;
