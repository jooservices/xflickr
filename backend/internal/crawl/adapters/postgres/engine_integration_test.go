package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	catalogpg "github.com/jooservices/xflickr/internal/catalog/adapters/postgres"
	catalog "github.com/jooservices/xflickr/internal/catalog/domain"
	"github.com/jooservices/xflickr/internal/crawl/app"
	"github.com/jooservices/xflickr/internal/crawl/domain"
	"github.com/jooservices/xflickr/internal/crawl/facets"
	"github.com/jooservices/xflickr/internal/platform/config"
	"github.com/jooservices/xflickr/internal/platform/db/dbtest"
	settingsdomain "github.com/jooservices/xflickr/internal/settings/domain"
	"github.com/jooservices/xflickr/pkg/flickr"
)

var errSimulatedCrash = errors.New("simulated crash before commit")

type intFacet struct{ name string }

func (f intFacet) Name() string      { return f.name }
func (f intFacet) Lane() domain.Lane { return domain.LanePerson }
func (f intFacet) Plan(_ context.Context, p domain.Person) []domain.WorkSpec {
	return []domain.WorkSpec{{Subject: p.NSID, Method: "flickr.people.getPhotos"}}
}

func (f intFacet) Handle(_ context.Context, page domain.Page) (domain.Result, error) {
	return domain.Result{
		People:       []catalog.Person{{NSID: page.Item.Subject, Username: "u-" + page.Item.Subject}},
		Observations: []domain.Observation{{Kind: "person.seen", Subject: page.Item.Subject}},
		Discoveries:  []domain.Discovery{{NSID: page.Item.Subject + "-child", Via: "contact"}},
		HasMore:      page.Number < 2,
	}, nil
}

type intKeys struct{}

func (intKeys) Choose(context.Context, string, domain.Lane) (int64, error) { return 1, nil }

type intPermit struct{}

func (intPermit) Done(error) error { return nil }

type intGovernor struct{}

func (intGovernor) Acquire(context.Context, int64, domain.Lane) (app.Permit, time.Duration, error) {
	return intPermit{}, 0, nil
}

type intFlickr struct {
	calls int
	err   error
}

func (f *intFlickr) Call(context.Context, app.Request) (json.RawMessage, error) {
	f.calls++
	return json.RawMessage(`{}`), f.err
}

type galleryCursorFlickr struct {
	responses map[string]json.RawMessage
	requests  []app.Request
}

func (f *galleryCursorFlickr) Call(_ context.Context, request app.Request) (json.RawMessage, error) {
	f.requests = append(f.requests, request)
	response, ok := f.responses[request.Params["continuation"]]
	if !ok {
		return nil, fmt.Errorf("unexpected gallery continuation %q", request.Params["continuation"])
	}
	return response, nil
}

type reconcileIntFlickr struct{ responses map[string]json.RawMessage }

func (f reconcileIntFlickr) Call(_ context.Context, request app.Request) (json.RawMessage, error) {
	key := request.Method + ":" + request.Params["page"]
	response, ok := f.responses[key]
	if !ok {
		return nil, fmt.Errorf("unexpected reconciliation request %s", key)
	}
	return response, nil
}

type intSettings struct{}

func (intSettings) Effective(context.Context, int64) (settingsdomain.Effective, error) {
	return settingsdomain.Effective{MaxDepth: 3}, nil
}

// crashOnce runs the whole commit callback and then fails, so the transaction
// rolls back after every write — a crash between the call and the commit.
type crashOnce struct {
	inner   app.UnitOfWork
	crashes int
}

func (c *crashOnce) Do(ctx context.Context, fn func(app.Writers) error) error {
	if c.crashes > 0 {
		c.crashes--
		return c.inner.Do(ctx, func(w app.Writers) error {
			if err := fn(w); err != nil {
				return err
			}
			return errSimulatedCrash
		})
	}
	return c.inner.Do(ctx, fn)
}

func openEngineTestPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	if os.Getenv("XFLICKR_INTEGRATION_TEST") != "1" {
		t.Skip("set XFLICKR_INTEGRATION_TEST=1 to use this worktree's configured PostgreSQL database")
	}
	_, source, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("locate integration test source")
	}
	root := filepath.Clean(filepath.Join(filepath.Dir(source), "../../../../../"))
	dbConfig, err := config.LoadDatabaseWithDotEnv(filepath.Join(root, ".env"))
	if err != nil {
		t.Fatalf("load worktree database configuration: %v", err)
	}
	return dbtest.Open(t, dbConfig)
}

func count(t *testing.T, ctx context.Context, pool *pgxpool.Pool, query string, args ...any) int {
	t.Helper()
	var n int
	if err := pool.QueryRow(ctx, query, args...).Scan(&n); err != nil {
		t.Fatalf("count: %v", err)
	}
	return n
}

type startSnapshot struct {
	ctid      string
	other     []byte
	state     string
	updatedAt time.Time
}

func readStartSnapshot(t *testing.T, ctx context.Context, tx pgx.Tx, id int64) startSnapshot {
	t.Helper()
	var snapshot startSnapshot
	err := tx.QueryRow(ctx, `SELECT ctid::text, to_jsonb(w) - 'state' - 'updated_at', state, updated_at
		FROM work_items AS w WHERE id = $1`, id).Scan(
		&snapshot.ctid, &snapshot.other, &snapshot.state, &snapshot.updatedAt)
	if err != nil {
		t.Fatalf("read work item %d: %v", id, err)
	}
	return snapshot
}

