-- +goose NO TRANSACTION
-- +goose Up
CREATE INDEX CONCURRENTLY work_items_active_key_stop_idx
    ON work_items (key_id)
    WHERE key_id IS NOT NULL AND state IN ('pending', 'ready', 'running', 'waiting');

-- +goose Down
DROP INDEX CONCURRENTLY work_items_active_key_stop_idx;
