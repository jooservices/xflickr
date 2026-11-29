package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/jooservices/xflickr/internal/media/adapters/postgres/gen"
	mediaapp "github.com/jooservices/xflickr/internal/media/app"
	mediadomain "github.com/jooservices/xflickr/internal/media/domain"
	"github.com/jooservices/xflickr/internal/platform/queue"
	platformsse "github.com/jooservices/xflickr/internal/platform/sse"
	quotadomain "github.com/jooservices/xflickr/internal/quota/domain"
)

type Downloads struct {
	Pool   downloadsPool
	Jobs   queue.JobQueue
	Events interface {
		Publish(context.Context, platformsse.Event) error
	}
}

type downloadsPool interface {
	Begin(context.Context) (pgx.Tx, error)
	Query(context.Context, string, ...any) (pgx.Rows, error)
	QueryRow(context.Context, string, ...any) pgx.Row
	Exec(context.Context, string, ...any) (pgconn.CommandTag, error)
}

var (
	_ mediaapp.DownloadRepository = Downloads{}
	_ mediaapp.PackRepository     = Downloads{}
)

// PackItems loads a settled download and the TTL configured by its user's plan.
func (r Downloads) PackItems(ctx context.Context, downloadID int64) ([]mediaapp.PackItem, time.Duration, error) {
	if r.Pool == nil || ctx == nil || downloadID <= 0 {
		return nil, 0, errors.New("media: pack database, context, and download id are required")
	}
	q := gen.New(r.Pool)
	ttlHours, err := q.GetDownloadZipTTLHours(ctx, downloadID)
	if err != nil {
		return nil, 0, fmt.Errorf("media: load download ZIP TTL: %w", err)
	}
	rows, err := q.ListDownloadPackItems(ctx, downloadID)
	if err != nil {
		return nil, 0, fmt.Errorf("media: load download items for pack: %w", err)
	}
	items := make([]mediaapp.PackItem, 0)
	for _, row := range rows {
		item := mediaapp.PackItem{PhotoID: row.PhotoID, Name: row.Name, BlobKey: row.BlobKey, Size: row.Bytes, SHA256: row.Sha256, Failure: row.Error}
		state := row.State
		if state != "ready" && state != "failed" {
			return nil, 0, fmt.Errorf("media: download item %d is not settled", item.PhotoID)
		}
		if state == "ready" && item.BlobKey == "" {
			return nil, 0, fmt.Errorf("media: ready download item %d has no asset", item.PhotoID)
		}
		if state == "failed" && item.Failure == "" {
			item.Failure = "download failed"
		}
		items = append(items, item)
	}
	return items, time.Duration(ttlHours) * time.Hour, nil
}

// PackedOriginals detects a committed package and lists its source blobs so a
// retry can finish cleanup without attempting to read already deleted files.
func (r Downloads) PackedOriginals(ctx context.Context, downloadID int64) ([]string, bool, error) {
	if r.Pool == nil || ctx == nil || downloadID <= 0 {
		return nil, false, errors.New("media: pack database, context, and download id are required")
	}
	q := gen.New(r.Pool)
	complete, err := q.IsDownloadPacked(ctx, downloadID)
	if err != nil {
		return nil, false, fmt.Errorf("media: check existing ZIP parts: %w", err)
	}
	if !complete {
		return nil, false, nil
	}
	originals, err := q.ListPackedOriginalKeys(ctx, downloadID)
	if err != nil {
		return nil, false, fmt.Errorf("media: load originals for ZIP cleanup: %w", err)
	}
	return originals, true, nil
}

// OriginalsInUse returns those of keys that an item of another pending
// download references through its asset. Two downloads of the same photo share
// one blob, so the first one to pack must leave it for the second.
func (r Downloads) OriginalsInUse(ctx context.Context, downloadID int64, keys []string) ([]string, error) {
	if r.Pool == nil || ctx == nil || downloadID <= 0 {
		return nil, errors.New("media: pack database, context, and download id are required")
	}
	if len(keys) == 0 {
		return nil, nil
	}
	inUse, err := gen.New(r.Pool).ListOriginalsInUse(ctx, gen.ListOriginalsInUseParams{ID: downloadID, Column2: keys})
	if err != nil {
		return nil, fmt.Errorf("media: load shared originals: %w", err)
	}
	return inUse, nil
}