func TestStartAvoidsRedundantRunningUpdate(t *testing.T) {
	pool := openEngineTestPool(t)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	userID := insertInterestTestUser(t, ctx, pool)
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tx.Rollback(context.Background()) })

	suffix := fmt.Sprintf("start-transition-%d", time.Now().UnixNano())
	cases := []struct {
		state   string
		started bool
	}{
		{state: "ready", started: true},
		{state: "running", started: true},
		{state: "pending"},
		{state: "waiting"},
		{state: "done"},
		{state: "failed"},
	}
	ids := make(map[string]int64, len(cases))
	for _, test := range cases {
		var id int64
		err := tx.QueryRow(ctx, `INSERT INTO work_items
			(kind, subject_key, state, updated_at, last_error, attempts, cursor, user_id)
			VALUES ('start_transition', $1, $2, now() - interval '1 hour', 'preserved', 2, '{"page":7}', $3)
			RETURNING id`, suffix+"-"+test.state, test.state, userID).Scan(&id)
		if err != nil {
			t.Fatalf("insert %s work item: %v", test.state, err)
		}
		ids[test.state] = id
	}

	engine := &Engine{conn: tx}
	for _, test := range cases {
		t.Run(test.state, func(t *testing.T) {
			id := ids[test.state]
			before := readStartSnapshot(t, ctx, tx, id)
			started, err := engine.Start(ctx, id)
			if err != nil || started != test.started {
				t.Fatalf("Start(%d) = %v, %v; want %v, nil", id, started, err, test.started)
			}
			after := readStartSnapshot(t, ctx, tx, id)
			if string(after.other) != string(before.other) {
				t.Errorf("other columns changed: %s -> %s", before.other, after.other)
			}
			if test.state == "ready" {
				if after.state != "running" || !after.updatedAt.After(before.updatedAt) || after.ctid == before.ctid {
					t.Errorf("ready transition before=%+v after=%+v", before, after)
				}
				return
			}
			if after.state != before.state || !after.updatedAt.Equal(before.updatedAt) || after.ctid != before.ctid {
				t.Errorf("unexpected row change before=%+v after=%+v", before, after)
			}
		})
	}

	const missingID = int64(-416)
	if started, err := engine.Start(ctx, missingID); err != nil || started {
		t.Fatalf("Start(missing ID) = %v, %v; want false, nil", started, err)
	}
	var exists bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM work_items WHERE id = $1)`, missingID).Scan(&exists); err != nil {
		t.Fatal(err)
	}
	if exists {
		t.Fatal("missing ID unexpectedly exists")
	}
}

func TestStartSerializesConcurrentTransitions(t *testing.T) {
	pool := openEngineTestPool(t)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	userID := insertInterestTestUser(t, ctx, pool)
	suffix := fmt.Sprintf("start-lock-%d", time.Now().UnixNano())
	var id int64
	if err := pool.QueryRow(ctx, `INSERT INTO work_items(kind, subject_key, state, user_id)
		VALUES ('start_lock', $1, 'ready', $2) RETURNING id`, suffix, userID).Scan(&id); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = pool.Exec(context.Background(), `DELETE FROM work_items WHERE id = $1`, id) })

	first, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = first.Rollback(context.Background()) })
	if _, err := first.Exec(ctx, `UPDATE work_items SET state = 'pending' WHERE id = $1`, id); err != nil {
		t.Fatal(err)
	}

	second, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(second.Release)
	var processID int32
	if err := second.QueryRow(ctx, `SELECT pg_backend_pid()`).Scan(&processID); err != nil {
		t.Fatal(err)
	}
	type startResult struct {
		started bool
		err     error
	}
	started := make(chan struct{})
	result := make(chan startResult, 1)
	go func() {
		close(started)
		value, startErr := (&Engine{conn: second}).Start(ctx, id)
		result <- startResult{started: value, err: startErr}
	}()
	<-started
	waitForStartLock(t, ctx, pool, processID)

	committed := make(chan struct{})
	if err := first.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	close(committed)
	got := <-result
	select {
	case <-committed:
	default:
		t.Fatal("Start completed before the locking transaction committed")
	}
	if got.err != nil || got.started {
		t.Fatalf("Start after committed pending transition = %v, %v; want false, nil", got.started, got.err)
	}
	var state string
	if err := pool.QueryRow(ctx, `SELECT state FROM work_items WHERE id = $1`, id).Scan(&state); err != nil {
		t.Fatal(err)
	}
	if state != "pending" {
		t.Fatalf("committed state = %q, want pending", state)
	}
}

func waitForStartLock(t *testing.T, ctx context.Context, pool *pgxpool.Pool, processID int32) {
	t.Helper()
	for {
		var waiting bool
		err := pool.QueryRow(ctx, `SELECT EXISTS (
			SELECT 1 FROM pg_stat_activity
			WHERE pid = $1 AND state = 'active' AND wait_event_type = 'Lock'
		)`, processID).Scan(&waiting)
		if err != nil {
			t.Fatalf("observe Start row-lock wait: %v", err)
		}
		if waiting {
			return
		}
		select {
		case <-ctx.Done():
			t.Fatalf("Start did not wait on the locked row: %v", ctx.Err())
		default:
			runtime.Gosched()
		}
	}
}

func TestEngineCrashBetweenCallAndCommitRerunsSafely(t *testing.T) {
	pool := openEngineTestPool(t)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	userID := insertInterestTestUser(t, ctx, pool)
	suffix := fmt.Sprintf("%d", time.Now().UnixNano())
	subject := "engine-" + suffix
	kind := "engine_" + suffix
	cursor, _ := json.Marshal(domain.Cursor{Page: 1, Method: "flickr.people.getPhotos"})
	var itemID int64
	if err := pool.QueryRow(ctx, `INSERT INTO work_items (kind, subject_key, user_id, state, depth, cursor) VALUES ($1, $2, $3, 'ready', 0, $4) RETURNING id`, kind, subject, userID, cursor).Scan(&itemID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM work_items WHERE user_id = $1`, userID)
		_, _ = pool.Exec(context.Background(), `DELETE FROM people WHERE nsid LIKE $1`, subject+"%")
	})

	store, err := NewEngine(pool, func(c Conn) app.CatalogWriter {
		repo, repoErr := catalogpg.New(c)
		if repoErr != nil {
			t.Fatal(repoErr)
		}
		return repo
	})
	if err != nil {
		t.Fatal(err)
	}
	registry := app.NewRegistry()
	if err := registry.Register(intFacet{name: kind}); err != nil {
		t.Fatal(err)
	}
	flickrCalls := &intFlickr{}
	crash := &crashOnce{inner: store, crashes: 1}
	engine := &app.Engine{Registry: registry, Store: store, Units: crash, Keys: intKeys{}, Governor: intGovernor{}, Flickr: flickrCalls, Settings: intSettings{}}

	if err := engine.Handle(ctx, itemID); !errors.Is(err, errSimulatedCrash) {
		t.Fatalf("first run err = %v, want the simulated crash", err)
	}
	if n := count(t, ctx, pool, `SELECT count(*) FROM people WHERE nsid LIKE $1`, subject+"%"); n != 0 {
		t.Fatalf("rolled back run left %d people", n)
	}
	if n := count(t, ctx, pool, `SELECT count(*) FROM crawl_observations WHERE work_item_id = $1`, itemID); n != 0 {
		t.Fatalf("rolled back run left %d observations", n)
	}
	var state string
	var page int
	readItem := func() {
		if err := pool.QueryRow(ctx, `SELECT state, (cursor->>'page')::int FROM work_items WHERE id = $1`, itemID).Scan(&state, &page); err != nil {
			t.Fatal(err)
		}
	}
	if readItem(); state != "running" || page != 1 {
		t.Fatalf("after crash state=%s page=%d, want running page 1", state, page)
	}

	if err := engine.Handle(ctx, itemID); err != nil {
		t.Fatalf("rerun: %v", err)
	}
	if readItem(); state != "pending" || page != 2 {
		t.Fatalf("after page 1 state=%s page=%d, want pending page 2", state, page)
	}
	if n := count(t, ctx, pool, `SELECT count(*) FROM crawl_interests WHERE user_id = $1 AND person_nsid = $2 AND depth = 1`, userID, subject+"-child"); n != 1 {
		t.Fatalf("child interest count = %d", n)
	}
	if n := count(t, ctx, pool, `SELECT count(*) FROM work_items WHERE user_id = $1 AND subject_key = $2 AND depth = 1`, userID, subject+"-child"); n != 1 {
		t.Fatalf("child work count = %d", n)
	}

	// The scheduler dispatches page 2, then a duplicate job for the finished item is a no-op.
	if _, err := pool.Exec(ctx, `UPDATE work_items SET state = 'ready' WHERE id = $1`, itemID); err != nil {
		t.Fatal(err)
	}
	if err := engine.Handle(ctx, itemID); err != nil {
		t.Fatal(err)
	}
	if n := count(t, ctx, pool, `SELECT count(*) FROM crawl_observations WHERE work_item_id = $1`, itemID); n != 2 {
		t.Fatalf("observations = %d, want page 1 and page 2 once each", n)
	}
	if readItem(); state != "done" {
		t.Fatalf("after last page state = %s, want done", state)
	}
	before := count(t, ctx, pool, `SELECT count(*) FROM work_items WHERE user_id = $1`, userID)
	callsBefore := flickrCalls.calls
	if err := engine.Handle(ctx, itemID); err != nil {
		t.Fatal(err)
	}
	if after := count(t, ctx, pool, `SELECT count(*) FROM work_items WHERE user_id = $1`, userID); after != before || flickrCalls.calls != callsBefore {
		t.Fatalf("a finished item changed state: items %d -> %d, calls %d -> %d", before, after, callsBefore, flickrCalls.calls)
	}
}

