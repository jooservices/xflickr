-- +goose NO TRANSACTION
-- +goose Up
CREATE INDEX CONCURRENTLY work_items_done_updated_kind_idx
    ON work_items (updated_at) INCLUDE (kind)
    WHERE state='done';

-- +goose Down
DROP INDEX CONCURRENTLY work_items_done_updated_kind_idx;