// SettleItem records the final result from a download worker and enqueues the
// packer in the same transaction when this was the last unsettled item.
//
//nolint:cyclop // Settlement validates the terminal state and commits item plus queue job atomically.
func (r Downloads) SettleItem(ctx context.Context, downloadID, photoID int64, state string, assetID *int64, failure string) error {
	if r.Pool == nil || r.Jobs == nil || ctx == nil || downloadID <= 0 || photoID <= 0 || (state != "ready" && state != "failed") || (state == "ready" && (assetID == nil || *assetID <= 0)) || (state == "failed" && failure == "") {
		return errors.New("media: invalid settled download item")
	}
	tx, err := r.Pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("media: begin item settlement: %w", err)
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	q := gen.New(tx)
	if _, err := q.LockDownload(ctx, downloadID); err != nil {
		return fmt.Errorf("media: lock download for item settlement: %w", err)
	}
	affected, err := q.SettleDownloadItem(ctx, gen.SettleDownloadItemParams{DownloadID: downloadID, PhotoID: photoID, State: state, AssetID: nullableInt8(assetID), Error: failure})
	if err != nil {
		return fmt.Errorf("media: settle download item: %w", err)
	}
	if affected == 0 {
		return tx.Commit(ctx)
	}
	if err := enqueuePackIfSettled(ctx, tx, r.Jobs, downloadID); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("media: commit item settlement: %w", err)
	}
	r.publishProgress(ctx, downloadID)
	return nil
}

func (r Downloads) publishProgress(ctx context.Context, downloadID int64) {
	if r.Events == nil {
		return
	}
	progress, err := gen.New(r.Pool).GetDownloadProgress(ctx, downloadID)
	if err != nil {
		slog.WarnContext(ctx, "load download progress event failed", "download_id", downloadID, "error", err)
		return
	}
	data, _ := json.Marshal(map[string]int64{"download_id": downloadID, "completed": progress.Settled, "total": progress.Total})
	if err := r.Events.Publish(ctx, platformsse.Event{UserID: progress.UserID, Type: "download.progress", Data: data}); err != nil {
		slog.WarnContext(ctx, "publish download progress event failed", "download_id", downloadID, "error", err)
	}
}

