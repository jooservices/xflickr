package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	catalogpostgres "github.com/jooservices/xflickr/internal/catalog/adapters/postgres"
	catalog "github.com/jooservices/xflickr/internal/catalog/domain"
	"github.com/jooservices/xflickr/internal/platform/config"
	"github.com/jooservices/xflickr/internal/platform/db/dbtest"
	"github.com/jooservices/xflickr/internal/platform/queue"
	quotaapp "github.com/jooservices/xflickr/internal/quota/app"
	quotadomain "github.com/jooservices/xflickr/internal/quota/domain"
	scheduleriver "github.com/jooservices/xflickr/internal/schedule/adapters/river"
	scheduleapp "github.com/jooservices/xflickr/internal/schedule/app"
	"github.com/jooservices/xflickr/pkg/flickr"
)

func TestSizesRiverHandlerWithPostgresAndFakeFlickr(t *testing.T) {
	if os.Getenv("XFLICKR_INTEGRATION_TEST") != "1" {
		t.Skip("run make test-integration to use the configured worktree database")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	pool := dbtest.Open(t, sizesIntegrationDatabase(t))
	repository, err := catalogpostgres.New(pool)
	if err != nil {
		t.Fatal(err)
	}

	base := time.Now().UnixNano()
	testQueue := fmt.Sprintf("sizes_%d", base)
	photoIDs := []int64{base, base + 1, base + 2, base + 3, base + 4}
	owner := fmt.Sprintf("sizes-integration-%d@example.invalid", base)
	if _, err := pool.Exec(ctx, `INSERT INTO people (nsid, username) VALUES ($1, $1)`, owner); err != nil {
		t.Fatal(err)
	}
	var userID int64
	if err := pool.QueryRow(ctx, `INSERT INTO users(email,password_hash,role) VALUES($1,'test','user') RETURNING id`, owner+"@integration.invalid").Scan(&userID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO crawl_interests(user_id,person_nsid,depth,via,starred) VALUES($1,$2,0,'integration',true)`, userID, owner); err != nil {
		t.Fatal(err)
	}
	// An owner is eligible for background photo work only when a user who follows it has a valid API key.
	if _, err := pool.Exec(ctx, `INSERT INTO api_keys(user_id,label,key_public,secret_sealed,per_hour_limit,per_second_limit,burst,status)
		VALUES($1,'eligible',$2,'{}',3600,4,5,'valid')`, userID, fmt.Sprintf("sizes-%d", base)); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM river_job WHERE args->'args'->>'photo_id' = ANY($1)`, []string{fmt.Sprint(photoIDs[0]), fmt.Sprint(photoIDs[1]), fmt.Sprint(photoIDs[2]), fmt.Sprint(photoIDs[3]), fmt.Sprint(photoIDs[4])})
		_, _ = pool.Exec(context.Background(), `DELETE FROM photos WHERE owner_nsid=$1`, owner)
		_, _ = pool.Exec(context.Background(), `DELETE FROM users WHERE id=$1`, userID)
		_, _ = pool.Exec(context.Background(), `DELETE FROM people WHERE nsid=$1`, owner)
	})

	checkedAt := time.Now().UTC().Truncate(time.Microsecond)
	lastUpdate := checkedAt.Add(-time.Hour)
	insertPhoto := func(id int64, status catalog.SizesStatus, checked *time.Time) {
		t.Helper()
		if _, err := pool.Exec(ctx, `INSERT INTO photos (id, owner_nsid, last_update, visibility, sizes, sizes_status, sizes_checked_at, raw, content_hash)
			VALUES ($1,$2,$3,'public','[]'::jsonb,$4,$5,'{}',decode(repeat('ab',32),'hex'))`, id, owner, lastUpdate, string(status), checked); err != nil {
			t.Fatal(err)
		}
	}
	insertPhoto(photoIDs[0], catalog.SizesProvisional, nil)

	var mu sync.Mutex
	calls := map[string]int{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			t.Errorf("parse fake Flickr request: %v", err)
			http.Error(w, "bad form", http.StatusBadRequest)
			return
		}
		if got := r.Form.Get("method"); got != "flickr.photos.getSizes" {
			t.Errorf("Flickr method = %q, want flickr.photos.getSizes", got)
		}
		photoID := r.Form.Get("photo_id")
		mu.Lock()
		calls[photoID]++
		attempt := calls[photoID]
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if photoID == fmt.Sprint(photoIDs[2]) {
			_, _ = w.Write([]byte(`{"stat":"fail","code":1,"message":"Photo not found"}`))
			return
		}
		if photoID == fmt.Sprint(photoIDs[3]) && attempt == 1 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		_, _ = w.Write([]byte(`{"stat":"ok","sizes":{"size":[{"label":"Original","width":100,"height":80,"source":"https://example.test/original","media":"photo"}]}}`))
	}))
	defer server.Close()
	flickrClient := flickr.NewClient(server.URL, server.Client(), flickr.EventObserverFunc(func(string, map[string]any) {}))
	client := riverSizesClient{client: flickrClient}
	handler := Sizes{Store: repository, Flickr: client, Now: func() time.Time { return checkedAt }}
	adapter, err := queue.NewRiver(pool, map[string]int{testQueue: 1})
	if err != nil {
		t.Fatal(err)
	}
	processed := make(chan error, 2*len(photoIDs))
	if err := adapter.RegisterWithOptions(scheduleriver.PhotoJobKind, func(ctx context.Context, job queue.Job) error {
		args, err := ParseSizesJob(job.Args)
		if err == nil {
			err = handler.Handle(ctx, args)
		}
		processed <- err
		return err
	}, queue.Options{Queue: testQueue, MaxAttempts: 2, Backoff: 5 * time.Millisecond}); err != nil {
		t.Fatal(err)
	}
	// River's listener must outlive the operation deadline. Canceling its start
	// context before Stop makes the notifier retry a canceled connection forever.
	runCtx, cancelRun := context.WithCancel(context.Background())
	startupTimeout := time.AfterFunc(30*time.Second, cancelRun)
	startErr := adapter.Start(runCtx)
	startupTimeout.Stop()
	if startErr != nil {
		cancelRun()
		t.Fatal(startErr)
	}
	t.Cleanup(func() {
		stopCtx, cancelStop := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancelStop()
		if err := adapter.Stop(stopCtx); err != nil {
			t.Errorf("stop River adapter: %v", err)
		}
		select {
		case <-adapter.Stopped():
		case <-stopCtx.Done():
			t.Errorf("River adapter did not stop: %v", stopCtx.Err())
		}
		cancelRun()
	})
	enqueuer := scheduleriver.PhotoEnqueuer{Pool: pool, Jobs: adapter, ReadyCap: 2, Options: queue.Options{Queue: testQueue, MaxAttempts: 2, Backoff: 5 * time.Millisecond}}
	lane := scheduleapp.PhotoLane{Selector: catalogpostgres.PhotoLane{Pool: pool}, Keys: integrationPhotoKeys{}, Queue: enqueuer}

	enqueue := func(photoID int64) {
		t.Helper()
		args, err := json.Marshal(SizesJob{PhotoID: photoID, KeyID: 99, Class: string(quotadomain.Photo)})
		if err != nil {
			t.Fatal(err)
		}
		tx, err := pool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if err := adapter.Enqueue(ctx, tx, queue.Job{Kind: scheduleriver.PhotoJobKind, Args: args}, queue.Options{Queue: testQueue, MaxAttempts: 2, Backoff: 5 * time.Millisecond}); err != nil {
			_ = tx.Rollback(context.Background())
			t.Fatal(err)
		}
		if err := tx.Commit(ctx); err != nil {
			t.Fatal(err)
		}
	}
	waitJob := func(wantErr bool) {
		t.Helper()
		select {
		case err := <-processed:
			if (err != nil) != wantErr {
				t.Fatalf("photo.sizes result = %v, want error=%t", err, wantErr)
			}
		case <-ctx.Done():
			t.Fatalf("wait for photo.sizes job: %v", ctx.Err())
		}
	}

	ids, err := lane.Next(ctx, 1)
	if err != nil || len(ids) != 1 || ids[0] != photoIDs[0] {
		t.Fatalf("photo lane Next() = %v, %v; want provisional photo %d", ids, err, photoIDs[0])
	}
	waitJob(false)
	var storedSizes []byte
	var storedStatus string
	var storedChecked time.Time
	if err := pool.QueryRow(ctx, `SELECT sizes, sizes_status, sizes_checked_at FROM photos WHERE id=$1`, photoIDs[0]).Scan(&storedSizes, &storedStatus, &storedChecked); err != nil {
		t.Fatal(err)
	}
	var sizes []flickr.PhotoSize
	if err := json.Unmarshal(storedSizes, &sizes); err != nil || len(sizes) != 1 || sizes[0].Label != "Original" {
		t.Fatalf("stored sizes = %s, %v", storedSizes, err)
	}
	if storedStatus != string(catalog.SizesConfirmed) || !storedChecked.Equal(checkedAt) {
		t.Fatalf("stored outcome = %s at %s", storedStatus, storedChecked)
	}
	if ids, err := lane.Next(ctx, 1); err != nil || len(ids) != 0 {
		t.Fatalf("photo lane after confirmation = %v, %v; want no work", ids, err)
	}
	unchangedChecked := lastUpdate
	insertPhoto(photoIDs[1], catalog.SizesConfirmed, &unchangedChecked)
	staleChecked := lastUpdate.Add(-time.Minute)
	insertPhoto(photoIDs[2], catalog.SizesConfirmed, &staleChecked)

	enqueue(photoIDs[1])
	waitJob(false)
	enqueue(photoIDs[2])
	waitJob(false)
	insertPhoto(photoIDs[3], catalog.SizesProvisional, nil)
	enqueue(photoIDs[3])
	waitJob(true)
	waitJob(false)
	mu.Lock()
	confirmedCalls, skippedCalls, missingCalls, transientCalls := calls[fmt.Sprint(photoIDs[0])], calls[fmt.Sprint(photoIDs[1])], calls[fmt.Sprint(photoIDs[2])], calls[fmt.Sprint(photoIDs[3])]
	mu.Unlock()
	if confirmedCalls != 1 || skippedCalls != 0 || missingCalls != 1 || transientCalls != 2 {
		t.Fatalf("fake Flickr calls: confirmed=%d skipped=%d stale-missing=%d transient-retry=%d", confirmedCalls, skippedCalls, missingCalls, transientCalls)
	}
	if err := pool.QueryRow(ctx, `SELECT sizes, sizes_status, sizes_checked_at FROM photos WHERE id=$1`, photoIDs[2]).Scan(&storedSizes, &storedStatus, &storedChecked); err != nil {
		t.Fatal(err)
	}
	if string(storedSizes) != `[]` || storedStatus != string(catalog.SizesConfirmed) || !storedChecked.Equal(staleChecked) {
		t.Fatalf("anonymous not-found changed global sizes = %s, %s at %s", storedSizes, storedStatus, storedChecked)
	}
	if err := pool.QueryRow(ctx, `SELECT sizes_status FROM photos WHERE id=$1`, photoIDs[3]).Scan(&storedStatus); err != nil {
		t.Fatal(err)
	}
	if storedStatus != string(catalog.SizesConfirmed) {
		t.Fatalf("transient size result = %s, want confirmed after retry", storedStatus)
	}

	// A restricted listing is classified locally and skips anonymous Flickr
	// calls without changing globally shared sizes.
	insertPhoto(photoIDs[4], catalog.SizesProvisional, nil)
	if _, err := pool.Exec(ctx, `UPDATE photos SET server=$2 WHERE id=$1`, photoIDs[4], catalog.RestrictedPlaceholderServer); err != nil {
		t.Fatal(err)
	}
	enqueue(photoIDs[4])
	waitJob(false)
	enqueue(photoIDs[4])
	waitJob(false)
	var placeholderChecked *time.Time
	if err := pool.QueryRow(ctx, `SELECT sizes, sizes_status, sizes_checked_at FROM photos WHERE id=$1`, photoIDs[4]).Scan(&storedSizes, &storedStatus, &placeholderChecked); err != nil {
		t.Fatal(err)
	}
	if string(storedSizes) != `[]` || storedStatus != string(catalog.SizesProvisional) || placeholderChecked != nil {
		t.Fatalf("placeholder changed global sizes = %s, %s at %v", storedSizes, storedStatus, placeholderChecked)
	}
	mu.Lock()
	placeholderCalls := calls[fmt.Sprint(photoIDs[4])]
	mu.Unlock()
	if placeholderCalls != 0 {
		t.Fatalf("placeholder made %d HTTP requests", placeholderCalls)
	}
}

