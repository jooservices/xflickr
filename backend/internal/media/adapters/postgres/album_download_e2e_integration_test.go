package postgres

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/csv"
	"fmt"
	"io"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	catalogdownloadspostgres "github.com/jooservices/xflickr/internal/catalog/adapters/downloads/postgres"
	catalogpostgres "github.com/jooservices/xflickr/internal/catalog/adapters/postgres"
	catalogapp "github.com/jooservices/xflickr/internal/catalog/app"
	"github.com/jooservices/xflickr/internal/fakeflickr"
	"github.com/jooservices/xflickr/internal/media/adapters/cdn"
	medialocal "github.com/jooservices/xflickr/internal/media/adapters/local"
	"github.com/jooservices/xflickr/internal/media/app"
	mediadomain "github.com/jooservices/xflickr/internal/media/domain"
	"github.com/jooservices/xflickr/internal/platform/db/dbtest"

	"github.com/jackc/pgx/v5/pgxpool"
)

const albumDownloadPhotos = 50

// TestAlbumOfFiftyPhotosDownloadsEndToEndAgainstFakeFlickr runs the whole
// download of one album: the request, one media.fetch per photo against the
// fake Flickr CDN, the settled items, the media.pack job, the ZIP parts and
// the owner's expiring links. Only the queue is replaced by a recorder; every
// handler is the production code.
func TestAlbumOfFiftyPhotosDownloadsEndToEndAgainstFakeFlickr(t *testing.T) {
	if os.Getenv("XFLICKR_INTEGRATION_TEST") != "1" {
		t.Skip("run make test-integration to use the configured worktree database")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Minute)
	defer cancel()
	pool := dbtest.Open(t, downloadIntegrationDatabase(t))
	base := time.Now().UnixNano()
	userID, keyID, accountID := base, base+1, base+2
	owner := fmt.Sprintf("album-e2e-%d@example.invalid", base)
	albumID := fmt.Sprintf("album-e2e-%d", base)
	photoIDs := make([]int64, albumDownloadPhotos)
	fakePhotos := make([]fakeflickr.Photo, albumDownloadPhotos)
	for i := range photoIDs {
		photoIDs[i] = base + 10 + int64(i)
		fakePhotos[i] = fakeflickr.Photo{ID: strconv.FormatInt(photoIDs[i], 10), Owner: owner, Title: fmt.Sprintf("Photo %d", i)}
	}
	cdnServer := httptest.NewServer(fakeflickr.NewServer(fakeflickr.Dataset{Photos: fakePhotos}, nil))
	defer cdnServer.Close()
	t.Cleanup(func() {
		for _, step := range []struct {
			query string
			arg   any
		}{
			{`DELETE FROM downloads WHERE user_id=$1`, userID},
			{`DELETE FROM users WHERE id=$1`, userID},
			{`DELETE FROM photos WHERE id=ANY($1::bigint[])`, photoIDs},
			{`DELETE FROM albums WHERE id=$1`, albumID},
			{`DELETE FROM people WHERE nsid=$1`, owner},
		} {
			if _, err := pool.Exec(context.Background(), step.query, step.arg); err != nil {
				t.Errorf("cleanup %q: %v", step.query, err)
			}
		}
	})
	seedAlbum(ctx, t, pool, albumSeed{userID: userID, keyID: keyID, accountID: accountID, owner: owner, albumID: albumID, photoIDs: photoIDs, cdn: cdnServer.URL})

	blobs, err := medialocal.New(filepath.Join(t.TempDir(), "blobs"), 0)
	if err != nil {
		t.Fatal(err)
	}
	fetchQueue, packQueue := &recordingQueue{}, &recordingQueue{}
	created, err := (app.Downloads{
		Catalog:    catalogapp.DownloadCatalog{Photos: catalogdownloadspostgres.Repository{Pool: pool}},
		Repository: Downloads{Pool: pool, Jobs: fetchQueue},
	}).Create(ctx, app.CreateDownloadInput{UserID: userID, Kind: mediadomain.DownloadAlbum, Subject: albumID})
	if err != nil {
		t.Fatal(err)
	}
	if len(created.Items) != albumDownloadPhotos || created.Skipped != 0 {
		t.Fatalf("created %d items and skipped %d, want %d and 0", len(created.Items), created.Skipped, albumDownloadPhotos)
	}
	if got := countJobs(fetchQueue.jobs, "media.fetch"); got != albumDownloadPhotos || countJobs(fetchQueue.jobs, "photo.sizes") != 0 {
		t.Fatalf("queued %d media.fetch and %d photo.sizes jobs, want %d and 0", got, countJobs(fetchQueue.jobs, "photo.sizes"), albumDownloadPhotos)
	}

	assets, err := catalogpostgres.New(pool)
	if err != nil {
		t.Fatal(err)
	}
	fetcher := app.ItemFetcher{
		Source:  OriginalSource{Pool: pool},
		Fetcher: &app.Fetcher{Blobs: blobs, HTTP: cdn.New(nil)},
		Assets:  assets,
		Settle:  Downloads{Pool: pool, Jobs: packQueue},
		TTL:     time.Hour,
	}
	for i, job := range fetchQueue.jobs {
		args, err := app.ParseFetchJob(job.Args)
		if err != nil {
			t.Fatalf("job %d: %v", i, err)
		}
		if err := fetcher.Run(ctx, args, false); err != nil {
			t.Fatalf("fetch photo %d: %v", args.PhotoID, err)
		}
		if packs := countJobs(packQueue.jobs, "media.pack"); (i < len(fetchQueue.jobs)-1 && packs != 0) || (i == len(fetchQueue.jobs)-1 && packs != 1) {
			t.Fatalf("after item %d of %d there are %d media.pack jobs", i+1, len(fetchQueue.jobs), packs)
		}
	}
	var ready, assetRows int
	if err := pool.QueryRow(ctx, `SELECT count(*) FILTER (WHERE state='ready'), count(asset_id) FROM download_items WHERE download_id=$1`, created.ID).Scan(&ready, &assetRows); err != nil {
		t.Fatal(err)
	}
	if ready != albumDownloadPhotos || assetRows != albumDownloadPhotos {
		t.Fatalf("ready items = %d with %d assets, want %d each", ready, assetRows, albumDownloadPhotos)
	}

	pack, err := app.ParsePackJob(packQueue.jobs[0].Args)
	if err != nil || pack.DownloadID != created.ID {
		t.Fatalf("pack job = %+v, %v", pack, err)
	}
	if err := (app.Packer{Blobs: blobs, Repo: Downloads{Pool: pool}}).Pack(ctx, pack.DownloadID); err != nil {
		t.Fatal(err)
	}

	var status string
	if err := pool.QueryRow(ctx, `SELECT status FROM downloads WHERE id=$1`, created.ID).Scan(&status); err != nil || status != "ready" {
		t.Fatalf("download status = %q, %v", status, err)
	}
	links, err := (app.DownloadPartLinks{Repository: Downloads{Pool: pool}, Blobs: blobs, TTL: 15 * time.Minute}).Get(ctx, userID, created.ID)
	if err != nil || len(links) == 0 {
		t.Fatalf("download links = %v, %v", links, err)
	}
	files, manifestRows := readZIPParts(ctx, t, pool, blobs, created.ID)
	if files != albumDownloadPhotos || manifestRows != albumDownloadPhotos {
		t.Fatalf("ZIP holds %d photos and a manifest of %d rows, want %d and %d", files, manifestRows, albumDownloadPhotos, albumDownloadPhotos)
	}
	for _, id := range photoIDs {
		var key string
		if err := pool.QueryRow(ctx, `SELECT a.blob_key FROM download_items di JOIN assets a ON a.id=di.asset_id WHERE di.download_id=$1 AND di.photo_id=$2`, created.ID, id).Scan(&key); err != nil {
			t.Fatal(err)
		}
		if _, err := blobs.Stat(ctx, key); err == nil {
			t.Errorf("original %s of photo %d still exists after packing", key, id)
		}
	}
}

