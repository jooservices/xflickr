-- +goose NO TRANSACTION
-- +goose Up
CREATE INDEX CONCURRENTLY work_items_failed_requeue_idx
    ON work_items (id)
    WHERE state = 'failed';

-- +goose Down
DROP INDEX CONCURRENTLY work_items_failed_requeue_idx;