func TestPhotoLaneRunsOptionalFacetForAccountConfirmedPhoto(t *testing.T) {
	if os.Getenv("XFLICKR_INTEGRATION_TEST") != "1" {
		t.Skip("set XFLICKR_INTEGRATION_TEST=1 to use this worktree's configured PostgreSQL database")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	pool := dbtest.Open(t, sizesIntegrationDatabase(t))
	repository, err := catalogpostgres.New(pool)
	if err != nil {
		t.Fatal(err)
	}
	base := time.Now().UnixNano() % 1_000_000_000
	suffix := fmt.Sprintf("facet-lane-%d", time.Now().UnixNano())
	owner := suffix + "-owner"
	var userID, keyID, accountID int64
	if _, err := pool.Exec(ctx, `INSERT INTO people(nsid,username) VALUES($1,$1)`, owner); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `INSERT INTO users(email,password_hash,role) VALUES($1,'integration-hash','user') RETURNING id`, suffix+"@example.test").Scan(&userID); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `INSERT INTO api_keys(user_id,label,key_public,secret_sealed,per_hour_limit,per_second_limit,burst,status)
		VALUES($1,'facet-lane',$2,'{}',3600,4,5,'valid') RETURNING id`, userID, suffix+"-key").Scan(&keyID); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `INSERT INTO flickr_accounts(user_id,key_id,nsid,username,token_sealed,secret_sealed,status)
		VALUES($1,$2,$3,'facet-lane','{}','{}','ok') RETURNING id`, userID, keyID, owner).Scan(&accountID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO crawl_interests(user_id,person_nsid,depth,via,starred)
		VALUES($1,$2,0,'connected_account',true)`, userID, owner); err != nil {
		t.Fatal(err)
	}
	updatedAt := time.Now().UTC().Truncate(time.Microsecond)
	if _, err := pool.Exec(ctx, `INSERT INTO photos(id,owner_nsid,server,last_update,visibility,sizes,sizes_status,raw,content_hash)
		VALUES($1,$2,'1234',$3,'public','[]'::jsonb,'provisional','{}',decode(repeat('ab',32),'hex'))`, base, owner, updatedAt); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO photo_account_sizes(photo_id,account_id,photo_updated_at,photo_visibility,sizes,sizes_status,sizes_checked_at)
		VALUES($1,$2,$3,'public','[]'::jsonb,'confirmed',$3)`, base, accountID, updatedAt); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = pool.Exec(bg, `DELETE FROM photos WHERE id=$1`, base)
		_, _ = pool.Exec(bg, `DELETE FROM users WHERE id=$1`, userID)
		_, _ = pool.Exec(bg, `DELETE FROM people WHERE nsid=$1`, owner)
	})

	refs, err := (catalogpostgres.PhotoLane{Pool: pool}).Select(ctx, 1000, 0, []string{"info"})
	if err != nil {
		t.Fatal(err)
	}
	var selected bool
	for _, ref := range refs {
		if ref.ID == base && ref.Facet == PhotoInfoFacet {
			selected = true
		}
	}
	if !selected {
		t.Fatalf("photo lane did not select info for account-confirmed photo %d: %+v", base, refs)
	}

	client := &photoFacetClientFake{info: flickr.PhotoInfo{ID: fmt.Sprint(base), Title: flickr.Content("confirmed by account")}}
	worker := PhotoFacets{Store: repository, Flickr: client, Now: func() time.Time { return updatedAt.Add(time.Minute) }}
	if err := worker.Handle(ctx, PhotoFacetJob{PhotoID: base, KeyID: keyID, Facet: PhotoInfoFacet}); err != nil {
		t.Fatalf("process account-confirmed photo facet: %v", err)
	}
	if client.infoCalls != 1 {
		t.Fatalf("worker made %d info calls for account-confirmed photo, want 1", client.infoCalls)
	}
	var data []byte
	if err := pool.QueryRow(ctx, `SELECT data FROM photo_info WHERE photo_id=$1`, base).Scan(&data); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "confirmed by account") {
		t.Fatalf("stored photo info = %s, want the fetched account-confirmed facet", data)
	}
}

