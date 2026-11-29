package observations

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"testing"

	"github.com/jooservices/xflickr/internal/catalog/app"
	"github.com/jooservices/xflickr/internal/platform/config"
	"github.com/jooservices/xflickr/internal/platform/db/dbtest"
)

func TestObserveManyMatchesPerRowPath(t *testing.T) {
	if os.Getenv("XFLICKR_INTEGRATION_TEST") != "1" {
		t.Skip("integration gate not enabled")
	}
	_, source, _, _ := runtime.Caller(0)
	cfg, err := config.LoadDatabaseWithDotEnv(filepath.Join(filepath.Dir(source), "../../../../../..", ".env"))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Name == "xflickr" {
		t.Fatal("worktree database required")
	}
	pool := dbtest.Open(t, cfg)
	ctx := t.Context()
	conn, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Release()
	if _, err = conn.Exec(ctx, `CREATE TEMP TABLE observations (LIKE public.observations INCLUDING DEFAULTS INCLUDING CONSTRAINTS INCLUDING INDEXES)`); err != nil {
		t.Fatal(err)
	}
	defer conn.Exec(context.Background(), `DROP TABLE IF EXISTS pg_temp.observations`)

	// 1,200 unique photo ids plus repeats and a few people, for two scopes.
	build := func(user, account int64) []app.Observation {
		var facts []app.Observation
		for i := 1; i <= 1200; i++ {
			facts = append(facts, app.Observation{UserID: user, FlickrAccountID: account, RecordKind: "photo", RecordID: strconv.Itoa(i)})
		}
		for i := 1; i <= 50; i++ {
			facts = append(facts, app.Observation{UserID: user, FlickrAccountID: account, RecordKind: "photo", RecordID: strconv.Itoa(i)})
		}
		return append(facts,
			app.Observation{UserID: user, FlickrAccountID: account, RecordKind: "person", RecordID: "a"},
			app.Observation{UserID: user, FlickrAccountID: account, RecordKind: "person", RecordID: "a"})
	}
	if err = (observer{db: conn}).ObserveMany(ctx, build(1, 2)); err != nil {
		t.Fatal(err)
	}
	old := observer{db: conn}
	for _, fact := range build(3, 4) {
		if err = old.Observe(ctx, fact); err != nil {
			t.Fatal(err)
		}
	}
	// A repeat must not touch first_seen_at.
	var before string
	if err = conn.QueryRow(ctx, `SELECT first_seen_at::text FROM observations WHERE user_id=1 AND record_id='7'`).Scan(&before); err != nil {
		t.Fatal(err)
	}
	if err = (observer{db: conn}).ObserveMany(ctx, build(1, 2)); err != nil {
		t.Fatal(err)
	}
	var after string
	if err = conn.QueryRow(ctx, `SELECT first_seen_at::text FROM observations WHERE user_id=1 AND record_id='7'`).Scan(&after); err != nil || after != before {
		t.Fatalf("first_seen_at changed: %q %q %v", before, after, err)
	}
	var diff int
	if err = conn.QueryRow(ctx, `SELECT count(*) FROM (
		(SELECT record_kind, record_id FROM observations WHERE user_id=1 AND flickr_account_id=2 EXCEPT SELECT record_kind, record_id FROM observations WHERE user_id=3 AND flickr_account_id=4)
		UNION ALL
		(SELECT record_kind, record_id FROM observations WHERE user_id=3 AND flickr_account_id=4 EXCEPT SELECT record_kind, record_id FROM observations WHERE user_id=1 AND flickr_account_id=2)) d`).Scan(&diff); err != nil || diff != 0 {
		t.Fatalf("row sets differ: %d %v", diff, err)
	}
	var count int
	if err = conn.QueryRow(ctx, `SELECT count(*) FROM observations WHERE user_id=1`).Scan(&count); err != nil || count != 1201 {
		t.Fatalf("stored %d: %v", count, err)
	}
}

func TestObserveManyRollbackLeavesNothing(t *testing.T) {
	if os.Getenv("XFLICKR_INTEGRATION_TEST") != "1" {
		t.Skip("integration gate not enabled")
	}
	_, source, _, _ := runtime.Caller(0)
	cfg, err := config.LoadDatabaseWithDotEnv(filepath.Join(filepath.Dir(source), "../../../../../..", ".env"))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Name == "xflickr" {
		t.Fatal("worktree database required")
	}
	pool := dbtest.Open(t, cfg)
	ctx := t.Context()
	conn, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Release()
	if _, err = conn.Exec(ctx, `CREATE TEMP TABLE observations (LIKE public.observations INCLUDING DEFAULTS INCLUDING CONSTRAINTS INCLUDING INDEXES)`); err != nil {
		t.Fatal(err)
	}
	defer conn.Exec(context.Background(), `DROP TABLE IF EXISTS pg_temp.observations`)
	tx, err := conn.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	facts := []app.Observation{{UserID: 1, FlickrAccountID: 2, RecordKind: "photo", RecordID: "1"}}
	if err = (observer{db: tx}).ObserveMany(ctx, facts); err != nil {
		t.Fatal(err)
	}
	failing, cancel := context.WithCancel(ctx)
	cancel()
	if err = (observer{db: tx}).ObserveMany(failing, append(facts, app.Observation{UserID: 1, FlickrAccountID: 2, RecordKind: "person", RecordID: "x"})); err == nil {
		t.Fatal("expected failure from a cancelled statement")
	}
	if err = tx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	var count int
	if err = conn.QueryRow(ctx, `SELECT count(*) FROM observations`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("rows after rollback = %d: %v", count, err)
	}
}
