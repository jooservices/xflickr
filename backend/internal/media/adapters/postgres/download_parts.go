package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/jooservices/xflickr/internal/media/adapters/postgres/gen"
	mediaapp "github.com/jooservices/xflickr/internal/media/app"
	"github.com/jooservices/xflickr/internal/platform/queue"
)

// PackedParts returns the currently recorded ZIP objects for repacking a
// download after its failed items are retried.
func (r Downloads) PackedParts(ctx context.Context, downloadID int64) ([]mediaapp.ZIPPart, error) {
	if r.Pool == nil || ctx == nil || downloadID <= 0 {
		return nil, errors.New("media: pack database, context, and download id are required")
	}
	rows, err := gen.New(r.Pool).ListPackedParts(ctx, downloadID)
	if err != nil {
		return nil, fmt.Errorf("media: load recorded ZIP parts: %w", err)
	}
	var parts []mediaapp.ZIPPart
	for _, row := range rows {
		parts = append(parts, mediaapp.ZIPPart{Number: row.PartNumber, BlobKey: row.BlobKey, Bytes: row.Bytes, ExpiresAt: row.ExpiresAt})
	}
	return parts, nil
}

func (r Downloads) PartsForDownload(ctx context.Context, userID, downloadID int64) ([]mediaapp.DownloadPart, error) {
	if r.Pool == nil || ctx == nil || userID <= 0 || downloadID <= 0 {
		return nil, errors.New("media: download database, context, user and download id are required")
	}
	rows, err := gen.New(r.Pool).ListDownloadPartsForUser(ctx, gen.ListDownloadPartsForUserParams{ID: downloadID, UserID: userID})
	if err != nil {
		return nil, fmt.Errorf("media: load download parts: %w", err)
	}
	var parts []mediaapp.DownloadPart
	for _, row := range rows {
		parts = append(parts, mediaapp.DownloadPart{DownloadID: row.DownloadID, Number: row.PartNumber, BlobKey: row.BlobKey, Bytes: row.Bytes, ExpiresAt: row.ExpiresAt})
	}
	if len(parts) == 0 {
		return nil, mediaapp.ErrDownloadNotFound
	}
	return parts, nil
}

func (r Downloads) MarkPartFetched(ctx context.Context, userID, downloadID int64, partNumber int) error {
	if r.Pool == nil || ctx == nil || userID <= 0 || downloadID <= 0 || partNumber <= 0 {
		return errors.New("media: invalid fetched download part")
	}
	_, err := gen.New(r.Pool).MarkPartFetched(ctx, gen.MarkPartFetchedParams{ID: downloadID, UserID: userID, PartNumber: partNumber})
	if errors.Is(err, pgx.ErrNoRows) {
		return mediaapp.ErrDownloadNotFound
	}
	if err != nil {
		return fmt.Errorf("media: mark download part fetched: %w", err)
	}
	return nil
}

func (r Downloads) RetryFailedDownload(ctx context.Context, userID, downloadID int64) (int, error) {
	if r.Pool == nil || r.Jobs == nil || ctx == nil || userID <= 0 || downloadID <= 0 {
		return 0, errors.New("media: retry requires download database, queue, context, user and download id")
	}
	tx, err := r.Pool.Begin(ctx)
	if err != nil {
		return 0, fmt.Errorf("media: begin failed-download retry: %w", err)
	}
	defer func() { _ = tx.Rollback(context.Background()) }()

	if err := lockDownloadForRetry(ctx, tx, userID, downloadID); err != nil {
		return 0, err
	}
	photoIDs, err := resetFailedDownloadItems(ctx, tx, downloadID)
	if err != nil {
		return 0, err
	}
	if len(photoIDs) == 0 {
		if err := tx.Commit(ctx); err != nil {
			return 0, fmt.Errorf("media: commit empty failed-download retry: %w", err)
		}
		return 0, nil
	}
	if err := gen.New(tx).ResetDownloadStatusPending(ctx, downloadID); err != nil {
		return 0, fmt.Errorf("media: reset download status for retry: %w", err)
	}
	if err := enqueueFailedDownloadItems(ctx, tx, r.Jobs, downloadID, photoIDs); err != nil {
		return 0, err
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, fmt.Errorf("media: commit failed-download retry: %w", err)
	}
	r.publishProgress(ctx, downloadID)
	return len(photoIDs), nil
}