func TestPhotoFacetsResumeAndSkipWithPostgres(t *testing.T) {
	if os.Getenv("XFLICKR_INTEGRATION_TEST") != "1" {
		t.Skip("set XFLICKR_INTEGRATION_TEST=1 to use this worktree's configured PostgreSQL database")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	pool := dbtest.Open(t, sizesIntegrationDatabase(t))
	repository, err := catalogpostgres.New(pool)
	if err != nil {
		t.Fatal(err)
	}
	photoID := time.Now().UnixNano() % 1_000_000_000
	owner := fmt.Sprintf("facet-resume-%d", time.Now().UnixNano())
	updatedAt := time.Now().UTC().Truncate(time.Microsecond)
	if _, err := pool.Exec(ctx, `INSERT INTO people(nsid,username) VALUES($1,$1)`, owner); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO photos(id,owner_nsid,last_update,visibility,sizes_status,sizes_checked_at,raw,content_hash)
		VALUES($1,$2,$3,'public','confirmed',$3,'{}',decode(repeat('ab',32),'hex'))`, photoID, owner, updatedAt); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM photos WHERE id=$1`, photoID)
		_, _ = pool.Exec(context.Background(), `DELETE FROM people WHERE nsid=$1`, owner)
	})

	client := &photoFacetClientFake{comments: commentPages(3), failAtPage: 3, failWith: NewQuotaWaitError(errors.New("quota exceeded"), time.Minute)}
	worker := PhotoFacets{Store: repository, Flickr: client, Now: func() time.Time { return updatedAt.Add(time.Minute) }}
	job := PhotoFacetJob{PhotoID: photoID, KeyID: 1, Facet: PhotoCommentsFacet}
	var waiting *QuotaWaitError
	if err := worker.Handle(ctx, job); !errors.As(err, &waiting) {
		t.Fatalf("first attempt error = %v, want a quota wait", err)
	}
	var nextPage int
	if err := pool.QueryRow(ctx, `SELECT next_page FROM photo_facet_progress WHERE photo_id=$1 AND facet='comments'`, photoID).Scan(&nextPage); err != nil || nextPage != 3 {
		t.Fatalf("saved next page = %d err=%v, want 3", nextPage, err)
	}

	client.failAtPage, client.pagesAsked = 0, nil
	if err := worker.Handle(ctx, job); err != nil || len(client.pagesAsked) != 1 || client.pagesAsked[0] != 3 {
		t.Fatalf("second attempt err=%v pages=%v, want only page 3", err, client.pagesAsked)
	}
	var stored, leftover int
	if err := pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM photo_comments WHERE photo_id=$1), (SELECT count(*) FROM photo_facet_progress WHERE photo_id=$1)`, photoID).Scan(&stored, &leftover); err != nil || stored != 3 || leftover != 0 {
		t.Fatalf("stored comments=%d leftover progress=%d err=%v, want 3 and 0", stored, leftover, err)
	}

	client.pagesAsked = nil
	if err := worker.Handle(ctx, job); err != nil || len(client.pagesAsked) != 0 {
		t.Fatalf("completed version err=%v pages=%v, want no Flickr call", err, client.pagesAsked)
	}
}

type riverSizesClient struct{ client *flickr.Client }

type integrationPhotoKeys struct{}

func (integrationPhotoKeys) Choose(_ context.Context, _ string, class quotadomain.Class) (quotaapp.KeyID, error) {
	if class != quotadomain.Photo {
		return 0, fmt.Errorf("photo lane class = %q", class)
	}
	return 99, nil
}

func (integrationPhotoKeys) Available(_ context.Context, _ string, keyID quotaapp.KeyID, class quotadomain.Class) (bool, error) {
	return keyID == 99 && class == quotadomain.Photo, nil
}

func (c riverSizesClient) GetSizes(ctx context.Context, _ int64, photoID string) ([]flickr.PhotoSize, error) {
	return c.client.PhotosGetSizes(ctx, flickr.Credentials{APIKey: "integration-key"}, photoID)
}

func (c riverSizesClient) GetSizesClass(ctx context.Context, keyID int64, photoID string, class quotadomain.Class) ([]flickr.PhotoSize, error) {
	if class != quotadomain.Photo {
		return nil, fmt.Errorf("sizes quota class = %q", class)
	}
	return c.GetSizes(ctx, keyID, photoID)
}

func sizesIntegrationDatabase(t *testing.T) config.DBConfig {
	t.Helper()
	_, sourceFile, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("locate sizes integration test source")
	}
	root := filepath.Clean(filepath.Join(filepath.Dir(sourceFile), "../../../../"))
	dbConfig, err := config.LoadDatabaseWithDotEnv(filepath.Join(root, ".env"))
	if err != nil {
		t.Fatalf("load test database settings: %v", err)
	}
	return dbConfig
}