func TestGalleryCursorStoredAtomicallyWithPage(t *testing.T) {
	pool := openEngineTestPool(t)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	userID := insertInterestTestUser(t, ctx, pool)
	suffix := fmt.Sprintf("%d", time.Now().UnixNano())
	subject, galleryID := "gallery-atomic-"+suffix, "gallery-atomic-"+suffix
	owner := subject + "-owner"
	spec := facets.Galleries{}.Plan(ctx, domain.Person{NSID: subject})[0]
	cursor, err := json.Marshal(domain.NewCursor(spec))
	if err != nil {
		t.Fatal(err)
	}
	var itemID int64
	if err := pool.QueryRow(ctx, `INSERT INTO work_items (kind, subject_key, user_id, state, depth, cursor) VALUES ('galleries', $1, $2, 'ready', 0, $3) RETURNING id`, subject, userID, cursor).Scan(&itemID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM work_items WHERE id=$1`, itemID)
		_, _ = pool.Exec(context.Background(), `DELETE FROM galleries WHERE id=$1`, galleryID)
		_, _ = pool.Exec(context.Background(), `DELETE FROM people WHERE nsid=$1`, owner)
	})
	store, err := NewEngine(pool, func(c Conn) app.CatalogWriter {
		repo, repoErr := catalogpg.New(c)
		if repoErr != nil {
			t.Fatal(repoErr)
		}
		return repo
	})
	if err != nil {
		t.Fatal(err)
	}
	registry := app.NewRegistry()
	if err := registry.Register(facets.Galleries{}); err != nil {
		t.Fatal(err)
	}
	flickr := &galleryCursorFlickr{responses: map[string]json.RawMessage{
		"0": json.RawMessage(fmt.Sprintf(`{"galleries":{"continuation":"opaque-next","gallery":[{"id":%q,"owner":%q,"count_photos":"2"}]}}`, galleryID, owner)),
	}}
	crash := &crashOnce{inner: store, crashes: 1}
	engine := &app.Engine{Registry: registry, Store: store, Units: crash, Keys: intKeys{}, Governor: intGovernor{}, Flickr: flickr, Settings: intSettings{}}

	if err := engine.Handle(ctx, itemID); !errors.Is(err, errSimulatedCrash) {
		t.Fatalf("first run error = %v, want simulated crash", err)
	}
	var state string
	var rawCursor []byte
	if err := pool.QueryRow(ctx, `SELECT state, cursor FROM work_items WHERE id=$1`, itemID).Scan(&state, &rawCursor); err != nil {
		t.Fatal(err)
	}
	stored, err := domain.ParseCursor(rawCursor)
	if err != nil || stored.Continuation != "0" || stored.Page != 1 || state != "running" {
		t.Fatalf("after rollback state=%s cursor=%+v err=%v", state, stored, err)
	}
	if n := count(t, ctx, pool, `SELECT count(*) FROM galleries WHERE id=$1`, galleryID); n != 0 {
		t.Fatalf("rolled back page left %d gallery rows", n)
	}
	if len(flickr.requests) != 1 || flickr.requests[0].Params["continuation"] != "0" {
		t.Fatalf("calls after crash = %+v", flickr.requests)
	}
	if _, err := pool.Exec(ctx, `UPDATE work_items SET state='ready' WHERE id=$1`, itemID); err != nil {
		t.Fatal(err)
	}
	if err := engine.Handle(ctx, itemID); err != nil {
		t.Fatalf("retry: %v", err)
	}
	if len(flickr.requests) != 2 || flickr.requests[1].Params["continuation"] != "0" {
		t.Fatalf("retry did not repeat the uncommitted page: %+v", flickr.requests)
	}
	if err := pool.QueryRow(ctx, `SELECT cursor FROM work_items WHERE id=$1`, itemID).Scan(&rawCursor); err != nil {
		t.Fatal(err)
	}
	stored, err = domain.ParseCursor(rawCursor)
	if err != nil || stored.Continuation != "opaque-next" || stored.Page != 2 {
		t.Fatalf("committed cursor = %+v, %v", stored, err)
	}
	if n := count(t, ctx, pool, `SELECT count(*) FROM galleries WHERE id=$1`, galleryID); n != 1 {
		t.Fatalf("committed page has %d gallery rows, want 1", n)
	}
}

func TestGalleryScanResumesFromStoredCursor(t *testing.T) {
	pool := openEngineTestPool(t)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	userID := insertInterestTestUser(t, ctx, pool)
	suffix := fmt.Sprintf("%d", time.Now().UnixNano())
	subject := "gallery-scan-" + suffix
	owner := subject + "-owner"
	galleryIDs := []string{"gallery-scan-1-" + suffix, "gallery-scan-2-" + suffix, "gallery-scan-3-" + suffix}
	responses := map[string]json.RawMessage{}
	for index, id := range galleryIDs {
		continuation := "-1"
		if index < len(galleryIDs)-1 {
			continuation = fmt.Sprintf("opaque-page-%d", index+2)
		}
		requestCursor := "0"
		if index > 0 {
			requestCursor = fmt.Sprintf("opaque-page-%d", index+1)
		}
		responses[requestCursor] = json.RawMessage(fmt.Sprintf(`{"galleries":{"pages":1,"continuation":%q,"gallery":[{"id":%q,"owner":%q,"count_photos":"1"}]}}`, continuation, id, owner))
	}
	spec := facets.Galleries{}.Plan(ctx, domain.Person{NSID: subject})[0]
	cursor, err := json.Marshal(domain.NewCursor(spec))
	if err != nil {
		t.Fatal(err)
	}
	var itemID int64
	if err := pool.QueryRow(ctx, `INSERT INTO work_items (kind, subject_key, user_id, state, depth, cursor) VALUES ('galleries', $1, $2, 'ready', 0, $3) RETURNING id`, subject, userID, cursor).Scan(&itemID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM work_items WHERE id=$1`, itemID)
		_, _ = pool.Exec(context.Background(), `DELETE FROM galleries WHERE id LIKE $1`, "gallery-scan-%-"+suffix)
		_, _ = pool.Exec(context.Background(), `DELETE FROM people WHERE nsid=$1`, owner)
	})
	store, err := NewEngine(pool, func(c Conn) app.CatalogWriter {
		repo, repoErr := catalogpg.New(c)
		if repoErr != nil {
			t.Fatal(repoErr)
		}
		return repo
	})
	if err != nil {
		t.Fatal(err)
	}
	registry := app.NewRegistry()
	if err := registry.Register(facets.Galleries{}); err != nil {
		t.Fatal(err)
	}
	flickr := &galleryCursorFlickr{responses: responses}
	engine := &app.Engine{Registry: registry, Store: store, Units: store, Keys: intKeys{}, Governor: intGovernor{}, Flickr: flickr, Settings: intSettings{}}
	for index := range galleryIDs {
		if index > 0 {
			if _, err := pool.Exec(ctx, `UPDATE work_items SET state='ready' WHERE id=$1`, itemID); err != nil {
				t.Fatal(err)
			}
		}
		if err := engine.Handle(ctx, itemID); err != nil {
			t.Fatalf("page %d: %v", index+1, err)
		}
	}
	if len(flickr.requests) != len(galleryIDs) {
		t.Fatalf("Flickr calls = %d, want %d", len(flickr.requests), len(galleryIDs))
	}
	wantCursors := []string{"0", "opaque-page-2", "opaque-page-3"}
	for index, request := range flickr.requests {
		if request.Params["continuation"] != wantCursors[index] || request.Params["page"] != "" {
			t.Fatalf("request %d params = %#v", index+1, request.Params)
		}
	}
	if n := count(t, ctx, pool, `SELECT count(*) FROM galleries WHERE id LIKE $1`, "gallery-scan-%-"+suffix); n != len(galleryIDs) {
		t.Fatalf("stored gallery count = %d, want %d", n, len(galleryIDs))
	}
	var state string
	if err := pool.QueryRow(ctx, `SELECT state FROM work_items WHERE id=$1`, itemID).Scan(&state); err != nil || state != domain.StateDone {
		t.Fatalf("work item state = %q, %v", state, err)
	}
}

