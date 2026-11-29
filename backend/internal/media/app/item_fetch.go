package app

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	catalog "github.com/jooservices/xflickr/internal/catalog/domain"
)

const (
	originalSizeLabel   = "original"
	failureNoOriginal   = "original_unavailable"
	failureFetchGaveUp  = "fetch_failed"
	defaultOriginalTTL  = 24 * time.Hour
	itemStateReady      = "ready"
	itemStateFailed     = "failed"
	fetchJobInvalidText = "media: invalid fetch job"
)

// ErrNoOriginalSize reports that a photo has no downloadable original size.
var ErrNoOriginalSize = errors.New("media: photo has no original size")

// FetchJob is the durable queue payload for downloading one photo of a download.
type FetchJob struct {
	DownloadID int64 `json:"download_id"`
	PhotoID    int64 `json:"photo_id"`
}

// ParseFetchJob validates a media.fetch queue payload.
func ParseFetchJob(data []byte) (FetchJob, error) {
	var job FetchJob
	if err := json.Unmarshal(data, &job); err != nil || job.DownloadID <= 0 || job.PhotoID <= 0 {
		return FetchJob{}, errors.New(fetchJobInvalidText)
	}
	return job, nil
}

// OriginalSource finds the CDN URL of a photo's original size. It returns
// ErrNoOriginalSize when the recorded sizes hold none.
type OriginalSource interface {
	OriginalURL(ctx context.Context, downloadID, photoID int64) (string, error)
}

// OriginalFetcher streams one CDN file into temporary storage and returns its
// blob key, lowercase hex SHA-256 checksum and byte count.
type OriginalFetcher interface {
	Fetch(ctx context.Context, source string, expected ...int64) (string, string, int64, error)
}

// AssetRecorder stores the metadata of a fetched temporary file.
type AssetRecorder interface {
	CreateAsset(ctx context.Context, asset catalog.Asset) (catalog.Asset, error)
}

// ItemSettler records the final state of one download item and queues the
// packer when it was the last unsettled item.
type ItemSettler interface {
	SettleItem(ctx context.Context, downloadID, photoID int64, state string, assetID *int64, failure string) error
}

// ItemFetcher downloads the original of one photo of a download. The fetcher
// retries transport failures itself, so a failure it reports is final for the
// item; infrastructure errors are returned so the queue retries the job.
type ItemFetcher struct {
	Source  OriginalSource
	Fetcher OriginalFetcher
	Assets  AssetRecorder
	Settle  ItemSettler
	// TTL bounds how long the stored original may live before the cleaner
	// removes it; zero means 24 hours.
	TTL time.Duration
	Now func() time.Time
}

// Run fetches, records and settles the photo of job. lastAttempt is true when
// the queue will not retry the job: a failure that is not the photo's own is
// then recorded on the item instead of leaving the download waiting forever.
func (f ItemFetcher) Run(ctx context.Context, job FetchJob, lastAttempt bool) error {
	source, err := f.Source.OriginalURL(ctx, job.DownloadID, job.PhotoID)
	if errors.Is(err, ErrNoOriginalSize) {
		return f.fail(ctx, job, failureNoOriginal)
	}
	if err != nil {
		return f.retryOrFail(ctx, job, lastAttempt, fmt.Errorf("media: look up original of photo %d: %w", job.PhotoID, err))
	}
	key, checksum, size, err := f.Fetcher.Fetch(ctx, source)
	if err != nil {
		return f.fetchFailure(ctx, job, lastAttempt, err)
	}
	asset, err := f.record(ctx, job.PhotoID, key, checksum, size)
	if err != nil {
		return f.retryOrFail(ctx, job, lastAttempt, err)
	}
	return f.Settle.SettleItem(ctx, job.DownloadID, job.PhotoID, itemStateReady, &asset.ID, "")
}

// fetchFailure separates the CDN giving up on this file, which fails the item,
// from storage or wiring errors, which the queue retries.
func (f ItemFetcher) fetchFailure(ctx context.Context, job FetchJob, lastAttempt bool, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if errors.Is(err, ErrFetchExhausted) {
		return f.fail(ctx, job, failureFetchGaveUp)
	}
	return f.retryOrFail(ctx, job, lastAttempt, err)
}

func (f ItemFetcher) retryOrFail(ctx context.Context, job FetchJob, lastAttempt bool, err error) error {
	if !lastAttempt || ctx.Err() != nil {
		return err
	}
	return errors.Join(err, f.fail(ctx, job, failureFetchGaveUp))
}

func (f ItemFetcher) fail(ctx context.Context, job FetchJob, reason string) error {
	return f.Settle.SettleItem(ctx, job.DownloadID, job.PhotoID, itemStateFailed, nil, reason)
}

func (f ItemFetcher) record(ctx context.Context, photoID int64, key, checksum string, size int64) (catalog.Asset, error) {
	sum, err := hex.DecodeString(checksum)
	if err != nil {
		return catalog.Asset{}, fmt.Errorf("media: decode checksum of photo %d: %w", photoID, err)
	}
	now := time.Now().UTC()
	if f.Now != nil {
		now = f.Now().UTC()
	}
	ttl := f.TTL
	if ttl <= 0 {
		ttl = defaultOriginalTTL
	}
	asset, err := f.Assets.CreateAsset(ctx, catalog.Asset{PhotoID: photoID, SizeLabel: originalSizeLabel, SHA256: sum, Bytes: size, BlobKey: key, ExpiresAt: now.Add(ttl)})
	if err != nil {
		return catalog.Asset{}, fmt.Errorf("media: record asset of photo %d: %w", photoID, err)
	}
	return asset, nil
}
