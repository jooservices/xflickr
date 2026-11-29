package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/jooservices/xflickr/internal/media/adapters/postgres/gen"
	"github.com/jooservices/xflickr/internal/platform/queue"
)

// ResolveSizes transitions only waiting items. Download locks serialize this
// handoff with fetch settlement, so the final terminal item always queues packing.
func (r Downloads) ResolveSizes(ctx context.Context, photoID, userID int64, status string) error {
	if err := r.checkContinuation(ctx, photoID, userID, status); err != nil {
		return err
	}
	tx, err := r.Pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("media: begin sizes continuation: %w", err)
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	ids, err := lockWaitingDownloads(ctx, tx, photoID, userID)
	if err != nil {
		return err
	}
	for _, id := range ids {
		if err := r.resolveDownloadSizes(ctx, tx, id, photoID, status); err != nil {
			return err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("media: commit sizes continuation: %w", err)
	}
	for _, id := range ids {
		r.publishProgress(ctx, id)
	}
	return nil
}

// checkContinuation refuses a continuation that lacks a dependency or names an unknown photo, user or status.
func (r Downloads) checkContinuation(ctx context.Context, photoID, userID int64, status string) error {
	if ctx == nil || r.Pool == nil || r.Jobs == nil {
		return errors.New("media: sizes continuation database, queue and context are required")
	}
	if photoID <= 0 || userID < 0 || (status != "confirmed" && status != "unavailable") {
		return errors.New("media: invalid sizes continuation")
	}
	return nil
}

func lockWaitingDownloads(ctx context.Context, tx pgx.Tx, photoID, userID int64) ([]int64, error) {
	ids, err := gen.New(tx).LockWaitingDownloads(ctx, gen.LockWaitingDownloadsParams{PhotoID: photoID, Column2: userID})
	if err != nil {
		return nil, fmt.Errorf("media: lock waiting downloads: %w", err)
	}
	return ids, nil
}

func (r Downloads) resolveDownloadSizes(ctx context.Context, tx pgx.Tx, id int64, photoID int64, status string) error {
	state, failure := "pending", ""
	if status == "unavailable" {
		state, failure = "failed", "sizes_unavailable"
	}
	affected, err := gen.New(tx).ResolveWaitingItem(ctx, gen.ResolveWaitingItemParams{DownloadID: id, PhotoID: photoID, State: state, Error: failure})
	if err != nil {
		return fmt.Errorf("media: resolve waiting item: %w", err)
	}
	if affected == 0 {
		return nil
	}
	if state == "failed" {
		return enqueuePackIfSettled(ctx, tx, r.Jobs, id)
	}
	return enqueueFailedDownloadItems(ctx, tx, r.Jobs, id, []int64{photoID})
}

func enqueuePackIfSettled(ctx context.Context, tx pgx.Tx, jobs queue.JobQueue, downloadID int64) error {
	unsettled, err := gen.New(tx).CountUnsettledItems(ctx, downloadID)
	if err != nil {
		return fmt.Errorf("media: check unsettled download items: %w", err)
	}
	if unsettled != 0 {
		return nil
	}
	args, _ := json.Marshal(map[string]int64{"download_id": downloadID})
	if err := jobs.Enqueue(ctx, tx, queue.Job{Kind: "media.pack", Args: args}, queue.Options{Queue: "media", MaxAttempts: 3, LeaseTimeout: 2 * time.Hour}); err != nil {
		return fmt.Errorf("media: enqueue pack job: %w", err)
	}
	return nil
}