type albumSeed struct {
	userID, keyID, accountID int64
	owner, albumID, cdn      string
	photoIDs                 []int64
}

func seedAlbum(ctx context.Context, t *testing.T, pool *pgxpool.Pool, s albumSeed) {
	t.Helper()
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO users(id,email,password_hash,role) VALUES($1,$2,'not-used','user')`, s.userID, s.owner)
	exec(`INSERT INTO api_keys(id,user_id,label,key_public,secret_sealed,per_hour_limit,per_second_limit,burst) VALUES($1,$2,'integration','album-e2e','{}',100,2,4)`, s.keyID, s.userID)
	exec(`INSERT INTO flickr_accounts(id,user_id,key_id,nsid,username,token_sealed,secret_sealed) VALUES($1,$2,$3,$4,'album-e2e','{}','{}')`, s.accountID, s.userID, s.keyID, s.owner)
	exec(`INSERT INTO people(nsid,username) VALUES($1,$1)`, s.owner)
	exec(`INSERT INTO albums(id,owner_nsid,title) VALUES($1,$2,'album')`, s.albumID, s.owner)
	lastUpdate := time.Now().UTC().Truncate(time.Microsecond)
	for i, id := range s.photoIDs {
		sizes := fmt.Sprintf(`[{"label":"Large 1024","source":"%s/images/%d_l.jpg"},{"label":"Original","source":"%s/images/%d.jpg"}]`, s.cdn, id, s.cdn, id)
		exec(`INSERT INTO photos(id,owner_nsid,last_update,visibility,sizes,sizes_status,sizes_checked_at,raw,content_hash) VALUES($1,$2,$3,'public',$4::jsonb,'confirmed',$3,'{}',decode(repeat('ab',32),'hex'))`, id, s.owner, lastUpdate, sizes)
		exec(`INSERT INTO album_photos(album_id,photo_id,position) VALUES($1,$2,$3)`, s.albumID, id, i)
		exec(`INSERT INTO observations(user_id,flickr_account_id,record_kind,record_id) VALUES($1,$2,'photo',$3)`, s.userID, s.accountID, strconv.FormatInt(id, 10))
	}
}

// readZIPParts opens every stored part of the download and returns how many
// photo files it holds and how many photo rows its manifest lists.
func readZIPParts(ctx context.Context, t *testing.T, pool *pgxpool.Pool, blobs app.BlobStore, downloadID int64) (files, manifestRows int) {
	t.Helper()
	rows, err := pool.Query(ctx, `SELECT blob_key FROM download_parts WHERE download_id=$1 ORDER BY part_number`, downloadID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var key string
		if err := rows.Scan(&key); err != nil {
			t.Fatal(err)
		}
		blob, err := blobs.Get(ctx, key)
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(blob)
		if closeErr := blob.Close(); closeErr != nil {
			t.Errorf("close ZIP part %s: %v", key, closeErr)
		}
		if err != nil {
			t.Fatal(err)
		}
		archive, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
		if err != nil {
			t.Fatal(err)
		}
		for _, entry := range archive.File {
			if entry.Name != "manifest.csv" {
				files++
				continue
			}
			manifestRows += manifestPhotoRows(t, entry)
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return files, manifestRows
}

func manifestPhotoRows(t *testing.T, entry *zip.File) int {
	t.Helper()
	reader, err := entry.Open()
	if err != nil {
		t.Fatal(err)
	}
	records, err := csv.NewReader(reader).ReadAll()
	if closeErr := reader.Close(); closeErr != nil {
		t.Errorf("close manifest.csv: %v", closeErr)
	}
	if err != nil {
		t.Fatal(err)
	}
	if len(records) == 0 || strings.Join(records[0], ",") != "photo_id,file,sha256,failure" {
		t.Fatalf("manifest header = %v", records)
	}
	return len(records) - 1
}
