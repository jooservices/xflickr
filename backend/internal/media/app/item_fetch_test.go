package app_test

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	catalog "github.com/jooservices/xflickr/internal/catalog/domain"
	"github.com/jooservices/xflickr/internal/media/app"
)

type stubSource struct {
	url string
	err error
}

func (s stubSource) OriginalURL(context.Context, int64, int64) (string, error) { return s.url, s.err }

type stubFetcher struct {
	key, checksum string
	size          int64
	err           error
	calls         []string
}

func (f *stubFetcher) Fetch(_ context.Context, source string, _ ...int64) (string, string, int64, error) {
	f.calls = append(f.calls, source)
	return f.key, f.checksum, f.size, f.err
}

type stubAssets struct {
	created []catalog.Asset
	err     error
}

func (a *stubAssets) CreateAsset(_ context.Context, asset catalog.Asset) (catalog.Asset, error) {
	if a.err != nil {
		return catalog.Asset{}, a.err
	}
	asset.ID = 900 + int64(len(a.created))
	a.created = append(a.created, asset)
	return asset, nil
}

type settled struct {
	downloadID, photoID int64
	state               string
	assetID             *int64
	failure             string
}

type stubSettler struct{ got []settled }

func (s *stubSettler) SettleItem(_ context.Context, downloadID, photoID int64, state string, assetID *int64, failure string) error {
	s.got = append(s.got, settled{downloadID, photoID, state, assetID, failure})
	return nil
}

var fixedNow = time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)

func newItemFetcher(source stubSource, fetcher *stubFetcher, assets *stubAssets, settler *stubSettler) app.ItemFetcher {
	return app.ItemFetcher{Source: source, Fetcher: fetcher, Assets: assets, Settle: settler, TTL: 24 * time.Hour, Now: func() time.Time { return fixedNow }}
}

func TestItemFetcherStoresOriginalRecordsAssetAndSettlesReady(t *testing.T) {
	checksum := strings.Repeat("ab", 32)
	fetcher := &stubFetcher{key: "originals/abc", checksum: checksum, size: 1234}
	assets, settler := &stubAssets{}, &stubSettler{}

	err := newItemFetcher(stubSource{url: "https://cdn.example/o.jpg"}, fetcher, assets, settler).Run(t.Context(), app.FetchJob{DownloadID: 7, PhotoID: 42}, false)
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if len(fetcher.calls) != 1 || fetcher.calls[0] != "https://cdn.example/o.jpg" {
		t.Fatalf("fetch calls = %v", fetcher.calls)
	}
	if len(assets.created) != 1 {
		t.Fatalf("assets created = %d, want 1", len(assets.created))
	}
	asset := assets.created[0]
	wantSum, _ := hex.DecodeString(checksum)
	if asset.PhotoID != 42 || asset.SizeLabel != "original" || asset.BlobKey != "originals/abc" || asset.Bytes != 1234 || hex.EncodeToString(asset.SHA256) != hex.EncodeToString(wantSum) || !asset.ExpiresAt.Equal(fixedNow.Add(24*time.Hour)) {
		t.Fatalf("asset = %+v", asset)
	}
	if len(settler.got) != 1 || settler.got[0].state != "ready" || settler.got[0].downloadID != 7 || settler.got[0].photoID != 42 || settler.got[0].assetID == nil || *settler.got[0].assetID != asset.ID {
		t.Fatalf("settled = %+v", settler.got)
	}
}

func TestItemFetcherFailsTheItemWhenThereIsNoOriginalSize(t *testing.T) {
	fetcher := &stubFetcher{}
	settler := &stubSettler{}
	err := newItemFetcher(stubSource{err: app.ErrNoOriginalSize}, fetcher, &stubAssets{}, settler).Run(t.Context(), app.FetchJob{DownloadID: 7, PhotoID: 42}, false)
	if err != nil {
		t.Fatalf("Run() error = %v, want the failure recorded on the item instead", err)
	}
	if len(fetcher.calls) != 0 {
		t.Fatalf("fetched %v although there is no original size", fetcher.calls)
	}
	if len(settler.got) != 1 || settler.got[0].state != "failed" || settler.got[0].failure != "original_unavailable" || settler.got[0].assetID != nil {
		t.Fatalf("settled = %+v", settler.got)
	}
}