func TestRecoverableFlickrFailureKeepsWorkItemPending(t *testing.T) {
	cases := []struct {
		name      string
		cause     error
		start     int
		wantState string
		wantTries int
		wantWait  time.Duration
		wantError string
	}{
		{name: "first rate limit", cause: flickr.ErrRateLimited, start: 0, wantState: "pending", wantTries: 1, wantWait: 30 * time.Second, wantError: "rate limited"},
		{name: "second service unavailable", cause: flickr.ErrServiceUnavailable, start: 1, wantState: "pending", wantTries: 2, wantWait: time.Minute, wantError: "service unavailable"},
		{name: "backoff is capped", cause: flickr.ErrRateLimited, start: 6, wantState: "pending", wantTries: 7, wantWait: app.MaxRetryDelay, wantError: "rate limited"},
		{name: "budget exhausted fails with a reason", cause: flickr.ErrRateLimited, start: 19, wantState: "failed", wantTries: 19, wantError: "after 20 attempts"},
		{name: "resource denied 98 is terminal", cause: &flickr.CallError{Kind: errors.Join(flickr.ErrResourceDenied, flickr.ErrPermission), Code: 98, Message: "Permission denied"}, start: 2, wantState: "failed", wantTries: 2, wantError: "unavailable: flickr: Permission denied (code 98)"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			pool := openEngineTestPool(t)
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			defer cancel()
			userID := insertInterestTestUser(t, ctx, pool)
			suffix := fmt.Sprintf("%d", time.Now().UnixNano())
			subject := "retry-" + suffix
			kind := "retry_" + suffix
			cursor, _ := json.Marshal(domain.Cursor{Page: 3, Method: "flickr.people.getPhotos", Params: map[string]string{"user_id": subject}})
			var itemID int64
			if err := pool.QueryRow(ctx, `INSERT INTO work_items (kind, subject_key, user_id, state, depth, attempts, cursor) VALUES ($1, $2, $3, 'ready', 0, $5, $4) RETURNING id`, kind, subject, userID, cursor, tc.start).Scan(&itemID); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _, _ = pool.Exec(context.Background(), `DELETE FROM work_items WHERE id=$1`, itemID) })
			store, err := NewEngine(pool, func(c Conn) app.CatalogWriter {
				repo, repoErr := catalogpg.New(c)
				if repoErr != nil {
					t.Fatal(repoErr)
				}
				return repo
			})
			if err != nil {
				t.Fatal(err)
			}
			registry := app.NewRegistry()
			if err := registry.Register(intFacet{name: kind}); err != nil {
				t.Fatal(err)
			}
			engine := &app.Engine{Registry: registry, Store: store, Units: store, Keys: intKeys{}, Governor: intGovernor{}, Flickr: &intFlickr{err: tc.cause}, Settings: intSettings{}, Timing: app.Timing{MaxAttempts: 5, RecoverableMaxAttempts: 20, Backoff: 30 * time.Second}}
			before := time.Now().Truncate(time.Microsecond)
			if err := engine.Handle(ctx, itemID); err != nil {
				t.Fatal(err)
			}
			var state string
			var attempts int
			var gotCursor []byte
			var lastError *string
			var notBefore time.Time
			if err := pool.QueryRow(ctx, `SELECT state, attempts, cursor, last_error, not_before FROM work_items WHERE id=$1`, itemID).Scan(&state, &attempts, &gotCursor, &lastError, &notBefore); err != nil {
				t.Fatal(err)
			}
			parsed, err := domain.ParseCursor(gotCursor)
			if err != nil {
				t.Fatal(err)
			}
			if lastError == nil || !strings.Contains(*lastError, tc.wantError) {
				t.Fatalf("last_error = %v, want it to contain %q", lastError, tc.wantError)
			}
			if tc.wantWait > 0 {
				if wait := notBefore.Sub(before); wait < tc.wantWait-time.Second || wait > tc.wantWait+10*time.Second {
					t.Fatalf("not_before is %s ahead, want about %s", wait, tc.wantWait)
				}
			}
			if state != tc.wantState || attempts != tc.wantTries || parsed.Page != 3 || parsed.Params["user_id"] != subject {
				t.Fatalf("state=%s attempts=%d cursor=%+v; want %s/%d with original page/subject", state, attempts, parsed, tc.wantState, tc.wantTries)
			}
		})
	}
}

