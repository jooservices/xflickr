-- +goose NO TRANSACTION
-- +goose Up
-- Keep the ACCESS EXCLUSIVE lock short; validate under a weaker lock after
-- the replacement constraint is installed.
SET lock_timeout = '2s';
ALTER TABLE work_items
    DROP CONSTRAINT work_items_state_known,
    ADD CONSTRAINT work_items_state_known
        CHECK (state IN ('pending', 'ready', 'running', 'waiting', 'done', 'failed', 'cancelled')) NOT VALID;
ALTER TABLE work_items VALIDATE CONSTRAINT work_items_state_known;
RESET lock_timeout;

-- +goose Down
-- Cancelled work must never be turned into failed work that requeue can revive.
-- +goose StatementBegin
DO $$ BEGIN
    IF EXISTS (SELECT 1 FROM work_items WHERE state='cancelled' LIMIT 1) THEN
        RAISE EXCEPTION 'cannot remove cancelled work state while cancelled work items remain';
    END IF;
END $$;
-- +goose StatementEnd
SET lock_timeout = '2s';
ALTER TABLE work_items
    DROP CONSTRAINT work_items_state_known,
    ADD CONSTRAINT work_items_state_known
        CHECK (state IN ('pending', 'ready', 'running', 'waiting', 'done', 'failed')) NOT VALID;
ALTER TABLE work_items VALIDATE CONSTRAINT work_items_state_known;
RESET lock_timeout;
