// Package postgres persists the durable schedule backlog.
package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/jooservices/xflickr/internal/schedule/domain"
)

const enqueueSQL = `
INSERT INTO work_items (
    kind, subject_key, user_id, key_id, state, cursor, priority_base, direct_action, starred, depth,
    attempts, not_before, last_error, score
)
SELECT
    $1, $2, $3, $4, COALESCE(NULLIF($5, ''), 'pending'),
    COALESCE($6, '{}'::jsonb), $7, $8, $9, $10, $11, COALESCE($12, now()), $13,
    work_items_static_score(
        COALESCE((SELECT p.weight FROM users u LEFT JOIN plans p ON p.id=u.plan_id WHERE u.id=$3), 1),
        work_items_active_direct_action($8,$3,$2), $9, $10, COALESCE($12, now()))
ON CONFLICT ON CONSTRAINT work_items_dedupe_key DO UPDATE
SET state = CASE WHEN work_items.state = 'done' AND $14 THEN 'pending' ELSE work_items.state END,
    cursor = CASE WHEN work_items.state = 'done' AND $14 THEN '{}'::jsonb ELSE work_items.cursor END,
    attempts = CASE WHEN work_items.state = 'done' AND $14 THEN 0 ELSE work_items.attempts END,
    last_error = CASE WHEN work_items.state = 'done' AND $14 THEN NULL ELSE work_items.last_error END,
    priority_base = GREATEST(work_items.priority_base, EXCLUDED.priority_base),
    direct_action = work_items.direct_action OR EXCLUDED.direct_action,
    starred = work_items.starred OR EXCLUDED.starred,
    depth = CASE WHEN work_items.state = 'done' AND $14 THEN EXCLUDED.depth ELSE work_items.depth END,
    created_at = CASE WHEN work_items.state = 'done' AND $14 THEN now() ELSE work_items.created_at END,
    score = work_items_static_score(
        COALESCE((SELECT p.weight FROM users u LEFT JOIN plans p ON p.id=u.plan_id WHERE u.id=work_items.user_id), 1),
        work_items_active_direct_action(work_items.direct_action OR EXCLUDED.direct_action,work_items.user_id,work_items.subject_key),
        work_items.starred OR EXCLUDED.starred,
        CASE WHEN work_items.state = 'done' AND $14 THEN EXCLUDED.depth ELSE work_items.depth END,
        CASE WHEN work_items.state = 'done' AND $14 THEN now() ELSE work_items.created_at END),
    updated_at = now()
WHERE (work_items.state = 'done' AND $14)
   OR (work_items.state <> 'done' AND (
       work_items.priority_base IS DISTINCT FROM GREATEST(work_items.priority_base, EXCLUDED.priority_base)
       OR work_items.direct_action IS DISTINCT FROM (work_items.direct_action OR EXCLUDED.direct_action)
       OR work_items.starred IS DISTINCT FROM (work_items.starred OR EXCLUDED.starred)
       OR work_items.score IS DISTINCT FROM work_items_static_score(
           COALESCE((SELECT p.weight FROM users u LEFT JOIN plans p ON p.id=u.plan_id WHERE u.id=work_items.user_id), 1),
           work_items_active_direct_action(work_items.direct_action OR EXCLUDED.direct_action,work_items.user_id,work_items.subject_key),
           work_items.starred OR EXCLUDED.starred,work_items.depth,work_items.created_at)
   ))
`

const advanceSQL = `
UPDATE work_items
SET cursor = $2, state = 'pending', updated_at = now()
WHERE id = $1 AND state = 'running'
`

// Enqueue inserts or deduplicates an item inside the caller's transaction.
// Active items keep their progress and receive a priority increase when one is
// requested. Done items are reopened only when item.Reopen is true.
func Enqueue(ctx context.Context, tx pgx.Tx, item domain.WorkItem) error {
	if ctx == nil {
		return errors.New("schedule: enqueue context is required")
	}
	if tx == nil {
		return errors.New("schedule: enqueue transaction is required")
	}
	if err := item.Validate(); err != nil {
		return err
	}
	if item.State != "" && item.State != domain.StatePending {
		return errors.New("schedule: new work item must start pending")
	}
	var cursor any
	if len(item.Cursor) > 0 {
		cursor = json.RawMessage(item.Cursor)
	}
	_, err := tx.Exec(ctx, enqueueSQL,
		item.Kind, item.SubjectKey, item.UserID, item.KeyID, string(item.State), cursor,
		item.PriorityBase, item.DirectAction, item.Starred, item.Depth, item.Attempts, nullTime(item.NotBefore), item.LastError, item.Reopen,
	)
	if err != nil {
		return fmt.Errorf("schedule: enqueue work item: %w", err)
	}
	return nil
}

// Advance stores a next-page cursor after the current page has completed.
// Rows that are not running cannot advance, preventing duplicate page fan-out.
func Advance(ctx context.Context, tx pgx.Tx, id int64, newCursor json.RawMessage) error {
	if ctx == nil {
		return errors.New("schedule: advance context is required")
	}
	if tx == nil {
		return errors.New("schedule: advance transaction is required")
	}
	if id <= 0 {
		return errors.New("schedule: work item id must be positive")
	}
	if len(newCursor) == 0 || !json.Valid(newCursor) {
		return errors.New("schedule: next cursor must be valid JSON")
	}
	tag, err := tx.Exec(ctx, advanceSQL, id, json.RawMessage(newCursor))
	if err != nil {
		return fmt.Errorf("schedule: advance work item: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return errors.New("schedule: only running work items can advance")
	}
	return nil
}

func nullTime(value time.Time) any {
	if value.IsZero() {
		return nil
	}
	return value
}
