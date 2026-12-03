-- +goose NO TRANSACTION
-- +goose Up
CREATE INDEX CONCURRENTLY work_items_active_user_subject_idx
    ON work_items (user_id, subject_key)
    WHERE state IN ('pending','ready','running','waiting');

-- +goose Down
DROP INDEX CONCURRENTLY work_items_active_user_subject_idx;