func TestReconcileTombstonesOnlySafeMissingRowsAndPublishesVisibilityChanges(t *testing.T) {
	pool := openEngineTestPool(t)
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	userID := insertInterestTestUser(t, ctx, pool)
	ownerUserID := insertInterestTestUser(t, ctx, pool)
	suffix := fmt.Sprintf("%d", time.Now().UnixNano())
	person := "reconcile-owner-" + suffix
	photoIDs := []int64{time.Now().UnixNano(), time.Now().UnixNano() + 1, time.Now().UnixNano() + 2}
	scannedAt := time.Now().UTC().Add(-time.Minute).Truncate(time.Second)
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM work_items WHERE user_id=ANY($1::bigint[])`, []int64{userID, ownerUserID})
		_, _ = pool.Exec(context.Background(), `DELETE FROM crawl_interests WHERE user_id=ANY($1::bigint[]) AND person_nsid=$2`, []int64{userID, ownerUserID}, person)
		_, _ = pool.Exec(context.Background(), `DELETE FROM favorites WHERE person_nsid=$1`, person)
		_, _ = pool.Exec(context.Background(), `DELETE FROM outbox_events WHERE topic='photo.visibility_changed' AND key=ANY($1)`, []string{fmt.Sprint(photoIDs[0])})
		_, _ = pool.Exec(context.Background(), `DELETE FROM photos WHERE id=ANY($1::bigint[])`, photoIDs)
		_, _ = pool.Exec(context.Background(), `DELETE FROM people WHERE nsid=$1`, person)
	})

	catalogRepository, err := catalogpg.New(pool)
	if err != nil {
		t.Fatal(err)
	}
	if err := catalogRepository.UpsertPeople(ctx, []catalog.Person{{NSID: person, Username: person}}); err != nil {
		t.Fatal(err)
	}
	photos := []catalog.Photo{
		{ID: photoIDs[0], OwnerNSID: person, LastUpdate: time.Now().UTC(), Visibility: catalog.VisibilityPublic, Raw: []byte(`{"id":"present"}`)},
		{ID: photoIDs[1], OwnerNSID: person, LastUpdate: time.Now().UTC(), Visibility: catalog.VisibilityPublic, Raw: []byte(`{"id":"missing-public"}`)},
		{ID: photoIDs[2], OwnerNSID: person, LastUpdate: time.Now().UTC(), Visibility: catalog.VisibilityPrivate, Raw: []byte(`{"id":"missing-private"}`)},
	}
	if err := catalogRepository.UpsertPhotos(ctx, photos); err != nil {
		t.Fatal(err)
	}
	if err := catalogRepository.UpsertFavoritesBatch(ctx, []catalogpg.Favorite{{PersonNSID: person, PhotoID: photoIDs[1], FaveDate: scannedAt.Add(-24 * time.Hour), SeenAt: scannedAt.Add(-2 * time.Minute)}}); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE photos SET last_seen_at=$2 WHERE id=ANY($1::bigint[])`, photoIDs, scannedAt.Add(-2*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO crawl_interests(user_id,person_nsid,depth,via,last_reconciled_at) VALUES($1,$2,0,'test',$3)`, userID, person, scannedAt.Add(-31*24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	var ownerKeyID int64
	if err := pool.QueryRow(ctx, `INSERT INTO api_keys(user_id,label,key_public,secret_sealed,per_hour_limit,per_second_limit,burst) VALUES($1,'reconcile test key',$2,'{}',3600,4,5) RETURNING id`, ownerUserID, "reconcile-key-"+suffix).Scan(&ownerKeyID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO flickr_accounts(user_id,key_id,nsid,username,token_sealed,secret_sealed) VALUES($1,$2,$3,'owner','{}','{}')`, ownerUserID, ownerKeyID, person); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO crawl_interests(user_id,person_nsid,depth,via,last_reconciled_at) VALUES($1,$2,0,'test',$3)`, ownerUserID, person, scannedAt.Add(-31*24*time.Hour)); err != nil {
		t.Fatal(err)
	}

	photoResponse := json.RawMessage(fmt.Sprintf(`{"photos":{"page":1,"pages":1,"perpage":500,"photo":[{"id":%q,"owner":%q,"dateupload":"1700000000","lastupdate":"1700000100","ispublic":0,"isfriend":1,"isfamily":0}]}}`, fmt.Sprint(photoIDs[0]), person))
	flickr := reconcileIntFlickr{responses: map[string]json.RawMessage{
		"flickr.people.getPhotos:1":  photoResponse,
		"flickr.favorites.getList:1": json.RawMessage(`{"photos":{"page":1,"pages":0,"perpage":500,"photo":[]}}`),
	}}
	cursor, err := json.Marshal(domain.Cursor{Page: 1, Method: "flickr.people.getPhotos", CheckpointAt: scannedAt.Unix(), Params: map[string]string{"user_id": person, "per_page": "500", "extras": app.ReconcilePhotoExtras}})
	if err != nil {
		t.Fatal(err)
	}
	var itemID int64
	if err := pool.QueryRow(ctx, `INSERT INTO work_items(kind,subject_key,user_id,state,depth,cursor) VALUES('reconcile',$1,$2,'ready',0,$3) RETURNING id`, person, userID, cursor).Scan(&itemID); err != nil {
		t.Fatal(err)
	}
	store, err := NewEngine(pool, func(conn Conn) app.CatalogWriter {
		repository, repositoryErr := catalogpg.New(conn)
		if repositoryErr != nil {
			t.Fatal(repositoryErr)
		}
		return repository
	})
	if err != nil {
		t.Fatal(err)
	}
	registry := app.NewRegistry()
	if err := registry.Register(facets.Reconcile{}); err != nil {
		t.Fatal(err)
	}
	engine := &app.Engine{Registry: registry, Store: store, Units: store, Keys: intKeys{}, Governor: intGovernor{}, Flickr: flickr, Settings: intSettings{}}
	if err := engine.Handle(ctx, itemID); err != nil {
		t.Fatalf("photo reconciliation page: %v", err)
	}
	if _, err := pool.Exec(ctx, `UPDATE work_items SET state='ready' WHERE id=$1`, itemID); err != nil {
		t.Fatal(err)
	}
	if err := engine.Handle(ctx, itemID); err != nil {
		t.Fatalf("favorite reconciliation page: %v", err)
	}

	var publicTombstone, privateTombstone *time.Time
	var presentVisibility string
	if err := pool.QueryRow(ctx, `SELECT tombstoned_at FROM photos WHERE id=$1`, photoIDs[1]).Scan(&publicTombstone); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `SELECT tombstoned_at FROM photos WHERE id=$1`, photoIDs[2]).Scan(&privateTombstone); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `SELECT visibility FROM photos WHERE id=$1`, photoIDs[0]).Scan(&presentVisibility); err != nil {
		t.Fatal(err)
	}
	if publicTombstone == nil || privateTombstone != nil || presentVisibility != string(catalog.VisibilityFriends) {
		t.Fatalf("reconcile results public tombstone=%v private tombstone=%v present visibility=%q", publicTombstone, privateTombstone, presentVisibility)
	}
	var eventPayload []byte
	if err := pool.QueryRow(ctx, `SELECT payload FROM outbox_events WHERE topic='photo.visibility_changed' AND key=$1`, fmt.Sprint(photoIDs[0])).Scan(&eventPayload); err != nil {
		t.Fatalf("visibility change event: %v", err)
	}
	var event struct {
		PhotoID int64  `json:"photo_id"`
		Owner   string `json:"owner_nsid"`
		From    string `json:"from"`
		To      string `json:"to"`
	}
	if err := json.Unmarshal(eventPayload, &event); err != nil || event.PhotoID != photoIDs[0] || event.Owner != person || event.From != "public" || event.To != "friends" {
		t.Fatalf("visibility event=%+v payload=%s err=%v", event, eventPayload, err)
	}
	var removedAt *time.Time
	if err := pool.QueryRow(ctx, `SELECT removed_at FROM favorites WHERE person_nsid=$1 AND photo_id=$2`, person, photoIDs[1]).Scan(&removedAt); err != nil || removedAt != nil {
		t.Fatalf("non-owner scan changed favorite removal state: removed_at=%v err=%v", removedAt, err)
	}
	if got, err := catalogRepository.ListFavorites(ctx, person, nil, 20); err != nil || len(got.Items) != 1 {
		t.Fatalf("default favorite list=%+v err=%v", got, err)
	}
	var reconciledAt time.Time
	if err := pool.QueryRow(ctx, `SELECT last_reconciled_at FROM crawl_interests WHERE user_id=$1 AND person_nsid=$2`, userID, person).Scan(&reconciledAt); err != nil || !reconciledAt.After(scannedAt) {
		t.Fatalf("reconcile completion timestamp=%s err=%v", reconciledAt, err)
	}

	ownerCheckpoint := time.Now().UTC().Truncate(time.Second)
	if _, err := pool.Exec(ctx, `UPDATE photos SET last_seen_at=$2 WHERE id=$1`, photoIDs[0], ownerCheckpoint.Add(-30*time.Minute)); err != nil {
		t.Fatal(err)
	}
	ownerCursor, err := json.Marshal(domain.Cursor{Page: 1, Method: "flickr.people.getPhotos", CheckpointAt: ownerCheckpoint.Unix(), Params: map[string]string{"user_id": person, "per_page": "500", "extras": app.ReconcilePhotoExtras}})
	if err != nil {
		t.Fatal(err)
	}
	var ownerItemID int64
	if err := pool.QueryRow(ctx, `INSERT INTO work_items(kind,subject_key,user_id,state,depth,cursor) VALUES('reconcile',$1,$2,'ready',0,$3) RETURNING id`, person, ownerUserID, ownerCursor).Scan(&ownerItemID); err != nil {
		t.Fatal(err)
	}
	if err := engine.Handle(ctx, ownerItemID); err != nil {
		t.Fatalf("owner photo reconciliation page: %v", err)
	}
	var confirmedAt time.Time
	if err := pool.QueryRow(ctx, `SELECT last_seen_at FROM photos WHERE id=$1`, photoIDs[0]).Scan(&confirmedAt); err != nil || !confirmedAt.Equal(ownerCheckpoint) {
		t.Fatalf("present unchanged photo was not confirmed at checkpoint: seen=%s checkpoint=%s err=%v", confirmedAt, ownerCheckpoint, err)
	}
	if _, err := pool.Exec(ctx, `UPDATE work_items SET state='ready' WHERE id=$1`, ownerItemID); err != nil {
		t.Fatal(err)
	}
	if err := engine.Handle(ctx, ownerItemID); err != nil {
		t.Fatalf("owner favorite reconciliation page: %v", err)
	}
	var presentTombstone *time.Time
	if err := pool.QueryRow(ctx, `SELECT tombstoned_at FROM photos WHERE id=$1`, photoIDs[0]).Scan(&presentTombstone); err != nil || presentTombstone != nil {
		t.Fatalf("owner scan tombstoned a present unchanged photo: tombstoned_at=%v err=%v", presentTombstone, err)
	}
	if err := pool.QueryRow(ctx, `SELECT tombstoned_at FROM photos WHERE id=$1`, photoIDs[2]).Scan(&privateTombstone); err != nil || privateTombstone == nil {
		t.Fatalf("owner scan did not reconcile its private photo: tombstoned_at=%v err=%v", privateTombstone, err)
	}
	if err := pool.QueryRow(ctx, `SELECT removed_at FROM favorites WHERE person_nsid=$1 AND photo_id=$2`, person, photoIDs[1]).Scan(&removedAt); err != nil || removedAt == nil {
		t.Fatalf("owner scan did not reconcile its missing favorite: removed_at=%v err=%v", removedAt, err)
	}
	if got, err := catalogRepository.ListFavorites(ctx, person, nil, 20); err != nil || len(got.Items) != 0 {
		t.Fatalf("owner-scanned default favorite list=%+v err=%v", got, err)
	}
}

func TestEnqueueDoesNotReopenCompletedFullCrawlWork(t *testing.T) {
	pool := openEngineTestPool(t)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	userID := insertInterestTestUser(t, ctx, pool)
	subject := fmt.Sprintf("done-full-crawl-%d", time.Now().UnixNano())
	cursor, err := json.Marshal(domain.Cursor{Page: 1, Method: "flickr.people.getPhotos", Params: map[string]string{"user_id": subject}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO work_items(kind,subject_key,user_id,state,depth,attempts,last_error,cursor) VALUES('photos',$1,$2,'done',0,3,'previous failure',$3)`, subject, userID, cursor); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = pool.Exec(context.Background(), `DELETE FROM work_items WHERE user_id=$1`, userID) })
	store, err := NewEngine(pool, func(conn Conn) app.CatalogWriter {
		repo, repoErr := catalogpg.New(conn)
		if repoErr != nil {
			t.Fatal(repoErr)
		}
		return repo
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Do(ctx, func(w app.Writers) error {
		return w.Work.Enqueue(ctx, app.NewWork{Kind: "photos", Subject: subject, UserID: userID, Cursor: domain.Cursor{Page: 1, Method: "flickr.people.getPhotos"}})
	}); err != nil {
		t.Fatal(err)
	}
	var state string
	var attempts int
	if err := pool.QueryRow(ctx, `SELECT state,attempts FROM work_items WHERE user_id=$1 AND kind='photos' AND subject_key=$2`, userID, subject).Scan(&state, &attempts); err != nil {
		t.Fatal(err)
	}
	if state != "done" || attempts != 3 {
		t.Fatalf("completed full crawl item state=%q attempts=%d, want done and 3", state, attempts)
	}
}

func TestEnqueuePersistsStarredInterestOnInsertAndReopen(t *testing.T) {
	pool := openEngineTestPool(t)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	userID := insertInterestTestUser(t, ctx, pool)
	subject := fmt.Sprintf("starred-enqueue-%d", time.Now().UnixNano())
	if _, err := pool.Exec(ctx, `INSERT INTO crawl_interests(user_id,person_nsid,depth,via,starred) VALUES($1,$2,0,'contact',TRUE)`, userID, subject); err != nil {
		t.Fatal(err)
	}
	store := newPoolEngine(t, pool)
	enqueue := func(reopen bool) error {
		t.Helper()
		return store.Do(ctx, func(w app.Writers) error {
			return w.Work.Enqueue(ctx, app.NewWork{
				Kind: "photos", Subject: subject, UserID: userID, Reopen: reopen,
				Cursor: domain.Cursor{Page: 1, Method: "flickr.people.getPhotos"},
			})
		})
	}
	assertStarredScore := func(stage string) {
		t.Helper()
		var starred bool
		var score, expected float64
		err := pool.QueryRow(ctx, `
			SELECT w.starred, w.score,
				work_items_static_score(COALESCE(p.weight,1), FALSE, ci.starred, w.depth, w.created_at)
			FROM work_items w
			JOIN crawl_interests ci ON ci.user_id=w.user_id AND ci.person_nsid=w.subject_key
			LEFT JOIN users u ON u.id=w.user_id
			LEFT JOIN plans p ON p.id=u.plan_id
			WHERE w.user_id=$1 AND w.kind='photos' AND w.subject_key=$2`, userID, subject).Scan(&starred, &score, &expected)
		if err != nil {
			t.Fatalf("read %s starred work item: %v", stage, err)
		}
		if !starred || math.Abs(score-expected) > 1e-6 {
			t.Fatalf("%s starred=%t score=%v expected starred score=%v", stage, starred, score, expected)
		}
	}
	if err := enqueue(false); err != nil {
		t.Fatalf("enqueue new work: %v", err)
	}
	assertStarredScore("insert")
	if _, err := pool.Exec(ctx, `UPDATE work_items SET state='done',starred=FALSE WHERE user_id=$1 AND kind='photos' AND subject_key=$2`, userID, subject); err != nil {
		t.Fatal(err)
	}
	if err := enqueue(true); err != nil {
		t.Fatalf("reopen work: %v", err)
	}
	assertStarredScore("reopen")
}

func TestEngineStopFailsOwnerItemsAndPublishes(t *testing.T) {
	pool := openEngineTestPool(t)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	userID := insertInterestTestUser(t, ctx, pool)
	other := insertInterestTestUser(t, ctx, pool)
	for _, owner := range []int64{userID, userID, other} {
		if _, err := pool.Exec(ctx, `INSERT INTO work_items (kind, subject_key, user_id, state) VALUES ('stop_test', $1, $2, 'pending')`, fmt.Sprintf("s-%d-%d", owner, time.Now().UnixNano()), owner); err != nil {
			t.Fatal(err)
		}
	}
	store, err := NewEngine(pool, func(Conn) app.CatalogWriter { return nil })
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Stop(ctx, app.StopRequest{UserID: userID, Reason: app.StopTokenRevoked}); err != nil {
		t.Fatal(err)
	}
	if n := count(t, ctx, pool, `SELECT count(*) FROM work_items WHERE user_id = $1 AND state = 'failed' AND last_error = 'token_revoked'`, userID); n != 2 {
		t.Fatalf("stopped = %d, want 2", n)
	}
	if n := count(t, ctx, pool, `SELECT count(*) FROM work_items WHERE user_id = $1 AND state = 'pending'`, other); n != 1 {
		t.Fatalf("another user's item must stay pending, got %d", n)
	}
	if n := count(t, ctx, pool, `SELECT count(*) FROM outbox_events WHERE topic = $1 AND key = $2`, TopicCrawlStopped, fmt.Sprintf("user_id:%d", userID)); n != 1 {
		t.Fatalf("crawl.stopped events = %d, want 1", n)
	}
}