func lockDownloadForRetry(ctx context.Context, tx pgx.Tx, userID, downloadID int64) error {
	locked, err := gen.New(tx).LockDownloadForRetry(ctx, gen.LockDownloadForRetryParams{ID: downloadID, UserID: userID})
	if errors.Is(err, pgx.ErrNoRows) {
		return mediaapp.ErrDownloadNotFound
	}
	if err != nil {
		return fmt.Errorf("media: lock download for retry: %w", err)
	}
	if locked.Expired || locked.Status == "expired" || (locked.Status != "pending" && locked.Status != "ready" && locked.Status != "ready_with_errors") {
		return mediaapp.ErrDownloadNotFound
	}
	return nil
}

func resetFailedDownloadItems(ctx context.Context, tx pgx.Tx, downloadID int64) ([]int64, error) {
	photoIDs, err := gen.New(tx).ResetFailedDownloadItems(ctx, downloadID)
	if err != nil {
		return nil, fmt.Errorf("media: reset failed download items: %w", err)
	}
	return photoIDs, nil
}

func enqueueFailedDownloadItems(ctx context.Context, tx pgx.Tx, jobs queue.JobQueue, downloadID int64, photoIDs []int64) error {
	for _, photoID := range photoIDs {
		args, _ := json.Marshal(map[string]int64{"download_id": downloadID, "photo_id": photoID})
		if err := jobs.Enqueue(ctx, tx, queue.Job{Kind: "media.fetch", Args: args}, queue.Options{Queue: "media", MaxAttempts: mediaapp.FetchMaxAttempts}); err != nil {
			return fmt.Errorf("media: enqueue failed download item %d: %w", photoID, err)
		}
	}
	return nil
}

func (r Downloads) ExpiredDownloadParts(ctx context.Context, limit int) ([]mediaapp.ExpiredDownloadPart, error) {
	if r.Pool == nil || ctx == nil || limit <= 0 {
		return nil, errors.New("media: invalid expired download part selection")
	}
	rows, err := gen.New(r.Pool).ListExpiredDownloadParts(ctx, int64(limit))
	if err != nil {
		return nil, fmt.Errorf("media: list expired download parts: %w", err)
	}
	var parts []mediaapp.ExpiredDownloadPart
	for _, row := range rows {
		parts = append(parts, mediaapp.ExpiredDownloadPart{DownloadID: row.DownloadID, Number: row.PartNumber, BlobKey: row.BlobKey})
	}
	return parts, nil
}

func (r Downloads) DeleteDownloadPart(ctx context.Context, downloadID int64, partNumber int) error {
	if r.Pool == nil || ctx == nil || downloadID <= 0 || partNumber <= 0 {
		return errors.New("media: invalid download part deletion")
	}
	if err := gen.New(r.Pool).DeleteDownloadPart(ctx, gen.DeleteDownloadPartParams{DownloadID: downloadID, PartNumber: partNumber}); err != nil {
		return fmt.Errorf("media: delete download part metadata: %w", err)
	}
	return nil
}

func (r Downloads) MarkDownloadExpired(ctx context.Context, downloadID int64) error {
	if r.Pool == nil || ctx == nil || downloadID <= 0 {
		return errors.New("media: invalid download expiry")
	}
	if err := gen.New(r.Pool).MarkDownloadExpired(ctx, downloadID); err != nil {
		return fmt.Errorf("media: mark download expired: %w", err)
	}
	return nil
}

func (r Downloads) MarkExpiredDownloads(ctx context.Context, limit int) error {
	if r.Pool == nil || ctx == nil || limit <= 0 {
		return errors.New("media: invalid partless download expiry")
	}
	if err := gen.New(r.Pool).MarkExpiredDownloads(ctx, int64(limit)); err != nil {
		return fmt.Errorf("media: mark expired partless downloads: %w", err)
	}
	return nil
}