func TestItemFetcherFailsTheItemWhenTheFetchGivesUp(t *testing.T) {
	settler := &stubSettler{}
	assets := &stubAssets{}
	err := newItemFetcher(stubSource{url: "https://cdn.example/o.jpg"}, &stubFetcher{err: fmt.Errorf("%w (3): CDN returned HTTP 503", app.ErrFetchExhausted)}, assets, settler).Run(t.Context(), app.FetchJob{DownloadID: 7, PhotoID: 42}, false)
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if len(assets.created) != 0 {
		t.Fatalf("recorded an asset for a failed fetch: %+v", assets.created)
	}
	if len(settler.got) != 1 || settler.got[0].state != "failed" || settler.got[0].failure != "fetch_failed" {
		t.Fatalf("settled = %+v", settler.got)
	}
}

func TestItemFetcherReturnsCancellationWithoutSettling(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	settler := &stubSettler{}
	err := newItemFetcher(stubSource{url: "https://cdn.example/o.jpg"}, &stubFetcher{err: context.Canceled}, &stubAssets{}, settler).Run(ctx, app.FetchJob{DownloadID: 7, PhotoID: 42}, false)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Run() error = %v, want context canceled so the queue retries", err)
	}
	if len(settler.got) != 0 {
		t.Fatalf("settled a cancelled item: %+v", settler.got)
	}
}

func TestItemFetcherReturnsInfrastructureErrorsForRetry(t *testing.T) {
	boom := errors.New("database down")
	cases := map[string]app.ItemFetcher{
		"source lookup": newItemFetcher(stubSource{err: boom}, &stubFetcher{}, &stubAssets{}, &stubSettler{}),
		"asset record":  newItemFetcher(stubSource{url: "https://cdn.example/o.jpg"}, &stubFetcher{key: "k", checksum: strings.Repeat("ab", 32), size: 1}, &stubAssets{err: boom}, &stubSettler{}),
		"blob storage":  newItemFetcher(stubSource{url: "https://cdn.example/o.jpg"}, &stubFetcher{err: boom}, &stubAssets{}, &stubSettler{}),
	}
	for name, fetcher := range cases {
		if err := fetcher.Run(t.Context(), app.FetchJob{DownloadID: 7, PhotoID: 42}, false); !errors.Is(err, boom) {
			t.Errorf("%s: Run() error = %v, want %v", name, err, boom)
		}
	}
}

func TestParseFetchJobValidatesThePayload(t *testing.T) {
	job, err := app.ParseFetchJob([]byte(`{"download_id":7,"photo_id":42}`))
	if err != nil || job.DownloadID != 7 || job.PhotoID != 42 {
		t.Fatalf("ParseFetchJob() = %+v, %v", job, err)
	}
	for _, bad := range []string{`{`, `{"download_id":0,"photo_id":42}`, `{"download_id":7,"photo_id":0}`} {
		if _, err := app.ParseFetchJob([]byte(bad)); err == nil {
			t.Errorf("ParseFetchJob(%s) accepted an invalid payload", bad)
		}
	}
}

func TestItemFetcherSettlesTheItemWhenTheLastAttemptFailsOnInfrastructure(t *testing.T) {
	boom := errors.New("blob store unavailable")
	settler := &stubSettler{}
	err := newItemFetcher(stubSource{url: "https://cdn.example/o.jpg"}, &stubFetcher{err: boom}, &stubAssets{}, settler).Run(t.Context(), app.FetchJob{DownloadID: 7, PhotoID: 42}, true)
	if !errors.Is(err, boom) {
		t.Fatalf("Run() error = %v, want the infrastructure error kept for the queue log", err)
	}
	if len(settler.got) != 1 || settler.got[0].state != "failed" || settler.got[0].failure != "fetch_failed" {
		t.Fatalf("the item was left unsettled: %+v", settler.got)
	}
}

func TestItemFetcherKeepsTheContextErrorOnTheLastAttempt(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	settler := &stubSettler{}
	err := newItemFetcher(stubSource{err: errors.New("lookup failed")}, &stubFetcher{}, &stubAssets{}, settler).Run(ctx, app.FetchJob{DownloadID: 7, PhotoID: 42}, true)
	if err == nil || len(settler.got) != 0 {
		t.Fatalf("Run() = %v, settled %+v; a cancelled job must not settle the item", err, settler.got)
	}
}