// CompletePack records temporary part links and marks the download terminal
// in one transaction.
//
//nolint:cyclop // Completion validates the whole package and commits all links and status together.
func (r Downloads) CompletePack(ctx context.Context, downloadID int64, status string, parts []mediaapp.ZIPPart) error {
	if r.Pool == nil || ctx == nil || downloadID <= 0 || (status != "ready" && status != "ready_with_errors") || len(parts) == 0 {
		return errors.New("media: invalid ZIP completion")
	}
	tx, err := r.Pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("media: begin ZIP completion: %w", err)
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	q := gen.New(tx)
	partNumbers := make([]int, 0, len(parts))
	for _, part := range parts {
		if part.Number <= 0 || uint64(part.Number) > uint64(int32(^uint32(0)>>1)) || part.BlobKey == "" || part.Bytes < 0 || part.ExpiresAt.IsZero() {
			return errors.New("media: invalid ZIP part metadata")
		}
		partNumbers = append(partNumbers, part.Number)
		if err := q.UpsertDownloadPart(ctx, gen.UpsertDownloadPartParams{DownloadID: downloadID, PartNumber: part.Number, BlobKey: part.BlobKey, Bytes: part.Bytes, ExpiresAt: part.ExpiresAt}); err != nil {
			return fmt.Errorf("media: save ZIP part: %w", err)
		}
	}
	if err := q.DeleteStaleDownloadParts(ctx, gen.DeleteStaleDownloadPartsParams{DownloadID: downloadID, Column2: partNumbers}); err != nil {
		return fmt.Errorf("media: remove stale ZIP part metadata: %w", err)
	}
	userID, err := q.SetDownloadStatus(ctx, gen.SetDownloadStatusParams{ID: downloadID, Status: status})
	if errors.Is(err, pgx.ErrNoRows) {
		return errors.New("media: download not found")
	}
	if err != nil {
		return fmt.Errorf("media: update packed download: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("media: commit ZIP completion: %w", err)
	}
	if r.Events != nil {
		data, _ := json.Marshal(map[string]any{"download_id": downloadID, "status": status})
		if err := r.Events.Publish(ctx, platformsse.Event{UserID: userID, Type: "download.ready", Data: data}); err != nil {
			slog.WarnContext(ctx, "publish download ready event failed", "download_id", downloadID, "error", err)
		}
	}
	return nil
}

func (r Downloads) Create(ctx context.Context, download mediadomain.Download, candidates []mediaapp.DownloadItemCandidate) (mediadomain.Download, error) {
	if r.Pool == nil || r.Jobs == nil || ctx == nil {
		return mediadomain.Download{}, errors.New("media: download database, queue and context are required")
	}
	tx, err := r.Pool.Begin(ctx)
	if err != nil {
		return mediadomain.Download{}, fmt.Errorf("media: begin download: %w", err)
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	download.ID, err = gen.New(tx).InsertDownload(ctx, gen.InsertDownloadParams{UserID: download.UserID, Kind: string(download.Kind), Subject: download.Subject, CreatedAt: download.CreatedAt, ExpiresAt: download.ExpiresAt})
	if err != nil {
		return mediadomain.Download{}, fmt.Errorf("media: insert download: %w", err)
	}
	byID := candidateMap(candidates)
	keyID, err := userKeyForPendingSizes(ctx, tx, download.UserID, download.Items, byID)
	if err != nil {
		return mediadomain.Download{}, err
	}
	if err := insertDownloadItems(ctx, tx, download); err != nil {
		return mediadomain.Download{}, err
	}
	if err := enqueueDownloadJobs(ctx, tx, r.Jobs, download, byID, keyID); err != nil {
		return mediadomain.Download{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return mediadomain.Download{}, fmt.Errorf("media: commit download: %w", err)
	}
	if r.Events != nil {
		data, _ := json.Marshal(map[string]int64{"download_id": download.ID, "completed": 0, "total": int64(len(download.Items))})
		if err := r.Events.Publish(ctx, platformsse.Event{UserID: download.UserID, Type: "download.progress", Data: data}); err != nil {
			slog.WarnContext(ctx, "publish initial download progress event failed", "download_id", download.ID, "error", err)
		}
	}
	return download, nil
}

func candidateMap(candidates []mediaapp.DownloadItemCandidate) map[int64]mediaapp.DownloadItemCandidate {
	byID := make(map[int64]mediaapp.DownloadItemCandidate, len(candidates))
	for _, candidate := range candidates {
		byID[candidate.PhotoID] = candidate
	}
	return byID
}

func userKeyForPendingSizes(ctx context.Context, tx pgx.Tx, userID int64, items []mediadomain.DownloadItem, candidates map[int64]mediaapp.DownloadItemCandidate) (int64, error) {
	for _, item := range items {
		if !candidates[item.PhotoID].SizesConfirmed {
			keyID, err := gen.New(tx).FindUserFlickrKey(ctx, userID)
			if errors.Is(err, pgx.ErrNoRows) {
				return 0, mediaapp.ErrNoFlickrKey
			}
			if err != nil {
				return 0, fmt.Errorf("media: find user Flickr key: %w", err)
			}
			return keyID, nil
		}
	}
	return 0, nil
}

func insertDownloadItems(ctx context.Context, tx pgx.Tx, download mediadomain.Download) error {
	if len(download.Items) == 0 {
		return nil
	}
	rows := make([][]any, 0, len(download.Items))
	for _, item := range download.Items {
		rows = append(rows, []any{download.ID, item.PhotoID, string(item.State)})
	}
	// Hand-written exception: pgx bulk COPY, which sqlc cannot express.
	if _, err := tx.CopyFrom(ctx, pgx.Identifier{"download_items"}, []string{"download_id", "photo_id", "state"}, pgx.CopyFromRows(rows)); err != nil {
		return fmt.Errorf("media: insert download items: %w", err)
	}
	return nil
}

func enqueueDownloadJobs(ctx context.Context, tx pgx.Tx, jobs queue.JobQueue, download mediadomain.Download, candidates map[int64]mediaapp.DownloadItemCandidate, keyID int64) error {
	for _, item := range download.Items {
		candidate := candidates[item.PhotoID]
		kind, queueName := "photo.sizes", "sync"
		args := map[string]any{"photo_id": item.PhotoID, "owner_nsid": candidate.OwnerNSID, "facet": "sizes", "key_id": keyID, "class": string(quotadomain.Interactive), "dedupe_key": fmt.Sprintf("photo:%d:sizes", item.PhotoID)}
		if candidate.SizesConfirmed {
			kind, queueName = "media.fetch", "media"
			args = map[string]any{"download_id": download.ID, "photo_id": item.PhotoID}
		}
		encoded, _ := json.Marshal(args)
		if err := jobs.Enqueue(ctx, tx, queue.Job{Kind: kind, Args: encoded}, queue.Options{Queue: queueName}); err != nil {
			return fmt.Errorf("media: enqueue %s: %w", kind, err)
		}
	}
	return nil
}

// nullableInt8 maps an optional asset id to the nullable column type.
func nullableInt8(v *int64) pgtype.Int8 {
	if v == nil {
		return pgtype.Int8{}
	}
	return pgtype.Int8{Int64: *v, Valid: true}
}
